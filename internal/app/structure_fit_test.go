package app

import (
	"context"
	"html"
	"strings"
	"testing"

	"evesynapse/internal/esi"
)

// TestStructureFitFollowsAccess pins who a structure opens for with its
// modules in the fitting tool: the account whose character may read the
// corporation's assets, only while ESI still lets it. A slip here shows a
// corporation's modules to someone else without any error.
func TestStructureFitFollowsAccess(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	for _, sql := range []string{
		`INSERT INTO sde_categories (category_id, name) VALUES (65, 'Structure'), (66, 'Structure Module') ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES (1404, 'Engineering Complex', 65), (1826, 'Rig', 66) ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_types (type_id, name, group_id, published) VALUES (35825, 'Raitaru', 1404, 1), (37146, 'Fixture Rig', 1826, 1) ON CONFLICT DO NOTHING`,
		`INSERT INTO structure_context (structure_id, type_id, system_id, updated_at) VALUES (1035000000301, 35825, 30002813, now()) ON CONFLICT DO NOTHING`,
	} {
		if _, err := conn.ExecContext(ctx, sql); err != nil {
			t.Fatalf("seed: %v\n%s", err, sql)
		}
	}
	owner, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, owner.ID, fixtureCharA, "Director")
	seedCharacter(t, q, other.ID, fixtureCharB, "Neighbour")
	listed := func(kind string) {
		var list any = esi.CorpStructures{
			{StructureID: 1035000000301, CorporationID: fixtureCorpA, TypeID: 35825, SystemID: 30002813, Name: "Tama Works"}}
		if kind == esi.SnapCorpAssets {
			list = []esi.Asset{{ItemID: 8001, TypeID: 37146, LocationID: 1035000000301, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1}}
		}
		seedSnapshot(t, q, fixtureCharA, kind, list)
		if _, err := conn.ExecContext(ctx, `UPDATE character_snapshots SET fetched_at = now()`); err != nil {
			t.Fatal(err)
		}
	}
	director := sessionCookie(t, app, owner.ID, fixtureCharA, "Director")
	neighbour := sessionCookie(t, app, other.ID, fixtureCharB, "Neighbour")

	const page, hullOnly, module = "/fittings/?structure=1035000000301", "Only the hull is loaded.", `"typeId":37146`
	opens := func(who string, fitted bool) {
		t.Helper()
		cookie := director
		if who == "another account" {
			cookie = neighbour
		}
		_, body := getPage(t, app, cookie, page)
		body = html.UnescapeString(body)
		if got := strings.Contains(body, module); got != fitted || strings.Contains(body, hullOnly) == fitted {
			t.Errorf("%s: modules shown = %v, want %v, and the note that only the hull is loaded in the other case", who, got, fitted)
		}
	}

	app.storeCorpMapping(ctx, fixtureCharA, fixtureCorpA)
	listed(esi.SnapCorpStructures)
	app.storeCorpStructureFits(ctx, ch)
	opens("a director whose assets were never read", false)
	listed(esi.SnapCorpAssets)
	app.storeCorpStructureFits(ctx, ch)
	opens("the director", true)
	opens("another account", false)
	app.clearCharacterFetchStates(ctx, fixtureCharA)
	opens("the director signed in again", true)
	app.recordCorpFetchState(ctx, fixtureCharA, esi.SnapCorpAssets, fetchStateError, "")
	opens("one failed fetch", true)
	app.refuseCorpKind(ctx, fixtureCharA, esi.SnapCorpAssets)
	opens("a director who lost the role", false)
	listed(esi.SnapCorpAssets)
	opens("the role given back", true)
	app.refuseCorpKind(ctx, fixtureCharA, esi.SnapCorpStructures)
	opens("a structures list refused", false)
	app.storeCorpMapping(ctx, fixtureCharA, fixtureCorpA+1)
	listed(esi.SnapCorpStructures)
	listed(esi.SnapCorpAssets)
	opens("the old corporation's structure after a move", false)
}
