package app

import (
	"math"
	"testing"
)

func TestAbyssalSoftRecreationCapMonotoneAndRangePreserving(t *testing.T) {
	rec := 100_000_000.0
	// Below cap: value untouched, high still capped at rec.
	v, lo, hi := abyssalApplySoftRecreationCap(80e6, 50e6, 140e6, rec)
	if v != 80e6 || lo != 50e6 || hi != rec {
		t.Fatalf("below cap = (%.0f, %.0f, %.0f), want (80M, 50M, 100M)", v, lo, hi)
	}

	// Above cap: strictly monotone in value and bounded below 1.25*rec.
	prev := rec
	for _, raw := range []float64{110e6, 150e6, 300e6, 1e9, 10e9} {
		cv, clo, chi := abyssalApplySoftRecreationCap(raw, raw*0.55, raw*1.6, rec)
		if !(cv > prev && cv < 1.25*rec+1e-3) {
			t.Fatalf("raw=%.0f: capped=%.0f not strictly in (%.0f, %.0f)", raw, cv, prev, 1.25*rec)
		}
		if chi != cv {
			t.Fatalf("raw=%.0f: high=%.0f should cap at max(rec, val)=%.0f", raw, chi, cv)
		}
		// Preserves 0.55 model lower ratio instead of flat 0.75 reset.
		if clo >= cv {
			t.Fatalf("raw=%.0f: low=%.0f >= val=%.0f", raw, clo, cv)
		}
		if raw >= 300e6 && math.Abs(clo/cv-0.55) > 1e-6 {
			t.Fatalf("raw=%.0f: expected preserved lower ratio 0.55, got %.4f", raw, clo/cv)
		}
		prev = cv
	}
}
