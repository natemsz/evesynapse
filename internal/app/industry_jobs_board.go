package app

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/contracts"
	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
)

// The board of the My Jobs page: the jobs in one panel,
// either the open ones by pilot and queue against the clock or all of them
// in a list, with one job always open beside it. The search and the filters
// apply to both. It is built from the jobs buildJobsView already holds,
// plus one blueprint row and one stored price for the open job.

// jobViewList is the list's name in the address; the timeline has none.
const jobViewList = "list"

// jobBoardOpen is how many open jobs the timeline draws in full. With more
// than that every pilot is one line until asked for, so an account with
// twenty pilots still fits a screen or two.
const jobBoardOpen = 24

// readBoard takes the board's own parameters from the address.
func (q *jobsQuery) readBoard(v url.Values) {
	q.span = jobSpanKey(v.Get("span"))
	if v.Get("view") == jobViewList {
		q.view = jobViewList
	}
	q.text = strings.TrimSpace(v.Get("q"))
	if len(q.text) > 100 {
		q.text = strings.ToValidUTF8(q.text[:100], "")
	}
	switch p := v.Get("pilots"); p {
	case "", "all", "none":
		q.pilots = p
	default:
		var ids []string
		for id := range strings.SplitSeq(p, ",") {
			if _, err := strconv.ParseInt(id, 10, 64); err == nil {
				ids = append(ids, id)
			}
		}
		q.pilots = strings.Join(ids, ",")
	}
}

// filtered: the reader asked for some of the jobs only.
func (q jobsQuery) filtered() bool {
	return q.text != "" || q.facility != 0 || q.activity != "" || q.state != ""
}

// jobMatcher answers whether a job holds every word of the search: in its
// item, blueprint, pilot, facility or activity.
func (app *Application) jobMatcher(ctx context.Context, text string) func(scopedJob) bool {
	words := strings.Fields(strings.ToLower(text))
	if len(words) == 0 {
		return func(scopedJob) bool { return true }
	}
	types, places := map[int64]string{}, map[int64]string{}
	named := func(memo map[int64]string, id int64, name func(context.Context, int64) string) string {
		if id == 0 {
			return ""
		}
		if _, ok := memo[id]; !ok {
			memo[id] = strings.ToLower(name(ctx, id))
		}
		return memo[id]
	}
	return func(j scopedJob) bool {
		facility := j.FacilityID
		if facility == 0 {
			facility = j.StationID
		}
		hay := strings.Join([]string{
			named(types, j.ProductTypeID, app.typeNameOrID), named(types, j.BlueprintTypeID, app.typeNameOrID),
			named(places, facility, app.EconLocationTitle),
			strings.ToLower(j.owner.Name), strings.ToLower(industryActivityLabel(j.ActivityID)),
		}, "\n")
		for _, w := range words {
			if !strings.Contains(hay, w) {
				return false
			}
		}
		return true
	}
}

// jobSpans are the stretches of time the board can show, in hours.
var jobSpans = []struct {
	key, label string
	hours      int
	tick       int // hours between the axis marks
}{
	{"", "24 hours", 24, 4},
	{"72", "3 days", 72, 12},
	{"168", "7 days", 168, 24},
}

// jobSpanKey is the asked span when it is one the board offers.
func jobSpanKey(v string) string {
	for _, s := range jobSpans {
		if s.key == v {
			return v
		}
	}
	return ""
}

type jobBoard struct {
	List bool // the jobs as a list, not on the timeline
	// Count is the jobs in the view shown, Other those in the other one,
	// which ViewHref opens: the list has the delivered jobs too.
	Count, Other int
	ViewHref     string
	Spans        []module.NavLink
	Ticks        []jobTick
	Pilots       []jobBoardPilot
	Open         *jobOpen
	// Asked: the address names the job, so a phone shows it alone.
	Asked bool
	// Scope, View, Span and Text are what the search form sends back.
	Scope, View, Span, Text string
	Filters                 int    // how many of the three pickers are set
	ClearHref               string // set while a filter is on
	OpenAllHref             string // set while a pilot is folded and there is room
	FoldAllHref             string // set while a pilot is unfolded
	Closed                  int    // finished jobs that match, when no open one does
}

type jobTick struct {
	Left  float64
	Label string
	Day   bool // a new day starts here
}

type jobBoardPilot struct {
	Name     string
	ID       int64
	Portrait string
	Lanes    []jobLane
	Idle     bool // no open job: nothing to unfold
	Unfolded bool
	Href     string // folds or unfolds the pilot, "" when it is alone
	Ready    int
	Next     *jobBar // the next to finish
}

// jobLane is one of a pilot's three queues.
type jobLane struct {
	Label, Class string
	Used, Max    int
	MaxKnown     bool
	Free         int
	Pips         []bool // one per slot, true when it is used
	Bars         []jobBar
	Hidden       bool // the filters leave none of its jobs
}

type jobBar struct {
	JobID   int64
	Name    string
	Icon    string
	Runs    string
	State   string
	Class   string
	Href    string
	End     string // RFC3339, counted down on the page
	EndText string
	Width   float64 // percent of the span until it ends
	Done    float64 // percent finished
	Past    bool    // ends after the span
	On      bool
}

// jobOpen is the job in the side panel with what stands around it.
type jobOpen struct {
	*jobInspector
	Icon, Class      string
	Queue            string // "Sable Iversen, Science"
	At, Of           int    // its place among the open jobs, from 1
	PrevHref         string
	NextHref         string
	Back             string // the element the way back lands on
	OnLine, SameItem []jobBar
	Units            string // the output of the job
	Each, Worth      string // at Jita Best Sell
}

var jobClasses = [3]string{"m", "s", "r"}

// jobIcon is the picture of what a job is about: the item it makes, or
// the blueprint it works on.
func jobIcon(j esi.IndustryJob, size int) string {
	if jobMakesItems(j) {
		return contracts.TypeCategoryIconURL(j.ProductTypeID, 0, size)
	}
	id := j.BlueprintTypeID
	if j.ProductTypeID > 0 {
		id = j.ProductTypeID
	}
	return contracts.TypeCategoryIconURL(id, contracts.BlueprintCategoryID, size)
}

// jobMakesItems: manufacturing and reactions put items in a hangar; the
// rest work on blueprints.
func jobMakesItems(j esi.IndustryJob) bool {
	return j.ProductTypeID > 0 && jobSlotClass(j.ActivityID) != slotScience
}

// buildJobBoard lays the jobs out. all is every job in scope, picked those
// the filters leave: what is ready first, then by when they end.
func (app *Application) buildJobBoard(ctx context.Context, jq jobsQuery, all, picked []scopedJob, scoped []db.Character, slotMax map[int64][3]int, slotKnown map[int64]bool, stateText map[string]string, now time.Time) *jobBoard {
	b := &jobBoard{List: jq.view == jobViewList, Scope: jq.scope.param(), View: jq.view, Span: jq.span, Text: jq.text}
	if jq.filtered() {
		b.ClearHref = jq.href(map[string]string{"q": "", "facility": "", "activity": "", "state": "", "job": "", "pilots": ""})
	}
	for _, set := range []bool{jq.facility != 0, jq.activity != "", jq.state != ""} {
		if set {
			b.Filters++
		}
	}
	open := make([]scopedJob, 0, len(picked))
	for _, j := range picked {
		if jobOccupiesSlot(j.state) {
			open = append(open, j)
		}
	}
	if len(open) == 0 {
		b.Closed = len(picked)
	}

	span := jobSpans[0]
	for _, s := range jobSpans {
		if s.key == jq.span {
			span = s
		}
		b.Spans = append(b.Spans, module.NavLink{Label: s.label, Active: s.key == jq.span, Href: jq.href(map[string]string{"span": s.key})})
	}
	total := time.Duration(span.hours) * time.Hour

	// The open job: the asked one, else the first in view.
	inView, rest, other := open, picked, jobViewList
	if b.List {
		inView, rest, other = picked, open, ""
	}
	b.Count, b.Other, b.ViewHref = len(inView), len(rest), jq.href(map[string]string{"view": other})
	var chosen *scopedJob
	for i := range all {
		if jq.job != 0 && all[i].JobID == jq.job {
			chosen, b.Asked = &all[i], true
			break
		}
	}
	if chosen == nil && len(inView) > 0 {
		chosen = &inView[0]
	}
	var shown int64
	if chosen != nil {
		shown = chosen.JobID
	}

	bar := func(j scopedJob) jobBar {
		out := jobBar{JobID: j.JobID, Icon: jobIcon(j.IndustryJob, 64), State: j.state, Class: jobClasses[jobSlotClass(j.ActivityID)],
			Runs: "×" + esi.FormatInt(j.Runs), End: j.EndDate, EndText: humanize.MomentOf(j.EndDate), On: j.JobID == shown,
			Href: jq.href(map[string]string{"job": strconv.FormatInt(j.JobID, 10)})}
		id := j.ProductTypeID
		if id == 0 {
			id = j.BlueprintTypeID
		}
		out.Name = app.typeNameOrID(ctx, id)
		start, end := jobTime(j.StartDate), jobTime(j.EndDate)
		if j.state != "active" {
			out.Done = 100
			return out
		}
		out.Width = float64(end.Sub(now)) / float64(total) * 100
		if out.Width > 100 {
			out.Width, out.Past = 100, true
		}
		if whole := end.Sub(start); whole > 0 {
			out.Done = min(max(float64(now.Sub(start))/float64(whole)*100, 0), 100)
		}
		return out
	}
	if chosen != nil {
		b.Open = app.openJob(ctx, *chosen, inView, all, bar, stateText, jq, now)
	}
	if b.List {
		if b.Open != nil {
			b.Open.Back = "job-" + strconv.FormatInt(shown, 10)
		}
		return b
	}
	b.Ticks = jobTicks(now, total, span.tick)
	b.Pilots = jobPilots(jq, all, open, scoped, slotMax, slotKnown, bar)
	asked := map[string]bool{}
	for id := range strings.SplitSeq(jq.pilots, ",") {
		asked[id] = true
	}
	// Unfolded are the pilots asked for, or all of them while they fit, and
	// always the one whose job was asked for.
	for i := range b.Pilots {
		p := &b.Pilots[i]
		id := strconv.FormatInt(p.ID, 10)
		p.Unfolded = !p.Idle && (jq.pilots == "all" || (jq.pilots == "" && len(open) <= jobBoardOpen) || asked[id] || len(b.Pilots) == 1)
		if chosen == nil || chosen.owner.CharacterID != p.ID {
			continue
		}
		// Back from the job is the job again, or its pilot when that
		// folds up behind it.
		b.Open.Back = "pilot-" + id
		if p.Unfolded {
			b.Open.Back = "job-" + strconv.FormatInt(shown, 10)
		}
		p.Unfolded = p.Unfolded || b.Asked
	}
	if len(b.Pilots) > 1 {
		b.linkFolds(jq, chosen, len(open))
	}
	return b
}

// linkFolds gives every pilot with a job the address that folds or unfolds
// that pilot alone, and the board the ones that do it for all.
func (b *jobBoard) linkFolds(jq jobsQuery, chosen *scopedJob, open int) {
	folded, unfolded := 0, 0
	for i := range b.Pilots {
		p := &b.Pilots[i]
		if p.Idle {
			continue
		}
		var ids []string
		for _, o := range b.Pilots {
			if !o.Idle && o.Unfolded != (o.ID == p.ID) {
				ids = append(ids, strconv.FormatInt(o.ID, 10))
			}
		}
		mut := map[string]string{"pilots": "none"}
		if len(ids) > 0 {
			mut["pilots"] = strings.Join(ids, ",")
		}
		if p.Unfolded {
			unfolded++
			if b.Asked && chosen.owner.CharacterID == p.ID {
				mut["job"] = ""
			}
		} else {
			folded++
		}
		p.Href = jq.href(mut)
	}
	if folded > 0 && open <= maxIndustryRows {
		b.OpenAllHref = jq.href(map[string]string{"pilots": "all"})
	}
	if unfolded > 0 {
		b.FoldAllHref = jq.href(map[string]string{"pilots": "none", "job": ""})
	}
}

// jobPilots sorts the open jobs into each pilot's three queues. Slots are
// counted over every job in scope, so a filter never makes one look free.
func jobPilots(jq jobsQuery, all, open []scopedJob, scoped []db.Character, slotMax map[int64][3]int, slotKnown map[int64]bool, bar func(scopedJob) jobBar) []jobBoardPilot {
	type laneKey struct {
		pilot int64
		class int
	}
	used, lanes := map[laneKey]int{}, map[laneKey][]jobBar{}
	ready, next := map[int64]int{}, map[int64]*jobBar{}
	var order []int64 // the pilot whose job needs a hand first comes first
	seen := map[int64]bool{}
	for _, j := range all {
		if jobOccupiesSlot(j.state) {
			used[laneKey{j.owner.CharacterID, jobSlotClass(j.ActivityID)}]++
		}
	}
	for _, j := range open {
		id := j.owner.CharacterID
		if !seen[id] {
			seen[id] = true
			order = append(order, id)
		}
		line := bar(j)
		k := laneKey{id, jobSlotClass(j.ActivityID)}
		lanes[k] = append(lanes[k], line)
		if j.state == "ready" {
			ready[id]++
		} else if j.state == "active" && next[id] == nil {
			next[id] = &line
		}
	}
	names := map[int64]string{}
	for _, ch := range scoped {
		names[ch.CharacterID] = ch.Name
		// A pilot with nothing running comes last, and not at all while a
		// filter is on.
		if !seen[ch.CharacterID] && !jq.filtered() {
			order = append(order, ch.CharacterID)
		}
	}
	var out []jobBoardPilot
	for _, id := range order {
		p := jobBoardPilot{Name: names[id], ID: id, Portrait: portraitURL(id, 64), Idle: !seen[id], Ready: ready[id], Next: next[id]}
		for c, label := range [3]string{"Manufacturing", "Science", "Reactions"} {
			k := laneKey{id, c}
			lane := jobLane{Label: label, Class: jobClasses[c], Bars: lanes[k], Used: used[k], MaxKnown: slotKnown[id]}
			if lane.MaxKnown {
				lane.Max = slotMax[id][c]
				lane.Free = max(lane.Max-lane.Used, 0)
				lane.Pips = make([]bool, lane.Max)
				for i := range lane.Pips {
					lane.Pips[i] = i < lane.Used
				}
			}
			lane.Hidden = jq.filtered() && len(lane.Bars) == 0
			p.Lanes = append(p.Lanes, lane)
		}
		out = append(out, p)
	}
	return out
}

// openJob is the side panel's job; inView are the jobs its arrows step
// through.
func (app *Application) openJob(ctx context.Context, j scopedJob, inView, all []scopedJob, bar func(scopedJob) jobBar, stateText map[string]string, jq jobsQuery, now time.Time) *jobOpen {
	class := jobSlotClass(j.ActivityID)
	out := &jobOpen{
		jobInspector: app.jobInspectorFor(ctx, j, stateText[j.state], jq.href(map[string]string{"job": ""}), now),
		Icon:         jobIcon(j.IndustryJob, 128), Class: jobClasses[class],
		Queue: j.owner.Name + ", " + [3]string{"Manufacturing", "Science", "Reactions"}[class],
		Of:    len(inView),
	}
	const nearby = 5
	for i, o := range inView {
		if o.JobID != j.JobID {
			continue
		}
		out.At = i + 1
		if i > 0 {
			out.PrevHref = jq.href(map[string]string{"job": strconv.FormatInt(inView[i-1].JobID, 10)})
		}
		if i+1 < len(inView) {
			out.NextHref = jq.href(map[string]string{"job": strconv.FormatInt(inView[i+1].JobID, 10)})
		}
	}
	for _, o := range all {
		if o.JobID != j.JobID && jobOccupiesSlot(o.state) && o.owner.CharacterID == j.owner.CharacterID && jobSlotClass(o.ActivityID) == class && len(out.OnLine) < nearby {
			out.OnLine = append(out.OnLine, bar(o))
		}
	}
	for _, o := range all {
		if o.JobID != j.JobID && j.ProductTypeID > 0 && o.ProductTypeID == j.ProductTypeID && len(out.SameItem) < nearby {
			out.SameItem = append(out.SameItem, bar(o))
		}
	}
	if !jobMakesItems(j.IndustryJob) {
		return out
	}
	bp, err := app.queries.GetSDEBlueprint(ctx, j.BlueprintTypeID)
	if err != nil || bp.ProductTypeID != j.ProductTypeID || bp.ProductQuantity <= 0 {
		return out
	}
	units := j.Runs * bp.ProductQuantity
	out.Units = esi.FormatInt(units)
	if p, ok := app.GetItemPrice(ctx, module.TheForgeRegionID, j.ProductTypeID); ok && p.AskBest > 0 {
		out.Each = humanize.ISKCompact(p.AskBest)
		out.Worth = humanize.ISKCompact(p.AskBest * float64(units))
	}
	return out
}

// jobTicks are the axis marks: whole EVE hours, with the date where a
// day starts.
func jobTicks(now time.Time, total time.Duration, every int) []jobTick {
	now = now.UTC()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	var out []jobTick
	for t := day; t.Before(now.Add(total)); t = t.Add(time.Duration(every) * time.Hour) {
		left := float64(t.Sub(now)) / float64(total) * 100
		// A mark on top of "Now" or past the edge cannot be read.
		if left < 8 || left > 97 {
			continue
		}
		tick := jobTick{Left: left, Label: t.Format("15:04")}
		if t.Hour() == 0 {
			tick.Label, tick.Day = t.Format("2 Jan"), true
		}
		out = append(out, tick)
	}
	return out
}
