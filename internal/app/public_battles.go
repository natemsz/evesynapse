package app

// ---------------------------------------------------------------------------
// Battle reports: battles found in the public killmails.
//
// Only killmails anyone can see go in, so a report is public to everyone.
// An awox (killmailFull.awox) is no part of a battle and stays out.
// Fight analysis (battle_*.go) is one pilot's own, from game logs, and a
// fleet report (fleet_report*.go) is a group's; neither feeds this one.
//
// Every public kill puts its system in a queue (queueBattle). The worker
// looks at a system half an hour after the first of the new kills, when
// the late killmails are in, finds which kills belong together (package
// battle), and stores each battle as one compressed row. Pages read that
// row and add nothing up. A killmail that comes later queues its system
// again, and only the battles around it are rebuilt.
// ---------------------------------------------------------------------------

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	goccyjson "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5"

	"evesynapse/internal/battle"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

const (
	// battleSettle is how long after its last kill a battle is over: the
	// longest pause a battle can have, and a quarter of an hour for late
	// killmails, which is when nearly all of them are in.
	battleSettle = battle.MaxGap + 15*time.Minute
	// A battle still going after battleEarly gets its page before the
	// end, brought up to date every battleRecheck.
	battleEarly   = 45 * time.Minute
	battleRecheck = 10 * time.Minute
	// battleReach is how far around the new kills to look for the start
	// and the end of the battle they are in.
	battleReach = 36 * time.Hour
	// battleFresh is how old a kill may be to queue its system. Older
	// ones come from a pilot's history, which holds that pilot's kills
	// and not the battle's.
	battleFresh = 3 * 24 * time.Hour
	// battlesPerPass is how many systems one worker pass looks at.
	battlesPerPass = 200
)

// queueBattle notes a new public kill for the next look at its system.
func queueBattle(ctx context.Context, q *db.Queries, system int64, at, now time.Time) error {
	if now.Sub(at) > battleFresh {
		return nil
	}
	due := at.Add(battleSettle)
	if soon := now.Add(5 * time.Minute); due.Before(soon) {
		due = soon
	}
	return q.QueueBattleSystem(ctx, db.QueueBattleSystemParams{SystemID: system, FromTime: at, ToTime: at, DueAt: due})
}

// refreshBattles is the worker's pass: the systems that are due, then one
// more day of the past while the backfill runs.
func (app *Application) refreshBattles(ctx context.Context, now time.Time) {
	due, err := app.queries.TakeDueBattleSystems(ctx, db.TakeDueBattleSystemsParams{Now: now, MaxRows: battlesPerPass})
	if err != nil {
		logging.Errorf("battles: read the queue: %v", err)
		return
	}
	var seen []int64
	for _, d := range due {
		ids, err := app.buildBattles(ctx, d.SystemID, d.FromTime, d.ToTime, now)
		if err != nil {
			logging.Errorf("battles: system %d: %v", d.SystemID, err)
			app.requeueBattle(ctx, d.SystemID, d.FromTime, d.ToTime, now.Add(battleRecheck))
			continue
		}
		seen = append(seen, ids...)
	}
	// The pilots' names, so the page has them when it is first opened.
	app.resolveEntityNames(ctx, seen)
	app.backfillBattles(ctx, now)
}

func (app *Application) requeueBattle(ctx context.Context, system int64, from, to, due time.Time) {
	if err := app.queries.QueueBattleSystem(ctx, db.QueueBattleSystemParams{SystemID: system, FromTime: from, ToTime: to, DueAt: due}); err != nil {
		logging.Errorf("battles: queue system %d: %v", system, err)
	}
}

// battleSpan widens from..to over times until a quiet spell longer than
// a battle's longest pause lies on each side.
func battleSpan(times []time.Time, from, to time.Time) (time.Time, time.Time) {
	for i := len(times) - 1; i >= 0; i-- {
		if t := times[i]; t.Before(from) {
			if from.Sub(t) > battle.MaxGap {
				break
			}
			from = t
		}
	}
	for _, t := range times {
		if t.After(to) {
			if t.Sub(to) > battle.MaxGap {
				break
			}
			to = t
		}
	}
	return from, to
}

// buildBattles finds and stores the battles around from..to in one
// system. It returns who fought in them, for their names.
func (app *Application) buildBattles(ctx context.Context, system int64, from, to, now time.Time) ([]int64, error) {
	times, err := app.queries.ListSystemKillTimes(ctx, db.ListSystemKillTimesParams{
		SystemID: system, FromTime: from.Add(-battleReach), ToTime: to.Add(battleReach)})
	if err != nil {
		return nil, fmt.Errorf("kill times: %w", err)
	}
	from, to = battleSpan(times, from, to)
	n := 0
	for _, t := range times {
		if !t.Before(from) && !t.After(to) {
			n++
		}
	}
	if n < battle.MinKills {
		return nil, nil
	}
	kills, ids, region, unpriced, err := app.loadBattleKills(ctx, system, from, to)
	if err != nil {
		return nil, err
	}
	var built []*builtBattle
	waiting := map[int64]bool{} // kills of battles it is too early for
	next := time.Time{}         // when to look again
	again := func(at time.Time) {
		if soon := now.Add(time.Minute); at.Before(soon) {
			at = soon
		}
		if next.IsZero() || at.Before(next) {
			next = at
		}
	}
	since := to
	for _, c := range battle.Split(kills) {
		start, end := c[0].At, c[len(c)-1].At
		over := !end.Add(battleSettle).After(now)
		if !over {
			since = earlier(since, start)
			if now.Sub(start) < battleEarly {
				again(earlier(end.Add(battleSettle), start.Add(battleEarly)))
				for _, k := range c {
					waiting[k.ID] = true
				}
				continue
			}
			again(earlier(end.Add(battleSettle), now.Add(battleRecheck)))
		}
		r, ok := battle.Build(c, app.battleShipRank)
		if !ok {
			continue
		}
		b := &builtBattle{report: r, settled: over}
		for _, k := range c {
			b.kills = append(b.kills, k.ID)
			if unpriced[k.ID] && now.Sub(end) < battleFresh {
				since = earlier(since, start)
				again(now.Add(battleRecheck))
			}
		}
		built = append(built, b)
	}
	if !next.IsZero() {
		app.requeueBattle(ctx, system, since, to, next)
	}
	if err := app.storeBattles(ctx, system, region, ids, waiting, built, now); err != nil {
		return nil, err
	}
	var who []int64
	for _, b := range built {
		for _, p := range b.report.Pilots {
			who = append(who, p.Character, p.Corporation, p.Alliance)
		}
	}
	return who, nil
}

func earlier(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// loadBattleKills reads a system's kills with their attackers. ids has the
// awoxes too, so a report that once held some gives them up.
func (app *Application) loadBattleKills(ctx context.Context, system int64, from, to time.Time) (kills []battle.Kill, ids []int64, region int64, unpriced map[int64]bool, err error) {
	rows, err := app.queries.ListKillsForBattles(ctx, db.ListKillsForBattlesParams{SystemID: system, FromTime: from, ToTime: to})
	if err != nil {
		return nil, nil, 0, nil, fmt.Errorf("kills: %w", err)
	}
	attackers, err := app.queries.ListAttackersForBattles(ctx, db.ListAttackersForBattlesParams{SystemID: system, FromTime: from, ToTime: to})
	if err != nil {
		return nil, nil, 0, nil, fmt.Errorf("attackers: %w", err)
	}
	at := make(map[int64]int, len(rows))
	kills = make([]battle.Kill, 0, len(rows))
	unpriced = map[int64]bool{}
	for _, r := range rows {
		region = r.RegionID
		ids = append(ids, r.KillmailID)
		if r.Awox {
			continue
		}
		at[r.KillmailID] = len(kills)
		kills = append(kills, battle.Kill{ID: r.KillmailID, At: r.KillmailTime, Value: r.ValueOurs.Float64, Victim: battle.Party{
			Character: r.VictimCharacterID, Corporation: r.VictimCorporationID, Alliance: r.VictimAllianceID,
			Ship: r.ShipTypeID, Damage: r.DamageTaken}})
		if !r.ValueOurs.Valid {
			unpriced[r.KillmailID] = true
		}
	}
	for _, a := range attackers {
		if i, ok := at[a.KillmailID]; ok {
			kills[i].Attackers = append(kills[i].Attackers, battle.Party{Character: a.CharacterID, Corporation: a.CorporationID,
				Alliance: a.AllianceID, Ship: a.ShipTypeID, Damage: a.DamageDone, FinalBlow: a.FinalBlow})
		}
	}
	return kills, ids, region, unpriced, nil
}

func (app *Application) battleShipRank(ship int64) int {
	t, _ := app.sdeType(ship)
	g, _ := app.sdeGroup(t.GroupID)
	return battle.Rank(t.GroupID, g.CategoryID)
}

func (app *Application) battleShipClass(ship int64) (name string, order int) {
	t, _ := app.sdeType(ship)
	g, _ := app.sdeGroup(t.GroupID)
	return battle.Class(t.GroupID, g.CategoryID)
}

// builtBattle is a battle about to be stored.
type builtBattle struct {
	report  *battle.Report
	kills   []int64
	settled bool
	id      int64
}

// battleSideBrief is what a list shows of one side.
type battleSideBrief struct {
	Groups []battle.Group `json:"g"` // the largest, at most battleBriefGroups
	More   int            `json:"m,omitempty"`
	Pilots int            `json:"p"`
	Lost   int            `json:"n"`
	Value  float64        `json:"v"`
}

const battleBriefGroups = 3

func battleBrief(r *battle.Report) []battleSideBrief {
	out := make([]battleSideBrief, len(r.Sides))
	for i, s := range r.Sides {
		b := battleSideBrief{Pilots: s.Pilots, Lost: s.Lost, Value: s.Value}
		for n, g := range s.Groups {
			if n == battleBriefGroups {
				b.More = len(s.Groups) - n
				break
			}
			b.Groups = append(b.Groups, g.Group)
		}
		out[i] = b
	}
	return out
}

// storeBattles writes the battles built from the kills in ids. A battle
// already stored keeps its address: the new one that holds the most of
// its kills takes it over. An old one that nothing takes over was part of
// another battle all along, and its address leads there.
func (app *Application) storeBattles(ctx context.Context, system, region int64, ids []int64, waiting map[int64]bool, built []*builtBattle, now time.Time) error {
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	held, err := q.ListBattleOfKills(ctx, ids)
	if err != nil {
		return fmt.Errorf("stored battles: %w", err)
	}
	if len(held) == 0 && len(built) == 0 {
		return nil
	}
	was := make(map[int64]int64, len(held))
	keep := map[int64]bool{} // battles to leave alone or already taken over
	for _, h := range held {
		was[h.KillmailID] = h.BattleID
		if waiting[h.KillmailID] {
			keep[h.BattleID] = true
		}
	}
	type claim struct {
		old    int64
		by     *builtBattle
		shared int
	}
	var claims []claim
	for _, b := range built {
		shared := map[int64]int{}
		for _, k := range b.kills {
			if old := was[k]; old != 0 {
				shared[old]++
			}
		}
		for old, n := range shared {
			claims = append(claims, claim{old, b, n})
		}
	}
	slices.SortFunc(claims, func(a, b claim) int { return cmp.Or(b.shared-a.shared, cmp.Compare(a.old, b.old)) })
	for _, c := range claims {
		if c.by.id == 0 && !keep[c.old] {
			c.by.id = c.old
			keep[c.old] = true
		}
	}
	for _, b := range built {
		if err := storeBattle(ctx, q, system, region, b, now); err != nil {
			return err
		}
	}
	for _, c := range claims {
		if !keep[c.old] {
			keep[c.old] = true
			if err := q.MoveBattle(ctx, db.MoveBattleParams{OldID: c.old, BattleID: c.by.id}); err != nil {
				return fmt.Errorf("move battle %d: %w", c.old, err)
			}
			if err := q.DeleteBattle(ctx, c.old); err != nil {
				return fmt.Errorf("drop battle %d: %w", c.old, err)
			}
		}
	}
	for _, old := range was {
		if !keep[old] {
			keep[old] = true
			if err := q.DeleteBattle(ctx, old); err != nil {
				return fmt.Errorf("drop battle %d: %w", old, err)
			}
		}
	}
	return tx.Commit(ctx)
}

func storeBattle(ctx context.Context, q *db.Queries, system, region int64, b *builtBattle, now time.Time) error {
	r := b.report
	sides, err := json.Marshal(battleBrief(r))
	if err != nil {
		return err
	}
	body, err := goccyjson.Marshal(r)
	if err != nil {
		return err
	}
	body = compressKillDetail(body)
	pilots, value := 0, 0.0
	for _, s := range r.Sides {
		pilots += s.Pilots
		value += s.Value
	}
	if b.id == 0 {
		b.id, err = q.InsertBattle(ctx, db.InsertBattleParams{SystemID: system, RegionID: region, StartedAt: r.Start, EndedAt: r.End,
			Kills: int32(len(r.Losses)), Pilots: int32(pilots), Value: value, Settled: b.settled, BuiltAt: now, Sides: sides, Who: whoFought(r), Body: body})
	} else {
		err = q.UpdateBattle(ctx, db.UpdateBattleParams{ID: b.id, StartedAt: r.Start, EndedAt: r.End,
			Kills: int32(len(r.Losses)), Pilots: int32(pilots), Value: value, Settled: b.settled, BuiltAt: now, Sides: sides, Who: whoFought(r), Body: body})
		if err == nil {
			err = q.DropBattleKills(ctx, db.DropBattleKillsParams{BattleID: b.id, KillmailIds: b.kills})
		}
	}
	if err != nil {
		return fmt.Errorf("store battle: %w", err)
	}
	if err := q.SetBattleKills(ctx, db.SetBattleKillsParams{KillmailIds: b.kills, BattleID: b.id}); err != nil {
		return fmt.Errorf("store the kills of battle %d: %w", b.id, err)
	}
	return nil
}

// whoFought is every pilot, corporation and alliance of a battle, once.
func whoFought(r *battle.Report) []int64 {
	who := make([]int64, 0, 3*len(r.Pilots))
	for _, p := range r.Pilots {
		who = append(who, p.Character, p.Corporation, p.Alliance)
	}
	slices.Sort(who)
	who = slices.Compact(who)
	if len(who) > 0 && who[0] == 0 {
		who = who[1:]
	}
	return who
}

// The backfill walks the past a day at a time, the newest first, until it
// reaches the first day the public stream was followed all day. Raising
// battleFormat walks it again, which rebuilds every battle in place.
const (
	battleFormat           = 2
	siteSettingBattlesPast = "battles_backfill"
	// battleWholeDay is the fewest public kills of a day the stream was
	// followed through. New Eden has about 10,000.
	battleWholeDay = 2000
	battlePastDays = 120
)

type battlePast struct {
	Format int       `json:"format"`
	Next   time.Time `json:"next"`  // the day to do next
	First  time.Time `json:"first"` // the last day to do
}

func (app *Application) backfillBattles(ctx context.Context, now time.Time) {
	var p battlePast
	row, err := app.queries.GetSiteSetting(ctx, siteSettingBattlesPast)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return
	}
	if err != nil || json.Unmarshal([]byte(row.Value), &p) != nil || p.Format != battleFormat {
		today := now.Truncate(24 * time.Hour)
		first, err := app.firstWholeKillDay(ctx, today)
		if err != nil {
			logging.Errorf("battles: count the past: %v", err)
			return
		}
		p = battlePast{Format: battleFormat, Next: today, First: first}
	} else if p.Next.Before(p.First) {
		return
	}
	// A day reaches back far enough to hold a battle across midnight whole:
	// the kills before it, too few to count as a day's own, are a pause apart.
	from, to := p.Next.Add(-battle.MinKills*battle.MaxGap), p.Next.Add(24*time.Hour)
	if err := app.queries.MarkAwoxKills(ctx, db.MarkAwoxKillsParams{FromTime: from, ToTime: to}); err != nil {
		logging.Errorf("battles: mark the awoxes of %s: %v", p.Next.Format(time.DateOnly), err)
		return
	}
	systems, err := app.queries.ListBattleSystemsOfDay(ctx, db.ListBattleSystemsOfDayParams{
		FromTime: from, ToTime: to, MinKills: battle.MinKills})
	if err != nil {
		logging.Errorf("battles: systems of %s: %v", p.Next.Format(time.DateOnly), err)
		return
	}
	for _, d := range systems {
		if _, err := app.buildBattles(ctx, d.SystemID, d.FromTime, d.ToTime, now); err != nil {
			logging.Errorf("battles: system %d on %s: %v", d.SystemID, p.Next.Format(time.DateOnly), err)
			return
		}
	}
	p.Next = p.Next.Add(-24 * time.Hour)
	if v, err := json.Marshal(p); err == nil {
		app.putSiteSetting(ctx, siteSettingBattlesPast, string(v))
	}
	if p.Next.Before(p.First) {
		logging.Infof("battles: the past is done, back to %s", p.First.Format(time.DateOnly))
	}
}

// firstWholeKillDay is the earliest day before today with no gap in the
// public kills after it; tomorrow when yesterday was not whole.
func (app *Application) firstWholeKillDay(ctx context.Context, today time.Time) (time.Time, error) {
	days, err := app.queries.CountPublicKillsByDay(ctx, db.CountPublicKillsByDayParams{
		FromTime: today.Add(-battlePastDays * 24 * time.Hour), ToTime: today})
	if err != nil {
		return today, err
	}
	first := today
	for _, d := range days {
		if d.Kills < battleWholeDay || !d.Day.Equal(first.Add(-24*time.Hour)) {
			break
		}
		first = d.Day
	}
	return first, nil
}
