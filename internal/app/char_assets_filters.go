package app

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"evesynapse/internal/app/module"
)

// The Assets page's saved filters: a user's own named views, each a search
// text plus a hangar tab plus a character scope. The chip row holds only what
// the user saved (saved_list.go).

const assetsFiltersConfigID = "assets_filters"

type assetSavedFilter struct {
	Name  string `json:"name"`
	Query string `json:"q,omitempty"`
	Tab   string `json:"tab,omitempty"`
	Scope int64  `json:"scope,omitempty"` // legacy: one character, 0 = all
	// Scopes is the character set the scope selector picks; it
	// supersedes Scope when present. Filters saved before the
	// selector carried only Scope.
	Scopes []int64 `json:"scopes,omitempty"`
}

// scopeSet is the filter's character scope as a set: the saved
// set when there is one, else the legacy single character, else
// nothing (all characters).
func (f assetSavedFilter) scopeSet() []int64 {
	if len(f.Scopes) > 0 {
		return f.Scopes
	}
	if f.Scope > 0 {
		return []int64{f.Scope}
	}
	return nil
}

func (f assetSavedFilter) savedName() string { return f.Name }

// href is the page URL this filter applies.
func (f assetSavedFilter) href() string {
	set := f.scopeSet()
	st := assetPageState{assetFrame: pilotAssetFrame, tab: "all", sort: "value", scopeAll: len(set) == 0, scopeIDs: set, query: f.Query}
	if f.Tab != "" {
		st.tab = f.Tab
	}
	return st.href(nil)
}

// assetFiltersFor is the account's saved filters.
func (app *Application) assetFiltersFor(ctx context.Context, userID int64) []assetSavedFilter {
	filters := savedList[assetSavedFilter](ctx, app, userID, assetsFiltersConfigID)
	for i := range filters {
		if !validAssetTab(pilotAssetTabs, filters[i].Tab) {
			filters[i].Tab = "all"
		}
	}
	return filters
}

// validFilterScope keeps a posted scope honest: all characters,
// or the subset of the posted character IDs the account owns,
// in account order.
func validFilterScope(ctx context.Context, app *Application, userID int64, raw string) []int64 {
	if raw == "" || raw == "all" {
		return nil
	}
	characters, err := app.queries.ListCharactersByUser(ctx, userID)
	if err != nil {
		return nil
	}
	picked := make(map[int64]bool)
	for part := range strings.SplitSeq(raw, ",") {
		if id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64); err == nil {
			picked[id] = true
		}
	}
	var out []int64
	for _, ch := range characters {
		if picked[ch.CharacterID] {
			out = append(out, ch.CharacterID)
		}
	}
	if len(out) == len(characters) {
		return nil
	}
	return out
}

// postedAssetFilter is what a form of the chip row says: a filter's name, and
// the view the page was on.
func (app *Application) postedAssetFilter(r *http.Request) assetSavedFilter {
	ctx := r.Context()
	f := assetSavedFilter{
		Name:   savedName(r.FormValue("name")),
		Query:  module.ClipRunes(strings.TrimSpace(r.FormValue("q")), 100),
		Tab:    r.FormValue("tab"),
		Scopes: validFilterScope(ctx, app, app.userID(ctx), r.FormValue("scope")),
	}
	if !validAssetTab(pilotAssetTabs, f.Tab) {
		f.Tab = "all"
	}
	return f
}

// handleAssetsFilterSave stores the view shown under the posted name, in
// place of the filter of that name.
func (app *Application) handleAssetsFilterSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	f := app.postedAssetFilter(r)
	if userID := app.userID(ctx); userID != 0 && f.Name != "" {
		saveNamed(ctx, app, userID, assetsFiltersConfigID, f)
	}
	http.Redirect(w, r, f.href(), http.StatusSeeOther)
}

// handleAssetsFilterDelete removes the filter of the posted name.
func (app *Application) handleAssetsFilterDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	f := app.postedAssetFilter(r)
	if userID := app.userID(ctx); userID != 0 {
		dropNamed[assetSavedFilter](ctx, app, userID, assetsFiltersConfigID, f.Name)
	}
	http.Redirect(w, r, f.href(), http.StatusSeeOther)
}
