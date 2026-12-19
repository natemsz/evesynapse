package fitview

import (
	"testing"

	"evesynapse/internal/fit"
	"evesynapse/internal/itemsheet"
)

// Each damage source carries its own glyph kind: missiles, drones
// and fighters are told apart by glyph, and a source with no volley
// leaves the figure empty.
func TestDamageSourcesCarryGlyphKinds(t *testing.T) {
	st := FitBuildStats(&fit.Result{
		MissileDPS: 633.3, MissileVolley: 1070,
		DroneDPS: 60.1, DroneVolley: 240,
		FighterDPS: 900, FighterVolley: 3000,
		SmartbombDPS: 120,
	})
	want := []FitDamageSource{
		{Kind: itemsheet.KindMissile, Label: "Missiles", DPS: "633.3", Volley: "1,070"},
		{Kind: itemsheet.KindDrones, Label: "Drones", DPS: "60.1", Volley: "240"},
		{Kind: itemsheet.KindFighter, Label: "Fighters", DPS: "900", Volley: "3,000"},
		{Kind: itemsheet.KindHeat, Label: "Smartbombs", DPS: "120"},
	}
	if len(st.DamageFrom) != len(want) {
		t.Fatalf("DamageFrom = %+v, want %+v", st.DamageFrom, want)
	}
	for i, w := range want {
		if st.DamageFrom[i] != w {
			t.Errorf("DamageFrom[%d] = %+v, want %+v", i, st.DamageFrom[i], w)
		}
	}
	if got := FitBuildStats(&fit.Result{}).DamageFrom; len(got) != 0 {
		t.Errorf("no damage: DamageFrom = %+v, want empty", got)
	}
}
