package app

import (
	"context"
	"sort"
	"strconv"
	"time"

	"evesynapse/internal/app/contracts"
	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

// The My Jobs page in the new style (ui_style.go): every open job laid
// out by pilot and queue against the clock, with one job always open
// beside it. It is built from the jobs buildJobsView already holds, plus
// one blueprint row and one stored price for the open job.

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
	Spans  []jobFilter
	Ticks  []jobTick
	Pilots []jobBoardPilot
	Open   *jobOpen
	// Asked: the address names the job, so a phone shows it alone.
	Asked bool
	Count int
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
	Idle     bool // no open job: the pilot is one line
}

// jobLane is one of a pilot's three queues.
type jobLane struct {
	Label, Class string
	Used, Max    int
	MaxKnown     bool
	Free         int
	Pips         []bool // one per slot, true when it is used
	Bars         []jobBar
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

// buildJobBoard lays the open jobs out. jobs are every job in scope at
// the chosen facility.
func (app *Application) buildJobBoard(ctx context.Context, jq jobsQuery, jobs []scopedJob, scoped []db.Character, slotMax map[int64][3]int, slotKnown map[int64]bool, stateText map[string]string, now time.Time) *jobBoard {
	b := &jobBoard{}
	span := jobSpans[0]
	for _, s := range jobSpans {
		if s.key == jq.span {
			span = s
		}
		b.Spans = append(b.Spans, jobFilter{Label: s.label, On: s.key == jq.span, Href: jq.href(map[string]string{"span": s.key})})
	}
	total := time.Duration(span.hours) * time.Hour
	b.Ticks = jobTicks(now, total, span.tick)

	bar := func(j scopedJob) jobBar {
		out := jobBar{JobID: j.JobID, Icon: jobIcon(j.IndustryJob, 64), State: j.state, Class: jobClasses[jobSlotClass(j.ActivityID)],
			Runs: "×" + esi.FormatInt(j.Runs), End: j.EndDate, EndText: formatFinish(j.EndDate), On: j.JobID == jq.job,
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

	// The open jobs, what needs a hand first: ready to deliver, then by
	// when they end.
	open := make([]scopedJob, 0, len(jobs))
	for _, j := range jobs {
		if jobOccupiesSlot(j.state) {
			open = append(open, j)
		}
	}
	sort.SliceStable(open, func(a, c int) bool {
		if ra, rc := open[a].state == "ready", open[c].state == "ready"; ra != rc {
			return ra
		}
		return jobTime(open[a].EndDate).Before(jobTime(open[c].EndDate))
	})
	b.Count = len(open)

	// The open job: the asked one, else the first that needs a hand.
	var chosen *scopedJob
	for i := range jobs {
		if jq.job != 0 && jobs[i].JobID == jq.job {
			chosen, b.Asked = &jobs[i], true
			break
		}
	}
	if chosen == nil && len(open) > 0 {
		chosen = &open[0]
		jq.job = chosen.JobID
	}

	type laneKey struct {
		pilot int64
		class int
	}
	lanes := map[laneKey][]jobBar{}
	for _, j := range open {
		k := laneKey{j.owner.CharacterID, jobSlotClass(j.ActivityID)}
		lanes[k] = append(lanes[k], bar(j))
	}
	for _, ch := range scoped {
		p := jobBoardPilot{Name: ch.Name, ID: ch.CharacterID, Portrait: portraitURL(ch.CharacterID, 64), Idle: true}
		for c, label := range [3]string{"Manufacturing", "Science", "Reactions"} {
			lane := jobLane{Label: label, Class: jobClasses[c], Bars: lanes[laneKey{ch.CharacterID, c}], MaxKnown: slotKnown[ch.CharacterID]}
			lane.Used = len(lane.Bars)
			if lane.MaxKnown {
				lane.Max = slotMax[ch.CharacterID][c]
				lane.Free = max(lane.Max-lane.Used, 0)
				lane.Pips = make([]bool, lane.Max)
				for i := range lane.Pips {
					lane.Pips[i] = i < lane.Used
				}
			}
			if lane.Used > 0 {
				p.Idle = false
			}
			p.Lanes = append(p.Lanes, lane)
		}
		b.Pilots = append(b.Pilots, p)
	}
	// Pilots with something running come first.
	sort.SliceStable(b.Pilots, func(a, c int) bool { return !b.Pilots[a].Idle && b.Pilots[c].Idle })

	if chosen != nil {
		b.Open = app.openJob(ctx, *chosen, open, jobs, bar, stateText, jq, now)
	}
	return b
}

// openJob is the side panel's job.
func (app *Application) openJob(ctx context.Context, j scopedJob, open, all []scopedJob, bar func(scopedJob) jobBar, stateText map[string]string, jq jobsQuery, now time.Time) *jobOpen {
	class := jobSlotClass(j.ActivityID)
	out := &jobOpen{
		jobInspector: app.jobInspectorFor(ctx, j, stateText[j.state], jq.href(map[string]string{"job": ""}), now),
		Icon:         jobIcon(j.IndustryJob, 128), Class: jobClasses[class],
		Queue: j.owner.Name + ", " + [3]string{"Manufacturing", "Science", "Reactions"}[class],
		Of:    len(open),
	}
	const nearby = 5
	for i, o := range open {
		if o.JobID == j.JobID {
			out.At = i + 1
			if i > 0 {
				out.PrevHref = jq.href(map[string]string{"job": strconv.FormatInt(open[i-1].JobID, 10)})
			}
			if i+1 < len(open) {
				out.NextHref = jq.href(map[string]string{"job": strconv.FormatInt(open[i+1].JobID, 10)})
			}
			continue
		}
		if o.owner.CharacterID == j.owner.CharacterID && jobSlotClass(o.ActivityID) == class && len(out.OnLine) < nearby {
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
		out.Each = iskCompact(p.AskBest)
		out.Worth = iskCompact(p.AskBest * float64(units))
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
		if left < 6 || left > 97 {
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
