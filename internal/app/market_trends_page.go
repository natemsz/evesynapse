package app

// The Trends screen (/market/trends/): confirmed price trends ranked
// by Move (sigma), biggest ISK shifts, raw % movers with warning
// flags, volatility leaders, and the filtered change feed.
// Every figure and ranking is precomputed at sweep and history ingest
// time (schemas 101, 188, and 189) and read directly from
// market_movers_ranked with LIMIT; the page never scores, sorts, or
// caches rankings at request time.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/contracts"
	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"evesynapse/internal/markethistory"
)

const (
	marketTrendsRowCap = 100

	moversSortConfirmed = "confirmed"
	moversSortISKMove   = "isk_move"
	moversSortRawPct    = "raw_pct"

	defaultMoversMinISKForge = markethistory.DefaultMinISKForge
	defaultMoversMinISKHub   = markethistory.DefaultMinISKHub
	defaultMoversMinTrades   = markethistory.DefaultMinTrades
)

type moversFloorChoice struct {
	Value string
	Label string
}

var moversSortChoices = []moversFloorChoice{
	{moversSortConfirmed, "Trend strength (σ)"},
	{moversSortISKMove, "Biggest ISK shift"},
	{moversSortRawPct, "Raw % move"},
}

var moversISKChoices = []moversFloorChoice{
	{"auto", "Hub default (100M Forge, 20M other hubs)"},
	{"0", "Any (0 ISK)"},
	{"5000000", "5M ISK"},
	{"20000000", "20M ISK"},
	{"50000000", "50M ISK"},
	{"100000000", "100M ISK"},
	{"250000000", "250M ISK"},
	{"500000000", "500M ISK"},
	{"1000000000", "1B ISK"},
}

var moversTradeChoices = []moversFloorChoice{
	{"0", "Any (0 trades)"},
	{"5", "5 trades"},
	{"10", "10 trades"},
	{"25", "25 trades"},
	{"50", "50 trades"},
	{"100", "100 trades"},
}

var moversSignalChoices = []moversFloorChoice{
	{"", "Any signal"},
	{"Supported", "Supported"},
	{"Pullback", "Pullback"},
	{"Discount", "Discount"},
	{"Rebound", "Rebound"},
	{"Stretched", "Stretched"},
	{"Falling", "Falling"},
	{"Range", "Range"},
}

var (
	moversRisingSignalChoices = []moversFloorChoice{
		{"", "Any signal"},
		{"Supported", "Supported"},
		{"Pullback", "Pullback"},
		{"Stretched", "Stretched"},
	}
	moversFallingSignalChoices = []moversFloorChoice{
		{"", "Any signal"},
		{"Falling", "Falling"},
		{"Discount", "Discount"},
		{"Rebound", "Rebound"},
	}
)

func moversSignalChoicesFor(mode, sortBy string, period int) []moversFloorChoice {
	if sortBy == moversSortConfirmed && (period == 7 || period == 30) {
		if mode == "rising" {
			return moversRisingSignalChoices
		}
		if mode == "falling" {
			return moversFallingSignalChoices
		}
	}
	return moversSignalChoices
}

func normalizeMoversSignal(s string, allowed []moversFloorChoice) string {
	for _, c := range allowed {
		if c.Value != "" && c.Value == s {
			return c.Value
		}
	}
	return ""
}

func periodMoveSigma(mode string, period int, sortBy string, score float64, chg1, chg7, chg30, swing30 sql.NullFloat64) float64 {
	if mode == "volatile" {
		return 0
	}
	if sortBy == moversSortConfirmed && score > 0 {
		return score
	}
	var chg sql.NullFloat64
	days := 7.0
	switch period {
	case 1:
		chg, days = chg1, 1.0
	case 30:
		chg, days = chg30, 30.0
	default:
		chg, days = chg7, 7.0
	}
	if !chg.Valid || chg.Float64 <= -100 {
		return 0
	}
	vol := 5.0
	if swing30.Valid && swing30.Float64 > 0 {
		vol = swing30.Float64
	}
	if vol < 2.0 {
		vol = 2.0
	}
	return math.Abs(math.Log(1.0+chg.Float64/100.0)) * 100.0 / (vol * math.Sqrt(days))
}

func moversRankSummary(mode, sortBy string, period int) string {
	if mode == "changes" {
		return "Items whose VWAP trend, supply, or book spread shifted sharply over the selected period. All figures are precomputed from regional sweeps and trade history."
	}
	switch sortBy {
	case moversSortISKMove:
		if mode == "volatile" {
			return "Trusted two-sided markets ranked by daily ISK swing (price times daily units times 30-day volatility). All figures are precomputed from regional sweeps and trade history."
		}
		return "Trusted two-sided markets ranked by daily ISK repriced over the selected period. All figures are precomputed from regional sweeps and trade history."
	case moversSortRawPct:
		if mode == "volatile" {
			return "All markets clearing the activity floors ranked by 30-day volatility, with warning badges shown."
		}
		return "All markets clearing the activity floors ranked by raw % move, with warning badges for thin or one-hub moves."
	default:
		if mode == "volatile" {
			return "Trusted two-sided markets ranked by Volatility (30d). All figures are precomputed from regional sweeps and trade history."
		}
		if period == 1 {
			return "Confirmed 1-day moves ranked by Move (σ), the volatility-adjusted price move. Requires a real buy book and expanding volume."
		}
		return "Confirmed trends ranked by Move (σ), how many normal volatility swings the price moved. Requires a real buy book, expanding volume, and VWAP trend agreement."
	}
}

func moverDisplayValue(mark, unconstrained float64) float64 {
	if mark > 0 {
		return mark
	}
	return unconstrained
}

func periodISKMove(mode string, period int, sortBy string, score, uMark, avgVol7d float64, chg1, chg7, chg30, swing30 sql.NullFloat64, iskMove7d float64) float64 {
	if sortBy == moversSortISKMove {
		return score
	}
	if mode == "volatile" {
		if swing30.Valid && swing30.Float64 > 0 && uMark > 0 && avgVol7d > 0 {
			return uMark * avgVol7d * (swing30.Float64 / 100.0)
		}
		return 0
	}
	var chg sql.NullFloat64
	switch period {
	case 1:
		chg = chg1
	case 30:
		chg = chg30
	default:
		return iskMove7d
	}
	if chg.Valid && chg.Float64 > -100 && uMark > 0 && avgVol7d > 0 {
		return math.Abs(uMark-uMark/(1.0+chg.Float64/100.0)) * avgVol7d
	}
	return 0
}

func iskMoveColumnHeader(mode string, period int) string {
	if mode == "volatile" {
		return "ISK swing/day"
	}
	return "ISK move (" + strconv.Itoa(period) + "d)"
}

func marketHubRegionIDs() []int64 {
	ids := make([]int64, len(marketRegions))
	for i, r := range marketRegions {
		ids[i] = r.ID
	}
	return ids
}

func defaultMoversMinISK(regionID int64) int64 {
	return markethistory.DefaultMinISK(regionID)
}

func normalizeMoversSort(s string) string {
	switch s {
	case moversSortISKMove, moversSortRawPct:
		return s
	default:
		return moversSortConfirmed
	}
}

func moversSortLabel(s string) string {
	for _, c := range moversSortChoices {
		if c.Value == s {
			return c.Label
		}
	}
	return moversSortChoices[0].Label
}

func resolveMoversMinISK(raw string, regionID int64) (int64, string) {
	if raw == "" || raw == "auto" {
		return defaultMoversMinISK(regionID), "auto"
	}
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n >= 0 {
		return n, strconv.FormatInt(n, 10)
	}
	return defaultMoversMinISK(regionID), "auto"
}

func formatTradesPerDay(v float64) string {
	if v <= 0 {
		return "0"
	}
	if v < 10 {
		return strconv.FormatFloat(v, 'f', 1, 64)
	}
	return esi.FormatInt(int64(math.Round(v)))
}

func hubConfirmBadge(confirmedHubs int64) (label, title string) {
	if confirmedHubs <= 0 {
		return "", ""
	}
	if confirmedHubs == 1 {
		return "+1 hub", "Confirmed in 1 other trade hub"
	}
	n := strconv.FormatInt(confirmedHubs, 10)
	return "+" + n + " hubs", "Confirmed in " + n + " other trade hubs"
}

// marketTrendRow is one ranked type, display-ready: the engine's value
// (Mark), its moves and 30-day line, the hub's best orders, and the
// traded figures from market history.
type marketTrendRow struct {
	TypeID           int64
	Name             string
	Value            string // esi.FormatISK of Mark
	ValueShort       string // compact figure for the table (4.82M)
	UnconstrainedVal string // esi.FormatISK of MarkUnconstrained when diverging >2% from Mark
	BookPrice        string // esi.FormatISK of BookPrice (credibility-weighted spot price)
	SparkSort        string // period-matched change text for sparkline column sort
	BestSell         string // the hub's best sell order
	BestBuy          string // the hub's best buy order
	SellShort        string // compact best sell
	BuyShort         string // compact best buy
	// Line is the value's stored 30-day line for the trend column; Spark
	// the value's hover card, live only where cards drop the column.
	Line           template.HTML
	Spark          template.HTML
	Orders         string
	TradedDay      string
	ISKTradedDay   string
	TradesDay      string
	ISKMoveDay     string
	MoveSigma      string // period z-score in sigma units (e.g. "2.16σ")
	MoveSigmaSort  string // numeric sort value for Move (σ)
	VolRatio       string // 7d avg units / 30d avg units (e.g. "1.8x")
	VolRatioSort   string // numeric sort value for Vol vs 30d
	ValueBand      string // 2-sigma VWAP band percent (e.g. "8.1%")
	SpreadPct      string
	HoldDays       int64
	Vol7d          string
	Vol30d         string
	Chg1           trendFigure // value against its daily close 1 day back
	Chg7           trendFigure // value against its daily close 7 days back
	MATrend        trendFigure // the 7-day moving average of the price paid against the 30-day one
	MA7, MA30      string      // the two moving averages, ISK ("" with none)
	TrueValue      string      // the stored contract-evidence estimate, ISK ("" with none: no estimate, never zero)
	TrueValueShort string      // TrueValue in compact form
	Signal         string      // momentum against the value anchor (markethistory.ReadValueTrend): Supported, Stretched, Pullback, Discount, Rebound, Falling, Range
	VsValue        trendFigure // the estimated value against VWAP (7d)
	Chg30          trendFigure // value against its daily close 30 days back
	Volatility     string      // the value's daily swing over 30 days
	FlowAlpha      float64
	FlowBadge      string
	Confidence     string
	ConfirmedHubs  int64
	HubBadge       string
	HubTitle       string
	LowTrades      bool
	SpreadWidened  bool
	SingleHub      bool

	Rank     int
	IconURL  string
	Href     string // this item in the inspector, the view's filters kept
	On       bool
	SwingPct string // the daily swing against the view's widest, 0 to 100
	swing    float64
}

// marketTrendChoice is one mode, period, kind, or select option.
type marketTrendChoice struct {
	Value, Label, Href string
	Active             bool
}

type marketTrendsView struct {
	ActiveFilters []module.NavLink
	RegionID      int64
	RegionName    string
	Picker        module.RegionPicker
	Mode          string // rising | falling | volatile | changes
	Sort          string // confirmed | isk_move | raw_pct
	SortLabel     string
	RankSummary   string
	Sorts         []marketTrendChoice
	Period        int // 1, 7 or 30
	MinISK        int64
	MinISKLabel   string
	MinISKParam   string
	MinISKChoices []marketTrendChoice
	MinTrades     int64
	Signal        string
	Signals       []marketTrendChoice
	MultiHub      bool
	HideBuyDump   bool
	ISKMoveHeader string
	SparkHeader   string
	RawMode       bool
	Modes         []marketTrendChoice
	Periods       []marketTrendChoice
	HasData       bool // the region's stat pack carries trend figures
	Age           string
	Rows          []marketTrendRow
	// The change feed (mode "changes", schema 106) and its kind filter.
	Changes        []marketChangeRow
	Kind           string
	Kinds          []marketTrendChoice
	ChangesPerPage int
	ChangesPager   *pageNav

	// The framework console: the ranked items are its main pane and
	// ?type= opens one in the inspector (depth 2).
	ListHref  string
	ModeLabel string
	RankCol   string // column highlighted as the active ranking basis
	Depth     int
	Insp      *marketTrendRow
}

func (app *Application) handleMarketTrends(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.publicPage(ctx) // public: stored market data only
	data.MarketTrends = app.buildMarketTrendsView(ctx, r.URL.Query()).withSelection(r.URL.Query().Get("type"))
	app.render(ctx, w, http.StatusOK, "market_trends.html", data)
}

// handleMarketTrendsChangesFragment re-renders one page of the change
// feed (trends-changes) from stored rows: the feed's pager swaps it in
// place without reloading the page.
func (app *Application) handleMarketTrendsChangesFragment(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	q.Set("mode", "changes")
	app.renderFragment(w, "market_trends.html", "trends-changes", app.buildMarketTrendsView(r.Context(), q))
}

var marketTrendsCache = newViewCache[marketTrendsView](30*time.Second, 256)

func canonicalTrendsQuery(q map[string][]string) url.Values {
	out := url.Values{}
	for _, k := range []string{"region", "mode", "sort", "period", "minisk", "mintrades", "signal", "hubs", "flow", "kind", "page", "per"} {
		if v := q[k]; len(v) > 0 && v[0] != "" {
			out.Set(k, v[0])
		}
	}
	return out
}

// buildMarketTrendsView reads the pre-ranked movers table for the query,
// caching the shared anonymous view briefly with singleflight protection.
func (app *Application) buildMarketTrendsView(ctx context.Context, q map[string][]string) *marketTrendsView {
	canon := canonicalTrendsQuery(q)
	key := fmt.Sprintf("%p:%s", app, canon.Encode())
	return marketTrendsCache.getOrBuild(key, func() (*marketTrendsView, bool) {
		view := app.buildMarketTrendsViewFresh(ctx, canon)
		return view, view.HasData || len(view.Changes) > 0
	})
}

func (app *Application) buildMarketTrendsViewFresh(ctx context.Context, q map[string][]string) *marketTrendsView {
	get := func(k string) string {
		if v := q[k]; len(v) > 0 {
			return v[0]
		}
		return ""
	}
	view := &marketTrendsView{
		RegionID:  defaultMarketRegion,
		Mode:      "rising",
		Sort:      normalizeMoversSort(get("sort")),
		Period:    7,
		MinTrades: defaultMoversMinTrades,
	}
	if id, err := strconv.ParseInt(get("region"), 10, 64); err == nil {
		if _, ok := marketStaticRegionName(id); ok {
			view.RegionID = id
		}
	}
	view.RegionName, _ = marketStaticRegionName(view.RegionID)
	switch get("mode") {
	case "rising", "falling", "volatile", "changes":
		view.Mode = get("mode")
	}
	switch get("period") {
	case "1":
		view.Period = 1
	case "30":
		view.Period = 30
	}

	view.MinISK, view.MinISKParam = resolveMoversMinISK(get("minisk"), view.RegionID)
	if v, err := strconv.ParseInt(get("mintrades"), 10, 64); err == nil && v >= 0 {
		view.MinTrades = v
	}
	allowedSignals := moversSignalChoicesFor(view.Mode, view.Sort, view.Period)
	view.Signal = normalizeMoversSignal(get("signal"), allowedSignals)
	view.MultiHub = get("hubs") == "multi"
	view.HideBuyDump = get("flow") == "clean"
	view.ISKMoveHeader = iskMoveColumnHeader(view.Mode, view.Period)
	if view.Mode != "volatile" && view.Period != 30 {
		view.SparkHeader = "7d trend"
	} else {
		view.SparkHeader = "30d trend"
	}
	view.RawMode = view.Sort == moversSortRawPct
	view.SortLabel = moversSortLabel(view.Sort)
	view.RankSummary = moversRankSummary(view.Mode, view.Sort, view.Period)

	// The activity floors apply in every sort, raw % included.
	if view.MinISK == 0 {
		view.MinISKLabel = "0 ISK"
	} else {
		view.MinISKLabel = iskCompact(float64(view.MinISK)) + " ISK"
	}

	view.Picker = module.RegionPicker{Picks: app.regionPicks(ctx, marketHubRegionIDs(), view.RegionID, module.RegionQueryHref("/market/trends/", q, "region"))}
	for _, s := range moversSortChoices {
		view.Sorts = append(view.Sorts, marketTrendChoice{Value: s.Value, Label: s.Label, Active: s.Value == view.Sort})
	}
	for _, c := range allowedSignals {
		view.Signals = append(view.Signals, marketTrendChoice{Value: c.Value, Label: c.Label, Active: c.Value == view.Signal})
	}
	matchedISK := false
	for _, c := range moversISKChoices {
		active := c.Value == view.MinISKParam
		if active {
			matchedISK = true
		}
		view.MinISKChoices = append(view.MinISKChoices, marketTrendChoice{Value: c.Value, Label: c.Label, Active: active})
	}
	if !matchedISK {
		view.MinISKChoices = append(view.MinISKChoices, marketTrendChoice{
			Value:  view.MinISKParam,
			Label:  iskCompact(float64(view.MinISK)) + " ISK",
			Active: true,
		})
	}

	addFilter := func(key, label string) {
		view.ActiveFilters = append(view.ActiveFilters, module.FilterResetLink("/market/trends/", q, key, label))
	}
	if view.MinISKParam != "auto" {
		addFilter("minisk", "≥ "+view.MinISKLabel+"/day")
	}
	if view.MinTrades != defaultMoversMinTrades {
		addFilter("mintrades", "Trades/day ≥ "+strconv.FormatInt(view.MinTrades, 10))
	}
	if view.Mode != "changes" {
		if view.Signal != "" {
			addFilter("signal", "Signal: "+view.Signal)
		}
		if view.MultiHub {
			addFilter("hubs", "Multi-hub only")
		}
		if view.HideBuyDump {
			addFilter("flow", "Buy-dump hidden")
		}
	}

	href := func(mode string, period int) string {
		s := "/market/trends/?region=" + strconv.FormatInt(view.RegionID, 10) +
			"&mode=" + mode +
			"&sort=" + view.Sort +
			"&period=" + strconv.Itoa(period) +
			"&minisk=" + view.MinISKParam +
			"&mintrades=" + strconv.FormatInt(view.MinTrades, 10)
		if view.Signal != "" {
			s += "&signal=" + view.Signal
		}
		if view.MultiHub {
			s += "&hubs=multi"
		}
		if view.HideBuyDump {
			s += "&flow=clean"
		}
		return s
	}
	for _, m := range []struct{ key, label string }{
		{"rising", "Rising"},
		{"falling", "Falling"},
		{"volatile", "Most volatile"},
		{"changes", "What changed"},
	} {
		view.Modes = append(view.Modes, marketTrendChoice{Value: m.key, Label: m.label, Href: href(m.key, view.Period), Active: m.key == view.Mode})
		if m.key == view.Mode {
			view.ModeLabel = m.label
		}
	}
	view.ListHref = href(view.Mode, view.Period)

	switch view.Sort {
	case moversSortConfirmed:
		if view.Mode == "volatile" {
			view.RankCol = "swing"
		} else {
			view.RankCol = "sigma"
		}
	case moversSortISKMove:
		view.RankCol = "iskmove"
	default:
		view.RankCol = "swing"
		if view.Mode == "rising" || view.Mode == "falling" {
			view.RankCol = "chg" + strconv.Itoa(view.Period)
		}
	}

	for _, p := range []struct {
		days  int
		label string
	}{{1, "1 day"}, {7, "7 days"}, {30, "30 days"}} {
		view.Periods = append(view.Periods, marketTrendChoice{Value: strconv.Itoa(p.days), Label: p.label, Href: href(view.Mode, p.days), Active: p.days == view.Period})
	}

	if view.Mode == "changes" {
		for _, k := range marketChangeKinds {
			if get("kind") == k.key {
				view.Kind = k.key
			}
		}
		for _, k := range marketChangeKinds {
			h := href("changes", view.Period)
			if k.key != "" {
				h += "&kind=" + k.key
			}
			view.Kinds = append(view.Kinds, marketTrendChoice{Value: k.key, Label: k.label, Href: h, Active: k.key == view.Kind})
		}
		view.HasData = true
		page, _ := strconv.Atoi(get("page"))
		if page < 1 {
			page = 1
		}
		changes, total := app.marketChangesForRegionFiltered(ctx, view.RegionID, view.Kind, view.Period, page, float64(view.MinISK), float64(view.MinTrades))
		view.Changes, view.ChangesPerPage = changes, marketChangesPerPage
		pageHref := func(p int) string {
			h := href("changes", view.Period)
			if view.Kind != "" {
				h += "&kind=" + view.Kind
			}
			if pp := pageParam(p); pp != "" {
				h += "&page=" + pp
			}
			return h
		}
		// Paging swaps only the feed (trends-changes) from its fragment
		// endpoint; with JS off the links load the page.
		view.ChangesPager = buildPageNav(page, (total+marketChangesPerPage-1)/marketChangesPerPage, total, "tr-changes", pageHref).
			WithFragments(func(p int) string {
				return strings.Replace(pageHref(p), "/market/trends/?", "/market/trends/changes-fragment?", 1)
			})
		return view
	}

	stamp, err := app.queries.GetMarketTrendStamp(ctx, view.RegionID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			logging.Errorf("market trends: stamp for region %d: %v", view.RegionID, err)
		}
		return view
	}
	view.HasData = true
	view.Age = ageText(time.Now(), stamp)

	queryPeriod := int32(view.Period)
	if view.Mode == "volatile" {
		queryPeriod = 0
	}
	rows, err := app.queries.ListRankedMarketMovers(ctx, db.ListRankedMarketMoversParams{
		RegionID:     view.RegionID,
		SortBy:       view.Sort,
		Mode:         view.Mode,
		Period:       queryPeriod,
		MinIsk:       float64(view.MinISK),
		MinTrades:    float64(view.MinTrades),
		SignalFilter: view.Signal,
		MultiHubOnly: view.MultiHub,
		HideBuyDump:  view.HideBuyDump,
		RowCap:       marketTrendsRowCap,
	})
	if err != nil {
		logging.Errorf("market trends: list for region %d: %v", view.RegionID, err)
		return view
	}
	categories := map[int64]int64{}
	if len(rows) > 0 {
		ids := make([]int64, 0, len(rows))
		for _, r := range rows {
			ids = append(ids, r.TypeID)
		}
		if catRows, err := app.queries.ListSDETypeCategories(ctx, ids); err == nil {
			for _, c := range catRows {
				categories[c.TypeID] = c.CategoryID
			}
		}
	}
	sparkOn := app.sparksOn(ctx, app.userID(ctx))
	var widest float64
	for i, r := range rows {
		hubBadge, hubTitle := hubConfirmBadge(r.ConfirmedHubs)
		var flowBadge string
		if r.FlowAlpha < 0.25 {
			flowBadge = "Buy-dump heavy"
		}
		displayVal := moverDisplayValue(r.Value, r.MarkUnconstrained)
		uMark := r.MarkUnconstrained
		if uMark <= 0 {
			uMark = r.Value
		}
		var unconVal string
		if r.MarkUnconstrained > 0 && r.Value > 0 && math.Abs(r.MarkUnconstrained-r.Value)/r.Value > 0.02 {
			unconVal = esi.FormatISK(r.MarkUnconstrained)
		}
		iskMove := periodISKMove(view.Mode, view.Period, view.Sort, r.Score, uMark, r.AvgVol7d, r.Chg1d, r.Chg7d, r.Chg30d, r.Swing30d, r.IskMove7d)
		moveSigma := periodMoveSigma(view.Mode, view.Period, view.Sort, r.Score, r.Chg1d, r.Chg7d, r.Chg30d, r.Swing30d)
		var moveSigmaText, moveSigmaSort string
		if moveSigma > 0 {
			moveSigmaText = strconv.FormatFloat(moveSigma, 'f', 2, 64) + "σ"
			moveSigmaSort = strconv.FormatFloat(moveSigma, 'f', 4, 64)
		}
		var volRatioText, volRatioSort string
		if r.AvgVol7d > 0 && r.AvgVol30d > 0 {
			ratio := r.AvgVol7d / r.AvgVol30d
			volRatioText = strconv.FormatFloat(ratio, 'f', 2, 64) + "x"
			volRatioSort = strconv.FormatFloat(ratio, 'f', 4, 64)
		}
		var valueBandText string
		if r.ValueBand.Valid && r.ValueBand.Float64 > 0 {
			valueBandText = strconv.FormatFloat(r.ValueBand.Float64, 'f', 1, 64) + "%"
		}
		row := marketTrendRow{
			Rank:             i + 1,
			IconURL:          contracts.TypeCategoryIconURL(r.TypeID, categories[r.TypeID], 32),
			Href:             view.ListHref + "&type=" + strconv.FormatInt(r.TypeID, 10),
			TypeID:           r.TypeID,
			Name:             app.typeNameOrID(ctx, r.TypeID),
			Value:            esi.FormatISK(displayVal),
			ValueShort:       iskCompact(displayVal),
			UnconstrainedVal: unconVal,
			FlowAlpha:        r.FlowAlpha,
			FlowBadge:        flowBadge,
			Confidence:       r.Confidence,
			Orders:           esi.FormatInt(r.SellOrders),
			TradedDay:        esi.FormatInt(int64(math.Round(r.AvgDailyVolume30d))),
			ISKTradedDay:     iskCompact(r.IskTraded7d),
			TradesDay:        formatTradesPerDay(r.AvgOrders7d),
			ISKMoveDay:       iskCompact(iskMove),
			MoveSigma:        moveSigmaText,
			MoveSigmaSort:    moveSigmaSort,
			VolRatio:         volRatioText,
			VolRatioSort:     volRatioSort,
			ValueBand:        valueBandText,
			HoldDays:         r.MoverHoldDays,
			Vol7d:            esi.FormatInt(int64(math.Round(r.AvgVol7d))),
			Vol30d:           esi.FormatInt(int64(math.Round(r.AvgVol30d))),
			Chg1:             newTrendFigure(r.Chg1d),
			Chg7:             newTrendFigure(r.Chg7d),
			MATrend:          newTrendFigure(r.MaTrendPct),
			Chg30:            newTrendFigure(r.Chg30d),
			ConfirmedHubs:    r.ConfirmedHubs,
			HubBadge:         hubBadge,
			HubTitle:         hubTitle,
			LowTrades:        r.AvgOrders7d < float64(defaultMoversMinTrades),
			SpreadWidened:    r.SpreadWidened,
			SingleHub:        r.ConfirmedHubs == 0,
		}
		if r.BestSell > 0 {
			row.BestSell, row.SellShort = esi.FormatISK(r.BestSell), iskCompact(r.BestSell)
		}
		if r.BestBuy > 0 {
			row.BestBuy, row.BuyShort = esi.FormatISK(r.BestBuy), iskCompact(r.BestBuy)
		}
		if r.SpreadPct.Valid {
			row.SpreadPct = strconv.FormatFloat(r.SpreadPct.Float64, 'f', 1, 64) + "%"
		}
		// The stored volume-weighted moving averages (schema 220) behind
		// MATrend, and the contract-evidence true value where one is
		// stored: blank means no estimate, never zero.
		if r.TradedAvg7d > 0 {
			row.MA7 = esi.FormatISK(r.TradedAvg7d)
		}
		if r.TradedAvg30d > 0 {
			row.MA30 = esi.FormatISK(r.TradedAvg30d)
		}
		row.Signal = r.Signal
		row.VsValue = newTrendFigure(r.VsValuePct)
		if r.BookPrice > 0 {
			row.BookPrice = esi.FormatISK(r.BookPrice)
		}
		if r.TrueValue.Valid && r.TrueValue.Float64 > 0 {
			row.TrueValue, row.TrueValueShort = esi.FormatISK(r.TrueValue.Float64), iskCompact(r.TrueValue.Float64)
		}
		// Period-matched sparkline (schema 214 + 243): 7-day line for
		// 1d/7d views (falling back to 30-day before backfill), 30-day
		// line for 30d and volatile views.
		sparkPts := r.Spark30d
		sparkDir := row.Chg30.Dir
		row.SparkSort = row.Chg30.Text
		if view.Mode != "volatile" && view.Period != 30 {
			if r.Spark7d != "" {
				sparkPts = r.Spark7d
			}
			if view.Period == 1 {
				sparkDir, row.SparkSort = row.Chg1.Dir, row.Chg1.Text
			} else {
				sparkDir, row.SparkSort = row.Chg7.Dir, row.Chg7.Text
			}
		}
		if sparkPts != "" {
			row.Line = template.HTML(`<svg class="tr-line ` + sparkDir + `" viewBox="0 0 100 28" preserveAspectRatio="none" aria-hidden="true"><polyline points="` + template.HTMLEscapeString(sparkPts) + `"/></svg>`)
		}
		if sparkOn {
			if view.Mode != "volatile" && view.Period != 30 && r.Spark7d != "" {
				row.Spark = storedSparkCardPeriod(r.Spark7d, r.Low7d, r.High7d, r.Mean7d, view.RegionName, 7)
			} else if r.Spark30d != "" {
				row.Spark = storedSparkCardPeriod(r.Spark30d, r.Low30d, r.High30d, r.Mean30d, view.RegionName, 30)
			}
		}
		if r.Swing30d.Valid {
			row.Volatility = strconv.FormatFloat(r.Swing30d.Float64, 'f', 1, 64) + "%"
			row.swing = r.Swing30d.Float64
			widest = max(widest, row.swing)
		}
		view.Rows = append(view.Rows, row)
	}
	for i := range view.Rows {
		pct := 0.0
		if widest > 0 {
			pct = math.Round(view.Rows[i].swing * 100 / widest)
		}
		view.Rows[i].SwingPct = strconv.FormatFloat(pct, 'f', 0, 64)
	}
	return view
}

// withSelection returns a copy of the view with one ranked item open in
// the inspector.
func (v *marketTrendsView) withSelection(typeParam string) *marketTrendsView {
	out := *v
	out.Depth = 1
	id, err := strconv.ParseInt(typeParam, 10, 64)
	if err != nil || id <= 0 || len(v.Rows) == 0 {
		return &out
	}
	out.Rows = slices.Clone(v.Rows)
	for i := range out.Rows {
		if out.Rows[i].TypeID == id {
			out.Rows[i].On = true
			out.Insp = &out.Rows[i]
			out.Depth = 2
		}
	}
	return &out
}
