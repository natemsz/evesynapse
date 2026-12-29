package chainmap

import (
	"context"
	"fmt"
	"html/template"
	"math"
	"net/url"
	"strconv"
	"strings"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
	"evesynapse/internal/markethistory"
	"evesynapse/internal/pricing"
	"evesynapse/internal/reactionplan"
)

// SortHead is one sortable column header: its toggle URL, explicit
// ascending/descending URLs for the narrow card sort picker, and active
// aria-sort value ("ascending", "descending", or "").
type SortHead struct {
	Href, AscHref, DescHref, Sorted string
}

// Screen holds the common controls and one page of ranked results.
type Screen struct {
	FacilityKey, StructurePrefs                                                   string
	Pager                                                                         *module.PageNav
	Levels                                                                        []int
	LevelSet                                                                      bool
	A                                                                             db.ScreenIndustryParams
	Regions                                                                       []module.NamedChoice
	Facilities, Hulls, Bands, MERigs, TERigs, MinISK, MaxVol, Categories, Sources module.Options
	Heads                                                                         map[string]SortHead
	SortDir                                                                       string
	Summary, Fees, Warning, Scope, Path, Region, Stamp, Clear, UsesName           string
	SCI, Tax                                                                      float64
	Level                                                                         int
	Rows                                                                          []result
	Matches                                                                       int64
	Failed                                                                        bool
}
type result struct {
	db.ScreenIndustryRow
	Output, Day                                                           template.HTML
	PriceRisk                                                             string
	Sub, Input, Install, Profit, Margin, Chain, Demand, Share, Href, Tone string
	Spark                                                                 template.HTML
}

// Basis is the reader's market, skills and effective order choices.
type Basis struct {
	Region                       int64
	Broker, SalesTax, Time, Haul float64
	Estimated, Reaction          bool
	Skills, In, Out              string
	Level                        int
}

func number(q url.Values, k string, def, max float64) float64 {
	n, err := strconv.ParseFloat(q.Get(k), 64)
	if err != nil || math.IsNaN(n) || n < 0 || n > max {
		return def
	}
	return n
}

// Settings applies one facility and one set of research assumptions.
func Settings(ctx context.Context, deps module.Deps, q url.Values, b Basis, options []industryfac.Option) *Screen {
	v := &Screen{Level: b.Level, Scope: q.Get("scope")}
	a := &v.A
	a.Account = deps.UserID(ctx)
	a.Hub = b.Region
	a.Reactions = b.Reaction
	a.TimeFactor = b.Time
	a.MatFactor = 1
	a.BuyOrder = b.In == "bid"
	a.Haul = b.Haul
	a.Sale = b.Out
	if a.Sale != "bid" && a.Sale != "mark" {
		a.Sale = "ask"
	}
	a.SellFee = b.SalesTax
	if a.Sale != "bid" {
		a.SellFee += b.Broker
	}
	if a.BuyOrder {
		a.BuyFee = b.Broker
	}
	for _, r := range deps.MarketRegions() {
		if _, ok := deps.MarketHubStation(r.ID); !ok {
			continue
		}
		v.Regions = append(v.Regions, module.NamedChoice{ID: r.ID, Name: r.Name, Selected: r.ID == a.Hub})
		if r.ID == a.Hub {
			v.Region = r.Name
		}
	}
	hulls := []int64{industryfac.RaitaruTypeID, industryfac.AzbelTypeID, industryfac.SotiyoTypeID}
	bands := module.Options{{Value: "low", Label: "Lowsec"}, {Value: "null", Label: "Nullsec"}, {Value: "wh", Label: "Wormhole"}}
	if b.Reaction {
		hulls = []int64{reactionplan.AthanorTypeID, reactionplan.TataraTypeID}
	} else {
		bands = append(bands, module.Option{Value: "high", Label: "Highsec"})
		a.Pinned = a.Account > 0 && q.Get("owned") == "pinned"
		a.Owned = a.Account > 0 && (q.Get("owned") == "1" || a.Pinned)
		sources := module.Options{{Value: "", Label: "Any source"}, {Value: "standard", Label: "Market or invention"}, {Value: "market", Label: "Market only"}, {Value: "invention", Label: "Invention only"}, {Value: "lp", Label: "LP offers"}}
		if sources.Has(q.Get("source")) {
			a.Sourcing = q.Get("source")
		}
		v.Sources = sources.Pick(a.Sourcing)
		a.Me = int64(number(q, "me", 5, 10))
		a.Te = int64(number(q, "te", 10, 20))
	}
	f := reactionplan.Facility{Hull: hulls[0], MERig: reactionplan.ParseRig(q.Get("merig")), TERig: reactionplan.ParseRig(q.Get("terig")), Band: reactionplan.ParseBand(q.Get("band"))}
	if b.Reaction && f.Band == reactionplan.High {
		f.Band = reactionplan.Low
	}
	for _, id := range hulls {
		k := strconv.FormatInt(id, 10)
		if q.Get("hull") == k {
			f.Hull = id
		}
		v.Hulls = append(v.Hulls, module.Option{Value: k, Label: industryfac.HullName(id)})
	}
	v.Hulls = v.Hulls.Pick(strconv.FormatInt(f.Hull, 10))
	v.Bands = bands.Pick(string(f.Band))
	rigs := module.Options{{Value: "none", Label: "None"}, {Value: "t1", Label: "Tech I"}, {Value: "t2", Label: "Tech II"}}
	v.MERigs = rigs.Pick(string(f.MERig))
	v.TERigs = rigs.Pick(string(f.TERig))
	v.SCI = number(q, "sci", 0, 100)
	v.Tax = number(q, "tax", 0, 100)
	f.SCI = v.SCI / 100
	f.Tax = v.Tax / 100
	v.Facilities = module.Options{{Value: "none", Label: "No structure bonuses"}, {Value: "custom", Label: "Custom structure"}}
	key := "none"
	v.Summary = "No structure bonuses"
	if q.Get("fac") == "custom" {
		key = "custom"
		v.Summary = industryfac.HullName(f.Hull) + " · " + f.Band.Label()
	}
	for _, o := range options {
		v.Facilities = append(v.Facilities, module.Option{Value: o.Key, Label: o.Label})
		if o.Key == q.Get("fac") {
			key = o.Key
			f = o.Fac
			v.Summary = o.Label
			v.Warning = o.Warn
			if !o.SCIKnown {
				v.Warning += " System cost index unavailable."
			}
			if !o.RigsKnown && o.Group == industryfac.GroupCorp {
				v.Warning += " No rigs on file."
			}
		}
	}
	v.Facilities = v.Facilities.Pick(key)
	v.FacilityKey = key
	if b.Reaction {
		prefs := url.Values{"fac": {key}}
		if key == "custom" {
			prefs.Set("hull", strconv.FormatInt(f.Hull, 10))
			prefs.Set("band", string(f.Band))
			prefs.Set("merig", string(f.MERig))
			prefs.Set("terig", string(f.TERig))
			prefs.Set("sci", strconv.FormatFloat(v.SCI, 'f', -1, 64))
			prefs.Set("tax", strconv.FormatFloat(v.Tax, 'f', -1, 64))
		}
		v.StructurePrefs = prefs.Encode()
	}
	a.JobFee = reactionplan.SCCSurcharge
	if key != "none" {
		if b.Reaction {
			a.TimeFactor *= f.TimeFactor(0)
			a.MatFactor = f.MaterialFactor()
			a.JobFee = f.FeeRate()
		} else {
			mat, t, cost := industryfac.ManufacturingFactors(f.Hull, f.MERig, f.TERig, f.Band)
			a.MatFactor = mat
			a.TimeFactor *= t
			a.JobFee += f.Tax + f.SCI*cost
		}
	}
	if !b.Reaction {
		if a.Owned {
			scope := "Owned blueprints"
			if a.Pinned {
				scope = "Owned · Pinned"
			}
			v.Summary = scope + " · " + v.Summary + " · Actual ME/TE"
		} else {
			v.Summary = "All blueprints · " + v.Summary + fmt.Sprintf(" · ME %d / TE %d", a.Me, a.Te)
		}
	}
	v.Summary += " · " + b.Skills
	for _, o := range v.Sources {
		if o.Selected && o.Value != "" {
			v.Summary += " · " + o.Label
		}
	}
	v.Fees = fmt.Sprintf("Job fee %.2f%% of estimated item value · Broker %.2f%% · Sales tax %.2f%%", 100*a.JobFee, 100*b.Broker, 100*b.SalesTax)
	if b.Estimated {
		v.Fees += " (estimated rates)"
	}
	return v
}

const pageSize = 40

// Load reads a single SQL-ranked page. Spark charts are limited to visible products.
func (v *Screen) Load(ctx context.Context, deps module.Deps, q url.Values, path string, href func(db.ScreenIndustryRow) string) {
	a := &v.A
	v.Path = path
	a.Term = strings.TrimSpace(q.Get("q"))
	sortCols := []string{"name", "inputs", "install", "output", "profit", "margin", "slotday", "demand"}
	if a.Reactions {
		sortCols = append(sortCols, "chain")
		v.Categories = module.Options{{Value: "", Label: "All formulas"}}
		for _, name := range []string{"Intermediate Materials", "Unrefined Mineral", "Composite", "Hybrid Polymers", "Biochemical Material", "Molecular-Forged Materials"} {
			cat := reactionplan.CategoryOfGroup(name)
			v.Categories = append(v.Categories, module.Option{Value: string(cat), Label: cat.Label()})
			if string(cat) == q.Get("cat") {
				a.Family = name
			}
		}
		v.Categories = v.Categories.Pick(q.Get("cat"))
	}
	a.Ranking = "slotday"
	reqSort := q.Get("sort")
	for _, col := range sortCols {
		if reqSort == col {
			a.Ranking = col
			break
		}
	}
	defaultAsc := func(col string) bool { return col == "name" }
	switch q.Get("dir") {
	case "asc":
		a.SortAsc = true
	case "desc":
		a.SortAsc = false
	default:
		a.SortAsc = defaultAsc(a.Ranking)
	}
	v.SortDir = "desc"
	if a.SortAsc {
		v.SortDir = "asc"
	}
	sortURL := func(col, dir string) string {
		p := url.Values{}
		for k, vals := range q {
			if k == "page" || k == "save" {
				continue
			}
			p[k] = vals
		}
		if col == "slotday" && dir == "desc" {
			p.Del("sort")
			p.Del("dir")
		} else {
			p.Set("sort", col)
			p.Set("dir", dir)
		}
		if len(p) == 0 {
			return path
		}
		return path + "?" + p.Encode()
	}
	v.Heads = make(map[string]SortHead, len(sortCols))
	for _, col := range sortCols {
		ascURL := sortURL(col, "asc")
		descURL := sortURL(col, "desc")
		h := SortHead{AscHref: ascURL, DescHref: descURL}
		if col == a.Ranking {
			if a.SortAsc {
				h.Sorted = "ascending"
				h.Href = descURL
			} else {
				h.Sorted = "descending"
				h.Href = ascURL
			}
		} else if defaultAsc(col) {
			h.Href = ascURL
		} else {
			h.Href = descURL
		}
		v.Heads[col] = h
	}
	floor := q.Get("minisk")
	if floor == "" {
		floor = "0"
	}
	minISK, floor := markethistory.ResolveMinISK(floor, a.Hub)
	a.FloorIsk = float64(minISK)
	v.MinISK = module.PickISKFloor(floor, a.Hub)
	maxVols := module.Options{
		{Value: "", Label: "Any"},
		{Value: "10", Label: "Up to 10%"},
		{Value: "25", Label: "Up to 25%"},
		{Value: "50", Label: "Up to 50%"},
		{Value: "100", Label: "Up to 100% (1 day)"},
		{Value: "700", Label: "Up to 700% (not thin)"},
	}
	rawMaxVol := ""
	if maxVols.Has(q.Get("maxvol")) {
		rawMaxVol = q.Get("maxvol")
	}
	if rawMaxVol != "" {
		a.MaxVolPct, _ = strconv.ParseFloat(rawMaxVol, 64)
	}
	v.MaxVol = maxVols.Pick(rawMaxVol)
	if id, err := strconv.ParseInt(q.Get("uses"), 10, 64); err == nil && id > 0 {
		a.Uses = id
		v.UsesName = deps.TypeName(ctx, id)
		if v.UsesName == "" {
			v.UsesName = strconv.FormatInt(id, 10)
		}
	}
	page := max(int32(1), int32(number(q, "page", 1, 1000000)))
	a.MaxRows = pageSize
	a.SkipRows = (page - 1) * pageSize
	rows, err := deps.DB().ScreenIndustry(ctx, *a)
	if err != nil {
		v.Failed = true
		logging.Errorf("industry screen: %v", err)
		return
	}
	var keys []module.SparkKey
	for _, r := range rows {
		v.Matches = r.Matches
		v.Stamp = r.RComputedAt.UTC().Format("Jan 2, 15:04 UTC")
		item := result{ScreenIndustryRow: r, Href: href(r), Sub: fmt.Sprintf("%d per run", r.RProductQty), Demand: humanize.ISKCompact(r.RTraded)}
		if !a.Reactions {
			item.Sub += fmt.Sprintf(" · ME %d / TE %d", r.RActualMe, r.RActualTe)
		}
		if a.Owned {
			item.Sub += " · " + ownedLabel(r)
		}
		if r.RKnown {
			item.Input = humanize.ISKCompact(r.RMaterials)
			item.Install = humanize.ISKCompact(r.RInstall)
			note, risk := saleWarning(r, a.Sale)
			item.PriceRisk = risk
			item.Output = module.PriceNoted(humanize.ISKCompact(r.RGross), "", note)
			item.Profit = humanize.ISKCompact(r.RProfit)
			item.Day = module.PriceNoted(humanize.ISKCompact(r.RPerDay), "", note)
			item.Margin = fmt.Sprintf("%.1f%%", r.RMargin)
		}
		if r.RChainKnown {
			item.Chain = humanize.ISKCompact(r.RChainDay)
		}
		if r.RVolume > 0 {
			daily := r.RDailyRuns * float64(r.RProductQty)
			item.Share = fmt.Sprintf("%.1f%% of daily volume", 100*daily/r.RVolume)
		}
		if r.RSignal != "" {
			item.Tone = trendKey(r.RSignal)
			keys = append(keys, module.SparkKey{RegionID: a.Hub, TypeID: r.RTypeID})
		}
		v.Rows = append(v.Rows, item)
	}
	if len(keys) > 0 {
		sparks := deps.PriceSparks(ctx, keys)
		for i, r := range v.Rows {
			v.Rows[i].Spark = sparks[module.SparkKey{RegionID: a.Hub, TypeID: r.RTypeID}]
		}
	}
	params := url.Values{}
	for k, vals := range q {
		params[k] = vals
	}
	link := func(n int) string { params.Set("page", strconv.Itoa(n)); return path + "?" + params.Encode() }
	v.Pager = module.BuildPageNav(int(page), (int(v.Matches)+pageSize-1)/pageSize, int(v.Matches), "screen-results", link)
	params.Del("uses")
	v.Clear = link(1)
}

// A thin sell book can turn an unrealistic ask into the top pick.
// Keep the warning visible even on cards that hide the output column.
func saleWarning(r db.ScreenIndustryRow, sale string) (string, string) {
	unit := r.RGross / float64(r.RProductQty)
	note := pricing.SellOrderWarning(unit, unit, sale == "bid", pricing.ItemPrice{Mark: r.RSaleMark})
	if note == "" {
		return "", ""
	}
	return note, fmt.Sprintf("Ask %.1f× estimated value", unit/r.RSaleMark)
}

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
