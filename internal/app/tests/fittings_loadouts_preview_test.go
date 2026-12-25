package tests

// A fit card's "Modules" preview: a button and the popover it
// opens, holding the fit's items by slot and its text. The browser runs
// it, so it works without JavaScript.

import (
	"context"
	"testing"

	"evesynapse/internal/apptest"
	"evesynapse/internal/esi"
)

func TestSavedFittingsPreviewPopoverMarkup(t *testing.T) {
	transport := &apptest.CountingTransport{}
	rig := apptest.Build(t, transport)
	conn := rig.DB()
	q := rig.Queries()
	ctx := context.Background()

	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	apptest.SeedCharacter(t, q, user.ID, apptest.FixtureCharA, "Alpha Pilot")

	if _, err := conn.ExecContext(ctx,
		`INSERT INTO sde_types (type_id, name, group_id) VALUES (587, 'Rifter', 25), (3244, 'Medium Shield Extender I', 38), (34, 'Tritanium', 18)`); err != nil {
		t.Fatalf("seed sde: %v", err)
	}
	apptest.SeedSnapshot(t, q, apptest.FixtureCharA, esi.SnapFittings, esi.Fittings{
		{
			FittingID: 42, Name: "Alpha Rifter", ShipTypeID: 587,
			Items: []esi.FittingItem{
				{TypeID: 3244, Quantity: 1, Flag: "MedSlot0"},
				{TypeID: 34, Quantity: 500, Flag: "Cargo"},
			},
		},
	})

	cookie := apptest.SessionCookie(t, rig, user.ID, apptest.FixtureCharA, "Alpha Pilot")
	code, body := apptest.GetPage(t, rig, cookie, "/fittings/saved/")
	if code != 200 {
		t.Fatalf("saved-fits status = %d", code)
	}
	apptest.MustContain(t, "/fittings/saved/", body,
		`popovertarget="fit-peek-eve-42" data-sheet-open="fit-peek-eve-42" title="Modules and cargo">Modules</button>`,
		`id="fit-peek-eve-42" popover role="dialog" aria-label="Modules and cargo of Alpha Rifter"`,
		`data-copy-from="fit-text-eve-42"`, `<pre id="fit-text-eve-42">[Rifter, Alpha Rifter]`,
		"Medium slots", "Medium Shield Extender I",
		"Cargo hold", "Tritanium",
	)
}
