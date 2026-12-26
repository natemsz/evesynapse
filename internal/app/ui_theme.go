package app

import (
	"context"
	"errors"
	"net/http"
	"time"

	json "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

// themeConfigID is the widget_configs id the account theme lives
// under, the same per-account blob store the notification settings
// use (notify.go's notifyConfigID).
const themeConfigID = "theme"

// themePrefs is an account's theme (Settings, Interface tab): the
// colour scheme (empty is the default ember look), the scheme's
// tier, and the backdrop strength the default look was left at
// (empty is full). The backdrop rides along under a scheme, unused,
// so returning to the default brings back the strength it had,
// exactly as the picker's localStorage copy has always behaved.
type themePrefs struct {
	Scheme   string `json:"scheme,omitempty"`
	Tier     string `json:"tier,omitempty"`
	Backdrop string `json:"backdrop,omitempty"`
	// Vision is the colour-blind mode: "" (off), "redgreen"
	// (protanopia and deuteranopia) or "blueyellow" (tritanopia).
	// It retunes the status colours of whichever scheme is on
	// (bg.css), so it is independent of the scheme and the tier.
	Vision string `json:"vision,omitempty"`
	// StarsOnly swaps every interior page backdrop to a pure black
	// tiled starfield regardless of the active scheme or tier.
	StarsOnly bool `json:"starsOnly,omitempty"`
}

// themeSchemes are the scheme names the picker can produce; they
// are the values boot.js accepts for the evesynapse-scheme key.
var themeSchemes = map[string]bool{
	"jove": true, "caldari": true, "gallente": true,
	"amarr": true, "triglavian": true, "edencom": true, "soe": true,
	"minmatar": true, "minmatar-v3": true,
}

func validThemeScheme(s string) bool { return s == "" || themeSchemes[s] }

func validThemeTier(s string) bool { return s == "full" || s == "muted" || s == "minimalistic" }

// schemeTierFullOK is whether a scheme can use the full tier: every
// scheme can when the asset CDN is set, and none can without it.
func schemeTierFullOK(scheme string) bool {
	return fullWallpapers() && validThemeScheme(scheme)
}

// validThemeVision is whether s is a colour-blind mode the picker
// can produce; "" is off.
func validThemeVision(s string) bool {
	return s == "" || s == "redgreen" || s == "blueyellow"
}

func validThemeBackdrop(s string) bool {
	return s == "" || s == "muted" || s == "glow" || s == "full"
}

func isMinimalisticTheme(prefs themePrefs) bool {
	return (prefs.Scheme == "" && prefs.Backdrop == "glow") ||
		(prefs.Scheme != "" && prefs.Tier == "minimalistic")
}

// signupThemePrefs turns the sign-up theme step's two answers (a
// scheme, "" for the default look, and a type: full, muted or
// minimalistic) into the stored account theme. The default look's
// types are its backdrop strengths, the Settings mapping. Without the
// asset CDN, full applies at muted, the same degrade parseThemePrefs
// applies to a tier it cannot honour.
// ok is false when either answer is one the step cannot produce.
func signupThemePrefs(scheme, tierType string) (themePrefs, bool) {
	if !validThemeScheme(scheme) {
		return themePrefs{}, false
	}
	switch tierType {
	case "full", "muted", "minimalistic":
	default:
		return themePrefs{}, false
	}
	if tierType == "full" && !fullWallpapers() {
		tierType = "muted"
	}
	if scheme == "" {
		switch tierType {
		case "full":
			return themePrefs{Backdrop: "full"}, true
		case "minimalistic":
			return themePrefs{Backdrop: "glow"}, true
		default:
			return themePrefs{Backdrop: "muted"}, true
		}
	}
	return themePrefs{Scheme: scheme, Tier: tierType}, true
}

// parseThemePrefs decodes a stored theme, dropping any value the
// picker cannot produce, so a stale or hand-edited blob degrades
// to the default instead of painting something unknown.
func parseThemePrefs(blob string) themePrefs {
	var prefs themePrefs
	if err := json.Unmarshal([]byte(blob), &prefs); err != nil {
		return themePrefs{}
	}
	if !validThemeScheme(prefs.Scheme) {
		prefs.Scheme = ""
	}
	if prefs.Scheme == "" {
		prefs.Tier = ""
	} else if prefs.Tier == "full" {
		if !schemeTierFullOK(prefs.Scheme) {
			prefs.Tier = "muted"
		}
	} else if !validThemeTier(prefs.Tier) {
		prefs.Tier = "muted"
	}
	if !validThemeBackdrop(prefs.Backdrop) {
		prefs.Backdrop = ""
	}
	if prefs.Backdrop == "full" && !fullWallpapers() {
		prefs.Backdrop = "muted"
	}
	if !validThemeVision(prefs.Vision) {
		prefs.Vision = ""
	}
	if isMinimalisticTheme(prefs) {
		prefs.StarsOnly = false
	}
	return prefs
}

// themePrefsFor reads an account's stored theme; stored is false
// when the account has never saved one, in which case a local
// choice in the browser is adopted on the first signed-in load
// (app.js's account theme sync) instead of being overridden.
func (app *Application) themePrefsFor(ctx context.Context, userID int64) (prefs themePrefs, stored bool) {
	blob, err := app.queries.GetWidgetConfig(ctx, db.GetWidgetConfigParams{UserID: userID, WidgetID: themeConfigID})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("theme: settings for user %d: %v", userID, err)
		}
		return themePrefs{}, false
	}
	return parseThemePrefs(blob), true
}

// storeThemePrefs saves an account's theme.
func (app *Application) storeThemePrefs(ctx context.Context, userID int64, prefs themePrefs) error {
	blob, err := json.Marshal(prefs)
	if err != nil {
		return err
	}
	return app.queries.UpsertWidgetConfig(ctx, db.UpsertWidgetConfigParams{
		UserID: userID, WidgetID: themeConfigID, Config: string(blob), UpdatedAt: time.Now().UTC(),
	})
}

// handleSettingsThemeSave stores the account theme (POST
// /settings/theme). The Interface picker posts the whole state on
// every pick, and the browser's first signed-in load posts the
// same shape to adopt a choice made while signed out. Like the
// home layout handler, XHR callers get a bare 200 and a plain form
// post bounces back to the Interface tab.
func (app *Application) handleSettingsThemeSave(w http.ResponseWriter, r *http.Request) {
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
	prefs := themePrefs{
		Scheme:    r.FormValue("scheme"),
		Tier:      r.FormValue("tier"),
		Backdrop:  r.FormValue("backdrop"),
		Vision:    r.FormValue("vision"),
		StarsOnly: r.FormValue("starsOnly") == "1",
	}
	// A post without the vision or starsOnly field (a page script
	// cached from before those toggles existed) keeps the stored value.
	_, visionSent := r.Form["vision"]
	_, starsSent := r.Form["starsOnly"]
	if !visionSent || !starsSent {
		stored, _ := app.themePrefsFor(ctx, userID)
		if !visionSent {
			prefs.Vision = stored.Vision
		}
		if !starsSent {
			prefs.StarsOnly = stored.StarsOnly
		}
	}
	if starsSent {
		if sv := r.FormValue("starsOnly"); sv != "" && sv != "0" && sv != "1" {
			http.Error(w, "unknown theme", http.StatusBadRequest)
			return
		}
	}
	if !fullWallpapers() {
		if prefs.Backdrop == "full" {
			prefs.Backdrop = "muted"
		}
		if prefs.Tier == "full" {
			prefs.Tier = "muted"
		}
	}
	if !validThemeScheme(prefs.Scheme) || !validThemeBackdrop(prefs.Backdrop) || !validThemeVision(prefs.Vision) ||
		(prefs.Scheme != "" && !validThemeTier(prefs.Tier)) {
		http.Error(w, "unknown theme", http.StatusBadRequest)
		return
	}
	if prefs.Scheme == "" {
		prefs.Tier = ""
	}
	if isMinimalisticTheme(prefs) {
		prefs.StarsOnly = false
	}
	if err := app.storeThemePrefs(ctx, userID, prefs); err != nil {
		logging.Errorf("theme: save for user %d: %v", userID, err)
		http.Error(w, "save failed", http.StatusInternalServerError)
		return
	}
	if module.FromScript(r) {
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, "/settings#interface", http.StatusSeeOther)
}
