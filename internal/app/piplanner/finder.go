package piplanner

import (
	"cmp"
	"context"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"evesynapse/internal/app/module"
	"evesynapse/internal/logging"
	"evesynapse/internal/piplan"
)

// The planet finder (/industry/pi/find/): where to build. It reads both
// ways: a system and a range give their planets and what those can make, a
// product gives the systems whose planets supply it.
//
// Every system's planets and gates are held in memory (a few hundred KB,
// read again each hour), and a system's planet types are a bit each, so a
// search over all of New Eden is a few thousand ORs and table lookups.

const (
	finderPath     = "/industry/pi/find/"
	finderPageRows = 50
	finderMaxJumps = 15
	finderMaxApart = 3

	// Regions from firstWormholeRegion on have no gates, and the ones from
	// firstOtherRegion on are nowhere a pilot can settle.
	firstWormholeRegion = 11000000
	firstOtherRegion    = 12000000
)

// planetMask has a bit for each of piplan.PlanetTypes.
type planetMask uint8

func maskOf(planetType string) planetMask {
	return 1 << slices.Index(piplan.PlanetTypes, planetType)
}

type finderSystem struct {
	ID       int64
	Name     string
	RegionID int64
	Region   string
	SecText  string
	SecTier  int
	Sec      int // tenths, as EVE shows it
	Planets  [8]uint8
	Total    int
	Types    planetMask
	Gates    []int32 // the systems a jump away, by index
}

func (s *finderSystem) wormhole() bool { return s.RegionID >= firstWormholeRegion }

type finderMap struct {
	systems []finderSystem
	byID    map[int64]int32
	byName  map[string]int32 // in small letters
}

var finderMaps = module.NewViewCache[finderMap](time.Hour, 1)

func loadFinderMap(ctx context.Context, deps module.Deps) *finderMap {
	return finderMaps.GetOrBuild("", func() (*finderMap, bool) {
		rows, err := deps.DB().ListPIPlanetCounts(ctx)
		if err != nil {
			logging.Errorf("planet finder: planets: %v", err)
			return nil, false
		}
		gates, err := deps.DB().ListMapJumps(ctx)
		if err != nil {
			logging.Errorf("planet finder: gates: %v", err)
			return nil, false
		}
		m := &finderMap{byID: map[int64]int32{}, byName: map[string]int32{}}
		for _, r := range rows {
			pt := piplan.PlanetTypeByID[r.TypeID]
			if r.RegionID >= firstOtherRegion || pt == "" {
				continue
			}
			i, ok := m.byID[r.SystemID]
			if !ok {
				i = int32(len(m.systems))
				text, tier := module.SecRound(r.Security)
				shown, _ := strconv.ParseFloat(text, 64)
				m.systems = append(m.systems, finderSystem{ID: r.SystemID, Name: r.Name, RegionID: r.RegionID, Region: r.RegionName,
					SecText: text, SecTier: tier, Sec: int(math.Round(shown * 10))})
				m.byID[r.SystemID], m.byName[strings.ToLower(r.Name)] = i, i
			}
			s := &m.systems[i]
			s.Planets[slices.Index(piplan.PlanetTypes, pt)] = uint8(min(r.Planets, 255))
			s.Types |= maskOf(pt)
			s.Total += int(r.Planets)
		}
		for _, g := range gates {
			a, okA := m.byID[g.A]
			b, okB := m.byID[g.B]
			if okA && okB {
				m.systems[a].Gates = append(m.systems[a].Gates, b)
				m.systems[b].Gates = append(m.systems[b].Gates, a)
			}
		}
		return m, len(m.systems) > 0
	})
}

// finderRecipe is what a product asks of the planets.
type finderRecipe struct {
	needs  []planetMask // one of each: a source of a raw, or a place for the high-tech plant
	useful planetMask   // every type that serves one of the needs
	on     [256]bool    // by set of planet types: do they supply it
}

var finderRecipes = sync.OnceValue(func() map[string]*finderRecipe {
	out := map[string]*finderRecipe{}
	for _, product := range piplan.AllTargets() {
		r := &finderRecipe{}
		need := func(planetTypes []string) {
			var from planetMask
			for _, pt := range planetTypes {
				from |= maskOf(pt)
			}
			r.needs, r.useful = append(r.needs, from), r.useful|from
		}
		for _, raw := range piplan.RequiredRaws(product) {
			need(piplan.RawSources[raw])
		}
		if only := piplan.FactoryPlanetOnly(piplan.Schematics[product].Facility); only != "Any" {
			need(strings.Split(only, ", "))
		}
		for set := range r.on {
			r.on[set] = r.met(planetMask(set)) == len(r.needs)
		}
		out[product] = r
	}
	return out
})

// met is how many of the needs these planet types serve.
func (r *finderRecipe) met(types planetMask) int {
	n := 0
	for _, need := range r.needs {
		if need&types != 0 {
			n++
		}
	}
	return n
}

// finderQuery is what the reader asks for.
type finderQuery struct {
	Product    string // "" for any
	Home       string // a system's name, "" for anywhere
	Jumps      int    // from Home
	Apart      int    // jumps between the planets of one product
	SecMin     int    // tenths
	SecMax     int
	Wormholes  bool
	Page       int
}

func readFinderQuery(v url.Values) finderQuery {
	whole := func(k string, def, lo, hi int) int {
		n, err := strconv.Atoi(v.Get(k))
		if err != nil {
			return def
		}
		return min(max(n, lo), hi)
	}
	tenths := func(k string, def int) int {
		f, err := strconv.ParseFloat(v.Get(k), 64)
		if err != nil || math.IsNaN(f) {
			return def
		}
		return int(math.Round(min(max(f, -1), 1) * 10))
	}
	q := finderQuery{
		Product: strings.TrimSpace(v.Get("product")), Home: strings.TrimSpace(v.Get("home")),
		Jumps: whole("jumps", 5, 0, finderMaxJumps), Apart: whole("apart", 0, 0, finderMaxApart),
		SecMin: tenths("sec_min", -10), SecMax: tenths("sec_max", 10),
		Wormholes: v.Get("wh") == "1", Page: whole("page", 1, 1, 1000),
	}
	if finderRecipes()[q.Product] == nil {
		q.Product = ""
	}
	if q.SecMin > q.SecMax {
		q.SecMin, q.SecMax = q.SecMax, q.SecMin
	}
	return q
}

// href is the finder's address for q, without what it starts from anyway.
func (q finderQuery) href() string {
	v := url.Values{}
	if q.Product != "" {
		v.Set("product", q.Product)
		if q.Apart > 0 {
			v.Set("apart", strconv.Itoa(q.Apart))
		}
	}
	if q.Home != "" {
		v.Set("home", q.Home)
		v.Set("jumps", strconv.Itoa(q.Jumps))
	}
	if q.SecMin > -10 {
		v.Set("sec_min", tenthsText(q.SecMin))
	}
	if q.SecMax < 10 {
		v.Set("sec_max", tenthsText(q.SecMax))
	}
	if q.Wormholes {
		v.Set("wh", "1")
	}
	if q.Page > 1 {
		v.Set("page", strconv.Itoa(q.Page))
	}
	if len(v) == 0 {
		return finderPath
	}
	return finderPath + "?" + v.Encode()
}

func tenthsText(n int) string { return strconv.FormatFloat(float64(n)/10, 'f', 1, 64) }

// finderHit is a system the search found.
type finderHit struct {
	at    int32
	jumps int // from home
	apart int // jumps to the farthest planet the product needs
}

// search finds the systems q asks for, the best first, and the planet types
// they have between them.
func (m *finderMap) search(q finderQuery) ([]finderHit, planetMask) {
	home, away := int32(-1), []int16(nil)
	if q.Home != "" {
		i, ok := m.byName[strings.ToLower(q.Home)]
		if !ok {
			return nil, 0
		}
		home, away = i, m.jumpsFrom(i, q.Jumps)
	}
	allowed := func(i int32) bool {
		s := &m.systems[i]
		return s.Sec >= q.SecMin && s.Sec <= q.SecMax && (q.Wormholes || i == home || !s.wormhole())
	}
	// reach[i] is the planet types within so many jumps of system i.
	reach := make([]planetMask, len(m.systems))
	for i := range m.systems {
		if allowed(int32(i)) {
			reach[i] = m.systems[i].Types
		}
	}
	recipe := finderRecipes()[q.Product]
	var hits []finderHit
	var types planetMask
	found := make([]bool, len(m.systems))
	for apart := 0; ; apart++ {
		for i := range m.systems {
			at := int32(i)
			if found[i] || !allowed(at) || away != nil && away[i] < 0 || recipe != nil && !recipe.on[reach[i]] {
				continue
			}
			found[i] = true
			hit := finderHit{at: at, apart: apart}
			if away != nil {
				hit.jumps = int(away[i])
			}
			hits = append(hits, hit)
			types |= m.systems[i].Types
		}
		if recipe == nil || apart == q.Apart {
			break
		}
		next := slices.Clone(reach)
		for i := range m.systems {
			for _, g := range m.systems[i].Gates {
				next[i] |= reach[g]
			}
		}
		reach = next
	}
	slices.SortStableFunc(hits, func(a, b finderHit) int {
		sa, sb := &m.systems[a.at], &m.systems[b.at]
		return cmp.Or(cmp.Compare(a.jumps, b.jumps), cmp.Compare(a.apart, b.apart), cmp.Compare(sb.Total, sa.Total), cmp.Compare(sa.Name, sb.Name))
	})
	return hits, types
}

// jumpsFrom is how far each system is from start, -1 past limit.
func (m *finderMap) jumpsFrom(start int32, limit int) []int16 {
	away := make([]int16, len(m.systems))
	for i := range away {
		away[i] = -1
	}
	away[start] = 0
	edge := []int32{start}
	for d := 1; d <= limit && len(edge) > 0; d++ {
		var next []int32
		for _, i := range edge {
			for _, g := range m.systems[i].Gates {
				if away[g] < 0 {
					away[g] = int16(d)
					next = append(next, g)
				}
			}
		}
		edge = next
	}
	return away
}

// partners are the systems near a hit that have what the product needs and
// the hit lacks: the ones that serve most, and of those the nearest.
func (m *finderMap) partners(q finderQuery, hit finderHit) []finderPartner {
	recipe, have := finderRecipes()[q.Product], m.systems[hit.at].Types
	if recipe == nil || recipe.on[have] {
		return nil
	}
	away := m.jumpsFrom(hit.at, hit.apart)
	var out []finderPartner
	for !recipe.on[have] {
		best, most := int32(-1), recipe.met(have)
		for i := range m.systems {
			s := &m.systems[i]
			if away[i] <= 0 || s.Sec < q.SecMin || s.Sec > q.SecMax {
				continue
			}
			if n := recipe.met(have | s.Types); n > most || n == most && best >= 0 && away[i] < away[best] {
				best, most = int32(i), n
			}
		}
		if best < 0 {
			break
		}
		var missing planetMask
		for _, need := range recipe.needs {
			if need&have == 0 {
				missing |= need
			}
		}
		s := &m.systems[best]
		out = append(out, finderPartner{ID: s.ID, Name: s.Name, SecText: s.SecText, SecTier: s.SecTier, Jumps: countJumps(int(away[best])), Planets: s.chips(missing, true)})
		have |= s.Types
	}
	return out
}

type finderChip struct {
	Type, Key string
	Count     uint8
	Off       bool // of no use for the product
}

// chips are the system's planets by type. With only, just the types in on;
// else all of them, the others marked.
func (s *finderSystem) chips(on planetMask, only bool) []finderChip {
	var out []finderChip
	for i, pt := range piplan.PlanetTypes {
		off := on&(1<<i) == 0
		if s.Planets[i] == 0 || only && off {
			continue
		}
		out = append(out, finderChip{Type: pt, Key: strings.ToLower(pt), Count: s.Planets[i], Off: off})
	}
	return out
}

func countJumps(n int) string {
	if n == 1 {
		return "1 jump"
	}
	return strconv.Itoa(n) + " jumps"
}

type finderPartner struct {
	ID            int64
	Name, SecText string
	SecTier       int
	Jumps         string
	Planets       []finderChip
}

type finderRow struct {
	ID, RegionID    int64
	Name, Region    string
	SecText         string
	SecTier         int
	Jumps           string
	Planets         []finderChip
	With            []finderPartner
	Makes           int // products its own planets supply
	PlanHref, Alone string
}

type finderNeed struct {
	Raw     string
	Planets []finderChip
}

type finderTier struct {
	Name     string
	Products []module.NavLink
	Of       int
}

type finderView struct {
	Q           finderQuery
	Products    []module.OptionGroup
	JumpChoice  module.Options
	ApartChoice module.Options
	Security    module.RangeField
	Error       string
	Count       int64
	Where       string
	Rows        []finderRow
	Pager       *module.PageNav
	Needs       []finderNeed
	HighTech    bool
	Tiers       []finderTier
	ClearHref   string
}

// FinderPage is the view model passed to pi_finder.html.
type FinderPage struct {
	module.ShellData
	Finder finderView
}

// Shell returns the embedded ShellData pointer for render.
func (p *FinderPage) Shell() *module.ShellData { return &p.ShellData }

var finderJumps, finderApart = func() (jumps, apart module.Options) {
	for _, n := range []int{0, 1, 2, 3, 5, 7, 10, finderMaxJumps} {
		label := "Within " + countJumps(n)
		if n == 0 {
			label = "That system only"
		}
		jumps = append(jumps, module.Option{Value: strconv.Itoa(n), Label: label})
	}
	for n := range finderMaxApart + 1 {
		label := "Up to " + countJumps(n) + " apart"
		if n == 0 {
			label = "All in one system"
		}
		apart = append(apart, module.Option{Value: strconv.Itoa(n), Label: label})
	}
	return
}()

var finderTiers = []struct {
	tier piplan.Tier
	name string
}{{piplan.TierP4, "P4"}, {piplan.TierP3, "P3"}, {piplan.TierP2, "P2"}, {piplan.TierP1, "P1"}}

func buildFinder(m *finderMap, q finderQuery) finderView {
	v := finderView{Q: q, JumpChoice: finderJumps.Pick(strconv.Itoa(q.Jumps)), ApartChoice: finderApart.Pick(strconv.Itoa(q.Apart)),
		Security: module.RangeField{Label: "Security", MinName: "sec_min", MaxName: "sec_max", Min: "-1.0", Max: "1.0", Step: "0.1", Lo: tenthsText(q.SecMin), Hi: tenthsText(q.SecMax)}}
	for _, t := range finderTiers {
		g := module.OptionGroup{Label: t.name}
		for _, name := range piplan.ByTier(t.tier) {
			g.Opts = append(g.Opts, module.Option{Value: name, Label: name, Selected: name == q.Product})
		}
		v.Products = append(v.Products, g)
	}
	if m == nil {
		v.Error = "The planets are not loaded yet. They come with the static data import."
		return v
	}
	if q.Home != "" {
		i, ok := m.byName[strings.ToLower(q.Home)]
		if id, err := strconv.ParseInt(q.Home, 10, 64); err == nil {
			i, ok = m.byID[id] // a link may name the system by its id
		}
		if !ok {
			v.Error = "No system with planets is called \"" + q.Home + "\"."
			return v
		}
		q.Home = m.systems[i].Name
		v.Q.Home = q.Home
	}
	hits, types := m.search(q)
	v.Count = int64(len(hits))
	switch {
	case q.Home == "":
		v.Where = "in New Eden"
	case q.Jumps == 0:
		v.Where = "at " + q.Home
	default:
		v.Where = "within " + countJumps(q.Jumps) + " of " + q.Home
	}
	lo, hi, pages := module.PageWindow(q.Page, len(hits), finderPageRows)
	at := func(p int) string { q := q; q.Page = p; return q.href() }
	v.Pager = module.BuildPageNav(q.Page, pages, len(hits), "pf-list", at)
	useful := planetMask(math.MaxUint8)
	if recipe := finderRecipes()[q.Product]; recipe != nil {
		useful = recipe.useful
	}
	for _, hit := range hits[lo:hi] {
		s := &m.systems[hit.at]
		row := finderRow{ID: s.ID, Name: s.Name, RegionID: s.RegionID, Region: s.Region, SecText: s.SecText, SecTier: s.SecTier,
			Planets: s.chips(useful, false), With: m.partners(q, hit)}
		if q.Home != "" {
			row.Jumps = strconv.Itoa(hit.jumps)
		}
		if q.Product != "" {
			row.PlanHref = "/industry/pi/?" + url.Values{"product": {q.Product}, "home": {s.Name}, "home_id": {strconv.FormatInt(s.ID, 10)}, "jumps": {strconv.Itoa(hit.apart)}}.Encode()
		} else {
			for _, recipe := range finderRecipes() {
				if recipe.on[s.Types] {
					row.Makes++
				}
			}
			row.Alone = finderQuery{Home: s.Name, SecMin: -10, SecMax: 10}.href()
		}
		v.Rows = append(v.Rows, row)
	}
	if q.Product != "" {
		for _, raw := range piplan.RequiredRaws(q.Product) {
			need := finderNeed{Raw: raw}
			for _, pt := range piplan.RawSources[raw] {
				need.Planets = append(need.Planets, finderChip{Type: pt, Key: strings.ToLower(pt)})
			}
			v.Needs = append(v.Needs, need)
		}
		v.HighTech = piplan.TierOf(q.Product) == piplan.TierP4
		anything := q
		anything.Product, anything.Apart, anything.Page = "", 0, 1
		v.ClearHref = anything.href()
		return v
	}
	for _, t := range finderTiers {
		names := piplan.ByTier(t.tier)
		tier := finderTier{Name: t.name, Of: len(names)}
		for _, name := range names {
			if finderRecipes()[name].on[types] {
				to := q
				to.Product, to.Page = name, 1
				// The planets are spread over the range, so the product is
				// looked for as far apart as the finder goes.
				if q.Jumps > 0 && q.Home != "" {
					to.Apart = min(q.Jumps, finderMaxApart)
				}
				tier.Products = append(tier.Products, module.NavLink{Href: to.href(), Label: name})
			}
		}
		v.Tiers = append(v.Tiers, tier)
	}
	return v
}

// HandleFinder serves the planet finder.
func HandleFinder(deps module.Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		page := FinderPage{ShellData: deps.PublicShell(ctx)}
		page.HeadMeta = deps.HeadMeta(module.PageMeta{Title: "Planet Finder", Description: "Find EVE Online planets for planetary industry: what planets a system and its neighbors have and what they can make, or where a product can be made.", CanonicalPath: finderPath})
		page.Finder = buildFinder(loadFinderMap(ctx, deps), readFinderQuery(r.URL.Query()))
		deps.Render(ctx, w, http.StatusOK, "pi_finder.html", &page)
	}
}
