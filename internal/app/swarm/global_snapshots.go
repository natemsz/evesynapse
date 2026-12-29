package swarm

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

// SwarmKindGlobalSnapshot carries single-call public ESI endpoints
// that apply to the whole universe (industry cost indices, system
// activity, sovereignty, incursions, factional warfare, wars, and
// dockable public structures).
const SwarmKindGlobalSnapshot = "global_snapshot"

// Global snapshots such as /industry/systems/ (~1.8 MiB) and
// /sovereignty/systems/ (~1.3 MiB) are larger than per-entity
// records. Existing kinds stay under MaxSwarmPayloadBytes (256 KiB),
// while global snapshots and pull responses that request them may
// reach 4 MiB uncompressed.
const (
	MaxSwarmGlobalPayloadBytes = 4 << 20
	MaxSwarmPullResponseBytes  = 4 << 20

	globalSnapshotIndustrySystems  = "industry_systems"
	globalSnapshotPublicStructures = "public_structures"
	pubStructuresMarketKind        = "pubcontracts_public_structures"
	industryCostIndexFreshWindow   = time.Hour
	publicStructuresFreshWindow    = 30 * time.Minute
)

// SwarmGlobalSnapshotPayload is the wire payload for one global
// snapshot. Field order matches evesynapse-storm byte-for-byte.
type SwarmGlobalSnapshotPayload struct {
	Key         string          `json:"key"`
	CachedUntil int64           `json:"cached_until"`
	Payload     json.RawMessage `json:"payload"`
}

// MaxSwarmPayloadBytesForKind returns the signed payload size cap
// for kind.
func MaxSwarmPayloadBytesForKind(kind string) int {
	if kind == SwarmKindGlobalSnapshot {
		return MaxSwarmGlobalPayloadBytes
	}
	return MaxSwarmPayloadBytes
}

// GlobalSnapshotKeys is the fixed allowlist of single-call public
// ESI endpoints carried under SwarmKindGlobalSnapshot.
var GlobalSnapshotKeys = []string{
	globalSnapshotIndustrySystems,
	esi.GlobalSystemJumps,
	esi.GlobalSystemKills,
	esi.GlobalSovCampaigns,
	esi.GlobalSovMap,
	esi.GlobalIncursions,
	esi.GlobalFWSystems,
	esi.GlobalFWStats,
	esi.GlobalWars,
	globalSnapshotPublicStructures,
}

type globalSnapshotMeta struct {
	path   string
	maxTTL time.Duration
}

var globalSnapshotRegistry = map[string]globalSnapshotMeta{
	globalSnapshotIndustrySystems:  {path: "/industry/systems/", maxTTL: 90 * time.Minute},
	esi.GlobalSystemJumps:          {path: "/universe/system_jumps/", maxTTL: 90 * time.Minute},
	esi.GlobalSystemKills:          {path: "/universe/system_kills/", maxTTL: 90 * time.Minute},
	esi.GlobalSovCampaigns:         {path: "/sovereignty/campaigns/", maxTTL: 15 * time.Minute},
	esi.GlobalSovMap:               {path: "/sovereignty/systems/", maxTTL: 90 * time.Minute},
	esi.GlobalIncursions:           {path: "/incursions/", maxTTL: 15 * time.Minute},
	esi.GlobalFWSystems:            {path: "/fw/systems/", maxTTL: 45 * time.Minute},
	esi.GlobalFWStats:              {path: "/fw/stats/", maxTTL: 25 * time.Hour},
	esi.GlobalWars:                 {path: "/wars/", maxTTL: 90 * time.Minute},
	globalSnapshotPublicStructures: {path: "/universe/structures/", maxTTL: 45 * time.Minute},
}

// ValidGlobalSnapshotKey reports whether key is one of the allowed
// global public ESI snapshots.
func ValidGlobalSnapshotKey(key string) bool {
	_, ok := globalSnapshotRegistry[key]
	return ok
}

// GlobalSnapshotESIPath returns the public ESI path for key, or ""
// if key is not a supported global snapshot.
func GlobalSnapshotESIPath(key string) string {
	return globalSnapshotRegistry[key].path
}

// GlobalSnapshotMaxTTL returns the maximum allowed cached_until
// window past fetched_at for key.
func GlobalSnapshotMaxTTL(key string) time.Duration {
	return globalSnapshotRegistry[key].maxTTL
}

type swarmCostIndexSystem struct {
	SolarSystemID int64 `json:"solar_system_id"`
	CostIndices   []struct {
		Activity  string  `json:"activity"`
		CostIndex float64 `json:"cost_index"`
	} `json:"cost_indices"`
}

var validIndustryActivities = map[string]bool{
	"manufacturing":                   true,
	"researching_time_efficiency":     true,
	"researching_material_efficiency": true,
	"copying":                         true,
	"invention":                       true,
	"reaction":                        true,
}

func validJSONArrayBytes(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) >= 2 && trimmed[0] == '[' && trimmed[len(trimmed)-1] == ']' && json.Valid(trimmed)
}

// validGlobalSnapshotBody reports whether raw has the expected
// top-level JSON shape for key: sov_map (/sovereignty/systems/) is
// an object {"solar_systems":[...]} (or array in legacy fixtures),
// and the other nine public endpoints return JSON arrays.
func validGlobalSnapshotBody(key string, raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 2 || !json.Valid(trimmed) {
		return false
	}
	if key == esi.GlobalSovMap {
		if trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}' {
			var wrapped struct {
				SolarSystems json.RawMessage `json:"solar_systems"`
			}
			return json.Unmarshal(trimmed, &wrapped) == nil && validJSONArrayBytes(wrapped.SolarSystems)
		}
		return validJSONArrayBytes(trimmed)
	}
	return validJSONArrayBytes(trimmed)
}

// CheckSwarmGlobalSnapshotPayload validates the wire shape and
// key-specific row schema of one global_snapshot payload.
func CheckSwarmGlobalSnapshotPayload(key, payload string) error {
	if !ValidGlobalSnapshotKey(key) {
		return fmt.Errorf("swarm: stage %s %s: unsupported snapshot key", SwarmKindGlobalSnapshot, key)
	}
	if len(payload) > MaxSwarmGlobalPayloadBytes {
		return fmt.Errorf("swarm: stage %s %s: payload %d bytes exceeds %d", SwarmKindGlobalSnapshot, key, len(payload), MaxSwarmGlobalPayloadBytes)
	}
	var body SwarmGlobalSnapshotPayload
	if err := DecodeSwarmStrict(strings.NewReader(payload), &body); err != nil {
		return fmt.Errorf("swarm: stage %s %s: unreadable payload", SwarmKindGlobalSnapshot, key)
	}
	if body.Key != key {
		return fmt.Errorf("swarm: stage %s %s: payload names %q", SwarmKindGlobalSnapshot, key, body.Key)
	}
	if body.CachedUntil <= 0 {
		return fmt.Errorf("swarm: stage %s %s: missing cached_until", SwarmKindGlobalSnapshot, key)
	}
	if !validGlobalSnapshotBody(key, body.Payload) {
		return fmt.Errorf("swarm: stage %s %s: body has invalid JSON shape", SwarmKindGlobalSnapshot, key)
	}
	return validateGlobalSnapshotRows(key, body.Payload)
}

func validateGlobalSnapshotRows(key string, raw []byte) error {
	switch key {
	case globalSnapshotIndustrySystems:
		var systems []swarmCostIndexSystem
		if err := json.Unmarshal(raw, &systems); err != nil || len(systems) == 0 {
			return fmt.Errorf("swarm: stage %s %s: malformed industry systems payload", SwarmKindGlobalSnapshot, key)
		}
		seenSys := make(map[int64]bool, len(systems))
		for _, sys := range systems {
			if sys.SolarSystemID <= 0 || seenSys[sys.SolarSystemID] || len(sys.CostIndices) == 0 {
				return fmt.Errorf("swarm: stage %s %s: malformed system %d", SwarmKindGlobalSnapshot, key, sys.SolarSystemID)
			}
			seenSys[sys.SolarSystemID] = true
			seenAct := make(map[string]bool, len(sys.CostIndices))
			for _, ci := range sys.CostIndices {
				if !validIndustryActivities[ci.Activity] || seenAct[ci.Activity] || math.IsNaN(ci.CostIndex) || math.IsInf(ci.CostIndex, 0) || ci.CostIndex < 0 || ci.CostIndex > 10 {
					return fmt.Errorf("swarm: stage %s %s: malformed activity %q in system %d", SwarmKindGlobalSnapshot, key, ci.Activity, sys.SolarSystemID)
				}
				seenAct[ci.Activity] = true
			}
		}
	case esi.GlobalSystemJumps:
		var rows esi.SystemJumps
		if err := json.Unmarshal(raw, &rows); err != nil {
			return fmt.Errorf("swarm: stage %s %s: malformed system jumps", SwarmKindGlobalSnapshot, key)
		}
		seen := make(map[int64]bool, len(rows))
		for _, r := range rows {
			if r.SystemID <= 0 || r.ShipJumps < 0 || seen[r.SystemID] {
				return fmt.Errorf("swarm: stage %s %s: malformed jump row %d", SwarmKindGlobalSnapshot, key, r.SystemID)
			}
			seen[r.SystemID] = true
		}
	case esi.GlobalSystemKills:
		var rows esi.SystemKills
		if err := json.Unmarshal(raw, &rows); err != nil {
			return fmt.Errorf("swarm: stage %s %s: malformed system kills", SwarmKindGlobalSnapshot, key)
		}
		seen := make(map[int64]bool, len(rows))
		for _, r := range rows {
			if r.SystemID <= 0 || r.ShipKills < 0 || r.PodKills < 0 || r.NPCKills < 0 || seen[r.SystemID] {
				return fmt.Errorf("swarm: stage %s %s: malformed kill row %d", SwarmKindGlobalSnapshot, key, r.SystemID)
			}
			seen[r.SystemID] = true
		}
	case esi.GlobalSovCampaigns:
		var rows esi.SovCampaigns
		if err := json.Unmarshal(raw, &rows); err != nil {
			return fmt.Errorf("swarm: stage %s %s: malformed sov campaigns", SwarmKindGlobalSnapshot, key)
		}
		seen := make(map[int64]bool, len(rows))
		for _, r := range rows {
			if r.CampaignID <= 0 || r.SystemID <= 0 || seen[r.CampaignID] {
				return fmt.Errorf("swarm: stage %s %s: malformed sov campaign %d", SwarmKindGlobalSnapshot, key, r.CampaignID)
			}
			seen[r.CampaignID] = true
		}
	case esi.GlobalSovMap:
		var rows esi.SovMap
		if err := json.Unmarshal(raw, &rows); err != nil || len(rows) == 0 {
			return fmt.Errorf("swarm: stage %s %s: malformed sov map", SwarmKindGlobalSnapshot, key)
		}
		seen := make(map[int64]bool, len(rows))
		for _, r := range rows {
			if r.SystemID <= 0 || seen[r.SystemID] {
				return fmt.Errorf("swarm: stage %s %s: malformed sov system %d", SwarmKindGlobalSnapshot, key, r.SystemID)
			}
			seen[r.SystemID] = true
		}
	case esi.GlobalIncursions:
		var rows esi.Incursions
		if err := json.Unmarshal(raw, &rows); err != nil {
			return fmt.Errorf("swarm: stage %s %s: malformed incursions", SwarmKindGlobalSnapshot, key)
		}
		seen := make(map[int64]bool, len(rows))
		for _, r := range rows {
			if r.ConstellationID <= 0 || r.StagingSystemID <= 0 || seen[r.ConstellationID] {
				return fmt.Errorf("swarm: stage %s %s: malformed incursion %d", SwarmKindGlobalSnapshot, key, r.ConstellationID)
			}
			seen[r.ConstellationID] = true
		}
	case esi.GlobalFWSystems:
		var rows esi.FWSystems
		if err := json.Unmarshal(raw, &rows); err != nil || len(rows) == 0 {
			return fmt.Errorf("swarm: stage %s %s: malformed fw systems", SwarmKindGlobalSnapshot, key)
		}
		seen := make(map[int64]bool, len(rows))
		for _, r := range rows {
			if r.SolarSystemID <= 0 || r.OwnerFactionID <= 0 || r.OccupierFactionID <= 0 || seen[r.SolarSystemID] {
				return fmt.Errorf("swarm: stage %s %s: malformed fw system %d", SwarmKindGlobalSnapshot, key, r.SolarSystemID)
			}
			seen[r.SolarSystemID] = true
		}
	case esi.GlobalFWStats:
		var rows esi.FWStats
		if err := json.Unmarshal(raw, &rows); err != nil || len(rows) == 0 {
			return fmt.Errorf("swarm: stage %s %s: malformed fw stats", SwarmKindGlobalSnapshot, key)
		}
		seen := make(map[int64]bool, len(rows))
		for _, r := range rows {
			if r.FactionID <= 0 || r.Pilots < 0 || r.SystemsControlled < 0 || seen[r.FactionID] {
				return fmt.Errorf("swarm: stage %s %s: malformed fw stat %d", SwarmKindGlobalSnapshot, key, r.FactionID)
			}
			seen[r.FactionID] = true
		}
	case globalSnapshotPublicStructures, esi.GlobalWars:
		var ids []int64
		if err := json.Unmarshal(raw, &ids); err != nil {
			return fmt.Errorf("swarm: stage %s %s: malformed id list", SwarmKindGlobalSnapshot, key)
		}
		if key == globalSnapshotPublicStructures && len(ids) == 0 {
			return fmt.Errorf("swarm: stage %s %s: empty public structures", SwarmKindGlobalSnapshot, key)
		}
		seen := make(map[int64]bool, len(ids))
		for _, id := range ids {
			if id <= 0 || seen[id] {
				return fmt.Errorf("swarm: stage %s %s: malformed or duplicate id %d", SwarmKindGlobalSnapshot, key, id)
			}
			seen[id] = true
		}
	default:
		return fmt.Errorf("swarm: stage %s %s: unsupported snapshot key", SwarmKindGlobalSnapshot, key)
	}
	return nil
}

// checkSwarmGlobalSnapshotTiming validates cached_until against
// fetchedAt, the endpoint's maxTTL, and now so peers cannot pin a
// snapshot beyond its real ESI window or supply an expired copy.
func checkSwarmGlobalSnapshotTiming(key, payload string, fetchedAt, now time.Time) (badFuture bool, expired bool) {
	maxTTL := GlobalSnapshotMaxTTL(key)
	if maxTTL <= 0 {
		return true, false
	}
	var body SwarmGlobalSnapshotPayload
	if err := json.Unmarshal([]byte(payload), &body); err != nil {
		return true, false
	}
	until := time.Unix(body.CachedUntil, 0).UTC()
	if !until.After(fetchedAt) || until.Sub(fetchedAt) > maxTTL {
		return true, false
	}
	if !until.After(now) {
		return false, true
	}
	return false, false
}

// ServeSwarmGlobalSnapshot serves one locally-fetched, still-fresh
// global snapshot to a peer. Peer-supplied rows are never re-served.
func (app *Mod) ServeSwarmGlobalSnapshot(ctx context.Context, key string) (string, time.Time, bool) {
	if !ValidGlobalSnapshotKey(key) {
		return "", time.Time{}, false
	}
	snap, err := app.Queries.GetGlobalSnapshot(ctx, key)
	if err != nil {
		return "", time.Time{}, false
	}
	if !time.Now().UTC().Before(snap.CachedUntil) {
		return "", time.Time{}, false
	}
	if app.SwarmSupplied(ctx, SwarmKindGlobalSnapshot, key, sql.NullTime{Time: snap.FetchedAt, Valid: true}) {
		return "", time.Time{}, false
	}
	if !validGlobalSnapshotBody(key, []byte(snap.Payload)) {
		return "", time.Time{}, false
	}
	raw, err := json.Marshal(SwarmGlobalSnapshotPayload{
		Key:         key,
		CachedUntil: snap.CachedUntil.UTC().Unix(),
		Payload:     json.RawMessage(bytes.TrimSpace([]byte(snap.Payload))),
	})
	if err != nil || len(raw) > MaxSwarmGlobalPayloadBytes {
		return "", time.Time{}, false
	}
	return string(raw), snap.FetchedAt, true
}

// swarmGlobalSnapshotCandidates returns global snapshot keys that
// are currently missing or past their local freshness window.
func (app *Mod) swarmGlobalSnapshotCandidates(ctx context.Context, now time.Time) []SwarmPullKey {
	var out []SwarmPullKey
	for _, key := range GlobalSnapshotKeys {
		due := false
		switch key {
		case globalSnapshotIndustrySystems:
			if snap, err := app.Queries.GetGlobalSnapshot(ctx, key); err == nil {
				due = !now.Before(snap.CachedUntil)
			} else if stamp, err := app.Queries.GetIndustryCostIndicesStamp(ctx); err == nil {
				if t, ok := stamp.Stamp.(time.Time); ok && stamp.RowCount > 0 && now.Before(t.Add(industryCostIndexFreshWindow)) {
					due = false
				} else {
					due = true
				}
			} else {
				due = true
			}
		case globalSnapshotPublicStructures:
			if snap, err := app.Queries.GetGlobalSnapshot(ctx, key); err == nil {
				due = !now.Before(snap.CachedUntil)
			} else if st, err := app.Queries.GetMarketFetchState(ctx, pubStructuresMarketKind); err == nil && st.State == module.FetchStateOK && now.Before(st.AttemptedAt.Add(publicStructuresFreshWindow)) {
				due = false
			} else {
				due = true
			}
		default:
			if snap, err := app.Queries.GetGlobalSnapshot(ctx, key); err != nil || !now.Before(snap.CachedUntil) {
				due = true
			}
		}
		if due {
			out = append(out, SwarmPullKey{Kind: SwarmKindGlobalSnapshot, Key: key})
		}
	}
	return out
}

// applySwarmGlobalSnapshot writes one verified global snapshot into
// its live table(s), refusing to overwrite a fresher local copy.
func (app *Mod) applySwarmGlobalSnapshot(ctx context.Context, key, payload string, stamp time.Time) (applied bool, err error) {
	var body SwarmGlobalSnapshotPayload
	if err := DecodeSwarmStrict(strings.NewReader(payload), &body); err != nil {
		return false, err
	}
	until := time.Unix(body.CachedUntil, 0).UTC()
	now := time.Now().UTC()
	if !until.After(now) {
		return false, nil
	}
	// Never overwrite a fresher local copy.
	if existing, err := app.Queries.GetGlobalSnapshot(ctx, key); err == nil && !existing.CachedUntil.Before(until) {
		return false, nil
	}

	switch key {
	case globalSnapshotIndustrySystems:
		var systems []swarmCostIndexSystem
		if err := json.Unmarshal(body.Payload, &systems); err != nil || len(systems) == 0 {
			return false, fmt.Errorf("swarm: apply %s %s: decode systems", SwarmKindGlobalSnapshot, key)
		}
		tx, err := app.Deps.PGPool().Begin(ctx)
		if err != nil {
			return false, fmt.Errorf("swarm: apply %s %s: begin tx: %w", SwarmKindGlobalSnapshot, key, err)
		}
		defer tx.Rollback(ctx)
		qtx := app.Queries.WithTx(tx)
		for _, sys := range systems {
			if sys.SolarSystemID <= 0 {
				continue
			}
			for _, ci := range sys.CostIndices {
				if ci.Activity == "" || ci.CostIndex < 0 {
					continue
				}
				if err := qtx.UpsertIndustryCostIndex(ctx, db.UpsertIndustryCostIndexParams{
					SolarSystemID: sys.SolarSystemID,
					Activity:      ci.Activity,
					CostIndex:     ci.CostIndex,
				}); err != nil {
					return false, fmt.Errorf("swarm: apply %s %s: upsert system %d: %w", SwarmKindGlobalSnapshot, key, sys.SolarSystemID, err)
				}
			}
		}
		// Stamp rows with the entry's signed fetch time rather than
		// apply time so freshness reflects the true ESI source age.
		if _, err := tx.Exec(ctx, `UPDATE industry_cost_indices SET fetched_at = $1`, stamp); err != nil {
			return false, fmt.Errorf("swarm: apply %s %s: stamp cost indices: %w", SwarmKindGlobalSnapshot, key, err)
		}
		if err := qtx.UpsertGlobalSnapshot(ctx, db.UpsertGlobalSnapshotParams{
			Kind:        key,
			Payload:     string(bytes.TrimSpace(body.Payload)),
			FetchedAt:   stamp,
			CachedUntil: until,
			Etag:        "",
		}); err != nil {
			return false, fmt.Errorf("swarm: apply %s %s: store snapshot: %w", SwarmKindGlobalSnapshot, key, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return false, fmt.Errorf("swarm: apply %s %s: commit: %w", SwarmKindGlobalSnapshot, key, err)
		}
	case globalSnapshotPublicStructures:
		var ids []int64
		if err := json.Unmarshal(body.Payload, &ids); err != nil || len(ids) == 0 {
			return false, fmt.Errorf("swarm: apply %s %s: decode ids", SwarmKindGlobalSnapshot, key)
		}
		tx, err := app.Deps.PGPool().Begin(ctx)
		if err != nil {
			return false, fmt.Errorf("swarm: apply %s %s: begin tx: %w", SwarmKindGlobalSnapshot, key, err)
		}
		defer tx.Rollback(ctx)
		qtx := app.Queries.WithTx(tx)
		if err := qtx.ReplacePublicStructures(ctx, db.ReplacePublicStructuresParams{
			Ids:         ids,
			RefreshedAt: stamp,
		}); err != nil {
			return false, fmt.Errorf("swarm: apply %s %s: replace structures: %w", SwarmKindGlobalSnapshot, key, err)
		}
		if err := qtx.UpsertGlobalSnapshot(ctx, db.UpsertGlobalSnapshotParams{
			Kind:        key,
			Payload:     string(bytes.TrimSpace(body.Payload)),
			FetchedAt:   stamp,
			CachedUntil: until,
			Etag:        "",
		}); err != nil {
			return false, fmt.Errorf("swarm: apply %s %s: store snapshot: %w", SwarmKindGlobalSnapshot, key, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return false, fmt.Errorf("swarm: apply %s %s: commit: %w", SwarmKindGlobalSnapshot, key, err)
		}
		app.Deps.RecordMarketFetchAt(ctx, pubStructuresMarketKind, module.FetchStateOK, SwarmFetchDetail, stamp)
	default:
		if err := app.Queries.UpsertGlobalSnapshot(ctx, db.UpsertGlobalSnapshotParams{
			Kind:        key,
			Payload:     string(bytes.TrimSpace(body.Payload)),
			FetchedAt:   stamp,
			CachedUntil: until,
			Etag:        "",
		}); err != nil {
			return false, fmt.Errorf("swarm: apply %s %s: %w", SwarmKindGlobalSnapshot, key, err)
		}
	}
	app.SwarmClearDefer(SwarmKindGlobalSnapshot, key)
	app.AddSwarmCounter(ctx, SwarmCounterAppliedRecords, 1)
	return true, nil
}

// rollBackSwarmGlobalSnapshot expires a peer-supplied global
// snapshot so this instance refetches from ESI on the next pass.
func (app *Mod) rollBackSwarmGlobalSnapshot(ctx context.Context, row db.SwarmApplied) (bool, error) {
	if !ValidGlobalSnapshotKey(row.Key) || !row.RowStamp.Valid {
		return false, nil
	}
	snap, err := app.Queries.GetGlobalSnapshot(ctx, row.Key)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !snap.FetchedAt.Equal(row.RowStamp.Time) {
		return false, nil
	}
	expired := time.Unix(0, 0).UTC()
	if _, err := app.Queries.TouchGlobalSnapshot(ctx, db.TouchGlobalSnapshotParams{
		FetchedAt:   expired,
		CachedUntil: expired,
		Kind:        row.Key,
	}); err != nil {
		return false, err
	}
	if row.Key == globalSnapshotIndustrySystems {
		if _, err := app.Deps.PGPool().Exec(ctx, `UPDATE industry_cost_indices SET fetched_at = $1`, expired); err != nil {
			logging.Errorf("swarm: roll back %s: expire cost indices: %v", row.Key, err)
		}
	}
	if row.Key == globalSnapshotPublicStructures {
		app.Deps.RecordMarketFetchAt(ctx, pubStructuresMarketKind, module.FetchStateOK, SwarmFetchDetail, expired)
	}
	app.SwarmClearDefer(SwarmKindGlobalSnapshot, row.Key)
	return true, nil
}

// SwarmVerifyGlobalSnapshot checks one staged global snapshot
// against a fresh ESI fetch by comparing decoded values per key.
// A structural pass never earns a good check: values must match
// live ESI (or sit within the stated tick-roll tolerance for
// slow-moving datasets, or defer if an hourly activity tick rolled).
func (app *Mod) SwarmVerifyGlobalSnapshot(ctx context.Context, allowance module.Budget, key, payload string) (SwarmCheckVerdict, bool) {
	path := GlobalSnapshotESIPath(key)
	if path == "" {
		return SwarmCheckFail, false
	}
	var staged SwarmGlobalSnapshotPayload
	if err := DecodeSwarmStrict(strings.NewReader(payload), &staged); err != nil || staged.Key != key {
		return SwarmCheckFail, false
	}
	if !app.SwarmTake(allowance) {
		return SwarmCheckDefer, false
	}
	var live json.RawMessage
	if err := app.Deps.ESIGet(ctx, path, &live); err != nil {
		if errors.Is(err, esi.ErrErrorLimit) {
			return SwarmCheckDefer, true
		}
		return SwarmCheckDefer, false
	}
	if !validGlobalSnapshotBody(key, live) {
		return SwarmCheckDefer, false
	}
	return compareGlobalSnapshotValues(key, staged.Payload, live), false
}

func compareGlobalSnapshotValues(key string, stagedRaw, liveRaw []byte) SwarmCheckVerdict {
	switch key {
	case globalSnapshotIndustrySystems:
		var staged, live []swarmCostIndexSystem
		if json.Unmarshal(liveRaw, &live) != nil {
			return SwarmCheckDefer
		}
		if json.Unmarshal(stagedRaw, &staged) != nil || len(staged) == 0 {
			return SwarmCheckFail
		}
		if len(live) == 0 {
			return SwarmCheckDefer
		}
		liveMap := make(map[int64]map[string]float64, len(live))
		for _, s := range live {
			acts := make(map[string]float64, len(s.CostIndices))
			for _, ci := range s.CostIndices {
				acts[ci.Activity] = ci.CostIndex
			}
			liveMap[s.SolarSystemID] = acts
		}
		if len(staged) != len(liveMap) {
			return SwarmCheckFail
		}
		exact := true
		for _, s := range staged {
			liveActs, ok := liveMap[s.SolarSystemID]
			if !ok || len(s.CostIndices) != len(liveActs) {
				return SwarmCheckFail
			}
			for _, ci := range s.CostIndices {
				lv, ok := liveActs[ci.Activity]
				if !ok {
					return SwarmCheckFail
				}
				diff := math.Abs(ci.CostIndex - lv)
				if diff > 0.02 {
					return SwarmCheckFail
				}
				if diff > 1e-9 {
					exact = false
				}
			}
		}
		if exact {
			return SwarmCheckPass
		}
		return SwarmCheckDefer

	case esi.GlobalSystemJumps:
		var staged, live esi.SystemJumps
		if json.Unmarshal(liveRaw, &live) != nil {
			return SwarmCheckDefer
		}
		if json.Unmarshal(stagedRaw, &staged) != nil {
			return SwarmCheckFail
		}
		if len(live) > 0 && len(staged) == 0 {
			return SwarmCheckFail
		}
		liveMap := make(map[int64]int64, len(live))
		for _, r := range live {
			liveMap[r.SystemID] = r.ShipJumps
		}
		if len(staged) == len(liveMap) {
			exact := true
			for _, r := range staged {
				if v, ok := liveMap[r.SystemID]; !ok || v != r.ShipJumps {
					exact = false
					break
				}
			}
			if exact {
				return SwarmCheckPass
			}
		}
		hits := 0
		for _, r := range staged {
			if _, ok := liveMap[r.SystemID]; ok {
				hits++
			}
		}
		if len(staged) > 0 && hits*10 < len(staged)*8 {
			return SwarmCheckFail
		}
		return SwarmCheckDefer

	case esi.GlobalSystemKills:
		var staged, live esi.SystemKills
		if json.Unmarshal(liveRaw, &live) != nil {
			return SwarmCheckDefer
		}
		if json.Unmarshal(stagedRaw, &staged) != nil {
			return SwarmCheckFail
		}
		if len(live) > 0 && len(staged) == 0 {
			return SwarmCheckFail
		}
		type killRow struct{ ship, pod, npc int64 }
		liveMap := make(map[int64]killRow, len(live))
		for _, r := range live {
			liveMap[r.SystemID] = killRow{r.ShipKills, r.PodKills, r.NPCKills}
		}
		if len(staged) == len(liveMap) {
			exact := true
			for _, r := range staged {
				if v, ok := liveMap[r.SystemID]; !ok || v != (killRow{r.ShipKills, r.PodKills, r.NPCKills}) {
					exact = false
					break
				}
			}
			if exact {
				return SwarmCheckPass
			}
		}
		hits := 0
		for _, r := range staged {
			if _, ok := liveMap[r.SystemID]; ok {
				hits++
			}
		}
		if len(staged) > 0 && hits*10 < len(staged)*8 {
			return SwarmCheckFail
		}
		return SwarmCheckDefer

	case esi.GlobalSovMap:
		var staged, live esi.SovMap
		if json.Unmarshal(liveRaw, &live) != nil {
			return SwarmCheckDefer
		}
		if json.Unmarshal(stagedRaw, &staged) != nil || len(staged) == 0 {
			return SwarmCheckFail
		}
		liveMap := make(map[int64]esi.SovSystem, len(live))
		for _, r := range live {
			liveMap[r.SystemID] = r
		}
		if len(staged) != len(liveMap) {
			return SwarmCheckFail
		}
		exact := true
		ownerMismatches := 0
		for _, r := range staged {
			lv, ok := liveMap[r.SystemID]
			if !ok {
				return SwarmCheckFail
			}
			if r.AllianceID != lv.AllianceID || r.CorporationID != lv.CorporationID || r.FactionID != lv.FactionID {
				ownerMismatches++
				exact = false
				continue
			}
			if r.HubID != lv.HubID || r.Capital != lv.Capital ||
				r.MilitaryLevel != lv.MilitaryLevel || r.IndustrialLevel != lv.IndustrialLevel || r.StrategicLevel != lv.StrategicLevel ||
				math.Abs(r.ADM-lv.ADM) > 1e-6 ||
				!r.ClaimedSince.Equal(lv.ClaimedSince) || !r.VulnStart.Equal(lv.VulnStart) || !r.VulnEnd.Equal(lv.VulnEnd) {
				exact = false
			}
		}
		if exact {
			return SwarmCheckPass
		}
		if ownerMismatches > 0 && (len(staged) <= 10 || ownerMismatches*100 > len(staged)) {
			return SwarmCheckFail
		}
		return SwarmCheckDefer

	case esi.GlobalFWSystems:
		var staged, live esi.FWSystems
		if json.Unmarshal(liveRaw, &live) != nil {
			return SwarmCheckDefer
		}
		if json.Unmarshal(stagedRaw, &staged) != nil || len(staged) == 0 {
			return SwarmCheckFail
		}
		liveMap := make(map[int64]esi.FWSystem, len(live))
		for _, r := range live {
			liveMap[r.SolarSystemID] = r
		}
		if len(staged) != len(liveMap) {
			return SwarmCheckFail
		}
		exact := true
		ownerMismatches := 0
		for _, r := range staged {
			lv, ok := liveMap[r.SolarSystemID]
			if !ok {
				return SwarmCheckFail
			}
			if r.OwnerFactionID != lv.OwnerFactionID || r.OccupierFactionID != lv.OccupierFactionID {
				ownerMismatches++
				exact = false
				continue
			}
			if r != lv {
				exact = false
			}
		}
		if exact {
			return SwarmCheckPass
		}
		if ownerMismatches > 0 && (len(staged) <= 10 || ownerMismatches*100 > len(staged)*2) {
			return SwarmCheckFail
		}
		return SwarmCheckDefer

	case esi.GlobalFWStats:
		var staged, live esi.FWStats
		if json.Unmarshal(liveRaw, &live) != nil {
			return SwarmCheckDefer
		}
		if json.Unmarshal(stagedRaw, &staged) != nil || len(staged) == 0 {
			return SwarmCheckFail
		}
		liveMap := make(map[int64]esi.FWStat, len(live))
		for _, r := range live {
			liveMap[r.FactionID] = r
		}
		if len(staged) != len(liveMap) {
			return SwarmCheckFail
		}
		exact := true
		for _, r := range staged {
			lv, ok := liveMap[r.FactionID]
			if !ok {
				return SwarmCheckFail
			}
			if r != lv {
				exact = false
			}
		}
		if exact {
			return SwarmCheckPass
		}
		return SwarmCheckDefer

	case esi.GlobalSovCampaigns:
		var staged, live esi.SovCampaigns
		if json.Unmarshal(liveRaw, &live) != nil {
			return SwarmCheckDefer
		}
		if json.Unmarshal(stagedRaw, &staged) != nil {
			return SwarmCheckFail
		}
		liveMap := make(map[int64]esi.SovCampaign, len(live))
		for _, r := range live {
			liveMap[r.CampaignID] = r
		}
		if len(staged) == len(liveMap) {
			exact := true
			for _, r := range staged {
				lv, ok := liveMap[r.CampaignID]
				if !ok || r.SystemID != lv.SystemID || r.ConstellationID != lv.ConstellationID ||
					r.StructureID != lv.StructureID || r.EventType != lv.EventType || r.DefenderID != lv.DefenderID ||
					math.Abs(r.DefenderScore-lv.DefenderScore) > 1e-6 || math.Abs(r.AttackersScore-lv.AttackersScore) > 1e-6 ||
					!r.StartTime.Equal(lv.StartTime) {
					exact = false
					break
				}
			}
			if exact {
				return SwarmCheckPass
			}
		}
		stagedIDs := make([]int64, len(staged))
		for i, r := range staged {
			stagedIDs[i] = r.CampaignID
		}
		liveIDs := make([]int64, len(live))
		for i, r := range live {
			liveIDs[i] = r.CampaignID
		}
		if idSetOverlapAtLeast(stagedIDs, liveIDs, 90) {
			return SwarmCheckDefer
		}
		return SwarmCheckFail

	case esi.GlobalIncursions:
		var staged, live esi.Incursions
		if json.Unmarshal(liveRaw, &live) != nil {
			return SwarmCheckDefer
		}
		if json.Unmarshal(stagedRaw, &staged) != nil {
			return SwarmCheckFail
		}
		liveMap := make(map[int64]esi.Incursion, len(live))
		for _, r := range live {
			liveMap[r.ConstellationID] = r
		}
		if len(staged) == len(liveMap) {
			exact := true
			for _, r := range staged {
				lv, ok := liveMap[r.ConstellationID]
				if !ok || r.FactionID != lv.FactionID || r.HasBoss != lv.HasBoss ||
					r.StagingSystemID != lv.StagingSystemID || r.State != lv.State || r.Type != lv.Type ||
					math.Abs(r.Influence-lv.Influence) > 1e-6 || !sameSortedInt64s(r.InfestedSystems, lv.InfestedSystems) {
					exact = false
					break
				}
			}
			if exact {
				return SwarmCheckPass
			}
		}
		stagedIDs := make([]int64, len(staged))
		for i, r := range staged {
			stagedIDs[i] = r.ConstellationID
		}
		liveIDs := make([]int64, len(live))
		for i, r := range live {
			liveIDs[i] = r.ConstellationID
		}
		if idSetOverlapAtLeast(stagedIDs, liveIDs, 90) {
			return SwarmCheckDefer
		}
		return SwarmCheckFail

	case globalSnapshotPublicStructures, esi.GlobalWars:
		var staged, live []int64
		if json.Unmarshal(liveRaw, &live) != nil {
			return SwarmCheckDefer
		}
		if json.Unmarshal(stagedRaw, &staged) != nil {
			return SwarmCheckFail
		}
		if sameSortedInt64s(staged, live) {
			return SwarmCheckPass
		}
		if idSetOverlapAtLeast(staged, live, 95) {
			return SwarmCheckDefer
		}
		return SwarmCheckFail

	default:
		return SwarmCheckFail
	}
}

func sameSortedInt64s(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	sa := append([]int64(nil), a...)
	sb := append([]int64(nil), b...)
	slices.Sort(sa)
	slices.Sort(sb)
	return slices.Equal(sa, sb)
}

func idSetOverlapAtLeast(staged, live []int64, minPct int) bool {
	if len(staged) == 0 && len(live) == 0 {
		return true
	}
	if len(staged) == 0 || len(live) == 0 {
		return false
	}
	liveSet := make(map[int64]bool, len(live))
	for _, id := range live {
		liveSet[id] = true
	}
	inter := 0
	for _, id := range staged {
		if liveSet[id] {
			inter++
		}
	}
	union := len(staged) + len(liveSet) - inter
	return union > 0 && inter*100 >= union*minPct
}
