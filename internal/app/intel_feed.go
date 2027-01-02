package app

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// The intel feed (/intel/feed/): the newest reports across the channels its
// reader can read. The reader picks which channels feed it and which systems
// they want to see; nothing picked is all of them. The picks are in the
// address, and the channels are remembered for the next visit.
// ---------------------------------------------------------------------------

// sessionFeedChannels is the session key of the channels picked last, as
// their IDs with a space between.
const sessionFeedChannels = "intel_feed_channels"

const (
	// feedEvery is the address's word for every channel. It sets aside the
	// channels remembered, where an address without any would use them.
	feedEvery = "all"
	// feedSystemsFrom is how many of the newest reports the list of
	// systems is read from, and feedSystemsMost how many systems it holds.
	feedSystemsFrom = 300
	feedSystemsMost = 20
)

// intelFeedView is the feed page.
type intelFeedView struct {
	Channels int // how many channels the reader has
	Reports  []reportView
	Older    olderLink
	Live     string // where the page asks for new reports, "" on an older page
	LastID   int64
	Filters  []module.FilterRow
	Active   []module.NavLink // the picks, each a link that takes it off
	ClearURL string
	Pick     feedPick
	Saved    module.SavedViews
}

// feedPick is what a feed is narrowed to, by ID.
type feedPick struct {
	Channels  []int64
	Systems   []int64
	Character int64
	Lost      bool   // channels were named, and the reader can read none of them
	Unknown   string // a system was named, and there is none of that name
}

// On reports that something was picked.
func (p feedPick) On() bool { return len(p.Channels)+len(p.Systems) > 0 || p.Character > 0 }

// from is the channels that feed it: all of them when none was named.
func (p feedPick) from(channels []accessChannel) []accessChannel {
	if p.Lost {
		return nil
	}
	if len(p.Channels) == 0 {
		return channels
	}
	var out []accessChannel
	for _, c := range channels {
		if slices.Contains(p.Channels, c.ID) {
			out = append(out, c)
		}
	}
	return out
}

// values are the picks as an address or a form says them. They always name a
// channel, if only every one.
func (p feedPick) values() url.Values {
	q := url.Values{"channel": {feedEvery}}
	if len(p.Channels) > 0 {
		q["channel"] = idStrings(p.Channels)
	}
	if len(p.Systems) > 0 {
		q["system"] = idStrings(p.Systems)
	}
	if p.Character > 0 {
		q.Set("character", strconv.FormatInt(p.Character, 10))
	}
	return q
}

func (p feedPick) query() string { return p.values().Encode() }

// href is path with the picks in its address.
func (p feedPick) href(path string) string { return path + "?" + p.query() }

func idStrings(ids []int64) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = strconv.FormatInt(id, 10)
	}
	return out
}

func withoutID(ids []int64, id int64) []int64 {
	return slices.DeleteFunc(slices.Clone(ids), func(have int64) bool { return have == id })
}

// readFeedPick reads the picks from an address or a form: channels by ID,
// among those the reader can read, and systems by ID or by name ("add" is the
// box that takes more of them, with commas between).
func (app *Application) readFeedPick(ctx context.Context, q url.Values, channels []accessChannel) feedPick {
	var p feedPick
	named := q["channel"]
	for _, c := range channels {
		if slices.Contains(named, strconv.FormatInt(c.ID, 10)) {
			p.Channels = append(p.Channels, c.ID)
		}
	}
	p.Lost = len(p.Channels) == 0 && slices.ContainsFunc(named, func(v string) bool { return v != "" && v != feedEvery })
	for _, v := range module.Picks(slices.Concat(q["system"], strings.Split(q.Get("add"), ","))...) {
		id, ok := app.systemByIDOrName(ctx, v)
		if !ok {
			p.Unknown = v
		} else if !slices.Contains(p.Systems, id) && len(p.Systems) < feedSystemsMost {
			p.Systems = append(p.Systems, id)
		}
	}
	slices.Sort(p.Systems)
	if cid, err := strconv.ParseInt(q.Get("character"), 10, 64); err == nil && cid > 0 {
		p.Character = cid
	}
	return p
}

// pilotFilterName returns the display name and the escaped ILIKE
// pattern for a pilot id. When the name has not been resolved yet,
// pattern is empty so SQL filters match by character id only.
func (app *Application) pilotFilterName(ctx context.Context, characterID int64) (display, raw, pattern string) {
	display = app.newKillNames(ctx).character(characterID)
	if display != "" && !strings.HasPrefix(display, "Character #") {
		raw = display
		pattern = module.EscapeLike(display)
	}
	return display, raw, pattern
}

// rememberFeedChannels keeps the channels a reader picked for their next
// visit. Opening a page without picking any, or with picks they cannot read,
// changes nothing.
func (app *Application) rememberFeedChannels(ctx context.Context, q url.Values, p feedPick) {
	picked := strings.Join(idStrings(p.Channels), " ")
	if !q.Has("channel") || p.Lost || isPrefetch(ctx) || picked == app.sessions.GetString(ctx, sessionFeedChannels) {
		return
	}
	app.sessions.Put(ctx, sessionFeedChannels, picked)
}

// feedReports lists reports across channels as the feed shows them, each
// naming its channel; systems narrows them, none for any.
func (app *Application) feedReports(ctx context.Context, id intelIdentity, channels []accessChannel, systems []int64, after int64, beforeAt time.Time, beforeID int64, limit int) []reportView {
	return app.feedReportsFor(ctx, id, channels, systems, 0, after, beforeAt, beforeID, limit)
}

// feedReportsFor is feedReports narrowed to reports mentioning or
// authored by characterID when positive.
func (app *Application) feedReportsFor(ctx context.Context, id intelIdentity, channels []accessChannel, systems []int64, characterID int64, after int64, beforeAt time.Time, beforeID int64, limit int) []reportView {
	if len(channels) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(channels))
	namesByID := make(map[int64]string, len(channels))
	for _, c := range channels {
		ids = append(ids, c.ID)
		namesByID[c.ID] = c.Name
	}
	if characterID > 0 {
		_, _, pattern := app.pilotFilterName(ctx, characterID)
		prows, err := app.queries.ListIntelReportsAcrossChannelsForPilot(ctx, db.ListIntelReportsAcrossChannelsForPilotParams{
			ChannelIds: ids, SystemIds: append([]int64{}, systems...),
			CharacterID: characterID, NamePattern: pattern,
			AfterID: after, BeforeAt: beforeAt, BeforeID: beforeID, MaxRows: int32(limit),
		})
		if err != nil {
			logging.Warnf("channels: pilot feed reports: %v", err)
			return nil
		}
		rows := make([]db.ListIntelReportsAcrossChannelsRow, len(prows))
		for i, r := range prows {
			rows[i] = db.ListIntelReportsAcrossChannelsRow(r)
		}
		return app.reportViewsOf(ctx, id, rows, namesByID)
	}
	rows, err := app.queries.ListIntelReportsAcrossChannels(ctx, db.ListIntelReportsAcrossChannelsParams{ChannelIds: ids, SystemIds: append([]int64{}, systems...),
		AfterID: after, BeforeAt: beforeAt, BeforeID: beforeID, MaxRows: int32(limit)})
	if err != nil {
		logging.Warnf("channels: feed reports: %v", err)
		return nil
	}
	return app.reportViewsOf(ctx, id, rows, namesByID)
}

// feedFilters are the feed's two lists to pick from, the channels and the
// systems the newest reports are about, and the picks in force.
func (app *Application) feedFilters(ctx context.Context, channels []accessChannel, p feedPick) (rows []module.FilterRow, active []module.NavLink) {
	const path = "/intel/feed/"
	chans := module.FilterRow{Key: "channel", Title: "Channels", Any: "All channels", Many: true}
	for _, c := range channels {
		on := slices.Contains(p.Channels, c.ID)
		chans.Choices = append(chans.Choices, module.FilterChoice{Value: strconv.FormatInt(c.ID, 10), Label: c.Name, On: on})
		if on {
			active = append(active, module.NavLink{Label: c.Name, Href: feedPick{Channels: withoutID(p.Channels, c.ID), Systems: p.Systems, Character: p.Character}.href(path)})
		}
	}
	if len(p.Channels) > 0 || p.Lost {
		chans.AnyURL = feedPick{Systems: p.Systems, Character: p.Character}.href(path)
	}
	if len(channels) > 1 {
		rows = append(rows, chans)
	}

	ids := make([]int64, 0, len(channels))
	for _, c := range p.from(channels) {
		ids = append(ids, c.ID)
	}
	seen, err := app.queries.ListIntelFeedSystems(ctx, db.ListIntelFeedSystemsParams{ChannelIds: ids, Newest: feedSystemsFrom, MaxRows: feedSystemsMost})
	if err != nil {
		logging.Warnf("channels: the feed's systems: %v", err)
	}
	// A system picked stays on the list when no report names it.
	for _, id := range p.Systems {
		if !slices.ContainsFunc(seen, func(r db.ListIntelFeedSystemsRow) bool { return r.SystemID == id }) {
			seen = append(seen, db.ListIntelFeedSystemsRow{SystemID: id})
		}
	}
	names := app.newKillNames(ctx)
	systems := module.FilterRow{Key: "system", Title: "Systems", Any: "All systems", Many: true}
	for _, r := range seen {
		sys := names.system(r.SystemID)
		on := slices.Contains(p.Systems, r.SystemID)
		systems.Choices = append(systems.Choices, module.FilterChoice{Value: strconv.FormatInt(r.SystemID, 10), Label: sys.Name, Lead: secStatus(sys.Security), Count: int(r.Reports), Tally: true, On: on})
		if on {
			active = append(active, module.NavLink{Label: sys.Name, Href: feedPick{Channels: p.Channels, Systems: withoutID(p.Systems, r.SystemID), Character: p.Character}.href(path)})
		}
	}
	if len(p.Systems) > 0 {
		systems.AnyURL = feedPick{Channels: p.Channels, Character: p.Character}.href(path)
	}
	if len(systems.Choices) > 0 {
		rows = append(rows, systems)
	}
	if p.Character > 0 {
		active = append(active, module.NavLink{
			Label: "Pilot: " + names.character(p.Character),
			Href:  feedPick{Channels: p.Channels, Systems: p.Systems}.href(path),
		})
	}
	return rows, active
}

func (app *Application) handleIntelFeed(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	id := app.intelIdentity(ctx)
	channels := app.accessibleChannels(ctx, id)
	asked := maps.Clone(q)
	if !q.Has("channel") {
		asked["channel"] = strings.Fields(app.sessions.GetString(ctx, sessionFeedChannels))
	}
	pick := app.readFeedPick(ctx, asked, channels)
	app.rememberFeedChannels(ctx, q, pick)
	at, before, paged := reportsBefore(q)
	v := &intelFeedView{Channels: len(channels), ClearURL: feedPick{}.href("/intel/feed/"), Pick: pick,
		Reports: app.feedReportsFor(ctx, id, pick.from(channels), pick.Systems, pick.Character, 0, at, before, intelFeedPage)}
	v.Filters, v.Active = app.feedFilters(ctx, channels, pick)
	v.Saved = app.savedFeedViews(ctx, channels, pick)
	v.Older = olderReports(pick.href("/intel/feed/"), v.Reports)
	if !paged && !pick.Lost {
		v.Live, v.LastID = pick.href("/intel/feed/reports"), newestReport(v.Reports)
	}
	data := app.publicPage(ctx)
	data.IntelFeed = v
	data.HeadMeta = app.HeadMeta(module.PageMeta{Title: "Intel Feed", Description: "The newest reports across your intel channels.", CanonicalPath: "/intel/feed/"})
	app.render(ctx, w, http.StatusOK, "feed.html", data)
}

// handleFeedReports is GET /intel/feed/reports: the cards posted after the
// newest the page shows, under the same picks.
func (app *Application) handleFeedReports(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	id := app.intelIdentity(ctx)
	channels := app.accessibleChannels(ctx, id)
	pick := app.readFeedPick(ctx, q, channels)
	after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
	app.writeReportCards(w, app.feedReportsFor(ctx, id, pick.from(channels), pick.Systems, pick.Character, after, intelFeedTop(), 1<<62, intelFeedPage))
}

// --- One feed, across channels or of one ---

// intelFeedTop is a key past every report: the first page.
func intelFeedTop() time.Time { return time.Now().Add(time.Hour).UTC() }

// reportsBefore is the place in a feed an address opens at. Pages go back by
// (seen, id): ?before=<reportView.Key>. paged is false for the first page.
func reportsBefore(q url.Values) (at time.Time, id int64, paged bool) {
	seen, rest, ok := strings.Cut(q.Get("before"), ".")
	if ok {
		micro, err1 := strconv.ParseInt(seen, 10, 64)
		before, err2 := strconv.ParseInt(rest, 10, 64)
		if err1 == nil && err2 == nil {
			return time.UnixMicro(micro).UTC(), before, true
		}
	}
	return intelFeedTop(), 1 << 62, false
}

// olderLink is the way to the reports behind the ones shown. It is drawn
// hidden when there are none, for a page that fills up while it is open.
type olderLink struct {
	Href   string
	Hidden bool
}

// olderReports links the page of the feed at href behind a full one.
func olderReports(href string, shown []reportView) olderLink {
	if len(shown) < intelFeedPage {
		return olderLink{Href: href, Hidden: true}
	}
	sep := "?"
	if strings.Contains(href, "?") {
		sep = "&"
	}
	return olderLink{Href: href + sep + "before=" + shown[len(shown)-1].Key()}
}

// newestReport is the newest post among the reports shown, which the page
// asks to hear past. A pasted line can be seen earlier than it was posted,
// so it is not always the first.
func newestReport(shown []reportView) int64 {
	var newest int64
	for _, r := range shown {
		newest = max(newest, r.ID)
	}
	return newest
}

// writeReportCards answers a page asking for new reports with their cards,
// newest first, or with nothing.
func (app *Application) writeReportCards(w http.ResponseWriter, reports []reportView) {
	if len(reports) == 0 {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	app.RenderFragment(w, "feed.html", "ch-reports", reports)
}
