package fitting

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/fitview"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// Fittings page: saved ship fittings for one character, items
// grouped by slot category. Data comes from the fittings snapshot;
// every name resolves from the local caches only.
// ---------------------------------------------------------------------------

// fittingsView is the My Loadouts page: the user's EveSynapse fits and
// the active character's EVE fits in one browser. Loaded and Warming
// describe the EVE snapshot only.
type fittingsView struct {
	CharacterID   int64
	CharacterName string
	Loaded        bool
	Warming       bool
	CountAll      int
	Browser       *module.FitBrowserView
}

// handleFittings renders the fit simulator page: one of the
// signed-in user's characters (switchable via ?character=), or
// the anonymous All-V view without a session. The saved-fits
// list lives on its own page (/fittings/saved/).
func (app *tool) handleFittings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := &PageData{ShellData: app.deps.PublicShell(ctx)}
	data.HeadMeta = app.deps.HeadMeta(module.PageMeta{Title: "Loadout Workbench", Description: "Fit EVE Online ships and structures in the browser workbench: simulated stats, saved fittings and a priced shopping list for the whole fit.", CanonicalPath: "/fittings/"})

	characters, active, links, err := app.deps.PickCharacter(ctx, r, "/fittings/")
	if err != nil {
		logging.Errorf("fittings: list characters: %v", err)
		data.Error = "Could not load fitting data; check the server log."
		app.deps.Render(ctx, w, http.StatusOK, "fittings.html", data)
		return
	}
	if links == nil {
		app.attachFitEditor(ctx, r, data, nil, db.Character{}, nil)
		if data.FitEditor != nil {
			data.FitEditor.Anonymous = app.deps.UserID(ctx) == 0
			if data.FitEditor.Anonymous {
				data.FitEditor.AnonFits = app.anonFitHistory(ctx, r)
			}
		}
		app.deps.Render(ctx, w, http.StatusOK, "fittings.html", data)
		return
	}
	// The simulator resolves the ?esi= "View stats" deep link
	// against the character's EVE fittings; a missing snapshot
	// just means the link won't resolve.
	var fittings esi.Fittings
	if err := app.deps.StoredSnapshot(ctx, active, esi.SnapFittings, &fittings); err != nil {
		logging.Errorf("fittings: load for character %d: %v", active.CharacterID, err)
	}
	app.attachFitEditor(ctx, r, data, characters, active, fittings)
	app.deps.Render(ctx, w, http.StatusOK, "fittings.html", data)
}

// handleFittingsSaved renders the "My Loadouts" page: the user's
// EveSynapse fits, newest first, and the active character's EVE
// fittings after them. The autosave draft is workbench scratch and stays
// off the page. Data comes from stored rows and the fittings snapshot;
// every name resolves from the local caches only.
func (app *tool) handleFittingsSaved(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := &PageData{ShellData: app.deps.PageShell(ctx)}
	view := &fittingsView{}
	data.Fittings = view

	var cards []module.FitCard
	if userID := app.deps.UserID(ctx); userID > 0 {
		rows, err := app.queries.ListLocalFittings(ctx, userID)
		if err != nil {
			logging.Errorf("fittings: list local for user %d: %v", userID, err)
		}
		for _, row := range rows {
			if !row.IsDraft {
				cards = append(cards, savedFitCard(row))
			}
		}
	}

	// The active character's EVE fittings.
	inGame := map[int64]esi.Fitting{}
	_, active, links, err := app.deps.PickCharacter(ctx, r, "/fittings/saved/")
	if err != nil {
		logging.Errorf("fittings: list characters: %v", err)
		data.Error = "Could not load fitting data; check the server log."
	} else if links != nil {
		view.CharacterID = active.CharacterID
		view.CharacterName = active.Name

		var fittings esi.Fittings
		if err := app.deps.StoredSnapshot(ctx, active, esi.SnapFittings, &fittings); err != nil {
			logging.Errorf("fittings: load for character %d: %v", active.CharacterID, err)
			// No snapshot row at all = cold start: the worker is still
			// importing this character, which the Sync page shows live.
			if _, serr := app.queries.GetSnapshot(ctx, db.GetSnapshotParams{CharacterID: active.CharacterID, Kind: esi.SnapFittings}); errors.Is(serr, pgx.ErrNoRows) {
				view.Warming = true
			}
		} else {
			view.Loaded = true
			for _, f := range fittings {
				inGame[f.FittingID] = f
				cards = append(cards, inGameFitCard(f, active.CharacterID))
			}
		}
	}
	view.CountAll = len(cards)
	browser := savedFitBrowser(r.URL.Query(), view.CharacterID, app.deps.FleetRoles())
	app.nameFitCards(ctx, cards, browser.Q != "" || browser.Include != "" || browser.Exclude != "", inGame)
	view.Browser = browser.Run(cards)
	view.Browser.Placeholder, view.Browser.NewURL = "Fit, ship, module or tag…", "/fittings/"
	view.Browser.Where = "saved in EveSynapse"
	if view.CharacterName != "" {
		view.Browser.Where += " and in " + view.CharacterName + "'s EVE account"
	}
	view.Browser.NoMatch = savedNoMatch(browser.Value("source"), view)
	app.readInGame(ctx, view.Browser.Cards, inGame)
	module.ListFitContents(ctx, app.deps.FitBuilder(), view.Browser.Cards)
	for i := range view.Browser.Cards {
		c := &view.Browser.Cards[i]
		if c.Delete != nil {
			c.Delete.Next = view.Browser.Self
		}
		c.Pick = "local:" + module.IDString(c.ID)
		if c.Saved == module.FitSavedEVE {
			c.Pick = "eve:" + module.IDString(view.CharacterID) + ":" + module.IDString(c.ID)
		}
		if view.CharacterID > 0 {
			which := "local"
			if c.Saved == module.FitSavedEVE {
				which = "fitting"
			}
			c.PlanURL = "/skills/plans/fit?character=" + module.IDString(view.CharacterID) + "&" + which + "=" + module.IDString(c.ID)
		}
	}
	userID := app.deps.UserID(ctx)
	kept := app.deps.DoctrinesKept(ctx, userID, app.deps.DoctrineOwners(ctx, userID))
	view.Browser.AddWindow = module.OfferDoctrines(view.Browser.Cards, kept, app.deps.FleetRoles(), view.Browser.Self, r.URL.Query().Get("add"))
	app.deps.Render(ctx, w, http.StatusOK, "fittings_saved.html", data)
}

// Where My Loadouts can narrow to, as its address names them.
const (
	savedPublic = "public"
	savedHere   = "evesynapse"
	savedInGame = "eve"
)

// savedFitBrowser is the My Loadouts browser as an address filters it.
func savedFitBrowser(query url.Values, characterID int64, roles []string) *module.FitBrowser {
	source := query.Get("source")
	switch source {
	case savedPublic, savedHere, savedInGame:
	default:
		source = ""
	}
	labels := map[string]string{savedHere: module.FitSavedHere, savedPublic: module.FitSavedPublic, savedInGame: module.FitSavedEVE}
	page, _ := strconv.Atoi(query.Get("page"))
	b := &module.FitBrowser{
		Path: "/fittings/saved/", Q: strings.TrimSpace(query.Get("q")), Sort: query.Get("sort"), Page: page,
		Include: strings.TrimSpace(query.Get("include")), Exclude: strings.TrimSpace(query.Get("exclude")),
		Sorts: []module.FitSort{
			{Key: "new", Label: "Newest"},
			module.SortFitName, module.SortFitName.Reversed("namedesc", "Name Z-A"),
			module.SortFitShip, module.SortFitShip.Reversed("shipdesc", "Ship Z-A"),
		},
		Filters: []module.FitFilter{
			{Key: "source", Title: "Saved in", Any: "All", Picked: module.Picks(source), Always: []string{savedHere, savedPublic, savedInGame},
				Label: func(v string) string { return labels[v] },
				Of: func(c *module.FitCard) []string {
					switch c.Saved {
					case module.FitSavedEVE:
						return []string{savedInGame}
					case module.FitSavedPublic:
						return []string{savedHere, savedPublic}
					}
					return []string{savedHere}
				}},
			module.FilterFitKind(query.Get("kind")),
			module.FilterFitRole(query["role"], roles),
			module.FilterFitHull(query["hull"]),
			module.FilterFitTag(query["tag"], roles),
		},
	}
	if characterID > 0 {
		b.Fixed = url.Values{"character": {module.IDString(characterID)}}
	}
	return b
}

// savedNoMatch is what My Loadouts says when a place it narrows to
// holds no fits at all, "" when some other filter hides them.
func savedNoMatch(source string, view *fittingsView) string {
	b := view.Browser
	if b.Q != "" || len(b.Active) != 1 {
		return ""
	}
	switch source {
	case savedPublic:
		return "No public fits yet. Open one of your EveSynapse fits in the fitting tool and turn on Make public to list it in the public browser."
	case savedHere:
		return "No EveSynapse fits yet. Build one in the fitting tool and save it."
	case savedInGame:
		if view.Warming {
			return "Still syncing."
		}
		return "No saved fittings for this character in EVE."
	}
	return ""
}

// savedFitCard is one of the user's EveSynapse fits as a card.
func savedFitCard(row db.ListLocalFittingsRow) module.FitCard {
	id := module.IDString(row.ID)
	open := "/fittings/?local=" + id
	card := module.FitCard{
		ID: row.ID, Name: row.Name, URL: open, OpenURL: open, ShipTypeID: row.ShipTypeID, Updated: row.UpdatedAt,
		Saved: module.FitSavedHere, ShopURL: "/fittings/shopping/" + id + "/",
		Doc:    module.ReadFitDoc(row.ItemsJson, row.Name),
		Delete: &module.FitDelete{ID: row.ID, Public: row.IsPublic},
	}
	if row.IsPublic {
		card.Saved, card.PageURL = module.FitSavedPublic, module.PublicFitsPath+"fit/"+id+"/"
	}
	if card.Doc != nil {
		card.Tags = card.Doc.Tags
	}
	return card
}

// inGameFitCard is one of a character's EVE fittings as a card.
func inGameFitCard(f esi.Fitting, characterID int64) module.FitCard {
	open := "/fittings/?character=" + module.IDString(characterID) + "&esi=" + module.IDString(f.FittingID)
	return module.FitCard{ID: f.FittingID, Name: f.Name, URL: open, OpenURL: open, ShipTypeID: f.ShipTypeID, Saved: module.FitSavedEVE}
}

// nameFitCards names each card's ship and class, and its modules too
// when a filter reads them, in one lookup.
func (app *tool) nameFitCards(ctx context.Context, cards []module.FitCard, modules bool, inGame map[int64]esi.Fitting) {
	held := make([][]int64, len(cards))
	var typeIDs []int64
	for i, c := range cards {
		typeIDs = append(typeIDs, c.ShipTypeID)
		if !modules {
			continue
		}
		if c.Saved == module.FitSavedEVE {
			for _, it := range inGame[c.ID].Items {
				held[i] = append(held[i], it.TypeID)
			}
		} else if c.Doc != nil {
			held[i] = fitview.FitDocTypeIDs(c.Doc)[1:] // the ship leads
		}
		typeIDs = append(typeIDs, held[i]...)
	}
	names := app.deps.CachedTypeNames(ctx, typeIDs)
	for i := range cards {
		c := &cards[i]
		if c.Ship = names[c.ShipTypeID]; c.Ship == "" {
			c.Ship = "Type #" + module.IDString(c.ShipTypeID)
		}
		var words []string
		for _, id := range held[i] {
			words = append(words, names[id])
		}
		c.Modules = strings.ToLower(strings.Join(words, "\n"))
	}
	module.NameFitHulls(ctx, app.queries, cards)
}

// readInGame gives the EVE fittings among some cards their documents.
func (app *tool) readInGame(ctx context.Context, cards []module.FitCard, inGame map[int64]esi.Fitting) {
	var typeIDs []int64
	for _, c := range cards {
		if c.Saved == module.FitSavedEVE {
			for _, it := range inGame[c.ID].Items {
				typeIDs = append(typeIDs, it.TypeID)
			}
		}
	}
	if len(typeIDs) == 0 {
		return
	}
	families := app.deps.FitBuilder().SlotFamilies(ctx, typeIDs)
	for i := range cards {
		if cards[i].Saved == module.FitSavedEVE {
			cards[i].Doc = fitview.ESIFitDoc(inGame[cards[i].ID], families)
		}
	}
}
