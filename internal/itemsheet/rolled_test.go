package itemsheet

import "testing"

func TestBuildRollsDivergingBarsAndRangeEndpoints(t *testing.T) {
	// Stasis webifier style negative speedFactor (high_is_good=true) and
	// lower-is-better CPU / Capacitor Need.
	src := &Sheet{
		Sections: []Section{{
			Title: "Electronic Warfare",
			Rows: []Row{
				{AttributeID: 50, Name: "cpu", Label: "CPU", Value: "25 tf", Raw: 25, HighIsGood: false, unitID: 106, unitName: "tf"},
				{AttributeID: 6, Name: "capacitorNeed", Label: "Capacitor Need", Value: "5 GJ", Raw: 5, HighIsGood: false, unitID: 114, unitName: "GJ"},
				{AttributeID: 20, Name: "speedFactor", Label: "Velocity Bonus", Value: "-60%", Raw: -60, HighIsGood: true, unitID: 105, unitName: "%"},
			},
		}},
		values: map[int64]float64{50: 25, 6: 5, 20: -60},
	}
	rolls := map[int64]float64{
		50: 34.77,
		6:  5.35,
		20: -66.93,
	}
	pcts := map[int64]float64{
		50: 0.20,
		6:  0.90,
		20: 0.89,
	}
	fb := RollFallback{
		Ranges: map[int64]MutRange{
			50: {MinMult: 0.8, MaxMult: 1.5},  // base at 71%, rolled 20% -> red bar [20, 71] width 51
			6:  {MinMult: 0.95, MaxMult: 1.7}, // base at 93%, rolled 90% -> red sliver [90, 93] width 3
			20: {MinMult: 0.9, MaxMult: 1.14}, // base at 42%, rolled 89% -> green bar [42, 89] width 47
		},
	}

	got := BuildRolls(src, rolls, pcts, fb)
	if len(got) != 3 {
		t.Fatalf("got %d rows, want 3", len(got))
	}

	cpu := got[0]
	if cpu.Good || !cpu.HasBaseRoll || cpu.BaseRollPct != 71 {
		t.Errorf("CPU: good=%v hasBase=%v basePct=%d, want false/true/71", cpu.Good, cpu.HasBaseRoll, cpu.BaseRollPct)
	}
	if cpu.RollBarX != 20 || cpu.RollBarW != 51 {
		t.Errorf("CPU bar: x=%d w=%d, want 20/51", cpu.RollBarX, cpu.RollBarW)
	}
	if cpu.WorstValue == "" || cpu.BestValue == "" {
		t.Errorf("CPU range endpoints missing: worst=%q best=%q", cpu.WorstValue, cpu.BestValue)
	}

	capNeed := got[1]
	if capNeed.Good || capNeed.RollBarX != 90 || capNeed.RollBarW != 3 {
		t.Errorf("Cap Need: good=%v x=%d w=%d, want false/90/3", capNeed.Good, capNeed.RollBarX, capNeed.RollBarW)
	}

	web := got[2]
	if !web.Good || web.Delta != "+11.6%" {
		t.Errorf("Velocity Bonus: good=%v delta=%q, want true/+11.6%%", web.Good, web.Delta)
	}
	if web.BaseRollPct != 42 || web.RollBarX != 42 || web.RollBarW != 47 {
		t.Errorf("Velocity Bonus bar: base=%d x=%d w=%d, want 42/42/47", web.BaseRollPct, web.RollBarX, web.RollBarW)
	}
	if web.WorstValue != "-54%" || web.BestValue != "-68.4%" {
		t.Errorf("Velocity Bonus endpoints: worst=%q best=%q, want -54%% / -68.4%%", web.WorstValue, web.BestValue)
	}
}
