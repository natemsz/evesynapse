package app

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
)

// The My Jobs page: every industry job across the characters in
// scope, read from each character's stored job snapshot, with the
// facilities they run in, each pilot's slot use against the slots
// their skills give them, and one job open in the inspector.

// Slot classes: the three job queues EVE counts separately.
const (
	slotManufacturing = iota
	slotScience
	slotReactions
)

// jobSlotClass is the queue a job's activity uses.
func jobSlotClass(activityID int64) int {
	switch activityID {
	case 1:
		return slotManufacturing
	case 9, 11:
		return slotReactions
	default:
		return slotScience
	}
}

// The skills that add slots: base one of each, plus a slot per level
// of the skill and of its advanced version.
var slotSkills = [3][2]int64{
	slotManufacturing: {3387, 24625},  // Mass Production, Advanced Mass Production
	slotScience:       {3406, 24624},  // Laboratory Operation, Advanced Laboratory Operation
	slotReactions:     {45748, 45749}, // Mass Reactions, Advanced Mass Reactions
}

// slotMaxFor is the slots a pilot's skills give each queue, from
// their trained skills by id at the level the bonuses run at.
func slotMaxFor(levels map[int64]int) [3]int {
	var m [3]int
	for c, ids := range slotSkills {
		m[c] = 1 + levels[ids[0]] + levels[ids[1]]
	}
	return m
}

// slotsUsed counts the jobs holding a slot in each queue at now.
func slotsUsed(jobs []esi.IndustryJob, now time.Time) [3]int {
	var u [3]int
	for _, j := range jobs {
		if jobOccupiesSlot(jobState(j, now)) {
			u[jobSlotClass(j.ActivityID)]++
		}
	}
	return u
}

// jobActivityTabs are the activity filters, in EVE's own order.
var jobActivityTabs = []struct {
	key, label string
	ids        []int64
}{
	{"manufacturing", "Manufacturing", []int64{1}},
	{"me", "ME research", []int64{4}},
	{"te", "TE research", []int64{3}},
	{"copying", "Copying", []int64{5}},
	{"invention", "Invention", []int64{8}},
	{"reverse", "Reverse engineering", []int64{7}},
	{"reactions", "Reactions", []int64{9, 11}},
}

// jobStateTabs are the state filters.
var jobStateTabs = []struct{ key, label string }{
	{"active", "Running"},
	{"ready", "Ready to deliver"},
	{"paused", "Paused"},
	{"delivered", "Delivered"},
	{"ended", "Cancelled or reverted"},
}

// jobState folds ESI's status and the clock into one of the state
// filter keys: an active job whose end has passed is ready.
func jobState(j esi.IndustryJob, now time.Time) string {
	switch j.Status {
	case "active":
		if t, err := time.Parse(time.RFC3339, j.EndDate); err == nil && !t.After(now) {
			return "ready"
		}
		return "active"
	case "ready", "paused", "delivered":
		return j.Status
	default:
		return "ended"
	}
}

// jobOccupiesSlot: a job holds its slot until it is delivered.
func jobOccupiesSlot(state string) bool {
	return state == "active" || state == "ready" || state == "paused"
}

// countedOption is a filter's option with how many jobs it holds.
func countedOption(value, label string, n int, picked string) module.Option {
	return module.Option{Value: value, Label: fmt.Sprintf("%s (%s)", label, esi.FormatInt(int64(n))), Selected: value == picked}
}

// figureTile is one figure of the split card a list opens with (the
// "figure" part).
type figureTile struct {
	Label string
	Value string
	Sub   string
	Href  string // where it leads: the list it filters, one thing on it
	On    bool   // its filter is in force
	Tone  string // the class that colors the figure: "todo", "km-stat-ok"
	Until string // RFC3339: the note counts down to it
	Step  bool   // on a narrow page it opens the list, a console's next step
}

// filters makes the tile a filter: a press sets it to value, or clears it
// when that is the one in force.
func (t figureTile) filters(current, value string, href func(string) string) figureTile {
	if t.On = current == value; t.On {
		value = ""
	}
	t.Href = href(value)
	return t
}

type jobFacility struct {
	ID       int64
	Title    string
	Jobs     int
	Running  int
	Ready    int
	Closed   int // delivered or cancelled
	CostText string
	On       bool
}

type jobListRow struct {
	industryJobRow
	JobID     int64
	State     string
	StateText string
	Href      string
	On        bool
	// The list names a job by what it makes.
	Name, Icon, EndRaw string
	Quantity           string // the runs installed
	Succeeded          string // "3 of 10 succeeded", once delivered
	Invents            bool   // the blueprint it works from is not the one it makes
}

type jobInspector struct {
	Row         jobListRow
	Start       string
	End         string
	EndRaw      string // RFC3339, for the countdown
	Duration    string
	ProgressPct string // 0 to 100, one decimal: the bar's width in a 100-unit SVG
	Progress    string // "62%"
	Licensed    string
	Successful  string
	Probability string
	BlueprintAt module.PlaceRef
	OutputAt    module.PlaceRef
	CloseHref   string
	// ReplanHref opens a reaction job's formula in the Reaction
	// Planner at the same runs; empty for other jobs or when the
	// Reactions module is not built in.
	ReplanHref string
}

type jobsView struct {
	Selector   assetScopeSelector
	Warming    []string // characters whose job snapshot has not landed
	Notes      []string // "Name: why the jobs are missing" (a missing scope, a refused fetch)
	Tiles      []figureTile
	Facilities []jobFacility
	Activities []module.Option
	States     []module.Option
	Rows       []jobListRow // the list view's table
	Cut        int
	Any        bool // any jobs at all in scope, before the filters
	Board      *jobBoard
}

type jobsQuery struct {
	scope    charScope
	activity string
	state    string
	facility int64
	job      int64
	span     string // jobSpans
	view     string // "" the timeline, "list" the table
	text     string // the search
	pilots   string // the pilots unfolded: ids, "all", "none", "" for the page's own choice
}

func (q jobsQuery) href(mut map[string]string) string {
	v := url.Values{}
	v.Set("scope", q.scope.param())
	v.Set("activity", q.activity)
	v.Set("state", q.state)
	if q.facility != 0 {
		v.Set("facility", strconv.FormatInt(q.facility, 10))
	}
	if q.job != 0 {
		v.Set("job", strconv.FormatInt(q.job, 10))
	}
	v.Set("span", q.span)
	v.Set("view", q.view)
	v.Set("q", q.text)
	v.Set("pilots", q.pilots)
	for k, val := range mut {
		v.Set(k, val)
	}
	return withQuery("/industry/jobs/", v)
}

type scopedJob struct {
	esi.IndustryJob
	owner db.Character
	state string
}

// buildJobsView reads the jobs and skills of every character in
// scope (one stored snapshot each) and shapes the page: the figures and
// filters here, the timeline and the open job in industry_jobs_board.go.
func (app *Application) buildJobsView(ctx context.Context, r *http.Request, characters []db.Character) *jobsView {
	q := r.URL.Query()
	jq := jobsQuery{scope: parseCharScope(q.Get("scope"), characters)}
	jq.activity = q.Get("activity")
	jq.state = q.Get("state")
	jq.facility, _ = strconv.ParseInt(q.Get("facility"), 10, 64)
	jq.job, _ = strconv.ParseInt(q.Get("job"), 10, 64)
	jq.readBoard(q)

	view := &jobsView{}
	view.Selector = buildScopeSelector(characters, jq.scope, func(scope string) string {
		return jobsQuery{scope: parseCharScope(scope, characters), activity: jq.activity, state: jq.state}.href(nil)
	})

	now := time.Now()
	var all []scopedJob
	var slotMax = map[int64][3]int{}
	var slotKnown = map[int64]bool{}
	var scoped []db.Character
	for _, ch := range characters {
		if !jq.scope.has(ch.CharacterID) {
			continue
		}
		scoped = append(scoped, ch)
		var jobs esi.IndustryJobs
		if st := app.EconSection(ctx, ch.CharacterID, esi.SnapIndustryJobs, &jobs); !st.Loaded {
			if st.Note != "" {
				view.Notes = append(view.Notes, ch.Name+": "+st.Note)
			} else {
				view.Warming = append(view.Warming, ch.Name)
			}
		}
		for _, j := range jobs {
			all = append(all, scopedJob{IndustryJob: j, owner: ch, state: jobState(j, now)})
		}
		var skills esi.Skills
		if app.LoadSnapshot(ctx, ch.CharacterID, esi.SnapSkills, &skills) {
			levels := map[int64]int{}
			for _, s := range skills.Skills {
				levels[s.SkillID] = s.ActiveSkillLevel
			}
			slotMax[ch.CharacterID] = slotMaxFor(levels)
			slotKnown[ch.CharacterID] = true
		}
	}
	view.Any = len(all) > 0

	// Tiles: what is running against the slots, what is ready, what
	// installs cost over 30 days, and the next job to finish.
	running, ready, slots, slotsKnown := 0, 0, 0, true
	var cost30 float64
	var next *scopedJob
	for i := range all {
		j := &all[i]
		switch j.state {
		case "active":
			running++
			if t, err := time.Parse(time.RFC3339, j.EndDate); err == nil {
				if next == nil || t.Before(jobTime(next.EndDate)) {
					next = j
				}
			}
		case "ready":
			ready++
		}
		if t, err := time.Parse(time.RFC3339, j.StartDate); err == nil && now.Sub(t) <= 30*24*time.Hour {
			cost30 += j.Cost
		}
	}
	for _, ch := range scoped {
		if !slotKnown[ch.CharacterID] {
			slotsKnown = false
			continue
		}
		m := slotMax[ch.CharacterID]
		slots += m[0] + m[1] + m[2]
	}
	runSub := "no slot data yet"
	if slots > 0 {
		runSub = fmt.Sprintf("of %d slots", slots)
		if !slotsKnown {
			runSub += " known so far"
		}
	}
	byState := func(state string) string { return jq.href(map[string]string{"state": state, "job": ""}) }
	view.Tiles = []figureTile{
		figureTile{Label: "Running", Value: strconv.Itoa(running), Sub: runSub}.filters(jq.state, "active", byState),
		figureTile{Label: "Ready to deliver", Value: strconv.Itoa(ready), Sub: "finished, waiting for delivery", Tone: map[bool]string{true: "todo", false: ""}[ready > 0]}.filters(jq.state, "ready", byState),
		{Label: "Install cost, 30 days", Value: humanize.ISKCompact(cost30) + " ISK", Sub: "jobs started in the last 30 days"},
	}
	if next != nil {
		name := app.typeNameOrID(ctx, next.ProductTypeID)
		if next.ProductTypeID == 0 {
			name = app.typeNameOrID(ctx, next.BlueprintTypeID)
		}
		view.Tiles = append(view.Tiles, figureTile{Label: "Next to finish", Value: name, Sub: next.owner.Name + ", " + humanize.MomentOf(next.EndDate), Until: next.EndDate,
			Href: jq.href(map[string]string{"job": strconv.FormatInt(next.JobID, 10)})})
	}

	// Facilities, busiest first.
	byFac := map[int64]*jobFacility{}
	var facOrder []int64
	for _, j := range all {
		id := j.FacilityID
		if id == 0 {
			id = j.StationID
		}
		f := byFac[id]
		if f == nil {
			f = &jobFacility{ID: id, Title: app.EconLocationTitle(ctx, id)}
			byFac[id] = f
			facOrder = append(facOrder, id)
		}
		f.Jobs++
		switch j.state {
		case "active":
			f.Running++
		case "ready":
			f.Ready++
		}
		if !jobOccupiesSlot(j.state) {
			f.Closed++
		}
	}
	facCost := map[int64]float64{}
	for _, j := range all {
		id := j.FacilityID
		if id == 0 {
			id = j.StationID
		}
		facCost[id] += j.Cost
	}
	sort.SliceStable(facOrder, func(a, b int) bool {
		fa, fb := byFac[facOrder[a]], byFac[facOrder[b]]
		if fa.Running+fa.Ready != fb.Running+fb.Ready {
			return fa.Running+fa.Ready > fb.Running+fb.Ready
		}
		return fa.Jobs > fb.Jobs
	})
	for _, id := range facOrder {
		f := byFac[id]
		f.CostText = humanize.ISKCompact(facCost[id])
		f.On = id != 0 && jq.facility == id
		view.Facilities = append(view.Facilities, *f)
	}

	// Filters, counted over the facility's jobs (or all of them).
	inFacility := func(j scopedJob) bool {
		if jq.facility == 0 {
			return true
		}
		id := j.FacilityID
		if id == 0 {
			id = j.StationID
		}
		return id == jq.facility
	}
	activityOf := func(id int64) string {
		for _, t := range jobActivityTabs {
			if slices.Contains(t.ids, id) {
				return t.key
			}
		}
		return ""
	}
	matches := app.jobMatcher(ctx, jq.text)
	actCount, stateCount := map[string]int{}, map[string]int{}
	facTotal := 0
	for _, j := range all {
		if !inFacility(j) || !matches(j) {
			continue
		}
		facTotal++
		actCount[activityOf(j.ActivityID)]++
		stateCount[j.state]++
	}
	view.Activities = append(view.Activities, countedOption("", "All activities", facTotal, jq.activity))
	for _, t := range jobActivityTabs {
		if actCount[t.key] == 0 && jq.activity != t.key {
			continue
		}
		view.Activities = append(view.Activities, countedOption(t.key, t.label, actCount[t.key], jq.activity))
	}
	view.States = append(view.States, countedOption("", "All states", facTotal, jq.state))
	for _, t := range jobStateTabs {
		if stateCount[t.key] == 0 && jq.state != t.key {
			continue
		}
		view.States = append(view.States, countedOption(t.key, t.label, stateCount[t.key], jq.state))
	}

	// The list: filtered, running and ready first by end, then the
	// rest most recently ended first.
	var picked []scopedJob
	for _, j := range all {
		if !inFacility(j) || !matches(j) || (jq.activity != "" && activityOf(j.ActivityID) != jq.activity) || (jq.state != "" && j.state != jq.state) {
			continue
		}
		picked = append(picked, j)
	}
	rank := map[string]int{"ready": 0, "active": 1, "paused": 2, "delivered": 3, "ended": 4}
	sort.SliceStable(picked, func(a, b int) bool {
		ra, rb := rank[picked[a].state], rank[picked[b].state]
		if ra != rb {
			return ra < rb
		}
		ea, eb := jobTime(picked[a].EndDate), jobTime(picked[b].EndDate)
		if ra <= 2 {
			return ea.Before(eb)
		}
		return ea.After(eb)
	})
	stateText := map[string]string{}
	for _, t := range jobStateTabs {
		stateText[t.key] = t.label
	}
	stateText["active"] = "Running"
	stateText["ready"] = "Ready"
	view.Board = app.buildJobBoard(ctx, jq, all, picked, scoped, slotMax, slotKnown, stateText, now)
	if jq.view != jobViewList {
		return view
	}
	if view.Board.Open != nil {
		jq.job = view.Board.Open.Row.JobID
	}
	if len(picked) > maxIndustryRows {
		view.Cut = len(picked) - maxIndustryRows
		picked = picked[:maxIndustryRows]
	}
	for _, j := range picked {
		row := jobListRow{industryJobRow: app.jobRow(ctx, j.IndustryJob), JobID: j.JobID, State: j.state, StateText: stateText[j.state]}
		row.Href = jq.href(map[string]string{"job": strconv.FormatInt(j.JobID, 10)})
		row.On = j.JobID == jq.job
		row.Name, row.Icon, row.EndRaw = row.Product, jobIcon(j.IndustryJob, 64), j.EndDate
		if row.Name == "" {
			row.Name = row.Blueprint
		}
		row.Quantity = esi.FormatInt(j.Runs)
		row.Invents = j.ActivityID == 7 || j.ActivityID == 8
		if j.SuccessfulRuns > 0 || j.Status == "delivered" {
			row.Succeeded = esi.FormatInt(j.SuccessfulRuns) + " of " + row.Quantity + " succeeded"
		}
		view.Rows = append(view.Rows, row)
	}
	return view
}

func jobTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

// jobRow shapes one job's list line.
func (app *Application) jobRow(ctx context.Context, j esi.IndustryJob) industryJobRow {
	row := industryJobRow{
		Activity:        industryActivityLabel(j.ActivityID),
		Blueprint:       app.typeNameOrID(ctx, j.BlueprintTypeID),
		BlueprintTypeID: j.BlueprintTypeID,
		ProductTypeID:   j.ProductTypeID,
		Installer:       app.DisplayCharacter(ctx, j.InstallerID),
		InstallerID:     j.InstallerID,
		Status:          module.HumanizeEnum(j.Status),
		Cost:            esi.FormatISK(j.Cost),
	}
	if j.ProductTypeID > 0 {
		row.Product = app.typeNameOrID(ctx, j.ProductTypeID)
	}
	facilityID := j.FacilityID
	if facilityID == 0 {
		facilityID = j.StationID
	}
	if facilityID > 0 {
		row.Facility = app.LinkPlace(ctx, facilityID, app.EconLocationTitle(ctx, facilityID))
	}
	if j.SuccessfulRuns > 0 || j.Status == "delivered" {
		row.Runs = fmt.Sprintf("%d / %s", j.SuccessfulRuns, esi.FormatInt(j.Runs))
	} else {
		row.Runs = esi.FormatInt(j.Runs)
	}
	row.Ends = humanize.Finish(j.EndDate)
	return row
}

func (app *Application) jobInspectorFor(ctx context.Context, j scopedJob, stateText, closeHref string, now time.Time) *jobInspector {
	in := &jobInspector{
		Row:       jobListRow{industryJobRow: app.jobRow(ctx, j.IndustryJob), JobID: j.JobID, State: j.state, StateText: stateText},
		Start:     humanize.MomentOf(j.StartDate),
		End:       humanize.MomentOf(j.EndDate),
		EndRaw:    j.EndDate,
		Duration:  humanize.Duration(time.Duration(j.Duration) * time.Second),
		CloseHref: closeHref,
	}
	start, end := jobTime(j.StartDate), jobTime(j.EndDate)
	if span := end.Sub(start); span > 0 {
		done := now.Sub(start)
		if j.state != "active" {
			done = span
		}
		pct := float64(done) / float64(span) * 100
		pct = min(max(pct, 0), 100)
		in.ProgressPct = strconv.FormatFloat(pct, 'f', 1, 64)
		in.Progress = strconv.Itoa(int(pct)) + "%"
	}
	if j.LicensedRuns > 0 && j.LicensedRuns != j.Runs {
		in.Licensed = esi.FormatInt(j.LicensedRuns)
	}
	if j.SuccessfulRuns > 0 {
		in.Successful = esi.FormatInt(j.SuccessfulRuns)
	}
	if j.Probability > 0 && j.ActivityID == 8 {
		in.Probability = strconv.Itoa(int(j.Probability*100+0.5)) + "%"
	}
	if j.BlueprintLocationID > 0 {
		in.BlueprintAt = app.LinkPlace(ctx, j.BlueprintLocationID, app.EconLocationTitle(ctx, j.BlueprintLocationID))
	}
	if j.OutputLocationID > 0 {
		in.OutputAt = app.LinkPlace(ctx, j.OutputLocationID, app.EconLocationTitle(ctx, j.OutputLocationID))
	}
	if (j.ActivityID == 9 || j.ActivityID == 11) && j.ProductTypeID > 0 && app.ModuleEnabled("reactions") {
		in.ReplanHref = "/industry/reactions/plan/?target=" + strconv.FormatInt(j.ProductTypeID, 10) +
			"&mode=runs&runs=" + strconv.FormatInt(max(1, j.Runs), 10)
	}
	return in
}
