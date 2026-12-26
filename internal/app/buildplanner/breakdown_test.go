package buildplanner

import (
	"testing"

	"evesynapse/internal/app/module"
)

// TestPlanBreakdownCountsJobFees: the profit pop-up takes the job fees off
// the profit and works out the profit per run from what is left. While a
// fee is not known it says so and, like the tile, gives no profit after
// them.
func TestPlanBreakdownCountsJobFees(t *testing.T) {
	plan := &planPayload{Root: &planNodeDTO{Runs: 2}}
	plan.Optimized = planPresetTotals{Materials: 40000, Fees: 10000, FeesKnown: true, Complete: true, Value: 100000, Known: true,
		Profit: 50000, ProfKnown: true}
	check := func(want map[string]string) {
		t.Helper()
		got := map[string]string{}
		for _, line := range planBreakdown(plan, &plan.Optimized).Lines {
			got[line.Label] = line.Value
		}
		for label, value := range want {
			if got[label] != value {
				t.Errorf("%s = %q, want %q (all lines: %v)", label, got[label], value, got)
			}
		}
	}
	check(map[string]string{
		"Materials to buy": module.ISK(400), "Job fees": module.ISK(100), "Profit before job fees (60.0% of market value)": module.ISK(600),
		"Profit after job fees (50.0% of market value)": module.ISK(500), "Profit per run": module.ISK(250),
	})
	plan.Optimized.FeesKnown, plan.Optimized.ProfKnown = false, false
	check(map[string]string{
		"Job fees": "not known", "Profit before job fees (60.0% of market value)": module.ISK(600),
		"Profit after job fees (50.0% of market value)": "", "Profit per run": "",
	})
}
