package app

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
)

func TestAdaptiveLanesUser107AloneNeverScalesUp(t *testing.T) {
	var ctrl adaptiveLaneController
	in := adaptiveLaneInput{
		MinLanes:       defaultWorkerLanes,
		MaxLanes:       defaultWorkerLanesMax,
		DueChars:       9,
		DueUsers:       1, // User 107 alone with 9 heavy alts
		OverdueUsers:   1,
		OverdueMax:     8 * time.Minute,
		PoolMaxConns:   20,
		PoolInUse:      2,
		ESIErrorKnown:  true,
		ESIErrorRemain: 100,
	}
	for cycle := 1; cycle <= 6; cycle++ {
		got := ctrl.evaluate(in)
		if got != defaultWorkerLanes {
			t.Fatalf("cycle %d: single heavy user scaled to %d lanes, want %d", cycle, got, defaultWorkerLanes)
		}
	}
}

func TestAdaptiveLanesMultiUserHysteresisAndCooldown(t *testing.T) {
	var ctrl adaptiveLaneController

	backlogged := adaptiveLaneInput{
		MinLanes:       defaultWorkerLanes,
		MaxLanes:       defaultWorkerLanesMax,
		DueChars:       15, // User 107 (9 alts) + 6 normal users
		DueUsers:       7,
		OverdueUsers:   7,
		OverdueMax:     3 * time.Minute,
		PoolMaxConns:   20,
		PoolInUse:      2,
		ESIErrorKnown:  true,
		ESIErrorRemain: 100,
	}
	clear := adaptiveLaneInput{
		MinLanes:       defaultWorkerLanes,
		MaxLanes:       defaultWorkerLanesMax,
		DueChars:       2,
		DueUsers:       1,
		OverdueUsers:   0,
		OverdueMax:     0,
		PoolMaxConns:   20,
		PoolInUse:      2,
		ESIErrorKnown:  true,
		ESIErrorRemain: 100,
	}

	// Scale up: requires 2 consecutive backlogged cycles per +2 step (4 -> 6 -> 8).
	wantUp := []int{4, 6, 6, 8}
	for i, want := range wantUp {
		if got := ctrl.evaluate(backlogged); got != want {
			t.Fatalf("scale-up cycle %d: got %d lanes, want %d", i+1, got, want)
		}
	}

	// Single clear cycle must NOT drop lanes or cause oscillation when backlog returns.
	if got := ctrl.evaluate(clear); got != 8 {
		t.Fatalf("single clear cycle: got %d lanes, want 8 (no oscillation)", got)
	}
	if got := ctrl.evaluate(backlogged); got != 8 {
		t.Fatalf("backlog return after single clear cycle: got %d lanes, want 8", got)
	}

	// Scale down: requires 3 consecutive clear cycles per -2 step (8 -> 6 -> 4).
	wantDown := []int{8, 8, 6, 6, 6, 4}
	for i, want := range wantDown {
		if got := ctrl.evaluate(clear); got != want {
			t.Fatalf("scale-down cycle %d: got %d lanes, want %d", i+1, got, want)
		}
	}

	// Floor stays at minLanes.
	if got := ctrl.evaluate(clear); got != 4 {
		t.Fatalf("floor cycle: got %d lanes, want 4", got)
	}
}

func TestAdaptiveLanesImmediateSafetyBackoff(t *testing.T) {
	rampToEight := func(t *testing.T) *adaptiveLaneController {
		t.Helper()
		var ctrl adaptiveLaneController
		in := adaptiveLaneInput{
			MinLanes:       defaultWorkerLanes,
			MaxLanes:       defaultWorkerLanesMax,
			DueChars:       15,
			DueUsers:       7,
			OverdueUsers:   7,
			OverdueMax:     5 * time.Minute,
			PoolMaxConns:   24,
			PoolInUse:      2,
			ESIErrorKnown:  true,
			ESIErrorRemain: 100,
		}
		var got int
		for i := 0; i < 4; i++ {
			got = ctrl.evaluate(in)
		}
		if got != 8 {
			t.Fatalf("ramped lanes = %d, want 8", got)
		}
		return &ctrl
	}

	t.Run("db pool pressure clamps immediately", func(t *testing.T) {
		ctrl := rampToEight(t)
		// PoolMaxConns=20 -> reserve=max(6, 20/3)=6. With PoolInUse=8, available=6.
		got := ctrl.evaluate(adaptiveLaneInput{
			MinLanes:     4,
			MaxLanes:     12,
			DueChars:     15,
			DueUsers:     7,
			OverdueUsers: 7,
			OverdueMax:   5 * time.Minute,
			PoolMaxConns: 20,
			PoolInUse:    8,
		})
		if got != 6 {
			t.Fatalf("moderate DB pool pressure: got %d, want immediate clamp to 6", got)
		}
		// With PoolInUse=10, available=4 -> immediate clamp to floor 4.
		got = ctrl.evaluate(adaptiveLaneInput{
			MinLanes:     4,
			MaxLanes:     12,
			DueChars:     15,
			DueUsers:     7,
			OverdueUsers: 7,
			OverdueMax:   5 * time.Minute,
			PoolMaxConns: 20,
			PoolInUse:    10,
		})
		if got != 4 {
			t.Fatalf("heavy DB pool pressure: got %d, want immediate clamp to 4", got)
		}
	})

	t.Run("esi error budget drop clamps immediately", func(t *testing.T) {
		ctrl := rampToEight(t)
		// Error remain < 75 caps to minLanes + 2 (6) immediately.
		got := ctrl.evaluate(adaptiveLaneInput{
			MinLanes:       4,
			MaxLanes:       12,
			DueChars:       15,
			DueUsers:       7,
			OverdueUsers:   7,
			OverdueMax:     5 * time.Minute,
			PoolMaxConns:   24,
			PoolInUse:      2,
			ESIErrorKnown:  true,
			ESIErrorRemain: 65,
		})
		if got != 6 {
			t.Fatalf("ESI remain 65: got %d, want immediate clamp to 6", got)
		}
		// Error remain <= 50 clamps to minLanes (4) immediately.
		got = ctrl.evaluate(adaptiveLaneInput{
			MinLanes:       4,
			MaxLanes:       12,
			DueChars:       15,
			DueUsers:       7,
			OverdueUsers:   7,
			OverdueMax:     5 * time.Minute,
			PoolMaxConns:   24,
			PoolInUse:      2,
			ESIErrorKnown:  true,
			ESIErrorRemain: 50,
		})
		if got != 4 {
			t.Fatalf("ESI remain 50: got %d, want immediate clamp to 4", got)
		}
	})

	t.Run("esi hard limit clamps immediately", func(t *testing.T) {
		ctrl := rampToEight(t)
		got := ctrl.evaluate(adaptiveLaneInput{
			MinLanes:       4,
			MaxLanes:       12,
			DueChars:       15,
			DueUsers:       7,
			OverdueUsers:   7,
			OverdueMax:     5 * time.Minute,
			PoolMaxConns:   24,
			PoolInUse:      2,
			ESIHardLimited: true,
		})
		if got != 4 {
			t.Fatalf("ESI hard limit: got %d, want immediate clamp to 4", got)
		}
	})

	t.Run("unknown esi error budget does not clamp", func(t *testing.T) {
		ctrl := rampToEight(t)
		got := ctrl.evaluate(adaptiveLaneInput{
			MinLanes:       4,
			MaxLanes:       12,
			DueChars:       15,
			DueUsers:       7,
			OverdueUsers:   7,
			OverdueMax:     5 * time.Minute,
			PoolMaxConns:   24,
			PoolInUse:      2,
			ESIErrorKnown:  false,
			ESIErrorRemain: 0,
		})
		if got != 8 {
			t.Fatalf("unknown ESI budget: got %d, want 8 (no spurious clamp)", got)
		}
	})
}

func TestAdaptiveLanesFixedTotalFetchBudget(t *testing.T) {
	app := &Application{
		cfg: Config{
			workerLanes:      defaultWorkerLanes,
			workerLanesFixed: false,
			workerLanesMax:   defaultWorkerLanesMax,
		},
	}

	budgetAt4 := app.fetchesPerCycle()
	charsAt4, mainAt4, sharedAt4 := partitionCycleFetches(budgetAt4)
	if budgetAt4 != defaultWorkerLanes*fetchesPerLane || charsAt4+mainAt4+sharedAt4 != 480 {
		t.Fatalf("at 4 lanes: total=%d (%d+%d), want 480", budgetAt4, charsAt4, mainAt4)
	}

	// Drive adaptive controller all the way to 12 lanes.
	heavyMultiUser := adaptiveLaneInput{
		MinLanes:       defaultWorkerLanes,
		MaxLanes:       defaultWorkerLanesMax,
		DueChars:       20,
		DueUsers:       10,
		OverdueUsers:   10,
		OverdueMax:     6 * time.Minute,
		PoolMaxConns:   30,
		PoolInUse:      2,
		ESIErrorKnown:  true,
		ESIErrorRemain: 100,
	}
	for i := 0; i < 8; i++ {
		app.adaptiveLanes.evaluate(heavyMultiUser)
	}
	if cur := app.currentWorkerLanes(); cur != 12 {
		t.Fatalf("currentWorkerLanes = %d, want 12", cur)
	}

	budgetAt12 := app.fetchesPerCycle()
	charsAt12, mainAt12, sharedAt12 := partitionCycleFetches(budgetAt12)
	if budgetAt12 != budgetAt4 || charsAt12 != charsAt4 || mainAt12 != mainAt4 || sharedAt12 != sharedAt4 {
		t.Fatalf("at 12 adaptive lanes: total=%d (%d+%d), want identical %d (%d+%d)",
			budgetAt12, charsAt12, mainAt12, budgetAt4, charsAt4, mainAt4)
	}
}

func TestAdaptiveLanesConfigKnobs(t *testing.T) {
	// Bare test fixture remains deterministic 1-lane non-adaptive.
	bare := &Application{}
	if bare.workerLanes() != 1 || bare.adaptiveLanesEnabled() {
		t.Fatalf("bare app: lanes=%d adaptive=%v, want 1 false", bare.workerLanes(), bare.adaptiveLanesEnabled())
	}

	// WORKER_LANES unset, WORKER_LANES_MAX unset -> adaptive 4..12.
	t.Setenv("EVESYNAPSE_WORKER_LANES", "")
	t.Setenv("WORKER_LANES", "")
	t.Setenv("WORKER_LANES_MAX", "")
	lanes, fixed := parseWorkerLanesEnvConfig()
	maxL := parseWorkerLanesMaxEnv()
	if lanes != defaultWorkerLanes || fixed || maxL != defaultWorkerLanesMax {
		t.Fatalf("defaults: lanes=%d fixed=%v max=%d, want 4 false 12", lanes, fixed, maxL)
	}
	appAdaptive := &Application{cfg: Config{workerLanes: lanes, workerLanesFixed: fixed, workerLanesMax: maxL}}
	if !appAdaptive.adaptiveLanesEnabled() {
		t.Fatalf("expected adaptive enabled when WORKER_LANES unset")
	}

	// WORKER_LANES_MAX=8 caps adaptive ceiling cleanly.
	t.Setenv("WORKER_LANES_MAX", "8")
	if got := parseWorkerLanesMaxEnv(); got != 8 {
		t.Fatalf("WORKER_LANES_MAX=8 -> %d, want 8", got)
	}
	// Bounds clamping for WORKER_LANES_MAX.
	if got := parseWorkerLanesMax("2"); got != defaultWorkerLanes {
		t.Fatalf("parseWorkerLanesMax(2) = %d, want %d", got, defaultWorkerLanes)
	}
	if got := parseWorkerLanesMax("99"); got != mostWorkerLanes {
		t.Fatalf("parseWorkerLanesMax(99) = %d, want %d", got, mostWorkerLanes)
	}

	// WORKER_LANES=6 pins fixed lanes and disables adaptation.
	t.Setenv("WORKER_LANES", "6")
	lanes, fixed = parseWorkerLanesEnvConfig()
	if lanes != 6 || !fixed {
		t.Fatalf("WORKER_LANES=6 -> lanes=%d fixed=%v, want 6 true", lanes, fixed)
	}
	appFixed := &Application{cfg: Config{workerLanes: lanes, workerLanesFixed: fixed, workerLanesMax: 12}}
	if appFixed.adaptiveLanesEnabled() {
		t.Fatalf("expected adaptive disabled when WORKER_LANES is explicitly set")
	}
	if got := appFixed.selectWorkerLanes(time.Now(), nil, nil); got != 6 {
		t.Fatalf("fixed selectWorkerLanes = %d, want 6", got)
	}

	// EVESYNAPSE_WORKER_LANES takes precedence over WORKER_LANES.
	t.Setenv("EVESYNAPSE_WORKER_LANES", "10")
	lanes, fixed = parseWorkerLanesEnvConfig()
	if lanes != 10 || !fixed {
		t.Fatalf("EVESYNAPSE_WORKER_LANES=10 -> lanes=%d fixed=%v, want 10 true", lanes, fixed)
	}
}

type perUserConcurrencyESI struct {
	mu           sync.Mutex
	charToUser   map[string]int64
	userInFlight map[int64]int
	userMax      map[int64]int
}

func (s *perUserConcurrencyESI) RoundTrip(req *http.Request) (*http.Response, error) {
	m := laneCharacterPath.FindStringSubmatch(req.URL.Path)
	if m != nil {
		s.mu.Lock()
		uid := s.charToUser[m[1]]
		if uid != 0 {
			s.userInFlight[uid]++
			if s.userInFlight[uid] > s.userMax[uid] {
				s.userMax[uid] = s.userInFlight[uid]
			}
		}
		s.mu.Unlock()

		time.Sleep(5 * time.Millisecond)

		s.mu.Lock()
		if uid != 0 {
			s.userInFlight[uid]--
		}
		s.mu.Unlock()
	}
	return &http.Response{
		StatusCode: http.StatusNotFound,
		Header:     http.Header{"X-Esi-Error-Limit-Remain": []string{"100"}, "X-Esi-Error-Limit-Reset": []string{"60"}},
		Body:       io.NopCloser(strings.NewReader(`{"error":"not found"}`)),
		Request:    req,
	}, nil
}

func TestUser107AndMultiUserAdaptiveIntegrationAndObservability(t *testing.T) {
	transport := &perUserConcurrencyESI{
		charToUser:   map[string]int64{},
		userInFlight: map[int64]int{},
		userMax:      map[int64]int{},
	}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := t.Context()

	app.cfg.workerLanes = defaultWorkerLanes
	app.cfg.workerLanesFixed = false
	app.cfg.workerLanesMax = defaultWorkerLanesMax

	// 1. Seed User 107 alone with 9 heavy alts, all active and never fetched (due).
	if _, err := app.pool.Exec(ctx, `INSERT INTO users (id) VALUES (107) ON CONFLICT DO NOTHING`); err != nil {
		t.Fatalf("seed user 107: %v", err)
	}
	now := time.Now().UTC()
	app.activity.noteActivity(107, now)
	var u107Chars []db.Character
	for i := int64(1); i <= 9; i++ {
		cid := int64(9810700) + i
		seedCharacter(t, q, 107, cid, fmt.Sprintf("User107 Alt %d", i))
		transport.mu.Lock()
		transport.charToUser[fmt.Sprintf("%d", cid)] = 107
		transport.mu.Unlock()
		ch, err := q.GetCharacter(ctx, cid)
		if err != nil {
			t.Fatalf("GetCharacter %d: %v", cid, err)
		}
		u107Chars = append(u107Chars, ch)
	}
	app.cfg.adminCharIDs = map[int64]bool{u107Chars[0].CharacterID: true}

	// Run 5 cycles with User 107 alone: must NEVER scale above 4 lanes,
	// and User 107 concurrent in-flight must stay <= maxLanesPerUser (2).
	for cycle := 1; cycle <= 5; cycle++ {
		app.refreshCharactersCycle(ctx)
		if got := app.snapshotWorkerStatus().Characters.Timing.Lanes; got != defaultWorkerLanes {
			t.Fatalf("User 107 alone cycle %d: lanes = %d, want %d", cycle, got, defaultWorkerLanes)
		}
	}
	transport.mu.Lock()
	u107Max := transport.userMax[107]
	transport.mu.Unlock()
	if u107Max > maxLanesPerUser {
		t.Fatalf("User 107 max concurrent lanes = %d, want <= %d", u107Max, maxLanesPerUser)
	}

	// 2. Add 6 normal active users so multi-user backlog triggers adaptive scale-up.
	for uid := int64(301); uid <= 306; uid++ {
		if _, err := app.pool.Exec(ctx, `INSERT INTO users (id) VALUES ($1) ON CONFLICT DO NOTHING`, uid); err != nil {
			t.Fatalf("seed user %d: %v", uid, err)
		}
		app.activity.noteActivity(uid, now)
		cid := int64(9800000) + uid
		seedCharacter(t, q, uid, cid, fmt.Sprintf("Normal Pilot %d", uid))
		transport.mu.Lock()
		transport.charToUser[fmt.Sprintf("%d", cid)] = uid
		transport.mu.Unlock()
	}

	// Cycle 1 of multi-user backlog holds at 4 (upStreak=1); cycle 2 steps up to 6.
	app.refreshCharactersCycle(ctx)
	if got := app.snapshotWorkerStatus().Characters.Timing.Lanes; got != 4 {
		t.Fatalf("multi-user cycle 1: lanes = %d, want 4", got)
	}
	app.refreshCharactersCycle(ctx)
	if got := app.snapshotWorkerStatus().Characters.Timing.Lanes; got != 6 {
		t.Fatalf("multi-user cycle 2: lanes = %d, want 6", got)
	}

	// Verify Main cycle records adapted char_lanes=6 into stats_cycles.
	app.refreshMainCycle(ctx)
	rows, err := q.StatsCycleSeries(ctx, db.StatsCycleSeriesParams{
		FromTs:      now.Add(-5 * time.Minute),
		ToTs:        time.Now().UTC().Add(5 * time.Minute),
		StepSeconds: 60,
	})
	if err != nil {
		t.Fatalf("StatsCycleSeries: %v", err)
	}
	foundSix := false
	for _, r := range rows {
		if r.CharLanesMax == 6 {
			foundSix = true
			break
		}
	}
	if !foundSix {
		t.Fatalf("expected stats_cycles char_lanes=6 to be recorded, got %+v", rows)
	}

	// Verify /admin/sync/ and /admin/esi/ render adaptive mode readout.
	cookie := sessionCookie(t, app, 107, u107Chars[0].CharacterID, u107Chars[0].Name)
	wantReadout := "6 / 4-12 lanes (adaptive), max 2/user"
	for _, path := range []string{"/admin/sync/", "/admin/esi/"} {
		status, body := getPage(t, app, cookie, path)
		if status != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, status)
		}
		if !strings.Contains(body, wantReadout) {
			t.Fatalf("GET %s missing adaptive readout %q", path, wantReadout)
		}
	}
}
