package app

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	db "evesynapse/internal/db/sqlc"
)

// TestPilotActivityAggregates folds a fixture set of kills, in
// zKillboard's history shape (the ESI killmail with its zkb
// metadata), into one pilot's activity profile and checks the
// stored aggregates: a wrong total here would misstate a pilot's
// record on their page, silently. Folding the same kills again
// must count nothing twice; the live stream's fold must pass over
// pilots who have no profile and reach every profiled attacker; the
// mend must fold a stored kill the stream missed, once.
func TestPilotActivityAggregates(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, nil)
	ctx := context.Background()
	exec := func(s string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, s, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO sde_systems (system_id, name, region_id, security) VALUES (30000142, 'Jita', 10000002, 1.0), (30002187, 'Amarr', 10000043, 1.0) ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_types (type_id, name) VALUES (626, 'Vexor'), (587, 'Rifter'), (22456, 'Sabre') ON CONFLICT DO NOTHING`)

	const pilot = int64(91000001)
	page := `[
	  {
	    "killmail_id": 101, "killmail_time": "2026-10-20T21:15:00Z", "solar_system_id": 30000142,
	    "victim": {"character_id": 92000001, "corporation_id": 98000001, "alliance_id": 99000001, "ship_type_id": 587, "damage_taken": 1200, "items": []},
	    "attackers": [
	      {"character_id": 91000001, "corporation_id": 98000002, "alliance_id": 99000002, "ship_type_id": 626, "weapon_type_id": 2456, "damage_done": 900, "final_blow": true, "security_status": 0.4},
	      {"character_id": 92000002, "corporation_id": 98000002, "alliance_id": 99000002, "ship_type_id": 587, "weapon_type_id": 2488, "damage_done": 200, "final_blow": false, "security_status": 1.2},
	      {"character_id": 92000003, "corporation_id": 98000003, "alliance_id": 0, "ship_type_id": 587, "weapon_type_id": 2488, "damage_done": 100, "final_blow": false, "security_status": -0.5}
	    ],
	    "zkb": {"hash": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "totalValue": 15200000.5, "points": 12, "npc": false, "solo": false, "awox": false, "labels": ["loc:highsec"]}
	  },
	  {
	    "killmail_id": 102, "killmail_time": "2026-10-21T03:05:00Z", "solar_system_id": 30002187,
	    "victim": {"character_id": 91000001, "corporation_id": 98000002, "alliance_id": 99000002, "ship_type_id": 22456, "damage_taken": 3400, "items": []},
	    "attackers": [
	      {"character_id": 92000004, "corporation_id": 98000004, "alliance_id": 0, "ship_type_id": 587, "weapon_type_id": 2488, "damage_done": 2000, "final_blow": true, "security_status": 0.1},
	      {"character_id": 92000005, "corporation_id": 98000004, "alliance_id": 0, "ship_type_id": 587, "weapon_type_id": 2488, "damage_done": 1400, "final_blow": false, "security_status": 0.2}
	    ],
	    "zkb": {"hash": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "totalValue": 48100000, "points": 20, "npc": false, "solo": false, "awox": false, "labels": ["loc:highsec"]}
	  },
	  {
	    "killmail_id": 103, "killmail_time": "2026-10-22T21:45:00Z", "solar_system_id": 30000142,
	    "victim": {"character_id": 92000006, "corporation_id": 98000006, "alliance_id": 0, "ship_type_id": 587, "damage_taken": 900, "items": []},
	    "attackers": [
	      {"character_id": 92000007, "corporation_id": 98000007, "alliance_id": 0, "ship_type_id": 587, "weapon_type_id": 2488, "damage_done": 500, "final_blow": true, "security_status": 0.0},
	      {"character_id": 91000001, "corporation_id": 98000002, "alliance_id": 99000002, "ship_type_id": 626, "weapon_type_id": 2456, "damage_done": 150, "final_blow": false, "security_status": 0.4},
	      {"character_id": 92000008, "corporation_id": 98000007, "alliance_id": 0, "ship_type_id": 587, "weapon_type_id": 2488, "damage_done": 100, "final_blow": false, "security_status": 0.3},
	      {"character_id": 92000009, "corporation_id": 98000007, "alliance_id": 0, "ship_type_id": 587, "weapon_type_id": 2488, "damage_done": 90, "final_blow": false, "security_status": 0.3},
	      {"character_id": 92000010, "corporation_id": 98000007, "alliance_id": 0, "ship_type_id": 587, "weapon_type_id": 2488, "damage_done": 60, "final_blow": false, "security_status": 0.3}
	    ],
	    "zkb": {"hash": "cccccccccccccccccccccccccccccccccccccccc", "totalValue": 12100000, "points": 9, "npc": false, "solo": false, "awox": false, "labels": ["loc:highsec"]}
	  }
	]`
	var entries []zkillHistoryEntry
	if err := json.Unmarshal([]byte(page), &entries); err != nil {
		t.Fatalf("fixture page does not parse as the history API's shape: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("fixture page: %d entries, want 3", len(entries))
	}

	if err := q.ClaimPilotActivityProfile(ctx, db.ClaimPilotActivityProfileParams{CharacterID: pilot, UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		applied, err := app.applyPilotKill(ctx, pilot, e.killmailFull, false)
		if err != nil {
			t.Fatal(err)
		}
		if !applied {
			t.Fatalf("kill %d was not folded in", e.KillmailID)
		}
	}
	// A second pass (a retried backfill, the same kill arriving on
	// the stream) folds nothing again.
	for _, e := range entries {
		applied, err := app.applyPilotKill(ctx, pilot, e.killmailFull, false)
		if err != nil {
			t.Fatal(err)
		}
		if applied {
			t.Fatalf("kill %d was folded in twice", e.KillmailID)
		}
	}

	prof, err := q.GetPilotActivityProfile(ctx, pilot)
	if err != nil {
		t.Fatal(err)
	}
	if prof.Kills != 2 || prof.Losses != 1 || prof.FinalBlows != 1 {
		t.Fatalf("profile counts: kills %d, losses %d, final blows %d; want 2, 1, 1", prof.Kills, prof.Losses, prof.FinalBlows)
	}
	if prof.GangTotal != 8 || prof.GangSamples != 2 {
		t.Fatalf("gang: total %d over %d samples; want 8 over 2", prof.GangTotal, prof.GangSamples)
	}
	if prof.UsualShipTypeID != 626 {
		t.Fatalf("usual ship %d; want 626 (Vexor)", prof.UsualShipTypeID)
	}
	if !prof.LastActiveAt.Valid || !prof.LastActiveAt.Time.Equal(time.Date(2026, 10, 22, 21, 45, 0, 0, time.UTC)) {
		t.Fatalf("last active %v; want 2026-10-22 21:45 UTC", prof.LastActiveAt)
	}

	ships, err := q.ListPilotActivityShips(ctx, db.ListPilotActivityShipsParams{CharacterID: pilot, MaxRows: 8})
	if err != nil {
		t.Fatal(err)
	}
	if len(ships) != 2 {
		t.Fatalf("ship rows: %d; want 2", len(ships))
	}
	byShip := map[int64]db.ListPilotActivityShipsRow{}
	for _, s := range ships {
		byShip[s.ShipTypeID] = s
	}
	if s := byShip[626]; s.Flown != 2 || s.FinalBlows != 1 || s.Lost != 0 {
		t.Fatalf("Vexor row: %+v; want flown 2, final blows 1, lost 0", s)
	}
	if s := byShip[22456]; s.Flown != 0 || s.Lost != 1 {
		t.Fatalf("Sabre row: %+v; want lost 1", s)
	}

	systems, err := q.ListPilotActivitySystems(ctx, db.ListPilotActivitySystemsParams{CharacterID: pilot, MaxRows: 8})
	if err != nil {
		t.Fatal(err)
	}
	if len(systems) != 2 || systems[0].SystemID != 30000142 || systems[0].Events != 2 || systems[1].Events != 1 {
		t.Fatalf("system rows: %+v; want Jita 2, Amarr 1", systems)
	}

	hours, err := q.ListPilotActivityHours(ctx, pilot)
	if err != nil {
		t.Fatal(err)
	}
	byHour := map[int16]int64{}
	for _, h := range hours {
		byHour[h.Hour] = h.Events
	}
	if byHour[21] != 2 || byHour[3] != 1 || len(byHour) != 2 {
		t.Fatalf("hour rows: %v; want 21:00 x2, 03:00 x1", byHour)
	}

	// The dossier's read of the same stored rows.
	v := app.loadPilotActivity(ctx, pilot, app.newKillNames(ctx), time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC))
	if v == nil || !v.Any {
		t.Fatalf("activity view: %+v; want a populated view", v)
	}
	if v.UsualShip != "Vexor" || v.Gang != "4" || v.Kills != 2 || v.Losses != 1 {
		t.Fatalf("activity view: usual %q, gang %q, kills %d, losses %d; want Vexor, 4, 2, 1", v.UsualShip, v.Gang, v.Kills, v.Losses)
	}

	// The stream's fold passes over a pilot with no profile, and
	// maintains one who has.
	stranger := int64(92000099)
	if applied, err := app.applyPilotKill(ctx, stranger, entries[0].killmailFull, true); err != nil || applied {
		t.Fatalf("stream fold for a profileless pilot: applied %v, err %v; want neither", applied, err)
	}
	if _, err := q.GetPilotActivityProfile(ctx, stranger); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("stream fold made a profile for a stranger: %v", err)
	}
	const victim = int64(92000001)
	if err := q.ClaimPilotActivityProfile(ctx, db.ClaimPilotActivityProfileParams{CharacterID: victim, UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if applied, err := app.applyPilotKill(ctx, victim, entries[0].killmailFull, true); err != nil || !applied {
		t.Fatalf("stream fold for the victim: applied %v, err %v; want a fold", applied, err)
	}
	vp, err := q.GetPilotActivityProfile(ctx, victim)
	if err != nil {
		t.Fatal(err)
	}
	if vp.Losses != 1 || vp.Kills != 0 {
		t.Fatalf("victim profile: losses %d, kills %d; want 1, 0", vp.Losses, vp.Kills)
	}

	// The stream folds every profiled pilot on a kill, an attacker
	// without the final blow too, and still starts no profile.
	const gangMember = int64(92000008)
	if err := q.ClaimPilotActivityProfile(ctx, db.ClaimPilotActivityProfileParams{CharacterID: gangMember, UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(entries[2].killmailFull)
	if err != nil {
		t.Fatal(err)
	}
	app.maintainPilotActivity(ctx, raw)
	app.mendPilotActivity(ctx)
	if gp, err := q.GetPilotActivityProfile(ctx, gangMember); err != nil || gp.Kills != 1 || gp.GangTotal != 5 {
		t.Fatalf("gang member after the stream fold: %+v, %v; want 1 kill in a gang of 5", gp, err)
	}
	if _, err := q.GetPilotActivityProfile(ctx, int64(92000009)); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("stream fold made a profile for an unprofiled attacker: %v", err)
	}

	// The mend folds a stored kill the stream left out, once.
	const missed = int64(92000010)
	if err := q.ClaimPilotActivityProfile(ctx, db.ClaimPilotActivityProfileParams{CharacterID: missed, UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO kills (killmail_id, killmail_time, system_id, victim_character_id, ship_type_id, attacker_count, source, public, ingested_at)
		VALUES (103, '2026-10-22T21:45:00Z', 30000142, 92000006, 587, 5, 'zkill', true, now())`)
	exec(`INSERT INTO kill_attackers (killmail_id, seq, character_id, ship_type_id, final_blow) VALUES
		(103, 0, 92000007, 587, true), (103, 1, 91000001, 626, false), (103, 2, 92000008, 587, false),
		(103, 3, 92000009, 587, false), (103, 4, 92000010, 587, false)`)
	for range 2 {
		app.mendPilotActivity(ctx)
	}
	mp, err := q.GetPilotActivityProfile(ctx, missed)
	if err != nil || mp.Kills != 1 || mp.GangTotal != 5 || !mp.LastActiveAt.Valid {
		t.Fatalf("mended profile: %+v, %v; want 1 kill in a gang of 5", mp, err)
	}
	if gp, err := q.GetPilotActivityProfile(ctx, gangMember); err != nil || gp.Kills != 1 {
		t.Fatalf("gang member after the mend: %+v, %v; want the stream's kill counted once", gp, err)
	}

	// Stored companions and the rolling 365-day window ending at the
	// pilot's own latest kill: a kill 368 days earlier is dropped when
	// recounted, while kills within 365 days of their latest kill stay.
	comps, err := q.ListPilotActivityCompanions(ctx, missed)
	if err != nil || len(comps) != 4 {
		t.Fatalf("stored companions for mended pilot: %+v, %v; want 4 co-attackers", comps, err)
	}
	oldKill := pilotKillPart{
		KillmailID: 99, Time: time.Date(2025, 10, 19, 12, 0, 0, 0, time.UTC),
		SystemID: 30000142, Attacker: true, AttackerShip: 587, FinalBlow: true, Gang: 2,
	}
	if _, err := app.applyPilotPart(ctx, pilot, oldKill, false); err != nil {
		t.Fatal(err)
	}
	if prof, err := q.GetPilotActivityProfile(ctx, pilot); err != nil || prof.Kills != 2 || prof.Losses != 1 {
		t.Fatalf("rolling 365d window kept kill older than 365d before latest: %+v, %v; want 2 kills, 1 loss", prof, err)
	}

	// Pre-migration ungathered profile (gathered_at NULL) is never served
	// under the rolling 365-day label until gathered.
	const ungathered = int64(92000011)
	exec(`INSERT INTO pilot_activity_profiles (character_id, updated_at, kills, losses, recount, gathered_at)
		VALUES (92000011, now(), 500, 100, true, NULL)`)
	if v := app.loadPilotActivity(ctx, ungathered, app.newKillNames(ctx), time.Now().UTC()); v != nil {
		t.Fatalf("loadPilotActivity returned ungathered pre-migration profile: %+v", v)
	}

	// NPC-only losses are excluded by maintainPilotActivity and cannot
	// advance the rolling year or evict prior PvP activity.
	npcRaw := json.RawMessage(`{"killmail_id":201,"killmail_time":"2028-01-01T12:00:00Z","solar_system_id":30000142,
		"victim":{"character_id":91000001,"ship_type_id":587},
		"attackers":[{"character_id":0,"corporation_id":1000127,"ship_type_id":17703,"final_blow":true}]}`)
	app.maintainPilotActivity(ctx, npcRaw)
	app.mendPilotActivity(ctx)
	if prof, err := q.GetPilotActivityProfile(ctx, pilot); err != nil || prof.Kills != 2 || prof.Losses != 1 {
		t.Fatalf("NPC loss altered PvP activity profile: %+v, %v; want 2 kills, 1 loss", prof, err)
	}

	// Companion corp and alliance come from the same latest shared kill,
	// not independent MAX(corp_id) and MAX(alliance_id).
	const attrPilot = int64(92000012)
	const attrBuddy = int64(92000013)
	if err := q.ClaimPilotActivityProfile(ctx, db.ClaimPilotActivityProfileParams{CharacterID: attrPilot, UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO kills (killmail_id, killmail_time, system_id, victim_character_id, ship_type_id, attacker_count, source, public, npc, ingested_at) VALUES
		(301, '2026-10-01T12:00:00Z', 30000142, 92000050, 587, 2, 'zkill', true, false, now()),
		(302, '2026-10-15T12:00:00Z', 30000142, 92000051, 587, 2, 'zkill', true, false, now())`)
	exec(`INSERT INTO kill_attackers (killmail_id, seq, character_id, corporation_id, alliance_id, ship_type_id, final_blow) VALUES
		(301, 0, 92000012, 98000001, 99000001, 587, true),
		(301, 1, 92000013, 98000090, 99000010, 587, false),
		(302, 0, 92000012, 98000001, 99000001, 587, true),
		(302, 1, 92000013, 98000020, 99000080, 587, false)`)
	if err := app.recountPilotActivity(ctx, attrPilot, true); err != nil {
		t.Fatalf("recount attrPilot: %v", err)
	}
	ac, err := q.ListPilotActivityCompanions(ctx, attrPilot)
	if err != nil || len(ac) != 1 || ac[0].CompanionID != attrBuddy || ac[0].CorporationID != 98000020 || ac[0].AllianceID != 99000080 {
		t.Fatalf("stored companion attribution = %+v, %v; want corp 98000020, alliance 99000080", ac, err)
	}
	end := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
	fc, err := q.ListPilotCompanions(ctx, db.ListPilotCompanionsParams{
		CharacterID: attrPilot, Since: pilotActivityWindowStart(end), Until: end, MaxKills: 500,
	})
	if err != nil || len(fc) != 1 || fc[0].CorporationID != 98000020 || fc[0].AllianceID != 99000080 {
		t.Fatalf("fallback companion attribution = %+v, %v; want corp 98000020, alliance 99000080", fc, err)
	}

	// UTC 365-day inclusive boundary alignment (endDay - 364 .. endDay):
	// for an Oct 15 2026 endpoint, Oct 15 2025 is excluded (day 366),
	// Oct 16 2025 08:00Z is included (day 365), and rows after endDay
	// are excluded by the upper bound.
	const boundPilot = int64(92000014)
	if err := q.ClaimPilotActivityProfile(ctx, db.ClaimPilotActivityProfileParams{CharacterID: boundPilot, UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO kills (killmail_id, killmail_time, system_id, victim_character_id, ship_type_id, attacker_count, source, public, npc, ingested_at) VALUES
		(401, '2025-10-15T23:59:00Z', 30000142, 92000060, 587, 1, 'zkill', true, false, now()),
		(402, '2025-10-16T08:00:00Z', 30000142, 92000061, 587, 1, 'zkill', true, false, now()),
		(403, '2026-10-15T12:00:00Z', 30000142, 92000062, 587, 1, 'zkill', true, false, now())`)
	exec(`INSERT INTO kill_attackers (killmail_id, seq, character_id, ship_type_id, final_blow) VALUES
		(401, 0, 92000014, 587, true),
		(402, 0, 92000014, 587, true),
		(403, 0, 92000014, 587, true)`)
	if err := app.recountPilotActivity(ctx, boundPilot, true); err != nil {
		t.Fatalf("recount boundPilot: %v", err)
	}
	bp, err := q.GetPilotActivityProfile(ctx, boundPilot)
	if err != nil || bp.Kills != 2 {
		t.Fatalf("UTC 365-day gather: kills = %d (err %v), want 2 (2025-10-16 08:00Z + 2026-10-15 12:00Z)", bp.Kills, err)
	}
	exec(`INSERT INTO kill_entity_daily (day, kind, entity_id, kills, isk_killed) VALUES
		('2025-10-15', 'character', 92000014, 1, 100),
		('2025-10-16', 'character', 92000014, 1, 200),
		('2026-10-15', 'character', 92000014, 1, 300),
		('2026-10-20', 'character', 92000014, 5, 9999)`)
	bEnd := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
	bst, err := q.GetKillEntityStatsRange(ctx, db.GetKillEntityStatsRangeParams{
		Kind: "character", EntityID: boundPilot, Since: pilotActivityWindowStart(bEnd), Until: bEnd,
	})
	if err != nil || bst.Kills != 2 || bst.IskKilled != 500 {
		t.Fatalf("GetKillEntityStatsRange = %+v, %v; want 2 kills, 500 ISK (Oct 16 2025..Oct 15 2026)", bst, err)
	}

	// Leap-day window: for a 2025-02-28 endpoint, 2024-02-29 is day 366
	// (excluded) and 2024-03-01 is day 365 (included).
	const leapPilot = int64(92000015)
	if err := q.ClaimPilotActivityProfile(ctx, db.ClaimPilotActivityProfileParams{CharacterID: leapPilot, UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO kills (killmail_id, killmail_time, system_id, victim_character_id, ship_type_id, attacker_count, source, public, npc, ingested_at) VALUES
		(411, '2024-02-29T23:59:00Z', 30000142, 92000070, 587, 1, 'zkill', true, false, now()),
		(412, '2024-03-01T00:01:00Z', 30000142, 92000071, 587, 1, 'zkill', true, false, now()),
		(413, '2025-02-28T12:00:00Z', 30000142, 92000072, 587, 1, 'zkill', true, false, now())`)
	exec(`INSERT INTO kill_attackers (killmail_id, seq, character_id, ship_type_id, final_blow) VALUES
		(411, 0, 92000015, 587, true),
		(412, 0, 92000015, 587, true),
		(413, 0, 92000015, 587, true)`)
	if err := app.recountPilotActivity(ctx, leapPilot, true); err != nil {
		t.Fatalf("recount leapPilot: %v", err)
	}
	lp, err := q.GetPilotActivityProfile(ctx, leapPilot)
	if err != nil || lp.Kills != 2 {
		t.Fatalf("leap-day gather: kills = %d (err %v), want 2 (2024-03-01 + 2025-02-28)", lp.Kills, err)
	}
	leapEnd := time.Date(2025, 2, 28, 12, 0, 0, 0, time.UTC)
	if got := pilotActivityWindowStart(leapEnd); !got.Equal(time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("pilotActivityWindowStart(2025-02-28) = %s, want 2024-03-01", got)
	}

	// Lifetime killmail tiles use one lifetime source and never mix
	// rolling 365-day profile counts with lifetime solo counts.
	const tilePilot = int64(92000016)
	now := time.Now().UTC()
	exec(`INSERT INTO pilot_activity_profiles (character_id, updated_at, gathered_at, kills, losses, recount)
		VALUES (92000016, now(), now(), 10, 2, false)`)
	exec(`INSERT INTO kill_entity_daily (day, kind, entity_id, kills, losses, solo) VALUES
		($1::date, 'character', 92000016, 490, 18, 30),
		($2::date, 'character', 92000016, 10, 2, 1)`,
		now.AddDate(-2, 0, 0).Format("2006-01-02"), now.AddDate(0, 0, -2).Format("2006-01-02"))
	allRec := app.killmailTileRecord(ctx, killmailViewer{characterID: tilePilot}, false, now)
	if allRec == nil || allRec.kills != 500 || allRec.losses != 20 || allRec.solo != 31 {
		t.Fatalf("lifetime tile record = %+v, want 500/20/31", allRec)
	}
	r30 := app.killmailTileRecord(ctx, killmailViewer{characterID: tilePilot}, true, now)
	if r30 == nil || r30.kills != 10 || r30.losses != 2 || r30.solo != 1 {
		t.Fatalf("30d tile record = %+v, want 10/2/1", r30)
	}
	const plainTilePilot = int64(92000017)
	exec(`INSERT INTO kill_entity_daily (day, kind, entity_id, kills, losses, solo) VALUES
		($1::date, 'character', 92000017, 7, 1, 2)`, now.AddDate(0, 0, -5).Format("2006-01-02"))
	plainRec := app.killmailTileRecord(ctx, killmailViewer{characterID: plainTilePilot}, false, now)
	if plainRec == nil || plainRec.kills != 7 || plainRec.losses != 1 || plainRec.solo != 2 {
		t.Fatalf("unprofiled tile record = %+v, want 7/1/2", plainRec)
	}

	// Dormant/retired attacker-only pilot whose kill_attackers rows aged
	// past two-year retention keeps their most recent active year via
	// permanent kill_involvement.
	const dormantPilot = int64(92000018)
	if err := q.ClaimPilotActivityProfile(ctx, db.ClaimPilotActivityProfileParams{CharacterID: dormantPilot, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO kills (killmail_id, killmail_time, system_id, victim_character_id, ship_type_id, attacker_count, source, public, npc, ingested_at)
		VALUES (501, '2022-05-10T14:00:00Z', 30000142, 92000080, 587, 3, 'zkill', true, false, now())`)
	exec(`INSERT INTO kill_involvement (killmail_id, character_id, corporation_id, alliance_id)
		VALUES (501, 92000018, 98000001, 99000001)`)
	app.mendPilotActivity(ctx)
	dp, err := q.GetPilotActivityProfile(ctx, dormantPilot)
	if err != nil || !dp.GatheredAt.Valid || dp.Kills != 1 || !dp.LastActiveAt.Valid {
		t.Fatalf("dormant pruned-attacker profile = %+v, %v; want 1 kill and last_active_at set", dp, err)
	}
	dRecent, err := q.ListPilotRecentKills(ctx, db.ListPilotRecentKillsParams{CharacterID: dormantPilot, MaxRows: 5})
	if err != nil || len(dRecent) != 1 || dRecent[0].KillmailID != 501 {
		t.Fatalf("dormant recent kills = %+v, %v; want kill 501", dRecent, err)
	}

	// Transactional ingestKill feeds already-gathered profiles across
	// coattackers, duplicate replays, and private-to-public promotions
	// without double counting.
	const livePilot = int64(92000019)
	if err := q.ClaimPilotActivityProfile(ctx, db.ClaimPilotActivityProfileParams{CharacterID: livePilot, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := app.recountPilotActivity(ctx, livePilot, true); err != nil {
		t.Fatal(err)
	}
	pubRaw := json.RawMessage(`{"killmail_id":601,"killmail_time":"2026-11-01T12:00:00Z","solar_system_id":30000142,
		"victim":{"character_id":92000090,"ship_type_id":587},
		"attackers":[{"character_id":92000091,"ship_type_id":587,"final_blow":true},{"character_id":92000019,"ship_type_id":626,"final_blow":false}]}`)
	zkb := &killZKB{Hash: "h601"}
	if _, err := app.ingestKill(ctx, pubRaw, "h601", zkb, "zkill", true, false); err != nil {
		t.Fatalf("ingest public coattacker kill: %v", err)
	}
	// Duplicate replay must not double count.
	if _, err := app.ingestKill(ctx, pubRaw, "h601", zkb, "zkill", true, false); err != nil {
		t.Fatalf("replay public kill: %v", err)
	}
	// Private kill first (not counted), then promoted to public (counted).
	privRaw := json.RawMessage(`{"killmail_id":602,"killmail_time":"2026-11-02T12:00:00Z","solar_system_id":30000142,
		"victim":{"character_id":92000092,"ship_type_id":587},
		"attackers":[{"character_id":92000019,"ship_type_id":626,"final_blow":true}]}`)
	if _, err := app.ingestKill(ctx, privRaw, "h602", &killZKB{Hash: "h602"}, "esi", false, false); err != nil {
		t.Fatalf("ingest private kill: %v", err)
	}
	app.mendPilotActivity(ctx)
	if lp, err := q.GetPilotActivityProfile(ctx, livePilot); err != nil || lp.Kills != 1 {
		t.Fatalf("after public + private kill: kills = %d (err %v), want 1", lp.Kills, err)
	}
	if _, err := app.ingestKill(ctx, privRaw, "h602", &killZKB{Hash: "h602"}, "zkill", true, false); err != nil {
		t.Fatalf("promote private kill to public: %v", err)
	}
	app.mendPilotActivity(ctx)
	if lp, err := q.GetPilotActivityProfile(ctx, livePilot); err != nil || lp.Kills != 2 {
		t.Fatalf("after promotion to public: kills = %d (err %v), want 2", lp.Kills, err)
	}
}
