package app

import (
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
)

func TestAbyssalPriorFeatureSpecDropsLogM(t *testing.T) {
	weights := []db.AbyssalFamilyWeight{
		{Family: "shield_booster", AttributeID: 68, Weight: 1.0},
		{Family: "shield_booster", AttributeID: 73, Weight: 0.5},
	}
	highGood := map[int64]bool{68: true, 73: false}
	canonBase := map[int64]float64{68: 400, 73: 4000}

	pooledSpec := buildAbyssalFeatureSpec("shield_booster", weights, highGood, canonBase, true, false)
	priorSpec := buildAbyssalPriorFeatureSpec("shield_booster", weights, highGood, canonBase)

	if !pooledSpec.HasLogM {
		t.Fatalf("Tier-2 pooled spec should keep HasLogM=true")
	}
	if priorSpec.HasLogM {
		t.Fatalf("famPrior spec must have HasLogM=false")
	}
	if len(priorSpec.Monotone) != len(pooledSpec.Monotone)-1 {
		t.Fatalf("priorSpec.Monotone len = %d, want %d (pooled minus logM)", len(priorSpec.Monotone), len(pooledSpec.Monotone)-1)
	}

	rolls := map[int64]float64{68: 440, 73: 3800}
	vPooledSmall := abyssalExtractFeatures(pooledSpec, rolls, canonBase, 0.2, 0.3, 0, math.Log(10e6))
	vPooledCap := abyssalExtractFeatures(pooledSpec, rolls, canonBase, 0.2, 0.3, 0, math.Log(5e9))
	if len(vPooledSmall) != len(pooledSpec.Monotone) {
		t.Fatalf("pooled feature len = %d, want %d", len(vPooledSmall), len(pooledSpec.Monotone))
	}
	if math.Abs(vPooledSmall[len(vPooledSmall)-1]-vPooledCap[len(vPooledCap)-1]) < 1.0 {
		t.Fatalf("Tier-2 pooled spec should still include logM")
	}

	vSmall := abyssalExtractFeatures(priorSpec, rolls, canonBase, 0.2, 0.3, 0, math.Log(10e6))
	vCapital := abyssalExtractFeatures(priorSpec, rolls, canonBase, 0.2, 0.3, 0, math.Log(5e9))
	if len(vSmall) != len(priorSpec.Monotone) {
		t.Fatalf("prior feature len = %d, want %d", len(vSmall), len(priorSpec.Monotone))
	}
	for i := range vSmall {
		if math.Abs(vSmall[i]-vCapital[i]) > 1e-9 {
			t.Errorf("famPrior feature[%d] changed with logM: small=%v capital=%v", i, vSmall[i], vCapital[i])
		}
	}

	// End-to-end train + PredictRawMean on priorSpec verifies xgoboost vector alignment.
	now := time.Now().UTC()
	rows := make([]abyssalLearnRow, 60)
	for i := range rows {
		r := map[int64]float64{68: 360 + float64(i)*3, 73: 4200 - float64(i)*10}
		zL := 0.05 * float64(i%10)
		rows[i] = abyssalLearnRow{
			ItemID:   int64(1000 + i),
			IssuerID: int64(5000 + i),
			X:        abyssalExtractFeatures(priorSpec, r, canonBase, zL, zL+0.1, 0, math.Log(10e6)),
			Y:        zL + 0.15 + 0.01*float64(i%5),
			W:        1,
			ZL:       zL,
			ZRec:     zL + 0.1,
			Seen:     now.Add(-time.Duration(60-i) * time.Hour),
			Sold:     true,
		}
	}
	learned := abyssalLearnModel(rows, priorSpec)
	if learned == nil || learned.Fit.Comps < abyssalLearnMinComps {
		t.Fatalf("expected priorSpec model to fit, got %+v", learned)
	}
	predSmall, okSmall := learned.PredictRawMean(vSmall, 0)
	predCap, okCap := learned.PredictRawMean(vCapital, 0)
	if !okSmall || !okCap {
		t.Fatalf("PredictRawMean failed on priorSpec: okSmall=%v okCap=%v", okSmall, okCap)
	}
	if math.Abs(predSmall-predCap) > 1e-9 {
		t.Errorf("priorSpec PredictRawMean changed with logM: small=%v cap=%v", predSmall, predCap)
	}
}

func TestAbyssalPoolSubtypeSplitsMWDAndAfterburner(t *testing.T) {
	mwdSub := abyssalPoolSubtype("propulsion_module",
		map[int64]float64{20: 500, 554: 500},
		map[int64]abyssalRange{554: {MinMult: 0.85, MaxMult: 1.15}},
	)
	if mwdSub != "mwd" {
		t.Errorf("MWD subtype = %q, want mwd", mwdSub)
	}
	mwdRangeOnly := abyssalPoolSubtype("propulsion_module",
		map[int64]float64{20: 500},
		map[int64]abyssalRange{554: {MinMult: 0.85, MaxMult: 1.15}},
	)
	if mwdRangeOnly != "mwd" {
		t.Errorf("MWD range-only subtype = %q, want mwd", mwdRangeOnly)
	}
	abSub := abyssalPoolSubtype("propulsion_module",
		map[int64]float64{20: 135, 6: 20},
		map[int64]abyssalRange{20: {MinMult: 0.85, MaxMult: 1.15}},
	)
	if abSub != "ab" {
		t.Errorf("Afterburner subtype = %q, want ab", abSub)
	}
	otherSub := abyssalPoolSubtype("shield_booster",
		map[int64]float64{68: 400},
		map[int64]abyssalRange{68: {MinMult: 0.85, MaxMult: 1.15}},
	)
	if otherSub != "" {
		t.Errorf("non-propulsion subtype = %q, want empty", otherSub)
	}
}

func TestAbyssalPriorBeatsStandaloneGate(t *testing.T) {
	standaloneGood := &abyssalLearned{Fit: abyssalFamilyFitRecord{UseModel: true, HasBacktest: true, MAEModel: 0.22}}
	priorWorse := &abyssalLearned{Fit: abyssalFamilyFitRecord{UseModel: true, HasBacktest: true, MAEModel: 0.31}}
	priorTie := &abyssalLearned{Fit: abyssalFamilyFitRecord{UseModel: true, HasBacktest: true, MAEModel: 0.22}}
	priorBetter := &abyssalLearned{Fit: abyssalFamilyFitRecord{UseModel: true, HasBacktest: true, MAEModel: 0.19}}
	standaloneFailedBetter := &abyssalLearned{Fit: abyssalFamilyFitRecord{UseModel: false, HasBacktest: true, MAEModel: 0.25}}
	standaloneUnused := &abyssalLearned{Fit: abyssalFamilyFitRecord{UseModel: false, HasBacktest: false}}
	priorUnused := &abyssalLearned{Fit: abyssalFamilyFitRecord{UseModel: false, HasBacktest: true, MAEModel: 0.10}}

	if abyssalPriorBeatsStandalone(standaloneGood, priorWorse) {
		t.Error("worse famPrior must not override standalone")
	}
	if abyssalPriorBeatsStandalone(standaloneGood, priorTie) {
		t.Error("tied famPrior must not override standalone")
	}
	if !abyssalPriorBeatsStandalone(standaloneGood, priorBetter) {
		t.Error("strictly better famPrior should be accepted")
	}
	if abyssalPriorBeatsStandalone(standaloneFailedBetter, priorWorse) {
		t.Error("worse famPrior must NOT override standalone even when standalone failed the ladder gate")
	}
	if !abyssalPriorBeatsStandalone(standaloneUnused, priorWorse) {
		t.Error("usable famPrior should be accepted when standalone has no backtest")
	}
	if abyssalPriorBeatsStandalone(standaloneUnused, priorUnused) {
		t.Error("unusable famPrior must not be accepted")
	}
}

func TestAbyssalPriorBlendWeightSmoothAndNoCliff(t *testing.T) {
	if w := abyssalPriorBlendWeight(40); w != 1.0 {
		t.Errorf("blendWeight(40) = %v, want 1.0", w)
	}
	if w := abyssalPriorBlendWeight(60); w != 1.0 {
		t.Errorf("blendWeight(60) = %v, want 1.0", w)
	}
	w119 := abyssalPriorBlendWeight(119)
	w120 := abyssalPriorBlendWeight(120)
	if math.Abs(w119-w120) > 0.02 {
		t.Errorf("cliff around 120 comps: w(119)=%v, w(120)=%v", w119, w120)
	}
	if w120 <= 0.3 || w120 >= 0.5 {
		t.Errorf("blendWeight(120) = %v, want 0.4", w120)
	}
	if w := abyssalPriorBlendWeight(160); w != 0.0 {
		t.Errorf("blendWeight(160) = %v, want 0.0", w)
	}
	if w := abyssalPriorBlendWeight(250); w != 0.0 {
		t.Errorf("blendWeight(250) = %v, want 0.0", w)
	}
}

func TestAbyssalPoolSubtypeUnknownFailsClosed(t *testing.T) {
	if got := abyssalPoolSubtype("propulsion_module", nil, nil); got != "unknown" {
		t.Errorf("empty propulsion metadata = %q, want unknown", got)
	}
	if got := abyssalPoolSubtype("propulsion_module", map[int64]float64{999: 1}, nil); got != "unknown" {
		t.Errorf("unrecognized propulsion attr = %q, want unknown", got)
	}
}

func TestAbyssalPatch5FingerprintV3AndCachedFittedAtPreserved(t *testing.T) {
	if abyssalModelFeatureVersion != "v3" {
		t.Fatalf("abyssalModelFeatureVersion = %q, want v3", abyssalModelFeatureVersion)
	}
	app := &Application{}
	fp := abyssalCorpusFP{comps: 50, sold: 20}
	origTime := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	laterTime := origTime.Add(30 * time.Minute)
	dummy := &abyssalLearned{Fit: abyssalFamilyFitRecord{Comps: 50, UseModel: true}}
	app.storeAbyssalModel("type:47740", fp, origTime, dummy)

	gotModel, gotFittedAt, ok := app.cachedAbyssalModelWithTime("type:47740", fp, laterTime)
	if !ok || gotModel != dummy {
		t.Fatalf("expected cache hit for type:47740")
	}
	if !gotFittedAt.Equal(origTime) {
		t.Errorf("cached fittedAt = %v, want original %v (must not rewrite to %v)", gotFittedAt, origTime, laterTime)
	}
}

func TestAbyssalTypeFitStaleClearingAndFreshnessCheck(t *testing.T) {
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
		(47745, 'Abyssal 5MN Microwarpdrive'),
		(12058, 'Corelum C-Type 50MN Microwarpdrive'),
		(47738, 'Unstable 50MN Microwarpdrive Mutaplasmid')`)
	exec(`INSERT INTO abyssal_items (item_id, type_id, source_type_id, mutator_type_id, created_by,
		attributes, fetched_at, first_seen_at, last_seen_at,
		family, score, percentiles, derived_stats, est_value, est_basis, est_scope, est_comps, premium_mult, scored_at)
		VALUES (970099, 47745, 12058, 47738, 9001, '[]', $1, $1, $1, 'propulsion_module', 0.85, '{"20":0.85}', '[]', 300000000, 'model', 'between', 100, 1, $1)`,
		now)
	exec(`INSERT INTO abyssal_family_fit (family, comps, n_eff, holdout_n, sales_n,
		mae_ladder, mae_model, bias_model, use_model, fitted_at, model_fingerprint,
		holdout_sales_n, mae_sales, bias_sales)
		VALUES ('propulsion_module', 1900, 1200, 380, 90, 0.70, 0.67, 0.02, true, $1, 'fp_new', 18, 0.67, 0.02)`,
		now)
	// Stale type_fit row with old fingerprint 'fp_stale' must be ignored by panel freshness check.
	exec(`INSERT INTO abyssal_type_fit (type_id, family, comps, n_eff, holdout_n, sales_n,
		mae_ladder, mae_model, bias_model, use_model, fitted_at, model_fingerprint,
		holdout_sales_n, mae_sales, bias_sales)
		VALUES (47745, 'propulsion_module', 200, 180, 40, 80, 0.35, 0.16, 0.0, true, $1, 'fp_stale', 20, 0.16, 0.0)`,
		now.Add(-48*time.Hour))

	code, body := getAnon(t, app, "/items/abyssal/970099/")
	if code != http.StatusOK {
		t.Fatalf("GET stale type_fit item status = %d", code)
	}
	mustContain(t, "stale type_fit falls back to family_fit", body, "1,900 clean listings in this family")
	if strings.Contains(body, "200 clean listings of this kind") {
		t.Error("stale abyssal_type_fit row was shown instead of falling back to fresh abyssal_family_fit")
	}

	// DeleteAbyssalTypeFit clears the stale row cleanly.
	if err := app.queries.DeleteAbyssalTypeFit(ctx, 47745); err != nil {
		t.Fatalf("DeleteAbyssalTypeFit: %v", err)
	}
	if _, err := app.queries.GetAbyssalTypeFit(ctx, 47745); err == nil {
		t.Fatalf("expected stale type_fit row 47745 to be deleted")
	}
}

func TestAbyssalTypeFitTakesPrecedenceOverFamilyFit(t *testing.T) {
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
		(47740, 'Abyssal 50MN Microwarpdrive'),
		(47741, 'Abyssal 10MN Afterburner'),
		(47742, 'Abyssal 500MN Microwarpdrive'),
		(12058, 'Corelum C-Type 50MN Microwarpdrive'),
		(12068, 'Corelum C-Type 10MN Afterburner'),
		(12078, 'Core X-Type 500MN Microwarpdrive'),
		(47738, 'Unstable 50MN Microwarpdrive Mutaplasmid'),
		(47739, 'Unstable 10MN Afterburner Mutaplasmid')`)

	exec(`INSERT INTO abyssal_items (item_id, type_id, source_type_id, mutator_type_id, created_by,
		attributes, fetched_at, first_seen_at, last_seen_at,
		family, score, percentiles, derived_stats, est_value, est_basis, est_scope, est_comps, premium_mult, scored_at)
		VALUES
		(970001, 47740, 12058, 47738, 9001, '[]', $1, $1, $1, 'propulsion_module', 0.88, '{"20":0.88}', '[]', 400000000, 'model', 'between', 320, 1, $1),
		(970002, 47741, 12068, 47739, 9001, '[]', $1, $1, $1, 'propulsion_module', 0.80, '{"20":0.80}', '[]', 200000000, 'model', 'between', 50, 1, $1),
		(970003, 47742, 12078, 47738, 9001, '[]', $1, $1, $1, 'propulsion_module', 0.75, '{"20":0.75}', '[]', 900000000, 'model', 'between', 18, 1, $1)`,
		now)

	// Family fit is noisy/low-confidence (blended across sizes: 1,900 comps, +/-95%).
	exec(`INSERT INTO abyssal_family_fit (family, comps, n_eff, holdout_n, sales_n,
		mae_ladder, mae_model, bias_model, use_model, fitted_at, model_fingerprint,
		holdout_sales_n, mae_sales, bias_sales)
		VALUES ('propulsion_module', 1900, 1200, 380, 90, 0.70, 0.67, 0.02, true, $1, 'fp_prop', 18, 0.67, 0.02)`,
		now.Add(-time.Hour))

	// Type fit for 50MN MWD (47740) is tight/high-confidence (320 comps, 140 sales, ~18% error).
	exec(`INSERT INTO abyssal_type_fit (type_id, family, comps, n_eff, holdout_n, sales_n,
		mae_ladder, mae_model, bias_model, use_model, fitted_at, model_fingerprint,
		holdout_sales_n, mae_sales, bias_sales)
		VALUES (47740, 'propulsion_module', 320, 260, 64, 140, 0.35, 0.165, -0.01, true, $1, 'fp_prop', 45, 0.165, -0.01)`,
		now.Add(-time.Hour))

	// Unusable thin type_fit row for 500MN MWD (47742) must NOT shadow abyssal_family_fit.
	exec(`INSERT INTO abyssal_type_fit (type_id, family, comps, n_eff, holdout_n, sales_n,
		mae_ladder, mae_model, bias_model, use_model, fitted_at, model_fingerprint,
		holdout_sales_n, mae_sales, bias_sales)
		VALUES (47742, 'propulsion_module', 18, 12, 0, 3, NULL, NULL, NULL, false, $1, 'fp_500mn', 0, NULL, NULL)`,
		now.Add(-time.Hour))

	// 50MN MWD item page must show its own type_fit stats ("of this kind", 320 clean listings, High confidence),
	// NOT the noisy family_fit (1,900 clean listings).
	code, mwdBody := getAnon(t, app, "/items/abyssal/970001/")
	if code != http.StatusOK {
		t.Fatalf("GET 50MN MWD status = %d", code)
	}
	mustContain(t, "50MN MWD type_fit", mwdBody, "320 clean listings of this kind", "High, typically within 18%")
	if strings.Contains(mwdBody, "1,900 clean listings") {
		t.Error("50MN MWD item page fell back to blended family_fit instead of abyssal_type_fit")
	}

	// 10MN AB (47741) has no abyssal_type_fit row, so it must fall back cleanly to abyssal_family_fit ("in this family").
	code, abBody := getAnon(t, app, "/items/abyssal/970002/")
	if code != http.StatusOK {
		t.Fatalf("GET 10MN AB status = %d", code)
	}
	mustContain(t, "10MN AB family_fit fallback", abBody, "1,900 clean listings in this family")

	// 500MN MWD (47742) has an unusable thin type_fit row, so it must also fall back to abyssal_family_fit.
	code, mwd500Body := getAnon(t, app, "/items/abyssal/970003/")
	if code != http.StatusOK {
		t.Fatalf("GET 500MN MWD status = %d", code)
	}
	mustContain(t, "500MN MWD family_fit fallback", mwd500Body, "1,900 clean listings in this family")
}
