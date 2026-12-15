package app

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// TestAbyssalWatchAlertsAndSettings verifies watching a rolled item
// from its page, managing it in Settings, and receiving at most one
// digest alert per watch per day when matching contracts appear.
func TestAbyssalWatchAlertsAndSettings(t *testing.T) {
	f := newNotifyFixture(t)
	now := notifyT0
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := f.app.pool.Exec(f.ctx, q, args...); err != nil {
			t.Fatalf("seed %q: %v", q, err)
		}
	}
	exec(`INSERT INTO sde_types (type_id, name) VALUES (60001, 'Abyssal 50MN Microwarpdrive'), (30001, '50MN Microwarpdrive II'), (47735, 'Gravid 50MN Mutaplasmid') ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO abyssal_items (item_id, type_id, source_type_id, mutator_type_id, created_by,
		attributes, fetched_at, first_seen_at, last_seen_at,
		family, score, percentiles, derived_stats, est_value, est_basis, est_scope, est_comps, premium_mult, scored_at)
		VALUES
		(900001, 60001, 30001, 47735, 9001, '[]', $1, $1, $1, 'mwd', 0.84, '{"64":0.80,"6":0.60}', '[]', 200000000, 'corpus', 'module', 8, 1, $1),
		(900002, 60001, 30001, 47735, 9001, '[]', $1, $1, $1, 'mwd', 0.82, '{"64":0.76,"6":0.64}', '[]', 195000000, 'corpus', 'module', 8, 1, $1),
		(900003, 60001, 30001, 47735, 9001, '[]', $1, $1, $1, 'mwd', 0.30, '{"64":0.20,"6":0.60}', '[]', 50000000, 'corpus', 'module', 8, 1, $1),
		(900004, 60001, 30001, 47735, 9001, '[]', $1, $1, $1, 'mwd', 0.85, '{"64":0.84,"6":0.58}', '[]', 210000000, 'corpus', 'module', 8, 1, $1)`, now)

	cookie := sessionCookie(t, f.app, f.userID, f.ch.CharacterID, "Watcher")
	postRedir := func(path string, vals url.Values) (int, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		f.app.Handler().ServeHTTP(rec, req)
		return rec.Code, rec.Header().Get("Location")
	}

	// Watch item 900001 via POST /items/abyssal/900001/watch.
	code, loc := postRedir("/items/abyssal/900001/watch", url.Values{})
	if code != http.StatusSeeOther || loc != "/items/abyssal/900001/" {
		t.Fatalf("watch POST = %d (%q), want 303 to item page", code, loc)
	}
	code, itemBody := getPage(t, f.app, cookie, "/items/abyssal/900001/")
	if code != http.StatusOK {
		t.Fatalf("GET item page = %d", code)
	}
	mustContain(t, "watched item page", itemBody, "Watching (±10%)", "/settings#abyssal-watches")

	code, settingsBody := getPage(t, f.app, cookie, "/settings")
	if code != http.StatusOK {
		t.Fatalf("GET settings = %d", code)
	}
	mustContain(t, "settings abyssal watches", settingsBody,
		"Abyssal roll alerts",
		"Watched abyssal rolls",
		"Abyssal 50MN Microwarpdrive (Roll 84 / 100)",
		"Within 10% on all stats")

	// Baseline pass with no matching contracts: 0 alerts.
	if n := f.pass(now); n != 0 {
		t.Fatalf("empty market alerted %d times: %q", n, f.titles())
	}

	// Non-matching roll (900003, attr 64 at 20% vs 80% target) listed: 0 alerts.
	addContract := func(cid, itemID int64, price float64, issued, expired time.Time) {
		exec(`INSERT INTO pub_contracts (contract_id, region_id, type, issuer_id, issuer_corporation_id,
			title, price, buyout, reward, collateral, volume, start_location_id, end_location_id,
			date_issued, date_expired, days_to_complete, items_state, last_cycle, first_seen, last_seen)
			VALUES ($1, 10000002, 'item_exchange', 9001, 9801, 'Roll', $2, 0, 0, 0, 0, 60003760, 0, $3, $4, 1, 'stored', 1, $3, $3)`,
			cid, price, issued, expired)
		exec(`INSERT INTO pub_contract_items (record_id, contract_id, type_id, item_id, quantity, is_included)
			VALUES ($1, $2, 60001, $3, 1, true)`, cid, cid, itemID)
	}
	addContract(91001, 900003, 45000000, now, now.Add(7*24*time.Hour))
	if n := f.pass(now.Add(time.Minute)); n != 0 {
		t.Fatalf("out-of-band roll alerted %d times: %q", n, f.titles())
	}

	// Similar roll (900002, within 10% on all stats) listed: 1 alert.
	addContract(91002, 900002, 185000000, now, now.Add(7*24*time.Hour))
	if n := f.pass(now.Add(2 * time.Minute)); n != 1 {
		t.Fatalf("first similar match = %d alerts, want 1; titles=%q", n, f.titles())
	}
	if got := f.titles()[0]; !strings.Contains(got, "Abyssal 50MN Microwarpdrive") {
		t.Fatalf("unexpected alert title: %q", got)
	}

	// Another matching roll within the same 24h window: suppressed by daily digest cooldown.
	addContract(91003, 900004, 190000000, now.Add(time.Hour), now.Add(7*24*time.Hour))
	if n := f.pass(now.Add(2 * time.Hour)); n != 0 {
		t.Fatalf("second match within 24h = %d alerts, want 0", n)
	}

	// After 24h, the new contract (91003) was not in last_match_ids -> alerts once.
	if n := f.pass(now.Add(25 * time.Hour)); n != 1 {
		t.Fatalf("new match after 24h = %d alerts, want 1", n)
	}
	// Passing again after another 25h with no new contracts -> 0 alerts.
	if n := f.pass(now.Add(50 * time.Hour)); n != 0 {
		t.Fatalf("already-seen contracts re-alerted: %d", n)
	}

	// Removing the watch clears it from the item page.
	code, _ = postRedir("/items/abyssal/900001/watch", url.Values{"action": {"remove"}})
	if code != http.StatusSeeOther {
		t.Fatalf("unwatch POST = %d", code)
	}
	_, itemBody = getPage(t, f.app, cookie, "/items/abyssal/900001/")
	mustContain(t, "unwatched item page", itemBody, "Watch for similar (±10%)")
}
