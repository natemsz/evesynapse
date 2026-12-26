package app

import (
	"context"
	"errors"
	"time"

	json "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// Place activity collection (schema 075). ESI publishes the whole
// universe's kills and jumps as two public aggregates, refreshed
// hourly, and the sovereignty map on the same kind of window. This
// pass mirrors all three into stored tables on ESI's own cache
// window -- the guide-prices pattern, gated by place_stats_meta --
// so the system and region pages render from stored rows only.
//
// The kills/jumps payloads land as one history row per system per
// collected hour (30-day retention, pruned here), and each pass
// re-distills the page-ready figures (last hour, trailing 24h,
// trailing-7d daily averages over the hours of collection) into
// system_activity_stats and region_activity_stats. Sovereignty is
// a current-state mirror, replaced wholesale. A failed pass stores
// nothing: the pages keep the last good figures, never blanks.
// ---------------------------------------------------------------------------

// place_stats_meta kinds, one gate per dataset.
const (
	placeStatsKindActivity    = "activity"
	placeStatsKindSovereignty = "sovereignty"
)

// placeActivityRetention bounds the hourly history the averages
// are distilled from; the distillation window itself is 7 days.
const placeActivityRetention = 30 * 24 * time.Hour

// esiSystemKills is one row of GET /universe/system_kills/: the
// system's kills over the hour the response covers.
type esiSystemKills struct {
	SystemID  int64 `json:"system_id"`
	ShipKills int64 `json:"ship_kills"`
	NPCKills  int64 `json:"npc_kills"`
	PodKills  int64 `json:"pod_kills"`
}

// esiSystemJumps is one row of GET /universe/system_jumps/.
type esiSystemJumps struct {
	SystemID  int64 `json:"system_id"`
	ShipJumps int64 `json:"ship_jumps"`
}

// refreshPlaceActivity mirrors the stored kills and jumps snapshots
// into the hourly history and re-distills the page figures. The
// global snapshot pass owns both ESI fetches (GlobalSystemKills,
// GlobalSystemJumps, on their own cache windows); this pass only
// distills, and only when either snapshot changed since the last
// distillation. Reports whether it stored.
func (app *Application) refreshPlaceActivity(ctx context.Context) bool {
	now := time.Now()
	killsSnap, kerr := app.queries.GetGlobalSnapshot(ctx, esi.GlobalSystemKills)
	jumpsSnap, jerr := app.queries.GetGlobalSnapshot(ctx, esi.GlobalSystemJumps)
	if kerr != nil || jerr != nil {
		for _, err := range []error{kerr, jerr} {
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				logging.Errorf("worker: place activity: read snapshot: %v", err)
			}
		}
		return false // not both fetched yet
	}
	source := killsSnap.Etag + "|" + jumpsSnap.Etag
	if meta, err := app.queries.GetPlaceStatsMeta(ctx, placeStatsKindActivity); err == nil {
		if killsSnap.Etag != "" && jumpsSnap.Etag != "" && meta.SourceEtag == source {
			return false // the stored history already holds these answers
		}
		if (killsSnap.Etag == "" || jumpsSnap.Etag == "") &&
			!killsSnap.FetchedAt.After(meta.FetchedAt) && !jumpsSnap.FetchedAt.After(meta.FetchedAt) {
			return false
		}
	}
	var kills []esiSystemKills
	if err := json.Unmarshal([]byte(killsSnap.Payload), &kills); err != nil {
		logging.Errorf("worker: place activity kills: decode: %v", err)
		return false
	}
	var jumps []esiSystemJumps
	if err := json.Unmarshal([]byte(jumpsSnap.Payload), &jumps); err != nil {
		logging.Errorf("worker: place activity jumps: decode: %v", err)
		return false
	}

	// One history row per system named by either payload; a system
	// absent from one had none of that kind this hour.
	type activityRow struct{ ship, npc, pod, jumps int64 }
	merged := make(map[int64]*activityRow, len(kills)+len(jumps))
	for _, k := range kills {
		if k.SystemID <= 0 {
			continue
		}
		row := merged[k.SystemID]
		if row == nil {
			row = &activityRow{}
			merged[k.SystemID] = row
		}
		row.ship, row.npc, row.pod = k.ShipKills, k.NPCKills, k.PodKills
	}
	for _, j := range jumps {
		if j.SystemID <= 0 {
			continue
		}
		row := merged[j.SystemID]
		if row == nil {
			row = &activityRow{}
			merged[j.SystemID] = row
		}
		row.jumps = j.ShipJumps
	}

	cachedUntil := killsSnap.CachedUntil
	if jumpsSnap.CachedUntil.Before(cachedUntil) {
		cachedUntil = jumpsSnap.CachedUntil
	}
	fetchedAt := killsSnap.FetchedAt
	if jumpsSnap.FetchedAt.After(fetchedAt) {
		fetchedAt = jumpsSnap.FetchedAt
	}
	hour := now.UTC().Truncate(time.Hour)

	tx, err := app.pool.Begin(ctx)
	if err != nil {
		logging.Errorf("worker: place activity: begin tx: %v", err)
		return false
	}
	defer tx.Rollback(ctx)
	qtx := app.queries.WithTx(tx)

	if len(merged) > 0 {
		n := len(merged)
		systemIDs := make([]int64, 0, n)
		shipKills := make([]int64, 0, n)
		npcKills := make([]int64, 0, n)
		podKills := make([]int64, 0, n)
		shipJumps := make([]int64, 0, n)
		for id, row := range merged {
			systemIDs = append(systemIDs, id)
			shipKills = append(shipKills, row.ship)
			npcKills = append(npcKills, row.npc)
			podKills = append(podKills, row.pod)
			shipJumps = append(shipJumps, row.jumps)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO system_activity_hours (system_id, hour, ship_kills, npc_kills, pod_kills, ship_jumps)
			SELECT unnest($1::bigint[]), $2::timestamptz, unnest($3::bigint[]),
			       unnest($4::bigint[]), unnest($5::bigint[]), unnest($6::bigint[])
			ON CONFLICT (system_id, hour) DO UPDATE SET
				ship_kills = EXCLUDED.ship_kills, npc_kills = EXCLUDED.npc_kills,
				pod_kills = EXCLUDED.pod_kills, ship_jumps = EXCLUDED.ship_jumps
		`, systemIDs, hour, shipKills, npcKills, podKills, shipJumps); err != nil {
			logging.Errorf("worker: place activity: store history: %v", err)
			return false
		}
	}
	if _, err := qtx.PruneSystemActivityHours(ctx, now.UTC().Add(-placeActivityRetention)); err != nil {
		logging.Errorf("worker: place activity: prune history: %v", err)
		return false
	}
	if err := distillPlaceActivity(ctx, qtx, now.UTC()); err != nil {
		logging.Errorf("worker: place activity: distill: %v", err)
		return false
	}
	if err := qtx.UpsertPlaceStatsMeta(ctx, db.UpsertPlaceStatsMetaParams{
		Kind: placeStatsKindActivity, FetchedAt: fetchedAt.UTC(), CachedUntil: cachedUntil.UTC(),
		SourceEtag: source,
	}); err != nil {
		logging.Errorf("worker: place activity: store meta: %v", err)
		return false
	}
	if err := tx.Commit(ctx); err != nil {
		logging.Errorf("worker: place activity: commit: %v", err)
		return false
	}
	logging.Infof("worker: place activity stored (%d systems)", len(merged))
	return true
}

// distillPlaceActivity rebuilds both stats tables from the hourly
// history as of now. Shared by the collector pass and the tests.
func distillPlaceActivity(ctx context.Context, q *db.Queries, now time.Time) error {
	if err := q.ClearSystemActivityStats(ctx); err != nil {
		return err
	}
	if err := q.DistillSystemActivityStats(ctx, now); err != nil {
		return err
	}
	if err := q.ClearRegionActivityStats(ctx); err != nil {
		return err
	}
	return q.DistillRegionActivityStats(ctx, now)
}

// refreshPlaceSovereignty mirrors the stored sovereignty snapshot
// into system_sovereignty, replacing the previous set wholesale: a
// system the payload no longer names has lost its holder. The
// global snapshot pass owns the ESI fetch (GlobalSovMap, on its
// own cache window); this pass only distills, and only when the
// snapshot changed since the set was last written. Reports whether
// it stored.
func (app *Application) refreshPlaceSovereignty(ctx context.Context) bool {
	snap, err := app.queries.GetGlobalSnapshot(ctx, esi.GlobalSovMap)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("worker: place sovereignty: read snapshot: %v", err)
		}
		return false // nothing fetched yet
	}
	if meta, err := app.queries.GetPlaceStatsMeta(ctx, placeStatsKindSovereignty); err == nil {
		if snap.Etag != "" && meta.SourceEtag == snap.Etag {
			return false // the stored set already holds this answer
		}
		if snap.Etag == "" && !snap.FetchedAt.After(meta.FetchedAt) {
			return false
		}
	}
	var systems esi.SovMap
	if err := json.Unmarshal([]byte(snap.Payload), &systems); err != nil {
		logging.Errorf("worker: place sovereignty: decode: %v", err)
		return false
	}

	// Faction holders need names, from the stored factions
	// snapshot. Without one, the previous set's stored names carry
	// over by system.
	factionNames := make(map[int64]string)
	var factions esi.Factions
	if app.LoadGlobalSnapshot(ctx, esi.GlobalFactions, &factions) && len(factions) > 0 {
		byID := make(map[int64]string, len(factions))
		for _, f := range factions {
			byID[f.FactionID] = f.Name
		}
		for _, s := range systems {
			if s.FactionID > 0 {
				factionNames[s.SystemID] = byID[s.FactionID]
			}
		}
	} else if prev, perr := app.queries.ListSystemSovereigntyFactionNames(ctx); perr == nil {
		for _, row := range prev {
			factionNames[row.SystemID] = row.FactionName
		}
	}

	now := time.Now()

	tx, err := app.pool.Begin(ctx)
	if err != nil {
		logging.Errorf("worker: place sovereignty: begin tx: %v", err)
		return false
	}
	defer tx.Rollback(ctx)
	qtx := app.queries.WithTx(tx)
	// The change log (schema 154): before the set is replaced, every
	// system whose holder differs from the stored one is logged with
	// both holders. An empty stored set (the first pass) logs
	// nothing: there is nothing to compare against.
	changes, err := app.logSovChanges(ctx, tx, systems, now)
	if err != nil {
		logging.Errorf("worker: place sovereignty: log changes: %v", err)
		return false
	}
	if err := qtx.ClearSystemSovereignty(ctx); err != nil {
		logging.Errorf("worker: place sovereignty: clear: %v", err)
		return false
	}
	if len(systems) > 0 {
		systemIDs := make([]int64, 0, len(systems))
		allianceIDs := make([]int64, 0, len(systems))
		corpIDs := make([]int64, 0, len(systems))
		factionIDs := make([]int64, 0, len(systems))
		factionNameList := make([]string, 0, len(systems))
		claimed := make([]*time.Time, 0, len(systems))
		hubIDs := make([]int64, 0, len(systems))
		vulnStart := make([]*time.Time, 0, len(systems))
		vulnEnd := make([]*time.Time, 0, len(systems))
		capitals := make([]bool, 0, len(systems))
		adms := make([]float64, 0, len(systems))
		military := make([]int32, 0, len(systems))
		industrial := make([]int32, 0, len(systems))
		strategic := make([]int32, 0, len(systems))
		optTime := func(t time.Time) *time.Time {
			if t.IsZero() {
				return nil
			}
			u := t.UTC()
			return &u
		}
		seen := make(map[int64]bool, len(systems))
		for _, s := range systems {
			if s.SystemID <= 0 || seen[s.SystemID] {
				continue
			}
			seen[s.SystemID] = true
			systemIDs = append(systemIDs, s.SystemID)
			allianceIDs = append(allianceIDs, s.AllianceID)
			corpIDs = append(corpIDs, s.CorporationID)
			factionIDs = append(factionIDs, s.FactionID)
			factionNameList = append(factionNameList, factionNames[s.SystemID])
			claimed = append(claimed, optTime(s.ClaimedSince))
			hubIDs = append(hubIDs, s.HubID)
			vulnStart = append(vulnStart, optTime(s.VulnStart))
			vulnEnd = append(vulnEnd, optTime(s.VulnEnd))
			capitals = append(capitals, s.Capital)
			adms = append(adms, s.ADM)
			military = append(military, s.MilitaryLevel)
			industrial = append(industrial, s.IndustrialLevel)
			strategic = append(strategic, s.StrategicLevel)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO system_sovereignty (system_id, alliance_id, corporation_id, faction_id, faction_name, updated_at,
				claimed_since, hub_id, vuln_start, vuln_end, is_capital, adm, military_level, industrial_level, strategic_level)
			SELECT unnest($1::bigint[]), unnest($2::bigint[]), unnest($3::bigint[]),
			       unnest($4::bigint[]), unnest($5::text[]), $6::timestamptz,
			       unnest($7::timestamptz[]), unnest($8::bigint[]), unnest($9::timestamptz[]), unnest($10::timestamptz[]),
			       unnest($11::boolean[]), unnest($12::double precision[]), unnest($13::int[]), unnest($14::int[]), unnest($15::int[])
		`, systemIDs, allianceIDs, corpIDs,
			factionIDs, factionNameList, now.UTC(),
			claimed, hubIDs, vulnStart, vulnEnd, capitals, adms, military, industrial, strategic); err != nil {
			logging.Errorf("worker: place sovereignty: store: %v", err)
			return false
		}
	}
	if err := qtx.UpsertPlaceStatsMeta(ctx, db.UpsertPlaceStatsMetaParams{
		Kind: placeStatsKindSovereignty, FetchedAt: snap.FetchedAt.UTC(), CachedUntil: snap.CachedUntil.UTC(),
		SourceEtag: snap.Etag,
	}); err != nil {
		logging.Errorf("worker: place sovereignty: store meta: %v", err)
		return false
	}
	if err := tx.Commit(ctx); err != nil {
		logging.Errorf("worker: place sovereignty: commit: %v", err)
		return false
	}
	logging.Infof("worker: place sovereignty stored (%d systems, %d holder changes)", len(systems), changes)
	return true
}
