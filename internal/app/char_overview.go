package app

// The character page: the figures it opens with, the training queue, and the
// Skills and Colonies tabs, worked out from the stored snapshots
// (char_pages.go reads them, char_clones.go has the clones).
//
// What the page shows is in its address: every control is a link or a GET
// form, so it can be shared, stepped back through, and used without scripts.

import (
	"cmp"
	"context"
	"fmt"
	"html/template"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/module"
	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
	"evesynapse/internal/skillplan"
)

// The page's tabs, by their word in the address.
const (
	charTabSkills   = "skills"
	charTabClones   = "clones"
	charTabColonies = "colonies"
	charTabDetails  = "details"
)

const (
	// ovSkillsPage is how many skills the list shows at a time.
	ovSkillsPage = 50
	// ovLegendLevels is how many levels are named under the training
	// timeline; the whole queue is a fold below it.
	ovLegendLevels = 3
	// ovStageMax is how many skills an address can hold for a plan.
	ovStageMax = 100
)

// skillLevelFilters narrow the skill list.
var skillLevelFilters = module.Options{
	{Value: "", Label: "All"},
	{Value: "v", Label: "At V"},
	{Value: "mid", Label: "I–IV"},
	{Value: "none", Label: "Untrained"},
}

// atLevelFilter reports whether a skill trained to level passes a filter.
func atLevelFilter(filter string, level int) bool {
	switch filter {
	case "v":
		return level == 5
	case "mid":
		return level >= 1 && level <= 4
	case "none":
		return level == 0
	}
	return true
}

// overviewState is what the page shows, as its address says it.
type overviewState struct {
	Tab     string // "" for Skills
	Group   string // the skill group listed, "" for all of them
	SkillID int64  // the skill open in the inspector, 0 for none
	Query   string // looks through skills and groups by name
	Level   string // one of skillLevelFilters
	Page    int    // of the skill list
	PlanID  int64  // the plan the staged skills start out for
	Stage   []stageItem
	View    bool // ?view=1: viewing without moving the acting character
}

// stageItem is a skill picked for a plan and not saved yet, with the level
// to train it to.
type stageItem struct {
	SkillID int64
	Level   int
}

// parseOverviewState reads the state from an address. What it does not
// understand is left out.
func parseOverviewState(r *http.Request) overviewState {
	q := r.URL.Query()
	st := overviewState{Tab: q.Get("tab"), Group: q.Get("group"), Query: strings.TrimSpace(q.Get("q")), Level: skillLevelFilters.Known(q.Get("lvl")), View: viewPick(r)}
	// Links from before the page had tabs.
	if st.Tab == "" && (q.Get("surface") == "clones" || q.Get("clone") != "") {
		st.Tab = charTabClones
	}
	if st.Group == "all" {
		st.Group = ""
	}
	st.SkillID, _ = strconv.ParseInt(q.Get("skill"), 10, 64)
	st.Page, _ = strconv.Atoi(q.Get("page"))
	st.PlanID, _ = strconv.ParseInt(q.Get("plan"), 10, 64)
	for part := range strings.SplitSeq(q.Get("stage"), ",") {
		idText, levelText, _ := strings.Cut(part, ":")
		id, err1 := strconv.ParseInt(idText, 10, 64)
		level, err2 := strconv.Atoi(levelText)
		if err1 == nil && err2 == nil && id > 0 && level >= 1 && level <= 5 {
			st.stageSet(id, level)
		}
	}
	return st
}

// stageSet stages a skill at a level, or raises one staged lower. Past
// ovStageMax it stages no more.
func (st *overviewState) stageSet(skillID int64, level int) {
	for i, it := range st.Stage {
		if it.SkillID == skillID {
			st.Stage[i].Level = max(level, it.Level)
			return
		}
	}
	if len(st.Stage) < ovStageMax {
		st.Stage = append(st.Stage, stageItem{SkillID: skillID, Level: level})
	}
}

// stageDrop takes a skill off the staged ones.
func (st *overviewState) stageDrop(skillID int64) {
	st.Stage = slices.DeleteFunc(st.Stage, func(it stageItem) bool { return it.SkillID == skillID })
}

// stageLevel is the level a skill is staged at, 0 when it is not.
func (st overviewState) stageLevel(skillID int64) int {
	for _, it := range st.Stage {
		if it.SkillID == skillID {
			return it.Level
		}
	}
	return 0
}

// stageText is the staged skills as the address and the save form carry
// them: "3300:5,3301:4".
func (st overviewState) stageText() string {
	parts := make([]string, len(st.Stage))
	for i, it := range st.Stage {
		parts[i] = fmt.Sprintf("%d:%d", it.SkillID, it.Level)
	}
	return strings.Join(parts, ",")
}

// with is a copy of the state with change made to it.
func (st overviewState) with(change func(*overviewState)) overviewState {
	st.Stage = slices.Clone(st.Stage)
	change(&st)
	return st
}

// list is the state back at the start of the whole skill list: nothing
// searched for, no group and no skill picked.
func (st overviewState) list() overviewState {
	st.Query, st.Group, st.SkillID, st.Page = "", "", 0, 0
	return st
}

func (st overviewState) values(characterID int64) url.Values {
	v := url.Values{}
	set := func(name, value string) {
		if value != "" && value != "0" {
			v.Set(name, value)
		}
	}
	set("character", strconv.FormatInt(characterID, 10))
	set("tab", st.Tab)
	set("group", st.Group)
	set("skill", strconv.FormatInt(st.SkillID, 10))
	set("q", st.Query)
	set("lvl", st.Level)
	set("page", module.PageParam(st.Page))
	set("plan", strconv.FormatInt(st.PlanID, 10))
	set("stage", st.stageText())
	if st.View {
		set("view", "1")
	}
	return v
}

// href is the page in this state.
func (st overviewState) href(characterID int64) string {
	return "/character/?" + st.values(characterID).Encode()
}

// formField is a name and its value: a hidden field of a form, a fact.
type formField struct{ Name, Value string }

// fields is the state as the hidden fields of a GET form.
func (st overviewState) fields(characterID int64) []formField {
	v := st.values(characterID)
	out := make([]formField, 0, len(v))
	for _, name := range slices.Sorted(maps.Keys(v)) {
		out = append(out, formField{name, v.Get(name)})
	}
	return out
}

// overviewView is the page beyond the snapshots' own figures.
type overviewView struct {
	Here      string // the page as it stands, for a form that comes back to it
	OnClones  string // and with its Clones tab open
	Tabs      *pageTabs
	SP        string // "4.44 M"
	Trained   int    // skills trained to any level
	LevelV    int    // and to the last one
	Wallet    string // "96.45 M"
	ISK       string // the whole balance
	CloneJump cloneJump
	Training  ovTrainingView

	Groups     []dirGroup // all of them first
	GroupPicks module.Options
	ListFields []formField // for the search and the group select, which start the list over
	Levels     []module.NavLink
	Rows       []ovSkillRow
	RowsNote   string // why there are no rows
	Pager      *module.PageNav
	Insp       *inspectorSkill // nil until a skill is picked
	InspClose  string
	Staged     *stagedPlanView

	Colonies []colonyDetailRow
	Ages     []formField // how long ago each part of the page was read from ESI
}

// ovTrainingView is the queue as the page shows it.
type ovTrainingView struct {
	Name   string // "Mechanics V", "" when nothing is queued
	Boxes  template.HTML
	Until  string // RFC3339, when that level finishes; "" while the queue is paused
	Left   string // "1d 15h"
	SPHour string
	Ends   string // "Queue ends Jan 7, 2027, 03:02 UTC"
	Bar    *module.TrainingBar
	Queue  []queuedLevel
}

// queuedLevel is one level of the queue.
type queuedLevel struct {
	Name   string // "Mechanics V"
	Href   string // opens the skill
	Kind   string // module.TrainingNow or module.TrainingQueued
	Time   string // how long it takes from when it starts, "" while paused
	Finish string
}

// dirGroup is a skill group on the list beside the skills.
type dirGroup struct {
	Key      string // the group's name, "" for all of them
	Name     string
	SP       string // "28.5M"
	Trained  int
	Total    int
	Share    int // percent of the character's skill points
	Selected bool
	Href     string
}

// ovSkill is one of the game's skills as the character has it.
type ovSkill struct {
	skillCatalogEntry
	Level int
	SP    int64
}

// nextLevel is what stands between a skill and its next level.
type nextLevel struct {
	Level string // "IV", "" at level V
	State string // "training", "queued", or "" for a level not in the queue
	Until string // RFC3339, while it trains
	In    string // the time left while it trains; the time it would take when it is not in the queue
	On    string // the day a queued level finishes
}

// ovSkillRow is one line of the skill list.
type ovSkillRow struct {
	ovSkill
	RankText string // "3x"
	SPText   string
	MaxSP    string // the skill points of level V, "" when the rank is not known
	Boxes    template.HTML
	Next     nextLevel
	Selected bool
	Href     string // opens the skill
	stageLinks
}

// stageLinks are how a skill goes on a plan and off it.
type stageLinks struct {
	Staged    string // the level it is staged at, "" when it is not
	DropHref  string
	Add       string // the next level it can be staged at, "" when there is none
	StageHref string
}

// inspectorSkill is the skill opened from the list.
type inspectorSkill struct {
	ovSkillRow
	Description string
	Primary     string
	Secondary   string
	SPPerMinute string // "" when the character's attributes are not known
	Milestones  []milestoneRow
}

type milestoneRow struct {
	Label string // "Level I"
	State string // "Trained · 1,500 SP", "1,264,470 SP to go · about 19d 11h"
	Done  bool
}

// stagedPlanView is the skills picked for a plan, with what they take.
type stagedPlanView struct {
	Items      []stagedItemView
	Text       string // stageText, for the save form
	TotalSP    string // "" while the skill data is loading
	TotalTime  string
	StartsNote string         // "Starts when your current queue finishes, Jan 7, 2027, 03:02 UTC."
	PrereqNote string         // "Includes 3 prerequisite skills."
	Export     string         // the plan as the game imports it, a line a level
	Plans      module.Options // the plans they can go to
	ClearHref  string
}

// stagedItemView is one of them.
type stagedItemView struct {
	Name     string
	Level    string // "IV"
	Takes    string // "24,000 SP · 13h 5m"
	Note     string // why it takes nothing: "Already trained to this level."
	DropHref string
}

// colonyDetailRow is one colony.
type colonyDetailRow struct {
	Planet     string
	SystemID   int64
	System     string
	Type       string
	Upgrade    int64
	Pins       int64
	Outputs    string // what its extractors and factories make
	Extractors int
	Factories  int
	Expiry     string // "in 2d 3h", "" when nothing extracts
	Expired    bool
	Updated    string
	Warming    bool // its layout has not loaded yet
}

// compactSP writes skill points short: "28.5M", "950K", or the plain number
// under a thousand.
func compactSP(sp int64, decimals int) string {
	switch {
	case sp >= 1_000_000:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.*f", decimals, float64(sp)/1e6), "0"), ".") + "M"
	case sp >= 10_000:
		return fmt.Sprintf("%.0fK", float64(sp)/1e3)
	case sp >= 1_000:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.1f", float64(sp)/1e3), "0"), ".") + "K"
	default:
		return esi.FormatInt(sp)
	}
}

// fmtRate writes a small figure without a trailing ".0": "40" or "40.5".
func fmtRate(x float64) string {
	if x == float64(int64(x)) {
		return strconv.FormatInt(int64(x), 10)
	}
	return strconv.FormatFloat(x, 'f', 1, 64)
}

// fillOverview works the page out of the sections the other fills loaded.
func (app *Application) fillOverview(ctx context.Context, view *characterView) {
	now := time.Now()
	id := view.CharacterID
	if view.CatalogLoaded {
		view.State.Stage = slices.DeleteFunc(view.State.Stage, func(it stageItem) bool {
			return !slices.ContainsFunc(view.Catalog, func(e skillCatalogEntry) bool { return e.TypeID == it.SkillID })
		})
	}
	ov := &overviewView{
		Here:     view.State.href(id),
		OnClones: view.State.with(func(c *overviewState) { c.Tab, c.SkillID = charTabClones, 0 }).href(id),
		SP:       humanize.ISKCompact(float64(view.TotalSP)),
		Wallet:   humanize.ISKCompact(view.Balance),
		ISK:      esi.FormatISK(view.Balance),
	}
	view.Overview = ov
	for _, level := range view.SkillLevels {
		ov.Trained += min(level, 1)
		ov.LevelV += level / 5
	}
	ov.Tabs = ovTabs(view, ov)
	// Every other link opens the Skills tab, whichever tab it is on, and a
	// skill is open on that one only.
	if view.State.Tab != "" && view.State.Tab != charTabSkills {
		view.State.SkillID = 0
	}
	view.State.Tab = ""

	for _, part := range []struct{ name, kind string }{
		{"Location", esi.SnapLocation}, {"Ship", esi.SnapShip}, {"Online", esi.SnapOnline}, {"Skill queue", esi.SnapSkillqueue},
		{"Skills", esi.SnapSkills}, {"Attributes", esi.SnapAttributes}, {"Wallet", esi.SnapWallet}, {"Clones", esi.SnapClones},
		{"Implants", esi.SnapImplants}, {"Jump fatigue", esi.SnapFatigue}, {"Character", esi.SnapProfile},
	} {
		ov.Ages = append(ov.Ages, formField{part.name, cmp.Or(view.Read[part.kind], "Not loaded yet")})
	}
	ov.CloneJump = ovCloneJump(view, now)
	ov.Training = ovTraining(view, now)
	app.ovSkillList(ctx, view, ov)
	ov.Staged = app.ovStaged(ctx, view, now)
	ov.Colonies = app.ovColonies(ctx, view, now)
}

// ovTabs are the page's tabs, each with how much there is on it.
func ovTabs(view *characterView, ov *overviewView) *pageTabs {
	counted := func(label string, known bool, n int, more string) string {
		if !known {
			return label
		}
		return fmt.Sprintf("%s (%d%s)", label, n, more)
	}
	expired := ""
	if view.PIExpired > 0 {
		expired = fmt.Sprintf(", %d expired", view.PIExpired)
	}
	base := view.State.with(func(c *overviewState) { c.Tab, c.SkillID = "", 0 })
	return buildPageTabs("Character", base.href(view.CharacterID), "tab", "", view.State.Tab, []pageTabDef{
		{charTabSkills, counted("Skills", view.SkillsKnown, ov.Trained, "")},
		{charTabClones, counted("Clones & Implants", view.ClonesKnown, len(view.Clones), "")},
		{charTabColonies, counted("Colonies", view.PIKnown, view.PIColonies, expired)},
		{charTabDetails, "Details"},
	})
}

// ovTraining is the queue: what trains now, and the rest in order.
func ovTraining(view *characterView, now time.Time) ovTrainingView {
	var tr ovTrainingView
	if len(view.Queue) == 0 {
		return tr
	}
	head, end := view.Queue[0], ovQueueEnd(view)
	tr.Name = head.Name()
	tr.Boxes = levelBoxes(view, head.SkillID, view.SkillLevels[head.SkillID], 0)
	paused, last := head.Finish.IsZero(), ""
	if !paused {
		tr.Until, tr.Left = head.Finish.Format(time.RFC3339), humanize.Duration(head.Finish.Sub(now))
		tr.Ends = "Queue ends " + humanize.Moment(end)
		if undated := ovUndated(view); undated > 0 {
			tr.Ends, last = humanize.Plural(undated, "queued level")+" without a finish date", "after "
		}
		tr.Bar = &module.TrainingBar{}
		tr.Bar.Tick(0, "Now", "start")
		for _, e := range view.Catalog {
			if attrs, known := module.SkillAttrs(view.Attrs, view.AttrsKnown); known && e.TypeID == head.SkillID {
				tr.SPHour = esi.FormatInt(int64(skillplan.SPPerMinute(e.meta(), attrs)*60+0.5)) + " SP per hour"
			}
		}
	}

	span := max(end.Sub(now), time.Second)
	day := func(at time.Time) string {
		if span < 24*time.Hour {
			return at.UTC().Format("15:04 UTC")
		}
		return module.TrainingDay(now, at)
	}
	from, x, ticked := now, 0.0, 0.0
	for i, row := range view.Queue {
		q := queuedLevel{Name: row.Name(), Kind: module.TrainingQueued,
			Href: view.State.with(func(c *overviewState) { c.SkillID = row.SkillID }).href(view.CharacterID)}
		if i == 0 && !paused {
			q.Kind = module.TrainingNow
		}
		if !paused && !row.Finish.IsZero() {
			q.Time, q.Finish = humanize.Duration(row.Finish.Sub(from)), humanize.Moment(row.Finish)
			to := float64(row.Finish.Sub(now)) / float64(span) * module.TrainingBarWidth
			tr.Bar.Segment(q.Kind, x, to-x, q.Name+", "+q.Time)
			if to-ticked >= module.TrainingTickRoom && module.TrainingBarWidth-to >= module.TrainingTickRoom {
				tr.Bar.Tick(to, day(row.Finish), "")
				ticked = to
			}
			if i < ovLegendLevels {
				tr.Bar.Key(q.Kind, q.Name+", "+q.Time)
			}
			from, x = row.Finish, to
		}
		tr.Queue = append(tr.Queue, q)
	}
	if !paused {
		tr.Bar.Tick(module.TrainingBarWidth, last+day(end), "end")
	}
	return tr
}

// ovQueueEnd is when the last level of the queue finishes, zero when none of
// them has a date. A queue can end in levels without one.
func ovQueueEnd(view *characterView) time.Time {
	var end time.Time
	for _, row := range view.Queue {
		if row.Finish.After(end) {
			end = row.Finish
		}
	}
	return end
}

// ovUndated is how many levels of the queue have no finish date: all of them
// while it is paused.
func ovUndated(view *characterView) int {
	n := 0
	for _, row := range view.Queue {
		if row.Finish.IsZero() {
			n++
		}
	}
	return n
}

// levelBoxes draws a skill's five levels: trained, in training, queued, and
// staged for a plan.
func levelBoxes(view *characterView, skillID int64, level, staged int) template.HTML {
	l := module.SkillLevels{Trained: level, Planned: staged}
	for i, row := range view.Queue {
		if row.SkillID != skillID {
			continue
		}
		if i == 0 && !row.Finish.IsZero() {
			l.Training = row.Level
		}
		l.Queued = max(l.Queued, row.Level)
	}
	return l.Boxes()
}

// ovSkills lists the game's skills as the character has them: the trained
// ones first, each part by name.
func ovSkills(view *characterView) []ovSkill {
	out := make([]ovSkill, len(view.Catalog))
	for i, e := range view.Catalog {
		out[i] = ovSkill{skillCatalogEntry: e, Level: view.SkillLevels[e.TypeID], SP: view.SkillSP[e.TypeID]}
	}
	slices.SortFunc(out, func(a, b ovSkill) int {
		return cmp.Or(cmp.Compare(min(b.Level, 1), min(a.Level, 1)), cmp.Compare(a.Name, b.Name))
	})
	return out
}

// ovSkillList builds the groups, the page of skills in force and the skill
// that is open.
func (app *Application) ovSkillList(ctx context.Context, view *characterView, ov *overviewView) {
	id := view.CharacterID
	skills := ovSkills(view)
	ov.Groups = ovGroups(view, skills)
	st := view.State
	for _, g := range ov.Groups {
		ov.GroupPicks = append(ov.GroupPicks, module.Option{Value: g.Key, Label: fmt.Sprintf("%s (%d/%d)", g.Name, g.Trained, g.Total), Selected: g.Selected})
	}
	ov.ListFields = st.list().fields(id)

	// The banner offers what the skill's own line does. The skills can be
	// older than the news of the level.
	for i := range view.TrainedEntries {
		e := &view.TrainedEntries[i]
		if at := slices.IndexFunc(skills, func(sk ovSkill) bool { return sk.TypeID == e.SkillID }); at >= 0 {
			sk := skills[at]
			sk.Level = max(sk.Level, romanLevelNum(e.Level))
			row := ovRow(view, sk)
			e.Add, e.StageHref = row.Add, row.StageHref
		}
	}

	query := strings.ToLower(st.Query)
	counts := map[string]int{}
	var found []ovSkill
	for _, sk := range skills {
		if st.Group != "" && sk.GroupName != st.Group || !strings.Contains(strings.ToLower(sk.Name), query) && !strings.Contains(strings.ToLower(sk.GroupName), query) {
			continue
		}
		for _, f := range skillLevelFilters {
			if atLevelFilter(f.Value, sk.Level) {
				counts[f.Value]++
			}
		}
		if atLevelFilter(st.Level, sk.Level) {
			found = append(found, sk)
		}
	}
	ov.Levels = skillLevelFilters.Links(st.Level, func(level string) string {
		return st.with(func(c *overviewState) { c.Level, c.Page = level, 0 }).href(id)
	})
	for i, f := range skillLevelFilters {
		ov.Levels[i].Count = strconv.Itoa(counts[f.Value])
	}

	lo, hi, pages := module.PageWindow(st.Page, len(found), ovSkillsPage)
	for _, sk := range found[lo:hi] {
		ov.Rows = append(ov.Rows, ovRow(view, sk))
	}
	ov.Pager = module.BuildPageNav(st.Page, pages, len(found), "skill-list", func(page int) string {
		return st.with(func(c *overviewState) { c.Page = page }).href(id)
	})
	if ov.Pager != nil {
		ov.Pager.Count = humanize.Plural(len(found), "skill")
		if st.Level == "" {
			ov.Pager.Count += ", trained first"
		}
	}
	switch {
	case len(found) > 0:
	case !view.SkillsKnown:
		ov.RowsNote = "The skills have not loaded yet."
	case st.Level == "none" && !view.CatalogLoaded:
		ov.RowsNote = "The skills still to train show once the game data has loaded."
	case st.Query != "":
		ov.RowsNote = "No skill or skill group has that name."
	default:
		ov.RowsNote = "No skills at this level."
	}

	if i := slices.IndexFunc(skills, func(sk ovSkill) bool { return sk.TypeID == st.SkillID }); i >= 0 {
		ov.Insp = app.ovInspector(ctx, view, skills[i])
		ov.InspClose = st.with(func(c *overviewState) { c.SkillID = 0 }).href(id)
	}
}

// ovGroups sums the skills up by group, the ones with the most skill points
// first, behind an entry for all of them. It takes a group nobody knows off
// the state.
func ovGroups(view *characterView, skills []ovSkill) []dirGroup {
	all := dirGroup{Name: "All skills"}
	var totalSP int64
	sp := map[string]int64{}
	byName := map[string]*dirGroup{}
	for _, sk := range skills {
		g := byName[sk.GroupName]
		if g == nil {
			g = &dirGroup{Key: sk.GroupName, Name: sk.GroupName}
			byName[sk.GroupName] = g
		}
		for _, to := range []*dirGroup{g, &all} {
			to.Total++
			to.Trained += min(sk.Level, 1)
		}
		sp[sk.GroupName] += sk.SP
		totalSP += sk.SP
	}
	if byName[view.State.Group] == nil {
		view.State.Group = ""
	}
	finish := func(g dirGroup, points int64) dirGroup {
		g.SP = compactSP(points, 1)
		if totalSP > 0 {
			g.Share = int(float64(points)/float64(totalSP)*100 + 0.5)
		}
		g.Selected = view.State.Group == g.Key
		g.Href = view.State.list().with(func(c *overviewState) { c.Group = g.Key }).href(view.CharacterID)
		return g
	}
	names := slices.SortedFunc(maps.Keys(byName), func(a, b string) int { return cmp.Or(cmp.Compare(sp[b], sp[a]), cmp.Compare(a, b)) })
	groups := []dirGroup{finish(all, totalSP)}
	for _, name := range names {
		groups = append(groups, finish(*byName[name], sp[name]))
	}
	return groups
}

// ovRow is a skill's line of the list.
func ovRow(view *characterView, sk ovSkill) ovSkillRow {
	st, id := view.State, view.CharacterID
	staged := st.stageLevel(sk.TypeID)
	row := ovSkillRow{ovSkill: sk, SPText: esi.FormatInt(sk.SP),
		Boxes: levelBoxes(view, sk.TypeID, sk.Level, staged), Next: ovNextLevel(view, sk),
		Selected: sk.TypeID == st.SkillID,
		Href:     st.with(func(c *overviewState) { c.SkillID = sk.TypeID }).href(id)}
	if sk.Rank > 0 {
		row.RankText = humanize.Rank(sk.Rank)
		row.MaxSP = esi.FormatInt(skillplan.SPForLevel(sk.Rank, 5))
	}
	if staged > 0 {
		row.Staged = esi.RomanLevel(staged)
		row.DropHref = st.with(func(c *overviewState) { c.stageDrop(sk.TypeID) }).href(id)
	}
	top := max(sk.Level, staged)
	for _, q := range view.Queue {
		if q.SkillID == sk.TypeID {
			top = max(top, q.Level)
		}
	}
	if top < 5 && sk.Rank > 0 && (staged > 0 || len(st.Stage) < ovStageMax) {
		row.Add = esi.RomanLevel(top + 1)
		row.StageHref = st.with(func(c *overviewState) { c.stageSet(sk.TypeID, top+1) }).href(id)
	}
	return row
}

// ovNextLevel is a skill's next level: its place in the queue, or how long
// it would take with the character's attributes as they are. A skill that is
// no longer in the game has none.
func ovNextLevel(view *characterView, sk ovSkill) nextLevel {
	if sk.Level >= 5 || view.CatalogLoaded && sk.Rank == 0 {
		return nextLevel{}
	}
	next := nextLevel{Level: esi.RomanLevel(sk.Level + 1)}
	for i, q := range view.Queue {
		if q.SkillID != sk.TypeID || q.Level != sk.Level+1 {
			continue
		}
		next.State = "queued"
		if q.Finish.IsZero() {
			return next
		}
		next.On = module.TrainingDay(time.Now(), q.Finish)
		if i == 0 {
			next.State, next.Until, next.In = "training", q.Finish.Format(time.RFC3339), humanize.Duration(time.Until(q.Finish))
		}
		return next
	}
	next.In = view.trainingTime(sk, sk.Level+1)
	return next
}

// spToLevel is what a skill still needs for a level. A level that finished
// since the skill points were read counts as reached.
func (sk ovSkill) spToLevel(level int) int64 {
	return skillplan.SPForLevel(sk.Rank, level) - max(sk.SP, skillplan.SPForLevel(sk.Rank, sk.Level))
}

// trainingTime is how long a skill takes to a level, "" when that is not
// known.
func (view *characterView) trainingTime(sk ovSkill, level int) string {
	attrs, known := module.SkillAttrs(view.Attrs, view.AttrsKnown)
	if !known || sk.Rank == 0 {
		return ""
	}
	return humanize.Duration(time.Duration(skillplan.TrainSeconds(sk.meta(), attrs, sk.spToLevel(level))) * time.Second)
}

// ovInspector is the skill opened from the list.
func (app *Application) ovInspector(ctx context.Context, view *characterView, sk ovSkill) *inspectorSkill {
	insp := &inspectorSkill{ovSkillRow: ovRow(view, sk), Primary: skillplan.AttributeName(sk.Primary), Secondary: skillplan.AttributeName(sk.Secondary)}
	if attrs, known := module.SkillAttrs(view.Attrs, view.AttrsKnown); known && sk.Rank > 0 {
		insp.SPPerMinute = fmtRate(skillplan.SPPerMinute(sk.meta(), attrs))
	}
	if detail, err := app.queries.GetTypeDetail(ctx, sk.TypeID); err == nil {
		insp.Description = strings.TrimSpace(detail.Description)
	} else {
		app.notePageWantFromContext(ctx, pageWantTypeDescription, sk.TypeID)
	}
	if sk.Rank == 0 {
		return insp
	}
	for level := 1; level <= 5; level++ {
		m := milestoneRow{Label: "Level " + esi.RomanLevel(level)}
		if m.Done = level <= sk.Level; m.Done {
			m.State = "Trained · " + esi.FormatInt(skillplan.SPForLevel(sk.Rank, level)) + " SP"
		} else {
			m.State = esi.FormatInt(sk.spToLevel(level)) + " SP to go"
			if t := view.trainingTime(sk, level); t != "" {
				m.State += " · about " + t
			}
		}
		insp.Milestones = append(insp.Milestones, m)
	}
	return insp
}

// ovCharTraining is the character as the plan engine reads it: the skill
// points in each skill, the levels the queue completes, and when it ends.
func ovCharTraining(view *characterView) skillplan.CharTraining {
	ct := skillplan.CharTraining{SP: maps.Clone(view.SkillSP), QueuedTo: map[int64]int{}, Unallocated: view.UnallocatedSP, QueueEnd: ovQueueEnd(view), QueueOpen: ovUndated(view) > 0}
	for _, row := range view.Queue {
		ct.QueuedTo[row.SkillID] = max(ct.QueuedTo[row.SkillID], row.Level)
	}
	return ct
}

// ovStaged is the skills picked for a plan and what they take, nil when none
// are.
func (app *Application) ovStaged(ctx context.Context, view *characterView, now time.Time) *stagedPlanView {
	st, id := view.State, view.CharacterID
	if len(st.Stage) == 0 {
		return nil
	}
	sv := &stagedPlanView{Text: st.stageText(), ClearHref: st.with(func(c *overviewState) { c.Stage = nil }).href(id)}
	for _, p := range view.Plans {
		sv.Plans = append(sv.Plans, module.Option{Value: strconv.FormatInt(p.ID, 10), Label: p.Name, Selected: p.ID == st.PlanID})
	}

	names := make(map[int64]string, len(view.Catalog))
	for _, e := range view.Catalog {
		names[e.TypeID] = e.Name
	}
	steps, dropped := map[int64]skillplan.Step{}, map[int64]string{}
	loaded := view.SkillsKnown && view.CatalogLoaded
	if loaded {
		targets := make([]skillplan.Target, len(st.Stage))
		for i, it := range st.Stage {
			targets[i] = skillplan.Target{SkillID: it.SkillID, Level: it.Level, Intent: i}
		}
		attrs, _ := module.SkillAttrs(view.Attrs, view.AttrsKnown)
		out := skillplan.Compute(module.NewSDESkillGraph(ctx, app.queries, "character"), targets, ovCharTraining(view), attrs, now)
		prereqs := 0
		var export []string
		for _, step := range out.Steps {
			steps[step.SkillID] = step
			if step.Prereq {
				prereqs++
			}
			for level := step.FromLevel + 1; level <= step.ToLevel; level++ {
				export = append(export, fmt.Sprintf("%s %d", names[step.SkillID], level))
			}
		}
		for _, d := range out.Dropped {
			dropped[d.SkillID] = d.Reason
		}
		sv.Export = strings.Join(export, "\n")
		sv.TotalSP = esi.FormatInt(out.TotalSP)
		sv.TotalTime = humanize.Duration(time.Duration(out.TotalSecond) * time.Second)
		switch {
		case len(view.Queue) == 0:
		case out.QueueOpen:
			sv.StartsNote = "Starts when your current queue finishes. Some of its levels have no finish date."
		default:
			sv.StartsNote = "Starts when your current queue finishes, " + humanize.Moment(out.StartsAt) + "."
		}
		if prereqs > 0 {
			sv.PrereqNote = "Includes " + humanize.Plural(prereqs, "prerequisite skill") + " the plan pulls in."
		}
	}
	for _, it := range st.Stage {
		item := stagedItemView{Name: names[it.SkillID], Level: esi.RomanLevel(it.Level),
			DropHref: st.with(func(c *overviewState) { c.stageDrop(it.SkillID) }).href(id)}
		if item.Name == "" {
			item.Name = app.typeNameOrID(ctx, it.SkillID)
		}
		step, ok := steps[it.SkillID]
		switch {
		case !loaded:
			item.Note = "The skill data is still loading, so no times yet."
		case ok && !step.Prereq:
			item.Takes = esi.FormatInt(step.SPRemaining) + " SP · " + humanize.Duration(time.Duration(step.Seconds)*time.Second)
		case ok:
			item.Note = "Another skill here needs it anyway."
		case dropped[it.SkillID] == "already trained":
			item.Note = "Already trained to this level."
		case dropped[it.SkillID] == "already in queue":
			item.Note = "Already in the training queue."
		default:
			item.Note = "The other skills here cover it."
		}
		sv.Items = append(sv.Items, item)
	}
	return sv
}

// ovColonies lists the colonies, by system and planet.
func (app *Application) ovColonies(ctx context.Context, view *characterView, now time.Time) []colonyDetailRow {
	var colonies esi.Colonies
	if !view.PIKnown || !app.LoadSnapshot(ctx, view.CharacterID, esi.SnapPlanets, &colonies) {
		return nil
	}
	rows := make([]colonyDetailRow, 0, len(colonies))
	for _, colony := range colonies {
		row := colonyDetailRow{
			Planet:   app.planetDisplayName(ctx, colony.PlanetID),
			SystemID: colony.SolarSystemID,
			System:   app.LocationTitle(ctx, colony.SolarSystemID, "solar_system"),
			Type:     module.DisplayPlanetType(colony.PlanetType),
			Upgrade:  colony.UpgradeLevel,
			Pins:     colony.NumPins,
			Updated:  humanize.Finish(colony.LastUpdate),
		}
		layout, ok := app.loadPlanetLayout(ctx, view.CharacterID, colony.PlanetID)
		if row.Warming = !ok; row.Warming {
			rows = append(rows, row)
			continue
		}
		extractors, factories, _ := app.colonyLayoutRows(ctx, layout, now)
		row.Extractors, row.Factories = len(extractors), len(factories)
		var products, schematics []string
		for _, e := range extractors {
			if !slices.Contains(products, e.Product) {
				products = append(products, e.Product)
			}
		}
		for _, f := range factories {
			if f.Schematic != "" && !slices.Contains(schematics, f.Schematic) {
				schematics = append(schematics, f.Schematic)
			}
		}
		if len(schematics) > 0 {
			products = append(products, strings.Join(schematics, ", "))
		}
		row.Outputs = strings.Join(products, " → ")
		expiry := layoutExpiry(layout, now)
		row.Expired = expiry.stopped > 0
		if expiry.ok {
			row.Expiry = "in " + humanize.Duration(expiry.soonest.Sub(now))
		}
		rows = append(rows, row)
	}
	slices.SortStableFunc(rows, func(a, b colonyDetailRow) int {
		return cmp.Or(cmp.Compare(a.System, b.System), cmp.Compare(a.Planet, b.Planet))
	})
	return rows
}
