package buildplanner

import (
	"net/url"
	"reflect"
	"strconv"
	"testing"

	"evesynapse/internal/buildplan"
)

// TestPlanCustomMaskOnServer pins the one compute path: plan.js no
// longer computes, so the server's totals for a reader's override must
// be right. Overriding the only buildable component to buy, starting
// from full build, is exactly the buy-components preset.
func TestPlanCustomMaskOnServer(t *testing.T) {
	in := buildplan.Input{
		Runs: 1, Prices: planFixturePrices(),
		Adjusted: planFixtureAdjusted(), CostIndex: 0.05,
	}
	payload := func(q url.Values) *planPayload {
		trees, err := expandPlan(planFixtureRecipes(), 1001, in, planCrew{}, q)
		if err != nil {
			t.Fatalf("expand plan: %v", err)
		}
		return buildPlanPayload(trees, 1001, planFixturePrices(), planCrew{Pilots: []planPilot{{Mfg: 2, Rx: 1}}}, nil, planFixtureName, nil)
	}
	comp := -1
	for i, k := range payload(nil).Root.Kids {
		if k.Build {
			comp = i
		}
	}
	if comp < 0 {
		t.Fatal("fixture has no buildable component")
	}
	p := payload(url.Values{"pmask": {"full"}, "ov": {"0." + strconv.Itoa(comp) + ":b"}})
	if p.Custom == nil || !reflect.DeepEqual(*p.Custom, p.BuyComp) {
		t.Errorf("full + buy the component = %+v, want the buy-components totals %+v", p.Custom, p.BuyComp)
	}
	if _, _, ok := planMaskFromQuery(url.Values{"ov": {"0.x:b"}}); ok {
		t.Error("a malformed path must not parse")
	}
}
