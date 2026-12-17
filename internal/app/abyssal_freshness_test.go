package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
)

func TestAbyssalFamilyModelFingerprintIsolation(t *testing.T) {
	fpA1 := abyssalFamilyModelFingerprint("shield_booster", abyssalCorpusFP{comps: 100, sold: 5})
	fpA2 := abyssalFamilyModelFingerprint("shield_booster", abyssalCorpusFP{comps: 101, sold: 6})
	fpB1 := abyssalFamilyModelFingerprint("stasis_web", abyssalCorpusFP{comps: 100, sold: 5})

	if fpA1 == fpA2 {
		t.Fatalf("expected corpus change to change family fingerprint, both=%q", fpA1)
	}
	if fpA1 == fpB1 {
		t.Fatalf("expected distinct families with same counts to have distinct fingerprints, both=%q", fpA1)
	}
}

func TestAbyssalViewTriggerLimitsAndFreshness(t *testing.T) {
	prevTrust := trustCFConnectingIP.Swap(true)
	t.Cleanup(func() { trustCFConnectingIP.Store(prevTrust) })
	baseCtx := context.Background()
	app, conn, q := buildCorpTestApp(t, &openWindowTransport{})
	anonCtx, err := app.sessions.Load(baseCtx, "")
	if err != nil {
		t.Fatalf("load anon session: %v", err)
	}
	authCtx, err := app.sessions.Load(baseCtx, "")
	if err != nil {
		t.Fatalf("load auth session: %v", err)
	}
	app.sessions.Put(authCtx, sessionAuthenticated, true)
	now := time.Now().UTC().Truncate(time.Second)

	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(baseCtx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}

	// Seed family fit with current fingerprint "cur_fp_web".
	exec(`INSERT INTO abyssal_family_fit (family, comps, n_eff, holdout_n, sales_n, use_model, fitted_at, model_fingerprint)
		VALUES ('stasis_web', 100, 80, 20, 10, true, $1, 'cur_fp_web')`, now)

	// Seed items:
	// 8001: fresh (< 3h), stale fp -> must NOT queue.
	// 8002: old (6h), matches current fp -> must NOT queue.
	// 8003..8012: old (6h), stale fp -> eligible to queue.
	exec(`INSERT INTO abyssal_items (item_id, type_id, source_type_id, mutator_type_id, family, attributes, fetched_at, first_seen_at, last_seen_at, scored_at, model_fingerprint) VALUES
		(8001, 60001, 30001, 47735, 'stasis_web', '[]', $1, $1, $1, $2, 'old_fp'),
		(8002, 60001, 30001, 47735, 'stasis_web', '[]', $1, $1, $1, $3, 'cur_fp_web')`,
		now, now.Add(-1*time.Hour), now.Add(-6*time.Hour))

	for id := int64(8003); id <= 8012; id++ {
		exec(`INSERT INTO abyssal_items (item_id, type_id, source_type_id, mutator_type_id, family, attributes, fetched_at, first_seen_at, last_seen_at, scored_at, model_fingerprint)
			VALUES ($1, 60001, 30001, 47735, 'stasis_web', '[]', $2, $2, $2, $3, 'old_fp')`,
			id, now, now.Add(-6*time.Hour))
	}

	makeReq := func(ua, cfIP string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/items/abyssal/8003/", nil)
		r.RemoteAddr = "127.0.0.1:12345"
		if ua != "" {
			r.Header.Set("User-Agent", ua)
		}
		if cfIP != "" {
			r.Header.Set("CF-Connecting-IP", cfIP)
		}
		return r
	}

	// 1. Fresh item (< 3h) must not queue.
	abFresh, _ := q.GetAbyssalItem(baseCtx, 8001)
	if app.RequestAbyssalRescore(anonCtx, makeReq("Mozilla/5.0", "203.0.113.10"), abFresh) {
		t.Error("item scored < 3h ago must not queue")
	}

	// 2. Old item already matching current family fingerprint must not queue.
	abCurrent, _ := q.GetAbyssalItem(baseCtx, 8002)
	if app.RequestAbyssalRescore(anonCtx, makeReq("Mozilla/5.0", "203.0.113.10"), abCurrent) {
		t.Error("item with current family fingerprint must not queue")
	}

	// 3. Allowed crawler must short-circuit without queuing or consuming anon bucket.
	ab3, _ := q.GetAbyssalItem(baseCtx, 8003)
	botReq := makeReq("Googlebot/2.1 (+http://www.google.com/bot.html)", "203.0.113.10")
	if app.RequestAbyssalRescore(anonCtx, botReq, ab3) {
		t.Error("crawler must not trigger repricing")
	}
	botCtxReq := makeReq("Mozilla/5.0", "203.0.113.10")
	if app.RequestAbyssalRescore(withBotRequest(anonCtx), botCtxReq, ab3) {
		t.Error("isBotRequest(ctx) must not trigger repricing")
	}

	// 4. Anonymous user hits isolated view-trigger burst limit (6) without affecting anonPageThrottle.
	pages, _ := app.anonThrottles()
	queuedCount := 0
	for id := int64(8003); id <= 8010; id++ {
		ab, err := q.GetAbyssalItem(baseCtx, id)
		if err != nil {
			t.Fatalf("get %d: %v", id, err)
		}
		if app.RequestAbyssalRescore(anonCtx, makeReq("Mozilla/5.0", "203.0.113.10"), ab) {
			queuedCount++
		}
	}
	if queuedCount != anonAbyssalViewBurst {
		t.Errorf("anonymous view trigger queued %d items, want burst cap %d", queuedCount, anonAbyssalViewBurst)
	}
	// Verify anonPageThrottle was untouched for this IP.
	if ok, _ := pages.peek("203.0.113.10"); !ok {
		t.Error("view-trigger rate limit affected anonPageThrottle")
	}

	// 5. Logged-in user is NOT rate-limited even from the exhausted anonymous IP.
	abAuthed, err := q.GetAbyssalItem(baseCtx, 8010)
	if err != nil {
		t.Fatalf("get 8010: %v", err)
	}
	if !app.RequestAbyssalRescore(authCtx, makeReq("Mozilla/5.0", "203.0.113.10"), abAuthed) {
		t.Error("logged-in user should not be rate-limited on view trigger")
	}

	// 6. High-priority view-triggered items surface in ListAbyssalItemsDueScoring.
	due, err := q.ListAbyssalItemsDueScoring(baseCtx, db.ListAbyssalItemsDueScoringParams{
		Cutoff:          now.Add(-abyssalRescoreAge),
		InventoryCutoff: now.Add(-abyssalInventoryRescoreAge),
		MaxRows:         20,
	})
	if err != nil {
		t.Fatalf("ListAbyssalItemsDueScoring: %v", err)
	}
	wantQueued := anonAbyssalViewBurst + 1
	if len(due) != wantQueued {
		t.Errorf("due count = %d, want %d view-queued items", len(due), wantQueued)
	}

	// 7. Off-market rolling refresh selects oldest items first even when model_fingerprint
	// already matches (so moving ladder prices and calibration inputs never go stale).
	exec(`UPDATE abyssal_items SET scored_at = $1, model_fingerprint = 'cur_fp_web' WHERE item_id = 8011`, now.Add(-40*24*time.Hour))
	exec(`UPDATE abyssal_items SET scored_at = $1 WHERE item_id = 8012`, now.Add(-10*24*time.Hour))
	offDue, err := q.ListAbyssalOffMarketDueScoring(baseCtx, db.ListAbyssalOffMarketDueScoringParams{
		Cutoff:  now.Add(-24 * time.Hour),
		MaxRows: 5,
	})
	if err != nil {
		t.Fatalf("ListAbyssalOffMarketDueScoring: %v", err)
	}
	if len(offDue) < 2 || offDue[0].ItemID != 8011 || offDue[1].ItemID != 8012 {
		t.Errorf("off-market due order = %+v, want 8011 (40d, matching fp) then 8012 (10d)", offDue)
	}

	counts, err := q.GetAbyssalOffMarketAgeCounts(baseCtx, now)
	if err != nil {
		t.Fatalf("GetAbyssalOffMarketAgeCounts: %v", err)
	}
	if counts.Over30d != 1 || counts.Age7dTo30d != 1 || counts.ViewQueued != int64(wantQueued) {
		t.Errorf("off-market age counts = %+v, want Over30d=1 Age7dTo30d=1 ViewQueued=%d", counts, wantQueued)
	}
}
