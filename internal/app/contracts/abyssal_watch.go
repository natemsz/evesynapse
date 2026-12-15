package contracts

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/itemsheet"
	"evesynapse/internal/logging"
)

const defaultAbyssalWatchTolPct = 10

// abyssalRollBandsJSON builds the JSONB roll-band map for an item's
// stored percentiles within +/- tolPct percentage points. When tolPct
// is 0 (exact item only) or the item carries no percentiles, it
// returns the empty JSON object.
func abyssalRollBandsJSON(percentiles []byte, tolPct float64) []byte {
	if tolPct <= 0 {
		return []byte("{}")
	}
	pcts := itemsheet.ParsePercentiles(percentiles)
	if len(pcts) == 0 {
		return []byte("{}")
	}
	tol := tolPct / 100
	bands := make(map[string][2]float64, len(pcts))
	for id, p := range pcts {
		lo := math.Max(0, p-tol)
		hi := math.Min(1, p+tol)
		bands[strconv.FormatInt(id, 10)] = [2]float64{
			math.Round(lo*1000) / 1000,
			math.Round(hi*1000) / 1000,
		}
	}
	raw, err := json.Marshal(bands)
	if err != nil {
		return []byte("{}")
	}
	return raw
}

// AbyssalWatchSearchHref builds a contract search URL carrying a
// saved watch's module type, family, and roll bands.
func AbyssalWatchSearchHref(typeID int64, family string, rollBands []byte) string {
	q := url.Values{}
	if typeID > 0 {
		q.Set("item_type", strconv.FormatInt(typeID, 10))
	}
	if family != "" {
		q.Set("family", family)
	}
	if len(rollBands) > 0 {
		var bands map[string][2]float64
		if err := json.Unmarshal(rollBands, &bands); err == nil && len(bands) > 0 {
			keys := make([]string, 0, len(bands))
			for k := range bands {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				b := bands[k]
				lo := int(math.Round(b[0] * 100))
				hi := int(math.Round(b[1] * 100))
				if lo > 0 {
					q.Set("rollmin_"+k, strconv.Itoa(lo))
				}
				if hi < 100 {
					q.Set("rollmax_"+k, strconv.Itoa(hi))
				}
			}
		}
	}
	return "/contracts/search/?" + q.Encode()
}

func parseWatchTolerance(raw string) float64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultAbyssalWatchTolPct
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return defaultAbyssalWatchTolPct
	}
	switch v {
	case 0, 5, 10, 15, 20:
		return float64(v)
	default:
		if v < 0 {
			return 0
		}
		if v > 25 {
			return 25
		}
		return float64(v)
	}
}

func safeLocalRedirect(next, fallback string) string {
	next = strings.TrimSpace(next)
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") {
		return fallback
	}
	return next
}

func (app *mod) handleAbyssalWatchToggle(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.deps.UserID(ctx)
	itemID, err := strconv.ParseInt(chi.URLParam(r, "itemID"), 10, 64)
	if userID <= 0 || err != nil || itemID <= 0 {
		http.Redirect(w, r, "/contracts/search/", http.StatusSeeOther)
		return
	}
	_ = r.ParseForm()
	dest := safeLocalRedirect(r.FormValue("next"), fmt.Sprintf("/items/abyssal/%d/", itemID))
	if r.FormValue("action") == "remove" {
		if err := app.queries.DeleteAbyssalWatchByUserItem(ctx, db.DeleteAbyssalWatchByUserItemParams{
			UserID: userID, ItemID: itemID,
		}); err != nil {
			logging.Errorf("abyssal watch delete user %d item %d: %v", userID, itemID, err)
		}
		http.Redirect(w, r, dest, http.StatusSeeOther)
		return
	}
	ab, err := app.queries.GetAbyssalItem(ctx, itemID)
	if err != nil {
		http.Redirect(w, r, dest, http.StatusSeeOther)
		return
	}
	tol := parseWatchTolerance(r.FormValue("tolerance"))
	name := app.deps.TypeNameOrID(ctx, ab.TypeID)
	label := name
	if ab.Score.Valid {
		label = fmt.Sprintf("%s (Roll %s)", name, itemsheet.ScoreText(ab.Score.Float64))
	}
	bands := abyssalRollBandsJSON(ab.Percentiles, tol)
	if _, err := app.queries.UpsertAbyssalWatchForItem(ctx, db.UpsertAbyssalWatchForItemParams{
		UserID:       userID,
		ItemID:       itemID,
		TypeID:       ab.TypeID,
		Family:       ab.Family,
		Label:        label,
		RollBands:    bands,
		TolerancePct: tol,
	}); err != nil {
		logging.Errorf("abyssal watch upsert user %d item %d: %v", userID, itemID, err)
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
}

func (app *mod) handleAbyssalWatchManage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.deps.UserID(ctx)
	watchID, err := strconv.ParseInt(chi.URLParam(r, "watchID"), 10, 64)
	dest := "/settings#abyssal-watches"
	if userID <= 0 || err != nil || watchID <= 0 {
		http.Redirect(w, r, dest, http.StatusSeeOther)
		return
	}
	_ = r.ParseForm()
	dest = safeLocalRedirect(r.FormValue("next"), dest)
	if r.FormValue("action") == "remove" {
		if err := app.queries.DeleteAbyssalWatchByID(ctx, db.DeleteAbyssalWatchByIDParams{
			ID: watchID, UserID: userID,
		}); err != nil {
			logging.Errorf("abyssal watch delete id %d user %d: %v", watchID, userID, err)
		}
		http.Redirect(w, r, dest, http.StatusSeeOther)
		return
	}
	watch, err := app.queries.GetAbyssalWatchByID(ctx, db.GetAbyssalWatchByIDParams{
		ID: watchID, UserID: userID,
	})
	if err != nil {
		http.Redirect(w, r, dest, http.StatusSeeOther)
		return
	}
	tol := parseWatchTolerance(r.FormValue("tolerance"))
	bands := watch.RollBands
	if watch.ItemID > 0 {
		if ab, err := app.queries.GetAbyssalItem(ctx, watch.ItemID); err == nil {
			bands = abyssalRollBandsJSON(ab.Percentiles, tol)
		}
	} else if tol <= 0 {
		bands = []byte("{}")
	}
	if err := app.queries.UpdateAbyssalWatchTolerance(ctx, db.UpdateAbyssalWatchToleranceParams{
		ID:           watchID,
		UserID:       userID,
		TolerancePct: tol,
		RollBands:    bands,
	}); err != nil {
		logging.Errorf("abyssal watch update id %d user %d: %v", watchID, userID, err)
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
}

type abyssalWatchTolOption struct {
	Value    int
	Label    string
	Selected bool
}

type abyssalWatchSettingRow struct {
	ID         int64
	Label      string
	ItemHref   string
	SearchHref string
	LastAlert  string
	TolOptions []abyssalWatchTolOption
}

type abyssalWatchesSettingsView struct {
	Rows []abyssalWatchSettingRow
}

func watchTolOptions(current int) []abyssalWatchTolOption {
	choices := []struct {
		v int
		l string
	}{
		{0, "Exact item only"},
		{5, "Within 5% on all stats"},
		{10, "Within 10% on all stats"},
		{15, "Within 15% on all stats"},
		{20, "Within 20% on all stats"},
	}
	out := make([]abyssalWatchTolOption, 0, len(choices))
	for _, c := range choices {
		out = append(out, abyssalWatchTolOption{Value: c.v, Label: c.l, Selected: c.v == current})
	}
	return out
}

func settingsAbyssalWatches(ctx context.Context, deps module.Deps, _ *http.Request, userID int64) template.HTML {
	if userID <= 0 {
		return ""
	}
	rows, err := deps.DB().ListAbyssalWatchesByUser(ctx, userID)
	if err != nil {
		logging.Errorf("abyssal watches settings user %d: %v", userID, err)
		return ""
	}
	view := abyssalWatchesSettingsView{
		Rows: make([]abyssalWatchSettingRow, 0, len(rows)),
	}
	for _, w := range rows {
		r := abyssalWatchSettingRow{
			ID:         w.ID,
			Label:      w.Label,
			SearchHref: AbyssalWatchSearchHref(w.TypeID, w.Family, w.RollBands),
			TolOptions: watchTolOptions(int(math.Round(w.TolerancePct))),
		}
		if w.ItemID > 0 {
			r.ItemHref = fmt.Sprintf("/items/abyssal/%d/", w.ItemID)
		}
		if w.LastAlertAt.Valid {
			r.LastAlert = deps.AgeText(w.LastAlertAt.Time)
		}
		view.Rows = append(view.Rows, r)
	}
	html, err := deps.Fragment("abyssal_watches_settings.html", "abyssal-watches-account", view)
	if err != nil {
		logging.Errorf("abyssal watches settings fragment: %v", err)
		return ""
	}
	return html
}
