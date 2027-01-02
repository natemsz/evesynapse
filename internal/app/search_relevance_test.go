package app

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

// TestSearchFeedsPutPrefixMatchesFirst: every search feed that orders by
// relevance lists the names that start with the query before the names
// that merely contain it, then alphabetically inside each tier. (A raw
// $1 beside the named @q in the relevance term becomes a second parameter
// nobody sets, and the ordering collapses to plain alphabetical.)
// The fixture is built so that alphabetical and relevance order disagree:
// "Fleet Rifter" sorts before "Rifter" but only contains the query (and the
// module and drone names are chosen the same way).
func TestSearchFeedsPutPrefixMatchesFirst(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()

	for _, stmt := range []string{
		`INSERT INTO sde_categories (category_id, name) VALUES (6, 'Ship'), (7, 'Module'), (18, 'Drone')`,
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES (950, 'Frigate', 6), (951, 'Projectile Weapon', 7), (952, 'Combat Drone', 18)`,
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES
			(5001, 'Fleet Rifter', 950, 1, 1),
			(5002, 'Rifter', 950, 1, 1),
			(5003, 'Rifter Navy Issue', 950, 1, 1),
			(6001, 'Autocannon Gun', 951, 1, 1),
			(6002, 'Gun Mk II', 951, 1, 1),
			(6003, 'Gunnery Array', 951, 1, 1),
			(7001, 'Advanced Drone', 952, 1, 1),
			(7002, 'Drone Mk II', 952, 1, 1)`,
		// effect 12 is the high slot; attribute 1272 is a drone's bandwidth use
		`INSERT INTO sde_type_effects (type_id, effect_id, is_default) VALUES (6001, 12, 1), (6002, 12, 1), (6003, 12, 1)`,
		`INSERT INTO sde_type_attributes (type_id, attribute_id, value) VALUES (7001, 1272, 10), (7002, 1272, 5)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed: %v\n%s", err, stmt)
		}
	}

	check := func(feed string, got, want []string) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %v, want %v (names starting with the query first)", feed, got, want)
		}
	}

	ships, err := q.SuggestSDEShips(ctx, db.SuggestSDEShipsParams{Q: "rifter", Lim: 10})
	if err != nil {
		t.Fatalf("SuggestSDEShips: %v", err)
	}
	var got []string
	for _, r := range ships {
		got = append(got, r.Name)
	}
	check("fit editor ship picker", got, []string{"Rifter", "Rifter Navy Issue", "Fleet Rifter"})

	slots, err := q.ListFitSlotTypes(ctx, db.ListFitSlotTypesParams{EffectID: 12, Q: "gun", Meta: 0, Lim: 10})
	if err != nil {
		t.Fatalf("ListFitSlotTypes: %v", err)
	}
	got = nil
	for _, r := range slots {
		got = append(got, r.Name)
	}
	check("fit editor module picker", got, []string{"Gun Mk II", "Gunnery Array", "Autocannon Gun"})

	drones, err := q.ListFitDroneTypes(ctx, db.ListFitDroneTypesParams{Q: "drone", Meta: 0, Lim: 10})
	if err != nil {
		t.Fatalf("ListFitDroneTypes: %v", err)
	}
	got = nil
	for _, r := range drones {
		got = append(got, r.Name)
	}
	check("fit editor drone picker", got, []string{"Drone Mk II", "Advanced Drone"})

	// The shared suggestion feed behind every autocomplete box.
	got = nil
	for _, s := range app.suggestTypes(ctx, "rifter", suggestPoolAll, 10) {
		got = append(got, s.Name)
	}
	check("shared suggestions", got, []string{"Rifter", "Rifter Navy Issue", "Fleet Rifter"})
}

// TestExactFirst: the place named as typed leads the header search, then
// anything else of that name, and the rest keep their order.
func TestExactFirst(t *testing.T) {
	hits := []searchHit{
		{Kind: "item", Name: "Jita Protest"}, {Kind: "corporation", Name: "JITA"},
		{Kind: "item", Name: "Crew Top Jita"}, {Kind: "system", Name: "Jita"},
	}
	exactFirst(hits, "jita")
	var got []string
	for _, h := range hits {
		got = append(got, h.Name)
	}
	if want := []string{"Jita", "JITA", "Jita Protest", "Crew Top Jita"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestSearchConstellationAndTypos: the global search promotes pilots in
// the signed-in user's constellation (corp mates, contacts, mail
// partners) above unrelated items/strangers, matches multi-word
// prefixes ("nen hanako"), and tolerates typos ("nnene hanako") on both
// the SQL fallback and the in-memory search index.
func TestSearchConstellationAndTypos(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()

	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Pilot")
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Pilot")
	const ownCorpID = int64(98000001)
	if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
		CharacterID: fixtureCharA, CorporationID: ownCorpID, UpdatedAt: mustNullTime("2026-10-01T00:00:00Z").Time,
	}); err != nil {
		t.Fatalf("seed own corp: %v", err)
	}

	const neneID = int64(95001001)
	// Unrelated SKIN containing "nen" inside "Permanent" + alphabetically earlier strangers.
	for _, stmt := range []string{
		`INSERT INTO sde_categories (category_id, name) VALUES (91, 'SKINs')`,
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES (1950, 'Permanent SKIN', 91)`,
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES
			(80001, 'Catalyst Metalbee SKIN (Permanent)', 1950, 1, 1)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed skin: %v", err)
		}
	}

	fetched := mustNullTime("2026-10-01T00:00:00Z")
	seedPilot := func(id int64, name string, corpID int64, corpName string) {
		t.Helper()
		raw, err := json.Marshal(pilotPayload{
			Profile: esi.Character{Name: name, CorporationID: corpID},
			Corp:    esi.Corporation{Name: corpName},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := q.SetPilotRecord(ctx, db.SetPilotRecordParams{
			CharacterID: id, Payload: string(raw), State: pilotStateReady, FetchedAt: fetched,
		}); err != nil {
			t.Fatalf("seed pilot %s: %v", name, err)
		}
	}
	for i, name := range []string{"nen deidi", "Nen Elleh", "Nena Klass", "Nenb Alpha", "Nenc Beta"} {
		seedPilot(95000100+int64(i), name, 98099999, "Other Corp")
	}
	seedPilot(neneID, "Nene Hanako", ownCorpID, "Fixture Corp")

	seedSnapshot(t, q, fixtureCharA, esi.SnapContacts, esi.Contacts{
		{ContactID: neneID, ContactType: "character", Standing: 10, IsWatched: true},
	})
	seedSnapshot(t, q, fixtureCharA, esi.SnapMail, esi.MailHeaders{
		{MailID: 1, From: neneID, Subject: "Hi"},
		{MailID: 2, From: fixtureCharA, Subject: "Re: Hi", Recipients: []esi.MailRecipient{{RecipientID: neneID, RecipientType: "character"}}},
	})

	verify := func(mode string) {
		t.Helper()
		// Prefix "nen": Nene Hanako leads above strangers and mid-word SKINs.
		hits := getSearchHits(t, app, cookie, "/search.json?q=nen")
		if len(hits) == 0 || hits[0].Kind != "pilot" || hits[0].ID != neneID {
			t.Fatalf("%s q=nen: first hit = %+v, want Nene Hanako", mode, hits)
		}
		// Multi-word prefix "nen hanako": finds Nene Hanako.
		hits = getSearchHits(t, app, cookie, "/search.json?q=nen%20hanako")
		if len(hits) == 0 || hits[0].Kind != "pilot" || hits[0].ID != neneID {
			t.Fatalf("%s q='nen hanako': hits = %+v, want Nene Hanako", mode, hits)
		}
		// Typo "nnene hanako": finds Nene Hanako.
		hits = getSearchHits(t, app, cookie, "/search.json?q=nnene%20hanako")
		if len(hits) == 0 || hits[0].Kind != "pilot" || hits[0].ID != neneID {
			t.Fatalf("%s q='nnene hanako': hits = %+v, want Nene Hanako", mode, hits)
		}
	}

	verify("SQL")
	if err := app.buildSearchIndex(ctx); err != nil {
		t.Fatalf("build search index: %v", err)
	}
	verify("index")
}
