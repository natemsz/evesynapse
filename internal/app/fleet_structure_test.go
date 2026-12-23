package app

import (
	"slices"
	"testing"
)

// A unit names the system most of its pilots are in, and only a pilot
// somewhere else is marked with theirs. A viewer who does not see the
// whole unit gets neither.
func TestFleetStructureMarksThePilotsWhoAreElsewhere(t *testing.T) {
	member := func(id, squad int64, position, ship string, typeID int64, system string) fleetMemberRow {
		return fleetMemberRow{ID: id, WingID: 1, SquadID: squad, Position: position, Ship: ship, ShipTypeID: typeID, System: system, Suggested: "DPS"}
	}
	comp := fleetComposition{
		Members: []fleetMemberRow{
			member(1, 11, "squad_member", "Loki", 29990, "Tama"),
			member(2, 11, "squad_member", "Tengu", 29984, "Tama"),
			member(3, 11, "squad_commander", "Loki", 29990, "Tama"),
			member(4, 11, "squad_member", "Tengu", 29984, "Kedama"),
			member(5, 11, "squad_member", "Tengu", 29984, "Tama"),
			member(6, 12, "squad_member", "Buzzard", 11192, "Nourvukaiken"),
		},
		Wings: []fleetWing{{ID: 1, Name: "Main Fleet", Pilots: 6, Units: []fleetSquad{{ID: 11, Name: "DPS"}, {ID: 12, Name: "Scout"}}}},
	}

	wing := fleetStructure(comp, fleetSight{All: true}, false)[0]
	if wing.System != "Tama" || wing.Here != 4 {
		t.Errorf("the wing is %d in %q, want 4 in Tama", wing.Here, wing.System)
	}
	if len(wing.RoleBar) != 1 || wing.RoleBar[0].Count != 6 {
		t.Errorf("the wing's roles are %+v, want 6 DPS", wing.RoleBar)
	}
	dps, scout := wing.Squads[0], wing.Squads[1]
	if dps.System != "" || scout.System != "Nourvukaiken" {
		t.Errorf("squads are in %q and %q, want only the one away from its wing named", dps.System, scout.System)
	}
	if dps.Commander == nil || dps.Commander.ID != 3 {
		t.Fatalf("the squad's commander is %+v, want pilot 3", dps.Commander)
	}
	var order, away []int64
	for _, m := range dps.Members {
		order = append(order, m.ID)
		if m.ShowSystem {
			away = append(away, m.ID)
		}
	}
	if want := []int64{2, 4, 5, 1}; !slices.Equal(order, want) {
		t.Errorf("pilots are in the order %v, want the same hulls together: %v", order, want)
	}
	if !slices.Equal(away, []int64{4}) {
		t.Errorf("pilots marked as elsewhere: %v, want only 4", away)
	}

	// Pilot 1 is no commander, so they see their own ship only.
	wing = fleetStructure(comp, fleetSight{In: true, own: map[int64]bool{1: true}}, false)[0]
	if wing.System != "" || wing.Squads[0].System != "" || wing.RoleBar != nil {
		t.Errorf("a squad member is told where the wing is (%q, %q) or its roles (%v)", wing.System, wing.Squads[0].System, wing.RoleBar)
	}
}
