package app

// ---------------------------------------------------------------------------
// The battle report pages, public to everyone (public_battles.go builds
// what they show):
//
//	GET /intel/battles/            the battles, by place or by who fought, in any order
//	GET /intel/battles/{id}/       one battle, one view at a time:
//	    (no tab)                   who was there, a side to a column
//	    ?tab=summary               the best kills, the ships lost, the damage
//	    ?tab=timeline              when the ships went, and each loss
//	    ?tab=damage                damage by pilot, ship, corporation or alliance
//	    ?tab=ships                 how many of each ship, side by side
//
// A page reads one stored row, whatever the size of the battle, and draws
// at most battleRows rows of a list.
// ---------------------------------------------------------------------------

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
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	goccyjson "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	"evesynapse/internal/battle"
	"evesynapse/internal/card"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
)

const (
	battleRows     = 40 // of a list on a report
	battleListRows = 40 // of the list of battles
	battleShipKeys = 18 // of the ships under a side
	battleGroups   = 40 // of the groups on a side
	battleDots     = 40 // of a side's losses drawn on the timeline
)

func battlePath(id int64) string { return "/intel/battles/" + strconv.FormatInt(id, 10) + "/" }

// brParty is a pilot, corporation or alliance as a report shows it.
type brParty struct {
	Name, Href, Img string
}

// brSide is one side of a battle.
type brSide struct {
	N      int // 1, 2 or 3, in the order of the report; names its color
	Name   string
	Href   string
	Logo   string
	Third  bool   // it fought both of the others
	More   int    // groups besides the one that names it
	Others int64  // More, for a figure
	On     bool   // the side to show where there is room for one
	Pick   string // the address that shows it there
	Pilots int64

	Lost       int64
	Value      string // ISK it lost
	Destroyed  string
	Damage     string
	Share      float64 // percent of the ISK the battle cost
	Efficiency int     // percent of the ISK it had a hand in that the others lost

	Groups     []brGroup
	AllGroups  int64
	MoreGroups int

	Rows  []brRow
	Found int
	Nav   *module.PageNav
	Ships []brCount
	Rest  int // kinds of ship not in Ships

	TopKills   []brLoss
	TopShips   []brBar
	TopDealers []brBar
	Stay       []brFact
}

// brFact is a figure with its name.
type brFact struct{ Label, Value, Sub string }

// brTurn is one moment the battle turned on.
type brTurn struct {
	At   string
	Side int
	What string
	Text string
	Href string // the killmail it is about
}

type brGroup struct {
	brParty
	Pilots, Lost int
	Value        string
}

// brRow is one pilot, or one structure.
type brRow struct {
	Mine       bool
	Pilot      brParty
	Ship       int64
	ShipName   string
	More       int // other ships the pilot flew
	Pod        bool
	Corp, Ally brParty
	Value      string
	Kill       int64 // the loss that cost the most
	Damage     string
	Pct        string
	Kills      int
	FinalBlows int
}

// brCount is how many of a ship there were.
type brCount struct {
	Ship   int64
	Name   string
	Count  int
	Lost   int
	damage int64
	Damage string
	Pct    float64 // of the longest bar in the list
}

// brBar is a line of a ranked list with its bar.
type brBar struct {
	brParty
	Ship  int64
	Sub   string
	Value string
	Pct   float64
	Side  int
}

// brLoss is one ship lost.
type brLoss struct {
	ID        int64
	At        string
	Ship      int64
	ShipName  string
	Pilot     brParty
	Side, By  int
	Group     string
	ByName    string
	Value     string
	Attackers int
}

// brChart is ships lost over time, a bar to a step of the clock.
type brChart struct {
	Step  string
	Max   int
	Bars  []brChartBar
	Ticks []brTick
	Lanes []brLane
}

type brLane struct {
	Side int
	Name string
	Dots []brDot
}

type brChartBar struct {
	X, W  float64
	Parts []brChartPart
	Label string
	Clock string
	Tip   string
}

type brChartPart struct {
	Side int
	Y, H float64
}

// brDot is a loss on a side's line of the timeline, bigger the more it
// cost.
type brDot struct {
	Pct   float64
	Size  int // 1 to 4
	ID    int64
	Title string
}

type brTick struct {
	Pct   float64
	Label string
}

type brShipRow struct {
	Ship  int64
	Name  string
	Total int64
	Sides []brShipSide
	order int // of its kind among the others
}

// brShipTable counts ships, or kinds of ship, side by side.
type brShipTable struct {
	What  string
	Sides []*brSide
	Total []int64 // of each side, over the whole list; nil when the rows are a page of it
	Rows  []brShipRow
}

type brShipSide struct {
	Side        int
	Count, Lost int64
	Pct         float64
}

// battleReportView is one battle's page.
type battleReportView struct {
	ID     int64
	Path   string
	System struct {
		ID      int64
		Name    string
		SecText string
		SecTier int
		Region  string
		RegID   int64
	}
	At      time.Time
	Day     string
	From    string
	To      string
	Length  string
	Settled bool
	BuiltAt string
	Share   *module.ShareCard

	Pilots int64
	Lost   int64
	Value  string
	Sides  []*brSide
	Tabs   []module.NavLink
	Tab    string

	Q    string
	Best []brLoss // the kills that cost the most

	Turns  []brTurn
	Chart  *brChart
	Order  []module.NavLink
	Losses []brLoss
	Nav    *module.PageNav

	By     []module.NavLink
	Only   []module.NavLink
	Damage struct {
		Total, Pilots, Ships string
		What                 string
		Rows                 []brDamage
	}

	ClassTable brShipTable
	ShipTable  brShipTable
}

type brDamage struct {
	Rank int
	brBar
	Ships   []brCount // the four that did the most, and the bar's parts
	ByShip  []string  // the first three of them with their damage, when there is more than one
	Rest    int
	RestPct float64
	Share   string
	Kills   int
}

// battleNames resolves what a report shows by id.
type battleNames struct{ *killNames }

func (n battleNames) group(g battle.Group, size int) brParty {
	switch g.Kind {
	case battle.Alliance:
		return n.alliancer(g.ID, size)
	case battle.Corporation:
		return n.corper(g.ID, size)
	}
	return n.pilot(g.ID, size)
}

func (n battleNames) alliancer(id int64, size int) brParty {
	if id <= 0 {
		return brParty{}
	}
	return brParty{Name: n.alliance(id), Href: fmt.Sprintf("/alliance/?alliance=%d", id),
		Img: fmt.Sprintf("https://images.evetech.net/alliances/%d/logo?size=%d", id, size)}
}

func (n battleNames) corper(id int64, size int) brParty {
	if id <= 0 {
		return brParty{}
	}
	return brParty{Name: n.corp(id), Href: fmt.Sprintf("/corporation/?corporation=%d", id),
		Img: fmt.Sprintf("https://images.evetech.net/corporations/%d/logo?size=%d", id, size)}
}

func (n battleNames) pilot(id int64, size int) brParty {
	return brParty{Name: n.character(id), Href: fmt.Sprintf("/pilot/?character=%d", id), Img: portraitOfAny(id, size)}
}

// loadBattle reads one battle with its report.
func (app *Application) loadBattle(ctx context.Context, id int64) (db.GetBattleRow, *battle.Report, error) {
	b, err := app.queries.GetBattle(ctx, id)
	if err != nil {
		return b, nil, err
	}
	raw, err := killDetailRaw(b.Body)
	if err != nil {
		return b, nil, err
	}
	var r battle.Report
	if err := goccyjson.Unmarshal(raw, &r); err != nil {
		return b, nil, err
	}
	return b, &r, nil
}

// handlePublicBattle is GET /intel/battles/{id}/.
func (app *Application) handlePublicBattle(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	b, report, err := app.loadBattle(ctx, id)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("battles: open %d: %v", id, err)
		} else if to, err := app.queries.GetBattleMove(ctx, id); err == nil {
			u := url.URL{Path: battlePath(to), RawQuery: r.URL.RawQuery}
			http.Redirect(w, r, u.String(), http.StatusMovedPermanently)
			return
		}
		http.NotFound(w, r)
		return
	}
	data := app.publicPage(ctx)
	n := battleNames{app.newKillNames(ctx)}
	v := newBattleView(n, b, report)
	x := &battlePage{app: app, names: n, report: report, view: v, query: r.URL.Query(), mine: app.viewerCharacters(ctx, app.userID(ctx))}
	x.fill()
	data.BattleReport = v
	data.Look = app.pageLook(r)
	title := "Battle in " + v.System.Name
	v.Share = battleShareCard(id, v.System.Name, "Anyone can open the link. The report is made of public killmails only.")
	data.HeadMeta = app.HeadMeta(module.PageMeta{Title: title, CanonicalPath: v.Path, ImagePath: v.Path + "card.png",
		Description: fmt.Sprintf("%s, %s: %d pilots, %d ships lost, %s ISK destroyed.", v.versus(), v.Day, v.Pilots, v.Lost, v.Value)})
	app.kickNameResolve()
	app.render(ctx, w, http.StatusOK, "battle_report.html", data)
}

// publicBattleCard is a battle's card: who fought, a bar for the ISK
// each side lost, and what it came to. The card package draws the bars
// in the pages' side colors (layout.css --side-1 to --side-3).
func publicBattleCard(v *battleReportView, built time.Time) cardJob {
	c := card.Card{Kind: "BATTLE REPORT", Title: "Battle in " + v.System.Name,
		Subtitle: v.At.UTC().Format("2006-01-02 15:04") + " EVE, " + v.Length + ", " + v.System.Region}
	c.Stats = []card.Stat{
		{Label: "PILOTS", Value: card.Figure(esi.FormatInt(v.Pilots))},
		{Label: "SHIPS LOST", Value: card.Figure(esi.FormatInt(v.Lost))},
		{Label: "ISK DESTROYED", Value: card.Figure(v.Value)},
	}
	c.BarsLabel = "ISK EFFICIENCY"
	for i, s := range v.Sides {
		c.Bars = append(c.Bars, card.Bar{Label: s.Name, Count: fmt.Sprintf("%d%%", s.Efficiency), Frac: float64(s.Efficiency) / 100, Color: card.Sides[i]})
	}
	return cardJob{key: "public-battle:" + strconv.FormatInt(v.ID, 10), version: cardVersion(built.UTC().Format(time.RFC3339), "", c), card: c, maxAge: time.Hour}
}

// handlePublicBattleCard is GET /intel/battles/{id}/card.png.
func (app *Application) handlePublicBattleCard(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	b, report, err := app.loadBattle(r.Context(), id)
	if err != nil {
		app.serveFallbackCard(w)
		return
	}
	v := newBattleView(battleNames{app.newKillNames(r.Context())}, b, report)
	app.serveCard(w, r, publicBattleCard(v, b.BuiltAt))
}

// versus names the two sides.
func (v *battleReportView) versus() string {
	return v.Sides[0].Name + " against " + v.Sides[1].Name
}

func percent(part, whole float64) float64 {
	if whole <= 0 {
		return 0
	}
	return part / whole * 100
}

func newBattleView(n battleNames, b db.GetBattleRow, r *battle.Report) *battleReportView {
	v := &battleReportView{ID: b.ID, Path: battlePath(b.ID), At: r.Start, Day: r.Start.UTC().Format("2 Jan 2006"),
		From: r.Start.UTC().Format("15:04"), To: r.End.UTC().Format("15:04"), Length: battleTook(r.End.Sub(r.Start)),
		Settled: b.Settled, BuiltAt: b.BuiltAt.UTC().Format("15:04"), Pilots: int64(b.Pilots), Lost: int64(len(r.Losses)), Value: humanize.ISKCompact(b.Value)}
	sys := n.system(b.SystemID)
	v.System.ID, v.System.Name = b.SystemID, sys.Name
	v.System.SecText, v.System.SecTier = secRound(sys.Security)
	v.System.RegID, v.System.Region = b.RegionID, n.region(b.RegionID)
	for i, s := range r.Sides {
		side := &brSide{N: i + 1, Pilots: int64(s.Pilots), Lost: int64(s.Lost), Value: humanize.ISKCompact(s.Value), Destroyed: humanize.ISKCompact(s.Destroyed),
			Damage: battleDamage(s.Damage), Share: percent(s.Value, b.Value), Efficiency: int(math.Round(percent(s.Destroyed, s.Destroyed+s.Value)))}
		lead := n.group(s.Groups[0].Group, 64)
		side.Name, side.Href, side.Logo, side.More = lead.Name, lead.Href, lead.Img, len(s.Groups)-1
		side.Third, side.Others = s.Both, int64(side.More)
		v.Sides = append(v.Sides, side)
	}
	return v
}

// battleTook writes a length of time the way people say it.
func battleTook(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	switch {
	case m < 60:
		return fmt.Sprintf("%d min", max(m, 1))
	case m%60 == 0:
		return fmt.Sprintf("%d h", m/60)
	}
	return fmt.Sprintf("%d h %d min", m/60, m%60)
}

// battlePage fills in the view one request asked for.
type battlePage struct {
	app    *Application
	names  battleNames
	report *battle.Report
	view   *battleReportView
	query  url.Values
	mine   map[int64]bool
}

var battleTabs = []struct {
	key, label string
	fill       func(*battlePage)
}{
	{"", "Pilots", (*battlePage).pilots},
	{"summary", "Summary", (*battlePage).summary},
	{"timeline", "Timeline", (*battlePage).timeline},
	{"damage", "Damage", (*battlePage).damage},
	{"ships", "Ships", (*battlePage).ships},
}

func (x *battlePage) fill() {
	tab, fill := "", (*battlePage).pilots
	for _, t := range battleTabs {
		if t.key == x.query.Get("tab") {
			tab, fill = t.key, t.fill
		}
	}
	x.view.Tab = tab
	for _, t := range battleTabs {
		href := x.view.Path
		if t.key != "" {
			href += "?tab=" + t.key
		}
		x.view.Tabs = append(x.view.Tabs, module.NavLink{Label: t.label, Href: href, Active: t.key == tab})
	}
	on := 0
	if s, err := strconv.Atoi(x.query.Get("side")); err == nil && s >= 1 && s <= len(x.view.Sides) {
		on = s - 1
	}
	for i, s := range x.view.Sides {
		s.On = i == on
		s.Pick = x.href("side", strconv.Itoa(s.N))
	}
	fill(x)
}

// href is this page with some of its choices changed; an empty value
// takes the choice off. Any change goes back to the first page of lists.
func (x *battlePage) href(set ...string) string {
	q := url.Values{}
	for _, k := range []string{"tab", "side", "by", "order", "q"} {
		if v := x.query.Get(k); v != "" {
			q.Set(k, v)
		}
	}
	for i := 0; i+1 < len(set); i += 2 {
		if set[i+1] == "" {
			q.Del(set[i])
		} else {
			q.Set(set[i], set[i+1])
		}
	}
	if len(q) == 0 {
		return x.view.Path
	}
	return x.view.Path + "?" + q.Encode()
}

func (x *battlePage) page(key string) int {
	p, _ := strconv.Atoi(x.query.Get(key))
	return max(p, 1)
}

// window is the part of total rows on this page of a list, with its pager.
func (x *battlePage) window(key, land string, total int) (lo, hi int, nav *module.PageNav) {
	p := x.page(key)
	lo, hi, pages := module.PageWindow(p, total, battleRows)
	return lo, hi, module.BuildPageNav(p, pages, total, land, func(p int) string { return x.href(key, module.PageParam(p)) })
}

func (x *battlePage) loss(l battle.Loss) brLoss {
	p := x.report.Pilots[l.Pilot]
	out := brLoss{ID: l.ID, At: x.report.Start.Add(time.Duration(l.At) * time.Second).UTC().Format("15:04:05"),
		Ship: l.Ship, ShipName: x.names.typeName(l.Ship), Side: p.Side + 1, By: l.By + 1, ByName: x.view.Sides[l.By].Name,
		Value: humanize.ISKCompact(l.Value), Attackers: l.Attackers, Pilot: x.who(p)}
	g := battle.Party{Character: p.Character, Corporation: p.Corporation, Alliance: p.Alliance}.Group()
	if g.Kind != battle.Pilot {
		out.Group = x.names.group(g, 32).Name
	}
	return out
}

// who names a pilot, or for a structure the corporation that had it.
func (x *battlePage) who(p battle.Entry) brParty {
	if p.Character > 0 {
		return x.names.pilot(p.Character, 64)
	}
	return x.names.corper(p.Corporation, 64)
}

// byValue lists the losses that pass keep, the dearest first.
func (x *battlePage) byValue(keep func(battle.Loss) bool) []battle.Loss {
	var out []battle.Loss
	for _, l := range x.report.Losses {
		if keep(l) {
			out = append(out, l)
		}
	}
	slices.SortStableFunc(out, func(a, b battle.Loss) int { return cmp.Compare(b.Value, a.Value) })
	return out
}

func (x *battlePage) losses(ls []battle.Loss, most int) []brLoss {
	out := make([]brLoss, 0, min(len(ls), most))
	for _, l := range ls[:min(len(ls), most)] {
		out = append(out, x.loss(l))
	}
	return out
}

// mainShip is the ship a pilot is listed with: the dearest one lost, else
// the one that did the most damage. more is how many others there were.
func (x *battlePage) mainShip(p battle.Entry, value map[int64]float64) (ship battle.Hull, more int, pod bool) {
	best := -1.0
	for _, h := range p.Hulls {
		if battle.IsCapsule(h.Ship) {
			pod = pod || h.Loss > 0
			if ship.Ship == 0 {
				ship = h
			}
			continue
		}
		more++
		w := float64(h.Damage) / 1e12
		if h.Loss > 0 {
			w = 1 + value[h.Loss]
		}
		if w > best || battle.IsCapsule(ship.Ship) {
			best, ship = w, h
		}
	}
	return ship, max(more-1, 0), pod && !battle.IsCapsule(ship.Ship)
}

func (x *battlePage) lossValues() map[int64]float64 {
	m := make(map[int64]float64, len(x.report.Losses))
	for _, l := range x.report.Losses {
		m[l.ID] = l.Value
	}
	return m
}

// search finds the pilots that answer the search box: by name, ship,
// corporation or alliance. One query reads the names.
func (x *battlePage) search(q string) func(battle.Entry) bool {
	if q == "" {
		return func(battle.Entry) bool { return true }
	}
	asked := map[int64]bool{}
	for _, p := range x.report.Pilots {
		asked[p.Character], asked[p.Corporation], asked[p.Alliance] = true, true, true
	}
	delete(asked, 0)
	found, err := x.app.queries.ListNamesHolding(x.names.ctx, db.ListNamesHoldingParams{Ids: slices.Collect(maps.Keys(asked)), Part: q})
	if err != nil {
		logging.Warnf("battles: search %d: %v", x.view.ID, err)
	}
	named := map[int64]bool{}
	for _, id := range found {
		named[id] = true
	}
	q = strings.ToLower(q)
	return func(p battle.Entry) bool {
		return named[p.Character] || named[p.Corporation] || named[p.Alliance] || slices.ContainsFunc(p.Hulls, func(h battle.Hull) bool {
			return strings.Contains(strings.ToLower(x.names.typeName(h.Ship)), q)
		})
	}
}

func (x *battlePage) pilots() {
	v, r := x.view, x.report
	v.Q = strings.TrimSpace(x.query.Get("q"))
	answers := x.search(v.Q)
	if v.Q == "" {
		v.Best = x.losses(x.byValue(func(battle.Loss) bool { return true }), 5)
	}
	value := x.lossValues()
	for i, s := range v.Sides {
		groups := r.Sides[i].Groups
		s.AllGroups, s.MoreGroups = int64(len(groups)), max(0, len(groups)-battleGroups)
		for _, g := range groups[:len(groups)-s.MoreGroups] {
			s.Groups = append(s.Groups, brGroup{x.names.group(g.Group, 32), g.Pilots, g.Lost, humanize.ISKCompact(g.Value)})
		}
		var on []battle.Entry
		for _, p := range r.Pilots {
			if p.Side == i && answers(p) {
				on = append(on, p)
			}
		}
		// The viewer's own pilots first, whatever they flew.
		slices.SortStableFunc(on, func(a, b battle.Entry) int { return cmp.Compare(x.first(a), x.first(b)) })
		s.Found = len(on)
		lo, hi, nav := x.window([]string{"a", "b", "c"}[i], "br-side-"+strconv.Itoa(s.N), len(on))
		s.Nav = nav
		for _, p := range on[lo:hi] {
			s.Rows = append(s.Rows, x.row(p, r.Sides[i].Damage, value))
		}
		ships := x.count(i)
		s.Ships = ships[:min(len(ships), battleShipKeys)]
		s.Rest = len(ships) - len(s.Ships)
	}
}

func (x *battlePage) first(p battle.Entry) int {
	if x.mine[p.Character] {
		return 0
	}
	return 1
}

func (x *battlePage) row(p battle.Entry, sideDamage int64, value map[int64]float64) brRow {
	ship, more, pod := x.mainShip(p, value)
	row := brRow{Mine: x.mine[p.Character], Ship: ship.Ship, ShipName: x.names.typeName(ship.Ship), More: more, Pod: pod,
		Corp: x.names.corper(p.Corporation, 32), Ally: x.names.alliancer(p.Alliance, 32), Kills: p.Kills, FinalBlows: p.FinalBlows}
	if p.Character > 0 {
		row.Pilot = x.names.pilot(p.Character, 64)
	}
	if p.Value > 0 {
		row.Value = humanize.ISKCompact(p.Value)
	}
	if ship.Loss > 0 {
		row.Kill = ship.Loss
	}
	if p.Damage > 0 {
		row.Damage = battleDamage(p.Damage)
		row.Pct = fmt.Sprintf("%.1f%%", percent(float64(p.Damage), float64(sideDamage)))
	}
	return row
}

// battleDamage writes damage short, as the lists have many of them.
func battleDamage(d int64) string {
	switch {
	case d >= 1e6:
		return fmt.Sprintf("%.2fM", float64(d)/1e6)
	case d >= 1e4:
		return fmt.Sprintf("%.1fk", float64(d)/1e3)
	}
	return esi.FormatInt(d)
}

// count lists the ships of one side, the biggest first, pods last. A ship
// lost and replaced by another of its kind counts twice.
func (x *battlePage) count(side int) []brCount {
	at := map[int64]int{}
	var out []brCount
	for _, p := range x.report.Pilots {
		if p.Side != side {
			continue
		}
		for _, h := range p.Hulls {
			if battle.IsCapsule(h.Ship) && h.Loss == 0 {
				continue
			}
			i, ok := at[h.Ship]
			if !ok {
				i = len(out)
				at[h.Ship] = i
				out = append(out, brCount{Ship: h.Ship, Name: x.names.typeName(h.Ship)})
			}
			out[i].Count++
			if h.Loss > 0 {
				out[i].Lost++
			}
		}
	}
	x.biggestFirst(out)
	return out
}

func (x *battlePage) biggestFirst(ships []brCount) {
	rank := func(c brCount) int {
		if battle.IsCapsule(c.Ship) {
			return 1 << 20
		}
		return x.app.battleShipRank(c.Ship)
	}
	slices.SortStableFunc(ships, func(a, b brCount) int {
		return cmp.Or(rank(a)-rank(b), b.Count-a.Count, cmp.Compare(a.Name, b.Name))
	})
}

func (x *battlePage) summary() {
	for i, s := range x.view.Sides {
		s.TopKills = x.losses(x.byValue(func(l battle.Loss) bool { return l.By == i && x.report.Pilots[l.Pilot].Side != i }), 3)

		cost := map[int64]float64{}
		lost := map[int64]int{}
		for _, l := range x.report.Losses {
			if x.report.Pilots[l.Pilot].Side == i {
				cost[l.Ship] += l.Value
				lost[l.Ship]++
			}
		}
		ships := make([]int64, 0, len(cost))
		for id := range cost {
			ships = append(ships, id)
		}
		slices.SortFunc(ships, func(a, b int64) int { return cmp.Or(cmp.Compare(cost[b], cost[a]), cmp.Compare(a, b)) })
		for _, id := range ships[:min(len(ships), 8)] {
			s.TopShips = append(s.TopShips, brBar{brParty: brParty{Name: x.names.typeName(id)}, Ship: id, Side: s.N,
				Sub: strconv.Itoa(lost[id]) + " lost", Value: humanize.ISKCompact(cost[id]), Pct: percent(cost[id], cost[ships[0]])})
		}

		var dealers []battle.Entry
		for _, p := range x.report.Pilots {
			if p.Side == i && p.Damage > 0 {
				dealers = append(dealers, p)
			}
		}
		slices.SortStableFunc(dealers, func(a, b battle.Entry) int { return cmp.Compare(b.Damage, a.Damage) })
		for _, p := range dealers[:min(len(dealers), 8)] {
			ship, _, _ := x.mainShip(p, nil)
			s.TopDealers = append(s.TopDealers, brBar{brParty: x.who(p), Ship: ship.Ship, Side: s.N, Sub: x.names.typeName(ship.Ship),
				Value: battleDamage(p.Damage), Pct: percent(float64(p.Damage), float64(dealers[0].Damage))})
		}
		s.Stay = x.staying(i)
	}
}

// staying is how one side kept itself in the fight.
func (x *battlePage) staying(side int) []brFact {
	st, pilots := x.report.Staying(side), float64(max(x.view.Sides[side].Pilots, 1))
	died := 0
	for _, p := range x.report.Pilots {
		if p.Side == side && p.Character > 0 && slices.ContainsFunc(p.Hulls, func(h battle.Hull) bool { return h.Loss > 0 }) {
			died++
		}
	}
	out := []brFact{
		{"Pilots who lost a ship", esi.FormatInt(int64(died)), fmt.Sprintf("%.0f%% of the side", percent(float64(died), pilots))},
		{"Pilots who reshipped", esi.FormatInt(int64(st.Reshipped)), fmt.Sprintf("%.0f%% of the side", percent(float64(st.Reshipped), pilots))},
		{"Ships per pilot", fmt.Sprintf("%.1f", float64(st.Ships)/pilots), ""},
	}
	if st.Reshipped > 0 {
		out = append(out, brFact{"Back on a killmail after", battleTook(time.Duration(st.Back) * time.Second), "half were faster"})
	}
	if st.LastLoss >= 0 {
		out = append(out, brFact{"Last ship lost", x.clock(st.LastLoss), "EVE"})
	}
	return out
}

// clock is the EVE time a number of seconds into the battle.
func (x *battlePage) clock(at int) string {
	return x.report.Start.Add(time.Duration(at) * time.Second).UTC().Format("15:04")
}

// turns writes out the moments the battle turned on.
func (x *battlePage) turns() []brTurn {
	moments := x.report.Moments(x.app.battleShipRank)
	out := make([]brTurn, 0, len(moments))
	for _, m := range moments {
		t := brTurn{At: x.clock(m.At), Side: m.Side + 1}
		switch m.Kind {
		case battle.TookLead:
			t.What, t.Text = "Took the lead in ISK destroyed and kept it", x.view.Sides[m.Side].Name
			if m.At == x.report.Losses[0].At {
				t.What = "Led in ISK destroyed from the first kill"
			}
		case battle.FirstCapital:
			l := x.loss(x.report.Losses[m.Loss])
			t.What, t.Text, t.Href = "First capital lost", fmt.Sprintf("%s, %s, %s ISK", l.ShipName, l.Pilot.Name, l.Value), fmt.Sprintf("/intel/kill/%d/", l.ID)
		case battle.Heaviest:
			t.Side, t.What, t.Text = 0, "The ten heaviest minutes start", fmt.Sprintf("%s ISK in %s ships", humanize.ISKCompact(m.Value), battleNum(int64(m.Ships)))
		case battle.Pause:
			t.Side, t.What, t.Text = 0, "The longest pause starts", battleTook(time.Duration(m.Long)*time.Second)+" without a loss"
		case battle.LastLoss:
			t.What, t.Text = "Lost its last ship", x.view.Sides[m.Side].Name
		}
		out = append(out, t)
	}
	return out
}

func (x *battlePage) timeline() {
	v, r := x.view, x.report
	v.Turns, v.Chart = x.turns(), x.chart()
	heavy := x.query.Get("order") != "time"
	v.Order = []module.NavLink{{Label: "Heaviest first", Href: x.href("order", ""), Active: heavy}, {Label: "As they fell", Href: x.href("order", "time"), Active: !heavy}}
	list := r.Losses
	if heavy {
		list = x.byValue(func(battle.Loss) bool { return true })
	}
	lo, hi, nav := x.window("page", "br-losses", len(list))
	v.Nav, v.Losses = nav, x.losses(list[lo:hi], battleRows)
}

const (
	brChartW = 720.0
	brChartH = 180.0
)

// chart draws the ships lost in each step of the clock, the steps wide
// enough that at most 48 of them cover the battle.
func (x *battlePage) chart() *brChart {
	r := x.report
	step := time.Minute
	for _, m := range []int{1, 2, 5, 10, 15, 30, 60, 120, 240} {
		step = time.Duration(m) * time.Minute
		if r.End.Sub(r.Start)/step < 48 {
			break
		}
	}
	first := r.Start.Truncate(step)
	n := int(r.End.Sub(first)/step) + 1
	sides := len(r.Sides)
	counts := make([][]int, n)
	for i := range counts {
		counts[i] = make([]int, sides)
	}
	c := &brChart{Step: "minute"}
	if step > time.Minute {
		c.Step = fmt.Sprintf("%d minutes", int(step/time.Minute))
	}
	for _, l := range r.Losses {
		i := int(r.Start.Add(time.Duration(l.At)*time.Second).Sub(first) / step)
		counts[min(i, n-1)][r.Pilots[l.Pilot].Side]++
	}
	for _, row := range counts {
		total := 0
		for _, k := range row {
			total += k
		}
		c.Max = max(c.Max, total)
	}
	w := brChartW / float64(n)
	for i, row := range counts {
		at := first.Add(time.Duration(i) * step).UTC()
		b := brChartBar{X: float64(i) * w, W: w, Clock: at.Format("15:04")}
		y := brChartH
		var tip [][]string
		var says []string
		for s, k := range row {
			if k == 0 {
				continue
			}
			h := float64(k) / float64(c.Max) * (brChartH - 6)
			y -= h
			b.Parts = append(b.Parts, brChartPart{Side: s + 1, Y: y, H: h})
			tip = append(tip, []string{x.view.Sides[s].Name, strconv.Itoa(k)})
			says = append(says, fmt.Sprintf("%s lost %d", x.view.Sides[s].Name, k))
		}
		if len(tip) == 0 {
			tip, says = [][]string{{"Ships lost", "0"}}, []string{"no ships lost"}
		}
		j, _ := json.Marshal(tip)
		b.Tip, b.Label = string(j), b.Clock+": "+strings.Join(says, ", ")
		c.Bars = append(c.Bars, b)
	}
	c.Lanes = make([]brLane, sides)
	for i := range c.Lanes {
		c.Lanes[i].Side, c.Lanes[i].Name = i+1, x.view.Sides[i].Name
	}
	heavy := x.byValue(func(l battle.Loss) bool { return !battle.IsCapsule(l.Ship) })
	span := (time.Duration(n) * step).Seconds()
	for _, l := range heavy {
		side := r.Pilots[l.Pilot].Side
		if len(c.Lanes[side].Dots) == battleDots {
			continue
		}
		size := 1 + int(math.Round(3*math.Sqrt(percent(l.Value, heavy[0].Value)/100)))
		c.Lanes[side].Dots = append(c.Lanes[side].Dots, brDot{ID: l.ID, Size: size,
			Pct:   (r.Start.Sub(first).Seconds() + float64(l.At)) / span * 100,
			Title: fmt.Sprintf("%s, %s ISK", x.names.typeName(l.Ship), humanize.ISKCompact(l.Value))})
	}
	every := max(1, int(math.Ceil(float64(n)/6)))
	for i := 0; i < n; i += every {
		c.Ticks = append(c.Ticks, brTick{Pct: float64(i) / float64(n) * 100, Label: c.Bars[i].Clock})
	}
	return c
}

var battleDamageBy = []struct{ key, label, what string }{
	{"", "Pilot", "Pilot"}, {"ship", "Ship", "Ship"}, {"corporation", "Corporation", "Corporation"}, {"alliance", "Alliance", "Alliance"},
}

func (x *battlePage) damage() {
	v, r := x.view, x.report
	by, what := "", "Pilot"
	for _, b := range battleDamageBy {
		if b.key == x.query.Get("by") {
			by, what = b.key, b.what
		}
	}
	for _, b := range battleDamageBy {
		v.By = append(v.By, module.NavLink{Label: b.label, Href: x.href("by", b.key), Active: b.key == by})
	}
	only := -1
	if s, err := strconv.Atoi(x.query.Get("side")); err == nil && s >= 1 && s <= len(v.Sides) {
		only = s - 1
	}
	v.Only = append(v.Only, module.NavLink{Label: "Every side", Href: x.href("side", ""), Active: only < 0})
	for i, s := range v.Sides {
		v.Only = append(v.Only, module.NavLink{Label: s.Name, Href: x.href("side", strconv.Itoa(s.N)), Active: only == i})
	}

	type line struct {
		who    battle.Entry
		id     int64
		side   int
		damage int64
		kills  int
		ships  map[int64]*brCount
	}
	index := map[[2]int64]*line{}
	var lines []*line
	total, all, dealt := int64(0), int64(0), 0
	kinds := map[int64]bool{}
	for _, p := range r.Pilots {
		for _, h := range p.Hulls {
			if !battle.IsCapsule(h.Ship) {
				kinds[h.Ship] = true
			}
		}
		all += p.Damage
		if p.Damage > 0 {
			dealt++
		}
		if only >= 0 && p.Side != only {
			continue
		}
		total += p.Damage
		add := func(id, damage int64, kills int, hulls []battle.Hull) {
			if damage <= 0 {
				return
			}
			k := [2]int64{id, int64(p.Side)}
			l := index[k]
			if l == nil {
				l = &line{who: p, id: id, side: p.Side, ships: map[int64]*brCount{}}
				index[k] = l
				lines = append(lines, l)
			}
			l.damage += damage
			l.kills += kills
			for _, h := range hulls {
				if h.Damage <= 0 {
					continue
				}
				if l.ships[h.Ship] == nil {
					l.ships[h.Ship] = &brCount{Ship: h.Ship, Name: x.names.typeName(h.Ship)}
				}
				l.ships[h.Ship].Count++
				l.ships[h.Ship].damage += h.Damage
				if h.Loss > 0 {
					l.ships[h.Ship].Lost++
				}
			}
		}
		switch by {
		case "ship":
			for _, h := range p.Hulls {
				add(h.Ship, h.Damage, h.Kills, nil)
			}
		case "corporation":
			add(p.Corporation, p.Damage, p.Kills, p.Hulls)
		case "alliance":
			add(p.Alliance, p.Damage, p.Kills, p.Hulls)
		default:
			add(p.Character, p.Damage, p.Kills, p.Hulls)
		}
	}
	v.Damage.Total, v.Damage.Pilots, v.Damage.What = battleDamage(all), esi.FormatInt(int64(dealt)), what
	v.Damage.Ships = strconv.Itoa(len(kinds))
	slices.SortStableFunc(lines, func(a, b *line) int { return cmp.Compare(b.damage, a.damage) })
	lo, hi, nav := x.window("page", "br-damage", len(lines))
	v.Nav = nav
	for i, l := range lines[lo:hi] {
		d := brDamage{Rank: lo + i + 1, Kills: l.kills, Share: fmt.Sprintf("%.1f%%", percent(float64(l.damage), float64(total)))}
		d.Value, d.Side, d.Pct = battleDamage(l.damage), l.side+1, percent(float64(l.damage), float64(lines[0].damage))
		switch by {
		case "ship":
			d.Ship, d.brParty = l.id, brParty{Name: x.names.typeName(l.id), Img: ""}
		case "corporation":
			d.brParty = x.names.corper(l.id, 32)
			d.Sub = x.names.alliance(l.who.Alliance)
		case "alliance":
			d.brParty = x.names.alliancer(l.id, 32)
			if l.id <= 0 {
				d.brParty = brParty{Name: "No alliance"}
			}
		default:
			d.brParty = x.who(l.who)
			d.Sub = cmp.Or(x.names.alliance(l.who.Alliance), x.names.corp(l.who.Corporation))
		}
		for _, s := range l.ships {
			s.Damage, s.Pct = battleDamage(s.damage), percent(float64(s.damage), float64(lines[0].damage))
			d.Ships = append(d.Ships, *s)
		}
		slices.SortFunc(d.Ships, func(a, b brCount) int { return cmp.Or(cmp.Compare(b.damage, a.damage), cmp.Compare(a.Ship, b.Ship)) })
		if len(d.Ships) > 1 && by != "ship" {
			for _, s := range d.Ships[:min(len(d.Ships), 3)] {
				d.ByShip = append(d.ByShip, s.Name+" "+s.Damage)
			}
		}
		if len(d.Ships) > 4 {
			rest := 0.0
			for _, s := range d.Ships[4:] {
				rest += s.Pct
			}
			d.Rest, d.RestPct, d.Ships = len(d.Ships)-4, rest, d.Ships[:4]
		}
		v.Damage.Rows = append(v.Damage.Rows, d)
	}
}

func (x *battlePage) ships() {
	at := map[int64]int{}
	var all []brCount
	sides := map[int64][]brCount{}
	for i := range x.report.Sides {
		for _, c := range x.count(i) {
			j, ok := at[c.Ship]
			if !ok {
				j = len(all)
				at[c.Ship] = j
				all = append(all, brCount{Ship: c.Ship, Name: c.Name})
				sides[c.Ship] = make([]brCount, len(x.report.Sides))
			}
			all[j].Count += c.Count
			sides[c.Ship][i] = c
		}
	}
	x.biggestFirst(all)
	kinds := x.classes(all, sides)
	total := make([]int64, len(x.view.Sides))
	for _, r := range kinds {
		for i, s := range r.Sides {
			total[i] += s.Count
		}
	}
	x.view.ClassTable = brShipTable{"Kind", x.view.Sides, total, kinds}
	lo, hi, nav := x.window("page", "br-ships", len(all))
	x.view.Nav = nav
	rows := make([]brShipRow, len(all))
	for i, c := range all {
		rows[i] = shipRow(c, sides[c.Ship])
	}
	scaleRows(rows)
	x.view.ShipTable = brShipTable{What: "Ship", Sides: x.view.Sides, Rows: rows[lo:hi]}
}

func shipRow(c brCount, sides []brCount) brShipRow {
	row := brShipRow{Ship: c.Ship, Name: c.Name, Total: int64(c.Count)}
	for i, s := range sides {
		row.Sides = append(row.Sides, brShipSide{Side: i + 1, Count: int64(s.Count), Lost: int64(s.Lost)})
	}
	return row
}

// scaleRows gives each count its bar, the longest one full.
func scaleRows(rows []brShipRow) {
	most := int64(0)
	for _, r := range rows {
		for _, s := range r.Sides {
			most = max(most, s.Count)
		}
	}
	for _, r := range rows {
		for i := range r.Sides {
			r.Sides[i].Pct = percent(float64(r.Sides[i].Count), float64(most))
		}
	}
}

// classes adds the ships up by kind, the biggest first. Pods are left
// out: they are not something a side brought.
func (x *battlePage) classes(ships []brCount, sides map[int64][]brCount) []brShipRow {
	at := map[string]int{}
	var rows []brShipRow
	for _, c := range ships {
		if battle.IsCapsule(c.Ship) {
			continue
		}
		class, order := x.app.battleShipClass(c.Ship)
		i, ok := at[class]
		if !ok {
			i = len(rows)
			at[class] = i
			rows = append(rows, shipRow(brCount{Name: class}, make([]brCount, len(x.report.Sides))))
			rows[i].order = order
		}
		rows[i].Total += int64(c.Count)
		for j, s := range sides[c.Ship] {
			rows[i].Sides[j].Count += int64(s.Count)
			rows[i].Sides[j].Lost += int64(s.Lost)
		}
	}
	slices.SortFunc(rows, func(a, b brShipRow) int { return a.order - b.order })
	scaleRows(rows)
	return rows
}

// --- lists of battles ---

// battleLine is one battle in a list.
type battleLine struct {
	Href     string
	SystemID int64
	System   string
	SecText  string
	SecTier  int
	RegionID int64
	Region   string
	At       time.Time
	When     string
	Ago      string
	Length   string
	Kills    int64
	Pilots   int64
	Value    string
	Worth    float64 // Value as a number
	Settled  bool
	Sides    []battleLineSide
}

type battleLineSide struct {
	N      int
	Lead   brParty
	Others string // who else, for a hover
	More   int
	Pilots int
	Lost   int
	Share  float64 // percent of the ISK the battle cost
}

func (n battleNames) line(id, system, region int64, start, end time.Time, kills, pilots int32, value float64, settled bool, sides json.RawMessage) battleLine {
	sys := n.system(system)
	sec, tier := secRound(sys.Security)
	l := battleLine{Href: battlePath(id), SystemID: system, System: sys.Name, SecText: sec, SecTier: tier, RegionID: region, Region: n.region(region),
		At: start, When: start.UTC().Format("2006-01-02 15:04"), Ago: ageText(time.Now(), end), Length: battleTook(end.Sub(start)),
		Kills: int64(kills), Pilots: int64(pilots), Value: humanize.ISKCompact(value), Worth: value, Settled: settled}
	var brief []battleSideBrief
	_ = json.Unmarshal(sides, &brief)
	for i, s := range brief {
		if len(s.Groups) == 0 {
			continue
		}
		side := battleLineSide{N: i + 1, Lead: n.group(s.Groups[0], 32), More: len(s.Groups) - 1 + s.More, Pilots: s.Pilots, Lost: s.Lost, Share: percent(s.Value, value)}
		var others []string
		for _, g := range s.Groups[1:] {
			others = append(others, n.group(g, 32).Name)
		}
		if s.More > 0 {
			others = append(others, fmt.Sprintf("%d more", s.More))
		}
		side.Others = strings.Join(others, ", ")
		l.Sides = append(l.Sides, side)
	}
	return l
}

// who is who fought, as one line.
func (l battleLine) who() string {
	who := make([]string, 0, len(l.Sides))
	for _, s := range l.Sides {
		who = append(who, s.Lead.Name)
	}
	return strings.Join(who, " vs ")
}

// versus is who fought and how many they were, as one line.
func (l battleLine) versus() string {
	return fmt.Sprintf("%s, %s pilots", l.who(), battleNum(l.Pilots))
}

func (n battleNames) lines(rows []db.ListBattlesRow) []battleLine {
	out := make([]battleLine, len(rows))
	for i, r := range rows {
		out[i] = n.line(r.ID, r.SystemID, r.RegionID, r.StartedAt, r.EndedAt, r.Kills, r.Pilots, r.Value, r.Settled, r.Sides)
	}
	return out
}

// battleScopes are the killboard scopes that have battles.
var battleScopes = []string{"system", "region", "character", "corporation", "alliance"}

// battleScope narrows a list of battles to a killboard scope, and says
// whether the scope is one that has battles.
func battleScope(p *db.ListBattlesParams, kind string, id int64) bool {
	switch kind {
	case "system":
		p.SystemID = id
	case "region":
		p.RegionID = id
	case "character", "corporation", "alliance":
		p.Who = id
	default:
		return false
	}
	return true
}

// battlesOf lists the newest battles of a killboard scope, or of New Eden
// for an empty one. A scope with no battles of its own gives none.
func (app *Application) battlesOf(ctx context.Context, names *killNames, kind string, id int64, most int) []battleLine {
	p := db.ListBattlesParams{Sort: battleSorts[0].key, MaxRows: int64(most)}
	if !battleScope(&p, kind, id) && kind != "" {
		return nil
	}
	rows, err := app.queries.ListBattles(ctx, p)
	if err != nil {
		logging.Warnf("battles: list for %s %d: %v", kind, id, err)
	}
	return battleNames{names}.lines(rows)
}

// battleStripView is a row of battle cards another page shows
// (battletable.html, battle-strip).
type battleStripView struct {
	Title string
	Here  bool   // every battle is in the page's own system
	All   string // the full list, "" when there is nothing more to see
	Rows  []battleLine
}

const battleStripCards = 5

// battleStrip is the battles a killboard scope or a place shows: its newest
// ones, or for New Eden the heaviest of the last day. nil when there are none.
func (app *Application) battleStrip(ctx context.Context, names *killNames, kind string, id int64) *battleStripView {
	v := &battleStripView{Title: "Latest battles", All: "/intel/battles/"}
	switch kind {
	case "":
		v.Title = "Largest battles today"
		n := battleNames{names}
		rows, err := app.queries.ListTopBattles(ctx, db.ListTopBattlesParams{Since: time.Now().Add(-24 * time.Hour), MaxRows: battleStripCards})
		if err != nil {
			logging.Warnf("battles: the day's largest: %v", err)
		}
		for _, r := range rows {
			v.Rows = append(v.Rows, n.line(r.ID, r.SystemID, r.RegionID, r.StartedAt, r.EndedAt, r.Kills, r.Pilots, r.Value, r.Settled, r.Sides))
		}
	case "system", "region", "character", "corporation", "alliance":
		v.Here = kind == "system"
		v.Rows = app.battlesOf(ctx, names, kind, id, battleStripCards)
		v.All += "?" + kind + "=" + strconv.FormatInt(id, 10)
		if len(v.Rows) < battleStripCards {
			v.All = ""
		}
	}
	if len(v.Rows) == 0 {
		return nil
	}
	return v
}

// battleShareCard is the share dialog of one battle's public report. The
// report and a fleet's own page both open it.
func battleShareCard(id int64, system, lead string) *module.ShareCard {
	path, title := battlePath(id), "Battle in "+system
	return &module.ShareCard{ID: "battle-share", Title: "Share this battle", Lead: lead,
		Image: path + "card.png", Download: path + "card.png?download=1", Width: card.W, Height: card.H, Alt: "Card for the battle in " + system,
		Link: path, FileName: title + ".png", Note: "The link unfurls into this card in Discord, Slack and most chat apps."}
}

// publicBattleOf is the battle that holds the most of these kills, 0 for none.
func (app *Application) publicBattleOf(ctx context.Context, kills []int64) int64 {
	if len(kills) == 0 {
		return 0
	}
	rows, err := app.queries.ListBattlesHoldingKills(ctx, kills)
	if err != nil {
		logging.Warnf("battles: find the battle of %d kills: %v", len(kills), err)
	}
	if len(rows) == 0 {
		return 0
	}
	return rows[0].BattleID
}

// publicBattleLinks gives the report each kill is in, for the ones that are in
// one.
func (app *Application) publicBattleLinks(ctx context.Context, kills []int64) map[int64]string {
	out := map[int64]string{}
	if len(kills) == 0 {
		return out
	}
	rows, err := app.queries.ListBattleOfKills(ctx, kills)
	if err != nil {
		logging.Warnf("battles: link %d kills: %v", len(kills), err)
	}
	for _, r := range rows {
		out[r.KillmailID] = battlePath(r.BattleID)
	}
	return out
}

// battleSort is one order the list can take.
type battleSort struct {
	key   string // in the address, and what ListBattles calls it
	label string
	col   string // the table's column
	up    bool   // the smallest first
}

// battleSorts starts with the order the list opens in. A column's first
// order here is the one its header asks for first.
var battleSorts = []battleSort{
	{"new", "Newest", "started", false},
	{"old", "Oldest", "started", true},
	{"isk", "Most ISK destroyed", "value", false},
	{"isklow", "Least ISK destroyed", "value", true},
	{"pilots", "Most pilots", "pilots", false},
	{"pilotslow", "Fewest pilots", "pilots", true},
	{"losses", "Most ships lost", "kills", false},
	{"losseslow", "Fewest ships lost", "kills", true},
}

// after is where the page after this battle starts: what the list is
// sorted by, and the id that settles a tie.
func (o battleSort) after(r db.ListBattlesRow) string {
	by := float64(r.StartedAt.Unix())
	switch o.col {
	case "value":
		by = r.Value
	case "pilots":
		by = float64(r.Pilots)
	case "kills":
		by = float64(r.Kills)
	}
	return strconv.FormatFloat(by, 'f', -1, 64) + "." + strconv.FormatInt(r.ID, 10)
}

// battleListView is /intel/battles/.
type battleListView struct {
	Title  string
	Scope  string // the place, or who, the list is narrowed to
	Clear  string
	Missed string // a search nothing matched
	Kept   []battleKept
	Sizes  []module.NavLink
	Sorts  []module.Option
	Heads  map[string]battleHead // by column
	Order  string
	Top    []battleLine
	Rows   []battleLine
	Older  string
	First  string // the list's first page, "" when this is it
	Dated  bool   // newest first
}

// battleKept is a part of the address the search form carries along.
type battleKept struct{ Name, Value string }

// battleHead is a column header that sorts: where it leads, and the order
// the column is in now, as aria-sort has it.
type battleHead struct{ Href, Sorted string }

var battleSizes = []struct {
	pilots int
	label  string
}{{0, "Any size"}, {50, "50+ pilots"}, {200, "200+"}, {500, "500+"}}

// handlePublicBattles is GET /intel/battles/.
func (app *Application) handlePublicBattles(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	names := app.newKillNames(ctx)
	v := &battleListView{Title: "Battle Reports", Heads: map[string]battleHead{}}
	order := battleSorts[0]
	for _, o := range battleSorts {
		if o.key == q.Get("sort") {
			order = o
		}
	}
	p := db.ListBattlesParams{Sort: order.key, MaxRows: battleListRows}
	keep := url.Values{}
	if order != battleSorts[0] {
		keep.Set("sort", order.key)
	}
	for _, s := range battleSizes[1:] {
		if q.Get("pilots") == strconv.Itoa(s.pilots) {
			p.MinPilots = int64(s.pilots)
			keep.Set("pilots", q.Get("pilots"))
		}
	}
	// href is the list's address with one part of it changed, or left out
	// for an empty value.
	href := func(key, value string) string {
		set := maps.Clone(keep)
		set.Set(key, value)
		if value == "" {
			set.Del(key)
		}
		if len(set) == 0 {
			return "/intel/battles/"
		}
		return "/intel/battles/?" + set.Encode()
	}
	v.Clear = href("", "")
	find := strings.TrimSpace(q.Get("q"))
	if find != "" {
		if hits, _ := app.battleSearch(ctx, find, app.userID(ctx)); len(hits) > 0 {
			http.Redirect(w, r, href(hits[0].Kind, strconv.FormatInt(hits[0].ID, 10)), http.StatusFound)
			return
		}
		v.Missed = find
	}
	for _, kind := range battleScopes {
		if id, _ := strconv.ParseInt(q.Get(kind), 10, 64); id > 0 && v.Scope == "" {
			battleScope(&p, kind, id)
			v.Scope = names.scopeName(kind, id)
			v.Title = "Battles in " + v.Scope
			if p.Who > 0 {
				v.Title = "Battles with " + v.Scope
			}
			v.Kept = append(v.Kept, battleKept{kind, strconv.FormatInt(id, 10)})
			keep.Set(kind, strconv.FormatInt(id, 10))
		}
	}
	// The form sends an empty search along with a new order: answer with
	// the list's own short address.
	if find == "" && q.Has("q") {
		http.Redirect(w, r, href("", ""), http.StatusFound)
		return
	}
	if p.MinPilots > 0 {
		v.Kept = append(v.Kept, battleKept{"pilots", keep.Get("pilots")})
	}
	for _, s := range battleSizes {
		pilots := ""
		if s.pilots > 0 {
			pilots = strconv.Itoa(s.pilots)
		}
		v.Sizes = append(v.Sizes, module.NavLink{Label: s.label, Href: href("pilots", pilots), Active: int64(s.pilots) == p.MinPilots})
	}
	v.Order, v.Dated = order.label, order == battleSorts[0]
	for _, o := range battleSorts {
		v.Sorts = append(v.Sorts, module.Option{Value: o.key, Label: o.label, Selected: o == order})
		// A header leads to its column's first order, and from there to
		// the other one.
		h, seen := v.Heads[o.col]
		if !seen || h.Sorted == "descending" {
			key := o.key
			if o == battleSorts[0] {
				key = ""
			}
			h.Href = href("sort", key)
		}
		if o == order {
			h.Sorted = "descending"
			if o.up {
				h.Sorted = "ascending"
			}
		}
		v.Heads[o.col] = h
	}
	if before := q.Get("before"); before != "" {
		dot := max(strings.LastIndexByte(before, '.'), 0)
		by, err1 := strconv.ParseFloat(before[:dot], 64)
		id, err2 := strconv.ParseInt(strings.TrimPrefix(before[dot:], "."), 10, 64)
		// Past any time or figure a battle has, the database refuses it.
		if err1 == nil && err2 == nil && id > 0 && math.Abs(by) < 1e18 && (order.col != "started" || math.Abs(by) < 1e11) {
			p.BeforeKey, p.BeforeID, v.First = by, id, href("", "")
		}
	}
	data := app.publicPage(ctx)
	rows, err := app.queries.ListBattles(ctx, p)
	if err != nil {
		logging.Errorf("battles: list: %v", err)
		data.Error = "Could not load the battles. Try again in a minute."
	}
	n := battleNames{names}
	v.Rows = n.lines(rows)
	if len(rows) == battleListRows {
		v.Older = href("before", order.after(rows[len(rows)-1]))
	}
	if v.First == "" && v.Scope == "" && v.Dated {
		top, err := app.queries.ListTopBattles(ctx, db.ListTopBattlesParams{Since: time.Now().Add(-7 * 24 * time.Hour), MaxRows: 5})
		if err != nil {
			logging.Warnf("battles: the week's largest: %v", err)
		}
		for _, r := range top {
			v.Top = append(v.Top, n.line(r.ID, r.SystemID, r.RegionID, r.StartedAt, r.EndedAt, r.Kills, r.Pilots, r.Value, r.Settled, r.Sides))
		}
	}
	data.BattleList = v
	data.HeadMeta = app.HeadMeta(module.PageMeta{Title: v.Title, CanonicalPath: "/intel/battles/",
		Description: "Every battle in New Eden, put together from the public killmails: who fought, what they flew and what it cost."})
	app.kickNameResolve()
	app.render(ctx, w, http.StatusOK, "battle_reports.html", data)
}
