package piplanner

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
	"evesynapse/internal/piplan"
)

// goalView is the goal form as the page shows it.
type goalView struct {
	Form        planForm
	PerDayStr   string
	Picker      *module.ScopeSelector // nil for a visitor, who says how many pilots instead
	Scope       string                // the characters picked, as the form sends them
	Changed     bool                  // the picks are not the ones the open plan was made for
	ResetChoice []module.Option
	HaulChoice  []module.Option
	CCChoice    []module.Option
	JumpChoice  []module.Option
}

// planView is a stored plan, ready to render.
type planView struct {
	Token   string
	Target  string
	Made    float64 // units of it a day
	Figures []planFigure
	Short   string // why it falls short of what was asked
	Notes   []string
	Assumed bool // some extraction rests on the assumed yield
	Count   int
	By      []module.NavLink
	ByJob   bool
	Groups  []colonyGroup
	Picked  *colonyView // the colony beside the list
	Depth   int         // the console's: 1 with a colony picked
	Mine    bool        // the reader may tick its colonies off
	Flows   []flowRow
	Source  string // when it was made, and from which prices
}

// planFigure is one figure of the strip over a plan. TypeID links its line.
type planFigure struct {
	Label  string
	Value  string
	Sub    string
	TypeID int64
	Hot    bool
}

// colonyGroup is one fold of the colony list: a pilot's colonies, or the
// ones that do the same job on the same kind of planet and so share a
// template.
type colonyGroup struct {
	Name string
	Note string
	Done int
	Open bool
	Rows []colonyRow
}

type colonyRow struct {
	Index   int
	Href    string
	Planet  string
	Type    string
	Key     string // the type as its color's class names it
	System  string
	Pilot   string
	Does    string
	Out     string // what it sends out most of, a day
	OutName string
	Changes string // against the colony the pilot runs there now
	Over    bool   // more than its command center carries
	Done    bool
	On      bool
}

// Of places the colony: the planet's type, its system and its pilot.
func (c colonyRow) Of() string {
	return strings.Join(slices.DeleteFunc([]string{c.Type, c.System, c.Pilot}, func(s string) bool { return s == "" }), ", ")
}

// colonyView is the picked colony, as the page first draws it.
type colonyView struct {
	colonyRow
	colonyShown
}

// colonyShown is what the colony view says about a colony: the page draws
// it, and pi_colony.js draws it again for the next one picked and after
// every change.
type colonyShown struct {
	Facts    []colonyFact `json:"facts"`
	Fit      []fitBar     `json:"fit"`
	Template string       `json:"template"` // for the game; "" when one cannot be made
	Crowded  []int        `json:"crowded"`  // structures closer together than the game allows
}

type colonyFact struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

type fitBar struct {
	Label string `json:"label"`
	Pct   int    `json:"pct"`
	Text  string `json:"text"`
	Over  bool   `json:"over"`
}

type flowRow struct {
	From, To string
	Item     string
	PerDay   string
	M3       string
}

// The colony list groups by pilot, the order colonies are set up in, or by
// job. The last choice is remembered.
const (
	listByCookie = "evesynapse-pi-list"
	listByTTL    = 365 * 24 * time.Hour
)

func goalChoices(f planForm) (reset, haul, cc, jumps []module.Option) {
	for _, h := range piplan.ProgramLengths {
		label := fmt.Sprintf("Every %d days", int(h/24))
		if h == 24 {
			label = "Every day"
		}
		reset = append(reset, module.Option{Value: fmt.Sprint(h), Label: label, Selected: h == f.ResetHours})
	}
	for _, h := range []float64{12, 24, 48, 72, 168} {
		label := fmt.Sprintf("Every %d days", int(h/24))
		switch h {
		case 12:
			label = "Twice a day"
		case 24:
			label = "Every day"
		case 168:
			label = "Once a week"
		}
		haul = append(haul, module.Option{Value: fmt.Sprint(h), Label: label, Selected: h == f.HaulHours})
	}
	for l := 0; l <= 5; l++ {
		cc = append(cc, module.Option{Value: fmt.Sprint(l), Label: fmt.Sprintf("Level %d", l), Selected: l == f.CCLevel})
	}
	for j := 0; j <= 5; j++ {
		label := fmt.Sprintf("Within %d jumps", j)
		if j == 0 {
			label = "That system only"
		} else if j == 1 {
			label = "Within 1 jump"
		}
		jumps = append(jumps, module.Option{Value: fmt.Sprint(j), Label: label, Selected: j == f.Jumps})
	}
	return
}

// buildGoal fills the goal form with settings f, and says which of the
// reader's characters they are for.
func buildGoal(ctx context.Context, deps module.Deps, r *http.Request, f planForm) (goalView, []int64) {
	g := goalView{Form: f}
	if f.PerDay > 0 {
		g.PerDayStr = strconv.FormatFloat(f.PerDay, 'f', -1, 64)
	}
	g.ResetChoice, g.HaulChoice, g.CCChoice, g.JumpChoice = goalChoices(f)
	chars, _, _, err := deps.PickCharacter(ctx, r, "/industry/pi/")
	if err != nil {
		logging.Errorf("piplanner: list characters: %v", err)
	}
	if deps.UserID(ctx) == 0 || len(chars) == 0 {
		return g, nil
	}
	q := r.URL.Query()
	if !q.Has("scope") && len(f.CharIDs) > 0 {
		q.Set("scope", module.JoinIDs(f.CharIDs))
	}
	picked, sel := deps.CharScope(chars, q, "/industry/pi/")
	ids := make([]int64, len(picked))
	for i, ch := range picked {
		ids[i] = ch.CharacterID
	}
	g.Picker = sel
	switch {
	case len(ids) == 0:
		g.Scope = "none"
	case !sel.All:
		g.Scope = module.JoinIDs(ids)
	}
	return g, ids
}

// sameSettings reports whether two forms ask for the same plan.
func sameSettings(a, b planForm) bool {
	for _, f := range []*planForm{&a, &b} {
		f.CharIDs = slices.Sorted(slices.Values(f.CharIDs))
		f.Pinned, f.Done = nil, nil
	}
	return reflect.DeepEqual(a, b)
}

// planHref is a plan's address with one of its colonies picked.
func planHref(token string, colony int) string {
	return "/industry/pi/?" + url.Values{"plan": {token}, "colony": {strconv.Itoa(colony)}}.Encode()
}

// loadPlan reads the plan the request names and shapes it for the page.
func loadPlan(ctx context.Context, deps module.Deps, w http.ResponseWriter, r *http.Request, token string) (*planView, planForm, bool) {
	var f planForm
	row, err := deps.DB().GetPIPlan(ctx, token)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("piplanner: read plan %q: %v", token, err)
		}
		return nil, f, false
	}
	var sp storedPlan
	if err := json.Unmarshal(row.Solution, &sp); err != nil || sp.Solution == nil {
		logging.Errorf("piplanner: decode plan %q: %v", token, err)
		return nil, f, false
	}
	_ = json.Unmarshal(row.Request, &f)
	sol := sp.Solution
	v := &planView{
		Token: token, Target: sol.Target, Made: sol.PerDay, Short: sol.Short, Notes: sol.Notes, Count: len(sol.Colonies),
		Mine: row.UserID == 0 || row.UserID == deps.UserID(ctx),
	}
	resets := "every day"
	if sol.ProgramHours > 24 {
		resets = fmt.Sprintf("every %d days", int(sol.ProgramHours/24))
	}
	v.Source = fmt.Sprintf("Planned %s. Extractors reset %s. %s.", deps.AgeText(row.CreatedAt), resets, sp.Prices)
	if len(sol.Colonies) == 0 {
		return v, f, true
	}
	v.Figures = planFigures(sol, len(sp.Pilots))

	q := r.URL.Query()
	by := q.Get("by")
	if by != "" {
		module.SetCookie(w, r, listByCookie, by, "/industry/pi/", listByTTL)
	} else if c, err := r.Cookie(listByCookie); err == nil {
		by = c.Value
	}
	v.ByJob = by == "job"
	pick, err := strconv.Atoi(q.Get("colony"))
	if err == nil && pick >= 0 && pick < len(sol.Colonies) {
		v.Depth = 1
	} else {
		pick = -1
	}
	namePlanets(sol.Colonies)
	v.Groups = groupColonies(sol.Colonies, sp.Pilots, token, f.Done, v.ByJob, pick)
	if pick < 0 { // the first on the list
		g := &v.Groups[0]
		g.Open, g.Rows[0].On, pick = true, true, g.Rows[0].Index
	}
	for _, g := range v.Groups {
		for _, row := range g.Rows {
			if row.On {
				v.Picked = &colonyView{row, sp.shown(pick)}
			}
		}
	}
	for _, b := range []struct{ by, label string }{{"pilot", "By pilot"}, {"job", "By job"}} {
		v.By = append(v.By, module.NavLink{Href: planHref(token, pick) + "&by=" + b.by, Label: b.label, Active: v.ByJob == (b.by == "job")})
	}
	for _, c := range sol.Colonies {
		v.Assumed = v.Assumed || c.Assumed
	}
	where := func(i int) string {
		if i < 0 {
			return "Market"
		}
		return sol.Colonies[i].PlanetName
	}
	for _, fl := range sol.Flows {
		v.Flows = append(v.Flows, flowRow{
			From: where(fl.From), To: where(fl.To), Item: fl.Item,
			PerDay: wholeQty(fl.PerDay), M3: wholeQty(fl.M3Day),
		})
	}
	return v, f, true
}

// planFigures is the strip over a plan. Its money is an estimate, so it is
// rounded.
func planFigures(sol *piplan.Solution, pilots int) []planFigure {
	profit := planFigure{Label: "Profit a day", Value: "No price", Sub: "some goods have no price yet"}
	costs := planFigure{Label: "Customs tax a day", Value: humanize.ISKCompact(sol.TaxDay), Sub: "to market and between planets"}
	after := "estimate, after tax"
	if sol.BuyDay > 0 {
		costs = planFigure{Label: "Costs a day", Value: humanize.ISKCompact(sol.TaxDay + sol.BuyDay),
			Sub: humanize.ISKCompact(sol.BuyDay) + " inputs, " + humanize.ISKCompact(sol.TaxDay) + " tax"}
		after = "estimate, after tax and inputs"
	}
	if sol.PricesKnown {
		profit = planFigure{Label: profit.Label, Value: humanize.ISKCompact(sol.ProfitDay), Sub: after, Hot: sol.ProfitDay < 0}
	}
	slots := fmt.Sprintf("of %d", sol.SlotsTotal)
	if pilots > 0 {
		slots += " for " + humanize.Plural(pilots, "pilot")
	}
	figs := []planFigure{
		{Label: "Makes a day", Value: formatQty(math.Round(sol.PerDay*10) / 10), Sub: sol.Target, TypeID: piplan.CommodityTypeIDs[sol.Target]},
		profit,
		{Label: "Sales a day", Value: humanize.ISKCompact(sol.RevenueDay), Sub: "at prices in The Forge"},
		costs,
	}
	if sol.HaulM3Day > 0 { // a colony opened by itself moves nothing yet
		figs = append(figs,
			planFigure{Label: "Planets", Value: esi.FormatInt(int64(sol.SlotsUsed)), Sub: slots},
			planFigure{Label: "Goods moved a day", Value: wholeQty(sol.HaulM3Day) + " m³", Sub: "every trip counted"})
	}
	return figs
}

func wholeQty(q float64) string { return esi.FormatInt(int64(math.Round(q))) }

// namePlanets names the planets still to pick after their type, numbered
// where there are several, so the list and the moves can tell them apart.
func namePlanets(cols []piplan.PlannedColony) {
	unnamed := map[string]int{}
	for _, c := range cols {
		if c.PlanetID == 0 {
			unnamed[c.PlanetType]++
		}
	}
	seen := map[string]int{}
	for i, c := range cols {
		if c.PlanetID != 0 {
			continue
		}
		seen[c.PlanetType]++
		cols[i].PlanetName = c.PlanetType + " planet"
		if unnamed[c.PlanetType] > 1 {
			cols[i].PlanetName += " " + strconv.Itoa(seen[c.PlanetType])
		}
	}
}

// groupColonies is the colony list. The group of the picked colony is open.
func groupColonies(cols []piplan.PlannedColony, pilots []piplan.Character, token string, done map[int]bool, byJob bool, pick int) []colonyGroup {
	can := map[string]piplan.Character{}
	for _, p := range pilots {
		can[p.Name] = p
	}
	groups := map[string]*colonyGroup{}
	for i, c := range cols {
		row := colonyRow{
			Index: c.Index, Href: planHref(token, c.Index), Planet: c.PlanetName, Type: c.PlanetType, Key: strings.ToLower(c.PlanetType), System: c.System,
			Pilot: cmp.Or(c.CharName, "Any pilot"), Does: colonyDoes(c), Changes: colonyChanges(c),
			Over: !c.Fit.Fits(), Done: done[c.Index], On: i == pick,
		}
		if out := sortedNames(c.Out); len(out) > 0 {
			row.Out, row.OutName = wholeQty(c.Out[out[0]]*24), out[0]
			if more := len(out) - 1; more > 0 {
				row.OutName += fmt.Sprintf(" and %d more", more)
			}
		}
		key, name := row.Pilot, row.Pilot
		if byJob {
			key, name = row.Does+"\x00"+c.PlanetType, row.Does
		}
		g := groups[key]
		if g == nil {
			g = &colonyGroup{Name: name}
			if p, ok := can[name]; ok {
				g.Note = fmt.Sprintf("Can run %s, command center level %d", humanize.Plural(p.MaxPlanets, "planet"), p.CCLevel)
			}
			if byJob {
				g.Note = "on " + c.PlanetType
			}
			groups[key] = g
		}
		if row.Done {
			g.Done++
		}
		g.Open = g.Open || row.On
		g.Rows = append(g.Rows, row)
	}
	out := make([]colonyGroup, 0, len(groups))
	for _, key := range slices.Sorted(maps.Keys(groups)) {
		out = append(out, *groups[key])
	}
	if byJob {
		slices.SortStableFunc(out, func(a, b colonyGroup) int { return cmp.Compare(len(b.Rows), len(a.Rows)) })
	}
	return out
}

// colonyDoes says in a few words what a colony is for: what it digs up, or
// the factories it holds.
func colonyDoes(c piplan.PlannedColony) string {
	raws, made := map[string]float64{}, map[string]float64{}
	for _, p := range c.Colony.Pins {
		switch {
		case p.Product == "" || p.Keep == piplan.ChangeRemove:
		case p.Kind == piplan.PinExtractor:
			raws[p.Product]++
		default:
			made[p.Product]++
		}
	}
	if len(raws) > 0 {
		return "Extracts " + humanize.List(slices.Sorted(maps.Keys(raws)), "and")
	}
	var parts []string
	for _, name := range sortedNames(made) {
		if len(parts) == 0 || piplan.TierOf(name) == piplan.TierOf(sortedNames(made)[0]) {
			parts = append(parts, fmt.Sprintf("%.0f %s", made[name], name))
		}
	}
	if len(parts) == 0 {
		return c.Role
	}
	if len(parts) == 1 && made[sortedNames(made)[0]] == 1 {
		return parts[0] + " factory"
	}
	return humanize.List(parts, "and") + " factories"
}

// colonyChanges is what to do to a colony the pilot already runs.
func colonyChanges(c piplan.PlannedColony) string {
	if !c.Existing {
		return ""
	}
	var parts []string
	for _, p := range []struct {
		n    int
		verb string
	}{{c.Added, "build"}, {c.Retooled, "switch"}, {c.Removed, "remove"}} {
		if p.n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", p.verb, p.n))
		}
	}
	return cmp.Or(strings.Join(parts, ", "), "as it runs now")
}

// colonyFacts is what a colony sends out, needs and is built of. out and in
// are units an hour.
func colonyFacts(c *piplan.Colony, out, in map[string]float64) []colonyFact {
	var facts []colonyFact
	add := func(label string, parts []string) {
		if len(parts) > 0 {
			facts = append(facts, colonyFact{label, strings.Join(parts, ", ")})
		}
	}
	daily := func(m map[string]float64) (parts []string) {
		for _, name := range sortedNames(m) {
			parts = append(parts, wholeQty(m[name]*24)+" "+name)
		}
		return parts
	}
	type dig struct {
		units, heads int
		yield        string
	}
	digs, made, held := map[string]dig{}, map[string]float64{}, map[piplan.PinKind]int{}
	for _, p := range c.Pins {
		if p.Keep == piplan.ChangeRemove {
			continue
		}
		switch {
		case p.Kind == piplan.PinExtractor:
			d := digs[p.Product]
			d.units++
			d.heads += p.Heads
			if p.QtyPerCycle > 0 && p.Heads > 0 {
				d.yield = wholeQty(piplan.PeakPerHeadHour(p.QtyPerCycle, p.Heads)) + " measured"
			} else {
				d.yield = wholeQty(cmp.Or(p.Peak, piplan.DefaultPeakPerHead)) + " assumed"
			}
			digs[p.Product] = d
		case p.Product != "":
			made[p.Product]++
		default:
			held[p.Kind]++
		}
	}
	var units, yields, factories, storage []string
	for _, raw := range slices.Sorted(maps.Keys(digs)) {
		d := digs[raw]
		units = append(units, fmt.Sprintf("%d on %s, %s", d.units, raw, humanize.Plural(d.heads, "head")))
		yields = append(yields, d.yield)
	}
	for _, name := range sortedNames(made) {
		factories = append(factories, fmt.Sprintf("%.0f × %s", made[name], name))
	}
	for _, k := range []piplan.PinKind{piplan.PinLaunchpad, piplan.PinStorage} {
		if held[k] > 0 {
			storage = append(storage, fmt.Sprintf("%d × %s", held[k], piplan.PinLabel(k)))
		}
	}
	add("Sends out a day", daily(out))
	add("Needs a day", daily(in))
	add("Extractors", units)
	add("Yield per head an hour", slices.Compact(yields))
	add("Factories", factories)
	add("Storage", storage)
	return facts
}

// shown is the plan's i-th colony as it was planned.
func (sp *storedPlan) shown(i int) colonyShown {
	c := sp.Solution.Colonies[i]
	s := colonyShown{Facts: colonyFacts(c.Colony, c.Out, c.In), Fit: fitBars(c.Fit), Crowded: c.Colony.Crowded()}
	if i < len(sp.Templates) {
		s.Template = sp.Templates[i]
	}
	return s
}

func fitBars(f piplan.Fit) []fitBar {
	bar := func(label string, used, room int64, unit string) fitBar {
		b := fitBar{Label: label, Text: fmt.Sprintf("%s / %s %s", esi.FormatInt(used), esi.FormatInt(room), unit), Over: used > room}
		if room > 0 {
			b.Pct = int(min(100, used*100/room))
		}
		return b
	}
	return []fitBar{bar("CPU", f.CPUUsed, f.CPUCap, "tf"), bar("Power", f.PGUsed, f.PGCap, "MW")}
}

func sortedNames(m map[string]float64) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		ti, tj := piplan.TierRank(piplan.TierOf(out[i])), piplan.TierRank(piplan.TierOf(out[j]))
		if ti != tj {
			return ti > tj
		}
		return out[i] < out[j]
	})
	return out
}

// planFromRequest reads ?plan= for the page.
func planFromRequest(r *http.Request) string {
	t := strings.TrimSpace(r.URL.Query().Get("plan"))
	if len(t) > 40 {
		return ""
	}
	return t
}
