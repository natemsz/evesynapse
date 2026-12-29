package reactions

import (
	"context"
	"html/template"
	"math"
	"net/http"
	"slices"
	"sort"
	"strconv"

	"evesynapse/internal/app/module"
	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
	"evesynapse/internal/markethistory"
	"evesynapse/internal/pricing"
	"evesynapse/internal/reactionplan"
)

// screenerView is the Screener page: every formula ranked by what one
// slot earns in a day with every input bought.
type screenerView struct {
	Cats      []catLink
	MinISK    module.Options
	Sorts     module.Options
	Rows      []screenRow
	Unpriced  int
	Thin      int
	Hidden    int
	SortLabel string
	// UsesName and UsesClear: the list is narrowed to the formulas
	// that consume one type (a market page's link).
	Uses      string
	UsesName  string
	UsesClear string
}

// catLink lists one category of formulas, whose key colors its dot.
type catLink struct {
	module.NavLink
	Key string // "" for all of them
}

// screenRow is one formula's slot-day.
type screenRow struct {
	TypeID           int64
	Name             string
	Category         string
	CatKey           string
	PerRun           string
	Input            string
	Fees             string
	Output           template.HTML // with a note when the price is far over the item's value
	Margin           string
	MarginSort       float64
	Profit           float64
	SlotDay          string
	SlotDaySort      float64
	Good             bool
	ChainSlotDay     string
	ChainSlotDaySort float64
	ChainGood        bool
	ChainPriced      bool
	Priced           bool
	Traded           bool
	Sellable         bool
	Demand           string
	DemandSort       float64
	Share            string
	Trend            string
	TrendKey         string
	SparkCard        template.HTML
	Href             string
	uses             []int64
	iskTraded7d      float64
}

var screenSorts = module.Options{
	{Value: "slotday", Label: "ISK / slot / day"},
	{Value: "chain", Label: "Chain ISK / slot / day"},
	{Value: "margin", Label: "Net Margin %"},
	{Value: "profit", Label: "Net Profit"},
	{Value: "demand", Label: "Daily ISK Traded (7d)"},
}

func handleScreener(deps module.Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		q := r.URL.Query()
		p := newPageCtx(ctx, deps, q, screenerPath)
		data := &PageData{ShellData: deps.PageShell(ctx), Ctx: p, Screener: buildScreener(ctx, p)}
		deps.Render(ctx, w, http.StatusOK, "reactions.html", data)
	}
}

func buildScreener(ctx context.Context, p *pageCtx) *screenerView {
	p.savePrefs(ctx, "", "", "", false, false, false)
	v := &screenerView{}
	cat := reactionplan.Category(p.q.Get("cat"))
	if cat.Label() == "" {
		cat = ""
	}
	addCat := func(c reactionplan.Category, label string) {
		href := p.href(screenerPath, map[string]string{"cat": string(c), "minisk": p.q.Get("minisk"), "sort": p.q.Get("sort"), "uses": p.q.Get("uses")})
		v.Cats = append(v.Cats, catLink{Key: string(c), NavLink: module.NavLink{Label: label, Href: href, Active: c == cat}})
	}
	addCat("", "All formulas")
	for _, c := range reactionplan.Categories {
		addCat(c, c.Label())
	}
	floorParam := p.q.Get("minisk")
	if floorParam == "" {
		floorParam = "0"
	}
	minISK, floorParam := markethistory.ResolveMinISK(floorParam, p.RegionID)
	v.MinISK = module.PickISKFloor(floorParam)
	sortKey := screenSorts.Known(p.q.Get("sort"))
	v.Sorts, v.SortLabel = screenSorts.Pick(sortKey), screenSorts.Label(sortKey)

	uses, _ := strconv.ParseInt(p.q.Get("uses"), 10, 64)
	if p.g.names[uses] == "" {
		uses = 0
	} else {
		v.Uses, v.UsesName = itoa(uses), p.g.name(uses)
		v.UsesClear = p.href(screenerPath, map[string]string{"cat": p.q.Get("cat"), "minisk": p.q.Get("minisk"), "sort": p.q.Get("sort")})
	}

	allRows := p.screenRows(ctx)
	var sparkKeys []module.SparkKey
	for _, row := range allRows {
		if cat != "" && row.CatKey != string(cat) {
			continue
		}
		if uses != 0 && !slices.Contains(row.uses, uses) {
			continue
		}
		if minISK > 0 && row.iskTraded7d < float64(minISK) {
			v.Hidden++
			continue
		}
		if !row.Priced {
			v.Unpriced++
		} else if !row.Sellable {
			v.Thin++
		}
		row.Href = p.href(plannerPath, map[string]string{"target": itoa(row.TypeID)})
		v.Rows = append(v.Rows, row)
		if row.Trend != "" {
			sparkKeys = append(sparkKeys, module.SparkKey{RegionID: p.RegionID, TypeID: row.TypeID})
		}
	}
	if len(sparkKeys) > 0 {
		sparks := p.deps.PriceSparks(ctx, sparkKeys)
		for i := range v.Rows {
			if card := sparks[module.SparkKey{RegionID: p.RegionID, TypeID: v.Rows[i].TypeID}]; card != "" {
				v.Rows[i].SparkCard = card
			}
		}
	}
	key := func(r screenRow) float64 {
		switch sortKey {
		case "chain":
			return r.ChainSlotDaySort
		case "margin":
			return r.MarginSort
		case "profit":
			return r.Profit
		case "demand":
			return r.DemandSort
		}
		return r.SlotDaySort
	}
	sort.SliceStable(v.Rows, func(i, j int) bool {
		if ti, tj := v.Rows[i].tier(), v.Rows[j].tier(); ti != tj {
			return ti < tj
		}
		return key(v.Rows[i]) > key(v.Rows[j])
	})
	return v
}

// screenRows prices every formula at the page's settings, kept a short
// while for the next reader with the same ones.
func (p *pageCtx) screenRows(ctx context.Context) []screenRow {
	fac := p.Facility.Fac
	ck := screenCacheKey{
		deps: p.deps, regionID: p.RegionID,
		hull: fac.Hull, band: fac.Band, meRig: fac.MERig, teRig: fac.TERig, sci: fac.SCI, tax: fac.Tax,
		inBasis: p.InBasis, outBasis: p.OutBasis, level: p.Level, haul: p.Haul,
		broker: p.broker, salesTax: p.salesTax,
	}
	return cachedScreenRows(ck, func() []screenRow {
		outputs := map[int64]bool{}
		for _, f := range p.g.formulas {
			outputs[f.ProductTypeID] = true
		}
		in, out, prices := p.unitPrices(ctx, p.g.typeIDs(), outputs)
		pr := p.pricing(ctx, in, out)
		demand := reactionDemand(ctx, p.deps, p.RegionID, p.g)
		tf := fac.TimeFactor(p.Level)
		chainOpt := reactionplan.Options{Facility: fac, ReactionsLevel: p.Level, Slots: 1}
		built := make([]screenRow, 0, len(p.g.formulas))
		for _, f := range p.g.formulas {
			d := demand[f.ProductTypeID]
			e := reactionplan.Screen(f, fac, p.Level, pr)
			runsInt := reactionplan.RunsPerDay(f, tf)
			runs := float64(runsInt)
			matIDs := make([]int64, 0, len(f.Materials))
			hasSub := false
			for _, m := range f.Materials {
				matIDs = append(matIDs, m.TypeID)
				if p.g.book[m.TypeID] != nil {
					hasSub = true
				}
			}
			row := screenRow{
				TypeID:           f.ProductTypeID,
				Name:             p.g.name(f.ProductTypeID),
				Category:         f.Category.Label(),
				CatKey:           string(f.Category),
				PerRun:           "x" + esi.FormatInt(f.ProductQuantity) + " / run · " + dur(reactionplan.Seconds(f.TimeSeconds, 1, tf)),
				Priced:           len(e.Missing) == 0 && e.FeesKnown,
				ChainSlotDay:     "-",
				ChainSlotDaySort: math.Inf(-1),
				uses:             matIDs,
				iskTraded7d:      d.IskTraded7d,
			}
			row.Input = humanize.ISKCompact(e.InputCost / runs)
			row.Fees = "-"
			if e.FeesKnown {
				row.Fees = humanize.ISKCompact(e.JobFees / runs)
			}
			row.Output = "-"
			if unit := pr.Output[f.ProductTypeID]; unit > 0 {
				note := pricing.SellOrderWarning(unit, unit, p.OutBasis == "bid", prices[f.ProductTypeID])
				if note != "" {
					note = "The price of one unit is " + note
				}
				row.Output = module.PriceNoted(humanize.ISKCompact(e.Revenue/runs), "", note)
			}
			row.Margin, row.SlotDay = "-", "-"
			row.MarginSort, row.SlotDaySort, row.Profit = math.Inf(-1), math.Inf(-1), math.Inf(-1)
			if row.Priced {
				row.Margin = signedPct(e.NetMarginPct)
				row.MarginSort = e.NetMarginPct
				row.SlotDay = humanize.ISKCompact(e.ISKPerSlotDay)
				row.SlotDaySort = e.ISKPerSlotDay
				row.Profit = e.NetProfit / runs
				row.Good = e.NetProfit > 0
			}
			if hasSub {
				if cplan, err := reactionplan.Build(p.g.book, f.ProductTypeID, runsInt, chainOpt); err == nil {
					ce := reactionplan.Price(cplan, fac, pr)
					if len(ce.Missing) == 0 && ce.FeesKnown {
						row.ChainPriced = true
						row.ChainSlotDay = humanize.ISKCompact(ce.ISKPerSlotDay)
						row.ChainSlotDaySort = ce.ISKPerSlotDay
						row.ChainGood = ce.NetProfit > 0
					}
				}
			} else if row.Priced {
				row.ChainSlotDaySort = row.SlotDaySort
			}
			row.Demand = "No trades"
			if d.IskTraded7d > 0 {
				row.Demand = humanize.ISKCompact(d.IskTraded7d) + "/d"
				row.DemandSort = d.IskTraded7d
				row.Traded = true
			}
			if dm := reactionplan.DemandOf(e.OutputUnits, d.AvgVol7d); dm.Known {
				row.Share = groupedPct(dm.ShareOf7dPct) + " of 7d volume"
				row.Sellable = dm.ShareOf7dPct <= 100
			}
			if d.Signal != "" {
				row.Trend, row.TrendKey = d.Signal, trendKey(d.Signal)
			}
			built = append(built, row)
		}
		return built
	})
}

// tier ranks priced rows whose slot-day sells within a week first, then
// priced rows on thinner markets, then the rest.
func (r screenRow) tier() int {
	switch {
	case r.Priced && r.Sellable:
		return 0
	case r.Priced:
		return 1
	}
	return 2
}

// trendKey is the value read label's color class.
func trendKey(label string) string {
	switch label {
	case "Supported", "Rebound":
		return "good"
	case "Stretched", "Falling":
		return "warn"
	case "Discount", "Pullback":
		return "info"
	}
	return "flat"
}

func signedPct(v float64) string {
	s := pct(v, 1)
	if v > 0 {
		s = "+" + s
	}
	return s
}
