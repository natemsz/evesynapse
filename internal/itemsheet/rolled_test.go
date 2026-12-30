package itemsheet

import "testing"

func TestBuildRollsDivergingBarsAndRangeEndpoints(t *testing.T) {
	// Lower-is-better stats (CPU, Capacitor Need) and higher-is-better
	// negative stats (Velocity Bonus) all run left-to-right from smaller
	// to larger magnitude: additions grow right from the base tick,
	// subtractions grow left, and Good controls green vs red.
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
			50: {MinMult: 0.8, MaxMult: 1.5},  // base at 29%, added CPU pos 80% -> red bar [29, 80] width 51
			6:  {MinMult: 0.95, MaxMult: 1.7}, // base at 7%, added cap pos 10% -> red bar [7, 10] width 3
			20: {MinMult: 0.9, MaxMult: 1.14}, // base at 42%, added web pos 89% -> green bar [42, 89] width 47
		},
	}

	got := BuildRolls(src, rolls, pcts, fb)
	if len(got) != 3 {
		t.Fatalf("got %d rows, want 3", len(got))
	}

	cpu := got[0]
	if cpu.Good || !cpu.HasBaseRoll || cpu.BaseRollPct != 29 || cpu.RollPos != 80 {
		t.Errorf("CPU: good=%v hasBase=%v basePct=%d pos=%d, want false/true/29/80", cpu.Good, cpu.HasBaseRoll, cpu.BaseRollPct, cpu.RollPos)
	}
	if cpu.RollBarX != 29 || cpu.RollBarW != 51 {
		t.Errorf("CPU bar: x=%d w=%d, want 29/51", cpu.RollBarX, cpu.RollBarW)
	}
	if cpu.WorstValue != "20 tf" || cpu.BestValue != "37.5 tf" {
		t.Errorf("CPU range endpoints: left=%q right=%q, want 20 tf / 37.5 tf", cpu.WorstValue, cpu.BestValue)
	}

	capNeed := got[1]
	if capNeed.Good || capNeed.BaseRollPct != 7 || capNeed.RollPos != 10 || capNeed.RollBarX != 7 || capNeed.RollBarW != 3 {
		t.Errorf("Cap Need: good=%v base=%d pos=%d x=%d w=%d, want false/7/10/7/3", capNeed.Good, capNeed.BaseRollPct, capNeed.RollPos, capNeed.RollBarX, capNeed.RollBarW)
	}

	web := got[2]
	if !web.Good || web.Delta != "+11.6%" {
		t.Errorf("Velocity Bonus: good=%v delta=%q, want true/+11.6%%", web.Good, web.Delta)
	}
	if web.BaseRollPct != 42 || web.RollPos != 89 || web.RollBarX != 42 || web.RollBarW != 47 {
		t.Errorf("Velocity Bonus bar: base=%d pos=%d x=%d w=%d, want 42/89/42/47", web.BaseRollPct, web.RollPos, web.RollBarX, web.RollBarW)
	}
	if web.WorstValue != "-54%" || web.BestValue != "-68.4%" {
		t.Errorf("Velocity Bonus endpoints: left=%q right=%q, want -54%% / -68.4%%", web.WorstValue, web.BestValue)
	}
}

func TestRollLabelsAndJumpDriveSectionIDs(t *testing.T) {
	// Attribute 72 (capacityBonus) is Shield Hitpoint Bonus in the EVE SDE.
	if got := ShortRollLabel(72); got != "Shield HP Bonus" {
		t.Errorf("ShortRollLabel(72) = %q, want %q", got, "Shield HP Bonus")
	}
	// Jump drive attributes 1541 (jumpHarmonicsModifier) and 1971
	// (jumpFatigueMultiplier) must appear in the Jump Drive section.
	for _, id := range []int64{1541, 1971} {
		sec, ok := sectionOf(0, id)
		if !ok || sec != "Jump Drive" {
			t.Errorf("sectionOf(0, %d) = (%q, %v), want (%q, true)", id, sec, ok, "Jump Drive")
		}
	}
}
