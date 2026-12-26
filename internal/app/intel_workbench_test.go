package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/scan"
)

// wbFailTransport answers every request with a 500: posting a
// report reads stored rows only and must never reach it.
type wbFailTransport struct{}

func (wbFailTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusInternalServerError,
		Header: http.Header{"Retry-After": []string{"0"}},
		Body:   io.NopCloser(strings.NewReader(`{"error":"must not be called"}`))}, nil
}

// TestWorkbenchPasteBoxEquivalence pins what the paste box sends:
// one text with a d-scan and a local list in it, in any layout. A
// blank line between the two and a newline at the end (channel B)
// land the same report and the same stored reading as the bare join
// (channel A).
func TestWorkbenchPasteBoxEquivalence(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, wbFailTransport{})
	ctx := context.Background()
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("seed %q: %v", stmt, err)
		}
	}
	exec(`INSERT INTO sde_systems (system_id, name, region_id, security) VALUES (30004759, '1DQ1-A', 10000060, -0.38) ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_categories (category_id, name) VALUES (6, 'Ship'), (22, 'Deployable') ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_groups (group_id, name, category_id) VALUES (420, 'Interdictor', 6), (832, 'Logistics', 6), (9991, 'Mobile Warp Disruptor', 22) ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published, description) VALUES
		(22456, 'Sabre', 420, 0, 1, ''), (11987, 'Guardian', 832, 0, 1, ''), (17967, 'Mobile Warp Disruptor', 9991, 0, 1, '') ON CONFLICT DO NOTHING`)

	owner, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seedCharacter(t, q, owner.ID, 90000401, "Wb Owner")
	cookie := sessionCookie(t, app, owner.ID, 90000401, "Wb Owner")
	send := func(path string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		return rec
	}
	channelIDs := func() []int64 {
		t.Helper()
		chans, err := q.ListAccessibleChannels(ctx, db.ListAccessibleChannelsParams{UserID: owner.ID, CharacterIds: []int64{}, CorporationIds: []int64{}, AllianceIds: []int64{}, GroupIds: []int64{}})
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]int64, len(chans))
		for i, c := range chans {
			ids[i] = c.ID
		}
		return ids
	}
	send("/intel/channels/create", url.Values{"name": {"Wb Eq A"}})
	send("/intel/channels/create", url.Values{"name": {"Wb Eq B"}})
	ids := channelIDs()
	if len(ids) != 2 {
		t.Fatalf("channels: %v", ids)
	}

	dscan := "22456\tAlpha Sabre\tSabre\t850 m\n" +
		"22456\tBeta Sabre\tSabre\t12 km\n" +
		"11987\tLogi One\tGuardian\t9 km\n" +
		"17967\tGate Bubble\tMobile Warp Disruptor\t-"
	local := "Wb Pilot One\nWb Pilot Two"
	post := func(channelID int64, text string) (int64, reportView) {
		t.Helper()
		base := "/intel/channels/" + strconv.FormatInt(channelID, 10) + "/"
		rec := send(base+"report", url.Values{"text": {text}, "system_id": {"30004759"}})
		if rec.Code != http.StatusOK {
			t.Fatalf("POST report: %d %s", rec.Code, rec.Body.String())
		}
		var reply struct {
			OK       bool  `json:"ok"`
			ReportID int64 `json:"reportId"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || !reply.OK || reply.ReportID == 0 {
			t.Fatalf("POST report reply: %v %s", err, rec.Body.String())
		}
		_, body := getPage(t, app, cookie, base+"feed.json")
		var feed struct{ Reports []reportView }
		if err := json.Unmarshal([]byte(body), &feed); err != nil || len(feed.Reports) != 1 {
			t.Fatalf("feed after one post: %v %s", err, body)
		}
		return reply.ReportID, feed.Reports[0]
	}

	// The two boxes' join, then the one box's paste of the same
	// content: the reports must be the same report.
	idA, repA := post(ids[0], dscan+"\n"+local)
	idB, repB := post(ids[1], dscan+"\n\n"+local+"\n")
	if idA == idB {
		t.Fatalf("the two posts are one report (%d): the channels were not kept apart", idA)
	}
	if repA.Text != repB.Text || repA.Source != repB.Source || repA.SystemName != repB.SystemName {
		t.Errorf("reports differ:\nA %+v\nB %+v", repA, repB)
	}
	if !strings.Contains(repA.Text, "Sabre") {
		t.Errorf("the combined paste's report is not the scan reading's sentence: %q", repA.Text)
	}
	reading := func(scanID string) scanResult {
		t.Helper()
		row, err := q.GetScan(ctx, scanID)
		if err != nil {
			t.Fatal(err)
		}
		var res scanResult
		if err := json.Unmarshal([]byte(row.Result), &res); err != nil {
			t.Fatal(err)
		}
		return res
	}
	resA, resB := reading(repA.ScanID), reading(repB.ScanID)
	if !reflect.DeepEqual(resA, resB) {
		t.Errorf("readings differ:\nA %+v\nB %+v", resA, resB)
	}
	if resA.Kind != scan.KindDScan || resA.DScan == nil || len(resA.DScan.Types) != 2 {
		t.Errorf("the combined paste's reading: kind %q, types %+v", resA.Kind, resA.DScan)
	}
}
