package app

import (
	"net/http"
	"strconv"

	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// Live regions: pending states that fill themselves in. A page rendered
// while data is still warming carries a live region (data-live-region +
// data-poll-url + data-poll-state); app.js polls the fragment endpoint
// and swaps the section in when its state leaves pending, then stops.
// Without JavaScript the pending text and a manual reload remain.
//
// Every fragment renders from stored rows only, so polling is cheap.
// ---------------------------------------------------------------------------

// RenderFragment executes one named define from a page template
// (history-section and trader-section in market.html, pilot-fragment
// in pilot.html, type-description in items.html) with the same
// link helpers the full pages use.
func (app *Application) RenderFragment(w http.ResponseWriter, page, define string, data any) {
	app.RenderFragmentStatus(w, http.StatusOK, page, define, data)
}

// RenderFragmentStatus is RenderFragment with a status of the caller's
// choosing (the planner answers a refused move with a 409 and the editor
// carrying the reason).
func (app *Application) RenderFragmentStatus(w http.ResponseWriter, status int, page, define string, data any) {
	buf, err := drawTemplate(page, define, data)
	if err != nil {
		logging.Errorf("%v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

// handleMarketHistoryFragment re-renders just the price-history
// section of the market item view from stored rows.
func (app *Application) handleMarketHistoryFragment(w http.ResponseWriter, r *http.Request) {
	app.renderMarketSection(w, r, "history")
}

// handleMarketTraderFragment re-renders just the trading
// snapshot of the market item view from stored rows, so the
// averages fill in alongside the chart instead of waiting for
// a manual refresh. Hub-station best prices come from stored
// market_station_stats inside attachHistory, never from the
// query string.
func (app *Application) handleMarketTraderFragment(w http.ResponseWriter, r *http.Request) {
	app.renderMarketSection(w, r, "trader")
}

func (app *Application) renderMarketSection(w http.ResponseWriter, r *http.Request, section string) {
	ctx := r.Context()
	q := r.URL.Query()
	typeID, terr := strconv.ParseInt(q.Get("type"), 10, 64)
	regionID, rerr := strconv.ParseInt(q.Get("region"), 10, 64)
	if terr != nil || typeID <= 0 || rerr != nil {
		http.Error(w, "bad "+section+" fragment request", http.StatusBadRequest)
		return
	}
	regionName, ok := app.MarketRegionName(ctx, regionID)
	if !ok {
		regionID = defaultMarketRegion
		regionName, _ = app.MarketRegionName(ctx, regionID)
	}
	userID := app.userID(ctx)
	item := &marketItem{TypeID: typeID, RegionID: regionID, RegionName: regionName, Anonymous: userID == 0}
	if q.Get("page") == "item" {
		item.HistoryPage = "item"
	}
	app.vizSetup(ctx, item, q.Get("range"))
	// The poll URL carries the page's scope, so the re-rendered
	// section quotes the same viewer as the page.
	viewer, feeSel, _ := app.tradeFeeViewerForRequest(ctx, q)
	item.ScopeParam = feeSel.param()
	app.attachHistory(ctx, item, typeID, regionID, userID, viewer)
	app.RenderFragment(w, "market.html", section+"-section", item)
}

// handlePilotFragment re-renders just the pilot record, head and
// employment history (the pilot-fragment define), from the
// pilot_records queue. One of the viewer's own characters
// gets a settled pointer to the full sheet (the page itself
// redirects; the fragment cannot), unless the request carries
// the owner's public view (view=public), which polls for the
// real record like any stranger's page.
func (app *Application) handlePilotFragment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := strconv.ParseInt(r.URL.Query().Get("character"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "bad pilot fragment request", http.StatusBadRequest)
		return
	}
	own := app.isOwnCharacter(ctx, id)
	preview := own && r.URL.Query().Get("view") == "public"
	if own && !preview {
		view := &pilotView{CharacterID: id, State: "ready", Name: "Your character"}
		app.RenderFragment(w, "pilot.html", "pilot-own-fragment", view)
		return
	}
	view := app.loadPilotView(ctx, id)
	if preview {
		view.OwnerPreview = true
	}
	app.RenderFragment(w, "pilot.html", "pilot-fragment", view)
}

// handleItemDescriptionFragment re-renders just an item's
// description block from the type_details queue.
func (app *Application) handleItemDescriptionFragment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	typeID, err := strconv.ParseInt(r.URL.Query().Get("type"), 10, 64)
	if err != nil || typeID <= 0 {
		http.Error(w, "bad description fragment request", http.StatusBadRequest)
		return
	}
	state, description := app.itemDescription(ctx, typeID)
	app.RenderFragment(w, "items.html", "type-description", &itemTypeDetail{
		ID: typeID, DescState: state, Description: description,
	})
}
