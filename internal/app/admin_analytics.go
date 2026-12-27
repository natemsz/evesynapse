package app

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/swarm"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// The Admin page's Analytics section: first-party numbers only,
// read from the recorder's stored aggregates (stats_recorder.go)
// and from the tables that own each fact. The page is read-only:
// nothing here restarts, deploys, configures, or touches the
// host. Every read is bounded, and the section prints its own
// cost in its footer (queries run, milliseconds taken).
// ---------------------------------------------------------------------------

type analyticsRangeDef struct {
	Key    string
	Label  string
	Word   string // as in headings: "24h", "7 days", "30 days"
	Window time.Duration
	Step   int64 // traffic/host bucket seconds
	Hourly bool  // read the hourly rollups instead of per-minute rows
}

var analyticsRanges = []analyticsRangeDef{
	{Key: "24h", Label: "Last 24 hours", Word: "24h", Window: 24 * time.Hour, Step: 3600},
	{Key: "7d", Label: "7 days", Word: "7 days", Window: 7 * 24 * time.Hour, Step: 6 * 3600},
	{Key: "30d", Label: "30 days", Word: "30 days", Window: 30 * 24 * time.Hour, Step: 86400, Hourly: true},
}

func analyticsRangeFor(key string) analyticsRangeDef {
	for _, r := range analyticsRanges {
		if r.Key == key {
			return r
		}
	}
	return analyticsRanges[0]
}

type analyticsRangeLink struct {
	Key, Label string
	Active     bool
}

type analyticsKPI struct {
	Label string
	Value string
	Sub   template.HTML
}

type analyticsLegendItem struct {
	Class string // CSS swatch class
	Label string
}

type analyticsBar struct {
	Name  string
	Mono  bool
	Pct   float64 // bar width, 0..100
	Value string
	Bar   template.HTML // prebuilt SVG meter; geometry, not a style attribute
}

type analyticsPhaseSeg struct {
	Name  string
	Class string
	Pct   float64
	Label string // "Public data 38s"
}

type analyticsFresh struct {
	Name  string
	Age   string
	Class string // an-ok, an-warn-t, an-bad-t
}

type analyticsView struct {
	Range string
	Word  string
	Links []analyticsRangeLink

	KPIs []analyticsKPI

	Legend      []analyticsLegendItem
	Mix         string
	TrafficNote string

	CycleChart   template.HTML
	PhaseSegs    []analyticsPhaseSeg
	PhaseBar     template.HTML // prebuilt SVG phase split; geometry, not a style attribute
	CycleSummary string
	CycleNote    string
	LanesChart   template.HTML
	LanesSummary string

	// Memory is the measured breakdown of the Go heap against its
	// limit (admin_memory.go); nil until the first measure.
	Memory *memoryView

	GrowthChart template.HTML
	GrowthNote  string

	TopBars []analyticsBar
	TopNote string

	ActivityBars []analyticsBar

	Fresh      []analyticsFresh
	FreshNote  string
	SwarmPeers []analyticsBar
	SwarmNote  string

	InvBars []analyticsBar
	InvNote string

	Cost string
}

// analyticsTotals carries the account figures handleAdmin
// already loaded, so the section does not query them twice.
type analyticsTotals struct {
	Accounts, Characters, Parked, SeenToday int64
	OK                                      bool
}

// analyticsBuild is one page build: it counts its own queries
// so the footer can print the section's cost.
type analyticsBuild struct {
	app     *Application
	ctx     context.Context
	queries int
	started time.Time
	rng     analyticsRangeDef
	from    time.Time
	to      time.Time
	now     time.Time
	totals  analyticsTotals

	esiData    esiWindowData
	swarmBytes int64
	invCache   []db.StatsInventoryLatestRow
	invLoaded  bool
}

// newAnalyticsBuild opens one page build over the stored
// aggregates: the range, its aligned window, and the query
// counter the section footer prints. Shared by the Analytics
// section and the ESI Details tab.
func (app *Application) newAnalyticsBuild(ctx context.Context, rangeKey string, totals analyticsTotals) *analyticsBuild {
	b := &analyticsBuild{app: app, ctx: ctx, started: time.Now(), totals: totals}
	b.rng = analyticsRangeFor(rangeKey)
	b.now = time.Now().UTC()
	b.to = b.now.Truncate(time.Minute).Add(time.Minute)
	// Align the window start to the bucket step: the SQL buckets
	// by epoch multiples of the step, and the chart indexing
	// below assumes the first bucket starts at from.
	fromUnix := b.to.Add(-b.rng.Window).Unix()
	b.from = time.Unix(fromUnix-fromUnix%b.rng.Step, 0).UTC()
	return b
}

// bars is how many step-wide bars cover the window. The last one is
// still filling.
func (b *analyticsBuild) bars() int {
	step := time.Duration(b.rng.Step) * time.Second
	return int((b.to.Sub(b.from) + step - 1) / step)
}

// finishBars prebuilds the SVG meter for every bar row and the
// phase split for the cycle section: bar widths are SVG geometry,
// never an inline style (the CSP allows none).
func (v *analyticsView) finishBars() {
	for _, bars := range [][]analyticsBar{v.TopBars, v.ActivityBars, v.SwarmPeers, v.InvBars} {
		for i := range bars {
			bars[i].Bar = barSVG(bars[i].Pct)
		}
	}
	v.PhaseBar = phaseBarSVG(v.PhaseSegs)
}

func pctText(part, total int64) string {
	if total == 0 {
		return "0%"
	}
	p := float64(part) * 100 / float64(total)
	s := strconv.FormatFloat(p, 'f', 1, 64)
	return strings.TrimSuffix(s, ".0") + "%"
}

// sharePct is part of whole in percent, 0 without a whole.
func sharePct[N int | int64](part, whole N) float64 {
	if whole <= 0 {
		return 0
	}
	return float64(part) * 100 / float64(whole)
}

func msText(ms float64) string {
	if ms < 1000 {
		return fmt.Sprintf("%d ms", int64(ms+0.5))
	}
	return fmt.Sprintf("%.1f s", ms/1000)
}

func humanBytes(n int64) string {
	const unit = 1000
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for x := n / unit; x >= unit; x /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "kMGTPE"[exp])
}

// --- Traffic ---------------------------------------------------------------

type trafficData struct {
	total   int64
	byClass map[int16]int64
	series  [][]int64 // [class index][bucket]
	buckets int
}

var trafficClasses = []int16{2, 3, 4, 5}

func (b *analyticsBuild) traffic() trafficData {
	out := trafficData{byClass: map[int16]int64{}}
	type row struct {
		Bucket      time.Time
		StatusClass int16
		Requests    int64
	}
	var rows []row
	b.queries++
	if b.rng.Hourly {
		rs, err := b.app.queries.StatsTrafficHours(b.ctx, db.StatsTrafficHoursParams{FromTs: b.from, ToTs: b.to, StepSeconds: float64(b.rng.Step)})
		if err == nil {
			for _, r := range rs {
				rows = append(rows, row{r.Bucket, r.StatusClass, r.Requests})
			}
		} else {
			logging.Errorf("admin analytics: traffic: %v", err)
		}
	} else {
		rs, err := b.app.queries.StatsTrafficMinutes(b.ctx, db.StatsTrafficMinutesParams{FromTs: b.from, ToTs: b.to, StepSeconds: float64(b.rng.Step)})
		if err == nil {
			for _, r := range rs {
				rows = append(rows, row{r.Bucket, r.StatusClass, r.Requests})
			}
		} else {
			logging.Errorf("admin analytics: traffic: %v", err)
		}
	}
	out.buckets = b.bars()
	out.series = make([][]int64, len(trafficClasses))
	for i := range out.series {
		out.series[i] = make([]int64, out.buckets)
	}
	classIdx := map[int16]int{2: 0, 3: 1, 4: 2, 5: 3}
	for _, r := range rows {
		out.total += r.Requests
		out.byClass[r.StatusClass] += r.Requests
		ci, ok := classIdx[r.StatusClass]
		if !ok {
			continue
		}
		idx := int(r.Bucket.Sub(b.from).Seconds()) / int(b.rng.Step)
		if idx < 0 || idx >= out.buckets {
			continue
		}
		out.series[ci][idx] += r.Requests
	}
	return out
}

// --- Cycles ------------------------------------------------------------------

type cycleSummaryData struct {
	count  int64
	avgMs  float64
	p95Ms  float64
	hasP95 bool
}

func (b *analyticsBuild) cycleSummary() cycleSummaryData {
	b.queries++
	if b.rng.Hourly {
		row, err := b.app.queries.StatsCycleSummaryHours(b.ctx, db.StatsCycleSummaryHoursParams{FromTs: b.from, ToTs: b.to})
		if err != nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				logging.Errorf("admin analytics: cycle summary: %v", err)
			}
			return cycleSummaryData{}
		}
		return cycleSummaryData{count: row.Cycles, avgMs: floatOf(row.AvgMs)}
	}
	row, err := b.app.queries.StatsCycleSummary(b.ctx, db.StatsCycleSummaryParams{FromTs: b.from, ToTs: b.to})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("admin analytics: cycle summary: %v", err)
		}
		return cycleSummaryData{}
	}
	out := cycleSummaryData{count: row.Cycles, avgMs: row.AvgMs}
	if f := floatOf(row.P95Ms); f > 0 {
		out.p95Ms, out.hasP95 = f, f > 0
	}
	return out
}

func (b *analyticsBuild) cycleSection(v *analyticsView, sum cycleSummaryData) {
	v.LanesSummary = b.app.workerLanesSummary()
	if sum.count == 0 {
		v.CycleNote = "No worker cycles recorded in this window yet."
		return
	}
	step := b.rng.Step
	if b.rng.Key == "7d" {
		step = 7200
	}
	var mainVals, charVals, marketVals, contractVals, laneVals, laneMaxVals []float64
	var times []time.Time
	var peakLanes int32
	b.queries++
	if b.rng.Hourly {
		if rs, err := b.app.queries.StatsCycleSeriesHours(b.ctx, db.StatsCycleSeriesHoursParams{FromTs: b.from, ToTs: b.to}); err == nil {
			for _, r := range rs {
				mainVals = append(mainVals, r.AvgMs/1000)
				charVals = append(charVals, r.CharsAvgMs/1000)
				marketVals = append(marketVals, r.MarketAvgMs/1000)
				contractVals = append(contractVals, r.ContractsAvgMs/1000)
				laneVals = append(laneVals, r.CharLanesAvg)
				laneMaxVals = append(laneMaxVals, float64(r.CharLanesMax))
				if r.CharLanesMax > peakLanes {
					peakLanes = r.CharLanesMax
				}
				times = append(times, r.Bucket)
			}
		} else {
			logging.Errorf("admin analytics: cycle series: %v", err)
		}
	} else {
		if rs, err := b.app.queries.StatsCycleSeries(b.ctx, db.StatsCycleSeriesParams{FromTs: b.from, ToTs: b.to, StepSeconds: float64(step)}); err == nil {
			for _, r := range rs {
				mainVals = append(mainVals, r.AvgMs/1000)
				charVals = append(charVals, r.CharsAvgMs/1000)
				marketVals = append(marketVals, r.MarketAvgMs/1000)
				contractVals = append(contractVals, r.ContractsAvgMs/1000)
				laneVals = append(laneVals, r.CharLanesAvg)
				laneMaxVals = append(laneMaxVals, float64(r.CharLanesMax))
				if r.CharLanesMax > peakLanes {
					peakLanes = r.CharLanesMax
				}
				times = append(times, r.Bucket)
			}
		} else {
			logging.Errorf("admin analytics: cycle series: %v", err)
		}
	}

	// Per-bucket phase breakdown for mouseover tooltips on the cycle chart.
	phasesByBucket := map[int64][][3]string{}
	b.queries++
	addPhaseRow := func(bucket time.Time, phase string, avgMs float64) {
		if avgMs < 10 {
			return
		}
		k := bucket.UTC().Unix()
		if len(phasesByBucket[k]) >= 5 {
			return
		}
		d := time.Duration(avgMs) * time.Millisecond
		phasesByBucket[k] = append(phasesByBucket[k], [3]string{"phase: " + phase, shortDuration(d), phaseTipSwatch(phase)})
	}
	if b.rng.Hourly {
		if rs, err := b.app.queries.StatsCyclePhasesSeriesHours(b.ctx, db.StatsCyclePhasesSeriesHoursParams{FromTs: b.from, ToTs: b.to}); err == nil {
			for _, r := range rs {
				addPhaseRow(r.Bucket, r.Phase, r.AvgMs)
			}
		} else {
			logging.Errorf("admin analytics: cycle phase series: %v", err)
		}
	} else {
		if rs, err := b.app.queries.StatsCyclePhasesSeries(b.ctx, db.StatsCyclePhasesSeriesParams{FromTs: b.from, ToTs: b.to, StepSeconds: float64(step)}); err == nil {
			for _, r := range rs {
				addPhaseRow(r.Bucket, r.Phase, r.AvgMs)
			}
		} else {
			logging.Errorf("admin analytics: cycle phase series: %v", err)
		}
	}

	if len(mainVals) > 0 {
		maxVal := 72.0 // seconds; leaves headroom over the cadence line
		for i := range mainVals {
			for _, val := range []float64{mainVals[i], charVals[i], marketVals[i], contractVals[i]} {
				if val*1.15 > maxVal {
					maxVal = val * 1.15
				}
			}
		}
		dates := make([]string, len(times))
		buckets := make([]string, len(times))
		extraTips := make([][][3]string, len(times))
		for i, ts := range times {
			dates[i] = humanize.Moment(ts)
			buckets[i] = ts.UTC().Format(time.RFC3339)
			extraTips[i] = phasesByBucket[ts.UTC().Unix()]
		}
		xTicks := adminTimeTicks(times[0], times[len(times)/2], times[len(times)-1], b.rng.Hourly)
		ref := 60.0
		secFmt := func(s float64) string { return fmt.Sprintf("%.1fs", s) }
		v.CycleChart = multiAreaChartSVGWithTips(
			[]adminChartSeries{
				{Label: "Main", LineClass: "an-line-main", SwatchClass: "an-sw-main", Values: mainVals, Format: secFmt, Fill: true},
				{Label: "Characters", LineClass: "an-line-characters", SwatchClass: "an-sw-characters", Values: charVals, Format: secFmt},
				{Label: "Market", LineClass: "an-line-market", SwatchClass: "an-sw-market", Values: marketVals, Format: secFmt},
				{Label: "Contracts", LineClass: "an-line-contracts", SwatchClass: "an-sw-contracts", Values: contractVals, Format: secFmt},
			},
			maxVal, 1180, 185, &ref, "60s cadence",
			func(s float64) string { return fmt.Sprintf("%.0fs", s) },
			buckets, dates, xTicks, "worker cycle duration (hover for phase breakdown) · "+b.rng.Word,
			extraTips,
		)

		// Characters lane history chart (avg and peak).
		baseLanes := b.app.workerLanes()
		laneMax := float64(baseLanes)
		hasLaneData := peakLanes > 0
		for i, lv := range laneVals {
			if lv > 0 {
				hasLaneData = true
			}
			if lv > laneMax {
				laneMax = lv
			}
			if i < len(laneMaxVals) && laneMaxVals[i] > laneMax {
				laneMax = laneMaxVals[i]
			}
		}
		if hasLaneData {
			if peakLanes > 0 {
				v.LanesSummary += fmt.Sprintf(" · peak %d in %s", peakLanes, b.rng.Word)
			}
			refLanes := float64(baseLanes)
			laneFmt := func(v float64) string { return fmt.Sprintf("%.1f lanes", v) }
			peakFmt := func(v float64) string { return fmt.Sprintf("%.0f lanes", v) }
			v.LanesChart = multiAreaChartSVG(
				[]adminChartSeries{
					{Label: "Characters lanes (avg)", LineClass: "an-line-characters", SwatchClass: "an-sw-characters", Values: laneVals, Format: laneFmt, Fill: true},
					{Label: "Characters lanes (peak)", LineClass: "an-line-main", SwatchClass: "an-sw-main", Values: laneMaxVals, Format: peakFmt},
				},
				laneMax*1.1, 1180, 130, &refLanes, fmt.Sprintf("fixed %d", baseLanes),
				func(v float64) string { return fmt.Sprintf("%.0f", v) },
				buckets, dates, xTicks, v.LanesSummary,
			)
		}
	}
	b.phases(v)
	summary := "avg " + shortDuration(time.Duration(sum.avgMs)*time.Millisecond)
	if sum.hasP95 {
		summary += " · p95 " + shortDuration(time.Duration(sum.p95Ms)*time.Millisecond)
	}
	v.CycleSummary = summary
}

// phaseTipSwatch maps a cycle phase name to a chart swatch class for
// the cycle duration hover tooltip.
func phaseTipSwatch(phase string) string {
	switch phase {
	case "ordering", "characters":
		return "an-sw-characters"
	case "contract appraisal":
		return "an-sw-contracts"
	case "guide and indices", "true values", "market data", "abyssal scoring":
		return "an-sw-market"
	default:
		return "an-sw-main"
	}
}

var phaseOrder = []struct {
	name  string
	class string
}{
	{"Public data", "an-ph-public"},
	{"Pilot warming", "an-ph-warming"},
	{"True values", "an-ph-truevalues"},
	{"Intel", "an-ph-intel"},
	{"Swarm", "an-ph-swarm"},
	{"Other", "an-ph-other"},
}

// analyticsPhaseGroup folds the worker clock's raw phase names
// into the six display groups (see the mapping note in the
// report): known core phases by exact name, the intel and swarm
// module phases by substring, everything else Other.
func analyticsPhaseGroup(phase string) string {
	switch {
	case phase == "true values":
		return "True values"
	case strings.Contains(phase, "swarm"):
		return "Swarm"
	case strings.Contains(phase, "intel"):
		return "Intel"
	}
	switch phase {
	case "characters", "names", "foresight":
		return "Pilot warming"
	case "market data", "abyssal scoring", "blueprint medians", "contract appraisal", "public records", "guide and indices", "places and sov":
		return "Public data"
	}
	return "Other"
}

func (b *analyticsBuild) phases(v *analyticsView) {
	type prow struct {
		Phase     string
		TookSumMs int64
		Samples   int64
	}
	var rows []prow
	b.queries++
	if b.rng.Hourly {
		if rs, err := b.app.queries.StatsCyclePhasesHours(b.ctx, db.StatsCyclePhasesHoursParams{FromTs: b.from, ToTs: b.to}); err == nil {
			for _, r := range rs {
				rows = append(rows, prow{r.Phase, r.TookSumMs, r.Samples})
			}
		} else {
			logging.Errorf("admin analytics: phases: %v", err)
		}
	} else {
		if rs, err := b.app.queries.StatsCyclePhasesWindow(b.ctx, db.StatsCyclePhasesWindowParams{FromTs: b.from, ToTs: b.to}); err == nil {
			for _, r := range rs {
				rows = append(rows, prow{r.Phase, r.TookSumMs, r.Samples})
			}
		} else {
			logging.Errorf("admin analytics: phases: %v", err)
		}
	}
	avg := map[string]float64{}
	var totalAvg float64
	for _, r := range rows {
		if r.Samples == 0 {
			continue
		}
		a := float64(r.TookSumMs) / float64(r.Samples)
		avg[analyticsPhaseGroup(r.Phase)] += a
		totalAvg += a
	}
	if totalAvg <= 0 {
		return
	}
	for _, g := range phaseOrder {
		a := avg[g.name]
		if a <= 0 {
			continue
		}
		v.PhaseSegs = append(v.PhaseSegs, analyticsPhaseSeg{
			Name: g.name, Class: g.class, Pct: a / totalAvg * 100,
			Label: fmt.Sprintf("%s %s", g.name, shortDuration(time.Duration(a)*time.Millisecond)),
		})
	}
}

// --- KPIs --------------------------------------------------------------------

// --- Host ----------------------------------------------------------------------

func uptimeText(since time.Time) string {
	if since.IsZero() {
		// No recorded start (a partially built Application):
		// time.Since the zero time saturates at the maximum
		// duration, which would print as a 292-year uptime.
		return "unknown"
	}
	d := time.Since(since)
	if days := int(d.Hours()) / 24; days > 0 {
		return fmt.Sprintf("%dd %dh", days, int(d.Hours())%24)
	}
	return shortDuration(d)
}

// --- ESI + Activity --------------------------------------------------------------

type esiWindowData struct {
	bars       []analyticsBar
	totalCalls int64
	families   int
}

func (b *analyticsBuild) esiWindow() esiWindowData {
	out := esiWindowData{}
	type erow struct {
		Family string
		Calls  int64
		Errors int64
	}
	var rows []erow
	b.queries++
	if b.rng.Hourly {
		if rs, err := b.app.queries.StatsESIWindowHours(b.ctx, db.StatsESIWindowHoursParams{FromTs: b.from, ToTs: b.to, Lim: 12}); err == nil {
			for _, r := range rs {
				rows = append(rows, erow{r.Family, r.Calls, r.Errors})
			}
		} else {
			logging.Errorf("admin analytics: esi window: %v", err)
		}
	} else {
		if rs, err := b.app.queries.StatsESIWindowMinutes(b.ctx, db.StatsESIWindowMinutesParams{FromTs: b.from, ToTs: b.to, Lim: 12}); err == nil {
			for _, r := range rs {
				rows = append(rows, erow{r.Family, r.Calls, r.Errors})
			}
		} else {
			logging.Errorf("admin analytics: esi window: %v", err)
		}
	}
	var most int64
	for _, r := range rows {
		out.totalCalls += r.Calls
		most = max(most, r.Calls)
	}
	out.families = len(rows)
	for _, r := range rows {
		val := esi.FormatInt(r.Calls)
		if r.Errors > 0 {
			val += " · " + esi.FormatInt(r.Errors) + " err"
		}
		name := r.Family
		if name != "" {
			name = strings.ToUpper(name[:1]) + name[1:]
		}
		out.bars = append(out.bars, analyticsBar{Name: name, Pct: sharePct(r.Calls, most), Value: val})
	}
	return out
}

// esiSection builds the per-family ESI bars and their note for
// the ESI Details tab (admin_esi.go), from the window esiWindow
// already read for this build.
func (b *analyticsBuild) esiSection() (bars []analyticsBar, note string) {
	bars = b.esiData.bars
	for i := range bars {
		bars[i].Bar = barSVG(bars[i].Pct)
	}
	if b.esiData.totalCalls > 0 {
		note = fmt.Sprintf("%s calls in total across %d families.", esi.FormatInt(b.esiData.totalCalls), b.esiData.families)
	} else {
		note = "No ESI calls recorded in this window yet."
	}
	return bars, note
}

// eventsWindow reads the recorder event kinds for the window.
func (b *analyticsBuild) eventsWindow() map[string]int64 {
	out := map[string]int64{}
	b.queries++
	if b.rng.Hourly {
		if rs, err := b.app.queries.StatsEventsWindowHours(b.ctx, db.StatsEventsWindowHoursParams{FromTs: b.from, ToTs: b.to}); err == nil {
			for _, r := range rs {
				out[r.Kind] = r.Count
			}
		} else {
			logging.Errorf("admin analytics: events: %v", err)
		}
	} else {
		if rs, err := b.app.queries.StatsEventsWindowMinutes(b.ctx, db.StatsEventsWindowMinutesParams{FromTs: b.from, ToTs: b.to}); err == nil {
			for _, r := range rs {
				out[r.Kind] = r.Count
			}
		} else {
			logging.Errorf("admin analytics: events: %v", err)
		}
	}
	return out
}

func (b *analyticsBuild) activitySection(v *analyticsView) {
	events := b.eventsWindow()
	b.swarmBytes = events["swarm_bytes"]

	b.queries++
	intelN, err := b.app.queries.CountIntelReportsWindow(b.ctx, db.CountIntelReportsWindowParams{FromTs: b.from, ToTs: b.to})
	if err != nil {
		logging.Errorf("admin analytics: intel count: %v", err)
	}
	b.queries++
	appraisalN, err := b.app.queries.CountAppraisalsWindow(b.ctx, db.CountAppraisalsWindowParams{FromTs: b.from, ToTs: b.to})
	if err != nil {
		logging.Errorf("admin analytics: appraisal count: %v", err)
	}
	b.queries++
	fitsN, err := b.app.queries.CountFitsSavedWindow(b.ctx, db.CountFitsSavedWindowParams{FromTs: b.from, ToTs: b.to})
	if err != nil {
		logging.Errorf("admin analytics: fits count: %v", err)
	}
	b.queries++
	linkedN, err := b.app.queries.CountCharactersLinkedWindow(b.ctx, db.CountCharactersLinkedWindowParams{FromTs: b.from, ToTs: b.to})
	if err != nil {
		logging.Errorf("admin analytics: linked count: %v", err)
	}

	acts := []struct {
		name string
		n    int64
	}{
		{"Contract searches", events[statsEventContractSearch]},
		{"Intel reports filed", intelN},
		{"Appraisals run", appraisalN},
		{"Sign-ins", events[statsEventSignIn]},
		{"Fits saved", fitsN},
		{"Characters linked", linkedN},
	}
	var most int64
	for _, a := range acts {
		most = max(most, a.n)
	}
	for _, a := range acts {
		v.ActivityBars = append(v.ActivityBars, analyticsBar{Name: a.name, Pct: sharePct(a.n, most), Value: esi.FormatInt(a.n)})
	}
}

// --- Growth ------------------------------------------------------------------------

// growth charts the accounts made in the page's window: by the hour over
// 24 hours, by the day over a longer one, from the hour or day the window
// opens in to the one in progress.
func (b *analyticsBuild) growth(v *analyticsView) {
	per, step := "day", 24*time.Hour
	if b.rng.Window <= step {
		per, step = "hour", time.Hour
	}
	values := make([]int64, b.rng.Window/step+1)
	dates := make([]string, len(values))
	last := b.now.Truncate(step)
	at := func(bar int) time.Time { return last.Add(time.Duration(bar-len(values)+1) * step) }

	b.queries++
	rows, err := b.app.queries.StatsSignupsSeries(b.ctx, db.StatsSignupsSeriesParams{StepSeconds: step.Seconds(), FromTs: at(0)})
	if err != nil {
		logging.Errorf("admin analytics: signups: %v", err)
		v.GrowthNote = "Could not load new accounts; check the server log."
		return
	}
	for _, r := range rows {
		if bar := int(r.Bucket.Sub(at(0)) / step); bar < len(values) {
			values[bar] = r.Signups
		}
	}
	mid := at(len(values) / 2)
	ticks, label := adminTimeTicks(at(0), mid, last, false), humanize.Moment
	if per == "day" {
		ticks = [3]string{at(0).Format("Jan 2"), mid.Format("Jan 2"), last.Format("Jan 2") + " UTC"}
		label = func(t time.Time) string { return t.Format("Mon Jan 2") + " UTC" }
	}
	for i := range dates {
		dates[i] = label(at(i))
	}
	v.GrowthChart = barsSVG(values, "an-s2", 520, 120, dates, ticks, "per "+per)
	note := fmt.Sprintf("New accounts per %s, last %s.", per, b.rng.Word)
	if len(rows) == 0 {
		note = fmt.Sprintf("No new accounts in the last %s.", b.rng.Word)
	}
	if b.totals.OK {
		note += fmt.Sprintf(" %s accounts, %s linked characters in total.", esi.FormatInt(b.totals.Accounts), esi.FormatInt(b.totals.Characters))
	}
	v.GrowthNote = note
}

// --- Top pages ------------------------------------------------------------------------

// --- Freshness ---------------------------------------------------------------------------

func (b *analyticsBuild) freshness(v *analyticsView) {
	now := b.now
	readings, t, queries := b.app.freshnessReadings(b.ctx, now, true)
	b.queries += queries
	class := map[string]string{"ok": "an-ok", "warn": "an-warn-t", "bad": "an-bad-t", "none": "an-bad-t"}
	for _, r := range readings {
		age := "no data"
		switch {
		case r.never:
			age = "never fetched"
		case r.ok:
			d := max(now.Sub(r.at), 0)
			age = shortDuration(d)
		}
		v.Fresh = append(v.Fresh, analyticsFresh{Name: r.name, Age: age, Class: class[r.state(now)]})
	}

	parts := []string{}
	if stalest, have, never := stalestReading(readings, now); have && !never {
		parts = append(parts, "Stalest active data right now: "+shortDuration(stalest)+".")
	}
	backlog := []string{}
	if t.Deferred > 0 {
		backlog = append(backlog, fmt.Sprintf("%d pilots deferred last cycle", t.Deferred))
	}
	if b.totals.OK && b.totals.Parked > 0 {
		backlog = append(backlog, fmt.Sprintf("%s parked (sign-in needed)", esi.FormatInt(b.totals.Parked)))
	}
	if len(backlog) > 0 {
		parts = append(parts, "Warming backlog: "+strings.Join(backlog, ", ")+".")
	}
	parts = append(parts, "Freshness is the product promise, so it lives on this page permanently.")
	v.FreshNote = strings.Join(parts, " ")
}

// floatOf unwraps the interface{} sqlc gives a coalesced
// aggregate: a float64, or 0 when the value is null.
func floatOf(v any) float64 {
	if f, ok := v.(float64); ok {
		return f
	}
	return 0
}

// latestOf unwraps the interface{} a max(timestamptz) read
// returns through sqlc: a time.Time, or nil when no row exists.
func latestOf(v any, err error) (time.Time, bool) {
	if err != nil {
		return time.Time{}, false
	}
	if at, ok := v.(time.Time); ok {
		return at, true
	}
	return time.Time{}, false
}

// --- Swarm panel ---------------------------------------------------------------------------

func (b *analyticsBuild) swarmPanel(v *analyticsView) {
	mod := swarm.StateFor(b.app)
	if !mod.Cfg.Enabled() {
		v.SwarmNote = "The shared cache is off on this instance; it fetches everything itself."
		return
	}
	counters := mod.SwarmCounterMap(b.ctx)
	var applied int64
	for name, n := range counters {
		if strings.HasPrefix(name, "applied_") {
			applied += n
		}
	}
	if mod.SwarmID != nil {
		name := "This instance"
		if origin := b.app.PublicOrigin(); origin != "" {
			name = origin
		}
		v.SwarmPeers = append(v.SwarmPeers, analyticsBar{Name: name, Pct: 100, Value: "trust 100 · this instance"})
	}
	for _, p := range mod.LoadSwarmPeers(b.ctx) {
		pct := 0.0
		if n, err := strconv.ParseFloat(strings.TrimSuffix(p.Trust, "%"), 64); err == nil {
			pct = n
		}
		v.SwarmPeers = append(v.SwarmPeers, analyticsBar{
			Name:  p.Display,
			Pct:   pct,
			Value: fmt.Sprintf("trust %s · %s", strings.TrimSuffix(p.Trust, "%"), strings.ToLower(p.Role)),
		})
	}
	note := fmt.Sprintf("Pulls applied %s · failed %s since this instance started counting.",
		esi.FormatInt(applied), esi.FormatInt(counters["pulls_failed"]))
	if b.swarmBytes > 0 {
		note += fmt.Sprintf(" %s of signed data served to peers in the window.", humanBytes(b.swarmBytes))
	}
	v.SwarmNote = note
}

// --- Inventory ---------------------------------------------------------------------------

func (b *analyticsBuild) inventoryRows() []db.StatsInventoryLatestRow {
	if b.invLoaded {
		return b.invCache
	}
	b.invLoaded = true
	b.queries++
	rows, err := b.app.queries.StatsInventoryLatest(b.ctx, 14)
	if err != nil {
		logging.Errorf("admin analytics: inventory: %v", err)
		return nil
	}
	b.invCache = rows
	return rows
}

func (b *analyticsBuild) inventoryDB() (int64, bool) {
	for _, r := range b.inventoryRows() {
		if r.Name == "" {
			return r.SizeBytes, true
		}
	}
	return 0, false
}

func (b *analyticsBuild) inventory(v *analyticsView) {
	rows := b.inventoryRows()
	if len(rows) == 0 {
		v.InvNote = "No inventory snapshot yet. The worker snapshots the catalog once an hour."
		return
	}
	var most int64
	for _, r := range rows {
		if r.Name != "" {
			most = max(most, r.SizeBytes)
		}
	}
	shown := 0
	for _, r := range rows {
		if r.Name == "" || shown >= 10 {
			continue
		}
		shown++
		v.InvBars = append(v.InvBars, analyticsBar{
			Name:  r.Name,
			Mono:  true,
			Pct:   sharePct(r.SizeBytes, most),
			Value: fmt.Sprintf("%s rows · %s", esi.FormatInt(r.RowsEst), humanBytes(r.SizeBytes)),
		})
	}
	note := "Largest tables by total size, from the worker's hourly snapshot; row counts are the planner's estimates."
	b.queries++
	if n, err := b.app.queries.StatsPubContractsDeparted(b.ctx); err == nil && n > 0 {
		note += fmt.Sprintf(" pub_contracts includes %s departed contracts held for 7 days as sale evidence.", esi.FormatInt(n))
	}
	v.InvNote = note
}
