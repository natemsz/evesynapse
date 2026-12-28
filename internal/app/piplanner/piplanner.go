package piplanner

import (
	"cmp"
	"context"
	"fmt"
	"html/template"
	"maps"
	"math"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	json "github.com/goccy/go-json"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
	"evesynapse/internal/piplan"
)

// ---------------------------------------------------------------------------
// PI Planner (/industry/pi/): full planetary-interaction simulator
// under the Industry hub. Pick a P1–P4
// product, set how much to make, and get the whole chain, raw
// needs, factory counts, extractor colonies, CPU/Power fit,
// POCO taxes and market economics. Prices follow the house order:
// The Forge's swept typical sell, then the stored estimated sell,
// then unpriced (piPricesByName); colonies pre-fill planet types.
//
// The engine (internal/piplan) is pure. This handler resolves
// type IDs for pricing, reads the acting character's colonies
// for the planet pre-fill, and formats for the template.
// ---------------------------------------------------------------------------

type piPlanetCheck struct {
	Name    string
	Checked bool
	Owned   bool
}

type piGraphNode struct {
	Name    string
	Tier    string
	Class   string // selected|input|output|dimmed|covered|missing
	Planets string // planet types yielding it (raws) or ""
	Price   string
	// On names where a chain node is made: for a raw or a P1, the
	// selected planet types that supply it (every source when none
	// does); for a factory product, the planets its facility may
	// stand on. Empty off the chain.
	On string
}

type piGraphCol struct {
	Title string
	Nodes []piGraphNode
}

type piLineRow struct {
	Name      string
	TypeID    int64 // 0 when the SDE has no row for the name
	Tier      string
	TierKey   string // r0, p1 ... p4: the tier badge's color
	Target    bool
	FactPct   int // factories against the plan's largest count, for the meter
	Needed    string
	PerHour   string
	Factories string
	Facility  string
	Volume    string
	Price     string
	Value     string
	Spark     template.HTML // the unit price's hover card (The Forge's stored 30-day line)
}

type piProfitRow struct {
	Name      string
	URL       string
	On        bool // the product being planned
	BarPct    int  // margin against the best margin listed, for the bar
	Margin    string
	MarginVal float64
	Profit    string
}

type piPlannerView struct {
	Targets        []string
	Target         string
	Amount         int64
	PlanetChecks   []piPlanetCheck
	OwnedNote      string
	CoverageText   string
	CoverageClass  string
	MissingText    string
	MinimalText    string
	SingleText     string
	Graph          []piGraphCol
	GraphJSON      string // the graph as JSON, carried on a data attribute (no inline <script>: CSP)
	HasPlan        bool
	Lines          []piLineRow
	Revenue        string
	RevenueBuy     string
	RawCost        string
	StepCost       string
	ProfitWhole    string
	MarginWhole    string
	ProfitWholeBuy string
	MarginWholeBuy string
	ProfitStep     string
	MarginStep     string
	ExportTax      string
	ImportTax      string
	PricesNote     string
	PriceLine      string // the strip's provenance: where prices come from and how fresh
	Profitable     []piProfitRow
	FacilityNote   string
	// The colony planner: the goal form and the open plan.
	Goal    goalView
	Plan    *planView
	PlanTab bool
}

// PageData is the view model passed to piplanner.html.
type PageData struct {
	module.ShellData
	PIPlanner *piPlannerView
}

// Shell returns the embedded ShellData pointer for render.
func (p *PageData) Shell() *module.ShellData {
	return &p.ShellData
}

// HandlePIPlanner serves the PI planner page over the given foundation Deps.
func HandlePIPlanner(deps module.Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		data := PageData{ShellData: deps.PublicShell(ctx)} // public: no session needed
		data.HeadMeta = deps.HeadMeta(module.PageMeta{Title: "PI Planner", Description: "Plan EVE Online planetary industry: chain extractors and factories from raw planet goods up to finished products, step by step.", CanonicalPath: "/industry/pi/"})

		q := r.URL.Query()
		view := &piPlannerView{Targets: piplan.AllTargets()}
		data.PIPlanner = view

		// An open plan sets the product and the settings; the address can
		// change them for the next one.
		goal := defaultForm()
		goal.Product = strings.TrimSpace(q.Get("target")) // links made before ?product= was settled
		if token := planFromRequest(r); token != "" {
			if pv, f, ok := loadPlan(ctx, deps, w, r, token); ok {
				view.Plan, goal = pv, f
				data.HeadMeta = deps.HeadMeta(module.PageMeta{Title: "PI plan: " + f.Product, Description: "A planetary industry colony plan: which planets, what each builds and what moves between them.", CanonicalPath: "/industry/pi/"})
			} else {
				data.Error = "That plan was not found. Plans made without an account are kept for 30 days."
			}
		}
		made := goal
		goal = readForm(goal, q)
		if view.Plan != nil {
			goal.Product = made.Product
		}
		// Validate against the catalog; unknown falls back.
		if _, ok := piplan.AllCommodities[goal.Product]; !ok || piplan.TierOf(goal.Product) == piplan.TierRaw {
			goal.Product = "Broadcast Node"
		}
		target := goal.Product
		view.Target = target
		var picked []int64
		view.Goal, picked = buildGoal(ctx, deps, r, goal)
		view.Goal.Changed = view.Plan != nil && !sameSettings(goal, made)
		view.PlanTab = view.Plan != nil || q.Get("tab") != "materials"

		// Materials for one day of what is planned.
		view.Amount = 10
		if n, err := strconv.ParseInt(q.Get("amount"), 10, 64); err == nil && n >= 1 && n <= 100000 {
			view.Amount = n
		} else if view.Plan != nil && view.Plan.Made >= 1 {
			view.Amount = int64(math.Round(view.Plan.Made))
		} else if goal.PerDay >= 1 {
			view.Amount = int64(math.Round(goal.PerDay))
		}

		// No character is fine. The colonies of the ones picked fill in
		// the planet types.
		ownedPlanets, ownedNote := piOwnedPlanetTypes(ctx, deps, picked)

		// Selected planets: ?cover=1 (a product just picked) ticks the
		// minimal cover for the target, so the page shows which planet
		// types that product needs; else explicit ?planets= wins (form
		// checkboxes repeat the key; links may comma-join it; a
		// present-but-empty value means "none ticked"); else owned
		// types; else the minimal cover.
		selected := map[string]bool{}
		if q.Get("cover") == "1" {
			for _, p := range piplan.MinimalPlanets(target) {
				selected[p] = true
			}
		} else if _, explicit := q["planets"]; explicit {
			for _, raw := range q["planets"] {
				for p := range strings.SplitSeq(raw, ",") {
					if p = strings.TrimSpace(p); p != "" {
						selected[piplan.TitlePlanet(p)] = true
					}
				}
			}
		} else if len(ownedPlanets) > 0 {
			for _, p := range ownedPlanets {
				selected[p] = true
			}
		} else {
			for _, p := range piplan.MinimalPlanets(target) {
				selected[p] = true
			}
		}
		ownedSet := map[string]bool{}
		for _, p := range ownedPlanets {
			ownedSet[p] = true
		}
		for _, pt := range piplan.PlanetTypes {
			view.PlanetChecks = append(view.PlanetChecks, piPlanetCheck{
				Name: pt, Checked: selected[pt], Owned: ownedSet[pt],
			})
		}
		view.OwnedNote = ownedNote

		var selList []string
		for _, c := range view.PlanetChecks {
			if c.Checked {
				selList = append(selList, c.Name)
			}
		}

		prices, buyPrices, ids, priceLine, priceNote := piPricesByNameSides(ctx, deps, time.Now())
		view.PriceLine, view.PricesNote = priceLine, priceNote

		settings := piplan.Settings{TaxRate: goal.TaxPct / 100, CCLevel: goal.CCLevel, Hours: 24, Volumes: VolumesByName(ctx, deps)}
		plan, perr := piplan.PlanFor(target, view.Amount, settings, prices)
		if perr != nil {
			data.Error = perr.Error()
			deps.Render(ctx, w, http.StatusOK, "piplanner.html", &data)
			return
		}
		view.HasPlan = true
		fillPIPlanDisplay(view, plan, ids)
		if buyUnit := buyPrices[target]; buyUnit > 0 {
			buyRev := buyUnit * float64(view.Amount)
			view.RevenueBuy = esi.FormatISK(buyRev)
			wholeProfitBuy := buyRev - plan.ExportTax - plan.ImportTax
			view.ProfitWholeBuy = esi.FormatISK(wholeProfitBuy)
			if buyRev > 0 {
				view.MarginWholeBuy = fmt.Sprintf("%+.1f%%", (wholeProfitBuy/buyRev)*100)
			}
		}
		view.Graph, view.GraphJSON = buildPIGraph(target, selList, prices)
		// Coverage summary.
		cov := piplan.CoverageFor(target, selList)
		if cov.Complete {
			view.CoverageText = fmt.Sprintf("Covered: your %d selected planet type(s) supply all %d raw resources.", len(selList), len(cov.Required))
			view.CoverageClass = "pos"
		} else if len(selList) == 0 {
			view.CoverageText = "No planet types ticked. Tick some to check what they supply."
			view.CoverageClass = ""
		} else {
			view.CoverageText = fmt.Sprintf("Not covered: %d of %d raw resources available.", len(cov.Covered), len(cov.Required))
			view.CoverageClass = "neg"
		}
		if len(cov.Missing) > 0 {
			view.MissingText = "Missing: " + strings.Join(cov.Missing, ", ")
		}
		view.MinimalText = "Smallest covering set: " + strings.Join(piplan.MinimalPlanets(target), ", ")
		if one, ok := piplan.SinglePlanet(target); ok {
			view.SingleText = "Single-planet possible on " + one + "."
		}
		view.Profitable = piProfitableChains(prices, settings, target)
		keys := make([]module.SparkKey, len(view.Lines))
		for i, l := range view.Lines {
			keys[i] = module.SparkKey{RegionID: piForgeRegionID, TypeID: l.TypeID}
		}
		if cards := deps.PriceSparks(ctx, keys); len(cards) > 0 {
			for i := range view.Lines {
				view.Lines[i].Spark = cards[keys[i]]
			}
		}
		view.FacilityNote = "High-Tech (P4) only on Barren or Temperate, Advanced anywhere, Basic on the extractor planet. Taxes use CCP's taxable values (R0 5, P1 400, P2 7,200, P3 60,000, P4 1,200,000 ISK); import is taxed at half the export rate."

		deps.Render(ctx, w, http.StatusOK, "piplanner.html", &data)
	}
}

// piOwnedPlanetTypes is the planet types the given characters have colonies
// on, and the note that says so.
func piOwnedPlanetTypes(ctx context.Context, deps module.Deps, chars []int64) ([]string, string) {
	if len(chars) == 0 {
		return nil, ""
	}
	rows, err := deps.DB().ListSnapshotsForUser(ctx, db.ListSnapshotsForUserParams{UserID: deps.UserID(ctx), Kinds: []string{esi.SnapPlanets}})
	if err != nil {
		logging.Errorf("piplanner: read colonies: %v", err)
	}
	synced, types := 0, map[string]bool{}
	for _, row := range rows {
		var colonies esi.Colonies
		if !slices.Contains(chars, row.CharacterID) || json.Unmarshal([]byte(row.Payload), &colonies) != nil {
			continue
		}
		synced++
		for _, c := range colonies {
			if t := module.DisplayPlanetType(c.PlanetType); t != "" {
				types[t] = true
			}
		}
	}
	out := slices.Sorted(maps.Keys(types))
	switch {
	case synced == 0:
		return nil, "No colonies are synced for these characters. They need planetary access: link them again to grant it. You can plan without it."
	case len(out) == 0:
		return nil, "These characters run no colonies yet."
	}
	return out, "Ticked from the colonies you run: " + strings.Join(out, ", ") + "."
}

// VolumesByName reads every PI commodity's volume from the
// imported SDE, by name. The SDE is the truth for volumes; the
// engine's built-in figures only stand in for a commodity the
// SDE does not carry (or before the SDE is imported), so a
// failed or empty read just returns less.
func VolumesByName(ctx context.Context, deps module.Deps) map[string]float64 {
	names := slices.Sorted(maps.Keys(piplan.AllCommodities))
	out := map[string]float64{}
	types, err := deps.DB().ListSDETypesByNames(ctx, names)
	if err != nil {
		logging.Errorf("piplanner: resolve type IDs for volumes: %v", err)
		return out
	}
	byID := make(map[int64]string, len(types))
	ids := make([]int64, 0, len(types))
	for _, row := range types {
		byID[row.TypeID] = row.Name
		ids = append(ids, row.TypeID)
	}
	physics, err := deps.DB().ListSDETypePhysicsByIDs(ctx, ids)
	if err != nil {
		logging.Errorf("piplanner: read volumes: %v", err)
		return out
	}
	for _, row := range physics {
		if row.Volume > 0 {
			out[byID[row.TypeID]] = row.Volume
		}
	}
	return out
}

// piForgeRegionID is The Forge, whose swept book is the first
// tier of the house price order.
const piForgeRegionID = 10000002

// piPricesByName returns clamped Forge Sell prices for every PI commodity
// via a single bounded GetItemPrices lookup.
func piPricesByName(ctx context.Context, deps module.Deps, now time.Time) (map[string]float64, map[string]int64, string, string) {
	sell, _, ids, line, note := piPricesByNameSides(ctx, deps, now)
	return sell, ids, line, note
}

// piPricesByNameSides returns both clamped Sell (patient sell / input cost)
// and clamped Buy (instant cash-out) prices for every PI commodity in one
// bounded GetItemPrices lookup.
func piPricesByNameSides(ctx context.Context, deps module.Deps, now time.Time) (map[string]float64, map[string]float64, map[string]int64, string, string) {
	names := slices.Sorted(maps.Keys(piplan.AllCommodities))
	sellOut := map[string]float64{}
	buyOut := map[string]float64{}
	idByName := map[string]int64{}
	rows, err := deps.DB().ListSDETypesByNames(ctx, names)
	if err != nil {
		logging.Errorf("piplanner: resolve type IDs: %v", err)
		return sellOut, buyOut, idByName, "Prices unavailable", "The item lookup failed, so nothing is priced. Quantities, factories and taxes still work."
	}
	nameByID := map[int64]string{}
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		nameByID[row.TypeID] = row.Name
		idByName[row.Name] = row.TypeID
		ids = append(ids, row.TypeID)
	}
	var newest time.Time
	fromForge, estimated, other := 0, 0, 0
	itemPrices, perr := deps.GetItemPrices(ctx, piForgeRegionID, ids)
	if perr != nil {
		logging.Errorf("piplanner: item prices: %v", perr)
	}
	for _, id := range ids {
		ip, ok := itemPrices[id]
		if !ok {
			continue
		}
		// Sell-order side: what a typical order costs at the hub (Ask),
		// the estimated value where the item has no real market or no
		// ask. Buy-order side: what it sells for now (Bid).
		sell := ip.Ask
		if ip.NoMarket || sell <= 0 {
			sell = ip.Mark
		}
		if sell > 0 {
			sellOut[nameByID[id]] = sell
		}
		buy := ip.Bid
		if ip.NoMarket {
			buy = 0
		}
		if buy > 0 {
			buyOut[nameByID[id]] = buy
		}
		if sell <= 0 && buy <= 0 {
			continue
		}
		switch ip.Source {
		case "region_microstructure", "hub_microstructure":
			fromForge++
			if ip.UpdatedAt.After(newest) {
				newest = ip.UpdatedAt
			}
		case "contract_history":
			estimated++
		default:
			other++
		}
	}
	priced := fromForge + estimated + other
	if priced == 0 {
		return sellOut, buyOut, idByName, "No prices yet", "No PI commodity has a Forge sell price or a stored estimate yet. Quantities, factories and taxes already work."
	}
	line := "Prices from The Forge"
	if !newest.IsZero() {
		line += ", updated " + piAgo(now.Sub(newest))
	}
	note := ""
	if estimated+other > 0 {
		note = fmt.Sprintf("%d of %d PI commodities price from our own Forge market figures; %d use contract history and %d another fallback source.", fromForge, len(names), estimated, other)
	}
	if missing := len(names) - priced; missing > 0 {
		if note != "" {
			note += " "
		}
		note += fmt.Sprintf("%d have no price yet and show a dash, never a zero.", missing)
	}
	return sellOut, buyOut, idByName, line, note
}

// piAgo says how long ago a price row landed, in the strip's words.
func piAgo(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return humanize.Plural(int(d/time.Minute), "minute") + " ago"
	case d < 48*time.Hour:
		return humanize.Plural(int(d/time.Hour), "hour") + " ago"
	}
	return humanize.Plural(int(d/(24*time.Hour)), "day") + " ago"
}

func fillPIPlanDisplay(view *piPlannerView, plan *piplan.Plan, ids map[string]int64) {
	// The summary figures read in whole ISK: they sit on stat tiles
	// and in prose, where cents only crowd the number. The table
	// keeps them.
	isk := func(f float64, known bool) string {
		if !known {
			return "—"
		}
		return esi.FormatInt(int64(math.Round(f)))
	}
	// Lines already ordered target-first by the engine call site;
	// re-sort display: tier descending, target first within tier.
	lines := append([]piplan.Line(nil), plan.Lines...)
	sort.SliceStable(lines, func(i, j int) bool {
		if lines[i].Name == plan.Target {
			return true
		}
		if lines[j].Name == plan.Target {
			return false
		}
		ri, rj := piplan.TierRank(lines[i].Tier), piplan.TierRank(lines[j].Tier)
		if ri != rj {
			return ri > rj
		}
		return lines[i].Name < lines[j].Name
	})
	maxFact := 1
	for _, ln := range lines {
		if ln.Tier != piplan.TierRaw && ln.Factories > maxFact {
			maxFact = ln.Factories
		}
	}
	for _, ln := range lines {
		row := piLineRow{
			Name: ln.Name, TypeID: ids[ln.Name], Tier: string(ln.Tier),
			TierKey: strings.ToLower(string(ln.Tier)), Target: ln.Name == plan.Target,
			Needed: formatQty(ln.Needed), PerHour: formatQty(ln.PerHour),
			Volume: fmt.Sprintf("%.1f m³", ln.Volume),
		}
		if ln.Volume >= 1000 {
			row.Volume = wholeQty(ln.Volume) + " m³"
		}
		if ln.Tier == piplan.TierRaw {
			row.Factories = "—"
			row.Facility = "Extractor"
		} else {
			row.Factories = strconv.Itoa(ln.Factories)
			row.FactPct = ln.Factories * 100 / maxFact
			row.Facility = string(ln.Facility)
		}
		if ln.PriceKnown {
			row.Price = esi.FormatISK(ln.Price)
			row.Value = esi.FormatISK(ln.LineValue)
		} else {
			row.Price, row.Value = "—", "—"
		}
		view.Lines = append(view.Lines, row)
	}
	view.Revenue = isk(plan.Revenue, plan.RevenueKnown)
	view.RawCost = isk(plan.RawCost, plan.RawCostKnown)
	view.StepCost = isk(plan.StepCost, plan.StepCostKnown)
	view.ProfitWhole = isk(plan.ProfitWhole, plan.RevenueKnown && plan.RawCostKnown)
	view.MarginWhole = "—"
	if plan.RevenueKnown && plan.RawCostKnown {
		view.MarginWhole = fmt.Sprintf("%+.1f%%", plan.MarginWhole)
	}
	view.ProfitStep = isk(plan.ProfitStep, plan.RevenueKnown && plan.StepCostKnown)
	view.MarginStep = "—"
	if plan.RevenueKnown && plan.StepCostKnown {
		view.MarginStep = fmt.Sprintf("%+.1f%%", plan.MarginStep)
	}
	view.ExportTax = isk(plan.ExportTax, true)
	view.ImportTax = isk(plan.ImportTax, true)
}

// formatQty keeps a tenth on a small amount only.
func formatQty(f float64) string {
	if f == math.Trunc(f) || f >= 1000 {
		return wholeQty(f)
	}
	return fmt.Sprintf("%.1f", f)
}

// buildPIGraph shapes the five-tier dependency map. Chain nodes
// (inputs of target) highlight; downstream consumers dim less;
// everything else dims. Coverage tints raws/P1s.
func buildPIGraph(target string, selected []string, prices map[string]float64) ([]piGraphCol, string) {
	chain := map[string]bool{}
	for _, n := range piplan.ChainNodes(target) {
		chain[n] = true
	}
	// Downstream: commodities that (transitively) consume target.
	downstream := map[string]bool{}
	for name := range piplan.AllCommodities {
		if name == target {
			continue
		}
		if slices.Contains(piplan.ChainNodes(name), target) {
			downstream[name] = true
		}
	}
	covAvail := map[string]bool{}
	for _, p := range selected {
		for _, raw := range piplan.PlanetYields[p] {
			covAvail[raw] = true
		}
	}
	// P1 covered when its raw is available.
	p1Covered := map[string]bool{}
	for _, p1 := range piplan.ByTier(piplan.TierP1) {
		if raw, ok := piplan.RawForP1(p1); ok && covAvail[raw] {
			p1Covered[p1] = true
		}
	}
	mk := func(name string) piGraphNode {
		n := piGraphNode{Name: name, Tier: string(piplan.TierOf(name))}
		if p, ok := prices[name]; ok && p > 0 {
			n.Price = esi.FormatISK(p)
		}
		switch {
		case name == target:
			n.Class = "selected"
		case chain[name]:
			n.Class = "input"
			// Tint chain P1/raws by coverage when planets chosen.
			if len(selected) > 0 {
				if piplan.TierOf(name) == piplan.TierRaw && !covAvail[name] {
					n.Class = "input missing"
				}
				if piplan.TierOf(name) == piplan.TierP1 && !p1Covered[name] {
					n.Class = "input missing"
				}
			}
		case downstream[name]:
			n.Class = "output"
		default:
			n.Class = "dimmed"
		}
		if piplan.TierOf(name) == piplan.TierRaw {
			n.Planets = strings.Join(piplan.RawSources[name], ", ")
		}
		if name == target || chain[name] {
			n.On = piProducedOn(name, selected)
		}
		return n
	}
	cols := []piGraphCol{
		{Title: "Planets", Nodes: nil},
		{Title: "Raw (R0)", Nodes: nil},
		{Title: "P1", Nodes: nil},
		{Title: "P2", Nodes: nil},
		{Title: "P3", Nodes: nil},
		{Title: "P4", Nodes: nil},
	}
	sel := map[string]bool{}
	for _, p := range selected {
		sel[p] = true
	}
	// A planet type that yields any raw on the chain is a source
	// for it, ticked or not, so the column shows every planet the
	// target could be made from beside the ones selected.
	source := map[string]bool{}
	for _, raw := range piplan.RequiredRaws(target) {
		for _, p := range piplan.RawSources[raw] {
			source[p] = true
		}
	}
	for _, pt := range piplan.PlanetTypes {
		cls := "dimmed"
		if sel[pt] {
			cls = "covered"
		} else if source[pt] {
			cls = "source"
		}
		if source[pt] {
			cls += " can-supply"
		}
		cols[0].Nodes = append(cols[0].Nodes, piGraphNode{Name: pt, Tier: "Planet", Class: cls})
	}
	for i, tier := range []piplan.Tier{piplan.TierRaw, piplan.TierP1, piplan.TierP2, piplan.TierP3, piplan.TierP4} {
		for _, name := range piplan.ByTier(tier) {
			cols[i+1].Nodes = append(cols[i+1].Nodes, mk(name))
		}
	}
	// JSON for pi.js highlighting (names + inputs only).
	type gnode struct {
		Name   string   `json:"name"`
		Inputs []string `json:"inputs"`
	}
	graph := map[string]gnode{}
	for name := range piplan.AllCommodities {
		var ins []string
		for in := range piplan.InputsOf(name) {
			ins = append(ins, in)
		}
		slices.Sort(ins)
		graph[name] = gnode{Name: name, Inputs: ins}
	}
	blob, _ := json.Marshal(graph)
	return cols, string(blob)
}

func piProfitableChains(prices map[string]float64, s piplan.Settings, target string) []piProfitRow {
	var rows []piProfitRow
	for _, tier := range []piplan.Tier{piplan.TierP4, piplan.TierP3} {
		for _, name := range piplan.ByTier(tier) {
			plan, err := piplan.PlanFor(name, 10, s, prices)
			if err != nil || !plan.RevenueKnown || !plan.RawCostKnown || plan.Revenue <= 0 {
				continue
			}
			rows = append(rows, piProfitRow{
				Name: name, Margin: fmt.Sprintf("%+.1f%%", plan.MarginWhole), MarginVal: plan.MarginWhole,
				Profit: esi.FormatISK(plan.ProfitWhole),
			})
		}
	}
	slices.SortFunc(rows, func(a, b piProfitRow) int { return cmp.Compare(b.MarginVal, a.MarginVal) })
	if len(rows) > 8 {
		rows = rows[:8]
	}
	// Attach URLs preserving nothing but the pick; bars run against
	// the best margin listed, and a loss draws no bar.
	best := 0.0
	if len(rows) > 0 {
		best = rows[0].MarginVal
	}
	for i := range rows {
		rows[i].URL = "/industry/pi/?product=" + strings.ReplaceAll(rows[i].Name, " ", "+")
		rows[i].On = rows[i].Name == target
		if best > 0 && rows[i].MarginVal > 0 {
			rows[i].BarPct = int(math.Round(rows[i].MarginVal / best * 100))
		}
	}
	return rows
}

// piProducedOn names the planet types a chain node is made on (see
// piGraphNode.On). pi.js recomputes the same line live as planets
// are ticked: a change to either side must change both.
func piProducedOn(name string, selected []string) string {
	raw := ""
	switch piplan.TierOf(name) {
	case piplan.TierRaw:
		raw = name
	case piplan.TierP1:
		raw, _ = piplan.RawForP1(name)
	default:
		if sch, ok := piplan.Schematics[name]; ok {
			if only := piplan.FactoryPlanetOnly(sch.Facility); only != "Any" {
				return "factory on " + only
			}
		}
		return "factory on any planet"
	}
	sel := map[string]bool{}
	for _, p := range selected {
		sel[p] = true
	}
	var on []string
	for _, p := range piplan.RawSources[raw] {
		if sel[p] {
			on = append(on, p)
		}
	}
	if len(on) == 0 {
		on = piplan.RawSources[raw]
	}
	return "on " + strings.Join(on, ", ")
}

// Module exposes the PI planner module registration contract.
var Module = module.Module{
	ID:       "piplanner",
	Title:    "PI Planner",
	Requires: []string{},
	// The planner works for anyone, signed in or not.
	Scopes: []module.Scope{},
	EnhanceScopes: []module.Scope{
		{Scope: "esi-planets.manage_planets.v1", Unlocks: "Your colonies fill in the planet picker and the coverage check."},
	},
	Sitemap: []module.SitemapEntry{
		{Path: "/industry/pi/", ChangeFreq: "monthly", Priority: "0.8"},
		{Path: finderPath, ChangeFreq: "monthly", Priority: "0.8"},
	},
	Activities: []string{"industry"},
	Nav: []module.NavSection{
		{
			Section: "industry",
			Entries: []module.NavEntry{
				{Href: "/industry/pi/", Label: "PI Planner", Pages: []string{"piplanner.html"}},
				{Href: finderPath, Label: "Planet Finder", Pages: []string{"pi_finder.html"}},
			},
		},
	},
	Routes: func(r chi.Router, deps module.Deps) {
		r.With(deps.AnonPages()).Get("/industry/pi/", HandlePIPlanner(deps))
		r.With(deps.AnonPages()).Get(finderPath, HandleFinder(deps))
		r.With(deps.AnonSim()).Post("/industry/pi/solve", HandleSolve(deps))
		r.With(deps.AnonPages()).Get("/industry/pi/plan.json", HandlePlanJSON(deps))
		r.With(deps.AnonSim()).Post("/industry/pi/colony", HandleColony(deps))
		r.With(deps.AnonSim()).Post("/industry/pi/done", HandleDone(deps))
		r.Get("/industry/pi/colony-view", HandleViewColony(deps))
		r.With(deps.AnonPages()).Get("/industry/pi/systems", HandleSystemSuggest(deps))
	},
	Pages: []module.Page{
		{
			Template: "piplanner.html",
			Section:  "industry",
			Scripts:  []string{"/static/pi.js", "/static/pi_colony.js"},
		},
		{Template: "pi_finder.html", Section: "industry"},
	},
}
