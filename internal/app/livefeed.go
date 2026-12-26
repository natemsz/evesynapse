package app

// The live feeds: Server-Sent Events streams that push new kills and
// market stat-pack updates to the browser as they arrive, so the
// pages stay current without a reload. The hubs are in-process and
// bounded: a slow or dead browser never blocks ingestion or the
// worker, because every publish is a non-blocking send and a full
// subscriber channel drops the event instead of stalling the
// publisher. The killboard and the market item page keep their
// server-rendered first paint; the streams only add rows and values
// after load.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

// liveFeedHeartbeat is how often the stream writes a comment line
// so an idle connection stays open through proxies and a dead one
// is noticed by the failed write.
const liveFeedHeartbeat = 30 * time.Second

// liveFeedRetry tells the browser how long to wait before it
// reconnects after a dropped stream.
const liveFeedRetry = 5 * time.Second

// maxMarketBookWorkers bounds concurrent publishMarketBook goroutines.
const maxMarketBookWorkers = 8

// killWatch is what a kill stream shows: a scope and its narrowings. An
// empty kind takes every public kill.
type killWatch struct {
	kind string // "", "system", "region", "ship", "character", "corporation", "alliance"
	id   int64
	big  bool
	solo bool
	// filter is the page's filters beyond its scope (nil for none);
	// minValue a value step above zero, which waits for the price
	// like big does.
	filter   *killStreamFilter
	minValue float64
}

// takes reports whether kill k belongs on the stream, its value aside.
func (w killWatch) takes(k db.Kill) bool {
	return killMatchesScope(k, w.kind, w.id, false, w.solo) && w.filter.matches(k)
}

// waitsForPrice is a stream that hears of a kill once it is valued.
func (w killWatch) waitsForPrice() bool { return w.big || w.minValue > 0 }

// killLiveHub is the kill feed's fan-out.
type killLiveHub struct {
	liveHub[killWatch]
	// statsDirty holds the entity boards with an open stream whose
	// stored stats a kill fold changed since the last stats event;
	// lastStats is the last global stats frame sent, so an unchanged
	// headline is not sent again.
	statsDirty map[killEntityRef]bool
	lastStats  []byte
}

// killLiveEvent is the payload of a kill event: the kill's fields, and
// the killboard row the page's own define draws from them.
type killLiveEvent struct {
	killRow
	HTML string `json:"html"`
}

// killFrame is the kill event for one kill.
func killFrame(row killRow) ([]byte, error) {
	html, err := executeFragment("killboard.html", "kb-kill", row)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(killLiveEvent{killRow: row, HTML: html.String()})
	if err != nil {
		return nil, fmt.Errorf("marshal kill %d: %w", row.ID, err)
	}
	return sseFrame("kill", payload), nil
}

// killMatchesScope reports whether kill k belongs on a stream scoped
// to kind/id with the big and solo narrowings. The value test reads
// the kill's own appraisal when present; an unpriced kill never
// matches a big-only stream.
func killMatchesScope(k db.Kill, kind string, id int64, big, solo bool) bool {
	if solo && !k.Solo {
		return false
	}
	if big && (!k.ValueOurs.Valid || k.ValueOurs.Float64 < killBigValue) {
		return false
	}
	switch kind {
	case "":
		return true
	case "system":
		return k.SystemID == id
	case "region":
		return k.RegionID == id
	case "ship":
		return k.ShipTypeID == id
	case "character":
		return k.VictimCharacterID == id || k.FbCharacterID == id
	case "corporation":
		return k.VictimCorporationID == id || k.FbCorporationID == id
	case "alliance":
		return k.VictimAllianceID == id || k.FbAllianceID == id
	}
	return false
}

// killPriceLiveEvent is the payload of a kill-price event: the value
// that landed on a kill already streamed, so the row's value cell
// fills in without a reload.
type killPriceLiveEvent struct {
	ID    int64  `json:"id"`
	Value string `json:"value"` // short ISK, "" while unpriced
	Big   bool   `json:"big"`
}

// sseFrame renders one complete SSE event: the event line, the data
// line, and the blank line that ends the event.
func sseFrame(event string, payload []byte) []byte {
	frame := make([]byte, 0, len(event)+len(payload)+16)
	frame = append(frame, []byte("event:"+event+"\n")...)
	frame = append(frame, []byte("data:")...)
	frame = append(frame, payload...)
	frame = append(frame, []byte("\n\n")...)
	return frame
}

// publishKill fans one new kill out to the subscribers whose scope
// matches and who do not narrow to big kills. A big-only stream
// learns about a kill at price time, when its value is known
// (publishKillPriced): at insert time the kill is still unpriced,
// so no big determination exists yet. The row is serialized once;
// a subscriber whose channel is full drops the event instead of
// blocking the publisher.
func (h *killLiveHub) publishKill(row killRow, k db.Kill) {
	frame, err := killFrame(row)
	if err != nil {
		logging.Errorf("live feed: %v", err)
		return
	}
	h.each(func(sub *liveSub[killWatch]) {
		if !sub.watch.waitsForPrice() && sub.watch.takes(k) {
			sub.send(frame)
		}
	})
}

// publishKillPriced runs when a kill's appraisal lands. Subscribers
// that already saw the kill get its value; big-only subscribers get
// the whole kill, but only when the appraisal makes it big. A
// subscriber that never saw the kill (it connected after the kill
// streamed) ignores the price event: its page never rendered that
// row.
func (h *killLiveHub) publishKillPriced(row killRow, k db.Kill, value string, big bool) {
	pricePayload, err := json.Marshal(killPriceLiveEvent{ID: k.KillmailID, Value: value, Big: big})
	if err != nil {
		return
	}
	priceFrame := sseFrame("kill-price", pricePayload)
	var wholeKill []byte
	valued := k.ValueOurs.Valid && k.ValueOurs.Float64 > 0
	if big || valued {
		if wholeKill, err = killFrame(row); err != nil {
			logging.Errorf("live feed: %v", err)
		}
	}
	h.each(func(sub *liveSub[killWatch]) {
		w := sub.watch
		switch {
		case w.kind == "fights" || w.kind == "fight":
			// Sov fight streams take every price: a row they never
			// showed ignores it.
			sub.send(priceFrame)
		case !w.takes(k):
		case !w.waitsForPrice():
			sub.send(priceFrame)
		case wholeKill != nil && (!w.big || big) && k.ValueOurs.Float64 >= w.minValue:
			sub.send(wholeKill)
		}
	})
}

// killFightLiveEvent is the payload of a fight-kill event: a kill
// that landed in one or more sov fights, with its row for each.
type killFightLiveEvent struct {
	Kill   int64             `json:"kill"`
	Fights []sovFightLiveRow `json:"fights"`
}

// sovFightLiveRow is a kill as one fight's panel lists it.
type sovFightLiveRow struct {
	Campaign int64  `json:"campaign"`
	HTML     string `json:"html"`
}

// publishFightKill streams a kill filed into sov fights: the sov
// tracker's streams ("fights") get it with its fights, and a
// killboard scoped to one of those fights ("fight") gets the plain
// kill event its list adds.
func (h *killLiveHub) publishFightKill(row killRow, refs []sovFightKillRef) {
	ev := killFightLiveEvent{Kill: row.ID}
	for _, ref := range refs {
		html, err := executeFragment("intel_sov.html", "sov-fight-kill", sovFightKillRow{Kill: row, Side: ref.Side})
		if err != nil {
			logging.Errorf("live feed: %v", err)
			return
		}
		ev.Fights = append(ev.Fights, sovFightLiveRow{Campaign: ref.Campaign, HTML: html.String()})
	}
	fightPayload, err := json.Marshal(ev)
	if err != nil {
		logging.Errorf("live feed: marshal fight kill %d: %v", row.ID, err)
		return
	}
	fightFrame := sseFrame("fight-kill", fightPayload)
	wholeKill, err := killFrame(row)
	if err != nil {
		logging.Errorf("live feed: %v", err)
		return
	}
	h.each(func(sub *liveSub[killWatch]) {
		switch sub.watch.kind {
		case "fights":
			sub.send(fightFrame)
		case "fight":
			if slices.ContainsFunc(refs, func(r sovFightKillRef) bool { return r.Campaign == sub.watch.id }) {
				sub.send(wholeKill)
			}
		}
	})
}

// noteEntityStats marks an entity's board for a stats event when a
// stream is open on it. A kill fold calls it for every entity whose
// stored stats it changed; with no stream open it costs a lock and
// a scan of the open subscribers.
func (h *killLiveHub) noteEntityStats(kind string, id int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for watch := range h.subs {
		if watch.kind == kind && watch.id == id {
			if h.statsDirty == nil {
				h.statsDirty = make(map[killEntityRef]bool)
			}
			h.statsDirty[killEntityRef{kind, id}] = true
			return
		}
	}
}

// statsTargets reports whether any open stream shows New Eden's
// headline, and takes the entity boards marked since the last call.
func (h *killLiveHub) statsTargets() (global bool, entities []killEntityRef) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for watch := range h.subs {
		if !killStatsEntity(watch.kind) {
			global = true
			break
		}
	}
	for e := range h.statsDirty {
		entities = append(entities, e)
	}
	h.statsDirty = nil
	if !global {
		h.lastStats = nil
	}
	return global, entities
}

// publishStats sends one stats frame to the streams showing that
// headline: an entity board's own streams, or for the zero ref the
// streams on New Eden (the whole frame) and on a system, region or
// hull (bandOnly: the band, without New Eden's rail). A global
// frame equal to the last one sent is skipped.
func (h *killLiveHub) publishStats(e killEntityRef, frame, bandOnly []byte) {
	if e.kind == "" {
		h.mu.Lock()
		same := bytes.Equal(frame, h.lastStats)
		h.lastStats = frame
		h.mu.Unlock()
		if same {
			return
		}
	}
	h.each(func(sub *liveSub[killWatch]) {
		w := sub.watch
		switch {
		case w.kind == e.kind && w.id == e.id:
			sub.send(frame)
		case e.kind == "" && bandOnly != nil && !killStatsEntity(w.kind):
			sub.send(bandOnly)
		}
	})
}

// killStatsLiveEvent is the payload of a stats event: the board's
// headline band and leaders rail, rendered through the page's own
// defines, so the browser swaps them in whole.
type killStatsLiveEvent struct {
	Stats string `json:"stats"`
	Side  string `json:"side"`
}

// publishKillboardStats runs at the end of the worker's killboard
// pass, after the headline refresh and the pricing folds: open
// streams on New Eden's headline get it fresh (the hour and day
// windows move even without a new kill), and each entity board a
// fold changed gets its own. It reads the stored rows the page
// reads and renders only for headlines a stream is watching.
func (app *Application) publishKillboardStats(ctx context.Context) {
	global, entities := app.killLive.statsTargets()
	if !global && len(entities) == 0 {
		return
	}
	names := app.newKillNames(ctx)
	send := func(e killEntityRef) {
		v := &killboardView{ScopeKind: e.kind, ScopeID: e.id, LeadersHref: killLeadersScopeHref(e.kind, e.id)}
		if e.kind != "" {
			v.ScopeName = names.scopeName(e.kind, e.id)
		}
		v.Stats, v.Top = app.killboardBoardStats(ctx, names, e.kind, e.id, v.ScopeName)
		stats, err := executeFragment("killboard.html", "kb-stats", v)
		if err != nil {
			logging.Errorf("live feed: %v", err)
			return
		}
		side, err := executeFragment("killboard.html", "kb-side", v)
		if err != nil {
			logging.Errorf("live feed: %v", err)
			return
		}
		payload, err := json.Marshal(killStatsLiveEvent{Stats: stats.String(), Side: side.String()})
		if err != nil {
			return
		}
		// A system, region or hull board shows New Eden's band
		// beside a rail of its own: it takes the band alone.
		var bandOnly []byte
		if e.kind == "" {
			if p, err := json.Marshal(killStatsLiveEvent{Stats: stats.String()}); err == nil {
				bandOnly = sseFrame("stats", p)
			}
		}
		app.killLive.publishStats(e, sseFrame("stats", payload), bandOnly)
	}
	if global {
		send(killEntityRef{})
	}
	for _, e := range entities {
		send(e)
	}
}

// marketLiveKey is one market stream's subscription: one type in one
// region.
type marketLiveKey struct {
	regionID int64
	typeID   int64
}

// marketLiveHub is the stat-pack fan-out, with the order books waiting
// to be rendered for it.
type marketLiveHub struct {
	liveHub[marketLiveKey]
	bookPending  map[marketLiveKey]bool
	bookInFlight map[marketLiveKey]bool
	bookWorkers  int
}

// refuseStreamNavigation turns away a stream address opened as a page
// (typed into the address bar or followed as a link): the browser would
// print the raw events and never finish loading. A page's EventSource
// always asks for text/event-stream and is never a navigation. True when
// the request was answered here.
func refuseStreamNavigation(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Mode") != "navigate" && strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, "This address is a live data stream for a page on this site, not a page itself.", http.StatusNotAcceptable)
	return true
}

// serveSSE writes a stream of pre-framed events to w until the
// client disconnects or a write fails. Each event is already a
// complete SSE frame (an "event:" line plus its "data:" lines and
// the blank line); the loop only frames the heartbeat comments.
// Compression is off for the stream: a compressor would buffer a
// trickle that must arrive as it is written.
func serveSSE(w http.ResponseWriter, r *http.Request, ch <-chan []byte) {
	if _, ok := w.(http.Flusher); !ok {
		http.Error(w, "Streaming is not supported here.", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	h.Set("No-Gzip-Compression", "true")
	// Bound each write independently so long-lived streams can outlast
	// the server's response timeout. A failed flush ends the subscription.
	rc := http.NewResponseController(w)
	send := func(frame []byte) error {
		_ = rc.SetWriteDeadline(time.Now().Add(2 * liveFeedHeartbeat))
		if _, err := w.Write(frame); err != nil {
			return err
		}
		return rc.Flush()
	}
	w.WriteHeader(http.StatusOK)
	if err := send(fmt.Appendf(nil, "retry: %d\n\n", liveFeedRetry.Milliseconds())); err != nil {
		return
	}

	ctx := r.Context()
	beat := time.NewTicker(liveFeedHeartbeat)
	defer beat.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-beat.C:
			if err := send([]byte(": ping\n\n")); err != nil {
				return
			}
		case frame, ok := <-ch:
			if !ok || send(frame) != nil {
				return
			}
		}
	}
}

// killStreamScope reads the killboard's scope and narrowings from a
// stream request's query, the same way handleKillboard reads them
// from the page's.
func killStreamScope(r *http.Request) (kind string, id int64, big, solo bool, f killFilter) {
	kind, id, big, solo, f = parseKillQuery(r.URL.Query())
	return kind, id, big, solo, f
}

// handleKillStream is GET /intel/kills/stream: the killboard's live
// feed. It is read-only and public like the page, and the global bot
// guard applies to it as to every route. In low-RAM mode the ring
// is off, so there is nothing to stream and the endpoint says so
// with 503 instead of holding an empty connection open.
func (app *Application) handleKillStream(w http.ResponseWriter, r *http.Request) {
	if app.cfg.lowRAMMode {
		http.Error(w, "Live kills are off while the server runs in low-memory mode.", http.StatusServiceUnavailable)
		return
	}
	kind, id, big, solo, f := killStreamScope(r)
	// The sov tracker's stream: every kill filed into a sov fight.
	if r.URL.Query().Get("fights") == "1" {
		kind, id, big, solo, f = "fights", 0, false, false, killFilter{}
	}
	watch := killWatch{kind: kind, id: id, big: big, solo: solo}
	if f.filtering() {
		watch.filter = &killStreamFilter{f: f, kind: kind, id: id, sde: app.killSDE(r.Context())}
		watch.minValue = f.minValue()
	}
	app.killLive.serve(w, r, maxLiveFeedSubscribers, watch, nil)
}

// handleMarketStream is GET /market/stream: one type's stat-pack
// updates in one region, for the market item page. The stream only
// carries rows a region refresh just wrote; the page's first paint
// is still the server render. In low-RAM mode the stat-pack
// snapshot is off, so there is nothing to stream.
func (app *Application) handleMarketStream(w http.ResponseWriter, r *http.Request) {
	if app.cfg.lowRAMMode {
		http.Error(w, "Live prices are off while the server runs in low-memory mode.", http.StatusServiceUnavailable)
		return
	}
	qs := r.URL.Query()
	regionID, err := strconv.ParseInt(qs.Get("region"), 10, 64)
	if err != nil || regionID <= 0 {
		http.Error(w, "A region is required.", http.StatusBadRequest)
		return
	}
	typeID, err := strconv.ParseInt(qs.Get("type"), 10, 64)
	if err != nil || typeID <= 0 {
		http.Error(w, "A type is required.", http.StatusBadRequest)
		return
	}
	app.marketLive.serve(w, r, maxLiveFeedSubscribers, marketLiveKey{regionID: regionID, typeID: typeID}, nil)
}

// publishHeatSweep tells the Sector HMAP pages open on a region that a
// sweep rewrote its tiles. The event carries only the region and the
// time: the page fetches its own render again, so the tiles have one
// render path.
func (app *Application) publishHeatSweep(regionID int64, at time.Time) {
	app.heatLive.send(regionID, sseFrame("sweep", fmt.Appendf(nil, `{"region":%d,"at":%q}`, regionID, at.UTC().Format(time.RFC3339))))
}

// handleHeatStream is GET /market/stream/heat: a hub region's Sector
// HMAP sweeps, one event each time a sweep rewrites the region's
// tiles, for the heatmap page to fetch its view again.
func (app *Application) handleHeatStream(w http.ResponseWriter, r *http.Request) {
	regionID, err := strconv.ParseInt(r.URL.Query().Get("region"), 10, 64)
	if err != nil || regionID <= 0 {
		http.Error(w, "A region is required.", http.StatusBadRequest)
		return
	}
	app.heatLive.serve(w, r, maxLiveFeedSubscribers, regionID, nil)
}

// publishMarketStatRow fans one refreshed stat row out to the streams
// watching its (region, type) as one book event (publishMarketBook):
// every live figure on the item page (best orders, depth,
// the estimated value, the order book summary, the region row and the
// book rows) comes from the engine through the page's own templates,
// so there is one live render path. It does nothing when no
// subscriber waits, so a region refresh with no viewers costs nothing.
func (app *Application) publishMarketStatRow(row db.MarketRegionStat) {
	h := &app.marketLive
	key := marketLiveKey{regionID: row.RegionID, typeID: row.TypeID}
	h.mu.Lock()
	if len(h.subs[key]) == 0 {
		h.mu.Unlock()
		return
	}
	if h.bookPending == nil {
		h.bookPending = make(map[marketLiveKey]bool)
	}
	h.bookPending[key] = true
	spawn := false
	if h.bookWorkers < maxMarketBookWorkers {
		h.bookWorkers++
		spawn = true
	}
	h.mu.Unlock()
	if spawn {
		go app.drainMarketBooks()
	}
}

func (app *Application) drainMarketBooks() {
	h := &app.marketLive
	for {
		h.mu.Lock()
		var next marketLiveKey
		found := false
		for k := range h.bookPending {
			if h.bookInFlight[k] {
				continue
			}
			delete(h.bookPending, k)
			if h.bookInFlight == nil {
				h.bookInFlight = make(map[marketLiveKey]bool)
			}
			h.bookInFlight[k] = true
			next = k
			found = true
			break
		}
		if !found {
			h.bookWorkers--
			h.mu.Unlock()
			return
		}
		h.mu.Unlock()

		app.publishMarketBook(next.regionID, next.typeID)

		h.mu.Lock()
		delete(h.bookInFlight, next)
		h.mu.Unlock()
	}
}

// marketBookEvent is the payload of a book event: the stored top
// of the book the region sweep just wrote, as the item page renders
// it. Rows carry their match key and raw price so the browser can
// slot new orders in, update changed ones and drop filled ones
// within the window the sweep covers; Best* are the new best prices
// and KPIs the top figures' inner markup by data-kpi name.
type marketBookEvent struct {
	TypeID   int64             `json:"type"`
	RegionID int64             `json:"region"`
	BestSell float64           `json:"bestSell"`
	BestBuy  float64           `json:"bestBuy"`
	Sells    []marketBookRow   `json:"sells"`
	Buys     []marketBookRow   `json:"buys"`
	KPIs     map[string]string `json:"kpis"`
	At       string            `json:"at,omitempty"` // RFC 3339 time of the sweep the book came from
}

// marketBookRow is one rendered order book row.
type marketBookRow struct {
	Key   string  `json:"key"`
	Price float64 `json:"price"`
	HTML  string  `json:"html"`
}

// marketBookTimeout bounds one book render for the stream.
const marketBookTimeout = 10 * time.Second

// publishMarketBook renders the item page's top figures and stored
// book for one (region, type) a stream is watching, through the
// page's own template defines, and sends them as one book event.
// It reads stored data only (the anonymous item view: the sweep's
// stored book and stats, never ESI) and runs only when a subscriber
// waits, so the cost is bounded by the open streams.
func (app *Application) publishMarketBook(regionID, typeID int64) {
	key := marketLiveKey{regionID: regionID, typeID: typeID}
	if !app.marketLive.watched(key) {
		return
	}
	parent := app.workerCtx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, marketBookTimeout)
	defer cancel()
	item, err := app.loadMarketItem(ctx, typeID, regionID, true, nil)
	if err != nil || item == nil || item.BookPending {
		return
	}
	ev := marketBookEvent{
		TypeID: typeID, RegionID: regionID,
		BestSell: item.BestSellRaw, BestBuy: item.BestBuyRaw,
		KPIs: map[string]string{},
	}
	if !item.BookSweptAt.IsZero() {
		ev.At = item.BookSweptAt.UTC().Format(time.RFC3339)
	}
	render := func(define string, data any) (string, bool) {
		buf, err := executeFragment("market.html", define, data)
		if err != nil {
			logging.Errorf("live feed: %v", err)
			return "", false
		}
		return buf.String(), true
	}
	for _, rows := range []struct {
		src []marketOrderRow
		dst *[]marketBookRow
	}{
		{append(append([]marketOrderRow(nil), item.Sells...), item.MoreSells...), &ev.Sells},
		{append(append([]marketOrderRow(nil), item.Buys...), item.MoreBuys...), &ev.Buys},
	} {
		for _, row := range rows.src {
			html, ok := render("mkt-book-row", row)
			if !ok {
				return
			}
			*rows.dst = append(*rows.dst, marketBookRow{Key: row.Key, Price: row.PriceRaw, HTML: html})
		}
	}
	// The order book summary panel reads the stat pack, which the
	// stored item view does not carry: attach it as the page does.
	app.attachStatPack(ctx, item, nil)
	for name, define := range map[string]string{
		"best-sell": "mkt-kpi-best-sell", "best-buy": "mkt-kpi-best-buy", "value": "mkt-kpi-value",
		"sell-pane": "mkt-pane-sell", "buy-pane": "mkt-pane-buy", "stat-box": "mkt-stat-box",
	} {
		html, ok := render(define, item)
		if !ok {
			return
		}
		ev.KPIs[name] = html
	}
	// The regions table's row for this region, from the same engine
	// figures as the full render.
	app.attachRegionStats(ctx, item)
	for _, row := range item.RegionStats {
		if row.Active {
			if html, ok := render("mkt-region-cells", row); ok {
				ev.KPIs["region"] = html
			}
			break
		}
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		logging.Errorf("live feed: marshal book for type %d: %v", typeID, err)
		return
	}
	app.marketLive.send(key, sseFrame("book", payload))
}

// broadcastHub is a named feed's fan-out (module.LiveFeed): every
// stream gets every event.
type broadcastHub struct{ liveHub[struct{}] }

// Publish sends one event to every open stream.
func (h *broadcastHub) Publish(event string, payload []byte) {
	h.send(struct{}{}, sseFrame(event, payload))
}

// Serve holds one stream open until the browser leaves.
func (h *broadcastHub) Serve(w http.ResponseWriter, r *http.Request, onOpen func()) {
	h.serve(w, r, maxLiveFeedSubscribers, struct{}{}, onOpen)
}

// LiveFeed returns the named broadcast feed, creating it on first
// use (module.Deps).
func (app *Application) LiveFeed(name string) module.LiveFeed {
	h, _ := app.liveFeeds.LoadOrStore(name, &broadcastHub{})
	return h.(*broadcastHub)
}

// ExecuteFragment renders one named template of a page into a
// string (module.Deps).
func (app *Application) ExecuteFragment(page, define string, data any) (string, error) {
	buf, err := executeFragment(page, define, data)
	if err != nil {
		return "", err
	}
	return buf.String(), nil
}
