package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
)

// battleKillJSON is a killmail in Jita: victim and attackers are pilot
// numbers, and pilots 1 to 99 fly for one alliance, 101 to 199 for the
// next.
func battleKillJSON(id int64, at time.Time, victim int64, by ...int64) json.RawMessage {
	type party struct {
		Character   int64 `json:"character_id"`
		Corporation int64 `json:"corporation_id"`
		Alliance    int64 `json:"alliance_id"`
		Ship        int64 `json:"ship_type_id"`
		Damage      int64 `json:"damage_done"`
		Taken       int64 `json:"damage_taken"`
		Final       bool  `json:"final_blow"`
	}
	who := func(n int64) party {
		return party{Character: 90000000 + n, Corporation: 98000001 + n/100, Alliance: 99000001 + n/100, Ship: 587, Damage: 50, Taken: 100}
	}
	km := struct {
		ID        int64     `json:"killmail_id"`
		At        time.Time `json:"killmail_time"`
		System    int64     `json:"solar_system_id"`
		Victim    party     `json:"victim"`
		Attackers []party   `json:"attackers"`
	}{id, at, 30000142, who(victim), nil}
	for i, n := range by {
		a := who(n)
		a.Final = i == 0
		km.Attackers = append(km.Attackers, a)
	}
	b, _ := json.Marshal(km)
	return b
}

// aFight ingests seven kills over six minutes between two alliances,
// starting at start, with ids from first and pilots from who on.
func aFight(t *testing.T, app *Application, first, who int64, start time.Time) {
	t.Helper()
	for i := range int64(7) {
		a, b := who+i, 100+who+i
		raw := battleKillJSON(first+i, start.Add(time.Duration(i)*time.Minute), b, a, a+1)
		if i%2 == 1 {
			raw = battleKillJSON(first+i, start.Add(time.Duration(i)*time.Minute), a, b, b+1)
		}
		if _, err := app.ingestKill(context.Background(), raw, fmt.Sprint("h", first+i), nil, "zkill", true, true); err != nil {
			t.Fatal(err)
		}
	}
}

func battleOf(t *testing.T, q *db.Queries, kill int64) int64 {
	t.Helper()
	rows, err := q.ListBattleOfKills(context.Background(), []int64{kill})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		return 0
	}
	return rows[0].BattleID
}

// TestBattleWaitsForLateKillmails: a fight gets its report half an hour
// after its last kill, not before, and a killmail that comes even later
// joins the same report.
func TestBattleWaitsForLateKillmails(t *testing.T) {
	app, _, q := buildCorpTestApp(t, nil)
	ctx := context.Background()
	start := time.Now().UTC().Add(-20 * time.Minute).Truncate(time.Second)
	aFight(t, app, 1, 1, start)

	app.refreshBattles(ctx, start.Add(31*time.Minute))
	if id := battleOf(t, q, 1); id != 0 {
		t.Fatalf("a fight that ended 25 minutes ago already has report %d", id)
	}
	app.refreshBattles(ctx, start.Add(40*time.Minute))
	id := battleOf(t, q, 1)
	if id == 0 || battleOf(t, q, 7) != id {
		t.Fatalf("no report 34 minutes after the last kill: %d and %d", id, battleOf(t, q, 7))
	}
	b, err := q.GetBattle(ctx, id)
	if err != nil || b.Kills != 7 || !b.Settled {
		t.Fatalf("the report: %d kills, settled %v, %v", b.Kills, b.Settled, err)
	}

	if _, err := app.ingestKill(ctx, battleKillJSON(8, start.Add(3*time.Minute), 130, 2, 3), "h8", nil, "zkill", true, true); err != nil {
		t.Fatal(err)
	}
	app.refreshBattles(ctx, start.Add(2*time.Hour))
	if got := battleOf(t, q, 8); got != id {
		t.Errorf("a late killmail is in report %d, want %d", got, id)
	}
	if b, _ = q.GetBattle(ctx, id); b.Kills != 8 {
		t.Errorf("the report has %d kills after the late one, want 8", b.Kills)
	}
}

// TestLongBattleShowsBeforeItEnds: a fight still going after 45 minutes
// has a report marked as unfinished, which the end completes in place.
func TestLongBattleShowsBeforeItEnds(t *testing.T) {
	app, _, q := buildCorpTestApp(t, nil)
	ctx := context.Background()
	start := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	for i := range int64(6) {
		aFight(t, app, 1+10*i, 1+5*i, start.Add(time.Duration(i)*10*time.Minute))
	}
	app.refreshBattles(ctx, start.Add(60*time.Minute))
	id := battleOf(t, q, 1)
	b, err := q.GetBattle(ctx, id)
	if err != nil || b.Settled {
		t.Fatalf("a battle in its second hour: report %d, settled %v, %v", id, b.Settled, err)
	}
	app.refreshBattles(ctx, start.Add(100*time.Minute))
	if b, err = q.GetBattle(ctx, id); err != nil || !b.Settled || b.Kills != 42 {
		t.Errorf("after the end: %d kills, settled %v, %v", b.Kills, b.Settled, err)
	}
}

// TestLateKillmailJoinsTwoBattles: a killmail that shows two reports were
// one battle leaves one of them, and the other's address leads to it.
func TestLateKillmailJoinsTwoBattles(t *testing.T) {
	app, _, q := buildCorpTestApp(t, nil)
	ctx := context.Background()
	start := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second)
	aFight(t, app, 1, 1, start)
	aFight(t, app, 21, 40, start.Add(20*time.Minute))
	app.refreshBattles(ctx, time.Now().UTC().Add(10*time.Minute))
	one, two := battleOf(t, q, 1), battleOf(t, q, 21)
	if one == 0 || two == 0 || one == two {
		t.Fatalf("fights 14 minutes apart with nobody in common: reports %d and %d", one, two)
	}
	// The same two alliances again, halfway between.
	if _, err := app.ingestKill(ctx, battleKillJSON(15, start.Add(13*time.Minute), 150, 60, 61), "h15", nil, "zkill", true, true); err != nil {
		t.Fatal(err)
	}
	app.refreshBattles(ctx, time.Now().UTC().Add(10*time.Minute))
	stays := battleOf(t, q, 1)
	if stays != one && stays != two || battleOf(t, q, 21) != stays || battleOf(t, q, 15) != stays {
		t.Fatalf("after the joining kill: reports %d, %d and %d", stays, battleOf(t, q, 15), battleOf(t, q, 21))
	}
	if to, err := q.GetBattleMove(ctx, one+two-stays); err != nil || to != stays {
		t.Errorf("the address of report %d leads to %d, %v; want %d", one+two-stays, to, err, stays)
	}
}

// TestBattlesLeaveOutPrivateKillsAndAwoxes: a killmail only our own
// character's access reached is not public and stays out of the public
// report, and so does one whose attackers are mostly the victim's own.
func TestBattlesLeaveOutPrivateKillsAndAwoxes(t *testing.T) {
	app, _, q := buildCorpTestApp(t, nil)
	ctx := context.Background()
	start := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	aFight(t, app, 1, 1, start)
	if _, err := app.ingestKill(ctx, battleKillJSON(9, start.Add(2*time.Minute), 120, 1, 2), "h9", nil, "esi", false, true); err != nil {
		t.Fatal(err)
	}
	if _, err := app.ingestKill(ctx, battleKillJSON(10, start.Add(3*time.Minute), 4, 1, 2, 101), "h10", nil, "zkill", true, true); err != nil {
		t.Fatal(err)
	}
	app.refreshBattles(ctx, time.Now().UTC().Add(10*time.Minute))
	b, err := q.GetBattle(ctx, battleOf(t, q, 1))
	if err != nil || b.Kills != 7 || battleOf(t, q, 9) != 0 || battleOf(t, q, 10) != 0 {
		t.Errorf("the report has %d kills, the private one in report %d, the awox in %d, %v", b.Kills, battleOf(t, q, 9), battleOf(t, q, 10), err)
	}
}

// TestPastIsRebuiltAcrossMidnight: walking the past again takes an awox out of
// a report made with it, also where neither day has a battle's kills alone.
func TestPastIsRebuiltAcrossMidnight(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, nil)
	ctx := context.Background()
	day := time.Now().UTC().Truncate(24 * time.Hour).Add(-48 * time.Hour)
	aFight(t, app, 1, 1, day.Add(-3*time.Minute))
	if _, err := app.ingestKill(ctx, battleKillJSON(10, day.Add(-2*time.Minute), 4, 1, 2, 101), "h10", nil, "zkill", true, true); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE kills SET awox = false`); err != nil {
		t.Fatal(err)
	}
	app.refreshBattles(ctx, time.Now().UTC().Add(10*time.Minute))
	id := battleOf(t, q, 1)
	if b, err := q.GetBattle(ctx, id); err != nil || b.Kills != 8 {
		t.Fatalf("the old report has %d kills, want 8, %v", b.Kills, err)
	}
	past, _ := json.Marshal(battlePast{Format: battleFormat, Next: day, First: day.Add(-24 * time.Hour)})
	app.putSiteSetting(ctx, siteSettingBattlesPast, string(past))
	app.backfillBattles(ctx, time.Now().UTC())
	app.backfillBattles(ctx, time.Now().UTC())
	if b, err := q.GetBattle(ctx, id); err != nil || b.Kills != 7 || battleOf(t, q, 10) != 0 {
		t.Errorf("rebuilt, the report has %d kills and the awox is in %d, want 7 and none, %v", b.Kills, battleOf(t, q, 10), err)
	}
}

// TestBattlePagesOpenSignedOut: every view of a report, the lists, and
// the pages that lead to one render for anyone, and the address of a
// report that joined another leads to the one that stayed.
func TestBattlePagesOpenSignedOut(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, nil)
	ctx := context.Background()
	for _, stmt := range []string{
		`INSERT INTO sde_regions (region_id, name) VALUES (10000002, 'The Forge')`,
		`INSERT INTO sde_systems (system_id, name, region_id, security) VALUES (30000142, 'Jita', 10000002, 0.946)`,
	} {
		if _, err := conn.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	aFight(t, app, 1, 1, time.Now().UTC().Add(-3*time.Hour).Truncate(time.Second))
	app.refreshBattles(ctx, time.Now().UTC().Add(10*time.Minute))
	id := battleOf(t, q, 1)
	if err := q.MoveBattle(ctx, db.MoveBattleParams{OldID: id + 1000, BattleID: id}); err != nil {
		t.Fatal(err)
	}
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	report := battlePath(id)
	for _, view := range []string{"", "?tab=summary", "?tab=timeline", "?tab=damage", "?tab=damage&by=ship", "?tab=damage&by=alliance&side=2", "?tab=ships", "?q=nobody"} {
		if rec := get(report + view); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Battle in Jita") {
			t.Errorf("%s: %d", report+view, rec.Code)
		}
	}
	for _, page := range []string{
		"/intel/battles/", "/intel/battles/?system=30000142", "/intel/battles/?region=10000002", "/intel/battles/?alliance=99000001",
		"/intel/battles/?sort=isk", "/intel/battles/?sort=losseslow&corporation=98000001", "/intel/battles/?sort=pilots&before=9999.1",
		"/intel/kills/", "/intel/kills/?corporation=98000001", "/intel/kill/1/", "/system/?system=30000142", "/region/?region=10000002", "/map/system.json?system=30000142",
	} {
		if rec := get(page); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), report) {
			t.Errorf("%s: %d, and it leads to the report: %v", page, rec.Code, strings.Contains(rec.Body.String(), report))
		}
	}
	app.refreshMapLayers(ctx)
	var layers mapLayersPayload
	if err := json.Unmarshal(get("/map/layers.json").Body.Bytes(), &layers); err != nil {
		t.Fatal(err)
	}
	if on := layers.Battles.List; len(on) != 1 || on[0].ID != id || on[0].Sys != 30000142 || on[0].Pilots != 15 {
		t.Errorf("the map's battles: %+v, want report %d in Jita", on, id)
	}
	if rec := get(battlePath(id+1000) + "?tab=ships"); rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != report+"?tab=ships" {
		t.Errorf("a joined report's address: %d to %q, want %s", rec.Code, rec.Header().Get("Location"), report+"?tab=ships")
	}
}
