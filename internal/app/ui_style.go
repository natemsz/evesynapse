package app

import (
	"context"
	"errors"
	json "github.com/goccy/go-json"
	"net/http"
	"net/url"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// The new style: an optional second look for the site, off until an
// account turns it on (Settings, Interface tab). It is two things and
// nothing else: one more stylesheet (static/next.css), linked only for
// readers who have it on, and a second template for the pages in
// styledPages. A page without a second template keeps its own and takes
// the new colors. Everyone else gets the page they always had, byte for
// byte, apart from the one-time offer below.
// ---------------------------------------------------------------------------

// styleConfigID is the widget_configs id the choice lives under, beside
// the account theme's. fillShell already reads every row of the account
// in one query, so the choice costs a page load nothing.
const styleConfigID = "style"

// stylePrefs is an account's choice of style.
type stylePrefs struct {
	New bool `json:"new,omitempty"`
	// Offered: the card that offers the new style has been shown.
	// Shown is seen, whatever the reader did with it.
	Offered bool `json:"offered,omitempty"`
}

// A demo visitor's choice and offer live in their own session, since
// the demo account is shared.
const (
	sessionStyleNew     = "style_new"
	sessionStyleOffered = "style_offered"
)

// styledPages are the pages with a template of their own in the new
// style, by the name they render under. The template defines the same
// blocks (title, pagetitle, pagetabs, content) and reads the same data.
var styledPages = map[string]string{
	"contract_search.html": "next/contract_search.html",
	"orders.html":          "next/orders.html",
	"industry_jobs.html":   "next/industry_jobs.html",
	"intel_fw.html":        "next/intel_fw.html",
	"corporations.html":    "next/corporations.html",
}

func parseStylePrefs(blob string) stylePrefs {
	var prefs stylePrefs
	if err := json.Unmarshal([]byte(blob), &prefs); err != nil {
		return stylePrefs{}
	}
	return prefs
}

// stylePrefsFor reads one account's choice.
func (app *Application) stylePrefsFor(ctx context.Context, userID int64) stylePrefs {
	blob, err := app.queries.GetWidgetConfig(ctx, db.GetWidgetConfigParams{UserID: userID, WidgetID: styleConfigID})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("style: settings for user %d: %v", userID, err)
		}
		return stylePrefs{}
	}
	return parseStylePrefs(blob)
}

func (app *Application) storeStylePrefs(ctx context.Context, userID int64, prefs stylePrefs) error {
	blob, err := json.Marshal(prefs)
	if err != nil {
		return err
	}
	return app.queries.UpsertWidgetConfig(ctx, db.UpsertWidgetConfigParams{
		UserID: userID, WidgetID: styleConfigID, Config: string(blob), UpdatedAt: time.Now().UTC(),
	})
}

// styleNew says whether the reader has the new style on, for a handler
// that loads more for it. It reads the account's row once.
func (app *Application) styleNew(ctx context.Context) bool {
	userID := app.userID(ctx)
	if userID == 0 {
		return false
	}
	if app.sessionIsDemo(ctx) {
		return app.sessions.GetBool(ctx, sessionStyleNew)
	}
	return app.stylePrefsFor(ctx, userID).New
}

// applyStyle puts the choice on the shell, and offers the new style once
// per account: on the first page that has a new version, on a view where
// no other first-run card shows.
func (app *Application) applyStyle(ctx context.Context, shell *module.ShellData, page string, configs map[string]string) {
	userID := app.userID(ctx)
	if !shell.LoggedIn || userID == 0 {
		return
	}
	var prefs stylePrefs
	demo := app.sessionIsDemo(ctx)
	if demo {
		prefs.New = app.sessions.GetBool(ctx, sessionStyleNew)
		prefs.Offered = app.sessions.GetBool(ctx, sessionStyleOffered)
	} else if configs == nil {
		// The account's rows could not be read: no choice to apply,
		// and no way to know whether the offer was shown.
		return
	} else if blob, ok := configs[styleConfigID]; ok {
		prefs = parseStylePrefs(blob)
	}
	shell.StyleNew = prefs.New
	if prefs.New || prefs.Offered || styledPages[page] == "" {
		return
	}
	if p, ok := shell.NotifyPrompt.(*notifyPromptView); ok && p != nil && p.AutoOpen {
		return
	}
	shell.StyleOffer = true
	if isPrefetch(ctx) {
		return // not seen yet; opening the page counts it (core_prefetch.go)
	}
	if demo {
		app.sessions.Put(ctx, sessionStyleOffered, true)
		return
	}
	prefs.Offered = true
	if err := app.storeStylePrefs(ctx, userID, prefs); err != nil {
		// An offer that cannot be remembered would come back on every
		// page, so it is not made.
		logging.Errorf("style: mark offer for user %d: %v", userID, err)
		shell.StyleOffer = false
	}
}

// styledTemplate is the template file page renders from.
func styledTemplate(page string, styleNew bool) string {
	if styleNew {
		if file, ok := styledPages[page]; ok {
			return file
		}
	}
	return page
}

// handleSettingsStyleSave stores the choice (POST /settings/style): field
// style, "new" for the new style, empty for the standard one. It answers
// with a redirect to the page the form was on, because the whole page is
// drawn again in the other style.
func (app *Application) handleSettingsStyleSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.userID(ctx)
	if userID == 0 {
		http.Error(w, "not signed in", http.StatusUnauthorized)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	style := r.FormValue("style")
	if style != "" && style != "new" {
		http.Error(w, "unknown style", http.StatusBadRequest)
		return
	}
	if app.sessionIsDemo(ctx) {
		app.sessions.Put(ctx, sessionStyleNew, style == "new")
		app.sessions.Put(ctx, sessionStyleOffered, true)
	} else if err := app.storeStylePrefs(ctx, userID, stylePrefs{New: style == "new", Offered: true}); err != nil {
		logging.Errorf("style: save for user %d: %v", userID, err)
		http.Error(w, "save failed", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, styleReturnPath(r), http.StatusSeeOther)
}

// styleReturnPath is the page the style form was posted from, when it is
// one of ours, else the Interface tab.
func styleReturnPath(r *http.Request) string {
	const fallback = "/settings#interface"
	u, err := url.Parse(r.Header.Get("Referer"))
	if err != nil || u.Host != r.Host || u.Path == "/settings" || !safeLocalNext(u.Path) {
		return fallback
	}
	if u.RawQuery != "" {
		return u.Path + "?" + u.RawQuery
	}
	return u.Path
}
