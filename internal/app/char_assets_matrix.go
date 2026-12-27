package app

import (
	"cmp"
	"context"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
	"evesynapse/internal/itemsheet"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// The Assets page as a three-pane matrix: a station directory on
// the left (stored per-location values), the selected
// place's stacks in the middle under the hangar divisions, and a
// ship inspector on the right when an assembled ship is selected.
//
// State lives in the query string so every view is a link: scope
// (all characters, or a comma-separated set of character IDs),
// loc, tab, can (a drilled-into container), ship (the inspected
// ship), q (account search) and sort. Saved quick filters
// (below) store a q/tab/scope triple under a name the user chose.
//
// A corporation's assets are the same page over one other owner
// (asset_owner.go), with its hangars for the divisions.
// ---------------------------------------------------------------------------

// maxMatrixRows caps one matrix render, the doctrine bound for a
// page: the most valuable stacks show, the rest are counted.
const maxMatrixRows = 100

// assetDirEntry is one row of the station directory: a place the
// account holds things in, with its folded value or,
// for a character whose first fold has not landed yet, counts
// folded from the snapshot at render with no value claimed.
type assetDirEntry struct {
	LocationID int64
	All        bool // the global row: every place in scope summed
	Title      string
	Loc        module.PlaceRef
	SecKnown   bool
	SecText    string
	SecTier    int
	Region     string
	Stacks     int64
	Ships      int64
	Items      int64
	Value      float64
	volume     float64 // folded top-level volume; the matrix header reads it
	ValueText  string
	HasValue   bool    // at least one stack here has a house price
	Unpriced   int64   // stacks no house price could value
	Share      float64 // of the richest place, percent
	Selected   bool
	Href       string
}

// assetCharOption is one row of the character scope checklist:
// the character, its custom tags as chips, and the URL that
// toggles it in or out of the scope.
type assetCharOption struct {
	ID         int64
	Name       string
	Image      string
	Tags       []string // the character's custom tags, split for chips
	TagsText   string   // the stored tag string, for the search filter
	Checked    bool
	ToggleHref string
	OnlyHref   string // the URL that scopes the page to this character alone
}

// assetScopeSelector is the character scope control: a button
// naming the current selection over a searchable checklist of
// the account's characters.
type assetScopeSelector struct {
	Label      string // "All characters", selected names, or "N characters"
	All        bool
	AllHref    string // the reset: every character in scope
	Chars      []assetCharOption
	FeeMode    bool
	ActiveOn   bool
	ActiveName string
	ActiveHref string
	BestOn     bool
	BestHref   string
	Info       string
}

// assetCanCard is one container at the selected place, drawn as a
// folder: what is inside it is one click down.
type assetCanCard struct {
	ItemID    int64
	Name      string
	TypeName  string
	Stacks    int // stacks inside, at any depth
	ValueText string
	Hangar    string // a corporation's hangar it is in, when every hangar shows
	Href      string
	HueClass  string // the card icon box's accent, by position in the strip
}

// assetMatrixRow is one stack line of the matrix.
type assetMatrixRow struct {
	ItemID    int64
	OwnerID   int64
	OwnerName string // set when the scope spans characters
	Name      string
	TypeName  string // set when Name is the name its owner gave it
	TypeID    int64
	GroupName string
	IconURL   string
	Pip       string // the tech pip on the icon box (T2, FAC, CAP...), empty for none
	PipClass  string
	Assembled bool // an assembled ship: the row opens the inspector
	ShipHref  string
	ItemHref  string // a plain stack: the row selects it for the inspector's summary
	Selected  bool
	Where     string // search hits: the containment chain, outermost first
	Place     string // search hits: the station or structure
	Hangar    string // as assetCanCard.Hangar
	Note      string // BPC
	// Loadout chips, for ships holding anything.
	HasLoadout      bool
	Inside          int
	High, Mid, Low  int
	Sub, Rig, Cargo int
	Quantity        string
	VolumeText      string
	ValueText       string // empty when no house price knows the stack
	ValueNote       string // abyssal estimate age or "Rolls requested"
	IsAbyssal       bool
	// Spark is the value's hover card: the unit price's stored
	// 30-day line in The Forge, the house price region.
	Spark template.HTML
}

// assetSlotRow is one grouped line of the inspector: a module type
// and how many of it are fitted (or stacked, in the cargo section).
type assetSlotRow struct {
	ItemID        int64
	TypeID        int64
	AbyssalItemID int64
	Name          string
	Qty           int64
	ValueText     string
	ValueNote     string
	Sub           string // the cargo section's bay label
	Highlighted   bool
	ItemHref      string // overrides generic itemLink (e.g. abyssal item page)
	RollScore     string // e.g. "Roll 84/100" when scored
	TipSub        string // tooltip subtitle (base module + roll score, or slot/group)
	TipMeta       string // tooltip meta badge ("Abyssal", "Tech II", "Faction")
	TipLines      string // serialized FitTipUI lines ("Label|Value|Class|Kind;...")
}

// assetSlotSection is one slot family of the inspector.
type assetSlotSection struct {
	Title string
	Note  string // the ESI flag family, as the design shows it
	Rows  []assetSlotRow
}

// assetInspector is the right pane for one selected row: for an
// assembled ship, its fit by slot family, each module priced, and
// the EFT of the fit built by the fitting tool's own exporter;
// for anything else, the summary panel (Fallback): where the
// stack sits, how much of it there is, and what it is worth.
type assetInspector struct {
	ItemID        int64
	TypeID        int64
	Name          string
	TypeName      string
	GroupName     string
	IconURL       string
	Pip           string
	PipClass      string
	OwnerName     string
	Hangar        string // the corporation's hangar it is in
	TotalText     string
	PricedNote    string
	Sections      []assetSlotSection
	EFT           string
	FitDocJSON    string
	CloseHref     string
	VolumeText    string
	MarketHref    string
	ItemHref      string
	ContractsHref string
	Stats         *itemsheet.ItemStatsView
	// Abyssal per-item metadata when a mutated singleton has a stored roll.
	RollScore          string
	AbyssalSource      string
	AbyssalSourceHref  string
	AbyssalMutator     string
	AbyssalMutatorHref string
	BasePriceText      string
	BasePriceNote      string
	// The summary panel for a non-ship selection.
	Fallback     bool
	QuantityText string
	ValueText    string
	ValueNote    string
}

// assetMatrix is the middle pane for one selected place (or for
// every place, when Global).
type assetMatrix struct {
	Global     bool
	Title      string
	CrumbLoc   string          // the selected place's name, for the breadcrumb (Title becomes the can's name inside one)
	ListHref   string          // back to the directory state: no place, container or search picked
	Loc        module.PlaceRef // Title classified for the link policy
	SecKnown   bool
	SecText    string
	SecTier    int
	Region     string
	Workbench  string // opens the corporation's own structure in the loadout workbench
	Stacks     int64
	VolumeText string
	ValueText  string
	Unpriced   int64
	Tabs       []module.NavLink
	Cans       []assetCanCard
	CansStacks int
	InCan      string // the drilled-into container's name, when in one
	CanBack    string // href out of the container
	Rows       []assetMatrixRow
	Pager      *module.PageNav
	Sort       string
	SortDir    string // "asc" or "desc"
	SortHrefs  map[string]string
	Inspector  *assetInspector
}

// assetSearch is the middle pane in search mode: flat matching
// stacks across the scope, each saying where it is and whose it is.
type assetSearch struct {
	Query       string
	TotalStacks int
	Characters  int // characters with at least one hit
	Only        bool
	Rows        []assetMatrixRow
	Pager       *module.PageNav
	Sort        string
	SortDir     string
	SortHrefs   map[string]string
	Inspector   *assetInspector
}

// assetsPageView is the Assets page body.
type assetsPageView struct {
	Path      string // the page's address, for the search form
	Reader    int64  // the pilot a corporation's assets are read through, 0 on a pilot's own page
	Home      string // the page with nothing picked
	Loaded    bool
	Deep      bool // a place, container or search is picked, so a phone shows the main pane instead of the directory
	Warming   bool
	Syncing   []string // characters in scope whose first sync has not landed
	ItemsText string   // how many items, with separators
	Places    int
	TotalText string // the account's total estimated value, from the stored fold
	HasTotal  bool
	Selector  assetScopeSelector
	Directory []assetDirEntry
	Matrix    *assetMatrix
	Search    *assetSearch
	Saved     module.SavedViews
	// The state the search form carries.
	FormQuery     string
	FormTab       string
	FormScope     string
	BuyBasis      bool
	BasisMarkHref string
	BasisBuyHref  string
}

// assetTab is one entry of the switch over the matrix.
type assetTab struct{ id, label string }

// pilotAssetTabs divide a pilot's hangar by what is in it.
var pilotAssetTabs = []assetTab{
	{"all", "All Assets"},
	{"ships", "Ship Hangar"},
	{"items", "Item Hangar"},
	{"cans", "Station Cans"},
}

// pilotAssetFrame is the page of a pilot's own assets.
var pilotAssetFrame = assetFrame{path: "/assets/", tabs: pilotAssetTabs}

// assetFrame is what stays the same across every link of an assets page.
type assetFrame struct {
	path   string
	reader int64            // assetsPageView.Reader
	tabs   []assetTab       // "all" first
	places map[int64]string // the corporation's own structures by id
}

// hangarName is what the page calls a corporation's hangar.
func (f assetFrame) hangarName(id string) string {
	for _, t := range f.tabs {
		if t.id == id {
			return t.label
		}
	}
	return ""
}

// assetPageState is the parsed query-string state of the page.
type assetPageState struct {
	assetFrame
	scopeAll bool
	scopeIDs []int64 // the selected characters, in account order, when not scopeAll
	loc      string  // "", "all", or a location id
	tab      string
	can      int64
	ship     int64
	item     int64 // a plain stack selected for the inspector's summary panel
	query    string
	sort     string
	dir      string // "asc" or "desc"
	page     int    // 1-based page number
	hasPage  bool   // true when ?page= was explicitly passed
	buyBasis bool   // true when ?basis=buy ("Instant cash-out")
}

// defaultAssetSortDir is the natural initial direction for each sort column.
func defaultAssetSortDir(sortKey string) string {
	if sortKey == "name" {
		return "asc"
	}
	return "desc"
}

// inScope reports whether a character is in the page's scope.
func (st assetPageState) inScope(id int64) bool {
	if st.scopeAll {
		return true
	}
	return slices.Contains(st.scopeIDs, id)
}

// scopeParam is the scope parameter's value for the current
// set. The explicit empty scope (nothing selected) spells
// itself "none", so links built from it keep the state.
func (st assetPageState) scopeParam() string {
	if !st.scopeAll && len(st.scopeIDs) == 0 {
		return "none"
	}
	return module.JoinIDs(st.scopeIDs)
}

func validAssetTab(tabs []assetTab, id string) bool {
	return slices.ContainsFunc(tabs, func(t assetTab) bool { return t.id == id })
}

// hangar is the one hangar of a corporation the page shows, "" for all.
func (st assetPageState) hangar() string {
	if st.reader == 0 || st.tab == "all" {
		return ""
	}
	return st.tab
}

// rowHangar names a row's hangar while the page shows every hangar.
func (st assetPageState) rowHangar(id string) string {
	if st.hangar() != "" {
		return ""
	}
	return st.hangarName(id)
}

// tabLinks are the switch's entries: rowsIn counts the stacks of each, cans
// the containers. A corporation's empty hangars stay out, and one hangar
// alone needs no switch.
func (st assetPageState) tabLinks(rowsIn map[string]int, total, cans int) []module.NavLink {
	var links []module.NavLink
	for _, t := range st.tabs {
		n := rowsIn[t.id]
		switch t.id {
		case "all":
			n = total
		case "cans":
			n = cans
		}
		if st.reader != 0 && n == 0 && t.id != "all" && t.id != st.tab {
			continue
		}
		links = append(links, module.NavLink{
			Label: t.label, Count: esi.FormatInt(int64(n)), Active: st.tab == t.id,
			Href: st.href(map[string]string{"tab": t.id, "can": "", "ship": "", "item": ""}),
		})
	}
	if st.reader != 0 && st.tab == "all" && len(links) < 3 {
		return nil
	}
	return links
}

// parseAssetPageState reads the page's query-string state,
// defaulting anything unrecognized to the plain view. A
// corporation's page has no characters to scope by.
func parseAssetPageState(frame assetFrame, q url.Values, characters []db.Character, active db.Character) assetPageState {
	st := assetPageState{assetFrame: frame, tab: "all", sort: "value", scopeAll: true}
	if frame.reader == 0 {
		st.readScope(q, characters, active)
	}
	st.loc = q.Get("loc")
	if tab := q.Get("tab"); validAssetTab(st.tabs, tab) {
		st.tab = tab
	}
	st.can, _ = strconv.ParseInt(q.Get("can"), 10, 64)
	st.ship, _ = strconv.ParseInt(q.Get("ship"), 10, 64)
	st.item, _ = strconv.ParseInt(q.Get("item"), 10, 64)
	st.query = strings.TrimSpace(q.Get("q"))
	st.buyBasis = strings.EqualFold(strings.TrimSpace(q.Get("basis")), "buy")
	switch q.Get("sort") {
	case "name", "volume", "stacks", "qty":
		st.sort = q.Get("sort")
	}
	st.dir = defaultAssetSortDir(st.sort)
	switch q.Get("dir") {
	case "asc", "desc":
		st.dir = q.Get("dir")
	}
	st.page = 1
	if raw := strings.TrimSpace(q.Get("page")); raw != "" {
		if p, err := strconv.Atoi(raw); err == nil && p >= 1 {
			st.page = p
			st.hasPage = true
		}
	}
	return st
}

// readScope reads which characters the page covers.
func (st *assetPageState) readScope(q url.Values, characters []db.Character, active db.Character) {
	if s := q.Get("scope"); s == "none" {
		// An explicit empty scope: every character unselected.
		// The selector's All row unselects into it, and it is a
		// real state of its own; an absent scope means all.
		st.scopeAll, st.scopeIDs = false, []int64{}
	} else if s != "" && s != "all" {
		// The scope is a set of character IDs, comma-separated;
		// a lone ID is the one-character case. Unknown IDs drop out, and a set covering the
		// whole account (or nothing valid) reads as all.
		picked := make(map[int64]bool)
		for part := range strings.SplitSeq(s, ",") {
			if id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64); err == nil {
				picked[id] = true
			}
		}
		for _, ch := range characters {
			if picked[ch.CharacterID] {
				st.scopeIDs = append(st.scopeIDs, ch.CharacterID)
			}
		}
		if len(st.scopeIDs) > 0 && len(st.scopeIDs) < len(characters) {
			st.scopeAll = false
		} else {
			st.scopeIDs = nil
		}
	}
	// The search form's Only box: it
	// narrows the scope to the acting character.
	if q.Get("only") == "1" {
		st.scopeAll, st.scopeIDs = false, []int64{active.CharacterID}
	}
}

// viewLoc names the place the view is showing the way a
// selection link must carry it: opening a ship or a stack
// swaps the inspector only and never moves the view, so the
// link repeats the current place, with the bare address
// (which shows every location) spelled as the all place.
func (st assetPageState) viewLoc() string {
	if st.loc == "" {
		return "all"
	}
	return st.loc
}

// href builds a page URL from the state's canonical parameters
// with mutations applied (a key set to "" is dropped). Changing
// the location, tab, container, scope, query, sort or direction
// resets pagination to page 1 unless mut specifies "page".
func (st assetPageState) href(mut map[string]string) string {
	v := url.Values{}
	if st.reader != 0 {
		v.Set("character", strconv.FormatInt(st.reader, 10))
	}
	if !st.scopeAll {
		v.Set("scope", st.scopeParam())
	}
	if st.loc != "" {
		v.Set("loc", st.loc)
	}
	if st.tab != "all" {
		v.Set("tab", st.tab)
	}
	sortVal := st.sort
	dirVal := st.dir
	pageVal := st.page
	if st.query != "" {
		v.Set("q", st.query)
	}
	if st.buyBasis {
		v.Set("basis", "buy")
	}
	resetPage := false
	for k, val := range mut {
		switch k {
		case "sort":
			if val == "" {
				sortVal = "value"
			} else {
				sortVal = val
			}
			resetPage = true
		case "dir":
			dirVal = val
			resetPage = true
		case "page":
			if val == "" {
				pageVal = 1
			} else if p, err := strconv.Atoi(val); err == nil && p >= 1 {
				pageVal = p
			}
		default:
			if k == "loc" || k == "tab" || k == "can" || k == "scope" || k == "q" {
				resetPage = true
			}
			if val == "" {
				v.Del(k)
			} else {
				v.Set(k, val)
			}
		}
	}
	if _, hasDir := mut["dir"]; !hasDir {
		if _, hasSort := mut["sort"]; hasSort {
			dirVal = defaultAssetSortDir(sortVal)
		}
	}
	if resetPage {
		if _, hasPage := mut["page"]; !hasPage {
			pageVal = 1
		}
	}
	if sortVal != "value" {
		v.Set("sort", sortVal)
	}
	if dirVal != "" && dirVal != defaultAssetSortDir(sortVal) {
		v.Set("dir", dirVal)
	}
	if pageVal > 1 {
		v.Set("page", strconv.Itoa(pageVal))
	}
	if len(v) == 0 {
		return st.path
	}
	// The scope set's commas stay readable in the address bar;
	// a literal comma is a legal query character and decodes
	// back to the same value.
	return st.path + "?" + strings.ReplaceAll(v.Encode(), "%2C", ",")
}

// assetOwnerData is one owner's prepared snapshot: the flat
// list plus its containment index.
type assetOwnerData struct {
	owner assetOwner
	items []esi.Asset
	ix    *assetIndex
}

// hangar is the corporation's hangar something is in, "" on a pilot's own.
func (d *assetOwnerData) hangar(it esi.Asset) string {
	if !d.owner.corp() {
		return ""
	}
	if _, _, containers := d.ix.place(it); len(containers) > 0 {
		it = containers[0]
	}
	return assetHangar(it)
}

// handleAssets renders the Assets page. Asset data comes through
// the snapshot cache and the stored location values; every name
// is resolved from local caches only, so the page never waits on
// ESI.
func (app *Application) handleAssets(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.page(ctx)

	userID := app.userID(ctx)
	if userID == 0 {
		app.render(ctx, w, http.StatusOK, "assets.html", data)
		return
	}
	characters, err := app.queries.ListCharactersByUser(ctx, userID)
	if err != nil {
		logging.Errorf("assets: list characters for user %d: %v", userID, err)
		data.Error = "Could not load asset data; check the server log."
		app.render(ctx, w, http.StatusOK, "assets.html", data)
		return
	}
	if len(characters) == 0 {
		app.render(ctx, w, http.StatusOK, "assets.html", data)
		return
	}

	// The acting character, exactly as the page has always picked
	// it: an explicit ?character= the user owns wins and pins the
	// session (a view pick does not), then the session character,
	// then the first linked character.
	active := characters[0]
	pick := func(id int64) bool {
		for _, ch := range characters {
			if ch.CharacterID == id {
				active = ch
				return true
			}
		}
		return false
	}
	if want, _ := strconv.ParseInt(r.URL.Query().Get("character"), 10, 64); want != 0 && pick(want) {
		if !viewPick(r) {
			app.pinSessionCharacter(ctx, active.CharacterID, active.Name)
		}
	} else if sid := sessionCharID(app.sessions, ctx); sid == 0 || !pick(sid) {
		active = characters[0]
	}
	data.Assets = app.buildAssetsPage(ctx, userID, characters, active, r.URL.Query())
	app.attachAssetSparks(ctx, data.Assets)
	app.render(ctx, w, http.StatusOK, "assets.html", data)
}

// newAssetsView is the page body for one state, before its panes.
func newAssetsView(st assetPageState) *assetsPageView {
	return &assetsPageView{
		Path: st.path, Reader: st.reader,
		Home:          assetPageState{assetFrame: st.assetFrame, tab: "all", sort: "value", scopeAll: true}.href(nil),
		Deep:          st.loc != "" || st.can != 0 || st.ship != 0 || st.item != 0 || st.query != "",
		FormQuery:     st.query,
		FormTab:       st.tab,
		FormScope:     "all",
		BuyBasis:      st.buyBasis,
		BasisMarkHref: st.href(map[string]string{"basis": ""}),
		BasisBuyHref:  st.href(map[string]string{"basis": "buy"}),
	}
}

// buildAssetsPage assembles a pilot's own page for one state.
func (app *Application) buildAssetsPage(ctx context.Context, userID int64, characters []db.Character, active db.Character, q url.Values) *assetsPageView {
	st := parseAssetPageState(pilotAssetFrame, q, characters, active)
	view := newAssetsView(st)

	// The characters in scope, in account order.
	var scopeChars []db.Character
	scopeCharIDs := make([]int64, 0, len(characters))
	for _, ch := range characters {
		if st.inScope(ch.CharacterID) {
			scopeChars = append(scopeChars, ch)
			scopeCharIDs = append(scopeCharIDs, ch.CharacterID)
		}
	}

	// Check which characters in scope have an asset snapshot without
	// unmarshaling the payloads yet.
	hasSnap := make(map[int64]bool, len(scopeChars))
	if len(scopeCharIDs) > 0 {
		if stamps, err := app.queries.ListSnapshotStamps(ctx, db.ListSnapshotStampsParams{
			CharacterIds: scopeCharIDs, Kinds: []string{esi.SnapAssets},
		}); err == nil {
			for _, s := range stamps {
				hasSnap[s.CharacterID] = true
			}
		} else {
			logging.Errorf("assets: list snapshot stamps: %v", err)
		}
	}
	var synced []assetOwner
	for _, ch := range scopeChars {
		if !hasSnap[ch.CharacterID] {
			view.Syncing = append(view.Syncing, ch.Name)
			continue
		}
		synced = append(synced, pilotAssets(ch))
	}

	// The scope selector and saved quick filters work in every mode.
	view.Selector = buildScopeSelector(characters, charScope{all: st.scopeAll, ids: st.scopeIDs}, func(scope string) string {
		return st.href(map[string]string{"scope": scope, "can": "", "ship": "", "item": ""})
	})
	if !st.scopeAll {
		view.FormScope = st.scopeParam()
	}
	view.Saved = module.SavedViews{Label: "My filters", One: "filter", Path: "/assets/filters", Save: "+ Save current view",
		Shown: url.Values{"q": {st.query}, "tab": {st.tab}, "scope": {view.FormScope}}}
	for _, f := range app.assetFiltersFor(ctx, userID) {
		view.Saved.Views = append(view.Saved.Views, module.NavLink{Label: f.Name, Href: f.href()})
	}
	app.fillAssets(ctx, view, userID, synced, st)
	return view
}

// CorpAssets draws the console over what a corporation owns, read through
// one of the account's pilots: "" when it owns nothing. The caller has
// checked that the pilot may.
func (app *Application) CorpAssets(ctx context.Context, reader db.Character, corp module.CorpViewBase, q url.Values) (template.HTML, error) {
	st := parseAssetPageState(assetFrame{
		path: "/corporations/assets/", reader: reader.CharacterID,
		tabs: app.corpHangars(ctx, reader.CharacterID), places: app.CorpStructureNames(ctx, reader.CharacterID),
	}, q, nil, db.Character{})
	view := newAssetsView(st)
	app.fillAssets(ctx, view, reader.UserID, []assetOwner{corpAssets(reader.UserID, corp.CorpID, corp.CorpTitle, reader.CharacterID)}, st)
	if view.Places == 0 {
		return "", nil
	}
	app.attachAssetSparks(ctx, view)
	return app.Fragment("assets.html", "assets-console", view)
}

// fillAssets fills the panes with what owners, whose lists are stored, hold.
func (app *Application) fillAssets(ctx context.Context, view *assetsPageView, userID int64, owners []assetOwner, st assetPageState) {
	ownerIDs := make([]int64, len(owners))
	for i, o := range owners {
		ownerIDs[i] = o.ID
	}
	// Browsing reads the stored rows, once every owner has them. A search
	// reads the lists themselves, and so does an item no row stands for:
	// it is inside an assembled ship, whose inspector opens instead.
	stored := false
	if st.query == "" && len(owners) > 0 {
		ids, err := app.queries.ListAssetItemValueCharactersIn(ctx, db.ListAssetItemValueCharactersInParams{UserID: userID, CharacterIds: ownerIDs})
		stored = err == nil && len(ids) == len(owners)
	}
	if stored && st.item != 0 && st.ship == 0 {
		_, err := app.queries.GetAssetItemValueByItem(ctx, db.GetAssetItemValueByItemParams{UserID: userID, CharacterIds: ownerIDs, ItemID: st.item})
		stored = err == nil
	}

	datas := make([]*assetOwnerData, 0, len(owners))
	lk := assetLookups{volumeOf: func(int64) float64 { return 0 }}
	if stored {
		for _, o := range owners {
			datas = append(datas, &assetOwnerData{owner: o})
		}
	} else {
		var allItems []esi.Asset
		for _, o := range owners {
			items, _, ok := app.ownerAssets(ctx, o)
			if !ok {
				view.Syncing = append(view.Syncing, o.Name)
				continue
			}
			allItems = append(allItems, items...)
			datas = append(datas, &assetOwnerData{owner: o, items: items, ix: app.newAssetIndex(ctx, items)})
		}
		// A search prices only what it can show: its hits, and what a hit
		// that holds things carries (a ship is worth its contents). Every
		// item still gets its type facts (ship, volume) for the directory.
		// A page view never queues abyssal reads; the worker's fold does.
		priced := allItems
		if st.query != "" {
			priced = assetSearchPricedItems(datas, st.query)
		}
		lk = app.buildAssetLookupsPriced(ctx, allItems, priced, st.buyBasis)
	}
	view.Loaded = len(datas) > 0
	view.Warming = !view.Loaded

	view.Directory = app.buildAssetDirectory(ctx, userID, datas, st, lk)
	for _, e := range view.Directory {
		if !e.All {
			view.Places++
			continue
		}
		view.ItemsText = esi.FormatInt(e.Items)
		if e.HasValue {
			view.TotalText, view.HasTotal = e.ValueText, true
		}
	}
	switch {
	case st.query != "":
		view.Search = app.buildAssetSearch(ctx, datas, st, view.Directory, lk)
	case stored:
		view.Matrix = app.buildAssetMatrixFromStore(ctx, userID, owners, st, view.Directory)
	default:
		view.Matrix = app.buildAssetMatrix(ctx, datas, st, view.Directory, lk)
	}
}

// buildAssetLookupsForItems builds bounded type and item-aware
// abyssal lookups for a specific slice of assets (used by search,
// ship inspector, and unfolded character fallback).
func (app *Application) buildAssetLookupsForItems(ctx context.Context, items []esi.Asset, buyBasis bool) assetLookups {
	return app.buildAssetLookupsPriced(ctx, items, items, buyBasis)
}

// buildAssetLookupsPriced is buildAssetLookupsForItems with prices and
// abyssal rolls read for priced alone (a subset of items): the type
// facts (ship, volume, group, meta, category) still cover every item.
func (app *Application) buildAssetLookupsPriced(ctx context.Context, items, priced []esi.Asset, buyBasis bool) assetLookups {
	typeSet := make(map[int64]bool)
	for _, it := range items {
		typeSet[it.TypeID] = true
	}
	typeIDs := make([]int64, 0, len(typeSet))
	for id := range typeSet {
		typeIDs = append(typeIDs, id)
	}
	pricedSet := make(map[int64]bool)
	for _, it := range priced {
		pricedSet[it.TypeID] = true
	}
	pricedTypes := make([]int64, 0, len(pricedSet))
	for id := range pricedSet {
		pricedTypes = append(pricedTypes, id)
	}
	itemPrices, err := app.GetItemPrices(ctx, defaultMarketRegion, pricedTypes)
	if err != nil {
		logging.Errorf("assets: prices: %v", err)
	}
	abyssals := app.loadAssetAbyssals(ctx, priced, pricedTypes, 0)
	now := time.Now().UTC()

	typePrice := func(typeID int64) (float64, bool) {
		ip, ok := itemPrices[typeID]
		if !ok {
			return 0, false
		}
		// Worth is the estimated value; the cash-out basis is what the
		// hub's buy orders pay now (Bid).
		if buyBasis {
			return ip.Bid, ip.Bid > 0
		}
		return ip.Mark, ip.Mark > 0
	}
	lk := assetLookups{
		priceOf: typePrice,
		priceItem: func(it esi.Asset) (float64, bool) {
			return abyssals.priceOf(it, typePrice)
		},
		priceNote: func(it esi.Asset) string {
			tier, asof := abyssals.provenance(it)
			return formatAssetPriceNote(tier, asof, now)
		},
		isAbyssal: func(typeID int64) bool { return abyssals.mutated[typeID] },
		abyssalOf: func(itemID int64) (*db.AbyssalItem, bool) {
			ab, ok := abyssals.items[itemID]
			return ab, ok && ab != nil
		},
		shipTypes: make(map[int64]bool),
	}
	if ids, err := app.queries.ListSDEShipTypeIDs(ctx, typeIDs); err != nil {
		logging.Errorf("assets: ship types: %v", err)
	} else {
		for _, id := range ids {
			lk.shipTypes[id] = true
		}
	}
	volumes := make(map[int64]float64)
	if rows, err := app.queries.ListSDETypePhysicsByIDs(ctx, typeIDs); err != nil {
		logging.Errorf("assets: type volumes: %v", err)
	} else {
		for _, row := range rows {
			volumes[row.TypeID] = row.Volume
		}
	}
	lk.volumeOf = func(typeID int64) float64 { return volumes[typeID] }
	groupIDs := app.esi.CachedTypeGroups(ctx, typeIDs)
	uniqGroups := make([]int64, 0, len(groupIDs))
	seenGroup := make(map[int64]bool)
	for _, gid := range groupIDs {
		if gid > 0 && !seenGroup[gid] {
			seenGroup[gid] = true
			uniqGroups = append(uniqGroups, gid)
		}
	}
	groupNames := app.esi.CachedGroupNames(ctx, uniqGroups)
	lk.groupOf = func(typeID int64) string { return groupNames[groupIDs[typeID]] }
	metaGroups := make(map[int64]int)
	if rows, err := app.queries.ListAssetTypeMetaGroups(ctx, typeIDs); err != nil {
		logging.Errorf("assets: meta groups: %v", err)
	} else {
		for _, row := range rows {
			metaGroups[row.TypeID] = int(row.Value)
		}
	}
	lk.metaOf = func(typeID int64) int { return metaGroups[typeID] }
	categories := make(map[int64]int64)
	if rows, err := app.queries.ListSDETypeCategories(ctx, typeIDs); err != nil {
		logging.Errorf("assets: type categories: %v", err)
	} else {
		for _, row := range rows {
			categories[row.TypeID] = row.CategoryID
		}
	}
	lk.categoryOf = func(typeID int64) int64 { return categories[typeID] }
	return lk
}

// buildAssetDirectory folds the stored per-location values of the
// owners in scope into directory entries, sorted by value.
// One with a snapshot but no stored fold yet contributes
// counts folded on the spot, with no value claimed: its places
// show their stacks and ships, and the value lands at the next
// worker cycle.
func (app *Application) buildAssetDirectory(ctx context.Context, userID int64, datas []*assetOwnerData, st assetPageState, lk assetLookups) []assetDirEntry {
	type agg struct {
		locType string
		value   float64
		priced  int64
		stacks  int64
		items   int64
		ships   int64
		volume  float64
	}
	byLoc := make(map[int64]*agg)
	var locOrder []int64
	add := func(locID int64, locType string, v assetLocValue) {
		a, ok := byLoc[locID]
		if !ok {
			a = &agg{locType: locType}
			byLoc[locID] = a
			locOrder = append(locOrder, locID)
		}
		a.value += v.EstValue
		a.priced += v.PricedStacks
		a.stacks += v.TotalStacks
		a.items += v.TotalItems
		a.ships += v.Ships
		a.volume += v.Volume
	}

	folded := make(map[int64]bool)
	ids := make([]int64, len(datas))
	for i, cd := range datas {
		ids[i] = cd.owner.ID
	}
	if rows, err := app.queries.ListAssetLocationValues(ctx, db.ListAssetLocationValuesParams{UserID: userID, CharacterIds: ids}); err != nil {
		logging.Errorf("assets: list location values for user %d: %v", userID, err)
	} else {
		for _, row := range rows {
			folded[row.CharacterID] = true
			estVal := row.EstValue
			if st.buyBasis {
				estVal = row.ValueBuy
			}
			add(row.LocationID, row.LocationType, assetLocValue{
				LocationID: row.LocationID, LocationType: row.LocationType,
				EstValue: estVal, ValueBuy: row.ValueBuy, PricedStacks: row.PricedStacks,
				TotalStacks: row.TotalStacks, TotalItems: row.TotalItems,
				Ships: row.Ships, Volume: row.Volume,
			})
		}
	}
	noPrice := func(esi.Asset) (float64, bool) { return 0, false }
	for _, cd := range datas {
		if folded[cd.owner.ID] {
			continue
		}
		for _, v := range foldAssetLocationValues(cd.items, func(id int64) bool { return lk.shipTypes[id] }, noPrice, lk.volumeOf) {
			add(v.LocationID, v.LocationType, v)
		}
	}

	placeMemo := make(map[int64]module.PlaceRef)
	entries := make([]assetDirEntry, 0, len(byLoc))
	var maxValue float64
	for _, locID := range locOrder {
		a := byLoc[locID]
		if a.value > maxValue {
			maxValue = a.value
		}
		title := app.assetLocationTitle(ctx, locID, a.locType, nil, func(typeID int64) string {
			return fmt.Sprintf("Type #%d", typeID)
		}, st.places)
		// An item-parented place cannot occur at the top level, so
		// the name lookup above is never the answer.
		e := assetDirEntry{
			LocationID: locID, Title: title,
			Stacks: a.stacks, Ships: a.ships, Items: a.items,
			Value: a.value, volume: a.volume, HasValue: a.priced > 0, Unpriced: a.stacks - a.priced,
		}
		e.Loc = app.LinkPlaceMemo(ctx, placeMemo, locID, title)
		if a.priced > 0 {
			e.ValueText = humanize.ISKCompact(a.value)
		}
		if sysID, ok := app.assetLocationSystem(ctx, locID, a.locType); ok {
			if text, tier, known := app.SystemSecurity(ctx, sysID); known {
				e.SecKnown, e.SecText, e.SecTier = true, text, tier
			}
			if region, ok := app.SystemRegion(ctx, sysID); ok {
				e.Region = region
			}
		}
		entries = append(entries, e)
	}
	slices.SortFunc(entries, func(a, b assetDirEntry) int {
		return cmp.Or(cmp.Compare(b.Value, a.Value), cmp.Compare(b.Stacks, a.Stacks), cmp.Compare(a.Title, b.Title))
	})
	for i := range entries {
		if maxValue > 0 {
			entries[i].Share = 100 * entries[i].Value / maxValue
		}
		entries[i].Href = st.href(map[string]string{
			"loc": strconv.FormatInt(entries[i].LocationID, 10), "can": "", "ship": "", "item": "", "q": "",
		})
	}

	// The global row leads: every place in scope, summed.
	global := assetDirEntry{All: true, Title: "All Locations", Loc: module.PlaceRef{Name: "All Locations"}, Href: st.href(map[string]string{"loc": "all", "can": "", "ship": "", "item": "", "q": ""})}
	for _, e := range entries {
		global.Stacks += e.Stacks
		global.Ships += e.Ships
		global.Items += e.Items
		global.Value += e.Value
		global.volume += e.volume
		global.Unpriced += e.Unpriced
		if e.HasValue {
			global.HasValue = true
		}
	}
	if global.HasValue {
		global.ValueText = humanize.ISKCompact(global.Value)
	}
	return append([]assetDirEntry{global}, entries...)
}

// assetLocationSystem resolves a place to its solar system: a
// system is itself, a station reads its SDE row, a structure
// reads its stored context. Anything else has no known system.
func (app *Application) assetLocationSystem(ctx context.Context, locID int64, locType string) (int64, bool) {
	switch locType {
	case "solar_system":
		return locID, true
	case "station":
		if st, err := app.queries.GetSDEStation(ctx, locID); err == nil && st.SystemID > 0 {
			return st.SystemID, true
		}
	case "structure":
		if sc, err := app.queries.GetStructureContext(ctx, locID); err == nil && sc.SystemID > 0 {
			return sc.SystemID, true
		}
	}
	return 0, false
}

// assetVolume formats a volume in m3: whole numbers with
// thousands separators at any real size, one decimal below ten.
func assetVolume(v float64) string {
	if v > 0 && v < 10 {
		return fmt.Sprintf("%.1f m³", v)
	}
	return esi.FormatInt(int64(math.Round(v))) + " m³"
}

// attachAssetSparks gives each priced stack on the page its value's
// hover card, from the stored 30-day lines: one read for the rows
// the page shows (the matrix or the search, each capped).
func (app *Application) attachAssetSparks(ctx context.Context, v *assetsPageView) {
	if v == nil {
		return
	}
	var lists [][]assetMatrixRow
	if v.Matrix != nil {
		lists = append(lists, v.Matrix.Rows)
	}
	if v.Search != nil {
		lists = append(lists, v.Search.Rows)
	}
	var keys []module.SparkKey
	for _, rows := range lists {
		for _, r := range rows {
			if r.ValueText != "" && !r.IsAbyssal {
				keys = append(keys, module.SparkKey{RegionID: defaultMarketRegion, TypeID: r.TypeID})
			}
		}
	}
	cards := app.PriceSparks(ctx, keys)
	if len(cards) == 0 {
		return
	}
	for _, rows := range lists {
		for i := range rows {
			if rows[i].ValueText != "" && !rows[i].IsAbyssal {
				rows[i].Spark = cards[module.SparkKey{RegionID: defaultMarketRegion, TypeID: rows[i].TypeID}]
			}
		}
	}
}
