package fitview

import (
	"strings"
	"testing"

	"evesynapse/internal/fit"
)

func TestFitFighterDeckViewIncludesSpeedAndRecallMode(t *testing.T) {
	const (
		carrierID int64 = 23757
		fighterID int64 = 23055
	)
	snap := &fit.Snapshot{
		Attrs: map[int64]map[int64]float64{
			carrierID: {
				fit.AttrFighterTubes:      2,
				fit.AttrFighterLightSlots: 2,
				fit.AttrFighterCapacity:   50000,
			},
			fighterID: {
				fit.AttrFighterSquadronMaxSize:       9,
				fit.AttrFighterSquadronIsLight:       1,
				fit.AttrMaxVelocity:                  1500,
				fit.AttrSignatureRadius:              25,
				fit.AttrShieldCapacity:               3600,
				fit.AttrShieldEM:                     1,
				fit.AttrShieldThermal:                1,
				fit.AttrShieldKinetic:                0.8,
				fit.AttrShieldExplosive:              0.8,
				fit.AttrFighterMWDSpeedBonus:         100,
				fit.AttrFighterMWDDuration:           15000,
				fit.AttrFighterAttackMissileMult:     1,
				fit.AttrFighterAttackMissileDuration: 4000,
				fit.AttrFighterAttackMissileOptimal:  9600,
				fit.AttrFighterAttackMissileFalloff:  5000,
				2227:                                 100,
			},
		},
		TypeEffects: map[int64][]int64{
			fighterID: {
				fit.EffectFighterAttack,
				fit.EffectFighterMWD,
				fit.EffectFighterMissiles,
			},
		},
		Physics: map[int64]fit.Physics{
			fighterID: {Volume: 1000},
		},
	}

	// Auto mode: both tubes fill, and each armed tube carries Speed + MWD stats in Sub.
	items := []fit.ItemInput{{TypeID: fighterID, Quantity: 18}}
	res := fit.Compute(snap, carrierID, items, nil, nil, nil)
	deck := FitFighterDeckView(res, snap, func(int64) string { return "Templar II" }, false)
	if deck == nil || deck.Launched != 2 || len(deck.Tubes) != 2 {
		t.Fatalf("deck = %+v, want 2 launched tubes", deck)
	}
	var gotLabels []string
	for _, sub := range deck.Tubes[0].Sub {
		gotLabels = append(gotLabels, sub.Label+":"+sub.Value)
	}
	joined := strings.Join(gotLabels, " | ")
	for _, want := range []string{"Volley:900", "Damage:EM", "Range:9.6 + 5 km", "Speed:1,500 m/s", "MWD:3,000 m/s (15s)", "Sig:25 m", "Shield EHP:4,000/ea"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("tube 1 Sub = %q, missing %q", joined, want)
		}
	}

	// All 18 fighters loaded in 2 tubes: 0 remain in hangar, so FighterHangarUsed == 0.
	if res.FighterHangarUsed != 0 {
		t.Fatalf("all-in-tubes FighterHangarUsed = %v, want 0", res.FighterHangarUsed)
	}

	// Explicit recall of tube 1 ([0, fighterID]) moves 9 fighters back to hangar (9,000 m3).
	itemsOne := []fit.ItemInput{{TypeID: fighterID, Quantity: 18}}
	ApplyFighterTubes(itemsOne, snap, []int64{0, fighterID})
	resOne := fit.Compute(snap, carrierID, itemsOne, nil, nil, nil)
	if resOne.SquadronsLaunched != 1 || resOne.FighterTubesList[0].TypeID != 0 || resOne.FighterTubesList[1].TypeID != fighterID {
		t.Fatalf("partial recall tubes = %+v, want [0, %d]", resOne.FighterTubesList, fighterID)
	}
	if resOne.FighterHangarUsed != 9000 {
		t.Fatalf("partial recall FighterHangarUsed = %v, want 9000", resOne.FighterHangarUsed)
	}

	// Explicit recall-all ([0, 0]) moves all 18 fighters to hangar (18,000 m3).
	itemsEmpty := []fit.ItemInput{{TypeID: fighterID, Quantity: 18}}
	ApplyFighterTubes(itemsEmpty, snap, []int64{0, 0})
	resEmpty := fit.Compute(snap, carrierID, itemsEmpty, nil, nil, nil)
	if resEmpty.SquadronsLaunched != 0 {
		t.Fatalf("recall-all launched = %d, want 0", resEmpty.SquadronsLaunched)
	}
	if resEmpty.FighterHangarUsed != 18000 {
		t.Fatalf("recall-all FighterHangarUsed = %v, want 18000", resEmpty.FighterHangarUsed)
	}
}
