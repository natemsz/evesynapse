package buildplanner

// Planner payload: one JSON blob per computed plan carrying the
// full build tree with every figure the client may display.
// plan.js mirrors the preset rollup, the schedule and the header
// lines here so a make/buy toggle recomputes live; each mirrored
// function names its twin in plan.js, and a change to either side
// must change both. Each preset's totals ride along; the client
// compares in integer cents and falls back to the server figures
// on any mismatch, so a drifted mirror shows server truth, never an
// invented number.

import (
	"context"
	"errors"
	json "github.com/goccy/go-json"
	"html/template"
	"maps"
	"math"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/buildplan"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/fitview"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
	"evesynapse/internal/piplan"
	"evesynapse/internal/reactionplan"
)

const (
	// plannerForgeRegionID is The Forge: the Jita sell source.
	plannerForgeRegionID = 10000002
	// plannerDefaultSystemID is Jita: the default build system
	// for the cost-index lookup (the operator overrides it).
	plannerDefaultSystemID = 30000142
	// plannerCostActivity is the ESI industry cost-index
	// activity for manufacturing (the activity names in
	// industry_cost_indices are ESI's, not SDE IDs).
	plannerCostActivity = "manufacturing"
	// plannerMarketJita prices from Forge sell rows;
	// plannerMarketGuide is the default resolved house map.
	plannerMarketJita  = "jita"
	plannerMarketGuide = "guide"
)

// planCents rounds ISK to integer cents: the unit every payload
// money field uses, so client and server compare exactly.
func planCents(f float64) int64 {
	return int64(math.Round(f * 100))
}

// walkSellCents (mirrored by plan.js walkSellCents: change both)
// prices qty units by buying them from levels, lowest sell first,
// in integer cents. Units past the last level are priced at the
// highest sell walked, the rule the appraisal's cost to buy uses.
// ok is false when there is nothing to walk.
func walkSellCents(levels [][2]int64, qty int64) (cost int64, ok bool) {
	if qty <= 0 || len(levels) == 0 {
		return 0, false
	}
	var last int64
	rem := qty
	for _, l := range levels {
		if rem <= 0 {
			break
		}
		take := min(rem, l[1])
		cost += take * l[0]
		last = l[0]
		rem -= take
	}
	return cost + rem*last, true
}

// planSellDepth reads the sell orders the shopping lines walk: for
// every type below the product, regionID's sell side lowest first in
// integer cents, cut once it covers the most any scenario could buy of
// that type (the sum of its nodes' shortfalls). One bounded read; a
// type with nothing on sale is absent and its lines fall back to the
// unit price.
func (app *planner) planSellDepth(ctx context.Context, trees planTrees, regionID int64) map[int64][][2]int64 {
	most := map[int64]int64{}
	for _, root := range []*buildplan.Node{trees.Full.Root, trees.Optimized, trees.BuyComp, trees.Custom} {
		short := map[int64]int64{}
		buildplan.Walk(root, func(n *buildplan.Node) {
			if n.Depth > 0 && n.Shortfall > 0 {
				short[n.TypeID] += n.Shortfall
				most[n.TypeID] = max(most[n.TypeID], short[n.TypeID])
			}
		})
	}
	if len(most) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(most))
	for id := range most {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	books, err := app.deps.SellOrderDepth(ctx, regionID, ids)
	if err != nil {
		logging.Errorf("planner: sell order depth: %v", err)
		return nil
	}
	out := make(map[int64][][2]int64, len(books))
	for id, levels := range books {
		need := most[id]
		var rows [][2]int64
		for _, l := range levels {
			if need <= 0 {
				break
			}
			if c := planCents(l.Price); c > 0 && l.Volume > 0 {
				rows = append(rows, [2]int64{c, l.Volume})
				need -= l.Volume
			}
		}
		if len(rows) > 0 {
			out[id] = rows
		}
	}
	return out
}

// planNodeDTO is one engine node, JSON-ready. Money is integer
// cents, durations whole seconds; Kids nest the subtree.
type planNodeDTO struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	URL   string `json:"url"`
	Depth int    `json:"depth"`
	Build bool   `json:"build"`
	Need  int64  `json:"need"`
	Have  int64  `json:"have"`
	// Spare is what another job of this plan leaves over for this place.
	Spare int64 `json:"spare,omitempty"`
	Short int64 `json:"short"`
	// Bought: this scenario buys the part although it can be built.
	Bought    bool   `json:"bought,omitempty"`
	Runs      int64  `json:"runs"`
	Produced  int64  `json:"produced"`
	Surplus   int64  `json:"surplus"`
	ME        int    `json:"me"`
	TE        int    `json:"te"`
	MESource  string `json:"meSrc"`
	TESource  string `json:"teSrc"`
	TimeSec   int64  `json:"timeSec"`
	Materials int64  `json:"materials"`
	Complete  bool   `json:"complete"`
	Unit      int64  `json:"unit"`
	Known     bool   `json:"known"`
	Buy       int64  `json:"buy"`
	Job       int64  `json:"job"`
	JobKnown  bool   `json:"jobKnown"`
	Save      int64  `json:"save"`
	SaveKnown bool   `json:"saveKnown"`
	// BuildCost is what building this node's shortfall costs in its
	// scenario: the materials and every job fee beneath it, in cents.
	BuildCost  int64  `json:"buildCost"`
	Delta      int64  `json:"delta"`
	DeltaOn    bool   `json:"deltaOn"`
	Cycle      bool   `json:"cycle"`
	Capped     bool   `json:"capped"`
	Origin     string `json:"origin,omitempty"`
	OriginTier string `json:"originTier,omitempty"`
	// Reaction: a reaction formula made in the plan's refinery (the
	// card's chip reads REACT).
	Reaction bool           `json:"reaction,omitempty"`
	Kids     []*planNodeDTO `json:"kids,omitempty"`
}

// planOriginClassifier classifies where a node comes from, for
// the origin line on its card: PI commodities by name (the same
// table the PI planner plans from, tier included), reaction
// products by their SDE group. Anything else is unclassified.
func planOriginClassifier(groups map[int64]string) func(int64, string) (string, string) {
	return func(id int64, name string) (string, string) {
		if tier := piplan.TierOf(name); tier != "" {
			return "pi", string(tier)
		}
		if reactionplan.CategoryOfGroup(groups[id]) != "" {
			return "reaction", ""
		}
		return "", ""
	}
}

// planNodeToDTO converts one engine node; money rounds to cents.
func planNodeToDTO(n *buildplan.Node, nameOf func(int64) string, originOf func(int64, string) (string, string)) *planNodeDTO {
	d := &planNodeDTO{
		ID: n.TypeID, Name: nameOf(n.TypeID),
		URL:   "/items/type/" + strconv.FormatInt(n.TypeID, 10) + "/",
		Depth: n.Depth, Build: n.Blueprint != nil,
		Need: n.RequiredQty, Have: n.Have, Spare: n.Spare, Short: n.Shortfall, Bought: n.Bought,
		Runs: n.Runs, Produced: n.ProducedQty, Surplus: n.SurplusQty,
		ME: n.ME, TE: n.TE, MESource: n.MESource, TESource: n.TESource,
		TimeSec:   n.TimeSeconds,
		Materials: planCents(n.LineCost), Complete: n.CostComplete,
		Unit: planCents(n.UnitPrice), Known: n.PriceKnown,
		Buy: planCents(n.BuyCost),
		Job: planCents(n.JobCost), JobKnown: n.JobKnown,
		BuildCost: planCents(n.PlanCost),
		Save:      planCents(n.ResearchSaving), SaveKnown: n.ResearchKnown,
		// The product's own saving is the verdict's to state, once.
		Delta: planCents(n.BvBDelta), DeltaOn: n.BvBApplicable && n.Depth > 0,
		Cycle: n.Cycle, Capped: n.DepthCapped,
	}
	if originOf != nil && n.Blueprint == nil {
		d.Origin, d.OriginTier = originOf(n.TypeID, d.Name)
	}
	d.Reaction = n.Blueprint != nil && n.Blueprint.Reaction
	for _, c := range n.Children {
		d.Kids = append(d.Kids, planNodeToDTO(c, nameOf, originOf))
	}
	return d
}

// planPreset is one scenario: which parts the plan buys. Every one
// builds the product, since that is what the plan is for; the verdict
// says when buying it finished costs less.
type planPreset int

const (
	planPresetFull          planPreset = iota // build every part
	planPresetOptimized                       // build a part where that saves or ties, buy the rest
	planPresetBuyComponents                   // buy every part
)

// buys is the preset as the engine asks for it (buildplan.Input.Buy),
// the reader's own picks (place in the tree -> buy) first.
func (p planPreset) buys(overrides map[string]bool) func(*buildplan.Node, string) bool {
	return func(n *buildplan.Node, place string) bool {
		if buy, ok := overrides[place]; ok {
			return buy
		}
		switch p {
		case planPresetBuyComponents:
			return true
		case planPresetOptimized:
			return n.BvBApplicable && n.BvBDelta < 0 && n.PriceKnown
		default:
			return false
		}
	}
}

// planTrees is the plan expanded once per scenario, Custom being the
// reader's own mask (nil without one). Each is its own expansion, so
// stock and leftover units only go to parts the scenario really makes.
type planTrees struct {
	Full                       *buildplan.Result
	Optimized, BuyComp, Custom *buildplan.Node
}

var errPlanTooLarge = errors.New("plan is too large to lay out")

func expandPlan(src buildplan.Source, productID int64, in buildplan.Input, q url.Values) (planTrees, error) {
	var failed error
	expand := func(p planPreset, overrides map[string]bool) *buildplan.Result {
		in.Buy = p.buys(overrides)
		res, err := buildplan.Build(src, productID, in)
		if err == nil && res.TooLarge {
			err = errPlanTooLarge
		}
		if err != nil {
			failed = err
			return &buildplan.Result{}
		}
		return res
	}
	trees := planTrees{
		Full:      expand(planPresetFull, nil),
		Optimized: expand(planPresetOptimized, nil).Root,
		BuyComp:   expand(planPresetBuyComponents, nil).Root,
	}
	if preset, overrides, ok := planMaskFromQuery(q); ok {
		trees.Custom = expand(preset, overrides).Root
	}
	return trees, failed
}

// planShopLine is one aggregated buy line under a preset.
// UnitLine/CostLine are display strings ("no price data" when
// unknown) so the static list needs no client math.
type planShopLine struct {
	TypeID   int64  `json:"id"`
	Name     string `json:"name"`
	Qty      int64  `json:"qty"`
	Unit     int64  `json:"unit"`
	Cost     int64  `json:"cost"`
	Known    bool   `json:"known"`
	UnitLine string `json:"unitLine"`
	CostLine string `json:"costLine"`
}

// planJobSpan is one scheduled build job for the Gantt view:
// server-computed start/end/slot/critical, rendered as-is.
type planJobSpan struct {
	TypeID   int64  `json:"id"`
	Name     string `json:"name"`
	Start    int64  `json:"start"`
	End      int64  `json:"end"`
	Slot     int    `json:"slot"`
	Critical bool   `json:"critical"`
	// Reaction: the job runs on a reaction slot (Slot counts on from
	// the manufacturing slots).
	Reaction bool `json:"reaction,omitempty"`
}

// planPresetTotals is the canonical economics of one preset.
// Money is integer cents; ElapsedSeconds is the slot-aware
// schedule makespan. Incomplete counts nodes whose shortfall
// has no price; FeesKnown is false while any built job's fee
// is unknown.
type planPresetTotals struct {
	// Root is the scenario's own tree; the full build's is the
	// payload's Root.
	Root      *planNodeDTO `json:"root,omitempty"`
	Materials int64        `json:"materials"`
	Fees      int64        `json:"fees"`
	FeesKnown bool         `json:"feesKnown"`
	Landed    int64        `json:"landed"`
	// UsesStock is set when stock on hand covers part of what this
	// preset needs: Landed counts that part as free, and says so.
	UsesStock bool `json:"usesStock"`
	// Bought is the at-market cost of purchased lines; Built
	// the market cost of raw materials consumed by built jobs.
	// Bought + Built always equals Materials.
	Bought    int64   `json:"bought"`
	Built     int64   `json:"built"`
	Complete  bool    `json:"complete"`
	Unpriced  int     `json:"unpriced"`
	Value     int64   `json:"value"`
	Known     bool    `json:"valueKnown"`
	Profit    int64   `json:"profit"`
	ProfKnown bool    `json:"profKnown"`
	MarginPct float64 `json:"marginPct"`
	Elapsed   int64   `json:"elapsed"`
	// PerHour is the profit per hour of critical path, in cents,
	// when profit and elapsed time are both known.
	PerHour  int64 `json:"perHour"`
	BuyValue int64 `json:"buyValue"`
	// The hub split: the bought value against the stock on hand, as
	// whole percents for the words and one decimal for the bar.
	SplitKnown    bool           `json:"splitKnown"`
	BuyPct        float64        `json:"buyPct"`
	BuyPctRound   int64          `json:"buyPctRound"`
	StockPctRound int64          `json:"stockPctRound"`
	StockVal      int64          `json:"stockVal"`
	Shopping      []planShopLine `json:"shopping"`
	Jobs          []planJobSpan  `json:"jobs"`
}

// planRollup adds up one scenario's tree. The server is the one compute
// path (Nate 2026-12-02): plan.js only renders what this returns. A
// covered part costs nothing, a bought one is a line on the buy list.
type planRollup struct {
	tot        planPresetTotals
	shop       map[int64]int64
	shopBought map[int64]int64
	jobs       []*buildplan.Node // the parts built, each after the parts it needs
}

func (r *planRollup) buy(n *buildplan.Node) {
	r.shop[n.TypeID] += n.Shortfall
	if n.Bought {
		r.shopBought[n.TypeID] += n.Shortfall
	}
	if !n.PriceKnown {
		r.tot.Complete = false
		r.tot.Unpriced++
		return
	}
	c := planCents(n.BuyCost)
	r.tot.Materials += c
	r.tot.BuyValue += c
	if n.Bought {
		r.tot.Bought += c
	} else {
		r.tot.Built += c
	}
}

func (r *planRollup) add(n *buildplan.Node) {
	r.tot.UsesStock = r.tot.UsesStock || n.Have > 0
	if n.Shortfall <= 0 {
		return
	}
	if n.Blueprint == nil || n.Bought {
		r.buy(n)
		return
	}
	if n.JobKnown {
		r.tot.Fees += planCents(n.JobCost)
	} else {
		r.tot.FeesKnown = false
	}
	for _, c := range n.Children {
		r.add(c)
	}
	r.jobs = append(r.jobs, n)
}

// planSlotCount is the job slots a plan schedules on: manufacturing
// (and science) slots, and reaction slots.
type planSlotCount struct {
	Mfg int
	Rx  int
}

// planSchedule lays a scenario's jobs out over the slots: each starts as
// soon as the parts it needs are made and a slot of its kind is free,
// and when several could, the one with the longest chain still ahead of
// it goes first. jobs lists every job after the ones it needs, the
// product last. It returns the spans and when the last one ends.
func planSchedule(jobs []*buildplan.Node, slots planSlotCount, nameOf func(int64) string) ([]planJobSpan, int64) {
	if len(jobs) == 0 {
		return nil, 0
	}
	at := make(map[*buildplan.Node]int, len(jobs))
	feeds := make([][]int, len(jobs)) // the jobs that need this one
	waits := make([]int, len(jobs))   // how many jobs it still needs
	for i, job := range jobs {
		at[job] = i
		for _, c := range job.Children {
			// A part comes from its own job, another place's, or both.
			for _, from := range []*buildplan.Node{c, c.SpareFrom} {
				if d, ok := at[from]; ok {
					feeds[d] = append(feeds[d], i)
					waits[i]++
				}
			}
		}
	}
	// The longest chain of jobs up to each one, whose links from the
	// product back are the critical path, and the longest from each on.
	behind, ahead, prev := make([]int64, len(jobs)), make([]int64, len(jobs)), make([]int, len(jobs))
	for i := range prev {
		prev[i] = -1
	}
	for i, job := range jobs {
		end := behind[i] + job.TimeSeconds
		for _, f := range feeds[i] {
			if prev[f] < 0 || end > behind[f] {
				behind[f], prev[f] = end, i
			}
		}
	}
	for i, job := range slices.Backward(jobs) {
		for _, f := range feeds[i] {
			ahead[i] = max(ahead[i], ahead[f])
		}
		ahead[i] += job.TimeSeconds
	}

	// Reaction jobs take reaction slots, every other job a
	// manufacturing slot. Reaction slots number on from those.
	mfg := max(1, slots.Mfg)
	free := make([]int64, mfg+max(1, slots.Rx)) // when each slot is free
	slotFor := func(job *buildplan.Node) int {
		best, end := 0, mfg
		if job.Blueprint.Reaction {
			best, end = mfg, len(free)
		}
		for s := best + 1; s < end; s++ {
			if free[s] < free[best] {
				best = s
			}
		}
		return best
	}
	spans := make([]planJobSpan, len(jobs))
	ready := make([]int64, len(jobs)) // when the parts it needs are made
	done := make([]bool, len(jobs))
	var makespan int64
	for range jobs {
		next, slot, start := -1, 0, int64(0)
		for i, job := range jobs {
			if done[i] || waits[i] > 0 {
				continue
			}
			s := slotFor(job)
			from := max(free[s], ready[i])
			if next < 0 || from < start || (from == start && ahead[i] > ahead[next]) {
				next, slot, start = i, s, from
			}
		}
		job := jobs[next]
		end := start + job.TimeSeconds
		done[next], free[slot], makespan = true, end, max(makespan, end)
		spans[next] = planJobSpan{
			TypeID: job.TypeID, Name: nameOf(job.TypeID),
			Start: start, End: end, Slot: slot, Reaction: job.Blueprint.Reaction,
		}
		for _, f := range feeds[next] {
			waits[f]--
			ready[f] = max(ready[f], end)
		}
	}
	for i := len(jobs) - 1; i >= 0; i = prev[i] {
		spans[i].Critical = true
	}
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].Start != spans[j].Start {
			return spans[i].Start < spans[j].Start
		}
		return spans[i].Slot < spans[j].Slot
	})
	return spans, makespan
}

// planPayload is the whole client blob: the tree with every
// figure, the three canonical preset totals (the cross-check),
// and the run's inputs. Money is integer cents throughout.
type planPayload struct {
	Product    int64   `json:"product"`
	Name       string  `json:"name"`
	Produced   int64   `json:"produced"`
	Market     string  `json:"market"`
	MarketName string  `json:"marketName"`
	SystemID   int64   `json:"system"`
	SystemName string  `json:"systemName"`
	IndexPct   float64 `json:"indexPct"`
	IndexKnown bool    `json:"indexKnown"`
	PricesNote string  `json:"pricesNote"`
	Slots      int     `json:"slots"`
	SlotsNote  string  `json:"slotsNote"`
	// RxSlots and RxSlotsNote: the reaction slots reaction jobs
	// queue on, beside the manufacturing Slots.
	RxSlots      int    `json:"rxSlots"`
	RxSlotsNote  string `json:"rxSlotsNote"`
	RxEnabled    bool   `json:"rxEnabled,omitempty"`
	RxFacility   string `json:"rxFac,omitempty"`
	RxSlotsFree  int    `json:"rxSlotsFree,omitempty"`
	RxSlotsTotal int    `json:"rxSlotsTotal,omitempty"`
	RxSlotsKnown bool   `json:"rxSlotsKnown,omitempty"`
	// TimeFactor is what the owner's skills (or the reader) multiply
	// a manufacturing job's time by.
	TimeFactor float64 `json:"timeFactor"`
	TimeNote   string  `json:"timeNote"`
	// The figures the pilot's own skills give, which the settings go
	// back to when the reader empties a box.
	OwnSlots, OwnRxSlots int     `json:"-"`
	OwnTimeFactor        float64 `json:"-"`
	// Owner is the one character the jobs are timed and slotted
	// as (planOwner); OwnerNote is set when the plan spans more
	// characters than that.
	Owner     string           `json:"owner"`
	OwnerNote string           `json:"ownerNote"`
	Root      *planNodeDTO     `json:"root"`
	Full      planPresetTotals `json:"full"`
	Optimized planPresetTotals `json:"optimized"`
	BuyComp   planPresetTotals `json:"buyComp"`
	// Custom is the reader's own mask (a preset plus per-node build or
	// buy overrides, ?pmask=&ov=); absent without overrides.
	Custom *planPresetTotals `json:"custom,omitempty"`
	// StockVal is the priced stockpile behind the hub split.
	// It never depends on the mask, so it sits at top level.
	StockVal int64 `json:"stockVal"`
	// Depth is, per type the plan may buy, the market's sell orders
	// lowest first as [price in cents, units], cut once they cover
	// the most the tree could buy of it (planSellDepth). Shopping
	// lines walk it for their quantity (walkSellCents), here on the
	// server only.
	Depth map[int64][][2]int64 `json:"-"`
}

// planTimeSkills resolves the manufacturing time skills' type
// IDs from static data by name (IDs are CCP's to change).
func (app *planner) planTimeSkills(ctx context.Context) map[string]int64 {
	out := map[string]int64{"Industry": 0, "Advanced Industry": 0}
	rows, err := app.queries.ListSDETypesByNames(ctx, []string{"Industry", "Advanced Industry"})
	if err != nil {
		logging.Errorf("planner: time skill IDs: %v", err)
		return out
	}
	for _, r := range rows {
		if _, ok := out[r.Name]; ok {
			out[r.Name] = r.TypeID
		}
	}
	return out
}

// planOwner names the one character a plan's jobs are timed and
// slotted as. Job slots are per character in game, and so are the
// skills that shorten a job, so neither may be the best level
// found across several characters. The planner assigns no step to
// anyone in particular, so every step is the owner's.
//
// A single judged character owns its plan. A wider scope (a tag,
// everyone together) pools stock and blueprints, and is owned by
// the acting character when it is in the scope, else by the
// scope's first character. The All V pick's owner is allVPilot.
func planOwner(chars []db.Character, actingID int64) *db.Character {
	for i := range chars {
		if chars[i].CharacterID == actingID {
			return &chars[i]
		}
	}
	if len(chars) > 0 {
		return &chars[0]
	}
	return nil
}

// planOwnerNote says so when a plan spans characters: whose skills
// time and slot the jobs, and that the stock and blueprints are
// pooled. A one-character plan needs no such line.
func planOwnerNote(owner *db.Character, chars []db.Character) string {
	if owner == nil || len(chars) < 2 {
		return ""
	}
	return "Jobs timed and slotted as " + owner.Name + "; stock and blueprints pooled from " + strconv.Itoa(len(chars)) + " characters"
}

// planTimeFactor is the job-time multiplier from the owner's
// trained Industry (4%/level) and Advanced Industry (3%/level),
// multiplicative after TE. Both levels are one character's (see
// planOwner). Unknown skills (or no owner) mean no reduction; a
// manual ?timef= value wins when sane.
func planTimeFactor(raw string, ids map[string]int64, data plannerScopeData, owner *db.Character) (float64, string) {
	const andBlueprints = ", and the skills each blueprint asks for."
	if f, ok := planNumber(raw, 0.05, 1); ok {
		return f, "Job times use your own time factor" + andBlueprints
	}
	if owner == nil {
		return 1, "No skills on file: full build times shown."
	}
	if !data.hasSkills(owner) {
		return 1, "No skills on file for " + owner.Name + ": full build times shown."
	}
	factor := (1 - 0.04*float64(data.level(owner, ids["Industry"]))) *
		(1 - 0.03*float64(data.level(owner, ids["Advanced Industry"])))
	return factor, "Job times use " + owner.Name + "'s Industry and Advanced Industry" + andBlueprints
}

// attrSkillBuildTime is what one level of a construction, engineering or
// science skill takes off a job whose blueprint asks for it, in percent
// (-1 for most of them).
const attrSkillBuildTime = 1982

// planSkillTime is what the owner's skills multiply a blueprint's job
// time by: factor (planTimeFactor), and each skill the blueprint asks
// for that shortens its jobs.
func (app *planner) planSkillTime(ctx context.Context, blueprints map[int64]*buildplan.Blueprint, factor float64, data plannerScopeData, owner *db.Character) func(*buildplan.Blueprint) float64 {
	perLevel := make(map[int64]float64)
	if owner != nil {
		for _, bp := range blueprints {
			for _, s := range bp.Skills {
				perLevel[s.TypeID] = 0
			}
		}
		rows, err := app.queries.ListSDETypeAttributesByIDs(ctx, slices.Collect(maps.Keys(perLevel)))
		if err != nil {
			logging.Errorf("planner: skill time bonuses: %v", err)
		}
		for _, row := range rows {
			if row.AttributeID == attrSkillBuildTime {
				perLevel[row.TypeID] = row.Value / 100
			}
		}
	}
	return func(bp *buildplan.Blueprint) float64 {
		f := factor
		for _, s := range bp.Skills {
			if bonus := perLevel[s.TypeID]; bonus != 0 {
				f *= 1 + bonus*float64(data.level(owner, s.TypeID))
			}
		}
		return f
	}
}

// planSlots counts the owner's manufacturing job slots: one plus
// Mass Production plus Advanced Mass Production, both that one
// character's (see planOwner); a manual ?slots= value wins when
// sane.
func planSlots(raw string, ids map[string]int64, data plannerScopeData, owner *db.Character) (int, string) {
	if n, ok := planNumber(raw, 1, 20); ok {
		return int(n), "Manual slot count."
	}
	if owner == nil {
		return 1, "One slot: no Mass Production on file."
	}
	slots := 1 + data.level(owner, ids["Mass Production"]) + data.level(owner, ids["Advanced Mass Production"])
	if slots <= 1 {
		return 1, "One slot: no Mass Production on file for " + owner.Name + "."
	}
	return slots, owner.Name + "'s job slots (Mass Production)."
}

// planNumber reads one number box, held to its limits: the plan works
// with the nearest figure the game allows and shows it. ok is false for
// an empty box, where the plan picks the figure itself.
func planNumber(raw string, lo, hi float64) (float64, bool) {
	f, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(f) {
		return 0, false
	}
	return min(max(f, lo), hi), true
}

// planFinishPreset fills value/profit/shopping/schedule around a
// rollup: product sell value, margin, stock value, buy lines, and the
// slot-aware Gantt spans.
func planFinishPreset(r *planRollup, root *buildplan.Node, prices map[int64]esi.MarketPrice, depth map[int64][][2]int64, slots planSlotCount, nameOf func(int64) string) {
	t := &r.tot
	ids := make([]int64, 0, len(r.shop))
	for id := range r.shop {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return nameOf(ids[i]) < nameOf(ids[j]) })
	var shopMaterials, shopBoughtCost, shopBuiltCost int64
	shopComplete := true
	for _, id := range ids {
		line := planShopLine{TypeID: id, Name: nameOf(id), Qty: r.shop[id]}
		if cost, ok := walkSellCents(depth[id], line.Qty); ok {
			// What buying the line's quantity costs now; the unit is
			// that cost over the quantity, rounded half up like
			// plan.js Math.round.
			line.Cost = cost
			line.Unit = (cost + line.Qty/2) / line.Qty
			line.Known = true
			line.UnitLine = iskCompactCents(line.Unit)
			line.CostLine = iskCompactCents(line.Cost)
		} else if p, ok := buildplan.UnitPrice(prices, id); ok {
			line.Unit = planCents(p)
			line.Cost = line.Unit * line.Qty
			line.Known = true
			line.UnitLine = iskCompactCents(line.Unit)
			line.CostLine = iskCompactCents(line.Cost)
		} else {
			line.UnitLine = "no price data"
			shopComplete = false
		}
		shopMaterials += line.Cost
		bq := r.shopBought[id]
		switch {
		case bq >= line.Qty:
			shopBoughtCost += line.Cost
		case bq <= 0:
			shopBuiltCost += line.Cost
		default:
			bc := int64(math.Round(float64(line.Cost) * float64(bq) / float64(line.Qty)))
			shopBoughtCost += bc
			shopBuiltCost += line.Cost - bc
		}
		t.Shopping = append(t.Shopping, line)
	}
	// Strict parity: Cost Summary materials total MUST equal the Buy List
	// WalkBook total so both panels always agree to the exact cent, and
	// Bought + Built strictly sums to Materials.
	if len(t.Shopping) > 0 {
		t.Materials = shopMaterials
		t.BuyValue = shopMaterials
		t.Bought = shopBoughtCost
		t.Built = shopBuiltCost
		t.Complete = shopComplete
	}
	t.Landed = t.Materials + t.Fees
	// Unit first, then multiply: the client sees the same
	// rounded unit, so both sides round identically.
	if p, ok := buildplan.UnitPrice(prices, root.TypeID); ok {
		unit := planCents(p)
		t.Value = unit * root.ProducedQty
		t.Known = true
		if t.Complete && t.FeesKnown && t.Value > 0 {
			t.Profit = t.Value - t.Landed
			t.ProfKnown = true
			t.MarginPct = float64(t.Profit) / float64(t.Value) * 100
		}
	}
	t.Jobs, t.Elapsed = planSchedule(r.jobs, slots, nameOf)
	if t.ProfKnown && t.Elapsed > 0 {
		t.PerHour = int64(math.Round(float64(t.Profit) / (float64(t.Elapsed) / 3600)))
	}
	// An empty preset (stock covers everything) must still marshal
	// as [], never null: the client dereferences both lists on
	// first load.
	if t.Shopping == nil {
		t.Shopping = []planShopLine{}
	}
	if t.Jobs == nil {
		t.Jobs = []planJobSpan{}
	}
}

// iskCompactCents formats integer cents compactly for dense
// dashboards: 81.42B, 3.10M, 250.00, always with ISK. The
// client mirrors this exactly (plan.js iskC), so keep the two
// in step.
func iskCompactCents(c int64) string {
	neg := c < 0
	if neg {
		c = -c
	}
	f := float64(c) / 100
	var s string
	switch {
	case f >= 1e9:
		s = strconv.FormatFloat(f/1e9, 'f', 2, 64) + "\u00a0B"
	case f >= 1e6:
		s = strconv.FormatFloat(f/1e6, 'f', 2, 64) + "\u00a0M"
	case f >= 1e3:
		s = strconv.FormatFloat(f/1e3, 'f', 2, 64) + "\u00a0K"
	default:
		s = strconv.FormatFloat(f, 'f', 2, 64)
	}
	if neg {
		s = "-" + s
	}
	return s + " ISK"
}

// planHeaderLines (mirrored by plan.js renderHeader: change both)
// formats the optimized preset for the header
// stat blocks: landed cost, market value, margin, elapsed.
// Unknowns stay visible as unknowns, never zeros.
func planHeaderLines(p *planPayload) (landed, landedSub, value, margin, marginSub, elapsed, elapsedSub string) {
	b := p.Optimized
	landedSub = "materials"
	if b.FeesKnown && b.Fees > 0 {
		landedSub = "materials + fees"
	} else if !b.FeesKnown {
		landedSub = "materials (fees unknown)"
	}
	if b.UsesStock {
		landedSub += " · what you own is free"
	}
	if b.Complete {
		landed = iskCompactCents(b.Landed)
	} else {
		landed = "partial"
		landedSub += " · some prices missing"
	}
	if b.Known {
		value = iskCompactCents(b.Value)
	} else {
		value = "—"
	}
	if b.ProfKnown {
		margin = iskCompactCents(b.Profit)
		if b.Profit > 0 {
			margin = "+" + margin
		}
		sub := ""
		if b.Value > 0 {
			sub = strconv.FormatFloat(b.MarginPct, 'f', 1, 64) + "% of market value"
		}
		if b.Elapsed > 0 {
			perHour := float64(b.Profit) / 100 / (float64(b.Elapsed) / 3600)
			if sub != "" {
				sub += " · "
			}
			sub += iskCompactCents(planCents(perHour)) + "/hour"
		}
		marginSub = sub
	} else {
		margin = "—"
		marginSub = "needs full prices"
	}
	elapsed = humanize.Duration(time.Duration(b.Elapsed) * time.Second)
	elapsedSub = "critical path · " + strconv.Itoa(p.Slots) + " slot"
	if p.Slots != 1 {
		elapsedSub += "s"
	}
	return landed, landedSub, value, margin, marginSub, elapsed, elapsedSub
}

// planVerdictLine is the build-vs-buy verdict shown above the
// preset buttons: the optimized scenario's profit, worded as
// what building (or buying) saves, with the color class of the
// winning side. The price itself already sits in the header, so
// the line carries only the saving. plan.js renderHeader rewords
// it per preset with the same rule.
func planVerdictLine(p *planPayload) (text, cls string) {
	b := p.Optimized
	if !b.Known || !b.ProfKnown {
		return "", ""
	}
	if b.Profit >= 0 {
		return "Building saves " + iskCompactCents(b.Profit), "build"
	}
	return "Buying it finished saves " + iskCompactCents(-b.Profit), "buy"
}

// planStockValue prices the aggregate stockpile for the hub
// split: bought value comes from the preset, stock here.
func planStockValue(stock map[int64]int64, prices map[int64]esi.MarketPrice) int64 {
	var total int64
	for id, qty := range stock {
		if p, ok := buildplan.UnitPrice(prices, id); ok {
			total += planCents(p * float64(qty))
		}
	}
	return total
}

// planTotalsFor adds one scenario's tree up into its canonical totals:
// the one compute path every view reads.
func planTotalsFor(root *buildplan.Node, prices map[int64]esi.MarketPrice, depth map[int64][][2]int64, slots planSlotCount, stock map[int64]int64, nameOf func(int64) string) planPresetTotals {
	r := &planRollup{shop: make(map[int64]int64), shopBought: make(map[int64]int64)}
	r.tot.Complete = true
	r.tot.FeesKnown = true
	r.add(root)
	planFinishPreset(r, root, prices, depth, slots, nameOf)
	r.tot.StockVal = planStockValue(stock, prices)
	if tot := r.tot.BuyValue + r.tot.StockVal; tot > 0 {
		r.tot.SplitKnown = true
		share := float64(r.tot.BuyValue) / float64(tot)
		r.tot.BuyPct = math.Round(share*1000) / 10
		r.tot.BuyPctRound = int64(math.Round(share * 100))
		r.tot.StockPctRound = int64(math.Round((1 - share) * 100))
	}
	return r.tot
}

// planMaskFromQuery reads a reader's custom mask from the request: the
// preset it starts from (pmask) and the node overrides (ov, a comma list
// of "path:b" to buy or "path:m" to make). ok is false when no override
// is given or one is malformed.
func planMaskFromQuery(q url.Values) (planPreset, map[string]bool, bool) {
	raw := strings.TrimSpace(q.Get("ov"))
	if raw == "" {
		return 0, nil, false
	}
	preset := planPresetOptimized
	switch q.Get("pmask") {
	case "full":
		preset = planPresetFull
	case "buycomp":
		preset = planPresetBuyComponents
	}
	parts := strings.Split(raw, ",")
	if len(parts) > planMaxOverrides {
		return 0, nil, false
	}
	out := make(map[string]bool, len(parts))
	for _, part := range parts {
		path, verb, found := strings.Cut(part, ":")
		if !found || !planPathOK(path) || (verb != "b" && verb != "m") {
			return 0, nil, false
		}
		out[path] = verb == "b"
	}
	return preset, out, true
}

// planMaxOverrides bounds a custom mask's overrides.
const planMaxOverrides = 500

// planPathOK accepts a node path: "0", then dot-separated child indexes.
func planPathOK(path string) bool {
	if path != "0" && !strings.HasPrefix(path, "0.") {
		return false
	}
	if len(path) > 200 {
		return false
	}
	for _, seg := range strings.Split(path, ".")[1:] {
		if seg == "" {
			return false
		}
		if _, err := strconv.Atoi(seg); err != nil {
			return false
		}
	}
	return true
}

// buildPlanPayload computes the client blob around the expanded
// scenarios: their trees, and their canonical totals with schedules.
func buildPlanPayload(trees planTrees, productID int64, prices map[int64]esi.MarketPrice, depth map[int64][][2]int64, slots planSlotCount, stock map[int64]int64, nameOf func(int64) string, originOf func(int64, string) (string, string)) *planPayload {
	totals := func(root *buildplan.Node) planPresetTotals {
		return planTotalsFor(root, prices, depth, slots, stock, nameOf)
	}
	withTree := func(root *buildplan.Node) planPresetTotals {
		tot := totals(root)
		tot.Root = planNodeToDTO(root, nameOf, originOf)
		return tot
	}
	p := &planPayload{
		Product: productID, Name: nameOf(productID),
		Produced:  trees.Full.Root.ProducedQty,
		Root:      planNodeToDTO(trees.Full.Root, nameOf, originOf),
		Depth:     depth,
		Full:      totals(trees.Full.Root),
		Optimized: withTree(trees.Optimized),
		BuyComp:   withTree(trees.BuyComp),
	}
	if trees.Custom != nil {
		custom := withTree(trees.Custom)
		p.Custom = &custom
	}
	p.StockVal = p.Optimized.StockVal
	return p
}

// planRegionPricesModes reads canonical ItemPrices from the unified pricing store
// for the plan's closure types (bounded PK/RAM lookup), each side at the
// figure that answers it: inputs cost the hub's Ask (buying a typical order
// from the sellers; toggle input_mode=buy: the best buy order, bidding for
// them), the product lists at the hub's best sell order (toggle
// output_mode=buy: sells now for the Bid). An item with no real market takes
// its estimated value (the true value), as does a side with no order. Build-
// cost rows are skipped so a plan never grades building against its own build
// cost. Shopping lines then walk the hub's sell orders for their quantity.
func (app *planner) planRegionPricesModes(ctx context.Context, ids []int64, regionID, productID int64, inputBuy, outputBuy bool) (map[int64]esi.MarketPrice, time.Time, error) {
	itemPrices, err := app.deps.GetItemPrices(ctx, regionID, ids)
	if err != nil {
		return nil, time.Time{}, err
	}
	out := make(map[int64]esi.MarketPrice, len(itemPrices))
	var stamp time.Time
	for id, ip := range itemPrices {
		if ip.Source == "build_cost" {
			continue
		}
		// A picked region prices from its own book only: The Forge's
		// prices borrowed through the engine's hub fallback would read
		// as that region's (the payload says when it has none).
		if ip.Source == "hub_microstructure" && regionID != plannerForgeRegionID {
			continue
		}
		useBuy := inputBuy
		if id == productID {
			useBuy = outputBuy
		}
		var price float64
		switch {
		case ip.NoMarket:
			price = ip.Mark
		case id == productID && useBuy:
			price = ip.Bid
		case id == productID:
			price = ip.AskBest
		case useBuy:
			price = ip.BidBest
		default:
			price = ip.Ask
		}
		if price <= 0 {
			price = ip.Mark
		}
		if price > 0 {
			out[id] = esi.MarketPrice{TypeID: id, AveragePrice: price}
			if !ip.UpdatedAt.IsZero() && (stamp.IsZero() || ip.UpdatedAt.Before(stamp)) {
				stamp = ip.UpdatedAt
			}
		}
	}
	return out, stamp, nil
}

// planMarketRegion parses the ?market= selector: "" and
// "guide" are the cluster guide, "jita" is the legacy spelling
// of The Forge, and a bare region id prices from that region.
// Returns 0 for the guide.
func planMarketRegion(raw string) int64 {
	switch strings.TrimSpace(raw) {
	case "", plannerMarketGuide:
		return 0
	case plannerMarketJita:
		return plannerForgeRegionID
	}
	if n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); err == nil && n > 0 {
		return n
	}
	return 0
}

// resolvePlanPrices settles the planner's one price map from the
// house values (deps.HouseValues: the order appraisals, assets and
// fits use), per type. The build-cost tier never prices a plan, or a
// plan would grade building against the cost of building: such a type
// is left out of the map, unpriced, like a type no tier knows. CCP's
// guide prices play no part here; the guide still bases job fees, via
// planAdjustedMap, because CCP defines the fee base on it.
//
// Resolved prices ride in AveragePrice with AdjustedPrice left
// zero, so buildplan.UnitPrice reads exactly the resolved price
// and can never fall through to an adjusted figure.
func resolvePlanPrices(ids []int64, values map[int64]fitview.HouseValue) map[int64]esi.MarketPrice {
	out := make(map[int64]esi.MarketPrice, len(ids))
	for _, id := range ids {
		if v, ok := values[id]; ok && v.Unit > 0 && !v.Build {
			out[id] = esi.MarketPrice{TypeID: id, AveragePrice: v.Unit}
		}
	}
	return out
}

// planPriceMap resolves the plan's closure types via a bounded GetItemPrices
// lookup (no full-Forge scan, works identically in LOW_RAM_MODE=1).
func (app *planner) planPriceMap(ctx context.Context, ids []int64) map[int64]esi.MarketPrice {
	prices, _, err := app.planRegionPricesModes(ctx, ids, plannerForgeRegionID, 0, false, false)
	if err != nil {
		return resolvePlanPrices(ids, app.deps.HouseValues(ctx, ids))
	}
	return prices
}

// planMarket picks the price source for the blueprint closure using the
// unified pricing engine (supports ?input_mode=buy and ?output_mode=buy).
func (app *planner) planMarket(ctx context.Context, q url.Values, ids []int64, productID int64, base map[int64]esi.MarketPrice) (prices map[int64]esi.MarketPrice, market, marketName, pricesNote string) {
	regionID := planMarketRegion(q.Get("market"))
	market, marketName = plannerMarketGuide, "The Forge"
	if regionID == 0 {
		regionID = plannerForgeRegionID
	} else {
		market = strconv.FormatInt(regionID, 10)
		marketName = "Region " + market
		if name, ok := app.deps.MarketRegionName(ctx, regionID); ok {
			marketName = name
		} else if reg, err := app.queries.GetSDERegion(ctx, regionID); err == nil {
			marketName = reg.Name
		}
	}
	inputBuy := strings.EqualFold(strings.TrimSpace(q.Get("input_mode")), "buy")
	outputBuy := strings.EqualFold(strings.TrimSpace(q.Get("output_mode")), "buy")
	rows, stamp, err := app.planRegionPricesModes(ctx, ids, regionID, productID, inputBuy, outputBuy)
	if err != nil {
		logging.Errorf("planner: region prices: %v", err)
		return base, market, marketName, marketName + " prices are unavailable; default prices shown."
	}
	if stamp.IsZero() && len(rows) == 0 {
		return base, market, marketName, marketName + " has no market prices on file yet; default prices shown."
	}
	prices = make(map[int64]esi.MarketPrice, len(base))
	maps.Copy(prices, base)
	maps.Copy(prices, rows)
	inLabel, outLabel := "sell walk", "sell"
	if inputBuy {
		inLabel = "buy"
	}
	if outputBuy {
		outLabel = "buy"
	}
	note := "Inputs at " + marketName + " " + inLabel + "; output at " + outLabel
	if !stamp.IsZero() {
		note += " as of " + humanize.Moment(stamp)
	}
	note += "."
	return prices, market, marketName, note
}

// planBuildSystem resolves the ?system= build system (default
// Jita) and its manufacturing cost index. The field's face is a
// name, so a name resolves first and a numeric ID second; an
// unknown ?system= falls back to Jita. A system missing from
// static data keeps its numeric name ("System 30000142") while
// the index lookup still runs, so fees work wherever index rows
// exist. A missing index leaves fees unknown.
func (app *planner) planBuildSystem(ctx context.Context, raw string) (systemID int64, systemName string, index float64, indexKnown bool) {
	systemID = plannerDefaultSystemID
	if trimmed := strings.TrimSpace(raw); trimmed != "" {
		if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil && n > 0 {
			systemID = n
		} else if sys, err := app.queries.GetSDESystemByName(ctx, trimmed); err == nil {
			systemID = sys.SystemID
		}
	}
	if sys, err := app.queries.GetSDESystem(ctx, systemID); err == nil && sys.Name != "" {
		systemName = sys.Name
	} else if name, ok := app.deps.CachedPlaceName(ctx, systemID); ok && name != "" {
		systemName = name
	} else {
		// Honest placeholder, same shape as everywhere else:
		// the warmer fills the cache and the name lands.
		app.deps.NotePlaceWant(ctx, systemID)
		systemName = "System " + strconv.FormatInt(systemID, 10)
	}
	row, err := app.queries.GetIndustryCostIndex(ctx, db.GetIndustryCostIndexParams{
		SolarSystemID: systemID, Activity: plannerCostActivity,
	})
	if err != nil {
		return systemID, systemName, 0, false
	}
	return systemID, systemName, row.CostIndex, true
}

// The SDE dogma attributes carrying facility bonuses. The
// engineering complexes publish their role bonus as straight
// multipliers (strEng*); rigs publish percent decreases
// (2593/2594) plus per-security-band effectiveness multipliers
// (2355/2356/2357). The values are uniform across every
// manufacturing rig family of a tier (verified against the
// SDE), so one representative rig per tier and kind speaks for
// the family the pilot would actually fit.
const (
	attrStrEngMatBonus  = 2600
	attrStrEngCostBonus = 2601
	attrStrEngTimeBonus = 2602
	attrRigTimeBonus    = 2593
	attrRigMatBonus     = 2594
	attrRigSecHi        = 2355
	attrRigSecLow       = 2356
	attrRigSecNull      = 2357
)

var (
	rigRepresentativeME = map[string]int64{"t1": 37146, "t2": 37147} // Standup M-Set Basic Medium Ship ME I/II
	rigRepresentativeTE = map[string]int64{"t1": 37162, "t2": 37153} // Standup M-Set Basic Small/Medium Ship TE I/II
	plannerStructures   = map[int64]string{35825: "Raitaru", 35826: "Azbel", 35827: "Sotiyo"}
)

// planFacility resolves the structure and ME/TE rig tiers into the
// engine's facility multipliers, all read from the local SDE:
// the structure's role bonus, and each rig tier's bonus scaled by the
// build system's security band exactly as the rig's own attributes
// prescribe. No structure (or an unknown one) is an NPC station:
// every factor 1 and no note. Rigs need a structure to hang on.
func (app *planner) planFacility(ctx context.Context, rawStructure, rawME, rawTE string, systemID int64) (matFactor, timeFactor, costFactor float64, note string, structureID int64, rigTier string) {
	matFactor, timeFactor, costFactor = 1, 1, 1
	structureID, _ = strconv.ParseInt(strings.TrimSpace(rawStructure), 10, 64)
	name, ok := plannerStructures[structureID]
	if !ok {
		return matFactor, timeFactor, costFactor, "", 0, ""
	}
	meTier := strings.ToLower(strings.TrimSpace(rawME))
	teTier := strings.ToLower(strings.TrimSpace(rawTE))
	meRig := rigRepresentativeME[meTier]
	if meRig == 0 {
		meTier = ""
	}
	teRig := rigRepresentativeTE[teTier]
	if teRig == 0 {
		teTier = ""
	}
	rigTier = meTier
	if rigTier == "" {
		rigTier = teTier
	}
	ids := []int64{structureID}
	if meRig > 0 {
		ids = append(ids, meRig)
	}
	if teRig > 0 {
		ids = append(ids, teRig)
	}
	attrs := make(map[int64]map[int64]float64)
	if rows, err := app.queries.ListSDETypeAttributesByIDs(ctx, ids); err == nil {
		for _, row := range rows {
			if attrs[row.TypeID] == nil {
				attrs[row.TypeID] = make(map[int64]float64)
			}
			attrs[row.TypeID][row.AttributeID] = row.Value
		}
	} else {
		logging.Errorf("planner: facility attributes: %v", err)
	}
	get := func(typeID, attr int64, def float64) float64 {
		if v, ok := attrs[typeID][attr]; ok && v != 0 {
			return v
		}
		return def
	}
	matFactor = get(structureID, attrStrEngMatBonus, 1)
	costFactor = get(structureID, attrStrEngCostBonus, 1)
	timeFactor = get(structureID, attrStrEngTimeBonus, 1)
	note = name
	if meRig > 0 || teRig > 0 {
		// The rig's own security multipliers, applied to the
		// build system's band; an unknown system earns the
		// high-sec multiplier, never a better one.
		secAttr := int64(attrRigSecHi)
		if systemID >= 31000000 && systemID < 32000000 {
			secAttr = attrRigSecNull
		} else if sys, err := app.queries.GetSDESystem(ctx, systemID); err == nil {
			switch {
			case sys.Security <= 0:
				secAttr = attrRigSecNull
			case sys.Security < 0.5:
				secAttr = attrRigSecLow
			}
		}
		if meRig > 0 {
			secMult := get(meRig, secAttr, 1)
			matFactor *= 1 + get(meRig, attrRigMatBonus, 0)/100*secMult
		}
		if teRig > 0 {
			secMult := get(teRig, secAttr, 1)
			timeFactor *= 1 + get(teRig, attrRigTimeBonus, 0)/100*secMult
		}
		switch {
		case meTier != "" && meTier == teTier:
			note += " · " + strings.ToUpper(meTier) + " rigs"
		case meTier != "" && teTier != "":
			note += " · " + strings.ToUpper(meTier) + " ME / " + strings.ToUpper(teTier) + " TE"
		case meTier != "":
			note += " · " + strings.ToUpper(meTier) + " ME rig"
		case teTier != "":
			note += " · " + strings.ToUpper(teTier) + " TE rig"
		}
	}
	return matFactor, timeFactor, costFactor, note, structureID, rigTier
}

// planJobTaxes resolves the job-fee terms that are neither the
// system index nor a structure bonus (buildplan.JobFee): the
// facility tax and whether an Alpha clone installs the job.
//
// The facility tax is 0.25% at an NPC station. At a player
// structure its owner sets it and nothing public says what it
// is, so it is whatever ?ftax= gives (a percentage) and zero
// until then; ?ftax= also overrides the NPC rate. Clone state is
// not in any ESI data the app holds either, so the Alpha tax is
// a setting too (?alpha=1), off by default.
func planJobTaxes(q url.Values, structureID int64) (facilityTax float64, alpha bool, note string) {
	facilityTax = buildplan.NPCFacilityTax
	if structureID != 0 {
		facilityTax = 0
	}
	if pct, ok := planNumber(q.Get("ftax"), 0, 100); ok {
		facilityTax = pct / 100
	}
	alpha = q.Get("alpha") == "1"
	note = "facility tax " + strconv.FormatFloat(facilityTax*100, 'f', -1, 64) + "% · SCC surcharge " +
		strconv.FormatFloat(buildplan.SCCSurcharge*100, 'f', -1, 64) + "%"
	if alpha {
		note += " · Alpha clone tax " + strconv.FormatFloat(buildplan.AlphaCloneTax*100, 'f', -1, 64) + "%"
	}
	return facilityTax, alpha, note
}

// planAdjustedMap builds the job-fee base from the guide: CCP's
// adjusted price only, as the game charges. An input without one adds
// nothing to the fee.
func planAdjustedMap(guide map[int64]esi.MarketPrice) map[int64]float64 {
	out := make(map[int64]float64, len(guide))
	for id, p := range guide {
		if p.AdjustedPrice > 0 {
			out[id] = p.AdjustedPrice
		}
	}
	return out
}

// supercapitalNote warns when a supercarrier or a titan is planned in
// a system that can never build one: high-sec, low-sec, a wormhole or
// Pochven. A system it cannot read gets no warning.
func (app *planner) supercapitalNote(ctx context.Context, name, group string, systemID int64, systemName string) string {
	if group != "Supercarrier" && group != "Titan" {
		return ""
	}
	sys, err := app.queries.GetSDESystem(ctx, systemID)
	const pochven = 10000070
	if err != nil || (sys.Security <= 0 && !reactionplan.IsWormholeSystem(systemID) && sys.RegionID != pochven) {
		return ""
	}
	return name + " cannot be built in " + systemName + ". Supercarriers and titans need a Sotiyo with a supercapital shipyard, in null-sec space your alliance holds. Pick that system under Plan settings."
}

// planTypeGroups names each type's group in one batched read. A failed
// read leaves them unnamed.
func (app *planner) planTypeGroups(ctx context.Context, ids []int64) map[int64]string {
	groups := make(map[int64]string, len(ids))
	rows, err := app.queries.ListSDETypeGroups(ctx, ids)
	if err != nil {
		logging.Errorf("planner: type groups: %v", err)
	}
	for _, r := range rows {
		groups[r.TypeID] = r.GroupName
	}
	return groups
}

// planPayloadArgs is a built plan and what buildPlanPayloadView
// labels it with: the request, the prices and market it was built
// with, the scope's stock and characters, and the build system.
type planPayloadArgs struct {
	Query                          url.Values
	Trees                          planTrees
	Prices                         map[int64]esi.MarketPrice
	Market, MarketName, PricesNote string
	Stock                          map[int64]int64
	Scoped                         plannerScopeData
	Chars                          []db.Character
	Owner                          *db.Character
	ProductID                      int64
	SystemID                       int64
	SystemName                     string
	Index                          float64
	IndexKnown                     bool
	NameOf                         func(int64) string
	Groups                         map[int64]string // type ID to group name
	TimeFactor                     float64
	TimeNote                       string
}

// buildPlanPayloadView shapes the interactive blob around a
// built plan: slots, the trees and the canonical preset totals,
// labelled with the market and build system the caller built it with.
func (app *planner) buildPlanPayloadView(ctx context.Context, a planPayloadArgs) (template.JS, *planPayload) {
	q, prices, stock, scoped, chars := a.Query, a.Prices, a.Stock, a.Scoped, a.Chars
	market, marketName, pricesNote := a.Market, a.MarketName, a.PricesNote
	productID, systemID, systemName := a.ProductID, a.SystemID, a.SystemName
	index, indexKnown, nameOf := a.Index, a.IndexKnown, a.NameOf
	owner := a.Owner
	slots, slotsNote := planSlots(q.Get("slots"), app.deps.SlotSkillIDs(ctx), scoped, owner)
	walkRegion := planMarketRegion(q.Get("market"))
	if walkRegion == 0 {
		walkRegion = plannerForgeRegionID
	}
	var depth map[int64][][2]int64
	if !strings.EqualFold(strings.TrimSpace(q.Get("input_mode")), "buy") {
		depth = app.planSellDepth(ctx, a.Trees, walkRegion)
	}
	rxSlots, rxSlotsNote := planReactionSlots(q.Get("rslots"), scoped, owner)
	counts := planSlotCount{Mfg: slots, Rx: rxSlots}
	p := buildPlanPayload(a.Trees, productID, prices, depth, counts, stock, nameOf, planOriginClassifier(a.Groups))
	p.Market, p.MarketName = market, marketName
	p.SystemID, p.SystemName = systemID, systemName
	p.IndexKnown = indexKnown
	if indexKnown {
		p.IndexPct = index * 100
	}
	p.PricesNote = pricesNote
	p.Slots, p.SlotsNote = slots, slotsNote
	p.RxSlots, p.RxSlotsNote = rxSlots, rxSlotsNote
	p.RxEnabled = app.deps.ModuleEnabled("reactions")
	p.RxFacility = strings.TrimSpace(q.Get("rfac"))
	p.RxSlotsFree, p.RxSlotsTotal, p.RxSlotsKnown = app.planFreeReactionSlots(ctx, chars, scoped)
	p.TimeFactor, p.TimeNote = a.TimeFactor, a.TimeNote
	p.OwnSlots, _ = planSlots("", app.deps.SlotSkillIDs(ctx), scoped, owner)
	p.OwnRxSlots, _ = planReactionSlots("", scoped, owner)
	p.OwnTimeFactor, _ = planTimeFactor("", app.planTimeSkills(ctx), scoped, owner)
	if owner != nil {
		p.Owner = owner.Name
	}
	p.OwnerNote = planOwnerNote(owner, chars)
	raw, err := json.Marshal(p)
	if err != nil {
		logging.Errorf("planner: payload for product %d: %v", productID, err)
		return "", p
	}
	return template.JS(raw), p
}
