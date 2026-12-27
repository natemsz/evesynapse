package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

// TestIntelChannels: a channel is its owner's alone until granted; a
// corporation grant lets its members read, and post once it says so;
// an alliance grant reaches a member corporation through its record.
// Reports come from the form and from pasted chat lines, show in the
// feed and on the map's intel feed, and only the owner manages access.
func TestIntelChannels(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, emptyESI{})
	ctx := context.Background()
	if _, err := conn.ExecContext(ctx, `INSERT INTO sde_systems (system_id, name, region_id, security) VALUES
		(30000142, 'Jita', 10000002, 0.946), (30004759, '1DQ1-A', 10000060, -0.38) ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	const corp, otherCorp, alliance = int64(98000101), int64(98000102), int64(99000101)
	member := func(charID int64, name string, corpID int64) (int64, *http.Cookie) {
		u, err := q.CreateUser(ctx)
		if err != nil {
			t.Fatal(err)
		}
		seedCharacter(t, q, u.ID, charID, name)
		if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{CharacterID: charID, CorporationID: corpID, UpdatedAt: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
		return u.ID, sessionCookie(t, app, u.ID, charID, name)
	}
	ownerID, owner := member(90000101, "Channel Owner", corp)
	_, mate := member(90000102, "Corp Mate", corp)
	_, stranger := member(90000103, "Other Pilot", otherCorp)

	send := func(c *http.Cookie, path string, form url.Values, script bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if script {
			req.Header.Set("X-Requested-With", "XMLHttpRequest")
		}
		req.AddCookie(c)
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		return rec
	}
	send(owner, "/intel/channels/create", url.Values{"name": {"Home intel"}}, false)
	chans, err := q.ListAccessibleChannels(ctx, db.ListAccessibleChannelsParams{UserID: ownerID, CharacterIds: []int64{}, CorporationIds: []int64{}, AllianceIds: []int64{}, GroupIds: []int64{}})
	if err != nil || len(chans) != 1 || !chans[0].CanPost {
		t.Fatalf("the owner's channel: %+v %v", chans, err)
	}
	base := "/intel/channels/" + strconv.FormatInt(chans[0].ID, 10) + "/"

	if code, _ := getPage(t, app, mate, base); code != http.StatusNotFound {
		t.Fatalf("an ungranted corp mate sees the channel: %d", code)
	}
	grant := func(kind string, target int64, post bool) {
		t.Helper()
		if err := q.UpsertIntelChannelGrant(ctx, db.UpsertIntelChannelGrantParams{ChannelID: chans[0].ID, Kind: kind, TargetID: target, CanPost: post, CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	grant("corporation", corp, false)
	if code, body := getPage(t, app, mate, base); code != http.StatusOK || strings.Contains(body, `action="`+base+`report"`) {
		t.Fatalf("a read-only member reads without the report form: %d", code)
	}
	if rec := send(mate, base+"report", url.Values{"system": {"Jita"}, "hostiles": {"3"}}, true); rec.Code != http.StatusForbidden {
		t.Fatalf("a read-only member posted: %d %s", rec.Code, rec.Body.String())
	}
	grant("corporation", corp, true)
	if rec := send(mate, base+"report", url.Values{"system": {"jita"}, "hostiles": {"3"}, "text": {"Bad Guy"}}, true); rec.Code != http.StatusOK {
		t.Fatalf("a posting member's report: %d %s", rec.Code, rec.Body.String())
	}
	if rec := send(mate, base+"report", url.Values{"system": {"Nowhere"}}, true); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("a report needs a real system: %d", rec.Code)
	}
	lines := "[ 11:20:05 ] Scout > 1DQ1-A  Hostile One +2\nScout > 1dq1-a clr\nScout > hello\n"
	if rec := send(owner, base+"report", url.Values{"lines": {lines}}, true); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"posted":2`) {
		t.Fatalf("pasted lines: %d %s", rec.Code, rec.Body.String())
	}

	if _, body := getPage(t, app, owner, base+"reports?after=0"); strings.Count(body, "<li ") != 3 {
		t.Errorf("the page's look for new reports: %s", body)
	}
	if code, _ := getPage(t, app, stranger, base+"reports?after=0"); code != http.StatusNotFound {
		t.Errorf("a stranger asks for the channel's reports: %d", code)
	}
	feed := app.channelReports(ctx, app.intelIdentityFor(ctx, ownerID, 0), chans[0].ID, 0, intelFeedTop(), 1<<62, intelFeedPage)
	if len(feed) != 3 {
		t.Fatalf("the channel's reports: %+v", feed)
	}
	bySource := map[string][]reportView{}
	for _, r := range feed {
		bySource[r.Source] = append(bySource[r.Source], r)
	}
	if f := bySource["scan"]; len(f) != 1 || f[0].SystemName != "Jita" || f[0].Hostiles != 3 || f[0].Reporter != "Corp Mate" || f[0].Text != "1 in local: 0 hostiles, 0 friendly, 1 neutral, no scan attached, ships unknown." {
		t.Errorf("the form report: %+v", f)
	}
	if c := bySource["chat"]; len(c) != 2 || c[1].Reporter != "Scout" || c[1].Hostiles != 2 || c[1].At >= c[0].At {
		t.Errorf("the pasted lines, the timestamped one seen earlier and listed after: %+v", c)
	}
	for i := 1; i < len(feed); i++ {
		if feed[i].At > feed[i-1].At {
			t.Errorf("the feed runs latest seen first")
		}
	}

	intel := func(c *http.Cookie) (channels, reports int) {
		t.Helper()
		var d struct {
			Channels []json.RawMessage
			Reports  []json.RawMessage
		}
		_, body := getPage(t, app, c, "/map/intel.json")
		if err := json.Unmarshal([]byte(body), &d); err != nil {
			t.Fatalf("intel.json: %v %s", err, body)
		}
		return len(d.Channels), len(d.Reports)
	}
	if c, r := intel(mate); c != 1 || r < 2 {
		t.Errorf("the mate's map intel: %d channels, %d reports", c, r)
	}
	if c, r := intel(stranger); c != 0 || r != 0 {
		t.Errorf("a stranger's map intel: %d channels, %d reports", c, r)
	}

	// An alliance grant reaches the stranger's corporation through its record.
	payload, _ := json.Marshal(module.CorporationRecordPayload{Corp: esi.Corporation{Name: "Other", AllianceID: alliance}})
	if err := q.SetCorporationRecord(ctx, db.SetCorporationRecordParams{CorporationID: otherCorp, Payload: string(payload), State: module.OrgStateReady, FetchedAt: module.TimeSet(time.Now())}); err != nil {
		t.Fatal(err)
	}
	grant("alliance", alliance, false)
	if c, _ := intel(stranger); c != 1 {
		t.Errorf("an alliance grant: the member corporation's pilot sees %d channels", c)
	}

	// Only the owner manages access.
	send(mate, base+"grants/remove", url.Values{"kind": {"alliance"}, "target": {strconv.FormatInt(alliance, 10)}}, false)
	if c, _ := intel(stranger); c != 1 {
		t.Errorf("a member removed a grant")
	}
	send(owner, base+"grants/remove", url.Values{"kind": {"alliance"}, "target": {strconv.FormatInt(alliance, 10)}}, false)
	if c, _ := intel(stranger); c != 0 {
		t.Errorf("the owner's removal did not take")
	}
}

// TestIntelFeedAccess: the cross-channel feed gathers only the
// channels its reader can reach, each report naming its channel; a
// channel nobody granted stays out of it entirely, and the page
// itself needs a signed-in account.
func TestIntelFeedAccess(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, emptyESI{})
	ctx := context.Background()
	if _, err := conn.ExecContext(ctx, `INSERT INTO sde_systems (system_id, name, region_id, security) VALUES
		(30000142, 'Jita', 10000002, 0.946), (30004759, '1DQ1-A', 10000060, -0.38) ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	const corp, otherCorp = int64(98000101), int64(98000102)
	member := func(charID int64, name string, corpID int64) (int64, *http.Cookie) {
		u, err := q.CreateUser(ctx)
		if err != nil {
			t.Fatal(err)
		}
		seedCharacter(t, q, u.ID, charID, name)
		if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{CharacterID: charID, CorporationID: corpID, UpdatedAt: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
		return u.ID, sessionCookie(t, app, u.ID, charID, name)
	}
	ownerID, owner := member(90000101, "Channel Owner", corp)
	_, mate := member(90000102, "Corp Mate", corp)
	_, stranger := member(90000103, "Other Pilot", otherCorp)

	send := func(c *http.Cookie, path string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		req.AddCookie(c)
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		return rec
	}
	send(owner, "/intel/channels/create", url.Values{"name": {"Home intel"}})
	send(owner, "/intel/channels/create", url.Values{"name": {"Secret intel"}})
	chans, err := q.ListAccessibleChannels(ctx, db.ListAccessibleChannelsParams{UserID: ownerID, CharacterIds: []int64{}, CorporationIds: []int64{}, AllianceIds: []int64{}, GroupIds: []int64{}})
	if err != nil || len(chans) != 2 {
		t.Fatalf("the owner's channels: %+v %v", chans, err)
	}
	byName := map[string]int64{}
	for _, c := range chans {
		byName[c.Name] = c.ID
	}
	if err := q.UpsertIntelChannelGrant(ctx, db.UpsertIntelChannelGrantParams{ChannelID: byName["Home intel"], Kind: "corporation", TargetID: corp, CanPost: true, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	report := func(c *http.Cookie, channelID int64, text string) {
		t.Helper()
		path := "/intel/channels/" + strconv.FormatInt(channelID, 10) + "/report"
		if rec := send(c, path, url.Values{"system": {"Jita"}, "text": {text}}); rec.Code != http.StatusOK {
			t.Fatalf("report %q: %d %s", text, rec.Code, rec.Body.String())
		}
	}
	report(owner, byName["Home intel"], "Home Guy")
	report(owner, byName["Secret intel"], "Secret Guy")

	home, secret := "channel="+strconv.FormatInt(byName["Home intel"], 10), "channel="+strconv.FormatInt(byName["Secret intel"], 10)
	for _, tc := range []struct {
		who          string
		c            *http.Cookie
		picks        string
		home, secret int
	}{
		{"the mate", mate, "", 1, 0},
		{"the mate, naming the channel nobody shared", mate, secret, 0, 0},
		{"a stranger", stranger, home, 0, 0},
		{"the owner", owner, "", 1, 1},
		{"the owner, one channel picked", owner, home, 1, 0},
		{"the owner, a system without reports", owner, "system=1DQ1-A", 0, 0},
		{"the owner, the system and a channel", owner, "system=30000142&" + secret, 0, 1},
	} {
		_, body := getPage(t, app, tc.c, "/intel/feed/reports?after=0&"+tc.picks)
		if h, s := strings.Count(body, ">Home intel</a>"), strings.Count(body, ">Secret intel</a>"); h != tc.home || s != tc.secret {
			t.Errorf("%s: %d reports from the shared channel and %d from the secret one, want %d and %d", tc.who, h, s, tc.home, tc.secret)
		}
	}
	// Naming a channel they cannot read leaves their next visit alone.
	if _, body := getPage(t, app, mate, "/intel/feed/?"+secret); strings.Contains(body, ">Home intel</a>") {
		t.Errorf("the mate's feed of a channel nobody shared shows their other channels' reports")
	}
	if code, body := getPage(t, app, mate, "/intel/feed/"); code != http.StatusOK || !strings.Contains(body, "1 in local: 0 hostiles, 0 friendly, 0 neutral, 1 unresolved, no scan attached, ships unknown.") || strings.Contains(body, "Secret Guy") || !strings.Contains(body, "section-tabs") {
		t.Errorf("the mate's feed page: %d, shows the granted channel's report only, under the intel section tabs", code)
	}
	// A channel picked stays picked on the next visit, also after naming one
	// that is not there, until all are again.
	for _, tc := range []struct {
		picks string
		want  bool
	}{{"", true}, {"?" + home, false}, {"", false}, {"?channel=999999", false}, {"", false}, {"?channel=all", true}, {"", true}} {
		if _, body := getPage(t, app, owner, "/intel/feed/"+tc.picks); strings.Contains(body, ">Secret intel</a>") != tc.want {
			t.Errorf("the owner's feed at %q: the other channel shows is %v, want %v", tc.picks, !tc.want, tc.want)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/intel/feed/", nil)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Errorf("the feed page signed out: %d, want the sign-in redirect", rec.Code)
	}
}

// TestHomeRadarShowsOnlyIntelTheFeedShows: the Radar widget lists
// intel about a pilot's system only from channels the account can
// read, as the feed's sentence and never the raw paste.
func TestHomeRadarShowsOnlyIntelTheFeedShows(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, emptyESI{})
	ctx := context.Background()
	if _, err := conn.ExecContext(ctx, `INSERT INTO sde_systems (system_id, name, region_id, security) VALUES
		(30000142, 'Jita', 10000002, 0.946) ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	const corp = int64(98000101)
	member := func(charID int64, name string) (int64, *http.Cookie) {
		u, err := q.CreateUser(ctx)
		if err != nil {
			t.Fatal(err)
		}
		seedCharacter(t, q, u.ID, charID, name)
		if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{CharacterID: charID, CorporationID: corp, UpdatedAt: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
		seedSnapshot(t, q, charID, esi.SnapLocation, esi.Location{SolarSystemID: 30000142})
		if _, err := conn.ExecContext(ctx, `UPDATE users SET home_layout = '[{"id":"local","w":2,"h":2}]' WHERE id = $1`, u.ID); err != nil {
			t.Fatal(err)
		}
		return u.ID, sessionCookie(t, app, u.ID, charID, name)
	}
	ownerID, owner := member(90000101, "Channel Owner")
	_, mate := member(90000102, "Corp Mate")
	for _, name := range []string{"Home intel", "Secret intel"} {
		req := httptest.NewRequest(http.MethodPost, "/intel/channels/create", strings.NewReader(url.Values{"name": {name}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		req.AddCookie(owner)
		app.Handler().ServeHTTP(httptest.NewRecorder(), req)
	}
	chans, err := q.ListAccessibleChannels(ctx, db.ListAccessibleChannelsParams{UserID: ownerID, CharacterIds: []int64{}, CorporationIds: []int64{}, AllianceIds: []int64{}, GroupIds: []int64{}})
	if err != nil || len(chans) != 2 {
		t.Fatalf("the owner's channels: %+v %v", chans, err)
	}
	for _, c := range chans {
		if c.Name == "Home intel" {
			if err := q.UpsertIntelChannelGrant(ctx, db.UpsertIntelChannelGrantParams{ChannelID: c.ID, Kind: "corporation", TargetID: corp, CreatedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
		}
		req := httptest.NewRequest(http.MethodPost, "/intel/channels/"+strconv.FormatInt(c.ID, 10)+"/report",
			strings.NewReader(url.Values{"system": {"Jita"}, "text": {strings.Fields(c.Name)[0] + " Guy"}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		req.AddCookie(owner)
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("report to %s: %d %s", c.Name, rec.Code, rec.Body.String())
		}
	}
	_, body := getPage(t, app, mate, "/home/widget/local")
	if !strings.Contains(body, "Home intel") || !strings.Contains(body, "1 in local") {
		t.Errorf("the mate's widget leaves out the granted channel's report on their system: %s", body)
	}
	if strings.Contains(body, "Secret intel") {
		t.Error("the mate's widget shows a report from a channel the feed hides from them")
	}
	if strings.Contains(body, "Home Guy") {
		t.Error("the widget shows the raw paste instead of the report's sentence")
	}
	if _, body := getPage(t, app, owner, "/home/widget/local"); !strings.Contains(body, "Secret intel") {
		t.Error("the owner's widget leaves out their own channel's report")
	}
}
