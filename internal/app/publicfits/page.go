package publicfits

import (
	"context"
	"errors"
	json "github.com/goccy/go-json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// Public fits: the fits anyone here has made public. The browser and
// the fit pages sit outside the auth middleware: anonymous readers
// get the same stored rows, and every filter, sort and page is a
// SQL predicate with LIMIT/OFFSET. Role matches a fit's tags
// against the fleet-role taxonomy; there is no stored role column.
// ---------------------------------------------------------------------------

const (
	// publicFitsPerPage bounds every browser page; the total
	// riding the list query feeds the page links.
	publicFitsPerPage = 24
	// publicFitDefaultSort: every public fit, newest first.
	publicFitDefaultSort = "new"
)

// publicFitAges are the Updated filter's choices in days, in
// display order; anything else means any time.
var publicFitAges = []int{14, 30, 90}

// publicFitSorts are the browser's sort orders in display order;
// the first is the default (publicFitDefaultSort). Keys are
// allowlisted: only these ever reach the ORDER BY. No sort hides
// a fit: age is the Updated filter's business.
var publicFitSorts = []struct{ Key, Label string }{
	{publicFitDefaultSort, "Newest"},
	{"rank", "Rank"},
	{"views", "Most viewed"},
	{"old", "Oldest"},
	{"name", "Name A-Z"},
	{"namedesc", "Name Z-A"},
	{"pricelo", "Price low-high"},
	{"pricehi", "Price high-low"},
}

// publicFitFilters is the browser's parsed address. IncludeName
// and ExcludeName are what was typed; Include and Exclude are the
// resolved type IDs (0 when blank or unresolvable, with a Note).
type publicFitFilters struct {
	Q           string
	Role        string
	Kind        string // module.FitKindShip, FitKindStructure or "" for both
	Hull        string
	HullQ       string
	MinStars    float64
	Include     int64
	IncludeName string
	Exclude     int64
	ExcludeName string
	Faction     string
	MaxPrice    float64
	Alpha       bool
	Tag         string
	// SinceDays keeps fits updated within that many days; 0 is
	// any time, the default.
	SinceDays int
	Sort      string
	Page      int
	Note      string
	// For is the doctrine a keeper is choosing fits for (?for=), kept
	// in every address the browser builds so a search, a filter or an
	// added fit leaves its Add buttons in place.
	For string
}

// parsePublicFitFilters reads the browser address; unknown sorts
// fall back to the default, bad numbers to blank.
func (app *page) parsePublicFitFilters(ctx context.Context, query url.Values) publicFitFilters {
	f := publicFitFilters{
		Q:       strings.TrimSpace(query.Get("q")),
		Role:    strings.TrimSpace(query.Get("role")),
		Kind:    module.FitKind(query.Get("kind")),
		Hull:    strings.TrimSpace(query.Get("hull")),
		HullQ:   strings.TrimSpace(query.Get("hullq")),
		Faction: strings.TrimSpace(query.Get("faction")),
		Tag:     strings.TrimSpace(query.Get("tag")),
		Sort:    strings.TrimSpace(query.Get("sort")),
	}
	if id, err := strconv.ParseInt(strings.TrimSpace(query.Get("for")), 10, 64); err == nil && id > 0 {
		f.For = strconv.FormatInt(id, 10)
	}
	if f.Sort == "" {
		f.Sort = publicFitDefaultSort
	}
	known := false
	for _, s := range publicFitSorts {
		if s.Key == f.Sort {
			known = true
		}
	}
	if !known {
		f.Sort = publicFitDefaultSort
	}
	if days, err := strconv.Atoi(strings.TrimSpace(query.Get("updated"))); err == nil {
		for _, age := range publicFitAges {
			if days == age {
				f.SinceDays = days
			}
		}
	}
	if v, err := strconv.ParseFloat(strings.TrimSpace(query.Get("stars")), 64); err == nil && v > 0 {
		if v > 5 {
			v = 5
		}
		f.MinStars = v
	}
	f.IncludeName = strings.TrimSpace(query.Get("include"))
	f.ExcludeName = strings.TrimSpace(query.Get("exclude"))
	if f.IncludeName != "" {
		if id, ok := app.resolveFitModuleType(ctx, f.IncludeName); ok {
			f.Include = id
		} else {
			f.Note = "No module named " + strconv.Quote(f.IncludeName) + "; that filter was ignored."
		}
	}
	if f.ExcludeName != "" {
		if id, ok := app.resolveFitModuleType(ctx, f.ExcludeName); ok {
			f.Exclude = id
		} else {
			note := "No module named " + strconv.Quote(f.ExcludeName) + "; that filter was ignored."
			if f.Note != "" {
				f.Note += " " + note
			} else {
				f.Note = note
			}
		}
	}
	switch f.Faction {
	case "none":
	default:
		f.Faction = "any"
	}
	if v, err := strconv.ParseFloat(strings.TrimSpace(query.Get("maxprice")), 64); err == nil && v > 0 {
		f.MaxPrice = v
	}
	f.Alpha = query.Get("alpha") == "1"
	if p, err := strconv.Atoi(strings.TrimSpace(query.Get("page"))); err == nil && p > 1 {
		f.Page = p
	} else {
		f.Page = 1
	}
	return f
}

// resolveFitModuleType maps a typed module name to its type ID:
// exact SDE name match only, so a filter never silently means a
// different module than the one named.
func (app *page) resolveFitModuleType(ctx context.Context, name string) (int64, bool) {
	if name == "" {
		return 0, false
	}
	row, err := app.queries.GetSDETypeByName(ctx, name)
	if err != nil || row.TypeID <= 0 {
		return 0, false
	}
	return row.TypeID, true
}

// listParams renders the filters into the list query's shape; the
// filtered total rides every returned row (COUNT(*) OVER()).
func (f publicFitFilters) listParams(limit int64) db.ListPublicFitsParams {
	return db.ListPublicFitsParams{
		Sort: f.Sort, Q: f.Q, Role: f.Role, Kind: f.Kind, Hull: f.Hull, Hullq: f.HullQ,
		Minstars: f.MinStars, Include: f.Include, Exclude: f.Exclude,
		Faction: f.Faction, Maxprice: f.MaxPrice, Alpha: f.Alpha, Tag: f.Tag,
		Sincedays: int32(f.SinceDays),
		Rlimit:    limit, Roffset: int64(f.Page-1) * limit,
	}
}

// publicFitsView is the browser page.
type publicFitsView struct {
	Browser *module.FitBrowserView
}

// browser describes the public browser's address, so its links come from
// one address builder. Defaults (newest first, any faction, page one) are
// left out of the address.
func (f publicFitFilters) browser() *module.FitBrowser {
	num := func(v float64) string {
		if v <= 0 {
			return ""
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	alpha, updated, faction := "", "", f.Faction
	if f.Alpha {
		alpha = "1"
	}
	if f.SinceDays > 0 {
		updated = strconv.Itoa(f.SinceDays)
	}
	if faction == "any" {
		faction = ""
	}
	as := func(label string) func(string) string { return func(string) string { return label } }
	b := &module.FitBrowser{
		Path: module.PublicFitsPath, Q: f.Q, Include: f.IncludeName, Exclude: f.ExcludeName, Sort: f.Sort, Page: f.Page, Per: publicFitsPerPage,
		Filters: []module.FitFilter{
			{Key: "role", Title: "Part", Value: f.Role},
			{Key: "kind", Title: module.FitKindTitle, Value: f.Kind, Label: module.FitKindLabel},
			{Key: "hull", Title: "Hull class", Value: f.Hull},
			{Key: "stars", Title: "Rating", Value: num(f.MinStars), Label: func(v string) string { return v + " or more" }},
			{Key: "updated", Title: "Updated", Value: updated, Label: updatedLabel},
			{Key: "tag", Title: "Tag", Value: f.Tag},
			{Key: "hullq", Title: "Hull", Value: f.HullQ},
			{Key: "maxprice", Title: "Max price", Value: num(f.MaxPrice), Label: func(string) string { return esi.FormatISK(f.MaxPrice) + " ISK" }},
			{Key: "alpha", Title: "Only", Value: alpha, Label: as(publicFitAlpha)},
			{Key: "faction", Title: "Only", Value: faction, Label: as(publicFitNoFaction)},
		},
	}
	for _, s := range publicFitSorts {
		b.Sorts = append(b.Sorts, module.FitSort{Key: s.Key, Label: s.Label})
	}
	if f.For != "" {
		b.Fixed = url.Values{"for": {f.For}}
	}
	return b
}

// The browser's two yes or no filters.
const (
	publicFitAlpha     = "Alpha-friendly"
	publicFitNoFaction = "No faction modules"
)

// updatedLabel words an Updated choice.
func updatedLabel(days string) string { return "Last " + days + " days" }

// filters are the ones the browser offers: pick lists, and the tags as
// chips. Hull classes and tags are those public fits have, with how many
// have them.
func (app *page) filters(ctx context.Context, f publicFitFilters) (selects, chips []module.FilterRow) {
	choice := func(value, label, chosen string) module.FilterChoice {
		return module.FilterChoice{Value: value, Label: label, On: strings.EqualFold(value, chosen)}
	}
	parts := module.FilterRow{Key: "role", Title: "Part", Any: "Any"}
	for _, role := range app.deps.FleetRoles() {
		parts.Choices = append(parts.Choices, choice(role, role, f.Role))
	}
	kinds := module.FilterRow{Key: "kind", Title: module.FitKindTitle, Any: "All"}
	classes := module.FilterRow{Key: "hull", Title: "Hull class", Any: "Any"}
	fits := map[string]int{}
	if hulls, err := app.queries.PublicFitHullFacets(ctx); err != nil {
		logging.Errorf("public fits: hull facets: %v", err)
	} else {
		for _, h := range hulls {
			kind := module.FitKindShip
			if h.Structure {
				kind = module.FitKindStructure
			}
			fits[kind] += int(h.Fits)
			if f.Kind != "" && f.Kind != kind {
				continue // the classes of the kind picked
			}
			c := choice(h.Hull, h.Hull, f.Hull)
			c.Count, c.Tally = int(h.Fits), true
			classes.Choices = append(classes.Choices, c)
		}
	}
	// Offered once there are fits of both kinds, or while it narrows.
	if len(fits) > 1 || f.Kind != "" {
		for _, kind := range []string{module.FitKindShip, module.FitKindStructure} {
			c := choice(kind, module.FitKindLabel(kind), f.Kind)
			c.Count, c.Tally = fits[kind], true
			kinds.Choices = append(kinds.Choices, c)
		}
	}
	rating := module.FilterRow{Key: "stars", Title: "Rating", Any: "Any"}
	stars := strconv.FormatFloat(f.MinStars, 'f', -1, 64)
	for _, least := range []string{"4.5", "4", "3"} {
		rating.Choices = append(rating.Choices, choice(least, least+"+ ★", stars))
	}
	updated := module.FilterRow{Key: "updated", Title: "Updated", Any: "Any time"}
	for _, days := range publicFitAges {
		v := strconv.Itoa(days)
		updated.Choices = append(updated.Choices, choice(v, updatedLabel(v), strconv.Itoa(f.SinceDays)))
	}
	only := module.FilterRow{Key: "only", Title: "Only", Choices: []module.FilterChoice{
		{Key: "alpha", Value: "1", Label: publicFitAlpha, On: f.Alpha},
		{Key: "faction", Value: "none", Label: publicFitNoFaction, On: f.Faction == "none"},
	}}
	tags := module.FilterRow{Key: "tag", Title: "Tag", Any: "Any"}
	if facets, err := app.queries.PublicFitTagFacets(ctx); err != nil {
		logging.Errorf("public fits: tag facets: %v", err)
	} else {
		for _, tg := range facets {
			c := choice(tg.Tag, tg.Tag, f.Tag)
			c.Count, c.Tally = int(tg.Fits), true
			tags.Choices = append(tags.Choices, c)
		}
	}
	for _, row := range []module.FilterRow{kinds, parts, classes, rating, updated, only} {
		if len(row.Choices) > 0 {
			selects = append(selects, row)
		}
	}
	if len(tags.Choices) > 0 {
		tags.Fold(publicFitTagChips)
		chips = append(chips, tags)
	}
	return selects, chips
}

// publicFitTagChips is how many tags show before the "more" button.
const publicFitTagChips = 12

// handlePublicFits renders the anonymous fit browser: one bounded
// SQL page of stored rows, facet chips from bounded aggregate
// reads, no per-user queries when nobody is signed in.
func (app *page) handlePublicFits(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := &PageData{ShellData: app.deps.PublicShell(ctx)}
	data.HeadMeta = app.deps.HeadMeta(module.PageMeta{
		Title:         "Public Fits",
		Description:   "Browse community EVE Online ship fittings shared by their authors, with prices and stats for every loadout.",
		CanonicalPath: "/fittings/public/",
	})
	userID := app.deps.UserID(ctx)
	filters := app.parsePublicFitFilters(ctx, r.URL.Query())

	// One query serves the page: the filtered total rides every row
	// (COUNT(*) OVER()). A page past the end returns no rows to read
	// the total from, so probe the first page once, then clamp and
	// list the clamped page, the same page the old count-first flow
	// rendered for an out-of-range request.
	rows, err := app.queries.ListPublicFits(ctx, filters.listParams(publicFitsPerPage))
	if err != nil {
		logging.Errorf("public fits: list: %v", err)
		data.Error = "Could not load public fits; check the server log."
		app.deps.Render(ctx, w, http.StatusOK, "fittings_public.html", data)
		return
	}
	var total int64
	var firstPage []db.ListPublicFitsRow
	if len(rows) > 0 {
		total = rows[0].TotalCount
	} else if filters.Page > 1 {
		probe := filters
		probe.Page = 1
		firstPage, err = app.queries.ListPublicFits(ctx, probe.listParams(publicFitsPerPage))
		if err != nil {
			logging.Errorf("public fits: list: %v", err)
			data.Error = "Could not load public fits; check the server log."
			app.deps.Render(ctx, w, http.StatusOK, "fittings_public.html", data)
			return
		}
		if len(firstPage) > 0 {
			total = firstPage[0].TotalCount
		}
	}
	pages := max(int((total+publicFitsPerPage-1)/publicFitsPerPage), 1)
	if filters.Page > pages {
		filters.Page = pages
		if filters.Page == 1 && firstPage != nil {
			rows = firstPage
		} else {
			rows, err = app.queries.ListPublicFits(ctx, filters.listParams(publicFitsPerPage))
			if err != nil {
				logging.Errorf("public fits: list: %v", err)
				data.Error = "Could not load public fits; check the server log."
				app.deps.Render(ctx, w, http.StatusOK, "fittings_public.html", data)
				return
			}
		}
	}
	browser := filters.browser()
	view := browser.View()
	for _, row := range rows {
		view.Cards = append(view.Cards, module.PublicFitCardOf(row, userID))
	}
	browser.LinkTags(view.Cards)
	module.ListFitContents(ctx, app.deps.FitBuilder(), view.Cards)
	// doctrineChosenFor returns nil unless the account keeps the
	// doctrine, so a non-nil choice is the keeper flag itself.
	chosen := app.deps.DoctrineChosenFor(ctx, userID, filters.For)
	if chosen != nil {
		// Choosing fits is doctrine work: the page sits under Doctrines.
		data.NavAs = "doctrine.html"
		view.AddTo(chosen, app.deps.FleetRoles())
	}
	view.Found = int(total)
	view.Pager = module.BuildPageNav(filters.Page, pages, int(total), "fit-list", func(p int) string {
		return browser.Address(map[string]string{"page": module.PageParam(p)})
	})
	view.Side = true
	view.Selects, view.Rows = app.filters(ctx, filters)
	view.Fields = []module.FilterField{
		{Name: "hullq", Label: "Hull", Value: filters.HullQ, Placeholder: "Ship name"},
		{Name: "maxprice", Label: "Max price", Value: browser.Value("maxprice"), Placeholder: "ISK", Numeric: true},
	}
	view.Note, view.ModuleHint = filters.Note, "Exact module name"
	view.SuggestURL, view.Placeholder = module.PublicFitsPath+"suggest", "Fit, ship or author…"
	view.Empty = `Nobody has made a fit public yet. To share one of yours, tick "Make public" on it in the fitting tool.`
	data.PublicFits = &publicFitsView{Browser: view}
	app.deps.Render(ctx, w, http.StatusOK, "fittings_public.html", data)
}

// handlePublicFitSuggest feeds the public browser search box
// (GET /fittings/public/suggest?q=): one bounded SQL read.
func (app *page) handlePublicFitSuggest(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.deps.UserID(ctx)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) < 2 {
		app.deps.WriteSuggest(w, nil)
		return
	}
	rows, err := app.queries.SearchPublicFittings(ctx, db.SearchPublicFittingsParams{Q: q, UserID: userID})
	if err != nil {
		logging.Errorf("public fits: suggest: %v", err)
		app.deps.WriteSuggest(w, nil)
		return
	}
	out := make([]module.SuggestItem, 0, len(rows))
	for _, row := range rows {
		ship := row.ShipName
		if ship == "" {
			ship = app.deps.TypeNameOrID(ctx, row.ShipTypeID)
		}
		label := ship
		if author := row.AuthorName; author != "" {
			label += " · by " + author
		}
		out = append(out, module.SuggestItem{
			Name: row.Name, Label: label,
			URL: module.PublicFitsPath + "fit/" + module.IDString(row.ID) + "/",
		})
	}
	app.deps.WriteSuggest(w, out)
}

// publicFitView is one stable public fit page: the stored fit,
// its modules grouped server-side, the EFT text, the rating
// state, and absolute share links. Sim is the same All-V
// workbench view the fitting tool renders, shown read-only.
// Sections, Sim and EFT come from the stored page.
type publicFitView struct {
	Card        module.PublicFitCard
	Description string
	Sections    any // the stored page's module groups (core's fitting view)
	Sim         any // the stored read-only workbench view
	EFT         string
	AvgStars    float64
	StarCount   int64
	MyStars     int64
	PageURL     string
	// Shared marks a link-only anonymous fit (never listed in
	// the browser, no ratings); CanDelete offers its creator
	// the delete control.
	Shared    bool
	CanDelete bool
	DeleteURL string
	// Preparing: the stored page for this version of the fit is
	// not built yet (the worker builds it within a cycle or two).
	Preparing    bool
	ShareDiscord string // a ready-to-paste Discord message: the fit, its ship and the link (Discord has no share URL)
	// ShareCard is the Share card dialog: the fit's summary card.
	ShareCard *module.ShareCard
}

// handlePublicFitPage renders one stable public fit page:
// server-rendered modules, EFT, share links and the rating
// widget. Anonymous readers see everything but the rate form.
func (app *page) handlePublicFitPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := &PageData{ShellData: app.deps.PublicShell(ctx)}
	userID := app.deps.UserID(ctx)

	fitID, err := strconv.ParseInt(chi.URLParam(r, "fitID"), 10, 64)
	if err != nil || fitID <= 0 {
		http.NotFound(w, r)
		return
	}
	row, err := app.queries.GetPublicFitting(ctx, fitID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		logging.Errorf("public fit %d: load: %v", fitID, err)
		data.Error = "Could not load that fit; check the server log."
		app.deps.Render(ctx, w, http.StatusOK, "fit_public.html", data)
		return
	}
	// Counted in memory; the worker writes views in batches. A
	// prefetch is not a view (core_prefetch.go).
	views := row.ViewCount + app.deps.FitViewsPending(ctx, fitID)
	var doc fitDoc
	if json.Unmarshal([]byte(row.ItemsJson), &doc) != nil {
		http.NotFound(w, r)
		return
	}
	ship := app.deps.TypeNameOrID(ctx, row.ShipTypeID)
	author := row.AuthorName
	// The page prices the fit now, the same way the fitting tool's
	// stats panel does: hull plus every line, one composition.
	if doc.ShipTypeID == 0 {
		doc.ShipTypeID = row.ShipTypeID
	}
	body := app.deps.PublicFitBody(ctx, fitID, row.UpdatedAt, row.ItemsJson, row.ShipTypeID)
	card := module.PublicFitCard{
		ID: row.ID, Name: row.Name, Ship: ship, ShipTypeID: row.ShipTypeID,
		Author: author, AuthorID: row.AuthorID, Mine: userID > 0 && row.UserID == userID,
		Views: views, Price: body.PriceRaw, PriceKnown: body.PriceKnown,
		Updated: row.UpdatedAt, FitURL: module.PublicFitsPath + "fit/" + module.IDString(row.ID) + "/",
		Tags: doc.Tags,
	}
	if body.PriceKnown {
		card.PriceLine = body.PriceTotal + " ISK"
		if body.PriceBuildPriced {
			card.PriceLine = body.PriceTotal + "* ISK"
		}
	}
	if row.RatingCount > 0 {
		card.Stars = float64(row.RatingSum) / float64(row.RatingCount)
		card.StarCount = row.RatingCount
	}
	view := &publicFitView{
		Card: card, Description: doc.Description,
		AvgStars: card.Stars, StarCount: card.StarCount,
		PageURL: app.deps.PublicPageURL(card.FitURL),
	}
	// The modules, simulation and EFT come from the stored page the
	// fitting side keeps; a view never runs the engine.
	view.Sections, view.Sim, view.EFT, view.Preparing = body.Sections, body.Sim, body.EFT, body.Preparing
	// Links out need an absolute address to point back at.
	if view.PageURL != "" {
		view.ShareCard = module.FitShareCard(card.FitURL, row.Name, ship)
		view.ShareCard.Link = view.PageURL
		view.ShareDiscord = row.Name + " (" + ship + "): " + view.PageURL
	}
	if userID > 0 {
		if mine, err := app.queries.GetFitRating(ctx, db.GetFitRatingParams{FitID: fitID, UserID: userID}); err == nil {
			view.MyStars = int64(mine.Stars)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("public fit %d: own rating: %v", fitID, err)
		}
	}
	blurb := ship
	if author != "" {
		blurb += " by " + author
	}
	if doc.Description != "" {
		blurb += " - " + doc.Description
	}
	data.HeadMeta = app.deps.HeadMeta(module.PageMeta{
		Title:         row.Name + " (" + ship + ")",
		Description:   blurb,
		CanonicalURL:  view.PageURL,
		InstallOrigin: true,
		ImagePath:     card.FitURL + "card.png",
	})
	data.PublicFit = view
	app.deps.Render(ctx, w, http.StatusOK, "fit_public.html", data)
}

// handleSharedFitPage renders one link-only anonymous fit
// from its share token: the same read-only public fit view a
// signed-in share gets, never listed in the browser. Viewing
// it refreshes the fit's last-viewed time for its expiry.
func (app *page) handleSharedFitPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := &PageData{ShellData: app.deps.PublicShell(ctx)}
	token := chi.URLParam(r, "token")
	row, err := app.queries.GetFittingByShareToken(ctx, token)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := app.queries.TouchFittingByToken(ctx, token); err != nil {
		logging.Errorf("shared fit: touch: %v", err)
	}
	var doc fitDoc
	if json.Unmarshal([]byte(row.ItemsJson), &doc) != nil {
		http.NotFound(w, r)
		return
	}
	ship := app.deps.TypeNameOrID(ctx, row.ShipTypeID)
	if doc.ShipTypeID == 0 {
		doc.ShipTypeID = row.ShipTypeID
	}
	body := app.deps.PublicFitBody(ctx, row.ID, row.UpdatedAt, row.ItemsJson, row.ShipTypeID)
	sharePath := "/fittings/share/" + token + "/"
	card := module.PublicFitCard{
		ID: row.ID, Name: row.Name, Ship: ship, ShipTypeID: row.ShipTypeID,
		Views: row.ViewCount, Price: body.PriceRaw, PriceKnown: body.PriceKnown,
		Updated: row.UpdatedAt, FitURL: sharePath, Tags: doc.Tags,
	}
	if body.PriceKnown {
		card.PriceLine = body.PriceTotal + " ISK"
		if body.PriceBuildPriced {
			card.PriceLine = body.PriceTotal + "* ISK"
		}
	}
	view := &publicFitView{
		Card: card, Description: doc.Description,
		PageURL: app.deps.PublicPageURL(card.FitURL),
		Shared:  true,
	}
	view.Sections, view.Sim, view.EFT, view.Preparing = body.Sections, body.Sim, body.EFT, body.Preparing
	if view.PageURL != "" {
		view.ShareCard = module.FitShareCard(card.FitURL, row.Name, ship)
		view.ShareCard.Link = view.PageURL
		view.ShareDiscord = row.Name + " (" + ship + "): " + view.PageURL
	}
	// The creator is whoever's browser holds the fitting
	// history cookie with this token: they alone see delete.
	if app.deps.UserID(ctx) == 0 {
		if c, err := r.Cookie("evesynapse-fits"); err == nil && strings.Contains(c.Value, token) {
			// The cookie is HMAC-signed by the fitting side;
			// presence of the token in a cookie the server
			// issued is checked properly there on delete.
			// Here it only gates showing the control, and the
			// delete itself re-verifies the signature.
			view.CanDelete = true
			view.DeleteURL = "/fittings/share/" + token + "/delete"
		}
	}
	data.HeadMeta = app.deps.HeadMeta(module.PageMeta{
		Title:       row.Name + " (" + ship + ")",
		Description: ship + " fitting shared by link.",
		ImagePath:   sharePath + "card.png",
	})
	data.PublicFit = view
	app.deps.Render(ctx, w, http.StatusOK, "fit_public.html", data)
}

// handlePublicFitRate records one account's rating of a public
// fit (POST, login required): re-rating updates the same row,
// and the fit's aggregates are recounted in the same transaction.
func (app *page) handlePublicFitRate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.deps.UserID(ctx)
	fitID, err := strconv.ParseInt(chi.URLParam(r, "fitID"), 10, 64)
	if err != nil || fitID <= 0 {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "That rating couldn't be read.", http.StatusBadRequest)
		return
	}
	stars, err := strconv.Atoi(strings.TrimSpace(r.Form.Get("stars")))
	if err != nil || stars < 1 || stars > 5 {
		http.Error(w, "Rate 1 to 5 stars.", http.StatusBadRequest)
		return
	}
	tx, err := app.deps.PGPool().Begin(ctx)
	if err != nil {
		logging.Errorf("public fit %d: rate tx: %v", fitID, err)
		http.Error(w, "That rating couldn't be saved.", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(ctx)
	qtx := app.queries.WithTx(tx)
	// The fit row is locked first, so ratings of one fit never
	// interleave, and the aggregates are then recounted from the
	// rating rows rather than moved by a delta. However often one
	// rating is posted, the fit counts it once.
	if _, err := qtx.LockPublicFitForRating(ctx, fitID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		logging.Errorf("public fit %d: rate lookup: %v", fitID, err)
		http.Error(w, "That rating couldn't be saved.", http.StatusInternalServerError)
		return
	}
	if err := qtx.UpsertFitRating(ctx, db.UpsertFitRatingParams{FitID: fitID, UserID: userID, Stars: int16(stars)}); err != nil {
		logging.Errorf("public fit %d: rate upsert: %v", fitID, err)
		http.Error(w, "That rating couldn't be saved.", http.StatusInternalServerError)
		return
	}
	if err := qtx.RecountFitRatings(ctx, fitID); err != nil {
		logging.Errorf("public fit %d: rate aggregate: %v", fitID, err)
		http.Error(w, "That rating couldn't be saved.", http.StatusInternalServerError)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		logging.Errorf("public fit %d: rate commit: %v", fitID, err)
		http.Error(w, "That rating couldn't be saved.", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, module.PublicFitsPath+"fit/"+module.IDString(fitID)+"/", http.StatusSeeOther)
}

// fitDoc is the part of a stored fit document this module reads: the
// description and tags a page shows. The fit itself is the fitting
// side's business.
type fitDoc struct {
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	ShipTypeID  int64    `json:"shipTypeId"`
}
