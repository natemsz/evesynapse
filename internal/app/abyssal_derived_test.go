package app

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
)

func TestAbyssalModelFeatureVersionBumped(t *testing.T) {
	if abyssalModelFeatureVersion != "v4" {
		t.Fatalf("abyssalModelFeatureVersion = %q, want v4", abyssalModelFeatureVersion)
	}
}

func TestAbyssalDerivedModelFeatures14WinnersAndPropExcluded(t *testing.T) {
	// Each of the 14 Pass-2 single-feature winners adds exactly one +1 monotone
	// feature on top of the pre-existing baseline derived slots for that family.
	// propulsion_module speed_per_sig MUST NOT be model-visible.
	want := map[string][]int{
		"ancillary_shield_booster":  {+1, +1, +1},
		"armor_plate":               {+1, +1},
		"armor_repair_unit":         {+1, +1, +1},
		"capacitor_battery":         {+1},
		"damage_control":            {+1, +1, +1, +1},
		"drone_damage_modules":      {+1},
		"energy_neutralizer":        {+1, +1, +1},
		"heat_sink":                 {+1, +1},
		"magnetic_field_stabilizer": {+1, +1},
		"remote_armor_repairer":     {+1, +1, +1},
		"shield_booster":            {+1, +1, +1},
		"siege_module":              {+1},
		"smart_bomb":                {+1},
		"stasis_web":                {+1, +1},
		// Pre-existing untouched slot.
		"energy_nosferatu": {+1, +1},
	}
	for fam, exp := range want {
		got := abyssalDerivedMonotone(fam)
		if !slices.Equal(got, exp) {
			t.Errorf("family %s: abyssalDerivedMonotone = %v, want %v", fam, got, exp)
		}
	}
	if mono := abyssalDerivedMonotone("propulsion_module"); len(mono) != 0 {
		t.Errorf("propulsion_module must stay display-only, got monotone %v", mono)
	}
}

func TestAbyssalDerivedMonotonicityNegativeSDEAttrs(t *testing.T) {
	// 1. capacitor_battery: eff_cap_vs_neut uses SDE attr 2267 (negative, e.g. -28..-20).
	// A stronger neut resistance (-28% vs -20%) has a smaller denominator (0.72 vs 0.80)
	// and MUST yield a higher eff_cap_vs_neut feature (+1 monotone).
	specCap := abyssalFeatureSpec{
		Family:    "capacitor_battery",
		AttrIDs:   []int64{67, 2267},
		Dirs:      []float64{1, -1},
		CanonBase: map[int64]float64{67: 1000, 2267: -25},
		Monotone:  []int{1, 1, 1, 0}, // 2 attrs + 1 derived + zL
		Pooled:    false,
	}
	baseCap := map[int64]float64{67: 1000, 2267: -25}
	fWeak := abyssalExtractFeatures(specCap, map[int64]float64{67: 1000, 2267: -20}, baseCap, 0, 0, 0, 0)
	fStrong := abyssalExtractFeatures(specCap, map[int64]float64{67: 1000, 2267: -28}, baseCap, 0, 0, 0, 0)
	if len(fWeak) != len(specCap.Monotone) || len(fStrong) != len(specCap.Monotone) {
		t.Fatalf("capacitor_battery feature len mismatch: got %d/%d, want %d", len(fWeak), len(fStrong), len(specCap.Monotone))
	}
	dWeak := fWeak[len(specCap.AttrIDs)]
	dStrong := fStrong[len(specCap.AttrIDs)]
	if !(dStrong > dWeak) {
		t.Errorf("eff_cap_vs_neut orientation wrong: -28%% gave %v, -20%% gave %v (want stronger > weaker)", dStrong, dWeak)
	}

	// Pooled normalization: scaling cap bonus equally on both Rolls and Base
	// cancels out so size tiers align.
	specCapPooled := specCap
	specCapPooled.Pooled = true
	fLarge := abyssalExtractFeatures(specCapPooled, map[int64]float64{67: 5000, 2267: -25}, map[int64]float64{67: 5000, 2267: -25}, 0, 0, 0, 0)
	fSmall := abyssalExtractFeatures(specCapPooled, map[int64]float64{67: 500, 2267: -25}, map[int64]float64{67: 500, 2267: -25}, 0, 0, 0, 0)
	if math.Abs(fLarge[len(specCap.AttrIDs)]-fSmall[len(specCap.AttrIDs)]) > 1e-9 {
		t.Errorf("eff_cap_vs_neut should be pooled-normalized across sizes: large=%v small=%v", fLarge[len(specCap.AttrIDs)], fSmall[len(specCap.AttrIDs)])
	}

	// 2. siege_module: siege_rep_bonus_mult uses SDE 2347 (+100..+120) and 2346 (-50).
	// Higher 2347 (+120 vs +100) and more negative 2346 (-55 vs -45) MUST both increase the feature.
	// And siege_rep_bonus_mult is NOT pooled-normalized (raw), so a T2 base (+115/-50)
	// stays strictly higher than a T1 base (+100/-50) even when Pooled=true.
	specSiege := abyssalFeatureSpec{
		Family:    "siege_module",
		AttrIDs:   []int64{2347, 2346},
		Dirs:      []float64{1, -1},
		CanonBase: map[int64]float64{2347: 100, 2346: -50},
		Monotone:  []int{1, 1, 1, 0, 0}, // 2 attrs + 1 derived + zL + logMType
		Pooled:    true,
	}
	fT1 := abyssalExtractFeatures(specSiege, map[int64]float64{2347: 100, 2346: -50}, map[int64]float64{2347: 100, 2346: -50}, 0, 0, 0, 0)
	fT2 := abyssalExtractFeatures(specSiege, map[int64]float64{2347: 115, 2346: -50}, map[int64]float64{2347: 115, 2346: -50}, 0, 0, 0, 0)
	fFast := abyssalExtractFeatures(specSiege, map[int64]float64{2347: 100, 2346: -55}, map[int64]float64{2347: 100, 2346: -50}, 0, 0, 0, 0)
	dT1 := fT1[len(specSiege.AttrIDs)]
	dT2 := fT2[len(specSiege.AttrIDs)]
	dFast := fFast[len(specSiege.AttrIDs)]
	if !(dT2 > dT1) {
		t.Errorf("siege_rep_bonus_mult must stay raw (T2 > T1): T2=%v T1=%v", dT2, dT1)
	}
	if !(dFast > dT1) {
		t.Errorf("siege_rep_bonus_mult duration orientation wrong: -55%% gave %v, -50%% gave %v", dFast, dT1)
	}
	// Exact raw formula check: (1 + 100/100) / (1 - 50/100) = 2.0 / 0.5 = 4.0.
	if math.Abs(dT1-4.0) > 1e-9 {
		t.Errorf("siege_rep_bonus_mult raw value = %v, want 4.0", dT1)
	}
}

func TestAbyssalPropulsionSpeedPerSigDisplayOnly(t *testing.T) {
	in := abyssalScoringInputs{
		Family: "propulsion_module",
		Base:   map[int64]float64{20: 500, 554: 500},
		Rolls:  map[int64]float64{20: 560, 554: 450},
		Ranges: map[int64]abyssalRange{
			20:  {MinMult: 0.85, MaxMult: 1.15},
			554: {MinMult: 0.85, MaxMult: 1.15},
		},
		HighGood: map[int64]bool{20: true, 554: false},
		Weights: []db.AbyssalFamilyWeight{
			{Family: "propulsion_module", AttributeID: 20, Weight: 1.0},
			{Family: "propulsion_module", AttributeID: 554, Weight: 0.5},
		},
	}
	sc := scoreAbyssal(in)
	found := false
	for _, d := range sc.Derived {
		if d.Key == "speed_per_sig" {
			found = true
			if math.Abs(d.Value-(560.0/450.0)) > 1e-9 {
				t.Errorf("speed_per_sig value = %v, want %v", d.Value, 560.0/450.0)
			}
		}
	}
	if !found {
		t.Fatalf("expected speed_per_sig in UI derived stats, got %+v", sc.Derived)
	}
	// Model feature extraction must NOT include any derived feature for propulsion_module:
	// 2 attrs + 1 logMType = 3 features (zero derived features).
	spec := abyssalFeatureSpec{
		Family:    "propulsion_module",
		AttrIDs:   []int64{20, 554},
		Dirs:      []float64{1, -1},
		CanonBase: map[int64]float64{20: 500, 554: 500},
		Monotone:  []int{1, 1, 0},
	}
	vec := abyssalExtractFeatures(spec, in.Rolls, in.Base, 0, 0, 0, 0)
	if len(vec) != 3 {
		t.Fatalf("propulsion_module feature vector len = %d, want 3 (2 attrs + logMType, no derived feature)", len(vec))
	}
}

func TestAbyssalMarketplaceDerivedSearchAndSort(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	ctx := t.Context()
	now := time.Now().UTC()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("seed %q: %v", q, err)
		}
	}

	exec(`INSERT INTO sde_types (type_id, name) VALUES
		(47736, 'Abyssal Large Shield Booster'),
		(1952, 'Pithum A-Type Medium Shield Booster'),
		(47732, 'Unstable Large Shield Booster Mutaplasmid')`)

	seedItem := func(itemID int64, score, est float64, derived []abyssalDerived) {
		raw, _ := json.Marshal(derived)
		exec(`INSERT INTO abyssal_items (item_id, type_id, source_type_id, mutator_type_id, created_by,
			attributes, fetched_at, first_seen_at, last_seen_at,
			family, score, percentiles, derived_stats, est_value, est_basis, est_scope, est_comps, premium_mult, scored_at)
			VALUES ($1, 47736, 1952, 47732, 9001, '[]', $2, $2, $2,
			'shield_booster', $3, '{"68":0.8}', $4::jsonb, $5, 'ladder', 'between', 10, 1, $2)`,
			itemID, now, score, string(raw), est)
	}

	// Item 960001: high per_gj_per_sec (4.2)
	seedItem(960001, 0.70, 500e6, []abyssalDerived{
		{Key: "per_second", Label: "Shield boost per second", Value: 120, Percentile: 0.70},
		{Key: "per_gj_per_sec", Label: "Shield boost per GJ/s", Value: 4.2, Percentile: 0.90},
	})
	// Item 960002: lower per_gj_per_sec (1.8), higher roll score (0.95)
	seedItem(960002, 0.95, 900e6, []abyssalDerived{
		{Key: "per_second", Label: "Shield boost per second", Value: 150, Percentile: 0.95},
		{Key: "per_gj_per_sec", Label: "Shield boost per GJ/s", Value: 1.8, Percentile: 0.40},
	})
	// Item 960003: no per_gj_per_sec stat
	seedItem(960003, 0.80, 700e6, []abyssalDerived{})

	// Item 960004: smaller raw value (3.0) than 960001 (4.2) but higher normalized pct (0.96 vs 0.90)
	// to verify derived_desc sorts by normalized pct across module sizes rather than raw value.
	seedItem(960004, 0.85, 600e6, []abyssalDerived{
		{Key: "per_second", Label: "Shield boost per second", Value: 90, Percentile: 0.85},
		{Key: "per_gj_per_sec", Label: "Shield boost per GJ/s", Value: 3.0, Percentile: 0.96},
	})

	// No-family URL must ignore derived_key / derived_min so unscoped requests never scan jsonb.
	_, noFam := getAnon(t, app, "/market/abyssal/?status=all&derived_key=per_gj_per_sec&derived_min=3.0")
	mustContain(t, "no-family ignores derived", noFam, "4 rolled items", "pick=960001", "pick=960002", "pick=960003", "pick=960004")
	if strings.Contains(noFam, "Derived: Output/s per GJ") {
		t.Error("no-family URL should not activate derived filter chip")
	}

	// Filter by family=shield_booster&derived_key=per_gj_per_sec&derived_min=3.5:
	// only 960001 qualifies, and the active chip appears.
	_, filtered := getAnon(t, app, "/market/abyssal/?status=all&family=shield_booster&derived_key=per_gj_per_sec&derived_min=3.5")
	mustContain(t, "derived filter", filtered, "1 rolled item", "pick=960001", "Derived: Output/s per GJ &gt;= 3.5")
	if strings.Contains(filtered, "pick=960002") || strings.Contains(filtered, "pick=960003") || strings.Contains(filtered, "pick=960004") {
		t.Error("derived_min=3.5 included items below threshold or missing derived stat")
	}

	// Incompatible derived_key for shield_booster (e.g. per_cpu) must be cleared rather than returning 0 rows.
	_, incompat := getAnon(t, app, "/market/abyssal/?status=all&family=shield_booster&derived_key=per_cpu")
	mustContain(t, "incompatible derived key cleared", incompat, "4 rolled items", "pick=960001", "pick=960002", "pick=960003", "pick=960004")
	if strings.Contains(incompat, "Derived: Output per CPU") {
		t.Error("incompatible derived_key should be cleared, not active")
	}

	// sort=derived_desc without a derived_key must fall back to newest rather than mixing stats.
	_, noKeySort := getAnon(t, app, "/market/abyssal/?status=all&family=shield_booster&sort=derived_desc")
	mustContain(t, "derived_desc without key falls back", noKeySort, "4 rolled items", `value="newest" selected`)

	// Sort by derived_desc with family=shield_booster&derived_key=per_gj_per_sec:
	// 960004 (pct 0.96, val 3.0) must appear before 960001 (pct 0.90, val 4.2) before 960002 (pct 0.40, val 1.8),
	// and 960003 (missing key) is excluded.
	_, sorted := getAnon(t, app, "/market/abyssal/?status=all&family=shield_booster&derived_key=per_gj_per_sec&sort=derived_desc")
	mustContain(t, "derived sort", sorted, "3 rolled items", "pick=960004", "pick=960001", "pick=960002")
	if strings.Contains(sorted, "pick=960003") {
		t.Error("derived_key=per_gj_per_sec included item missing that derived stat")
	}
	i4 := strings.Index(sorted, "pick=960004")
	i1 := strings.Index(sorted, "pick=960001")
	i2 := strings.Index(sorted, "pick=960002")
	if i4 < 0 || i1 < 0 || i2 < 0 || !(i4 < i1 && i1 < i2) {
		t.Errorf("derived_desc sort order wrong: pick=960004 at %d, pick=960001 at %d, pick=960002 at %d (want 960004 < 960001 < 960002)", i4, i1, i2)
	}
}

func TestAbyssalDerivedAllFamiliesFeatureLenAndFinite(t *testing.T) {
	families := []string{
		"ancillary_shield_booster",
		"armor_plate",
		"armor_repair_unit",
		"ballistic_control_system",
		"capacitor_battery",
		"damage_control",
		"drone_damage_modules",
		"energy_neutralizer",
		"energy_nosferatu",
		"entropic_radiation_sink",
		"gyrostabilizer",
		"heat_sink",
		"magnetic_field_stabilizer",
		"propulsion_module",
		"remote_armor_repairer",
		"shield_booster",
		"siege_module",
		"smart_bomb",
		"stasis_web",
		"vorton_projector_upgrade",
	}
	weights := []db.AbyssalFamilyWeight{
		{AttributeID: 68, Weight: 1.0},
		{AttributeID: 84, Weight: 1.0},
		{AttributeID: 73, Weight: 0.5},
		{AttributeID: 6, Weight: 0.5},
		{AttributeID: 30, Weight: 0.3},
		{AttributeID: 50, Weight: 0.3},
	}
	highGood := map[int64]bool{68: true, 84: true, 73: false, 6: false, 30: false, 50: false}
	canonBase := map[int64]float64{68: 400, 84: 400, 73: 4000, 6: 200, 30: 100, 50: 40}
	zeroRolls := map[int64]float64{68: 0, 84: 0, 73: 0, 6: 0, 30: 0, 50: 0}
	for _, fam := range families {
		for _, pooled := range []bool{false, true} {
			spec := buildAbyssalFeatureSpec(fam, weights, highGood, canonBase, pooled, false)
			x := abyssalExtractFeatures(spec, zeroRolls, canonBase, 0.1, 0.2, 0, math.Log(50e6))
			if len(x) != len(spec.Monotone) {
				t.Errorf("%s (pooled=%v): len(x)=%d, want %d", fam, pooled, len(x), len(spec.Monotone))
			}
			for i, v := range x {
				if math.IsNaN(v) || math.IsInf(v, 0) {
					t.Errorf("%s (pooled=%v): non-finite feature[%d]=%v", fam, pooled, i, v)
				}
			}
		}
	}
}

func TestAbyssalPrimaryAbsPreservedForNonRepDerivedFamilies(t *testing.T) {
	plate := scoreAbyssal(abyssalScoringInputs{
		Family: "armor_plate",
		Base:   map[int64]float64{1159: 4000, 30: 250},
		Rolls:  map[int64]float64{1159: 4400, 30: 260},
		Ranges: map[int64]abyssalRange{
			1159: {MinMult: 0.85, MaxMult: 1.15},
			30:   {MinMult: 0.85, MaxMult: 1.15},
		},
		HighGood: map[int64]bool{1159: true, 30: false},
		Weights: []db.AbyssalFamilyWeight{
			{Family: "armor_plate", AttributeID: 1159, Weight: 1.0},
			{Family: "armor_plate", AttributeID: 30, Weight: 0.3, PenaltyOnly: true},
		},
	})
	if len(plate.Derived) == 0 {
		t.Fatalf("expected armor_plate derived stats")
	}
	if plate.PrimaryAbs != 4400 {
		t.Fatalf("armor_plate PrimaryAbs = %v, want 4400 (raw HP, not derived hp/pg)", plate.PrimaryAbs)
	}
}

func TestAbyssalHeatSinkAndMagStabGainPerCPU(t *testing.T) {
	for _, fam := range []string{"heat_sink", "magnetic_field_stabilizer"} {
		base := map[int64]float64{64: 1.10, 204: 0.90, 50: 30}
		rolls := map[int64]float64{64: 1.15, 204: 0.88, 50: 25}
		ranges := map[int64]abyssalRange{
			64:  {MinMult: 0.95, MaxMult: 1.10},
			204: {MinMult: 0.90, MaxMult: 1.05},
			50:  {MinMult: 0.80, MaxMult: 1.20},
		}
		ds, _ := abyssalDerivedStatsList(abyssalScoringInputs{
			Family: fam, Base: base, Rolls: rolls, Ranges: ranges,
		})
		var found bool
		wantMult := 1.15 / 0.88
		wantGainPerCPU := (wantMult - 1.0) / 25.0
		for _, d := range ds {
			if d.Key == "output_per_cpu" {
				found = true
				if d.Label != "DPS gain per CPU" {
					t.Errorf("%s output_per_cpu label = %q, want DPS gain per CPU", fam, d.Label)
				}
				if math.Abs(d.Value-wantGainPerCPU) > 1e-6 {
					t.Errorf("%s output_per_cpu = %v, want %v ((dps_mult-1)/cpu)", fam, d.Value, wantGainPerCPU)
				}
				if d.Percentile <= 0 || d.Percentile > 1 {
					t.Errorf("%s output_per_cpu pct = %v, want in (0, 1]", fam, d.Percentile)
				}
			}
		}
		if !found {
			t.Fatalf("%s missing output_per_cpu derived stat", fam)
		}
		// Model feature parity: (dps_mult - 1) / cpu.
		spec := buildAbyssalFeatureSpec(fam, []db.AbyssalFamilyWeight{
			{AttributeID: 64, Weight: 1.0}, {AttributeID: 204, Weight: 1.0}, {AttributeID: 50, Weight: 0.3},
		}, map[int64]bool{64: true, 204: false, 50: false}, base, false, false)
		x := abyssalExtractFeatures(spec, rolls, base, 0, 0, 0, 0)
		// 3 raw attrs + dps_mult + (dps_mult-1)/cpu + zL
		gotFeat := x[4]
		if math.Abs(gotFeat-wantGainPerCPU) > 1e-6 {
			t.Errorf("%s model feature (dps_mult-1)/cpu = %v, want %v", fam, gotFeat, wantGainPerCPU)
		}
	}
}

func TestAbyssalDerivedPlaceholderEdgeAndNosferatu(t *testing.T) {
	// Degenerate range (best == worst) must emit Percentile = -1, never 0.5.
	ds, _ := abyssalDerivedStatsList(abyssalScoringInputs{
		Family: "armor_plate",
		Base:   map[int64]float64{1159: 4000, 30: 250},
		Rolls:  map[int64]float64{1159: 4000, 30: 250},
		Ranges: map[int64]abyssalRange{}, // unrolled -> worst == best
	})
	if len(ds) != 1 || ds[0].Percentile != -1 {
		t.Fatalf("unrolled armor_plate derived = %+v, want Percentile=-1", ds)
	}
	// Energy nosferatu emits bounded per_second.
	nos, _ := abyssalDerivedStatsList(abyssalScoringInputs{
		Family: "energy_nosferatu",
		Base:   map[int64]float64{90: 100, 73: 10000},
		Rolls:  map[int64]float64{90: 115, 73: 9000},
		Ranges: map[int64]abyssalRange{
			90: {MinMult: 0.85, MaxMult: 1.20},
			73: {MinMult: 0.85, MaxMult: 1.15},
		},
	})
	if len(nos) != 1 || nos[0].Key != "per_second" || nos[0].Percentile <= 0 {
		t.Fatalf("energy_nosferatu derived = %+v, want bounded per_second", nos)
	}
}
