package app

import (
	"math"
	"testing"
	"time"

	"evesynapse/internal/pricing"
)

func TestBlueprintXGOBoostMonotoneAndGate(t *testing.T) {
	t0 := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	inp := pricing.BlueprintFormulaInput{
		TypeID:       1001,
		BPClass:      pricing.BPClassT1BPO,
		BPOPrice:     50_000_000,
		ResMETimeSec: 2100,
		ResTETimeSec: 2100,
		CopyTimeSec:  1200,
		MaxRuns:      10,
		EIV:          5_000_000,
	}

	// Build a synthetic researched BPO corpus where market prices sit ~1.8x
	// above the static formula at high ME/TE and ~1.1x at low ME/TE.
	var bpoRows []bpLearnRow
	for i := 0; i < 160; i++ {
		me := int16(1 + (i % 10))
		te := int16(2 * (1 + ((i / 3) % 10)))
		k := pricing.BlueprintKey{TypeID: int32(1000 + (i % 20)), IsCopy: false, ME: me, TE: te}
		inpI := inp
		inpI.TypeID = k.TypeID
		inpI.BPOPrice = 20_000_000 + float64(i%20)*15_000_000
		form, ok := pricing.EstimateBlueprintFormula(k, inpI)
		if !ok {
			t.Fatalf("formula failed for %+v", k)
		}
		x, ok := bpResearchedBPOFeatures(k, inpI)
		if !ok {
			t.Fatalf("features failed for %+v", k)
		}
		// Systematic premium over formula that increases with ME and TE.
		premium := 0.15 + 0.045*float64(me) + 0.015*float64(te)
		bpoRows = append(bpoRows, bpLearnRow{
			TypeID:     k.TypeID,
			X:          x,
			Y:          math.Log(form.Mark) + premium,
			BaseMargin: math.Log(form.Mark),
			W:          1.0,
			Seen:       t0.Add(time.Duration(i*4) * time.Hour),
		})
	}
	fit := learnBlueprintBucket("bpo_research", bpoRows, []int{+1, +1, +1, +1, 0})
	if !fit.HasBacktest || !fit.UseModel {
		t.Fatalf("researched BPO model should pass gate: %+v", fit)
	}
	if !(fit.MAEModel < 0.5*fit.MAEFormula) {
		t.Errorf("expected strong MAE improvement over formula: formula=%v model=%v", fit.MAEFormula, fit.MAEModel)
	}
	set := &blueprintLearnedSet{bpo: fit, copy: map[string]*bpBucketFit{}}

	// Monotonicity check: ME 1..10 at fixed TE=16 must never decrease.
	prev := 0.0
	for me := int16(1); me <= 10; me++ {
		k := pricing.BlueprintKey{TypeID: inp.TypeID, IsCopy: false, ME: me, TE: 16}
		est, ok := set.Predict(k, inp)
		if !ok {
			t.Fatalf("Predict failed for ME=%d", me)
		}
		if est < prev-1e-6 {
			t.Fatalf("BPO estimate decreased from ME=%d (%v) to ME=%d (%v)", me-1, prev, me, est)
		}
		if est < inp.BPOPrice {
			t.Fatalf("researched BPO estimate %v below unresearched BPO price %v", est, inp.BPOPrice)
		}
		prev = est
	}

	// Copy monotonicity check: runs 1..10 at fixed ME/TE must never decrease.
	var copyRows []bpLearnRow
	for i := 0; i < 160; i++ {
		runs := int32(1 + (i % 10))
		me := int16(i % 11)
		te := int16(2 * ((i / 2) % 11))
		k := pricing.BlueprintKey{TypeID: int32(2000 + (i % 20)), IsCopy: true, Runs: runs, ME: me, TE: te}
		inpI := inp
		inpI.TypeID = k.TypeID
		inpI.BPOPrice = 30_000_000 + float64(i%20)*10_000_000
		form, ok := pricing.EstimateBlueprintFormula(k, inpI)
		if !ok {
			t.Fatalf("copy formula failed for %+v", k)
		}
		x, ok := bpCopyFeatures(k, inpI)
		if !ok {
			t.Fatalf("copy features failed for %+v", k)
		}
		premium := 0.20 + 0.04*float64(me) + 0.01*float64(te) + 0.10*math.Log(float64(runs))
		copyRows = append(copyRows, bpLearnRow{
			TypeID:     k.TypeID,
			X:          x,
			Y:          math.Log(form.Mark) + premium,
			BaseMargin: math.Log(form.Mark),
			W:          1.0,
			Seen:       t0.Add(time.Duration(i*4) * time.Hour),
		})
	}
	cfit := learnBlueprintBucket("bpc_t1_bpo", copyRows, []int{+1, +1, +1, 0})
	if !cfit.HasBacktest || !cfit.UseModel {
		t.Fatalf("copy model should pass gate: %+v", cfit)
	}
	set.copy[pricing.BPClassT1BPO] = cfit
	prev = 0
	for runs := int32(1); runs <= 10; runs++ {
		k := pricing.BlueprintKey{TypeID: inp.TypeID, IsCopy: true, Runs: runs, ME: 10, TE: 20}
		est, ok := set.Predict(k, inp)
		if !ok {
			t.Fatalf("copy Predict failed for runs=%d", runs)
		}
		if est < prev-1e-6 {
			t.Fatalf("BPC estimate decreased from runs=%d (%v) to runs=%d (%v)", runs-1, prev, runs, est)
		}
		prev = est
	}
}
