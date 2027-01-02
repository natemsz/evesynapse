package app

// ---------------------------------------------------------------------------
// The intel workbench as a dashboard (/intel/workbench/, and every
// report's /intel/workbench/{id}/), a console: its list pane holds the
// map, which follows whatever is open, one entry per recent thread
// (intel_threads.go) across the reader's channels, and the feed as the
// activity log; its main pane is the open report (intel_workbench.go);
// a ship or pilot of it opens in the inspector. An entry opens its
// thread's newest report in place (dashboard.js); without JS it is a
// plain link to the same page with that report open.
//
// Everything renders from stored rows: each thread's newest group
// composite carries the count, the reporter and the moment, so the
// page reads one composite per thread and nothing else per row.
// /intel/workbench/threads is the same entries, for the page's live poll.
// ---------------------------------------------------------------------------

import (
	"context"
	"net/http"
	"net/url"
	"time"

	json "github.com/goccy/go-json"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/humanize"
	"evesynapse/internal/intelanalyze"
	"evesynapse/internal/logging"
)

const (
	// dashThreadWindow is how far back the dashboard lists threads.
	dashThreadWindow = 6 * time.Hour
	// dashThreadCap bounds the rows one render carries.
	dashThreadCap = 40
	// dashRecent is how long a thread's newest report counts as
	// recent: its map ping keeps pulsing until then (or until it
	// is viewed), as the map's intel rings fade over the same span.
	dashRecent = 30 * time.Minute
)

// threadRow is one entry of the list: "1DQ1-A, 12 hostiles, D-Scan by
// Some Scout at 11:20".
type threadRow struct {
	ID         int64 // the thread
	ReportID   int64 // its newest report, which the entry opens
	Hostiles   int
	Seen       string // "12 hostiles", or what the newest scan saw: "5 ships", "Clear"
	SystemID   int64
	SystemName string
	SecText    string
	SecTier    int
	Systems    int    // distinct systems the thread spans
	LastSystem string // where it was seen last, when that is not here: a view of some systems shows it by its newest report there
	Kind       string // the newest report's kind, in words
	Reporter   string
	ChName     string
	At         int64
	Ago        string
	Time       time.Time
}

// intelDashboardView is the workbench page's list pane: the map, the
// threads and the activity log.
type intelDashboardView struct {
	Pick  feedPick       // the view it is narrowed to (intel_view.go)
	Scope workbenchScope // that view in words, and the ways to another
	// Depth is the console's: 0 the list, 1 a report, 2 a part of it in
	// the inspector.
	Depth     int
	Channels  int
	Threads   []threadRow
	Reports   []reportView // the activity log: the feed's first page
	LastID    int64
	RecentSec int // dashRecent, for the map's pings
	Map       *mapPageView
	// ThreadsURL and FeedURL are where the page asks for new threads and
	// reports, under its view.
	ThreadsURL, FeedURL string
	// OpenThread is the thread of the open report: its entry is marked.
	OpenThread int64
}

// dashboardThreads builds the rows for some of the reader's channels, and for
// some systems when any are named.
func (app *Application) dashboardThreads(ctx context.Context, channels []accessChannel, systems []int64, now time.Time) []threadRow {
	return app.dashboardThreadsFor(ctx, channels, systems, 0, now)
}

// dashboardThreadsFor is dashboardThreads narrowed to threads with a
// report involving characterID when positive.
func (app *Application) dashboardThreadsFor(ctx context.Context, channels []accessChannel, systems []int64, characterID int64, now time.Time) []threadRow {
	if len(channels) == 0 {
		return []threadRow{}
	}
	ids := make([]int64, 0, len(channels))
	chName := map[int64]string{}
	for _, c := range channels {
		ids = append(ids, c.ID)
		chName[c.ID] = c.Name
	}
	var (
		rows []db.ListRecentThreadsRow
		err  error
	)
	if characterID > 0 {
		_, _, pattern := app.pilotFilterName(ctx, characterID)
		prows, perr := app.queries.ListRecentThreadsForPilot(ctx, db.ListRecentThreadsForPilotParams{
			ChannelIds: ids, SystemIds: append([]int64{}, systems...),
			CharacterID: characterID, NamePattern: pattern,
			Since: now.Add(-dashThreadWindow), MaxRows: dashThreadCap,
		})
		err = perr
		rows = make([]db.ListRecentThreadsRow, len(prows))
		for i, r := range prows {
			rows[i] = db.ListRecentThreadsRow(r)
		}
	} else {
		rows, err = app.queries.ListRecentThreads(ctx, db.ListRecentThreadsParams{ChannelIds: ids, SystemIds: append([]int64{}, systems...), Since: now.Add(-dashThreadWindow), MaxRows: dashThreadCap})
	}
	if err != nil {
		logging.Warnf("intel: dashboard threads: %v", err)
		return []threadRow{}
	}
	names := app.newKillNames(ctx)
	out := make([]threadRow, 0, len(rows))
	for _, r := range rows {
		var comp intelComposite
		if json.Unmarshal([]byte(r.Composite), &comp) != nil || len(comp.Members) == 0 {
			continue
		}
		newest := comp.Members[0]
		for _, m := range comp.Members {
			if m.SeenAt.After(newest.SeenAt) {
				newest = m
			}
		}
		row := threadRow{ID: r.ThreadID, ReportID: newest.ReportID, SystemID: r.SystemID,
			Systems: int(r.Systems), Reporter: newest.Reporter, ChName: chName[r.ChannelID],
			At: newest.SeenAt.Unix(), Ago: ageText(now, newest.SeenAt), Time: newest.SeenAt}
		if comp.Counts != nil {
			row.Hostiles = comp.Counts.Hostile
		}
		// A scan's picture counts what it saw when no standing
		// split speaks: the d-scan's ships, the local's pilots.
		switch {
		case newest.Kind == intelKindLabels[intelanalyze.KindClear]:
			row.Hostiles, row.Seen = 0, "Clear"
		case row.Hostiles > 0:
			row.Seen = humanize.Plural(row.Hostiles, "hostile")
		case comp.DScan != nil && comp.DScan.Ships > 0:
			row.Seen = humanize.Plural(comp.DScan.Ships, "ship")
		case comp.Local != nil && len(comp.Local.Pilots) > 0:
			row.Seen = humanize.Plural(len(comp.Local.Pilots), "pilot")
		default:
			row.Seen = "Hostiles"
		}
		row.Kind = newest.Kind
		if row.Kind == intelKindLabels[intelanalyze.KindClear] || row.Kind == intelKindLabels[intelanalyze.KindSighting] {
			row.Kind = "Report" // Seen says the rest
		}
		sys := names.system(r.SystemID)
		row.SystemName = sys.Name
		row.SecText, row.SecTier = secRound(sys.Security)
		if r.LastSystemID != r.SystemID {
			row.LastSystem = names.system(r.LastSystemID).Name
		}
		out = append(out, row)
	}
	return out
}

// workbenchDashboard is the workbench page's thread list, map and
// activity log for the reader, under the view its address says, with
// openThread (the open report's thread, 0 for none) marked.
func (app *Application) workbenchDashboard(ctx context.Context, id intelIdentity, q url.Values, openThread int64) *intelDashboardView {
	channels := app.accessibleChannels(ctx, id)
	pick := app.workbenchPick(ctx, q, channels)
	v := &intelDashboardView{Pick: pick, Scope: app.workbenchScope(ctx, channels, pick),
		Depth: 1, Channels: len(channels), RecentSec: int(dashRecent / time.Second),
		ThreadsURL: pick.href("/intel/workbench/threads"), FeedURL: pick.href("/intel/feed/reports"),
		Map: app.loadMapPageView(ctx), OpenThread: openThread}
	v.Map.IntelURL = pick.href("/map/intel.json")
	v.Threads = app.dashboardThreadsFor(ctx, pick.from(channels), pick.Systems, pick.Character, time.Now())
	v.Reports = app.feedReportsFor(ctx, id, pick.from(channels), pick.Systems, pick.Character, 0, intelFeedTop(), 1<<62, intelFeedPage)
	v.LastID = newestReport(v.Reports)
	return v
}

// reportThread is the thread a stored report's group stands in, 0
// when none is recorded.
func (app *Application) reportThread(ctx context.Context, groupID int64) int64 {
	if groupID <= 0 {
		return 0
	}
	tid, err := app.queries.GetIntelGroupThread(ctx, groupID)
	if err != nil {
		return 0
	}
	return tid
}

// handleIntelDashboard is GET /intel/workbench/: the workbench with
// the newest thread open beside the list, or with none when nothing is
// recent.
func (app *Application) handleIntelDashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := app.intelIdentity(ctx)
	dash := app.workbenchDashboard(ctx, id, r.URL.Query(), 0)
	dash.Depth = 0
	data := app.publicPage(ctx)
	if len(dash.Threads) > 0 {
		if rep, err := app.queries.GetIntelReportFull(ctx, dash.Threads[0].ReportID); err == nil {
			if c, ok := app.channelAccess(ctx, id, rep.ChannelID); ok {
				data.Workbench = app.buildWorkbench(ctx, rep, c, dash.Pick)
				dash.OpenThread = dash.Threads[0].ID
			}
		}
	}
	data.IntelDashboard = dash
	data.HeadMeta = app.HeadMeta(module.PageMeta{Title: "Intel Workbench", Description: "Recent intel across your channels, threaded by engagement, on the map.", CanonicalPath: "/intel/workbench/"})
	app.render(ctx, w, http.StatusOK, "intel_workbench.html", data)
}

// handleIntelThreads is GET /intel/workbench/threads: the list's entries,
// for its live poll, under the view its address says.
func (app *Application) handleIntelThreads(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	channels := app.accessibleChannels(ctx, app.intelIdentity(ctx))
	pick := app.workbenchPick(ctx, r.URL.Query(), channels)
	app.RenderFragment(w, "intel_workbench.html", "wbd-threads", &intelDashboardView{Pick: pick,
		Channels: len(channels), Threads: app.dashboardThreadsFor(ctx, pick.from(channels), pick.Systems, pick.Character, time.Now())})
}
