package app

// ---------------------------------------------------------------------------
// Killboard statistics, precomputed at ingest: every
// public kill folds once into per entity, per day aggregates
// (kills, solo kills, losses, ISK, biggest kill, ships flown and
// lost, systems) for its victim and attacker characters,
// corporations and alliances. The killboard and pilot pages read
// those stored rows only; the global headline is refreshed by the
// worker pass into its own stored row and top lists. No render
// aggregates the kills table, and no render fetches kills: new
// kills arrive on the stream follower and the backfill queues,
// both in the background.
// ---------------------------------------------------------------------------

import (
	"cmp"
	"context"
	"slices"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

const killStatsSweepBatch = 200

type killEntityRef struct {
	kind string
	id   int64
}

func killValueOf(k db.Kill) float64 {
	if k.ValueOurs.Valid {
		return k.ValueOurs.Float64
	}
	return 0
}

// killEntities are the character, corporation and alliance of one party to
// a kill.
func killEntities(character, corporation, alliance int64) [3]killEntityRef {
	return [3]killEntityRef{{"character", character}, {"corporation", corporation}, {"alliance", alliance}}
}

// killSide is an entity a kill counts for: with the loss, or with the kill.
type killSide struct {
	killEntityRef
	lost bool
}

// killCredits lists the entities a kill counts for, each once: the victim's
// with the loss and, unless NPCs made the kill, every attacker's that is not
// the victim's too. Their order is always the same. Whoever writes the daily
// rows takes them in it, so two kills at once wait for each other and never
// deadlock.
func killCredits(k db.Kill, attackers []db.ListKillInvolvementRow) []killSide {
	victim := killEntities(k.VictimCharacterID, k.VictimCorporationID, k.VictimAllianceID)
	var sides []killSide
	for _, e := range victim {
		sides = append(sides, killSide{e, true})
	}
	if !k.Npc {
		for _, a := range attackers {
			for _, e := range killEntities(a.CharacterID, a.CorporationID, a.AllianceID) {
				if !slices.Contains(victim[:], e) {
					sides = append(sides, killSide{e, false})
				}
			}
		}
	}
	sides = slices.DeleteFunc(sides, func(s killSide) bool { return s.id <= 0 })
	slices.SortFunc(sides, func(a, b killSide) int {
		return cmp.Or(cmp.Compare(a.kind, b.kind), cmp.Compare(a.id, b.id))
	})
	return slices.Compact(sides)
}

// killDay is the EVE day a kill counts in.
func killDay(k db.Kill) time.Time { return k.KillmailTime.UTC().Truncate(24 * time.Hour) }

// foldKillStats folds one stored public kill into the daily
// entity aggregates exactly once: the fold claims the kill's row in
// kill_stats_pending in the same transaction as the aggregates, so
// the ingest fold, the pricing pass and the maintenance sweep can
// never count a kill twice, and a kill no one queued is never
// counted here. Feed rows land either way.
func (app *Application) foldKillStats(ctx context.Context, killmailID int64) error {
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	k, err := q.GetKillForUpdate(ctx, killmailID)
	if err != nil {
		return err
	}
	attackers, err := q.ListKillInvolvement(ctx, killmailID)
	if err != nil {
		return err
	}
	ships, err := q.ListKillAttackerShips(ctx, killmailID)
	if err != nil {
		return err
	}
	// The daily aggregates count a claimed public kill only: a
	// private kill gets its feed rows (its owner's pages read
	// them) and nothing else until it turns public and is queued.
	counting := false
	if k.Public {
		n, err := q.ClaimKillStatsPending(ctx, killmailID)
		if err != nil {
			return err
		}
		counting = n > 0
	}
	value, day, sides := killValueOf(k), killDay(k), killCredits(k, attackers)
	credited := map[killEntityRef]bool{}
	for _, s := range sides {
		if err := q.InsertKillEntityFeed(ctx, db.InsertKillEntityFeedParams{
			Kind: s.kind, EntityID: s.id, KillmailTime: k.KillmailTime, KillmailID: killmailID, Solo: k.Solo, Value: value,
		}); err != nil {
			return err
		}
		if !counting {
			continue
		}
		p := db.ApplyKillEntityDailyParams{Day: day, Kind: s.kind, EntityID: s.id}
		if s.lost {
			p.Losses, p.IskLost = 1, value
		} else {
			p.Kills, p.IskKilled, p.BiggestKillmailID, p.BiggestValue = 1, value, killmailID, value
			if k.Solo {
				p.Solo = 1
			}
			credited[s.killEntityRef] = true
		}
		if err := q.ApplyKillEntityDaily(ctx, p); err != nil {
			return err
		}
		if s.lost && k.ShipTypeID > 0 {
			if err := q.ApplyKillEntityDailyShip(ctx, db.ApplyKillEntityDailyShipParams{Day: day, Kind: s.kind, EntityID: s.id, ShipTypeID: k.ShipTypeID, Lost: 1}); err != nil {
				return err
			}
		}
		if !s.lost && k.SystemID > 0 {
			if err := q.ApplyKillEntityDailySystem(ctx, db.ApplyKillEntityDailySystemParams{Day: day, Kind: s.kind, EntityID: s.id, SystemID: k.SystemID}); err != nil {
				return err
			}
		}
	}
	type flown struct {
		killEntityRef
		ship int64
	}
	seen := map[flown]bool{}
	for _, a := range ships {
		for _, e := range killEntities(a.CharacterID, a.CorporationID, a.AllianceID) {
			f := flown{e, a.ShipTypeID}
			if f.ship <= 0 || !credited[e] || seen[f] {
				continue
			}
			seen[f] = true
			if err := q.ApplyKillEntityDailyShip(ctx, db.ApplyKillEntityDailyShipParams{Day: day, Kind: e.kind, EntityID: e.id, ShipTypeID: f.ship, Flown: 1}); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if counting {
		for _, s := range sides {
			app.killLive.noteEntityStats(s.kind, s.id)
		}
	}
	return nil
}

// setKillValue stores a kill's priced value with the prices of its lines,
// in its lists too, and moves a counted kill's ISK in the daily aggregates
// from the old value to the new one: all of it or nothing. It holds the
// kill as the fold does, so neither works from a value the other is
// changing.
func (app *Application) setKillValue(ctx context.Context, p db.SetKillValueParams, lines db.InsertKillLinePricesParams) error {
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	k, err := q.GetKillForUpdate(ctx, p.KillmailID)
	if err != nil {
		return err
	}
	if _, err := q.PruneKillLinePrices(ctx, []int64{p.KillmailID}); err != nil {
		return err
	}
	if len(lines.TypeIds) > 0 {
		if err := q.InsertKillLinePrices(ctx, lines); err != nil {
			return err
		}
	}
	if err := q.SetKillValue(ctx, p); err != nil {
		return err
	}
	if err := q.SetKillEntityFeedValue(ctx, db.SetKillEntityFeedValueParams{KillmailID: p.KillmailID, Value: p.ValueOurs}); err != nil {
		return err
	}
	if err := adjustKillStatsValue(ctx, q, k, p.ValueOurs); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// adjustKillStatsValue moves a counted kill's ISK: destroyed for the
// attackers the fold credited, lost for the victim. A kill still queued
// (or private) is left alone: its fold counts the new value. A raised
// value can become the day's biggest kill, and a lowered one can lose
// that place.
func adjustKillStatsValue(ctx context.Context, q *db.Queries, k db.Kill, value float64) error {
	delta := value - killValueOf(k)
	if delta == 0 || !k.Public {
		return nil
	}
	if queued, err := q.KillStatsQueued(ctx, k.KillmailID); err != nil || queued {
		return err
	}
	attackers, err := q.ListKillInvolvement(ctx, k.KillmailID)
	if err != nil {
		return err
	}
	day := killDay(k)
	for _, s := range killCredits(k, attackers) {
		p := db.ApplyKillEntityDailyParams{Day: day, Kind: s.kind, EntityID: s.id}
		if s.lost {
			p.IskLost = delta
		} else {
			p.IskKilled, p.BiggestKillmailID, p.BiggestValue = delta, k.KillmailID, value
		}
		if err := q.ApplyKillEntityDaily(ctx, p); err != nil {
			return err
		}
		if !s.lost && delta < 0 {
			if err := q.RefreshKillEntityDailyBiggest(ctx, db.RefreshKillEntityDailyBiggestParams{Day: day, Kind: s.kind, EntityID: s.id, KillmailID: k.KillmailID}); err != nil {
				return err
			}
		}
	}
	return nil
}

// backfillKillStats is the maintenance sweep: queued public kills
// whose fold did not run at ingest (pricing failed, or the kill
// turned public later) are folded here, in the background, never at
// render.
func (app *Application) backfillKillStats(ctx context.Context) {
	ids, err := app.queries.ListKillStatsPending(ctx, killStatsSweepBatch)
	if err != nil {
		logging.Errorf("killboard stats: list queued kills: %v", err)
		return
	}
	for _, id := range ids {
		if err := app.foldKillStats(ctx, id); err != nil {
			logging.Warnf("killboard stats: fold kill %d: %v", id, err)
		}
	}
	if len(ids) > 0 {
		logging.Infof("killboard stats: folded %d stored kills", len(ids))
	}
}

// refreshKillboardHeadline recomputes the board headline and its
// top lists from the last day of kills, in the worker pass. The
// render path reads only the stored rows this writes.
func (app *Application) refreshKillboardHeadline(ctx context.Context) {
	now := time.Now().UTC()
	day := now.Add(-24 * time.Hour)
	st, err := app.queries.GetKillStats(ctx, db.GetKillStatsParams{HourAgo: now.Add(-time.Hour), DayAgo: day})
	if err != nil {
		logging.Errorf("killboard stats: headline stats: %v", err)
		return
	}
	var biggest int64
	if k, err := app.queries.GetBiggestKill(ctx, day); err == nil {
		biggest = k.KillmailID
	}
	if err := app.queries.UpsertKillboardHeadline(ctx, db.UpsertKillboardHeadlineParams{
		KillsHour: st.KillsHour, KillsDay: st.KillsDay, IskDay: st.IskDay, BiggestKillmailID: biggest, ComputedAt: now,
	}); err != nil {
		logging.Errorf("killboard stats: store headline: %v", err)
		return
	}
	store := func(kind string, ids []int64, kills []int64, isk []float64) {
		if _, err := app.queries.ReplaceKillboardTop(ctx, db.ReplaceKillboardTopParams{Kind: kind, EntityIds: ids, KillsList: kills, IskList: isk}); err != nil {
			logging.Errorf("killboard stats: store top %s: %v", kind, err)
		}
	}
	if rows, err := app.queries.TopKillerAlliances(ctx, db.TopKillerAlliancesParams{Since: day, MaxRows: 8}); err == nil {
		ids, ks, vs := make([]int64, 0, len(rows)), make([]int64, 0, len(rows)), make([]float64, 0, len(rows))
		for _, r := range rows {
			ids, ks, vs = append(ids, r.AllianceID), append(ks, r.Kills), append(vs, r.Isk)
		}
		store("alliance", ids, ks, vs)
	}
	if rows, err := app.queries.TopShipsLost(ctx, db.TopShipsLostParams{Since: day, MaxRows: 8}); err == nil {
		ids, ks, vs := make([]int64, 0, len(rows)), make([]int64, 0, len(rows)), make([]float64, 0, len(rows))
		for _, r := range rows {
			ids, ks, vs = append(ids, r.ShipTypeID), append(ks, r.Losses), append(vs, 0)
		}
		store("ship", ids, ks, vs)
	}
	if rows, err := app.queries.TopKillSystems(ctx, db.TopKillSystemsParams{Since: day, MaxRows: 8}); err == nil {
		ids, ks, vs := make([]int64, 0, len(rows)), make([]int64, 0, len(rows)), make([]float64, 0, len(rows))
		for _, r := range rows {
			ids, ks, vs = append(ids, r.SystemID), append(ks, r.Kills), append(vs, 0)
		}
		store("system", ids, ks, vs)
	}
}

// killEntityBiggest reads an entity's most valuable kill in a
// window from the stored daily aggregates. When until is non-zero,
// both ends of the UTC date range are bounded.
func (app *Application) killEntityBiggest(ctx context.Context, names *killNames, kind string, id int64, since, until time.Time) *killRow {
	var (
		big int64
		err error
	)
	if !until.IsZero() {
		big, err = app.queries.GetKillEntityBiggestRange(ctx, db.GetKillEntityBiggestRangeParams{Kind: kind, EntityID: id, Since: since, Until: until})
	} else {
		big, err = app.queries.GetKillEntityBiggest(ctx, db.GetKillEntityBiggestParams{Kind: kind, EntityID: id, Since: since})
	}
	if err != nil || big <= 0 {
		return nil
	}
	k, err := app.queries.GetPublicKill(ctx, big)
	if err != nil {
		return nil
	}
	return scopedBiggestRow(names, k)
}

// killEntityTop reads an entity's top ships flown, ships lost and
// systems from the stored daily aggregates. When until is non-zero,
// both ends of the UTC date range are bounded.
func (app *Application) killEntityTop(ctx context.Context, names *killNames, kind string, id int64, since, until time.Time) killboardTop {
	var top killboardTop
	if !until.IsZero() {
		if rows, err := app.queries.ListKillEntityTopShipsRange(ctx, db.ListKillEntityTopShipsRangeParams{Kind: kind, EntityID: id, Since: since, Until: until, MaxRows: 8}); err == nil {
			for _, r := range rows {
				if r.Flown > 0 {
					top.TopShips = append(top.TopShips, killTopRow{ID: r.ShipTypeID, Name: names.typeName(r.ShipTypeID), Count: r.Flown})
				}
			}
		}
		if rows, err := app.queries.ListKillEntityShipsLostRange(ctx, db.ListKillEntityShipsLostRangeParams{Kind: kind, EntityID: id, Since: since, Until: until, MaxRows: 8}); err == nil {
			for _, r := range rows {
				top.Ships = append(top.Ships, killTopRow{ID: r.ShipTypeID, Name: names.typeName(r.ShipTypeID), Count: r.Lost})
			}
		}
		if rows, err := app.queries.ListKillEntityTopSystemsRange(ctx, db.ListKillEntityTopSystemsRangeParams{Kind: kind, EntityID: id, Since: since, Until: until, MaxRows: 8}); err == nil {
			for _, r := range rows {
				s := names.system(r.SystemID)
				sec, tier := secRound(s.Security)
				top.Systems = append(top.Systems, killTopRow{ID: r.SystemID, Name: s.Name, Count: r.N, Note: sec, Tier: tier})
			}
		}
		return top
	}
	if rows, err := app.queries.ListKillEntityTopShips(ctx, db.ListKillEntityTopShipsParams{Kind: kind, EntityID: id, Since: since, MaxRows: 8}); err == nil {
		for _, r := range rows {
			if r.Flown > 0 {
				top.TopShips = append(top.TopShips, killTopRow{ID: r.ShipTypeID, Name: names.typeName(r.ShipTypeID), Count: r.Flown})
			}
		}
	}
	if rows, err := app.queries.ListKillEntityShipsLost(ctx, db.ListKillEntityShipsLostParams{Kind: kind, EntityID: id, Since: since, MaxRows: 8}); err == nil {
		for _, r := range rows {
			top.Ships = append(top.Ships, killTopRow{ID: r.ShipTypeID, Name: names.typeName(r.ShipTypeID), Count: r.Lost})
		}
	}
	if rows, err := app.queries.ListKillEntityTopSystems(ctx, db.ListKillEntityTopSystemsParams{Kind: kind, EntityID: id, Since: since, MaxRows: 8}); err == nil {
		for _, r := range rows {
			s := names.system(r.SystemID)
			sec, tier := secRound(s.Security)
			top.Systems = append(top.Systems, killTopRow{ID: r.SystemID, Name: s.Name, Count: r.N, Note: sec, Tier: tier})
		}
	}
	return top
}
