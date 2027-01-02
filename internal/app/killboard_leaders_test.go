package app

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
)

// TestKillLeaders: a period's ranks add up its days' totals, the 24
// hours rank the rolling window, and padding never counts: a loss
// under 1M ISK, a ship its own pilot helped kill, and a kill inside
// one player corporation.
func TestKillLeaders(t *testing.T) {
	app, _, _ := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := app.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	now := time.Now().UTC()
	today := now.Truncate(24 * time.Hour)
	exec(`INSERT INTO sde_systems (system_id, name, region_id, constellation_id, security) VALUES (30004759, '1DQ1-A', 10000060, 20000696, -0.38)`)
	kill := func(id int64, at time.Time, victim, victimCorp int64, value float64, attackers ...[2]int64) {
		t.Helper()
		exec(`INSERT INTO kills (killmail_id, killmail_time, system_id, region_id, victim_character_id, victim_corporation_id, victim_alliance_id, ship_type_id, attacker_count, source, public, ingested_at, value_ours)
			VALUES ($1, $2, 30004759, 10000060, $3, $4, 99000009, 587, $5, 'zkill', true, $2, $6)`, id, at, victim, victimCorp, len(attackers), value)
		for i, a := range attackers {
			exec(`INSERT INTO kill_attackers (killmail_id, seq, character_id, corporation_id, alliance_id, ship_type_id, final_blow) VALUES ($1, $2, $3, $4, 99000001, 626, $5)`,
				id, i, a[0], a[1], i == 0)
		}
	}
	const pilot, corp = 91000001, 98000001
	kill(1, now.Add(-time.Hour), 92000001, 98000009, 5e8, [2]int64{pilot, corp})
	kill(2, today.AddDate(0, 0, -3).Add(12*time.Hour), 92000002, 98000009, 2e8, [2]int64{pilot, corp})
	kill(3, now.Add(-2*time.Hour), 92000003, 98000009, 5e5, [2]int64{pilot, corp})                               // padding: an empty hull
	kill(4, now.Add(-3*time.Hour), 92000004, 98000009, 3e8, [2]int64{pilot, corp}, [2]int64{92000004, 98000009}) // padding: its own pilot shot it
	kill(5, now.Add(-4*time.Hour), 92000005, corp, 3e8, [2]int64{pilot, corp})                                   // padding: inside one corporation

	week, day := killLeaderPeriods[1], killLeaderPeriods[0]
	for d := range 7 {
		from := today.AddDate(0, 0, -d)
		until := from.Add(24 * time.Hour)
		if d == 0 {
			until = now
		}
		if _, err := app.totalKillLeaders(ctx, from, from, until); err != nil {
			t.Fatal(err)
		}
	}
	days := make([]time.Time, 7)
	for d := range days {
		days[d] = today.AddDate(0, 0, -d)
	}
	if err := app.rankKillLeaders(ctx, week, days, days[6], now, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := app.totalKillLeaders(ctx, killLeadersRolling, now.Add(-24*time.Hour), now); err != nil {
		t.Fatal(err)
	}
	if err := app.rankKillLeaders(ctx, day, []time.Time{killLeadersRolling}, now.Add(-24*time.Hour), now, 0); err != nil {
		t.Fatal(err)
	}

	board := func(period, kind string, id int64, b string) []db.ListKillLeadersRow {
		t.Helper()
		rows, err := app.queries.ListKillLeaders(ctx, db.ListKillLeadersParams{Period: period, ScopeKind: kind, ScopeID: id, Board: b, MaxRows: 10})
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	if rows := board("week", "", 0, "character"); len(rows) != 1 || rows[0].EntityID != pilot || rows[0].Kills != 2 || rows[0].Isk != 7e8 {
		t.Fatalf("week's pilots: %+v; want the pilot with 2 kills, 700M ISK (padding left out)", rows)
	}
	if rows := board("week", "corporation", corp, "character"); len(rows) != 1 || rows[0].Kills != 2 {
		t.Fatalf("week's corporation members: %+v; want the pilot with 2 kills", rows)
	}
	if rows := board("week", "", 0, "kill"); len(rows) != 2 || rows[0].EntityID != 1 {
		t.Fatalf("week's biggest kills: %+v; want kills 1 then 2", rows)
	}
	if rows := board("day", "", 0, "character"); len(rows) != 1 || rows[0].Kills != 1 || rows[0].Isk != 5e8 {
		t.Fatalf("24 hours' pilots: %+v; want the pilot with 1 kill, 500M ISK", rows)
	}

	// Totals and ranks merge: a run over unchanged kills
	// writes no row again, and after a new kill the merged tables equal
	// a rebuild from empty.
	rerun := func(at time.Time) {
		t.Helper()
		for d := range 7 {
			from := today.AddDate(0, 0, -d)
			until := from.Add(24 * time.Hour)
			if d == 0 {
				until = at
			}
			if _, err := app.totalKillLeaders(ctx, from, from, until); err != nil {
				t.Fatal(err)
			}
		}
		if err := app.rankKillLeaders(ctx, week, days, days[6], at, 0); err != nil {
			t.Fatal(err)
		}
	}
	const tuples = `SELECT 't', ctid::text, xmin::text FROM kill_leaders_totals UNION ALL SELECT 'r', ctid::text, xmin::text FROM kill_leaders ORDER BY 1, 2`
	const contents = `SELECT 't', day::text, board::text, scope::text, scope_id::text, entity_id::text, kills::text, solo::text, isk::text, '', '' FROM kill_leaders_totals
		UNION ALL SELECT 'r', period, scope_kind, scope_id::text, board, entity_id::text, kills::text, solo::text, isk::text, rank_kills::text, rank_isk::text FROM kill_leaders
		ORDER BY 1, 2, 3, 4, 5, 6`
	before := tableRows(t, app.db, tuples)
	rerun(now)
	if after := tableRows(t, app.db, tuples); !sameRows(before, after) {
		t.Fatalf("an unchanged run wrote kill leader rows again:\nbefore %v\nafter  %v", before, after)
	}
	kill(6, now.Add(-30*time.Minute), 92000006, 98000009, 4e8, [2]int64{91000002, 98000002})
	rerun(now)
	merged := tableRows(t, app.db, contents)
	exec(`DELETE FROM kill_leaders_totals WHERE day <> DATE '1970-01-01'`)
	exec(`DELETE FROM kill_leaders WHERE period = 'week'`)
	rerun(now)
	if fromEmpty := tableRows(t, app.db, contents); !sameRows(merged, fromEmpty) {
		t.Fatalf("merge differs from a rebuild from empty:\nmerged     %v\nfrom empty %v", merged, fromEmpty)
	}
}

// TestKillLeadersAllTime: all time is the archive's figures plus every day
// after them, each counted once, also when a day leaves the kept thirty.
func TestKillLeadersAllTime(t *testing.T) {
	app, _, _ := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := app.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	const pilot, corp = 91000001, 98000001
	today := time.Now().UTC().Truncate(24 * time.Hour)
	ago := func(days int) time.Time { return today.AddDate(0, 0, -days) }
	exec(`INSERT INTO kill_history (through) VALUES ($1)`, ago(33))
	exec(`INSERT INTO kill_leaders_totals (day, board, scope, scope_id, entity_id, kills, solo, isk) VALUES ('1970-01-02', 1, 0, 0, $1, 1000, 10, 1e12)`, pilot)
	kill := func(id int, day time.Time) {
		t.Helper()
		exec(`INSERT INTO kills (killmail_id, killmail_time, system_id, region_id, victim_character_id, victim_corporation_id, ship_type_id, attacker_count, source, public, ingested_at, value_ours)
			VALUES ($1, $2, 30004759, 10000060, 92000001, 98000009, 587, 1, 'zkill', true, $2, 1e9)`, id, day.Add(12*time.Hour))
		exec(`INSERT INTO kill_attackers (killmail_id, seq, character_id, corporation_id, ship_type_id, final_blow) VALUES ($1, 0, $2, $3, 626, true)`, id, pilot, corp)
		if _, err := app.totalKillLeaders(ctx, day, day, day.Add(24*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	// In the archive's last day, after it but about to leave, and recent.
	kill(1, ago(33))
	kill(2, ago(32))
	kill(3, ago(3))
	allTime := func() int64 {
		t.Helper()
		// A pass does one unit of work: a day's totals or one ranking.
		for range 40 {
			app.refreshKillLeaders(ctx)
		}
		rows, err := app.queries.ListKillLeaders(ctx, db.ListKillLeadersParams{Period: "all", Board: "character", MaxRows: 10})
		if err != nil || len(rows) != 1 {
			t.Fatalf("all time: %+v, %v", rows, err)
		}
		return rows[0].Kills
	}
	if n := allTime(); n != 1002 {
		t.Fatalf("all-time kills = %d; want the archive's 1000 and the two days after it", n)
	}
	// Another day leaves, and all time is the first ranking due after it.
	kill(4, ago(31))
	for range 2 {
		exec(`DELETE FROM kill_leaders_state WHERE period = 'all'`)
		if n := allTime(); n != 1003 {
			t.Fatalf("all-time kills as a day leaves = %d; want 1003", n)
		}
	}
}

// TestPilotScopedIntelAndLeaderboards verifies ?character= scoping on
// Killboard Leaderboards (/intel/kills/top/), Intel Feed (/intel/feed/),
// Intel Workbench (/intel/workbench/), and Fight Analysis (/intel/fights/).
func TestPilotScopedIntelAndLeaderboards(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := app.db.ExecContext(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Alpha")
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Alpha")

	const pilotID = int64(91005555)
	now := time.Now().UTC()
	today := now.Truncate(24 * time.Hour)
	exec(`INSERT INTO sde_regions (region_id, name) VALUES (10000060, 'Delve') ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_systems (system_id, name, region_id, constellation_id, security) VALUES (30004759, '1DQ1-A', 10000060, 20000696, -0.38) ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES (626, 'Vexor', 26, 1, 1), (587, 'Rifter', 25, 1, 1) ON CONFLICT DO NOTHING`)
	app.esi.StoreCharacterName(pilotID, "Target Pilot")

	// Seed kill for pilot leaderboard + stored global leaderboard ranking.
	exec(`INSERT INTO kills (killmail_id, killmail_time, system_id, region_id, victim_character_id, victim_corporation_id, victim_alliance_id, ship_type_id, attacker_count, source, public, ingested_at, value_ours)
		VALUES (7001, $1, 30004759, 10000060, 92000001, 98000009, 99000009, 587, 1, 'zkill', true, $1, 500000000)`, now.Add(-time.Hour))
	exec(`INSERT INTO kill_attackers (killmail_id, seq, character_id, corporation_id, alliance_id, ship_type_id, final_blow)
		VALUES (7001, 0, $1, 98000001, 99000001, 626, true)`, pilotID)
	if _, err := app.totalKillLeaders(ctx, today, today, now); err != nil {
		t.Fatal(err)
	}
	if err := app.rankKillLeaders(ctx, killLeaderPeriods[1], []time.Time{today}, today, now, 0); err != nil {
		t.Fatal(err)
	}

	pid := strconv.FormatInt(pilotID, 10)
	code, body := getPage(t, app, cookie, "/intel/kills/top/?character="+pid)
	if code != http.StatusOK {
		t.Fatalf("GET /intel/kills/top/?character=%s: status %d", pid, code)
	}
	mustContain(t, "pilot leaderboard", body, "Target Pilot", "Ships flown", "Vexor", "Ships destroyed", "Rifter", "1DQ1-A", "Leaderboard standings", "New Eden")

	// Seed intel channel with one report mentioning Target Pilot and one unrelated report.
	chID, err := q.CreateIntelChannel(ctx, db.CreateIntelChannelParams{
		OwnerUserID: user.ID, Name: "Home Intel", CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	if _, err := q.InsertIntelReport(ctx, db.InsertIntelReportParams{
		ChannelID: chID, SystemID: 30004759, AuthorUserID: user.ID, AuthorCharacterID: fixtureCharA,
		Reporter: "Fixture Alpha", Text: "Target Pilot spotted on gate", Source: "web",
		SeenAt: now.Add(-5 * time.Minute), CreatedAt: now.Add(-5 * time.Minute),
	}); err != nil {
		t.Fatalf("insert matching report: %v", err)
	}
	if _, err := q.InsertIntelReport(ctx, db.InsertIntelReportParams{
		ChannelID: chID, SystemID: 30004759, AuthorUserID: user.ID, AuthorCharacterID: fixtureCharA,
		Reporter: "Fixture Alpha", Text: "Unrelated Scout clear", Source: "web",
		SeenAt: now.Add(-4 * time.Minute), CreatedAt: now.Add(-4 * time.Minute),
	}); err != nil {
		t.Fatalf("insert other report: %v", err)
	}
	code, body = getPage(t, app, cookie, "/intel/feed/?character="+pid)
	if code != http.StatusOK {
		t.Fatalf("GET /intel/feed/?character=%s: status %d", pid, code)
	}
	mustContain(t, "pilot feed", body, "Pilot: Target Pilot", "Target Pilot spotted on gate")
	if strings.Contains(body, "Unrelated Scout clear") {
		t.Error("pilot-scoped intel feed included an unrelated report")
	}

	// Seed two fight analyses: one includes Target Pilot, one does not.
	f1, err := q.UpsertBattleFight(ctx, db.UpsertBattleFightParams{
		UserID: user.ID, CharacterID: fixtureCharA, Listener: "Fixture Alpha",
		StartedAt: now.Add(-2 * time.Hour), EndedAt: now.Add(-115 * time.Minute),
		ShareToken: "tok-match", ReceivedAt: now,
	})
	if err != nil {
		t.Fatalf("seed fight 1: %v", err)
	}
	exec(`INSERT INTO battle_fight_parties (fight_id, seq, name, pilot, character_id, first_at, last_at) VALUES ($1, 0, 'Target Pilot', true, $2, $3, $3)`, f1.ID, pilotID, now.Add(-2*time.Hour))
	f2, err := q.UpsertBattleFight(ctx, db.UpsertBattleFightParams{
		UserID: user.ID, CharacterID: fixtureCharA, Listener: "Fixture Alpha",
		StartedAt: now.Add(-1 * time.Hour), EndedAt: now.Add(-55 * time.Minute),
		ShareToken: "tok-other", ReceivedAt: now,
	})
	if err != nil {
		t.Fatalf("seed fight 2: %v", err)
	}
	exec(`INSERT INTO battle_fight_parties (fight_id, seq, name, pilot, character_id, first_at, last_at) VALUES ($1, 0, 'Other Stranger', true, 91009991, $2, $2)`, f2.ID, now.Add(-time.Hour))

	code, body = getPage(t, app, cookie, "/intel/fights/?character="+pid)
	if code != http.StatusOK {
		t.Fatalf("GET /intel/fights/?character=%s: status %d", pid, code)
	}
	mustContain(t, "pilot fights", body, "Pilot: Target Pilot", "/intel/fight/"+strconv.FormatInt(f1.ID, 10)+"/")
	if strings.Contains(body, "/intel/fight/"+strconv.FormatInt(f2.ID, 10)+"/") {
		t.Error("pilot-scoped fight analysis included a fight without that pilot")
	}
}
