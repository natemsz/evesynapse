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
		TurretDPS: 412, TurretVolley: 1850,
		MissileDPS: 633.3, MissileVolley: 1070,
		DroneDPS: 60.1, DroneVolley: 240,
		FighterDPS: 900, FighterVolley: 3000,
		SmartbombDPS: 120, BreacherDPS: 45,
	})
	want := []FitDamageSource{
		{Kind: itemsheet.KindTurret, Label: "Turrets", DPS: "412", Volley: "1,850"},
		{Kind: itemsheet.KindMissile, Label: "Missiles", DPS: "633.3", Volley: "1,070"},
		{Kind: itemsheet.KindDrones, Label: "Drones", DPS: "60.1", Volley: "240"},
		{Kind: itemsheet.KindFighter, Label: "Fighters", DPS: "900", Volley: "3,000"},
		{Kind: itemsheet.KindSmartbomb, Label: "Smartbombs", DPS: "120"},
		{Kind: itemsheet.KindBreacher, Label: "Breacher pods, up to", DPS: "45"},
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

// A launcher tooltip and its charge drawer figures wear the
// missile glyph; the explosion radius keeps the signature glyph,
// and the damage-at-range legend group for missiles carries the
// missile kind.
func TestMissileKindOnLauncherSurfaces(t *testing.T) {
	const launcher, charge = 100, 200
	key := fit.ChargeAttrKey(launcher, "", charge)
	res := &fit.Result{
		WeaponDPS:    map[string]float64{key: 633.3},
		WeaponVolley: map[string]float64{key: 1070},
		Weapons: []fit.WeaponReach{{
			Kind: fit.ReachMissile, Count: 1,
			TypeID: launcher,
			DPS:    633.3, Range: 60000, ExplosionRadius: 140,
		}},
	}
	snap := &fit.Snapshot{TypeEffects: map[int64][]int64{launcher: {fit.EffectLauncherFitted}}}
	for _, line := range FitTipLinesCharge(res, snap, launcher, "", charge, map[int64]float64{}) {
		if line.Label == "DPS" || line.Label == "Volley" {
			if line.Kind != itemsheet.KindMissile {
				t.Errorf("tooltip %s kind = %q, want %q", line.Label, line.Kind, itemsheet.KindMissile)
			}
		}
	}
	wantFigs := map[string]string{"DPS": itemsheet.KindMissile, "Flight range": itemsheet.KindMissile, "Explosion radius": itemsheet.KindSignature}
	for _, fig := range FitChargeFigs(res, launcher, map[int64]bool{launcher: true}) {
		if want, ok := wantFigs[fig.Label]; ok && fig.Kind != want {
			t.Errorf("charge figure %s kind = %q, want %q", fig.Label, fig.Kind, want)
		}
		delete(wantFigs, fig.Label)
	}
	if len(wantFigs) != 0 {
		t.Errorf("charge figures missing %v", wantFigs)
	}
	groups := fitRangeGroups(res.Weapons, func(int64) string { return "Heavy Missile Launcher" })
	if len(groups) != 1 || groups[0].Kind != itemsheet.KindMissile {
		t.Errorf("range groups = %+v, want one missile group", groups)
	}
}
