package module

import (
	"cmp"
	"html/template"
	"maps"
	"net/url"
	"slices"
	"sort"
	"strings"
)

// ---------------------------------------------------------------------------
// The fit browser: a search box, filters in a column beside the fits, and
// the fits as cards. The "fitbrowser" partial draws a FitBrowserView (FRONTEND.md,
// "Fit lists"). Corporate Loadouts and My Loadouts hand their fits to Run,
// which works the filters out from them; the Public Loadouts Browser
// filters in SQL and fills the view itself.
//
// The filters are one GET form, so they work without JavaScript, and an
// address always says what a page shows.
// ---------------------------------------------------------------------------

// FilterChoice is one value of a FilterRow, or one way to sort.
type FilterChoice struct {
	Key   string // the form field, in a row of separate yes or no choices
	Value string
	Lead  template.HTML // drawn before the label, such as a system's security
	Label string
	Count int  // how many entries it would leave
	Tally bool // show Count
	URL   string
	On    bool
}

// FilterRow is one thing a list can be narrowed by. Inside a form, the
// "filter-rows" partial draws rows as chips and "filter-selects" draws the
// same rows as pick lists.
type FilterRow struct {
	Key     string // the form field
	Title   string
	Any     string // the choice that takes the filter off; "" makes every choice its own yes or no
	Many    bool   // several values can be picked, and a list has any of them
	AnyURL  string // with Many: the page without the filter, "" while nothing is picked
	Choices []FilterChoice
}

// filterRowTall is how many values a row shows before they get a box of
// their own that scrolls.
const filterRowTall = 9

// Long reports that the row's values scroll.
func (r FilterRow) Long() bool { return len(r.Choices) > filterRowTall }

// Name is the form field a choice of the row sets.
func (r FilterRow) Name(c FilterChoice) string {
	if c.Key != "" {
		return c.Key
	}
	return r.Key
}

// Picked reports that a choice of the row is in force.
func (r FilterRow) Picked() bool {
	return slices.ContainsFunc(r.Choices, func(c FilterChoice) bool { return c.On })
}

// FilterField is one typed filter of a form.
type FilterField struct {
	Name, Label, Value, Placeholder string
	Numeric                         bool
}

// FitFilter is one thing a browser's fits can be narrowed by.
type FitFilter struct {
	Key    string
	Title  string
	Any    string                  // the choice that takes it off
	Picked []string                // what the address chose; none for any
	Many   bool                    // several values can be picked, and a fit needs one of them
	Of     func(*FitCard) []string // the values a fit has
	Label  func(string) string     // how a value is shown; nil for as it is
	// Always lists values offered even when no fit has them.
	Always []string
	// Elsewhere lists values another filter offers. This one still takes
	// them from an address.
	Elsewhere []string
}

// FilterCount is one value of a filter and how many fits have it.
type FilterCount struct {
	Value string
	Fits  int
}

// Picks are the values an address chose for a filter, blanks and repeats
// left out.
func Picks(values ...string) []string {
	var out []string
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" && !hasFold(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// FitSort is one order a browser offers. A nil Less keeps the order the
// fits came in.
type FitSort struct {
	Key, Label string
	Less       func(a, b *FitCard) bool
}

// FitBrowser is one browser page: where it lives, what its links keep,
// and what it filters and sorts by.
type FitBrowser struct {
	Path    string
	Fixed   url.Values // kept by every link: the corporation, the doctrine being added to
	Q       string
	Include string // with this module
	Exclude string // without this module
	Sort    string
	Sorts   []FitSort // the first is the default
	Filters []FitFilter
	Page    int
	Per     int // fits to a page; 0 for FitsPerPage
}

// FitsPerPage bounds how many fits a browser draws at once.
const FitsPerPage = 60

// FormField is a hidden field a form carries along.
type FormField struct{ Name, Value string }

// FitBrowserView is what the "fitbrowser" partial draws.
type FitBrowserView struct {
	Path        string
	Q           string
	Include     string
	Exclude     string
	ModuleHint  string // the placeholder of the two module fields
	Hidden      []FormField
	SuggestURL  string
	Placeholder string
	Fields      []FilterField // typed filters beyond the module pair
	Rows        []FilterRow   // offered with every value in sight
	Selects     []FilterRow   // offered as pick lists
	Active      []NavLink     // the filters in force, each a link that takes it off
	ClearURL    string
	Sorts       []FilterChoice
	Cards       []FitCard
	Found       int    // fits that match
	Total       int    // fits before the search and filters; 0 while unknown
	Where       string // follows the count: "in …'s doctrines"
	NewURL      string // starts a new fit; "" for no button
	Pager       *PageNav
	Note        string
	// For is the doctrine a keeper is choosing fits for, when the page
	// was opened from one.
	For *NamedChoice
	// AddWindow adds a fit to one of the reader's doctrines from its card.
	AddWindow *FitAddWindow
	Self      string // this page's address as filtered, to come back to
	Empty     string // what to say when there are no fits at all
	// NoMatch is what to say when no fit matches, "" for the usual line.
	NoMatch string
}

// Bare reports that there is nothing to browse: no fits, and no search
// or filter that could be hiding them.
func (v *FitBrowserView) Bare() bool {
	return v.Found == 0 && v.Total == 0 && v.Q == "" && len(v.Active) == 0
}

// Narrowed reports that a search or a filter is in force.
func (v *FitBrowserView) Narrowed() bool { return v.Q != "" || len(v.Active) > 0 }

// Address is the browser's address with some choices changed; a key with no
// value takes a choice off. The page number is kept only when named.
func (b *FitBrowser) Address(changes url.Values) string {
	query := url.Values{}
	maps.Copy(query, b.Fixed)
	set := func(key string, values ...string) {
		if changed, ok := changes[key]; ok {
			values = changed
		}
		if values = Picks(values...); len(values) > 0 {
			query[key] = values
		}
	}
	set("q", b.Q)
	set("include", b.Include)
	set("exclude", b.Exclude)
	set("sort", b.Sort)
	if len(b.Sorts) > 0 && query.Get("sort") == b.Sorts[0].Key {
		query.Del("sort")
	}
	for _, f := range b.Filters {
		set(f.Key, f.Picked...)
	}
	set("page")
	if len(query) == 0 {
		return b.Path
	}
	return b.Path + "?" + query.Encode()
}

// Value is what the address chose for a filter, "" for any.
func (b *FitBrowser) Value(key string) string {
	for _, f := range b.Filters {
		if f.Key == key && len(f.Picked) > 0 {
			return f.Picked[0]
		}
	}
	return ""
}

// View is the part of a browser's view its address decides: the search,
// the links that take filters off and the ways to sort.
func (b *FitBrowser) View() *FitBrowserView {
	if len(b.Sorts) > 0 && !slices.ContainsFunc(b.Sorts, func(s FitSort) bool { return s.Key == b.Sort }) {
		b.Sort = b.Sorts[0].Key
	}
	view := &FitBrowserView{Path: b.Path, Q: b.Q, Include: b.Include, Exclude: b.Exclude, ClearURL: b.Path, ModuleHint: "Module name"}
	if len(b.Fixed) > 0 {
		view.ClearURL += "?" + b.Fixed.Encode()
	}
	for _, key := range slices.Sorted(maps.Keys(b.Fixed)) {
		view.Hidden = append(view.Hidden, FormField{key, b.Fixed.Get(key)})
	}
	for i, s := range b.Sorts {
		choice := FilterChoice{Label: s.Label, Value: s.Key, On: s.Key == b.Sort}
		if i == 0 {
			choice.Value = "" // the default stays out of the address
		}
		view.Sorts = append(view.Sorts, choice)
	}
	off := func(key, label string, rest ...string) {
		view.Active = append(view.Active, NavLink{Href: b.Address(url.Values{key: rest}), Label: label})
	}
	if b.Include != "" {
		off("include", "With module: "+b.Include)
	}
	if b.Exclude != "" {
		off("exclude", "Without module: "+b.Exclude)
	}
	for _, f := range b.Filters {
		for i, v := range f.Picked {
			off(f.Key, f.Title+": "+f.shown(v), slices.Delete(slices.Clone(f.Picked), i, i+1)...)
		}
	}
	view.Self = b.Address(url.Values{"page": {PageParam(b.Page)}})
	return view
}

// shown is a value as the reader sees it.
func (f *FitFilter) shown(value string) string {
	if f.Label != nil {
		return f.Label(value)
	}
	return value
}

func hasFold(values []string, want string) bool {
	return slices.ContainsFunc(values, func(v string) bool { return strings.EqualFold(v, want) })
}

// Run searches, filters and sorts the fits and cuts them to the page
// asked for. A filter offers only values some fit has, and its count is
// how many fits picking it would leave, given the search and every other
// filter in force.
func (b *FitBrowser) Run(cards []FitCard) *FitBrowserView {
	view := b.View()
	view.Total = len(cards)

	// The search and the module filters first: every count is of fits
	// they already found.
	needle, with, without := strings.ToLower(b.Q), strings.ToLower(b.Include), strings.ToLower(b.Exclude)
	var found []*FitCard
	for i := range cards {
		c := &cards[i]
		words := strings.ToLower(strings.Join([]string{c.Name, c.Ship, c.Hull, c.Doctrine, c.Category, c.By, strings.Join(c.Tags, "\n"), c.Modules}, "\n"))
		if (needle != "" && !strings.Contains(words, needle)) ||
			(with != "" && !strings.Contains(c.Modules, with)) ||
			(without != "" && strings.Contains(c.Modules, without)) {
			continue
		}
		found = append(found, c)
	}
	passes := func(c *FitCard, except string) bool {
		for i := range b.Filters {
			f := &b.Filters[i]
			if len(f.Picked) > 0 && f.Key != except && !slices.ContainsFunc(f.Of(c), func(v string) bool { return hasFold(f.Picked, v) }) {
				return false
			}
		}
		return true
	}
	for i := range b.Filters {
		f := &b.Filters[i]
		var counts []FilterCount
		for _, c := range found {
			if passes(c, f.Key) {
				for _, v := range f.Of(c) {
					counts = append(counts, FilterCount{v, 1})
				}
			}
		}
		b.offer(view, f, counts)
	}

	var kept []*FitCard
	for _, c := range found {
		if passes(c, "") {
			kept = append(kept, c)
		}
	}
	for _, s := range b.Sorts {
		if s.Key == b.Sort && s.Less != nil {
			sort.SliceStable(kept, func(i, j int) bool { return s.Less(kept[i], kept[j]) })
		}
	}
	view.Found = len(kept)
	per := b.Per
	if per <= 0 {
		per = FitsPerPage
	}
	lo, hi, pages := PageWindow(b.Page, len(kept), per)
	b.Page = min(b.Page, pages)
	view.Self = b.Address(url.Values{"page": {PageParam(b.Page)}})
	view.Pager = BuildPageNav(b.Page, pages, len(kept), "fit-list", func(p int) string {
		return b.Address(url.Values{"page": {PageParam(p)}})
	})
	for _, c := range kept[lo:hi] {
		view.Cards = append(view.Cards, *c)
	}
	b.LinkTags(view.Cards)
	return view
}

// Offer adds the filters a page has counted itself to its view, by key, in
// the browser's order.
func (b *FitBrowser) Offer(view *FitBrowserView, counts map[string][]FilterCount) {
	for i := range b.Filters {
		if f := &b.Filters[i]; counts[f.Key] != nil {
			b.offer(view, f, counts[f.Key])
		}
	}
}

// offer adds a filter's values to a view, the commonest first; counts of
// one value add up. A filter that would narrow nothing is left out.
func (b *FitBrowser) offer(view *FitBrowserView, f *FitFilter, counts []FilterCount) {
	row := FilterRow{Key: f.Key, Title: f.Title, Any: cmp.Or(f.Any, "Any"), Many: f.Many}
	at := map[string]int{}
	add := func(v string, fits int) {
		key := strings.ToLower(v)
		if key == "" {
			return
		}
		i, seen := at[key]
		if !seen {
			i = len(row.Choices)
			at[key] = i
			row.Choices = append(row.Choices, FilterChoice{Value: v, Label: f.shown(v), Tally: true, On: hasFold(f.Picked, v)})
		}
		row.Choices[i].Count += fits
	}
	for _, c := range counts {
		if !hasFold(f.Elsewhere, c.Value) || hasFold(f.Picked, c.Value) {
			add(c.Value, c.Fits)
		}
	}
	for _, v := range slices.Concat(f.Always, f.Picked) {
		add(v, 0)
	}
	if len(row.Choices) < 2 && !row.Picked() {
		return
	}
	place := func(c FilterChoice) int {
		return slices.IndexFunc(f.Always, func(v string) bool { return strings.EqualFold(v, c.Value) })
	}
	slices.SortFunc(row.Choices, func(a, b FilterChoice) int {
		if len(f.Always) > 0 {
			return cmp.Compare(place(a), place(b))
		}
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)))
	})
	if f.Many && len(f.Picked) > 0 {
		row.AnyURL = b.Address(url.Values{f.Key: nil})
	}
	view.Rows = append(view.Rows, row)
}

// LinkTags makes each card's tags links that filter the browser by them.
func (b *FitBrowser) LinkTags(cards []FitCard) {
	for i := range cards {
		cards[i].TagLinks = nil
		for _, tag := range cards[i].Tags {
			cards[i].TagLinks = append(cards[i].TagLinks, FilterChoice{Label: tag, URL: b.Address(url.Values{"tag": {tag}})})
		}
	}
}

// LinkPublicTags makes each card's tags links to the public fits that
// have them, for cards shown away from the browser.
func LinkPublicTags(cards []FitCard) {
	(&FitBrowser{Path: PublicFitsPath, Filters: []FitFilter{FilterFitTag(nil, nil)}}).LinkTags(cards)
}

// AddTo puts each card's add form in place of its open button: a keeper
// is choosing fits for a doctrine. A nil choice changes nothing.
func (v *FitBrowserView) AddTo(chosen *NamedChoice, roles []string) {
	if chosen == nil {
		return
	}
	v.For = chosen
	for i := range v.Cards {
		c := &v.Cards[i]
		c.Add = &FitAdd{Action: DoctrineURL(chosen.ID) + "/fits/add", Next: v.Self, Roles: roles}
	}
}

// ByFold sorts cards by a text of theirs, then by name, ignoring case.
func ByFold(of func(*FitCard) string) func(a, b *FitCard) bool {
	return func(a, b *FitCard) bool {
		x, y := strings.ToLower(of(a)), strings.ToLower(of(b))
		if x != y {
			return x < y
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	}
}

// The orders and filters fit browsers share.
var (
	SortFitName = FitSort{"name", "Name A-Z", ByFold(func(c *FitCard) string { return c.Name })}
	SortFitShip = FitSort{"ship", "Ship A-Z", ByFold(func(c *FitCard) string { return c.Ship })}
)

// Reversed is an order the other way round, under its own key and label.
func (s FitSort) Reversed(key, label string) FitSort {
	return FitSort{key, label, func(a, b *FitCard) bool { return s.Less(b, a) }}
}

// FitKindTitle and FitKindLabel word the kind filter: Ships or
// Structures.
const FitKindTitle = "Kind"

func FitKindLabel(kind string) string {
	if kind == FitKindStructure {
		return "Structures"
	}
	return "Ships"
}

// FitKind is the kind an address asks for, "" for any.
func FitKind(value string) string {
	switch value = strings.TrimSpace(value); value {
	case FitKindShip, FitKindStructure:
		return value
	}
	return ""
}

// FilterFitKind narrows to ship fits or structure fits.
func FilterFitKind(value string) FitFilter {
	return FitFilter{Key: "kind", Title: FitKindTitle, Any: "All", Picked: Picks(FitKind(value)), Label: FitKindLabel, Of: func(c *FitCard) []string { return []string{c.Kind} }}
}

// FilterFitRole narrows by what a fit does in a fleet: the role its
// doctrine gives it, else its tags that name one of the roles.
func FilterFitRole(picked, roles []string) FitFilter {
	return FitFilter{Key: "role", Title: "Role", Many: true, Picked: Picks(picked...), Of: func(c *FitCard) []string {
		if c.Role != "" {
			return []string{c.Role}
		}
		return slices.DeleteFunc(slices.Clone(roles), func(role string) bool { return !hasFold(c.Tags, role) })
	}}
}

// FilterFitHull narrows by the hull's class.
func FilterFitHull(picked []string) FitFilter {
	return FitFilter{Key: "hull", Title: "Hull class", Many: true, Picked: Picks(picked...), Of: func(c *FitCard) []string { return []string{c.Hull} }}
}

// FilterFitTag narrows by the fit's tags. The ones that name a role are
// offered as roles.
func FilterFitTag(picked, roles []string) FitFilter {
	return FitFilter{Key: "tag", Title: "Tag", Many: true, Picked: Picks(picked...), Elsewhere: roles, Of: func(c *FitCard) []string { return c.Tags }}
}

const (
	suggestFitsMost  = 12 // rows a search box offers
	suggestFitsFirst = 6  // of them, fits
)

// Suggest is what a browser's search box offers while typing: fits (a
// pick opens one in the fitting tool), then the ships and filters the
// word could mean, each a link to the browser so narrowed.
func (b *FitBrowser) Suggest(cards []FitCard, q string) []SuggestItem {
	needle := strings.ToLower(strings.TrimSpace(q))
	if needle == "" {
		return nil
	}
	var out []SuggestItem
	seen := map[string]bool{}
	add := func(name, label, address string) {
		key := label + "\n" + strings.ToLower(name)
		if name == "" || seen[key] || len(out) >= suggestFitsMost || !strings.Contains(strings.ToLower(name), needle) {
			return
		}
		seen[key] = true
		out = append(out, SuggestItem{Name: name, Label: label, URL: address})
	}
	for i := range cards {
		c := &cards[i]
		label := c.Ship
		if c.Doctrine != "" {
			label += " · " + c.Doctrine
		} else if c.By != "" {
			label += " · by " + c.By
		}
		if len(out) < suggestFitsFirst {
			add(c.Name, label, c.OpenURL)
		}
	}
	for i := range cards {
		c := &cards[i]
		add(c.Ship, "Ship", b.Address(url.Values{"q": {c.Ship}}))
		for j := range b.Filters {
			f := &b.Filters[j]
			for _, v := range f.Of(c) {
				add(f.shown(v), f.Title, b.Address(url.Values{f.Key: {v}, "q": nil}))
			}
		}
	}
	return out
}
