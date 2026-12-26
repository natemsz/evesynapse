package skillplans

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	json "github.com/goccy/go-json"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/fitview"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
	"evesynapse/internal/skillplan"
)

// ---------------------------------------------------------------------------
// Skill plans: the /skills/plans pages, plan CRUD,
// plan-from-fit, and the data loaders the skill
// pages share. Everything renders from local state, the schema-012
// SDE graph and the worker-warmed skills/skillqueue/attributes
// snapshots, so no handler ever calls ESI (LoadSnapshot reads
// the snapshot table only).
// ---------------------------------------------------------------------------

// loadCharTraining assembles the engine's character input from the
// snapshots. loaded=false when the skills snapshot isn't there yet
// (the worker is still warming this character).
func (app *plans) loadCharTraining(ctx context.Context, characterID int64) (skillplan.CharTraining, esi.Attributes, bool) {
	ct := skillplan.CharTraining{
		SP:       make(map[int64]int64),
		QueuedTo: make(map[int64]int),
	}
	var skills esi.Skills
	if !app.deps.LoadSnapshot(ctx, characterID, esi.SnapSkills, &skills) {
		return ct, esi.Attributes{}, false
	}
	for _, s := range skills.Skills {
		ct.SP[s.SkillID] = s.SkillpointsInSkill
	}
	ct.Unallocated = skills.UnallocatedSP

	var queue esi.Skillqueue
	if app.deps.LoadSnapshot(ctx, characterID, esi.SnapSkillqueue, &queue) {
		// Live entries only: a finished level is already in the
		// trained skills and must not also count as queued.
		for _, e := range app.deps.LiveSkillqueue(queue, time.Now()) {
			if e.FinishedLevel > ct.QueuedTo[e.SkillID] {
				ct.QueuedTo[e.SkillID] = e.FinishedLevel
			}
			if e.FinishDate != "" {
				if t, err := time.Parse(time.RFC3339, e.FinishDate); err == nil && t.After(ct.QueueEnd) {
					ct.QueueEnd = t
				}
			}
		}
	}

	var attrs esi.Attributes
	app.deps.LoadSnapshot(ctx, characterID, esi.SnapAttributes, &attrs)
	return ct, attrs, true
}

// characterAttrsLoaded reports whether the attributes snapshot is
// readable for the character (separate from skills loading: the
// times fall back to a flat 20 spread with a notice either way).
func (app *plans) characterAttrsLoaded(ctx context.Context, characterID int64) bool {
	var raw esi.Attributes
	return app.deps.LoadSnapshot(ctx, characterID, esi.SnapAttributes, &raw)
}

// typeNames resolves names for IDs from local caches only.
func (app *plans) typeNames(ctx context.Context, ids []int64) map[int64]string {
	return app.deps.CachedTypeNames(ctx, ids)
}

func nameOrID(names map[int64]string, id int64) string {
	if n, ok := names[id]; ok && n != "" {
		return n
	}
	return fmt.Sprintf("Type #%d", id)
}

// ---------------------------------------------------------------------------
// Views.
// ---------------------------------------------------------------------------

// skillPlanSummary is one plan in the list.
type skillPlanSummary struct {
	ID        int64
	Name      string
	Items     int
	Character int64
	Selected  bool   // the plan open in the editor
	Meta      string // "3 skills · 19h 8m left": what reviewing the list needs
}

// planListTimedMax is how many plans the picker times: each one is a full
// computation, so a very long list shows counts only past this.
const planListTimedMax = 25

// skillPlanRow is one row of the unified planner: one skill, in the order
// it will train. The skills the user put in the plan carry the move and
// remove controls; the prerequisites the plan pulls in are shown in their
// place in the order, without controls, with what needs them.
type skillPlanRow struct {
	SkillID  int64
	Skill    string
	Direct   bool          // a skill in the plan (movable, removable); false = pulled in as a prerequisite
	NeededBy string        // for a prerequisite: "for Beta Skill"
	Covered  bool          // already trained to the target (left out of the timing)
	Squares  template.HTML // the five level boxes: trained, planned, empty
	To       string        // the level it is planned to: "V"
	// Levels are the levels it can be planned to, when there is more than
	// one: above what is trained and queued, and no lower than the plan's
	// other skills need it (Floor, "Beta Skill needs it at III").
	Levels  module.Options
	Floor   string
	SP      string
	Time    string
	Finish  string // UTC
	Note    string // "in queue", "already trained"
	CanUp   bool   // a move up is allowed (and would change the order)
	CanDown bool
	UpWhy   string // when CanUp is false: why (a prerequisite blocks it, or it is first)
	DownWhy string
}

// planTimeline is the training still ahead, drawn to scale: the
// character's current queue first, then one segment per row of the plan,
// and tick marks at a step that keeps them readable. Segment geometry is in
// a 1000-unit wide SVG viewBox; tick positions are percentages of it.
type planTimeline struct {
	Queue    *planQueue // nil when nothing is queued
	Segments []planSegment
	Ticks    []planTick
	Prereqs  bool   // some segments are prerequisites
	Total    string // the plan's total training time
}

// planQueue is the current queue at the start of the timeline. One much
// longer than the plan is cut short, to leave the plan room, and one of
// minutes is still wide enough to see.
type planQueue struct {
	W, Mid string // viewBox units
	Cut    bool
	Time   string // "12d 23h"
	Ends   string // "Jan 7, 03:02 UTC"
}

const (
	timelineWidth = 1000.0
	queueWidthMin = 12.0
	queueWidthMax = 300.0
	tickRoom      = 120.0 // what a tick's label needs on a phone
)

type planSegment struct {
	X, W   string // viewBox units, one decimal
	Direct bool   // a plan skill (false: a prerequisite pulled in)
	Title  string // "Amarr Battleship IV, 2d 4h"
}

type planTick struct {
	Left  string // percent of the strip's width
	Label string // "Now", "Jan 7", "+2d"
	Edge  string // "start" or "end" at the strip's own ends
}

// timelineStep is the shortest round step between two ticks that leaves
// each label its room, for a span drawn width wide.
func timelineStep(span time.Duration, width float64) time.Duration {
	const day = 24 * time.Hour
	fits := func(step time.Duration) bool { return float64(step)/float64(span)*width >= tickRoom }
	for _, step := range []time.Duration{time.Hour, 2 * time.Hour, 6 * time.Hour, 12 * time.Hour, day, 2 * day, 7 * day, 14 * day} {
		if fits(step) {
			return step
		}
	}
	step := 30 * day
	for !fits(step) {
		step *= 2
	}
	return step
}

func tickLabel(d time.Duration) string {
	if d%(24*time.Hour) == 0 {
		return fmt.Sprintf("+%dd", int(d/(24*time.Hour)))
	}
	return fmt.Sprintf("+%dh", int(d/time.Hour))
}

// buildTimeline draws the steps the table shows, in the same order, after
// the queue they wait for.
func buildTimeline(out skillplan.Outcome, now time.Time, rows []skillPlanRow, total string) *planTimeline {
	if out.TotalSecond <= 0 || len(rows) != len(out.Steps) {
		return nil
	}
	units := func(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }
	tl := &planTimeline{Total: total}
	tick := func(at float64, label, edge string) {
		tl.Ticks = append(tl.Ticks, planTick{Left: strconv.FormatFloat(at/timelineWidth*100, 'f', 2, 64), Label: label, Edge: edge})
	}

	date := func(at time.Time) string {
		if at.Sub(now) > 300*24*time.Hour {
			return at.UTC().Format("Jan 2006")
		}
		return at.UTC().Format("Jan 2")
	}

	at := 0.0
	tick(0, "Now", "start")
	if queue := out.StartsAt.Sub(now); queue > 0 {
		at = queue.Seconds() / (queue.Seconds() + out.TotalSecond) * timelineWidth
		tl.Queue = &planQueue{Cut: at > queueWidthMax, Time: humanize.Duration(queue), Ends: humanize.Moment(out.StartsAt)}
		at = min(max(at, queueWidthMin), queueWidthMax)
		tl.Queue.W, tl.Queue.Mid = units(at), units(at/2)
	}
	start, width := at, timelineWidth-at
	if start >= tickRoom {
		tick(start, date(out.StartsAt), "")
	}
	for i, st := range out.Steps {
		w := st.Seconds / out.TotalSecond * width
		tl.Segments = append(tl.Segments, planSegment{
			X: units(at), W: units(w), Direct: rows[i].Direct,
			Title: fmt.Sprintf("%s to %s, %s", rows[i].Skill, rows[i].To, rows[i].Time),
		})
		tl.Prereqs = tl.Prereqs || !rows[i].Direct
		at += w
	}
	span := time.Duration(out.TotalSecond * float64(time.Second))
	step := timelineStep(span, width)
	for t := step; ; t += step {
		x := start + float64(t)/float64(span)*width
		if x > timelineWidth-1.5*tickRoom {
			break
		}
		tick(x, tickLabel(t), "")
	}
	tick(timelineWidth, date(out.StartsAt.Add(span)), "end")
	return tl
}

// skillPlansView is the /skills/plans page body.
type skillPlansView struct {
	CharacterID   int64
	CharacterName string
	GraphWarming  bool // SDE skill graph not imported yet
	Plans         []skillPlanSummary
	PlanQuery     string           // the picker's search, when the page was loaded with one
	PlanTotal     int              // plans the character has, before the search narrows the list
	Plan          *skillPlanDetail // selected plan, nil when none selected
	PlanPicked    bool             // the reader opened Plan (?plan=); false when it is the default first plan
	FitPreview    *fitPreview      // plan-from-fit preview state
	SearchQuery   string
	SearchFix     string // the corrected query the hits answer when SearchQuery as typed found nothing
	SearchResults []skillSearchRow
	Message       string // set on a refused edit, shown inside the editor
}

// skillPlanDetail is the selected plan, computed.
type skillPlanDetail struct {
	ID              int64
	Name            string
	Rows            []skillPlanRow // the plan in training order, prerequisites included
	Covered         []skillPlanRow // plan skills already trained or queued to their target
	Count           int            // skills in the plan
	Unknown         []string
	TotalSP         string
	TotalTime       string
	StartsNote      string
	AttrsNote       string
	AttrsLine       string
	UnallocatedNote string
	Timeline        *planTimeline // the training order drawn to scale; nil when nothing is left to train
	Finish          string        // when the last skill finishes, UTC; "" when nothing is left
	EVEText         string        // the plan as EVE's skill plan import reads it: one "Skill Name 4" line a level
	Remap           *remapView
	ConfirmDelete   bool

	order []int64 // the plan's own skills in training order (what a move trades places with)
}

// ownRow is the row of one of the plan's own skills still to be trained,
// nil for any other.
func (d *skillPlanDetail) ownRow(skillID int64) *skillPlanRow {
	for i := range d.Rows {
		if d.Rows[i].SkillID == skillID && d.Rows[i].Direct {
			return &d.Rows[i]
		}
	}
	return nil
}

// remapView is the remap advisor panel.
type remapView struct {
	CurrentLine string // "Intelligence 27 · Memory 21 · …"
	BestLine    string
	CurrentTime string
	BestTime    string
	Saving      string // "" when the current spread is already best
	BonusNote   string // "2 bonus remaps available"
}

// skillSearchRow is one editor skill-search hit.
type skillSearchRow struct {
	SkillID int64
	Name    string
	Rank    string
	Squares template.HTML  // the character's trained level
	Levels  module.Options // the levels still worth planning; empty when trained to V
}

// levelOptions are the levels from lowest to V, with one selected.
func levelOptions(lowest, selected int) module.Options {
	var out module.Options
	for l := lowest; l <= 5; l++ {
		out = append(out, module.Option{Value: strconv.Itoa(l), Label: esi.RomanLevel(l), Selected: l == selected})
	}
	return out
}

// fitPreview is the plan-from-fit preview: the closure checklist
// before the user commits it to a saved plan.
type fitPreview struct {
	FittingID   int64
	LocalID     int64 // the EveSynapse fit behind the preview, when it is one (0 = an EVE fitting)
	FitName     string
	ShipName    string
	ShipTypeID  int64
	Rows        []fitPreviewRow
	MissingData int // closure skills without SDE meta (left out on create)
	AlreadyMet  int // skills the character already satisfies
	ToTrain     int
}

type fitPreviewRow struct {
	Skill   string
	SkillID int64
	Level   string // roman required level
	Status  string // "trained" | "in queue" | "to train" | "no data"
}

// ---------------------------------------------------------------------------
// Handlers.
// ---------------------------------------------------------------------------

func (app *plans) handleSkillPlans(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := &PageData{ShellData: app.deps.PageShell(ctx)}

	userID := app.deps.UserID(ctx)
	if userID == 0 {
		app.deps.Render(ctx, w, http.StatusOK, "skillplans.html", data)
		return
	}
	_, active, links, err := app.deps.PickCharacter(ctx, r, "/skills/plans")
	if err != nil {
		logging.Errorf("skill plans: list characters: %v", err)
		data.Error = "Could not load skill plans; check the server log."
		app.deps.Render(ctx, w, http.StatusOK, "skillplans.html", data)
		return
	}
	if links == nil {
		app.deps.Render(ctx, w, http.StatusOK, "skillplans.html", data)
		return
	}
	data.SkillsChars = links
	app.deps.SkillsViewOpened(ctx, userID, active.CharacterID)

	view := &skillPlansView{CharacterID: active.CharacterID, CharacterName: active.Name}
	data.SkillPlans = view

	if n, err := app.queries.CountSDESkillMeta(ctx); err != nil || n == 0 {
		if err != nil {
			logging.Errorf("skill plans: count skill meta: %v", err)
		}
		view.GraphWarming = true
		app.deps.Render(ctx, w, http.StatusOK, "skillplans.html", data)
		return
	}

	plans, err := app.queries.ListSkillPlans(ctx, db.ListSkillPlansParams{UserID: userID, CharacterID: active.CharacterID})
	if err != nil {
		logging.Errorf("skill plans: list for character %d: %v", active.CharacterID, err)
		data.Error = "Could not load skill plans; check the server log."
		app.deps.Render(ctx, w, http.StatusOK, "skillplans.html", data)
		return
	}
	// One build environment for the whole page: the plan details
	// below read the items listed here, share one skill graph, and
	// load the character's training snapshots once (planBuildEnv).
	env := newPlanBuildEnv()
	all := make([]skillPlanSummary, 0, len(plans))
	for _, p := range plans {
		items, err := env.itemsFor(app, ctx, p.ID)
		if err != nil {
			logging.Errorf("skill plans: items for plan %d: %v", p.ID, err)
		}
		all = append(all, skillPlanSummary{
			ID: p.ID, Name: p.Name, Items: len(items), Character: p.CharacterID,
		})
	}

	// Selected plan: ?plan= wins, else the first plan.
	var selected *db.SkillPlan
	want, _ := strconv.ParseInt(r.URL.Query().Get("plan"), 10, 64)
	if want > 0 {
		if p, err := app.queries.GetSkillPlan(ctx, db.GetSkillPlanParams{ID: want, UserID: userID}); err == nil && p.CharacterID == active.CharacterID {
			pp := p
			selected = &pp
		}
	}
	if selected == nil && len(plans) > 0 {
		p := plans[0]
		selected = &p
	}
	view.PlanPicked = selected != nil && want > 0 && selected.ID == want
	if selected != nil {
		view.Plan = app.buildPlanDetailEnv(ctx, env, active, *selected)
		view.Plan.ConfirmDelete = r.URL.Query().Get("confirm") == "delete"
	}

	// The picker: every plan with what is left to train in it, narrowed by
	// its search (?pq=) when the page is loaded without JavaScript; with
	// it the same search filters the list as it is typed.
	for i := range all {
		p := &all[i]
		p.Selected = selected != nil && p.ID == selected.ID
		switch {
		case p.Selected:
			p.Meta = view.Plan.Meta()
		case p.Items == 0:
			p.Meta = (&skillPlanDetail{}).Meta()
		case i < planListTimedMax:
			p.Meta = app.buildPlanDetailEnv(ctx, env, active, plans[i]).Meta()
		default:
			p.Meta = humanize.Plural(p.Items, "skill")
		}
	}
	view.PlanTotal = len(all)
	view.PlanQuery = strings.TrimSpace(r.URL.Query().Get("pq"))
	for _, p := range all {
		if view.PlanQuery == "" || strings.Contains(strings.ToLower(p.Name), strings.ToLower(view.PlanQuery)) {
			view.Plans = append(view.Plans, p)
		}
	}

	// Editor skill search (only meaningful with a plan selected).
	view.SearchQuery = strings.TrimSpace(r.URL.Query().Get("q"))
	if view.SearchQuery != "" && selected != nil {
		hits, err := app.queries.SearchSDESkills(ctx, db.SearchSDESkillsParams{Lower: view.SearchQuery, Lower_2: view.SearchQuery})
		if err == nil && len(hits) == 0 {
			if fix, ok := app.deps.CorrectSearch(view.SearchQuery); ok {
				if hits, err = app.queries.SearchSDESkills(ctx, db.SearchSDESkillsParams{Lower: fix, Lower_2: fix}); err == nil && len(hits) > 0 {
					view.SearchFix = fix
				}
			}
		}
		if err != nil {
			logging.Errorf("skill plans: search %q: %v", view.SearchQuery, err)
		}
		searchGraph := env.graphFor(app, ctx)
		cl := env.charLoad(app, ctx, active.CharacterID)
		ct, trainingLoaded := cl.ct, cl.loaded
		for _, hit := range hits {
			trained := 0
			if trainingLoaded {
				trained = trainedLevel(searchGraph, ct, hit.TypeID)
			}
			row := skillSearchRow{
				SkillID: hit.TypeID, Name: hit.Name, Rank: humanize.Rank(hit.Rank),
				Squares: module.SkillLevels{Trained: trained}.Boxes(),
				// Only the levels above what is trained: those are what a
				// plan is for. V is the usual goal, so it starts selected.
				Levels: levelOptions(trained+1, 5),
			}
			view.SearchResults = append(view.SearchResults, row)
		}
	}

	app.deps.Render(ctx, w, http.StatusOK, "skillplans.html", data)
}

// Meta is a computed plan's line in the picker's list: its skills and
// what is left to train.
func (d *skillPlanDetail) Meta() string {
	meta := humanize.Plural(d.Count, "skill")
	switch {
	case d.Count == 0:
		return meta + " · empty"
	case d.TotalTime != "":
		return meta + " · " + d.TotalTime + " left"
	case len(d.Rows) == 0:
		return meta + " · all trained"
	}
	return meta
}

// ---------------------------------------------------------------------------
// Per-request build environment. One skill plans render computes
// a detail per plan (the selected plan plus the picker's timed
// summaries); the reads behind a detail are the same for every
// plan of the character, so the environment carries them across
// the details of one request:
//
//   - the SDE skill graph, built at most once;
//   - each plan's items, queried at most once (a failed query is
//     NOT cached: the caller logs it, and a later detail in the
//     same request asks again, as the page's own passes each did
//     before they shared);
//   - each character's training snapshots, decoded at most once,
//     and the attributes snapshot probe behind them.
//
// Everything cached is a straight read of stored state, so
// sharing changes only how often the reads repeat, never what a
// detail computes.
// ---------------------------------------------------------------------------

type planBuildEnv struct {
	graph *module.SDESkillGraph
	items map[int64][]db.SkillPlanItem
	chars map[int64]*planCharLoad
}

// planCharLoad is one character's training snapshots as
// loadCharTraining returns them, plus the attributes probe
// (attrsOK, valid once probed), which buildPlanDetail only makes
// when the skills snapshot loaded.
type planCharLoad struct {
	ct       skillplan.CharTraining
	rawAttrs esi.Attributes
	loaded   bool
	attrsOK  bool
	probed   bool
}

func newPlanBuildEnv() *planBuildEnv {
	return &planBuildEnv{
		items: make(map[int64][]db.SkillPlanItem),
		chars: make(map[int64]*planCharLoad),
	}
}

func (env *planBuildEnv) graphFor(app *plans, ctx context.Context) *module.SDESkillGraph {
	if env.graph == nil {
		env.graph = module.NewSDESkillGraph(ctx, app.queries, "skill plans")
	}
	return env.graph
}

func (env *planBuildEnv) itemsFor(app *plans, ctx context.Context, planID int64) ([]db.SkillPlanItem, error) {
	if items, ok := env.items[planID]; ok {
		return items, nil
	}
	items, err := app.queries.ListSkillPlanItems(ctx, planID)
	if err != nil {
		return nil, err
	}
	env.items[planID] = items
	return items, nil
}

func (env *planBuildEnv) charLoad(app *plans, ctx context.Context, characterID int64) *planCharLoad {
	if cl, ok := env.chars[characterID]; ok {
		return cl
	}
	ct, rawAttrs, loaded := app.loadCharTraining(ctx, characterID)
	cl := &planCharLoad{ct: ct, rawAttrs: rawAttrs, loaded: loaded}
	env.chars[characterID] = cl
	return cl
}

// attrsLoaded probes the attributes snapshot at most once per
// character per request.
func (env *planBuildEnv) attrsLoaded(app *plans, ctx context.Context, cl *planCharLoad, characterID int64) bool {
	if !cl.probed {
		cl.attrsOK = app.characterAttrsLoaded(ctx, characterID)
		cl.probed = true
	}
	return cl.attrsOK
}

// buildPlanDetail computes one plan against the character's
// current training state and shapes it for the editor.
func (app *plans) buildPlanDetail(ctx context.Context, ch db.Character, plan db.SkillPlan) *skillPlanDetail {
	return app.buildPlanDetailEnv(ctx, newPlanBuildEnv(), ch, plan)
}

// buildPlanDetailEnv is buildPlanDetail against a shared
// per-request environment (see planBuildEnv).
func (app *plans) buildPlanDetailEnv(ctx context.Context, env *planBuildEnv, ch db.Character, plan db.SkillPlan) *skillPlanDetail {
	detail := &skillPlanDetail{ID: plan.ID, Name: plan.Name}

	items, err := env.itemsFor(app, ctx, plan.ID)
	if err != nil {
		logging.Errorf("skill plans: items for plan %d: %v", plan.ID, err)
		return detail
	}

	graph := env.graphFor(app, ctx)
	cl := env.charLoad(app, ctx, ch.CharacterID)
	ct, rawAttrs, skillsLoaded := cl.ct, cl.rawAttrs, cl.loaded
	attrs, attrsKnown := module.SkillAttrs(rawAttrs, skillsLoaded && env.attrsLoaded(app, ctx, cl, ch.CharacterID))

	targets := make([]skillplan.Target, 0, len(items))
	for _, item := range items {
		targets = append(targets, skillplan.Target{
			SkillID: item.SkillTypeID,
			Level:   int(item.TargetLevel),
			Intent:  int(item.Position),
		})
	}

	now := time.Now()
	outcome := skillplan.Compute(graph, targets, ct, attrs, now)
	if !skillsLoaded {
		// Without the skills snapshot every step would read as
		// from-scratch; say so instead of presenting fiction.
		detail.AttrsNote = "Skill data for this character is still syncing. Training times will settle after the first sync."
	}

	// Names for items, steps, drops, unknowns.
	ids := make([]int64, 0, len(items)+len(outcome.Steps))
	for _, item := range items {
		ids = append(ids, item.SkillTypeID)
	}
	for _, s := range outcome.Steps {
		ids = append(ids, s.SkillID)
	}
	for _, d := range outcome.Dropped {
		ids = append(ids, d.SkillID)
	}
	ids = append(ids, outcome.Unknown...)
	names := app.typeNames(ctx, ids)

	detail.Count = len(items)

	// What each plan skill needs (transitively): which prerequisite row is
	// for which skill, which moves a prerequisite rules out, and the lowest
	// level each can be planned to.
	needs := make(map[int64]map[int64]int, len(items))
	neededBy := make(map[int64][]string)
	type floor struct {
		level int
		by    string
	}
	floors := make(map[int64]floor)
	for _, item := range items {
		name := nameOrID(names, item.SkillTypeID)
		needs[item.SkillTypeID] = prerequisites(graph, item.SkillTypeID)
		for pre, level := range needs[item.SkillTypeID] {
			neededBy[pre] = append(neededBy[pre], name)
			if level > floors[pre].level {
				floors[pre] = floor{level, name}
			}
		}
	}

	// The plan's own skills, in the order they train: each one's
	// neighbours are what a move up or down trades places with. A plan
	// skill is the plan's even when an earlier skill also needs it (the
	// computation files that one under prerequisites), so membership of
	// the plan, not that flag, decides which rows can be moved.
	inPlan := make(map[int64]bool, len(items))
	for _, item := range items {
		inPlan[item.SkillTypeID] = true
	}
	var order []int64
	for _, s := range outcome.Steps {
		if inPlan[s.SkillID] {
			order = append(order, s.SkillID)
		}
	}
	detail.order = order
	slot := make(map[int64]int, len(order))
	for i, id := range order {
		slot[id] = i
	}

	for _, s := range outcome.Steps {
		row := skillPlanRow{
			SkillID: s.SkillID,
			Skill:   nameOrID(names, s.SkillID),
			Direct:  inPlan[s.SkillID],
			Squares: module.SkillLevels{Trained: min(trainedLevel(graph, ct, s.SkillID), s.FromLevel), Queued: s.FromLevel, Planned: s.ToLevel}.Boxes(),
			To:      esi.RomanLevel(s.ToLevel),
			SP:      esi.FormatInt(s.SPRemaining),
			Time:    humanize.Duration(time.Duration(s.Seconds * float64(time.Second))),
			Finish:  humanize.Moment(s.Finish),
		}
		if !row.Direct {
			row.NeededBy = neededByText(neededBy[s.SkillID])
		} else {
			lowest := s.FromLevel + 1
			if need := floors[s.SkillID]; need.level > lowest {
				lowest, row.Floor = need.level, fmt.Sprintf("%s needs it at %s", need.by, esi.RomanLevel(need.level))
			}
			if lowest < 5 {
				row.Levels = levelOptions(lowest, s.ToLevel)
			}
			i := slot[s.SkillID]
			switch {
			case i == 0:
				row.UpWhy = "it is already first"
			case needs[s.SkillID][order[i-1]] > 0:
				row.UpWhy = fmt.Sprintf("%s has to be trained before it", nameOrID(names, order[i-1]))
			default:
				row.CanUp = true
			}
			switch {
			case i == len(order)-1:
				row.DownWhy = "it is already last"
			case needs[order[i+1]][s.SkillID] > 0:
				row.DownWhy = fmt.Sprintf("%s needs it first", nameOrID(names, order[i+1]))
			default:
				row.CanDown = true
			}
		}
		detail.Rows = append(detail.Rows, row)
	}
	// Plan skills the character already has to their target: no timing,
	// full boxes, and still removable. Found from the plan's own items,
	// not the computation's dropped list, which leaves out a plan skill
	// that another skill also needs.
	stepped := make(map[int64]bool, len(outcome.Steps))
	for _, s := range outcome.Steps {
		stepped[s.SkillID] = true
	}
	unknown := make(map[int64]bool, len(outcome.Unknown))
	for _, id := range outcome.Unknown {
		unknown[id] = true
		detail.Unknown = append(detail.Unknown, nameOrID(names, id))
	}
	dropped := make(map[int64]skillplan.DroppedTarget, len(outcome.Dropped))
	for _, d := range outcome.Dropped {
		dropped[d.SkillID] = d
	}
	for _, item := range items {
		if stepped[item.SkillTypeID] || unknown[item.SkillTypeID] {
			continue
		}
		level, note := int(item.TargetLevel), "already trained"
		if d, ok := dropped[item.SkillTypeID]; ok {
			level, note = d.Level, d.Reason
		}
		detail.Covered = append(detail.Covered, skillPlanRow{
			SkillID: item.SkillTypeID,
			Skill:   nameOrID(names, item.SkillTypeID),
			Direct:  true,
			Covered: true,
			Squares: module.SkillLevels{Trained: min(trainedLevel(graph, ct, item.SkillTypeID), level), Queued: level}.Boxes(),
			To:      esi.RomanLevel(level),
			Note:    note,
		})
	}

	if len(outcome.Steps) > 0 {
		detail.TotalSP = esi.FormatInt(outcome.TotalSP)
		detail.TotalTime = humanize.Duration(time.Duration(outcome.TotalSecond * float64(time.Second)))
		detail.Timeline = buildTimeline(outcome, now, detail.Rows, detail.TotalTime)
		detail.Finish = humanize.Moment(outcome.Steps[len(outcome.Steps)-1].Finish)
		detail.EVEText = eveImportText(outcome.Steps, names)
		if queue := outcome.StartsAt.Sub(now); queue > 0 {
			detail.StartsNote = fmt.Sprintf("Your current queue trains first. It takes %s and ends %s, and the plan starts then.",
				humanize.Duration(queue), humanize.Moment(outcome.StartsAt))
		} else {
			detail.StartsNote = "Your queue is empty, so the plan starts now."
		}
	}
	if attrsKnown {
		detail.AttrsLine = fmt.Sprintf("Your attributes: Charisma %d · Intelligence %d · Memory %d · Perception %d · Willpower %d",
			attrs.Charisma, attrs.Intelligence, attrs.Memory, attrs.Perception, attrs.Willpower)
		advice := skillplan.AdviseRemap(graph, outcome.Steps, attrs)
		rv := &remapView{
			CurrentLine: spreadLine(advice.Current),
			BestLine:    spreadLine(advice.Best),
			CurrentTime: humanize.Duration(time.Duration(advice.CurSeconds * float64(time.Second))),
			BestTime:    humanize.Duration(time.Duration(advice.BestSeconds * float64(time.Second))),
		}
		if advice.Best != advice.Current && advice.BestSeconds < advice.CurSeconds {
			saving := advice.CurSeconds - advice.BestSeconds
			rv.Saving = humanize.Duration(time.Duration(saving * float64(time.Second)))
		}
		if rawAttrs.BonusRemaps != nil {
			rv.BonusNote = humanize.Plural(*rawAttrs.BonusRemaps, "bonus remap") + " available"
		}
		detail.Remap = rv
	} else if detail.AttrsNote == "" {
		detail.AttrsNote = "Attributes are still syncing. Until they arrive, training times assume a flat 20-point spread."
	}
	if ct.Unallocated > 0 {
		detail.UnallocatedNote = fmt.Sprintf("You have %s unallocated SP that could cover part of this plan.", esi.FormatInt(ct.Unallocated))
	}
	return detail
}

// spreadLine renders one attribute spread compactly.
func spreadLine(a skillplan.AttrSet) string {
	return fmt.Sprintf("Cha %d · Int %d · Mem %d · Per %d · Wil %d",
		a.Charisma, a.Intelligence, a.Memory, a.Perception, a.Willpower)
}

// ---------------------------------------------------------------------------
// POST handlers. All verify plan ownership against the session
// user and redirect back to the relevant page.
// ---------------------------------------------------------------------------

func skillPlansRedirect(w http.ResponseWriter, r *http.Request, characterID, planID int64) {
	url := fmt.Sprintf("/skills/plans?character=%d", characterID)
	if planID > 0 {
		url += fmt.Sprintf("&plan=%d", planID)
	}
	http.Redirect(w, r, url, http.StatusSeeOther)
}

// ownedPlan loads a plan the session user owns for the character.
func (app *plans) ownedPlan(ctx context.Context, userID, characterID, planID int64) (db.SkillPlan, bool) {
	plan, err := app.queries.GetSkillPlan(ctx, db.GetSkillPlanParams{ID: planID, UserID: userID})
	if err != nil || plan.CharacterID != characterID {
		return db.SkillPlan{}, false
	}
	return plan, true
}

func (app *plans) handleSkillPlanCreate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.deps.UserID(ctx)
	if err := r.ParseForm(); err != nil || userID == 0 {
		http.Redirect(w, r, "/skills/plans", http.StatusSeeOther)
		return
	}
	characterID, _ := strconv.ParseInt(r.FormValue("character"), 10, 64)
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		name = "Untitled plan"
	}
	name = module.Clip(name, 80)
	if !app.userOwnsCharacter(ctx, userID, characterID) {
		http.Redirect(w, r, "/skills/plans", http.StatusSeeOther)
		return
	}
	plan, err := app.queries.CreateSkillPlan(ctx, db.CreateSkillPlanParams{
		UserID:      userID,
		CharacterID: characterID,
		Name:        name,
		CreatedAt:   time.Now().UTC(),
	})
	if err != nil {
		logging.Errorf("skill plans: create for character %d: %v", characterID, err)
		http.Redirect(w, r, "/skills/plans", http.StatusSeeOther)
		return
	}
	skillPlansRedirect(w, r, characterID, plan.ID)
}

// userOwnsCharacter reports whether the character belongs to the
// user (plans are only ever made for one's own characters).
func (app *plans) userOwnsCharacter(ctx context.Context, userID, characterID int64) bool {
	characters, err := app.queries.ListCharactersByUser(ctx, userID)
	if err != nil {
		return false
	}
	for _, ch := range characters {
		if ch.CharacterID == characterID {
			return true
		}
	}
	return false
}

func (app *plans) handleSkillPlanItemAdd(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.deps.UserID(ctx)
	if err := r.ParseForm(); err != nil || userID == 0 {
		http.Redirect(w, r, "/skills/plans", http.StatusSeeOther)
		return
	}
	characterID, _ := strconv.ParseInt(r.FormValue("character"), 10, 64)
	planID, _ := strconv.ParseInt(r.FormValue("plan"), 10, 64)
	skillID, _ := strconv.ParseInt(r.FormValue("skill"), 10, 64)
	level, _ := strconv.Atoi(r.FormValue("level"))
	if _, ok := app.ownedPlan(ctx, userID, characterID, planID); !ok || skillID <= 0 {
		skillPlansRedirect(w, r, characterID, 0)
		return
	}
	level = min(max(level, 1), 5)
	// Only real skills can enter a plan (the browser/editor search
	// only offers them; a crafted POST gets the same answer).
	addGraph := module.NewSDESkillGraph(ctx, app.queries, "skill plans")
	if _, ok := addGraph.Meta(skillID); !ok {
		skillPlansRedirect(w, r, characterID, planID)
		return
	}
	// A skill the character has already trained to this level is done:
	// it does not go in a plan, and the lower levels it would need are
	// done too.
	trained := 0
	if ct, _, loaded := app.loadCharTraining(ctx, characterID); loaded {
		trained = trainedLevel(addGraph, ct, skillID)
	}
	if level <= trained {
		names := app.typeNames(ctx, []int64{skillID})
		app.deps.Flash(ctx, fmt.Sprintf("%s is already trained to %s on this character, so it is not added. Pick a higher level to plan.",
			nameOrID(names, skillID), esi.RomanLevel(trained)))
		skillPlansRedirect(w, r, characterID, planID)
		return
	}
	// A plan holds one target per skill, and the levels below it are
	// implied (the computation trains them on the way), so adding a skill
	// that is already planned to this level or higher changes nothing:
	// say so rather than quietly lowering the target.
	existingItems, _ := app.queries.ListSkillPlanItems(ctx, planID)
	for _, item := range existingItems {
		if item.SkillTypeID == skillID && int(item.TargetLevel) >= level {
			names := app.typeNames(ctx, []int64{skillID})
			app.deps.Flash(ctx, fmt.Sprintf("%s is already in this plan to %s.",
				nameOrID(names, skillID), esi.RomanLevel(int(item.TargetLevel))))
			skillPlansRedirect(w, r, characterID, planID)
			return
		}
	}

	pos, err := app.queries.NextSkillPlanPosition(ctx, planID)
	if err != nil {
		logging.Errorf("skill plans: next position for plan %d: %v", planID, err)
		skillPlansRedirect(w, r, characterID, planID)
		return
	}
	if err := app.queries.UpsertSkillPlanItem(ctx, db.UpsertSkillPlanItemParams{
		PlanID: planID, SkillTypeID: skillID, TargetLevel: int64(level), Position: pos,
	}); err != nil {
		logging.Errorf("skill plans: add skill %d to plan %d: %v", skillID, planID, err)
	}
	if r.FormValue("return") == "character" {
		http.Redirect(w, r, fmt.Sprintf("/character/?character=%d#browse", characterID), http.StatusSeeOther)
		return
	}
	skillPlansRedirect(w, r, characterID, planID)
}

// handleSkillPlanItemsAddBulk saves the character page's staged
// plan into a chosen plan in one post: the items field carries
// comma-joined "skill:level" pairs. Each item gets the single
// add's guards (a real skill, not already trained to the level,
// not already planned at the level or higher); the rest are
// reported in the flash rather than failing the batch.
func (app *plans) handleSkillPlanItemsAddBulk(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.deps.UserID(ctx)
	if err := r.ParseForm(); err != nil || userID == 0 {
		http.Redirect(w, r, "/skills/plans", http.StatusSeeOther)
		return
	}
	characterID, _ := strconv.ParseInt(r.FormValue("character"), 10, 64)
	planID, _ := strconv.ParseInt(r.FormValue("plan"), 10, 64)
	back := fmt.Sprintf("/character/?character=%d&plan=%d", characterID, planID)
	plan, ok := app.ownedPlan(ctx, userID, characterID, planID)
	if !ok {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	type staged struct {
		id    int64
		level int
	}
	var want []staged
	seen := map[int64]int{}
	for part := range strings.SplitSeq(r.FormValue("items"), ",") {
		idText, levelText, ok := strings.Cut(part, ":")
		if !ok {
			continue
		}
		id, err1 := strconv.ParseInt(idText, 10, 64)
		level, err2 := strconv.Atoi(levelText)
		if err1 != nil || err2 != nil || id <= 0 || level < 1 || level > 5 {
			continue
		}
		if prev, dup := seen[id]; dup {
			if level > want[prev].level {
				want[prev].level = level
			}
			continue
		}
		seen[id] = len(want)
		want = append(want, staged{id: id, level: level})
	}
	if len(want) == 0 {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	graph := module.NewSDESkillGraph(ctx, app.queries, "skill plans")
	ct, _, loaded := app.loadCharTraining(ctx, characterID)
	existing, _ := app.queries.ListSkillPlanItems(ctx, planID)
	existingLevel := map[int64]int64{}
	for _, item := range existing {
		existingLevel[item.SkillTypeID] = item.TargetLevel
	}
	nextPos, err := app.queries.NextSkillPlanPosition(ctx, planID)
	if err != nil {
		logging.Errorf("skill plans: next position for plan %d: %v", planID, err)
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	var ids, levels, positions []int64
	skipped := 0
	for _, it := range want {
		if _, ok := graph.Meta(it.id); !ok {
			skipped++
			continue
		}
		if loaded && it.level <= trainedLevel(graph, ct, it.id) {
			skipped++
			continue
		}
		if existingLevel[it.id] >= int64(it.level) {
			skipped++
			continue
		}
		ids = append(ids, it.id)
		levels = append(levels, int64(it.level))
		positions = append(positions, nextPos)
		nextPos++
	}
	if len(ids) > 0 {
		if err := app.queries.UpsertSkillPlanItems(ctx, db.UpsertSkillPlanItemsParams{
			PlanID: planID, SkillTypeIds: ids, TargetLevels: levels, Positions: positions,
		}); err != nil {
			logging.Errorf("skill plans: bulk add to plan %d: %v", planID, err)
		}
	}
	plural := "s"
	if len(ids) == 1 {
		plural = ""
	}
	switch {
	case len(ids) == 0:
		app.deps.Flash(ctx, fmt.Sprintf("Nothing new to save: every staged skill is already trained or already in %s.", plan.Name))
	case skipped > 0:
		app.deps.Flash(ctx, fmt.Sprintf("Saved %d staged skill%s to %s; %d skipped as already trained or planned.", len(ids), plural, plan.Name, skipped))
	default:
		app.deps.Flash(ctx, fmt.Sprintf("Saved %d staged skill%s to %s.", len(ids), plural, plan.Name))
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// planEditRequest is what the in-place edit endpoints (level, move, remove) have
// in common: the signed-in user, the character and a plan they own.
type planEditRequest struct {
	userID      int64
	characterID int64
	plan        db.SkillPlan
	skillID     int64
}

// planEditFromRequest reads and checks an edit request. ok is false when
// the response has been written (nothing to edit: a redirect, or a 404
// for the in-place caller).
func (app *plans) planEditFromRequest(w http.ResponseWriter, r *http.Request) (req planEditRequest, ok bool) {
	ctx := r.Context()
	req.userID = app.deps.UserID(ctx)
	if err := r.ParseForm(); err != nil || req.userID == 0 {
		if module.FromScript(r) {
			http.Error(w, "not signed in", http.StatusUnauthorized)
			return req, false
		}
		http.Redirect(w, r, "/skills/plans", http.StatusSeeOther)
		return req, false
	}
	req.characterID, _ = strconv.ParseInt(r.FormValue("character"), 10, 64)
	planID, _ := strconv.ParseInt(r.FormValue("plan"), 10, 64)
	req.skillID, _ = strconv.ParseInt(r.FormValue("skill"), 10, 64)
	plan, owned := app.ownedPlan(ctx, req.userID, req.characterID, planID)
	if !owned || req.skillID <= 0 {
		if module.FromScript(r) {
			http.Error(w, "no such plan", http.StatusNotFound)
			return req, false
		}
		skillPlansRedirect(w, r, req.characterID, planID)
		return req, false
	}
	req.plan = plan
	return req, true
}

// planEdited answers an edit: the refreshed editor for the in-place
// caller (409 with the reason shown inside it when refused), or a
// redirect back to the page with the reason as a flash message.
func (app *plans) planEdited(w http.ResponseWriter, r *http.Request, req planEditRequest, refusal string) {
	ctx := r.Context()
	if !module.FromScript(r) {
		if refusal != "" {
			app.deps.Flash(ctx, refusal)
		}
		skillPlansRedirect(w, r, req.characterID, req.plan.ID)
		return
	}
	view := &skillPlansView{
		CharacterID: req.characterID,
		Plan:        app.buildPlanDetail(ctx, db.Character{CharacterID: req.characterID}, req.plan),
		Message:     refusal,
	}
	status := http.StatusOK
	if refusal != "" {
		status = http.StatusConflict
	}
	app.deps.RenderFragmentStatus(w, status, "skillplans.html", "plan-body", view)
}

func (app *plans) handleSkillPlanItemRemove(w http.ResponseWriter, r *http.Request) {
	req, ok := app.planEditFromRequest(w, r)
	if !ok {
		return
	}
	if err := app.queries.DeleteSkillPlanItem(r.Context(), db.DeleteSkillPlanItemParams{PlanID: req.plan.ID, SkillTypeID: req.skillID}); err != nil {
		logging.Errorf("skill plans: remove skill %d from plan %d: %v", req.skillID, req.plan.ID, err)
	}
	app.planEdited(w, r, req, "")
}

func (app *plans) handleSkillPlanItemLevel(w http.ResponseWriter, r *http.Request) {
	req, ok := app.planEditFromRequest(w, r)
	if !ok {
		return
	}
	app.planEdited(w, r, req, app.setPlanLevel(r.Context(), req.plan, req.skillID, r.FormValue("level")))
}

// setPlanLevel plans one of the plan's own skills to another of the levels
// its row offers. It returns why it could not, or "" once it is saved.
func (app *plans) setPlanLevel(ctx context.Context, plan db.SkillPlan, skillID int64, level string) string {
	row := app.buildPlanDetail(ctx, db.Character{CharacterID: plan.CharacterID}, plan).ownRow(skillID)
	if row == nil {
		return "That skill is not waiting to be trained, so its level stays as it is."
	}
	if !row.Levels.Has(level) {
		if row.Floor != "" {
			return fmt.Sprintf("%s can't be planned to that level: %s.", row.Skill, row.Floor)
		}
		return fmt.Sprintf("%s can't be planned to that level.", row.Skill)
	}
	target, _ := strconv.ParseInt(level, 10, 64)
	if err := app.queries.SetSkillPlanItemLevel(ctx, db.SetSkillPlanItemLevelParams{PlanID: plan.ID, SkillTypeID: skillID, TargetLevel: target}); err != nil {
		logging.Errorf("skill plans: set skill %d in plan %d to level %d: %v", skillID, plan.ID, target, err)
		return "Could not save the level; check the server log."
	}
	return ""
}

func (app *plans) handleSkillPlanItemMove(w http.ResponseWriter, r *http.Request) {
	req, ok := app.planEditFromRequest(w, r)
	if !ok {
		return
	}
	app.planEdited(w, r, req, app.movePlanSkill(r.Context(), req.plan, req.skillID, r.FormValue("dir")))
}

// movePlanSkill moves one of the plan's own skills a place earlier
// (dir "up") or later ("down") in the order it trains. It returns why it
// could not, or "" once the plan is reordered.
//
// The order a plan trains in is computed (prerequisites first, then by
// each skill's position), so a skill cannot pass one it depends on or
// that depends on it, and trading positions with a neighbour is not
// enough when prerequisites sit between them. The move is made on the
// computed order and the positions are renumbered to match, which the
// computation then reproduces.
func (app *plans) movePlanSkill(ctx context.Context, plan db.SkillPlan, skillID int64, dir string) string {
	if dir != "up" && dir != "down" {
		return "Pick a direction to move it."
	}
	detail := app.buildPlanDetail(ctx, db.Character{CharacterID: plan.CharacterID}, plan)
	row := detail.ownRow(skillID)
	if row == nil {
		return "That skill is not waiting to be trained, so there is nothing to move."
	}
	at := slices.Index(detail.order, skillID)
	if at < 0 {
		return "That skill is not in this plan."
	}
	to := at - 1
	if dir == "down" {
		to = at + 1
	}
	if (dir == "up" && !row.CanUp) || (dir == "down" && !row.CanDown) {
		why := row.UpWhy
		if dir == "down" {
			why = row.DownWhy
		}
		return fmt.Sprintf("%s can't move %s: %s.", row.Skill, map[string]string{"up": "earlier", "down": "later"}[dir], why)
	}

	items, err := app.queries.ListSkillPlanItems(ctx, plan.ID)
	if err != nil {
		logging.Errorf("skill plans: items for plan %d: %v", plan.ID, err)
		return "Could not reorder the plan; check the server log."
	}
	desired := slices.Clone(detail.order)
	desired[at], desired[to] = desired[to], desired[at]
	// Skills with nothing left to train are not in the order: they keep
	// their places after the rest.
	for _, item := range items {
		if !slices.Contains(desired, item.SkillTypeID) {
			desired = append(desired, item.SkillTypeID)
		}
	}
	current := make(map[int64]int64, len(items))
	for _, item := range items {
		current[item.SkillTypeID] = item.Position
	}
	for pos, id := range desired {
		if current[id] == int64(pos) {
			continue
		}
		if err := app.queries.UpdateSkillPlanItemPosition(ctx, db.UpdateSkillPlanItemPositionParams{
			Position: int64(pos), PlanID: plan.ID, SkillTypeID: id,
		}); err != nil {
			logging.Errorf("skill plans: reposition skill %d in plan %d: %v", id, plan.ID, err)
			return "Could not reorder the plan; check the server log."
		}
	}
	return ""
}

func (app *plans) handleSkillPlanDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.deps.UserID(ctx)
	if err := r.ParseForm(); err != nil || userID == 0 {
		http.Redirect(w, r, "/skills/plans", http.StatusSeeOther)
		return
	}
	characterID, _ := strconv.ParseInt(r.FormValue("character"), 10, 64)
	planID, _ := strconv.ParseInt(r.FormValue("plan"), 10, 64)
	if _, ok := app.ownedPlan(ctx, userID, characterID, planID); ok {
		if err := app.queries.DeleteSkillPlan(ctx, db.DeleteSkillPlanParams{ID: planID, UserID: userID}); err != nil {
			logging.Errorf("skill plans: delete plan %d: %v", planID, err)
		}
	}
	skillPlansRedirect(w, r, characterID, 0)
}

// createPlanWithItems makes a plan and fills it, returning its ID.
func (app *plans) createPlanWithItems(ctx context.Context, userID, characterID int64, name string, targets []skillplan.Target) (int64, error) {
	plan, err := app.queries.CreateSkillPlan(ctx, db.CreateSkillPlanParams{
		UserID:      userID,
		CharacterID: characterID,
		Name:        name,
		CreatedAt:   time.Now().UTC(),
	})
	if err != nil {
		return 0, err
	}
	for i, t := range targets {
		if err := app.queries.UpsertSkillPlanItem(ctx, db.UpsertSkillPlanItemParams{
			PlanID: plan.ID, SkillTypeID: t.SkillID, TargetLevel: int64(t.Level), Position: int64(i + 1),
		}); err != nil {
			return plan.ID, err
		}
	}
	return plan.ID, nil
}

// uniquePlanName finds a free plan name for the character by
// numbering duplicates ("Loki", "Loki (2)", …).
func (app *plans) uniquePlanName(ctx context.Context, userID, characterID int64, base string) string {
	plans, err := app.queries.ListSkillPlans(ctx, db.ListSkillPlansParams{UserID: userID, CharacterID: characterID})
	if err != nil {
		return base
	}
	taken := make(map[string]bool, len(plans))
	for _, p := range plans {
		taken[p.Name] = true
	}
	if !taken[base] {
		return base
	}
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s (%d)", base, i)
		if !taken[candidate] {
			return candidate
		}
	}
}

// ---------------------------------------------------------------------------
// Plan from fit: preview the skill closure of a saved fitting,
// then create on confirm. The closure always recomputes from the
// fitting snapshot server-side, the posted form only names the
// fitting, never the skill list.
// ---------------------------------------------------------------------------

// loadFitting finds one saved fitting of the character from its
// snapshot.
func (app *plans) loadFitting(ctx context.Context, characterID, fittingID int64) (esi.Fitting, bool) {
	var fittings esi.Fittings
	if !app.deps.LoadSnapshot(ctx, characterID, esi.SnapFittings, &fittings) {
		return esi.Fitting{}, false
	}
	for _, f := range fittings {
		if f.FittingID == fittingID {
			return f, true
		}
	}
	return esi.Fitting{}, false
}

// loadLocalFitting loads one of the user's EveSynapse fits as an
// ESI-shaped fitting, so the preview and plan creation treat both
// fit sources the same from here on. The closure only reads type
// IDs, so the document's items carry no slot flags. Drafts are
// workbench scratch, never a plan source.
func (app *plans) loadLocalFitting(ctx context.Context, userID, localID int64) (esi.Fitting, bool) {
	row, err := app.queries.GetLocalFitting(ctx, db.GetLocalFittingParams{ID: localID, UserID: userID})
	if err != nil || row.IsDraft {
		return esi.Fitting{}, false
	}
	var doc fitview.FitDoc
	if err := json.Unmarshal([]byte(row.ItemsJson), &doc); err != nil {
		return esi.Fitting{}, false
	}
	fit := esi.Fitting{FittingID: row.ID, Name: row.Name, ShipTypeID: row.ShipTypeID}
	for _, it := range doc.Items {
		fit.Items = append(fit.Items, esi.FittingItem{TypeID: it.TypeID, Quantity: int64(it.Qty)})
	}
	return fit, true
}

// fitClosureTargets computes a fitting's skill closure plus the
// per-skill status against the character (for the preview).
func (app *plans) fitClosureTargets(ctx context.Context, ch db.Character, fit esi.Fitting) (targets []skillplan.Target, preview *fitPreview) {
	graph := module.NewSDESkillGraph(ctx, app.queries, "skill plans")
	typeIDs := []int64{fit.ShipTypeID}
	seen := map[int64]bool{fit.ShipTypeID: true}
	for _, item := range fit.Items {
		if !seen[item.TypeID] {
			seen[item.TypeID] = true
			typeIDs = append(typeIDs, item.TypeID)
		}
	}
	targets = skillplan.FitSkillClosure(graph, typeIDs)

	ct, _, _ := app.loadCharTraining(ctx, ch.CharacterID)
	names := app.typeNames(ctx, append(typeIDs, func() []int64 {
		ids := make([]int64, 0, len(targets))
		for _, t := range targets {
			ids = append(ids, t.SkillID)
		}
		return ids
	}()...))

	preview = &fitPreview{
		FittingID:  fit.FittingID,
		FitName:    fit.Name,
		ShipName:   nameOrID(names, fit.ShipTypeID),
		ShipTypeID: fit.ShipTypeID,
	}
	for _, t := range targets {
		row := fitPreviewRow{Skill: nameOrID(names, t.SkillID), SkillID: t.SkillID, Level: esi.RomanLevel(t.Level)}
		meta, hasMeta := graph.Meta(t.SkillID)
		switch {
		case !hasMeta:
			row.Status = "no data"
			preview.MissingData++
		default:
			trained := skillplan.LevelForSP(meta.Rank, ct.SP[t.SkillID])
			switch {
			case trained >= t.Level:
				row.Status = "trained"
				preview.AlreadyMet++
			case ct.QueuedTo[t.SkillID] >= t.Level:
				row.Status = "in queue"
				preview.AlreadyMet++
			default:
				row.Status = "to train"
				preview.ToTrain++
			}
		}
		preview.Rows = append(preview.Rows, row)
	}
	return targets, preview
}

func (app *plans) handleSkillPlanFitPreview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := &PageData{ShellData: app.deps.PageShell(ctx)}
	userID := app.deps.UserID(ctx)
	if userID == 0 {
		app.deps.Render(ctx, w, http.StatusOK, "skillplans.html", data)
		return
	}
	_, active, links, err := app.deps.PickCharacter(ctx, r, "/skills/plans/fit")
	if err != nil || links == nil {
		if err != nil {
			logging.Errorf("skill plans: fit preview characters: %v", err)
			data.Error = "Could not load fittings; check the server log."
		}
		app.deps.Render(ctx, w, http.StatusOK, "skillplans.html", data)
		return
	}
	data.SkillsChars = links
	view := &skillPlansView{CharacterID: active.CharacterID, CharacterName: active.Name}
	data.SkillPlans = view

	fittingID, _ := strconv.ParseInt(r.URL.Query().Get("fitting"), 10, 64)
	localID, _ := strconv.ParseInt(r.URL.Query().Get("local"), 10, 64)
	var fit esi.Fitting
	var ok bool
	if localID > 0 {
		fit, ok = app.loadLocalFitting(ctx, userID, localID)
	} else {
		fit, ok = app.loadFitting(ctx, active.CharacterID, fittingID)
	}
	if !ok {
		if localID > 0 {
			data.Error = "That fitting isn't one of your EveSynapse fits."
		} else {
			data.Error = "That fitting isn't in this character's saved fittings (or they haven't synced yet)."
		}
		app.deps.Render(ctx, w, http.StatusOK, "skillplans.html", data)
		return
	}
	_, preview := app.fitClosureTargets(ctx, active, fit)
	preview.LocalID = localID
	view.FitPreview = preview
	app.deps.Render(ctx, w, http.StatusOK, "skillplans.html", data)
}

func (app *plans) handleSkillPlanFromFit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.deps.UserID(ctx)
	if err := r.ParseForm(); err != nil || userID == 0 {
		http.Redirect(w, r, "/fittings/", http.StatusSeeOther)
		return
	}
	characterID, _ := strconv.ParseInt(r.FormValue("character"), 10, 64)
	fittingID, _ := strconv.ParseInt(r.FormValue("fitting"), 10, 64)
	localID, _ := strconv.ParseInt(r.FormValue("local"), 10, 64)
	if !app.userOwnsCharacter(ctx, userID, characterID) {
		skillPlansRedirect(w, r, characterID, 0)
		return
	}
	characters, err := app.queries.ListCharactersByUser(ctx, userID)
	if err != nil {
		skillPlansRedirect(w, r, characterID, 0)
		return
	}
	var active *db.Character
	for i, ch := range characters {
		if ch.CharacterID == characterID {
			active = &characters[i]
			break
		}
	}
	if active == nil {
		skillPlansRedirect(w, r, characterID, 0)
		return
	}
	var fit esi.Fitting
	var ok bool
	if localID > 0 {
		fit, ok = app.loadLocalFitting(ctx, userID, localID)
	} else {
		fit, ok = app.loadFitting(ctx, characterID, fittingID)
	}
	if !ok {
		http.Redirect(w, r, "/fittings/", http.StatusSeeOther)
		return
	}
	targets, preview := app.fitClosureTargets(ctx, *active, fit)

	// Skills with no SDE meta can't be trained against the graph;
	// leave them out (the preview said so openly).
	graph := module.NewSDESkillGraph(ctx, app.queries, "skill plans")
	kept := targets[:0]
	for _, t := range targets {
		if _, ok := graph.Meta(t.SkillID); ok {
			kept = append(kept, t)
		}
	}
	// Skills the character has already trained to the level the fit
	// needs are done; the plan holds only what is left.
	fitTotal := len(kept)
	kept, skipped, _ := app.untrainedTargets(ctx, characterID, graph, kept)
	if len(kept) == 0 && fitTotal > 0 {
		app.deps.Flash(ctx, "This character already has every skill this fit needs, so there is nothing to plan.")
		skillPlansRedirect(w, r, characterID, 0)
		return
	}
	if len(skipped) > 0 {
		app.deps.Flash(ctx, fmt.Sprintf("Plan created without the %d skill(s) already trained: %s.", len(skipped), strings.Join(skipped, ", ")))
	}
	base := strings.TrimSpace(fit.Name)
	if base == "" {
		base = preview.ShipName
	}
	name := app.uniquePlanName(ctx, userID, characterID, "Fit: "+base)
	planID, err := app.createPlanWithItems(ctx, userID, characterID, name, kept)
	if err != nil {
		logging.Errorf("skill plans: create from fit %d for character %d: %v", fit.FittingID, characterID, err)
		skillPlansRedirect(w, r, characterID, 0)
		return
	}
	skillPlansRedirect(w, r, characterID, planID)
}

// trainedLevel is the level the character has trained a skill to: from
// its trained skill points and rank, not counting queued levels. 0 when
// it is untrained or the skill has no data.
func trainedLevel(graph skillplan.Graph, ct skillplan.CharTraining, skillID int64) int {
	meta, ok := graph.Meta(skillID)
	if !ok {
		return 0
	}
	return skillplan.LevelForSP(meta.Rank, ct.SP[skillID])
}

// untrainedTargets drops the targets the character has already trained
// to (or past): a plan is for what is left to learn, and a skill that is
// done does not belong in one. skipped says what was left out, as
// "Name level" strings. With no skills snapshot yet there is nothing to
// compare against, so every target stays and known is false.
func (app *plans) untrainedTargets(ctx context.Context, characterID int64, graph skillplan.Graph, targets []skillplan.Target) (kept []skillplan.Target, skipped []string, known bool) {
	ct, _, loaded := app.loadCharTraining(ctx, characterID)
	if !loaded {
		return targets, nil, false
	}
	ids := make([]int64, 0, len(targets))
	for _, t := range targets {
		ids = append(ids, t.SkillID)
	}
	names := app.typeNames(ctx, ids)
	for _, t := range targets {
		if trainedLevel(graph, ct, t.SkillID) >= t.Level {
			skipped = append(skipped, fmt.Sprintf("%s %s", nameOrID(names, t.SkillID), esi.RomanLevel(t.Level)))
			continue
		}
		kept = append(kept, t)
	}
	return kept, skipped, true
}

// prerequisites is every skill a skill needs, directly or through other
// skills (not the skill itself), with the level it is needed at. A
// requirement cycle in the data ends the walk instead of looping.
func prerequisites(graph skillplan.Graph, skillID int64) map[int64]int {
	out := make(map[int64]int)
	var walk func(id int64)
	walk = func(id int64) {
		for _, req := range graph.Requirements(id) {
			if req.SkillID == skillID {
				continue
			}
			_, walked := out[req.SkillID]
			out[req.SkillID] = max(out[req.SkillID], req.Level)
			if !walked {
				walk(req.SkillID)
			}
		}
	}
	walk(skillID)
	return out
}

// neededByText says what a prerequisite row is for: "for Beta Skill",
// or "for Beta Skill, Gamma Skill +2".
func neededByText(names []string) string {
	switch {
	case len(names) == 0:
		return ""
	case len(names) <= 2:
		return "for " + strings.Join(names, ", ")
	default:
		return fmt.Sprintf("for %s +%d", strings.Join(names[:2], ", "), len(names)-2)
	}
}

// eveImportText writes the plan's training order the way the game's
// skill plan import reads it from the clipboard: one line a level,
// "Skill Name 4", prerequisites in their place. ESI has no way to
// write a skill queue, so this is how a plan reaches the game.
func eveImportText(steps []skillplan.Step, names map[int64]string) string {
	var b strings.Builder
	for _, s := range steps {
		for lv := s.FromLevel + 1; lv <= s.ToLevel; lv++ {
			fmt.Fprintf(&b, "%s %d\n", nameOrID(names, s.SkillID), lv)
		}
	}
	return b.String()
}
