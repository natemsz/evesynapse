package app

import (
	"math"
	"testing"
)

func TestAbyssalSoldCalibrationBias(t *testing.T) {
	// Fewer than 5 sales -> zero shift.
	few := []weightedValue{{v: -1.0, w: 1}, {v: -1.0, w: 1}, {v: -1.0, w: 1}, {v: -1.0, w: 1}}
	if got := abyssalSoldCalibrationBias(few); got != 0 {
		t.Fatalf("few sales bias = %v, want 0", got)
	}

	// 15 sales at -0.8 -> shrink = 15/30 = 0.5 -> -0.4.
	var diffs []weightedValue
	for range 15 {
		diffs = append(diffs, weightedValue{v: -0.8, w: 1})
	}
	if got := abyssalSoldCalibrationBias(diffs); math.Abs(got-(-0.4)) > 1e-9 {
		t.Fatalf("15 sales bias = %v, want -0.4", got)
	}

	// Extreme residuals are clamped to [-1, +1].
	var extreme []weightedValue
	for range 100 {
		extreme = append(extreme, weightedValue{v: -5.0, w: 1})
	}
	if got := abyssalSoldCalibrationBias(extreme); got != -1.0 {
		t.Fatalf("extreme sales bias = %v, want -1.0", got)
	}
}
