package buildplanner

// Payload tests: preset economics, the bought/built split, and
// the slot-aware schedule around a hand-built engine result.
// These pin the server side of the client cross-check.

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"evesynapse/internal/buildplan"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/pricing"
)

// planTestSource is a map-backed recipe source for payload tests.
type planTestSource map[int64]*buildplan.Blueprint

func (s planTestSource) BlueprintForProduct(id int64) (*buildplan.Blueprint, bool) {
	b, ok := s[id]
	return b, ok
}

// planFixtureRecipes is a two-level tree: the root builds from
// one component (own blueprint, 300s at TE0) and mineral, each
// priced so optimized buys nothing.
func planFixtureRecipes() buildplan.Source {
	return planTestSource{
		1001: {BlueprintTypeID: 2001, ProductTypeID: 1001, ProductQuantity: 1, TimeSeconds: 600, Materials: []buildplan.Material{
			{TypeID: 1002, Quantity: 1}, {TypeID: 34, Quantity: 10},
		}},
		1002: {BlueprintTypeID: 2002, ProductTypeID: 1002, ProductQuantity: 1, TimeSeconds: 300, Materials: []buildplan.Material{
			{TypeID: 34, Quantity: 5},
		}},
	}
}

func planFixtureName(id int64) string { return fmt.Sprintf("Type %d", id) }

func planFixturePrices() map[int64]float64 {
	return map[int64]float64{
		34:   10,
		1002: 500,
	}
}

func planFixtureAdjusted() map[int64]float64 { return map[int64]float64{34: 12, 1002: 480} }

// planTestTrees expands a fixture plan into its scenarios.
func planTestTrees(t *testing.T, src buildplan.Source, productID int64, in buildplan.Input) planTrees {
	t.Helper()
	trees, err := expandPlan(src, productID, in, planCrew{}, nil)
	if err != nil {
		t.Fatalf("expand plan: %v", err)
	}
	return trees
}

// TestPlanSharedPartRunsOnce: one run of a part makes 100, and two
// places need 60 and 30 of it. The second place takes the first job's
// leftovers and waits for that job, though it hangs deeper in the tree.
// Buying the first branch leaves no leftovers, so the second makes its
// own.
func TestPlanSharedPartRunsOnce(t *testing.T) {
	part := buildplan.Material{TypeID: 1002, Quantity: 60}
	recipes := planTestSource{
		1:    {ProductTypeID: 1, ProductQuantity: 1, TimeSeconds: 100, Materials: []buildplan.Material{{TypeID: 10, Quantity: 1}, {TypeID: 11, Quantity: 1}}},
		10:   {ProductTypeID: 10, ProductQuantity: 1, TimeSeconds: 100, Materials: []buildplan.Material{part}},
		11:   {ProductTypeID: 11, ProductQuantity: 1, TimeSeconds: 10, Materials: []buildplan.Material{{TypeID: 12, Quantity: 1}}},
		12:   {ProductTypeID: 12, ProductQuantity: 1, TimeSeconds: 10, Materials: []buildplan.Material{{TypeID: 1002, Quantity: 30}}},
		1002: {ProductTypeID: 1002, ProductQuantity: 100, TimeSeconds: 1000, Materials: []buildplan.Material{{TypeID: 34, Quantity: 7}}},
	}
	prices := map[int64]float64{34: 10, 10: 5}
	trees, err := expandPlan(recipes, 1, buildplan.Input{Prices: prices}, planCrew{}, url.Values{"pmask": {"full"}, "ov": {"0.0:b"}})
	if err != nil {
		t.Fatalf("expand plan: %v", err)
	}
	p := buildPlanPayload(trees, 1, prices, planCrew{Pilots: []planPilot{{Mfg: 9, Rx: 1}}}, planFixtureName, nil)
	for name, want := range map[string]struct {
		tot              planPresetTotals
		jobs             int
		mineral, elapsed int64
	}{
		"full":                {p.Full, 5, 7, 1200}, // the part, then its 100 s branch, then the product
		"first branch bought": {*p.Custom, 4, 7, 1120},
	} {
		if len(want.tot.Jobs) != want.jobs || want.tot.Elapsed != want.elapsed {
			t.Errorf("%s: %d jobs in %d s, want %d in %d", name, len(want.tot.Jobs), want.tot.Elapsed, want.jobs, want.elapsed)
		}
		for _, line := range want.tot.Shopping {
			if line.TypeID == 34 && line.Qty != want.mineral {
				t.Errorf("%s: buys %d mineral, want one run's %d", name, line.Qty, want.mineral)
			}
		}
	}
	if second := p.Root.Kids[1].Kids[0].Kids[0]; second.Spare != 30 || second.Short != 0 {
		t.Errorf("second place = %d spare, %d short, want 30 and 0", second.Spare, second.Short)
	}
}

// TestPlanSplitsLongJobs: ten runs of a part go to all three slots of two
// pilots, the product only to the one with the skills for it. Each job
// rounds its own materials up, so the split plan buys a unit more.
func TestPlanSplitsLongJobs(t *testing.T) {
	recipes := planTestSource{
		1:  {ProductTypeID: 1, ProductQuantity: 1, TimeSeconds: 100, Materials: []buildplan.Material{{TypeID: 10, Quantity: 1}}},
		10: {BlueprintTypeID: 110, ProductTypeID: 10, ProductQuantity: 1, TimeSeconds: 1000, Materials: []buildplan.Material{{TypeID: 34, Quantity: 7}}},
	}
	same := func(*buildplan.Blueprint) float64 { return 1 }
	crew := planCrew{Split: true, Pilots: []planPilot{
		{Name: "Ann", Mfg: 2, Rx: 1, Time: same, Able: func(*buildplan.Blueprint) bool { return true }},
		{Name: "Bob", Mfg: 1, Rx: 1, Time: same, Able: func(bp *buildplan.Blueprint) bool { return bp.ProductTypeID != 1 }},
	}}
	in := buildplan.Input{Runs: 10, Owned: map[int64]buildplan.OwnedBlueprint{110: {ME: 10}}}
	trees, err := expandPlan(recipes, 1, in, crew, nil)
	if err != nil {
		t.Fatalf("expand plan: %v", err)
	}
	p := buildPlanPayload(trees, 1, nil, crew, planFixtureName, nil)
	if p.Full.Elapsed != 4000+500 {
		t.Errorf("elapsed = %d, want 4000 for the part and 500 for the product", p.Full.Elapsed)
	}
	if got := p.Full.Shopping[0].Qty; got != 26+19+19 {
		t.Errorf("minerals = %d, want 64: jobs of 4, 3 and 3 runs, each rounded up", got)
	}
	runs, until := map[int64]int64{}, map[int]int64{}
	for _, j := range p.Full.Jobs {
		runs[j.TypeID] += j.Runs
		if j.Start < until[j.Slot] {
			t.Errorf("job %+v starts before slot %d is free", j, j.Slot)
		}
		until[j.Slot] = j.End
		if j.TypeID == 1 && j.Pilot != "Ann" {
			t.Errorf("%s runs the product without the skills for it", j.Pilot)
		}
	}
	if runs[1] != 10 || runs[10] != 10 || len(p.Full.Jobs) != 5 {
		t.Errorf("runs = %v over %d jobs, want 10 of each over 5", runs, len(p.Full.Jobs))
	}
}

// TestPlanPayloadPresets: optimized matches full when building
// saves everywhere; buy-components prunes the subtree; every
// preset's bought+built equals its materials.
func TestPlanPayloadPresets(t *testing.T) {
	trees := planTestTrees(t, planFixtureRecipes(), 1001, buildplan.Input{
		Runs: 1, Prices: planFixturePrices(),
		Adjusted: planFixtureAdjusted(), CostIndex: new(0.05),
	})
	p := buildPlanPayload(trees, 1001, planFixturePrices(), planCrew{Pilots: []planPilot{{Mfg: 2, Rx: 1}}}, planFixtureName, nil)
	if len(p.Root.Kids) != 2 {
		t.Fatalf("root kids = %d, want 2", len(p.Root.Kids))
	}
	// Optimized == full here: the component costs 50 to build
	// against 500 to buy. Materials 150 (50 under the
	// component + 100 direct). Fees are charged on the estimated
	// item value at index 5% plus the 4% SCC surcharge (no
	// facility tax given): (480 + 120) × 0.09 = 54 at the root
	// plus 60 × 0.09 = 5.40 at the component.
	for _, preset := range []planPresetTotals{p.Full, p.Optimized} {
		if preset.Materials != 15000 || preset.Fees != 5940 || preset.Landed != 20940 {
			t.Errorf("preset money = %v/%v/%v, want 15000/5940/20940",
				preset.Materials, preset.Fees, preset.Landed)
		}
		if !preset.FeesKnown || !preset.Complete {
			t.Errorf("preset known = fees %v complete %v, want true/true", preset.FeesKnown, preset.Complete)
		}
		if preset.Bought+preset.Built != preset.Materials {
			t.Errorf("bought %v + built %v != materials %v", preset.Bought, preset.Built, preset.Materials)
		}
		if preset.Bought != 0 || preset.Built != 15000 {
			t.Errorf("bought/built = %v/%v, want 0/15000 (everything built)", preset.Bought, preset.Built)
		}
	}
	// Buy-components: the root still builds (100 direct mineral
	// + fee), the component is bought at 500.
	b := p.BuyComp
	if b.Materials != 60000 || b.Fees != 5400 || b.Landed != 65400 {
		t.Errorf("buycomp money = %v/%v/%v, want 60000/5400/65400", b.Materials, b.Fees, b.Landed)
	}
	if b.Bought != 50000 || b.Built != 10000 {
		t.Errorf("buycomp bought/built = %v/%v, want 50000/10000", b.Bought, b.Built)
	}
	if len(b.Shopping) != 2 {
		t.Fatalf("buycomp shopping lines = %d, want 2", len(b.Shopping))
	}
}

// TestPlanPayloadSchedule: two slots run the component, then
// the root; the critical path covers both jobs.
func TestPlanPayloadSchedule(t *testing.T) {
	trees := planTestTrees(t, planFixtureRecipes(), 1001, buildplan.Input{
		Runs: 1, Prices: planFixturePrices(),
		Adjusted: planFixtureAdjusted(), CostIndex: new(0.05),
	})
	p := buildPlanPayload(trees, 1001, planFixturePrices(), planCrew{Pilots: []planPilot{{Mfg: 2, Rx: 1}}}, planFixtureName, nil)
	if p.Optimized.Elapsed != 900 {
		t.Errorf("elapsed = %v, want 900 (300 then 600)", p.Optimized.Elapsed)
	}
	if len(p.Optimized.Jobs) != 2 {
		t.Fatalf("jobs = %d, want 2", len(p.Optimized.Jobs))
	}
	var crit int
	for _, j := range p.Optimized.Jobs {
		if j.Critical {
			crit++
		}
		if j.Start < 0 || j.End <= j.Start {
			t.Errorf("job %+v has a non-positive span", j)
		}
	}
	if crit != 2 {
		t.Errorf("critical jobs = %d, want 2 (the whole chain)", crit)
	}
	if p.BuyComp.Elapsed != 600 || len(p.BuyComp.Jobs) != 1 {
		t.Errorf("buycomp elapsed/jobs = %v/%d, want 600/1", p.BuyComp.Elapsed, len(p.BuyComp.Jobs))
	}
}

// TestPlanBuildsTheProductAtALoss: a product that costs less bought than
// built is still planned as a build. The money, the shopping and the time
// are the build's, the margin is the loss, and the verdict says what
// buying it finished would save.
func TestPlanBuildsTheProductAtALoss(t *testing.T) {
	prices := planFixturePrices()
	prices[1001] = 50
	trees := planTestTrees(t, planFixtureRecipes(), 1001, buildplan.Input{
		Runs: 1, Prices: prices, Adjusted: planFixtureAdjusted(),
		CostIndex: new(0.05),
	})
	p := buildPlanPayload(trees, 1001, prices, planCrew{Pilots: []planPilot{{Mfg: 2, Rx: 1}}}, planFixtureName, nil)

	b := p.Optimized
	if b.Materials != 15000 || b.Fees != 5940 || b.Landed != 20940 || len(b.Jobs) != 2 {
		t.Errorf("optimized = %v/%v/%v over %d jobs, want 15000/5940/20940 over 2", b.Materials, b.Fees, b.Landed, len(b.Jobs))
	}
	if b.Profit != 5000-20940 || !b.ProfKnown {
		t.Errorf("optimized profit = %v known=%v, want -15940/true", b.Profit, b.ProfKnown)
	}
	if b.Verdict != "Buying it finished saves 159.40 ISK" || b.VerdictCls != "buy" {
		t.Errorf("verdict = %q (%s), want what buying it saves", b.Verdict, b.VerdictCls)
	}
	// The product's card carries every job fee beneath it.
	if p.Root.BuildCost != p.Full.Landed {
		t.Errorf("root card = %v, want the full build's %v", p.Root.BuildCost, p.Full.Landed)
	}
	if len(p.Full.Shopping) != 1 || p.Full.Shopping[0].TypeID != 34 {
		t.Errorf("full shopping = %+v, want the one Tritanium line", p.Full.Shopping)
	}
}

// TestPlanTimeFactorAndSlots: manual values win; the defaults
// degrade honestly without skill data.
func TestPlanTimeFactorAndSlots(t *testing.T) {
	ids := map[string]int64{"Industry": 3380, "Advanced Industry": 3390}
	f, note := planTimeFactor("0.5", ids, plannerScopeData{}, nil)
	if f != 0.5 || note == "" {
		t.Errorf("manual factor = %v %q, want 0.5 + note", f, note)
	}
	f, _ = planTimeFactor("junk", ids, plannerScopeData{}, nil)
	if f != 1 {
		t.Errorf("default factor = %v, want 1 without skills", f)
	}
	f, _ = planTimeFactor("", ids, plannerScopeData{
		Skills: map[int64]map[int64]int{7: {3380: 5, 3390: 4}},
	}, &db.Character{CharacterID: 7})
	want := (1 - 0.04*5) * (1 - 0.03*4)
	if f < want-1e-12 || f > want+1e-12 {
		t.Errorf("skilled factor = %v, want %v", f, want)
	}
	// The All V stand-in has every level and no character behind it.
	if f, _ = planTimeFactor("", ids, plannerScopeData{}, &allVPilot); f != 0.8*0.85 {
		t.Errorf("All V factor = %v, want 0.68", f)
	}
	if s := planSlots(ids, plannerScopeData{}, &allVPilot); s != 11 {
		t.Errorf("All V slots = %d, want 11", s)
	}
	if s := planSlots(map[string]int64{}, plannerScopeData{}, nil); s != 1 {
		t.Errorf("default slots = %d, want 1 without skills", s)
	}
}

// TestPlanSkillsAreOneCharacters: job slots and time skills are per
// character in game. Two characters who each trained half of a
// pair must not add up to someone who trained both.
func TestPlanSkillsAreOneCharacters(t *testing.T) {
	timeIDs := map[string]int64{"Industry": 3380, "Advanced Industry": 3390}
	slotIDs := map[string]int64{"Mass Production": 3387, "Advanced Mass Production": 24625}
	ann := db.Character{CharacterID: 7, Name: "Ann"}
	bob := db.Character{CharacterID: 8, Name: "Bob"}
	data := plannerScopeData{Skills: map[int64]map[int64]int{
		7: {3380: 5, 3387: 5},  // Ann: Industry V, Mass Production V
		8: {3390: 5, 24625: 4}, // Bob: Advanced Industry V, Advanced Mass Production IV
	}}

	// Ann owns the plan: her Industry V alone (0.80), her six slots.
	// The blend this replaces gave 0.80 x 0.85 = 0.68 and ten slots.
	f, note := planTimeFactor("", timeIDs, data, &ann)
	if f < 0.8-1e-12 || f > 0.8+1e-12 {
		t.Errorf("Ann's time factor = %v, want 0.8 (her Industry V only)", f)
	}
	if !strings.Contains(note, "Ann") {
		t.Errorf("time note %q does not name the character", note)
	}
	if s := planSlots(slotIDs, data, &ann); s != 6 {
		t.Errorf("Ann's slots = %d, want 6 (1 + her Mass Production V)", s)
	}
	// Bob owns it: Advanced Industry V alone (0.85), five slots.
	f, _ = planTimeFactor("", timeIDs, data, &bob)
	if f < 0.85-1e-12 || f > 0.85+1e-12 {
		t.Errorf("Bob's time factor = %v, want 0.85", f)
	}
	if s := planSlots(slotIDs, data, &bob); s != 5 {
		t.Errorf("Bob's slots = %d, want 5 (1 + his Advanced Mass Production IV)", s)
	}

	// The owner: the acting character when in the scope, else the
	// scope's first; a plan that spans characters says so.
	both := []db.Character{ann, bob}
	if o := planOwner(both, 8); o == nil || o.CharacterID != 8 {
		t.Errorf("owner with Bob acting = %+v, want Bob", o)
	}
	if o := planOwner(both, 99); o == nil || o.CharacterID != 7 {
		t.Errorf("owner with an outsider acting = %+v, want the first of the scope", o)
	}
	if o := planOwner(nil, 7); o != nil {
		t.Errorf("owner of an empty scope = %+v, want none", o)
	}
	crew := planCrew{Pilots: []planPilot{{Name: "Ann"}}}
	if got := crew.note(both); !strings.Contains(got, "Ann") || !strings.Contains(got, "2 characters") {
		t.Errorf("spanning note = %q, want the owner and the pooled count", got)
	}
	if got := crew.note(both[:1]); got != "" {
		t.Errorf("one-character note = %q, want none", got)
	}
}

// TestPlanPayloadOrigins: leaf origins ride the payload, a PI
// commodity by name (tier from the PI planner's own table), a
// reaction product by SDE group, ordinary minerals unclassified,
// buildable nodes unclassified.
func TestPlanPayloadOrigins(t *testing.T) {
	trees := planTestTrees(t, planFixtureRecipes(), 1001, buildplan.Input{
		Runs: 1, Prices: planFixturePrices(),
		Adjusted: planFixtureAdjusted(), CostIndex: new(0.05),
	})
	nameOf := func(id int64) string {
		if id == 34 {
			return "Biocells" // a PI commodity name
		}
		return planFixtureName(id)
	}
	originOf := planOriginClassifier(map[int64]string{1002: "Composite"})
	p := buildPlanPayload(trees, 1001, planFixturePrices(), planCrew{Pilots: []planPilot{{Mfg: 2, Rx: 1}}}, nameOf, originOf)
	var mineral, comp *planNodeDTO
	for _, k := range p.Root.Kids {
		switch k.ID {
		case 34:
			mineral = k
		case 1002:
			comp = k
		}
	}
	if mineral == nil || comp == nil {
		t.Fatalf("fixture kids missing: %v", p.Root.Kids)
	}
	if mineral.Origin != "pi" || mineral.OriginTier == "" {
		t.Errorf("mineral-named-Biocells origin = %q/%q, want pi/<tier>", mineral.Origin, mineral.OriginTier)
	}
	if comp.Origin != "" {
		t.Errorf("buildable component origin = %q, want empty (it has a blueprint)", comp.Origin)
	}
	// The same classifier marks the component when it appears as
	// an unbuildable leaf: covered by classifying its group
	// directly.
	if o, _ := originOf(1002, "Type 1002"); o != "reaction" {
		t.Errorf("Advanced Materials origin = %q, want reaction", o)
	}
	if o, _ := originOf(34, "Tritanium"); o != "" {
		t.Errorf("plain mineral origin = %q, want empty", o)
	}
}

// TestPlanFiguresAreOneScenarios: what a card says building saves is its
// own buying price less its own build cost, also where a part beneath would
// cost less bought. Stock is in the hub split only where the plan uses it.
func TestPlanFiguresAreOneScenarios(t *testing.T) {
	recipes := planTestSource{
		1:  {ProductTypeID: 1, ProductQuantity: 1, TimeSeconds: 100, Materials: []buildplan.Material{{TypeID: 10, Quantity: 1}}},
		10: {ProductTypeID: 10, ProductQuantity: 1, TimeSeconds: 100, Materials: []buildplan.Material{{TypeID: 11, Quantity: 1}}},
		11: {ProductTypeID: 11, ProductQuantity: 1, TimeSeconds: 100, Materials: []buildplan.Material{{TypeID: 34, Quantity: 11}}},
	}
	in := buildplan.Input{Runs: 1, Prices: map[int64]float64{1: 500, 10: 80, 11: 30, 34: 10}, Adjusted: map[int64]float64{34: 10}, CostIndex: new(0.05)}
	payload := func() *planPayload {
		return buildPlanPayload(planTestTrees(t, recipes, 1, in), 1, in.Prices, planCrew{Pilots: []planPilot{{Mfg: 1, Rx: 1}}}, planFixtureName, nil)
	}
	if part := payload().Root.Kids[0]; !part.DeltaOn || part.Delta >= 0 || part.Delta != part.Buy-part.BuildCost {
		t.Errorf("part saves %d (shown %v), want its %d to buy less its %d to build", part.Delta, part.DeltaOn, part.Buy, part.BuildCost)
	}
	in.Stock = map[int64]int64{34: 90}
	if p := payload(); p.Full.StockPctRound != 100 || p.BuyComp.StockPctRound != 0 {
		t.Errorf("stock share = %d%% of the full build and %d%% with the parts bought, want 100 and 0", p.Full.StockPctRound, p.BuyComp.StockPctRound)
	}
}

// TestPlanBuysFromTheSellOrders: what a plan buys costs what is on sale,
// cheapest first over all its places. The parts, the buy list and the
// landed cost agree to the cent, the buy list says when the market has too
// few, and one cheap unit on sale does not make buying ten look cheap.
func TestPlanBuysFromTheSellOrders(t *testing.T) {
	prices := planFixturePrices()
	prices[1002] = 40
	trees := planTestTrees(t, planFixtureRecipes(), 1001, buildplan.Input{
		Runs: 10, Prices: prices, Adjusted: planFixtureAdjusted(), CostIndex: new(0.05),
		Orders: map[int64]pricing.SellBook{
			34:   {Orders: []pricing.Order{{Price: 10, VolumeRemain: 40}, {Price: 12, VolumeRemain: 60}, {Price: 15, VolumeRemain: 40}}},
			1002: {Orders: []pricing.Order{{Price: 40, VolumeRemain: 1}, {Price: 500, VolumeRemain: 20}}},
		},
	})
	p := buildPlanPayload(trees, 1001, prices, planCrew{Pilots: []planPilot{{Mfg: 2, Rx: 1}}}, planFixtureName, nil)

	// 150 minerals: 40 at 10, 60 at 12, 40 at 15, and the 10 nobody sells
	// at 15 too.
	for name, pr := range map[string]planPresetTotals{"full": p.Full, "optimized": p.Optimized} {
		if pr.Materials != 187000 || len(pr.Shopping) != 1 || pr.Shopping[0].Cost != 187000 || pr.Shopping[0].OnSale != "only 140 of 150 on sale" {
			t.Errorf("%s buys %+v for %d, want 150 minerals for 187000 and only 140 on sale", name, pr.Shopping, pr.Materials)
		}
	}
	if p.Root.BuildCost != p.Full.Landed {
		t.Errorf("the tree adds up to %d, want the landed %d", p.Root.BuildCost, p.Full.Landed)
	}
	// Ten parts bought: one at 40, nine at 500, beside the 100 minerals.
	if p.BuyComp.Materials != 454000+112000 || p.BuyComp.Bought != 454000 {
		t.Errorf("buying the parts costs %d of %d, want 454000 of 566000", p.BuyComp.Bought, p.BuyComp.Materials)
	}
}
