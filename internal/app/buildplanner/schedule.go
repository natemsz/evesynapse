package buildplanner

// Who does a plan's jobs, and when: the pilots with their slots and
// skills, the timeline their jobs make, and how far long ones are split
// over the slots.

import (
	"cmp"
	"context"
	"math"
	"net/url"
	"slices"
	"strconv"

	"evesynapse/internal/buildplan"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
	"evesynapse/internal/reactionplan"
)

// planPilot is one character a plan's jobs can go to.
type planPilot struct {
	Name    string
	Mfg, Rx int // manufacturing and reaction slots
	// Time is what the pilot's skills multiply a blueprint's job time by,
	// Able whether they are enough to run it.
	Time func(*buildplan.Blueprint) float64
	Able func(*buildplan.Blueprint) bool
}

// slots is how many jobs of a blueprint the pilot runs at once.
func (p planPilot) slots(bp *buildplan.Blueprint) int {
	if bp.Reaction {
		return p.Rx
	}
	return p.Mfg
}

// planCrew is the pilots a plan's jobs go to. The first is the plan's
// owner (planOwner), whose skills its job times start from.
type planCrew struct {
	Pilots []planPilot
	Split  bool // long jobs are split over the pilots' slots
	// TimeFactor is what the owner's skills (or the reader) multiply a
	// manufacturing job's time by.
	TimeFactor float64
	TimeNote   string
	// What the pilots' own skills give, which the settings go back to
	// when the reader empties a box.
	OwnSlots, OwnRxSlots int
	OwnTimeFactor        float64
}

// The most slots one pilot's box can be set to.
const planMaxSlots = 20

// MaxSlots and MaxRxSlots are the most the slot boxes take.
func (c planCrew) MaxSlots() int   { return planMaxSlots * len(c.Pilots) }
func (c planCrew) MaxRxSlots() int { return reactionplan.MaxSlotsPerCharacter * len(c.Pilots) }

// Slots and RxSlots are what the pilots have between them.
func (c planCrew) Slots() (n int) {
	for _, p := range c.Pilots {
		n += p.Mfg
	}
	return n
}

func (c planCrew) RxSlots() (n int) {
	for _, p := range c.Pilots {
		n += p.Rx
	}
	return n
}

// planCrewFor picks who does the jobs: the owner alone or, when long jobs
// are split, every character in the scope with skills on file. ?slots=
// and ?rslots= set the slots they have in all, ?timef= the time factor of
// each.
func (app *planner) planCrewFor(ctx context.Context, q url.Values, blueprints map[int64]*buildplan.Blueprint, data plannerScopeData, owner *db.Character, chars []db.Character) planCrew {
	crew := planCrew{Split: q.Get("split") == "1"}
	members := []*db.Character{owner}
	if crew.Split {
		for i := range chars {
			if ch := &chars[i]; ch.CharacterID != owner.CharacterID && data.hasSkills(ch) {
				members = append(members, ch)
			}
		}
	}
	slotIDs, timeIDs := app.deps.SlotSkillIDs(ctx), app.planTimeSkills(ctx)
	bonuses := app.planTimeBonuses(ctx, blueprints)
	for _, ch := range members {
		factor, _ := planTimeFactor(q.Get("timef"), timeIDs, data, ch)
		p := planPilot{
			Mfg: planSlots(slotIDs, data, ch), Rx: planReactionSlots(data, ch),
			Time: planSkillTime(factor, bonuses, data, ch),
			Able: func(bp *buildplan.Blueprint) bool {
				return !slices.ContainsFunc(bp.Skills, func(s buildplan.SkillReq) bool {
					return int64(data.level(ch, s.TypeID)) < s.Level
				})
			},
		}
		if ch != nil {
			p.Name = ch.Name
		}
		crew.Pilots = append(crew.Pilots, p)
	}
	crew.OwnSlots, crew.OwnRxSlots = crew.Slots(), crew.RxSlots()
	if n, ok := planNumber(q.Get("slots"), 1, float64(crew.MaxSlots())); ok {
		planShareSlots(crew.Pilots, int(n), func(p *planPilot) *int { return &p.Mfg })
	}
	if n, ok := planNumber(q.Get("rslots"), 1, float64(crew.MaxRxSlots())); ok {
		planShareSlots(crew.Pilots, int(n), func(p *planPilot) *int { return &p.Rx })
	}
	crew.TimeFactor, crew.TimeNote = planTimeFactor(q.Get("timef"), timeIDs, data, owner)
	crew.OwnTimeFactor, _ = planTimeFactor("", timeIDs, data, owner)
	if len(members) > 1 && crew.TimeFactor == crew.OwnTimeFactor {
		crew.TimeNote = "Job times use each pilot's own skills"
	}
	return crew
}

// planShareSlots gives the pilots a number of slots in all: each keeps up
// to their own, in order, and the first takes what is left over.
func planShareSlots(pilots []planPilot, total int, of func(*planPilot) *int) {
	for i := range pilots {
		n := of(&pilots[i])
		*n = min(*n, total)
		total -= *n
	}
	*of(&pilots[0]) += total
}

// planOwner names the one character a plan's jobs are timed and
// slotted as. Job slots are per character in game, and so are the
// skills that shorten a job, so neither may be the best level
// found across several characters. Every job is the owner's unless
// long ones are split over the whole scope's slots (planCrewFor).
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

// note says so when a plan spans characters: whose skills time and slot
// the jobs, and that the stock and blueprints are pooled. A one-character
// plan needs no such line.
func (c planCrew) note(chars []db.Character) string {
	if len(chars) < 2 {
		return ""
	}
	jobs := "Jobs timed and slotted as " + c.Pilots[0].Name
	if len(c.Pilots) > 1 {
		jobs = "Jobs shared by " + strconv.Itoa(len(c.Pilots)) + " pilots"
	}
	return jobs + "; stock and blueprints pooled from " + strconv.Itoa(len(chars)) + " characters"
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

// planTimeFactor is the job-time multiplier from a pilot's
// trained Industry (4%/level) and Advanced Industry (3%/level),
// multiplicative after TE. Unknown skills (or no pilot) mean no
// reduction; a manual ?timef= value wins when sane.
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

// attrSkillBuildTime is the dogma attribute for what each level of a
// science skill takes off a job whose blueprint asks for it, in percent
// (-1 for most of them).
const attrSkillBuildTime = 1982

// planTimeBonuses is what a level of each skill the blueprints ask for
// does to their job time, a fraction. Skills that do nothing are left out.
func (app *planner) planTimeBonuses(ctx context.Context, blueprints map[int64]*buildplan.Blueprint) map[int64]float64 {
	var skills []int64
	for _, bp := range blueprints {
		for _, s := range bp.Skills {
			skills = append(skills, s.TypeID)
		}
	}
	slices.Sort(skills)
	rows, err := app.queries.ListSDETypeAttributesByIDs(ctx, slices.Compact(skills))
	if err != nil {
		logging.Errorf("planner: skill time bonuses: %v", err)
	}
	bonuses := make(map[int64]float64)
	for _, row := range rows {
		if row.AttributeID == attrSkillBuildTime {
			bonuses[row.TypeID] = row.Value / 100
		}
	}
	return bonuses
}

// planSkillTime is what a pilot's skills multiply a blueprint's job time
// by: factor (planTimeFactor), and each skill the blueprint asks for that
// shortens its jobs (planTimeBonuses). A reaction only knows Reactions.
func planSkillTime(factor float64, bonuses map[int64]float64, data plannerScopeData, pilot *db.Character) func(*buildplan.Blueprint) float64 {
	return func(bp *buildplan.Blueprint) float64 {
		if bp.Reaction {
			level, _ := data.reactionsLevel(pilot)
			return reactionplan.SkillTimeFactor(level)
		}
		f := factor
		for _, s := range bp.Skills {
			f *= 1 + bonuses[s.TypeID]*float64(data.level(pilot, s.TypeID))
		}
		return f
	}
}

// planSlots is a pilot's manufacturing job slots: one plus Mass
// Production plus Advanced Mass Production.
func planSlots(ids map[string]int64, data plannerScopeData, pilot *db.Character) int {
	return 1 + data.level(pilot, ids["Mass Production"]) + data.level(pilot, ids["Advanced Mass Production"])
}

// planReactionSlots is a pilot's reaction slots: one plus Mass Reactions
// plus Advanced Mass Reactions.
func planReactionSlots(data plannerScopeData, pilot *db.Character) int {
	return reactionplan.Slots(data.level(pilot, reactionplan.MassReactionsSkill), data.level(pilot, reactionplan.AdvancedMassReactionSkill))
}

// planWork is what a scenario builds and how it hangs together, ready to
// be laid out over the crew's slots as often as it takes.
type planWork struct {
	crew  []planPilot
	parts []*buildplan.Node // each after the parts it needs, the product last
	needs [][]int           // the parts each one is made from, as places in parts
	feeds [][]int           // the parts each one goes into
	pace  [][]float64       // the seconds a run takes each pilot, below 0 for one who cannot do it
}

func newPlanWork(root *buildplan.Node, crew []planPilot) *planWork {
	w := &planWork{crew: crew, parts: planParts(root)}
	w.needs, w.feeds = make([][]int, len(w.parts)), make([][]int, len(w.parts))
	at := make(map[*buildplan.Node]int, len(w.parts))
	for i, part := range w.parts {
		at[part] = i
		for _, c := range part.Children {
			// A part comes from its own job, another place's, or both.
			for _, from := range []*buildplan.Node{c, c.SpareFrom} {
				if d, ok := at[from]; ok {
					w.needs[i] = append(w.needs[i], d)
					w.feeds[d] = append(w.feeds[d], i)
				}
			}
		}
		w.pace = append(w.pace, planPaces(part, crew))
	}
	return w
}

// planParts lists the parts built at a node and beneath it.
func planParts(n *buildplan.Node) (parts []*buildplan.Node) {
	if n.Shortfall <= 0 || n.Blueprint == nil || n.Bought {
		return nil
	}
	for _, c := range n.Children {
		parts = append(parts, planParts(c)...)
	}
	return append(parts, n)
}

// planPaces is how many seconds a run of a part takes each pilot. It was
// timed as the first one's (buildplan.Input.SkillTime), who also takes
// what nobody has the skills for.
func planPaces(part *buildplan.Node, crew []planPilot) []float64 {
	bp := part.Blueprint
	own := float64(part.TimeSeconds) / float64(buildplan.JobRuns(part.Runs, part.Jobs, 0))
	paces, others := []float64{own}, false
	for _, p := range crew[1:] {
		pace := -1.0
		if p.slots(bp) > 0 && p.Able(bp) {
			pace, others = own*p.Time(bp)/crew[0].Time(bp), true
		}
		paces = append(paces, pace)
	}
	if others && !crew[0].Able(bp) {
		paces[0] = -1
	}
	return paces
}

// longest is what the longest job of a part takes its owner when the runs
// are split over a number of jobs.
func (w *planWork) longest(part int, jobs int64) int64 {
	n := w.parts[part]
	return n.TimeSeconds * buildplan.JobRuns(n.Runs, jobs, 0) / buildplan.JobRuns(n.Runs, n.Jobs, 0)
}

// planBench is one pilot's slots of one kind.
type planBench struct {
	pilot    int
	reaction bool
	first    int     // the number of its first slot in the plan
	free     []int64 // when each slot is free
	next     int     // the slot that is free first
}

// planBenches sets out the crew's slots, numbered through: everyone's
// manufacturing slots, then everyone's reaction slots.
func planBenches(crew []planPilot) (benches []planBench) {
	slots := 0
	for _, reaction := range []bool{false, true} {
		for i, p := range crew {
			if n := p.slots(&buildplan.Blueprint{Reaction: reaction}); n > 0 {
				benches = append(benches, planBench{pilot: i, reaction: reaction, first: slots, free: make([]int64, n)})
				slots += n
			}
		}
	}
	return benches
}

// planJob is one job on the timeline: some or all of a part's runs.
type planJob struct {
	part, pilot, slot int
	runs, start, end  int64
}

// layOut puts the plan on the slots, each part split into so many jobs. A
// job starts as soon as what it needs is made and a slot is free, and goes
// to the pilot who is done with it first; when several could start, the
// one with the longest chain still ahead of it goes first. It returns the
// jobs and when each part is done.
func (w *planWork) layOut(split []int64) (jobs []planJob, done []int64) {
	done = make([]int64, len(w.parts))
	ready := make([]int64, len(w.parts)) // when what it needs is made
	ahead := make([]int64, len(w.parts)) // the longest chain from its start to the end of the plan
	waits := make([]int, len(w.parts))   // how many parts it still waits for
	left := slices.Clone(split)          // its jobs still to be placed
	for i := range slices.Backward(w.parts) {
		for _, f := range w.feeds[i] {
			ahead[i] = max(ahead[i], ahead[f])
		}
		ahead[i] += w.longest(i, split[i])
		waits[i] = len(w.needs[i])
	}

	benches := planBenches(w.crew)
	// next is where each open part's next job goes: open are those with
	// all they need made and jobs still to be placed.
	type place struct {
		bench int
		planJob
	}
	next := make([]place, len(w.parts))
	var open []int
	find := func(i int) {
		part := w.parts[i]
		runs := buildplan.JobRuns(part.Runs, split[i], split[i]-left[i])
		best := place{bench: -1}
		for b := range benches {
			bench := &benches[b]
			pace := w.pace[i][bench.pilot]
			if pace < 0 || bench.reaction != part.Blueprint.Reaction {
				continue
			}
			start := max(bench.free[bench.next], ready[i])
			end := start + int64(math.Round(pace*float64(runs)))
			if best.bench < 0 || end < best.end {
				best = place{b, planJob{part: i, pilot: bench.pilot, slot: bench.first + bench.next, runs: runs, start: start, end: end}}
			}
		}
		next[i] = best
	}
	admit := func(i int) {
		open = append(open, i)
		find(i)
	}
	for i := range w.parts {
		if waits[i] == 0 {
			admit(i)
		}
	}
	for len(open) > 0 {
		i := slices.MinFunc(open, func(a, b int) int {
			return cmp.Or(cmp.Compare(next[a].start, next[b].start), cmp.Compare(ahead[b], ahead[a]), cmp.Compare(a, b))
		})
		taken := next[i]
		jobs = append(jobs, taken.planJob)
		done[i] = max(done[i], taken.end)
		bench := &benches[taken.bench]
		bench.free[bench.next] = taken.end
		bench.next = slices.Index(bench.free, slices.Min(bench.free))
		left[i]--
		if left[i] == 0 {
			open = slices.DeleteFunc(open, func(o int) bool { return o == i })
			for _, f := range w.feeds[i] {
				waits[f]--
				ready[f] = max(ready[f], done[i])
				if waits[f] == 0 {
					admit(f)
				}
			}
		}
		for _, o := range open {
			if next[o].bench == taken.bench {
				find(o)
			}
		}
	}
	return jobs, done
}

// critical is the critical path of a layout, from the product back: what
// each part waited for longest.
func (w *planWork) critical(done []int64) []int {
	path := []int{len(w.parts) - 1}
	for {
		needs := w.needs[path[len(path)-1]]
		if len(needs) == 0 {
			return path
		}
		path = append(path, slices.MaxFunc(needs, func(a, b int) int { return cmp.Compare(done[a], done[b]) }))
	}
}

// planSplitPatience is how many steps in a row may bring next to nothing
// before planSplit stops.
const planSplitPatience = 12

// planSplit is how many jobs to split each part over so the plan is done
// soonest (buildplan.Input.Jobs). Step by step it gives more slots to the
// part on the critical path where that helps most, until it stops helping.
// Every job needs a blueprint of its own, so of the steps about as quick
// as the quickest it takes the first, which has the fewest jobs.
func planSplit(root *buildplan.Node, crew planCrew) map[string]int64 {
	w := newPlanWork(root, crew.Pilots)
	most := make([]int64, len(w.parts))
	for i, part := range w.parts {
		for p, pace := range w.pace[i] {
			if pace >= 0 {
				most[i] += int64(crew.Pilots[p].slots(part.Blueprint))
			}
		}
		most[i] = min(most[i], part.Runs)
	}
	type step struct {
		split, done []int64
		end         int64
	}
	try := func(split []int64) step {
		_, done := w.layOut(split)
		return step{split, done, done[len(done)-1]}
	}
	at := try(slices.Repeat([]int64{1}, len(w.parts)))
	steps, soonest := []step{at}, at.end
	for idle := 0; idle < planSplitPatience; idle++ {
		var next step
		for _, i := range w.critical(at.done) {
			if at.split[i] == most[i] {
				continue
			}
			split := slices.Clone(at.split)
			split[i] = min(split[i]+max(1, split[i]/4), most[i])
			if s := try(split); next.split == nil || s.end < next.end {
				next = s
			}
		}
		if next.split == nil {
			break // every part on the path has all the slots it can use
		}
		at, steps = next, append(steps, next)
		if at.end < soonest-soonest/200 {
			soonest, idle = at.end, 0
		}
	}
	for _, s := range steps {
		soonest = min(soonest, s.end)
	}
	best := steps[slices.IndexFunc(steps, func(s step) bool { return s.end <= soonest+soonest/50 })]
	jobs := make(map[string]int64)
	for i, n := range best.split {
		if n > 1 {
			jobs[w.parts[i].Place] = n
		}
	}
	return jobs
}

// planJobSpan is one job on the timeline, drawn as it is.
type planJobSpan struct {
	TypeID   int64  `json:"id"`
	Name     string `json:"name"`
	Runs     int64  `json:"runs"`
	Start    int64  `json:"start"`
	End      int64  `json:"end"`
	Slot     int    `json:"slot"`
	Critical bool   `json:"critical"`
	// Reaction: the job runs on a reaction slot (Slot counts on from
	// the manufacturing slots).
	Reaction bool `json:"reaction,omitempty"`
	// Pilot is who runs it, in a plan several pilots share.
	Pilot string `json:"pilot,omitempty"`
	// Of is how many jobs its part is split over, when it is.
	Of int64 `json:"of,omitempty"`
}

// planSchedule lays a scenario out over the crew's slots and returns the
// jobs in the order they start and when the last one ends. A part's time
// becomes that of its longest job, for the pilot who runs it.
func planSchedule(root *buildplan.Node, crew planCrew, nameOf func(int64) string) ([]planJobSpan, int64) {
	w := newPlanWork(root, crew.Pilots)
	if len(w.parts) == 0 {
		return []planJobSpan{}, 0
	}
	split := make([]int64, len(w.parts))
	for i, part := range w.parts {
		split[i] = part.Jobs
	}
	jobs, done := w.layOut(split)
	critical := w.critical(done)
	for _, part := range w.parts {
		part.TimeSeconds = 0
	}
	spans := make([]planJobSpan, 0, len(jobs))
	for _, j := range jobs {
		part := w.parts[j.part]
		part.TimeSeconds = max(part.TimeSeconds, j.end-j.start)
		span := planJobSpan{
			TypeID: part.TypeID, Name: nameOf(part.TypeID), Runs: j.runs,
			Start: j.start, End: j.end, Slot: j.slot,
			Critical: slices.Contains(critical, j.part), Reaction: part.Blueprint.Reaction,
		}
		if len(crew.Pilots) > 1 {
			span.Pilot = crew.Pilots[j.pilot].Name
		}
		if part.Jobs > 1 {
			span.Of = part.Jobs
		}
		spans = append(spans, span)
	}
	slices.SortFunc(spans, func(a, b planJobSpan) int {
		return cmp.Or(cmp.Compare(a.Start, b.Start), cmp.Compare(a.Slot, b.Slot))
	})
	return spans, done[len(done)-1]
}
