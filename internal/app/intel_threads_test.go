package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
)

// TestIntelThreads pins the thread rule: a group on a neighbouring
// system inside the window joins the thread, and one past the
// window, two jumps away, or in another channel founds its own.
func TestIntelThreads(t *testing.T) {
	f := seedGroupFixture(t)
	ctx := context.Background()
	conn := f.app.db
	for _, s := range []string{
		`INSERT INTO sde_systems (system_id, name, region_id, security) VALUES (30004761, 'Far Away', 10000060, -0.5) ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_system_jumps (from_system_id, to_system_id) VALUES (30004759, 30004760), (30004760, 30004759), (30004760, 30004761), (30004761, 30004760) ON CONFLICT DO NOTHING`,
	} {
		if _, err := conn.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	thread := func(reportID int64) int64 {
		t.Helper()
		tid, err := f.q.GetIntelGroupThread(ctx, f.groupOf(t, reportID))
		if err != nil {
			t.Fatal(err)
		}
		return tid
	}
	sabre := grpDScan([]scanCount{{ID: 22456, Name: "Sabre", Class: "Interdictor", N: 1, Grid: 1}})
	raw := "22456\tAlpha Sabre\tSabre\t-\n"

	r1 := f.postScanReport(t, f.chanA, grpSystem, "thrd00000001", sabre, raw, "Sabre in 1DQ1-A", f.base)
	if tid := thread(r1); tid != f.groupOf(t, r1) {
		t.Fatalf("the founder's thread is its group: %d", tid)
	}
	// One jump, ten minutes later: the same thread.
	r2 := f.postScanReport(t, f.chanA, grpSystem2, "thrd00000002", sabre, raw, "Sabre in GE-8JZ", f.base.Add(10*time.Minute))
	if thread(r2) != thread(r1) {
		t.Errorf("a neighbour inside the window: thread %d, want %d", thread(r2), thread(r1))
	}
	// Another jump on, from the second group: still the thread.
	r3 := f.postScanReport(t, f.chanA, 30004761, "thrd00000003", sabre, raw, "Sabre in Far Away", f.base.Add(20*time.Minute))
	if thread(r3) != thread(r1) {
		t.Errorf("following the gang one more jump: thread %d, want %d", thread(r3), thread(r1))
	}
	// Two jumps from the first system and past the window of
	// the others: its own.
	r4 := f.postScanReport(t, f.chanA, 30004761, "thrd00000004", sabre, raw, "Sabre in Far Away", f.base.Add(3*time.Hour))
	if thread(r4) == thread(r1) {
		t.Error("a group past the window joined the thread")
	}
	// Another channel never joins.
	r5 := f.postScanReport(t, f.chanB, grpSystem2, "thrd00000005", sabre, raw, "Sabre in GE-8JZ", f.base.Add(12*time.Minute))
	if thread(r5) == thread(r1) {
		t.Error("another channel's group joined the thread")
	}
}

// TestIntelDashboardRows: the dashboard reads one row per thread,
// by its newest report, with the systems it spans, and the page
// renders (rows or none) with the compact map.
func TestIntelDashboardRows(t *testing.T) {
	f := seedGroupFixture(t)
	ctx := context.Background()
	if _, err := f.app.db.ExecContext(ctx, `INSERT INTO sde_system_jumps (from_system_id, to_system_id) VALUES (30004759, 30004760), (30004760, 30004759) ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	sabre := grpDScan([]scanCount{{ID: 22456, Name: "Sabre", Class: "Interdictor", N: 1, Grid: 1}})
	raw := "22456\tAlpha Sabre\tSabre\t-\n"
	f.postScanReport(t, f.chanA, grpSystem, "dash00000001", sabre, raw, "Sabre in 1DQ1-A", now.Add(-20*time.Minute))
	r2 := f.postScanReport(t, f.chanA, grpSystem2, "dash00000002", sabre, raw, "Sabre in GE-8JZ", now.Add(-10*time.Minute))
	f.postScanReport(t, f.chanB, grpSystem, "dash00000003", sabre, raw, "Sabre in 1DQ1-A", now.Add(-5*time.Minute))

	chans := []accessChannel{{ListAccessibleChannelsRow: db.ListAccessibleChannelsRow{ID: f.chanA, Name: "Group A"}}}
	rows := f.app.dashboardThreads(ctx, chans, nil, time.Now())
	if len(rows) != 1 {
		t.Fatalf("rows: %+v, want one thread (channel B is not the reader's)", rows)
	}
	if rows[0].ReportID != r2 || rows[0].SystemName != "GE-8JZ" || rows[0].Systems != 2 || rows[0].ChName != "Group A" {
		t.Errorf("row: %+v, want the newest report on GE-8JZ, spanning 2 systems", rows[0])
	}
	if _, err := f.app.insertIntelReport(ctx, db.InsertIntelReportParams{ChannelID: f.chanA, SystemID: grpSystem2, AuthorUserID: f.ownerID, AuthorCharacterID: f.charID,
		Reporter: "Grp Scout", Text: "clear", Clear: true, Source: "form", SeenAt: now, CreatedAt: now}, false, nil); err != nil {
		t.Fatal(err)
	}
	if rows = f.app.dashboardThreads(ctx, chans, nil, time.Now()); len(rows) != 1 || rows[0].Seen != "Clear" || rows[0].Hostiles != 0 {
		t.Errorf("after a clear: %+v, want one thread that says so", rows)
	}

	req := httptest.NewRequest(http.MethodGet, "/intel/workbench/", nil)
	req.AddCookie(sessionCookie(t, f.app, f.ownerID, f.charID, "Group Owner"))
	rec := httptest.NewRecorder()
	f.app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("dashboard: status %d", rec.Code)
	}
	body := rec.Body.String()
	// The bare workbench opens the newest thread: its row marked,
	// its report broken down below, its figures first.
	for _, want := range []string{"data-wbd", "data-map-compact", "data-ch-feed", "/static/dashboard.js", `class="diritem on"`, `aria-label="At a glance"`, "/static/workbench.js"} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard page lacks %q", want)
		}
	}
}

// TestWorkbenchView: a narrowed workbench still finds a gang that has moved
// on, its links keep the view, a bare address shows everything, and so does a
// view of a channel the reader has lost.
func TestWorkbenchView(t *testing.T) {
	f := seedGroupFixture(t)
	if _, err := f.app.db.ExecContext(context.Background(), `INSERT INTO sde_system_jumps (from_system_id, to_system_id) VALUES (30004759, 30004760), (30004760, 30004759) ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	sabre := grpDScan([]scanCount{{ID: 22456, Name: "Sabre", Class: "Interdictor", N: 1, Grid: 1}})
	raw := "22456\tAlpha Sabre\tSabre\t-\n"
	first := f.postScanReport(t, f.chanA, grpSystem, "view00000001", sabre, raw, "Sabre in 1DQ1-A", now.Add(-20*time.Minute))
	last := f.postScanReport(t, f.chanA, grpSystem2, "view00000002", sabre, raw, "Sabre in GE-8JZ", now.Add(-10*time.Minute))

	cookie := sessionCookie(t, f.app, f.ownerID, f.charID, "Group Owner")
	page := func(what, search string, report int64) string {
		t.Helper()
		_, body := getPage(t, f.app, cookie, "/intel/workbench/"+search)
		if !strings.Contains(body, `href="/intel/workbench/`+module.IDString(report)+`/`+strings.ReplaceAll(search, "&", "&amp;")+`" data-l-step="in"`) {
			t.Errorf("%s: the list lacks report %d under %q", what, report, search)
		}
		return body
	}
	// post sends a form and returns where it leads.
	post := func(path string, form url.Values) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		f.app.Handler().ServeHTTP(rec, req)
		return rec.Header().Get("Location")
	}

	one := url.Values{"channel": {feedEvery}, "system": {module.IDString(grpSystem)}}
	search := "?" + one.Encode()
	page("everything", "", last)
	mustContain(t, "one system", page("one system", search, first), "last seen in GE-8JZ",
		`data-map-reports="/map/intel.json?channel=all&amp;system=30004759"`, "The list shows 1DQ1-A only.")
	if _, body := getPage(t, f.app, cookie, "/intel/workbench/?channel=999999"); !strings.Contains(body, `/intel/workbench/`+module.IDString(last)+`/"`) {
		t.Error("a view of a lost channel does not show everything")
	}

	for what, tc := range map[string]struct {
		form url.Values
		want string
	}{
		"the settings":     {url.Values{"add": {"1DQ1-A"}}, "/intel/workbench/" + search},
		"the quick list":   {url.Values{"view": {one.Encode()}}, "/intel/workbench/" + search},
		"clear on a phone": {url.Values{"clear": {"1"}, "report": {"7"}}, "/intel/workbench/7/"},
	} {
		if got := post("/intel/workbench/view", tc.form); got != tc.want {
			t.Errorf("%s leads to %q, want %q", what, got, tc.want)
		}
	}

	// Saved on the feed, a view is one of the workbench's choices.
	one.Set("name", "  Home   watch ")
	post("/intel/views", one)
	mustContain(t, "the quick list", page("saved", "", last), `<option value="channel=all&amp;system=30004759">Home watch: 1DQ1-A</option>`)
}
