package buildplanner

import "testing"

// TestPlanVerdictCountsJobFees: the cash view shows the full build's own
// materials and job fees and the profit after them, states per-run profit
// and the margin after fees, and shows no fee total while one is unknown.
func TestPlanVerdictCountsJobFees(t *testing.T) {
	full := &planPresetTotals{Materials: 40000, Fees: 10000, FeesKnown: true, Complete: true, Value: 100000, Known: true}
	v := planVerdictFor(full, 2, 0)
	if v.Cost != isk(400) || v.Profit != isk(600) || v.Fees != isk(100) || v.ProfitAfterFees != isk(500) || v.AfterFeesCls != "pos" {
		t.Fatalf("verdict = %+v; want materials 400, profit 600 before fees, fees 100, 500 after", v)
	}
	if v.ProfitPerRun != isk(250) || v.MarginPct != "50.0% of the sell value" {
		t.Fatalf("per run %q, margin %q; want both after fees (250, 50.0%%)", v.ProfitPerRun, v.MarginPct)
	}
	full.FeesKnown = false
	if v := planVerdictFor(full, 2, 0); v.Fees != "" || v.ProfitAfterFees != "" {
		t.Fatalf("fees %q, after fees %q; want both empty with one fee unknown", v.Fees, v.ProfitAfterFees)
	}
}
