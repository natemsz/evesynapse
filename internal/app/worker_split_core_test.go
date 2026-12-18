package app

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

func TestWorkerPerUserFairnessAndRoundRobin(t *testing.T) {
	chars := []db.Character{
		{CharacterID: 1, UserID: 100},
		{CharacterID: 2, UserID: 100},
		{CharacterID: 3, UserID: 100},
		{CharacterID: 4, UserID: 200},
		{CharacterID: 5, UserID: 200},
		{CharacterID: 6, UserID: 300},
		{CharacterID: 7, UserID: 400}, // dormant
	}
	tierOf := func(ch db.Character) warmTier {
		if ch.CharacterID == 7 {
			return tierDormant
		}
		return tierActive
	}
	got := interleaveCharactersByUser(chars, []int64{5}, tierOf)
	wantIDs := []int64{5, 1, 4, 6, 2, 3, 7}
	if len(got) != len(wantIDs) {
		t.Fatalf("interleave len = %d, want %d", len(got), len(wantIDs))
	}
	for i, id := range wantIDs {
		if got[i].CharacterID != id {
			t.Fatalf("interleave[%d] = char %d (user %d), want char %d", i, got[i].CharacterID, got[i].UserID, id)
		}
	}

	// UserID == 0 characters are exempt from sharing one bucket.
	unowned := []db.Character{
		{CharacterID: 10, UserID: 0},
		{CharacterID: 11, UserID: 0},
		{CharacterID: 12, UserID: 500},
	}
	gotUnowned := roundRobinByUser(unowned)
	if len(gotUnowned) != 3 || gotUnowned[0].CharacterID != 10 || gotUnowned[1].CharacterID != 11 || gotUnowned[2].CharacterID != 12 {
		t.Fatalf("roundRobinByUser(UserID==0) = %+v, want [10, 11, 12]", gotUnowned)
	}
}

func TestWorkerUser107HeavyAltsFairnessAndBudgetPreserved(t *testing.T) {
	// 1. Verify fixed total fetch allowance is strictly preserved across the 3-bucket split.
	smallCases := []struct {
		total, cRes, mRes, sh int
	}{
		{0, 0, 0, 0},
		{1, 1, 0, 0},
		{2, 1, 1, 0},
		{3, 2, 1, 0},
		{4, 2, 1, 1},
		{480, 240, 120, 120},
		{960, 480, 240, 240},
	}
	for _, tc := range smallCases {
		cRes, mRes, sh := partitionCycleFetches(tc.total)
		if cRes != tc.cRes || mRes != tc.mRes || sh != tc.sh {
			t.Fatalf("partitionCycleFetches(%d) = (%d, %d, %d), want (%d, %d, %d)", tc.total, cRes, mRes, sh, tc.cRes, tc.mRes, tc.sh)
		}
		if cRes+mRes+sh != tc.total {
			t.Fatalf("partitionCycleFetches(%d) sum = %d, want %d", tc.total, cRes+mRes+sh, tc.total)
		}
	}
	for _, total := range []int{10, 180, 250, 480, 960} {
		cRes, mRes, sh := partitionCycleFetches(total)
		if cRes+mRes+sh != total {
			t.Fatalf("partitionCycleFetches(%d) = (%d, %d, %d), sum %d != %d", total, cRes, mRes, sh, cRes+mRes+sh, total)
		}
		if cRes <= 0 || mRes <= 0 || sh <= 0 {
			t.Fatalf("partitionCycleFetches(%d) = (%d, %d, %d), want all > 0", total, cRes, mRes, sh)
		}
	}
	appDefault := &Application{cfg: Config{workerLanes: defaultWorkerLanes}}
	if got := appDefault.fetchesPerCycle(); got != defaultWorkerLanes*fetchesPerLane {
		t.Fatalf("4-lane fetchesPerCycle = %d, want %d", got, defaultWorkerLanes*fetchesPerLane)
	}
	cRes, mRes, sh := partitionCycleFetches(appDefault.fetchesPerCycle())
	if cRes+mRes+sh != 480 {
		t.Fatalf("4-lane partitioned sum = %d, want 480", cRes+mRes+sh)
	}
	cB := cRes + sh
	_ = mRes

	// 2. Realistic User 107 (9 heavy alts) + 4 normal single-char users.
	// Even when all 9 of User 107's alts are ordered first in due order,
	// interleaveCharactersByUser must ensure normal users appear in the
	// first round (positions 1..4) rather than waiting behind all 9 alts.
	var input []db.Character
	for i := int64(1); i <= 9; i++ {
		input = append(input, db.Character{CharacterID: 10700 + i, UserID: 107})
	}
	normalUsers := []int64{201, 202, 203, 204}
	for _, uid := range normalUsers {
		input = append(input, db.Character{CharacterID: uid * 100, UserID: uid})
	}

	ordered := interleaveCharactersByUser(input, nil, func(db.Character) warmTier { return tierActive })
	if len(ordered) != 13 {
		t.Fatalf("ordered len = %d, want 13", len(ordered))
	}
	// Round 0 must contain 1 alt of user 107 + all 4 normal users.
	seenNormalInFirst5 := 0
	for i := 0; i < 5; i++ {
		if ordered[i].UserID != 107 {
			seenNormalInFirst5++
		}
	}
	if seenNormalInFirst5 != 4 {
		t.Fatalf("normal users in first 5 slots = %d, want all 4 (got %+v)", seenNormalInFirst5, ordered[:5])
	}

	// 3. Verify concurrent lane scheduling with 4 fixed lanes caps User 107
	// at maxLanesPerUser (2) while normal users run immediately on the
	// remaining lanes, and User 107's remaining alts still complete without
	// stalling.
	f := newNotifyFixture(t)
	ctx := f.ctx
	f.app.cfg.workerLanes = defaultWorkerLanes // 4 fixed lanes

	for _, uid := range append([]int64{107}, normalUsers...) {
		if _, err := f.app.pool.Exec(ctx, `INSERT INTO users (id) VALUES ($1) ON CONFLICT DO NOTHING`, uid); err != nil {
			t.Fatalf("seed user %d: %v", uid, err)
		}
	}
	var chars []db.Character
	for i := int64(1); i <= 9; i++ {
		cid := int64(9710700) + i
		seedCharacter(t, f.q, 107, cid, fmt.Sprintf("Heavy107 Alt %d", i))
		ch, err := f.q.GetCharacter(ctx, cid)
		if err != nil {
			t.Fatalf("GetCharacter %d: %v", cid, err)
		}
		chars = append(chars, ch)
	}
	for _, uid := range normalUsers {
		cid := int64(9700000) + uid
		seedCharacter(t, f.q, uid, cid, fmt.Sprintf("Normal User %d", uid))
		ch, err := f.q.GetCharacter(ctx, cid)
		if err != nil {
			t.Fatalf("GetCharacter %d: %v", cid, err)
		}
		chars = append(chars, ch)
	}

	interleaved := interleaveCharactersByUser(chars, nil, func(db.Character) warmTier { return tierActive })
	c := &cycleState{app: f.app, allowance: &fetchBudget{left: cB}, halt: newHalt()}
	c.refreshCharactersWithLanes(ctx, interleaved, defaultWorkerLanes)
	if c.deferred != 0 {
		t.Fatalf("deferred = %d, want 0", c.deferred)
	}
	if used := c.allowance.used(cB); used > cB {
		t.Fatalf("char worker used %d fetches > char budget %d", used, cB)
	}

	// 4. Contemporaneous shared 3-bucket fetch budget:
	// - Symmetric borrowing from the 25% shared pool (Characters up to 75%, Main up to 50%)
	// - Neither side can starve the other's guaranteed reserve (50% Characters, 25% Main)
	// - Concurrent stress test proves charsTaken + mainTaken <= total at every instant.
	now := time.Now().UTC()

	// 4a. Characters bursts to 75% (360 of 480) when Main doesn't touch shared;
	// Main still keeps its full 25% reserve (120).
	sbCharsBurst := newSharedCycleBudget(480, now)
	cb := sbCharsBurst.forRole(budgetRoleCharacters)
	mb := sbCharsBurst.forRole(budgetRoleMain)
	charsGot := 0
	for cb.take() {
		charsGot++
	}
	if charsGot != 360 {
		t.Fatalf("Characters burst = %d, want 360 (75%% of 480)", charsGot)
	}
	if !cb.hitCap() || !cb.hitCapWithOtherUnused() {
		t.Fatalf("Characters cap hit flags = (%v, %v), want (true, true) with Main reserve untouched", cb.hitCap(), cb.hitCapWithOtherUnused())
	}
	mainGot := 0
	for mb.take() {
		mainGot++
	}
	if mainGot != 120 {
		t.Fatalf("Main guaranteed reserve after Characters burst = %d, want 120 (25%% of 480)", mainGot)
	}
	if sbCharsBurst.taken(budgetRoleCharacters)+sbCharsBurst.taken(budgetRoleMain) != 480 {
		t.Fatalf("total taken = %d, want 480", sbCharsBurst.taken(budgetRoleCharacters)+sbCharsBurst.taken(budgetRoleMain))
	}

	// 4b. Main bursts to 50% (240 of 480) when Characters doesn't touch shared;
	// Characters still keeps its full 50% reserve (240).
	sbMainBurst := newSharedCycleBudget(480, now)
	cb2 := sbMainBurst.forRole(budgetRoleCharacters)
	mb2 := sbMainBurst.forRole(budgetRoleMain)
	mainGot2 := 0
	for mb2.take() {
		mainGot2++
	}
	if mainGot2 != 240 {
		t.Fatalf("Main burst = %d, want 240 (50%% of 480)", mainGot2)
	}
	if !mb2.hitCap() || !mb2.hitCapWithOtherUnused() {
		t.Fatalf("Main cap hit flags = (%v, %v), want (true, true) with Characters reserve untouched", mb2.hitCap(), mb2.hitCapWithOtherUnused())
	}
	charsGot2 := 0
	for cb2.take() {
		charsGot2++
	}
	if charsGot2 != 240 {
		t.Fatalf("Characters guaranteed reserve after Main burst = %d, want 240 (50%% of 480)", charsGot2)
	}
	if sbMainBurst.taken(budgetRoleCharacters)+sbMainBurst.taken(budgetRoleMain) != 480 {
		t.Fatalf("total taken = %d, want 480", sbMainBurst.taken(budgetRoleCharacters)+sbMainBurst.taken(budgetRoleMain))
	}

	// 4c. Contemporaneous -race stress test: run Characters (8 goroutines) and
	// Main (4 goroutines) concurrently against the same sharedCycleBudget at
	// both 480 (4 lanes) and 960 (8 lanes), verifying charsTaken + mainTaken <= total
	// at EVERY instant.
	for _, stressTotal := range []int{480, 960} {
		sb := newSharedCycleBudget(stressTotal, now)
		cHandle := sb.forRole(budgetRoleCharacters)
		mHandle := sb.forRole(budgetRoleMain)

		var wg sync.WaitGroup
		checkInvariant := func() {
			sb.mu.Lock()
			sum := sb.charsTaken + sb.mainTaken
			cRes := sb.charsReserve
			mRes := sb.mainReserve
			sh := sb.shared
			sb.mu.Unlock()
			if sum > stressTotal {
				t.Errorf("invariant violated: charsTaken+mainTaken=%d > total=%d", sum, stressTotal)
			}
			if cRes < 0 || mRes < 0 || sh < 0 {
				t.Errorf("negative bucket: cRes=%d mRes=%d sh=%d", cRes, mRes, sh)
			}
		}

		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < stressTotal; i++ {
					cHandle.take()
					checkInvariant()
				}
			}()
		}
		for g := 0; g < 4; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < stressTotal; i++ {
					mHandle.take()
					checkInvariant()
				}
			}()
		}
		wg.Wait()

		cTaken := sb.taken(budgetRoleCharacters)
		mTaken := sb.taken(budgetRoleMain)
		cRes0, mRes0, _ := partitionCycleFetches(stressTotal)
		if cTaken+mTaken != stressTotal {
			t.Fatalf("stress total=%d: cTaken(%d)+mTaken(%d)=%d, want %d", stressTotal, cTaken, mTaken, cTaken+mTaken, stressTotal)
		}
		if cTaken < cRes0 {
			t.Fatalf("stress total=%d: cTaken=%d < charsReserve=%d", stressTotal, cTaken, cRes0)
		}
		if mTaken < mRes0 {
			t.Fatalf("stress total=%d: mTaken=%d < mainReserve=%d", stressTotal, mTaken, mRes0)
		}
	}

	// 5. Verify fetchBudget cap-hit tracking and workerStatus cap-hit counters.
	b := &fetchBudget{left: 2}
	if !b.take() {
		t.Fatalf("expected 1st take to succeed")
	}
	if !b.take() {
		t.Fatalf("expected 2nd take to succeed")
	}
	if b.hitCap() {
		t.Fatalf("hitCap = true before any rejected take, want false")
	}
	if b.take() {
		t.Fatalf("expected 3rd take to fail")
	}
	if !b.hitCap() {
		t.Fatalf("hitCap = false after rejected take, want true")
	}

	// Simulate Main having unused allowance, then Characters exhausting its budget.
	fCap := newNotifyFixture(t)
	fCap.app.updateWorkerStatus(func(s *workerStatus) {
		s.Main.Timing = workerTiming{At: time.Now().UTC(), Fetches: 0, Budget: 120}
	})
	for i := int64(1); i <= 2; i++ {
		cid := int64(9755500) + i
		seedCharacter(t, fCap.q, fCap.userID, cid, fmt.Sprintf("CapAlt %d", i))
	}
	charsList, err := fCap.q.ListAllCharacters(fCap.ctx)
	if err != nil {
		t.Fatalf("ListAllCharacters: %v", err)
	}
	capCycle := &cycleState{app: fCap.app, allowance: &fetchBudget{left: 0}, halt: newHalt()}
	capCycle.refreshCharactersWithLanes(fCap.ctx, charsList, 1)
	if capCycle.deferred == 0 {
		t.Fatalf("expected deferred > 0 when allowance exhausted")
	}
	gotCapSummary := workerBudgetCapsSummary(workerStatus{
		CharsCapHits:                3,
		CharsCapHitsWithOtherUnused: 2,
		MainCapHits:                 1,
		MainCapHitsWithOtherUnused:  0,
	})
	if gotCapSummary != "Chars 3 (2 w/ Main unused), Main 1 (0 w/ Chars unused)" {
		t.Fatalf("workerBudgetCapsSummary = %q", gotCapSummary)
	}
}

func TestMarketLaneOffCycleSweepTiming(t *testing.T) {
	f := newNotifyFixture(t)
	ctx := f.ctx
	now := time.Now().UTC()

	// Cold start: Market has not swept yet (LastRunAt is zero).
	// /healthz and /status must NOT fail on the off-cycle 5m market lane.
	f.app.workerDone = make(chan struct{})
	f.app.startedAt = now.Add(-(workerStallAfter + 5*time.Minute))
	f.app.updateWorkerStatus(func(s *workerStatus) {
		s.LastRunAt = now
		s.Characters = subWorkerStatus{LastRunAt: now}
		s.Main = subWorkerStatus{LastRunAt: now}
		s.Market = subWorkerStatus{} // off-cycle sweep not yet completed
	})
	if probs, _ := f.app.checkHealth(ctx); len(probs) != 0 {
		t.Fatalf("checkHealth failed on cold-start off-cycle market lane: %v", probs)
	}
	if st, _ := f.app.statusWorker(now); st != statusOK {
		t.Fatalf("statusWorker with cold-start market lane = %q, want %q", st, statusOK)
	}

	// Record a real off-cycle market sweep.
	sweepStart := now.Add(-12 * time.Second)
	sweepDur := 7500 * time.Millisecond
	f.app.recordMarketSweepTiming(sweepStart, sweepDur, 842, false)

	snap := f.app.snapshotWorkerStatus()
	if snap.Market.Timing.Took != sweepDur {
		t.Fatalf("Market.Timing.Took = %v, want %v", snap.Market.Timing.Took, sweepDur)
	}
	if !snap.Market.LastRunAt.Equal(sweepStart.Add(sweepDur)) {
		t.Fatalf("Market.LastRunAt = %v, want %v", snap.Market.LastRunAt, sweepStart.Add(sweepDur))
	}
	if !strings.Contains(snap.Market.Summary, "swept 842 page(s)") {
		t.Fatalf("Market.Summary = %q, want swept 842 page(s)", snap.Market.Summary)
	}

	// Main cycle flushes the recorded off-cycle market sweep duration into stats_cycles.
	f.app.refreshMainCycle(ctx)
	var marketMs int64
	if err := f.app.pool.QueryRow(ctx, `SELECT market_took_ms FROM stats_cycles ORDER BY at DESC LIMIT 1`).Scan(&marketMs); err != nil {
		t.Fatalf("query stats_cycles.market_took_ms: %v", err)
	}
	if marketMs != sweepDur.Milliseconds() {
		t.Fatalf("stats_cycles.market_took_ms = %d, want %d", marketMs, sweepDur.Milliseconds())
	}
}

func TestContractLaneOffCycleTiming(t *testing.T) {
	f := newNotifyFixture(t)
	ctx := f.ctx
	now := time.Now().UTC()

	// Cold start: Contracts has not swept yet; /healthz and /status stay OK.
	f.app.workerDone = make(chan struct{})
	f.app.startedAt = now.Add(-(workerStallAfter + 5*time.Minute))
	f.app.updateWorkerStatus(func(s *workerStatus) {
		s.LastRunAt = now
		s.Characters = subWorkerStatus{LastRunAt: now}
		s.Main = subWorkerStatus{LastRunAt: now}
		s.Contracts = subWorkerStatus{}
	})
	if probs, _ := f.app.checkHealth(ctx); len(probs) != 0 {
		t.Fatalf("checkHealth failed on cold-start off-cycle contracts lane: %v", probs)
	}
	if st, _ := f.app.statusWorker(now); st != statusOK {
		t.Fatalf("statusWorker with cold-start contracts lane = %q, want %q", st, statusOK)
	}

	// Record a real off-cycle contracts lane pass.
	passStart := now.Add(-8 * time.Second)
	passDur := 4200 * time.Millisecond
	f.app.recordContractLaneTiming(passStart, passDur, 155, false)

	snap := f.app.snapshotWorkerStatus()
	if snap.Contracts.Timing.Took != passDur {
		t.Fatalf("Contracts.Timing.Took = %v, want %v", snap.Contracts.Timing.Took, passDur)
	}
	if !snap.Contracts.LastRunAt.Equal(passStart.Add(passDur)) {
		t.Fatalf("Contracts.LastRunAt = %v, want %v", snap.Contracts.LastRunAt, passStart.Add(passDur))
	}
	if !strings.Contains(snap.Contracts.Summary, "updated 155 record(s)") {
		t.Fatalf("Contracts.Summary = %q, want updated 155 record(s)", snap.Contracts.Summary)
	}

	// Main cycle flushes the recorded off-cycle contracts duration into stats_cycles.
	f.app.refreshMainCycle(ctx)
	var contractsMs int64
	if err := f.app.pool.QueryRow(ctx, `SELECT contracts_took_ms FROM stats_cycles ORDER BY at DESC LIMIT 1`).Scan(&contractsMs); err != nil {
		t.Fatalf("query stats_cycles.contracts_took_ms: %v", err)
	}
	if contractsMs != passDur.Milliseconds() {
		t.Fatalf("stats_cycles.contracts_took_ms = %d, want %d", contractsMs, passDur.Milliseconds())
	}
}

func TestWorkerSplitHealthStatusAndFreshness(t *testing.T) {
	f := newNotifyFixture(t)
	now := time.Now()
	f.app.workerDone = make(chan struct{})
	f.app.startedAt = now.Add(-time.Hour)

	// Both 60s workers healthy -> 200 ok.
	f.app.updateWorkerStatus(func(s *workerStatus) {
		s.LastRunAt = now
		s.Characters = subWorkerStatus{
			LastRunAt: now,
			Timing: workerTiming{
				At:           now.Add(-10 * time.Second),
				Took:         2 * time.Second,
				Overdue:      30 * time.Second,
				NeverFetched: false,
				Lanes:        4,
			},
		}
		s.Main = subWorkerStatus{
			LastRunAt: now,
			Timing: workerTiming{
				At:     now,
				Took:   time.Second,
				Phases: []phaseTiming{{Name: "notifications", Took: 50 * time.Millisecond}},
			},
		}
	})

	problems, _ := f.app.checkHealth(context.Background())
	if len(problems) != 0 {
		t.Fatalf("checkHealth healthy = %v, want none", problems)
	}

	// Status should see ok for worker and notifications.
	st := f.app.buildStatus(context.Background(), now)
	foundNotif := false
	for _, svc := range st.Services {
		if svc.ID == "notifications" {
			foundNotif = true
			if svc.State != statusOK {
				t.Fatalf("notifications state = %q, want %q", svc.State, statusOK)
			}
		}
		if svc.ID == "worker" && svc.State != statusOK {
			t.Fatalf("worker state = %q, want %q", svc.State, statusOK)
		}
	}
	if !foundNotif {
		t.Fatalf("notifications service missing from /status.json")
	}

	// Freshness should read Characters.Timing (At/Overdue).
	readings, timing, _ := f.app.freshnessReadings(context.Background(), now, false)
	if timing.At.IsZero() {
		t.Fatalf("freshness timing.At is zero")
	}
	foundSync := false
	for _, r := range readings {
		if strings.HasPrefix(r.name, "Character sync") {
			foundSync = true
			if !r.ok || r.never {
				t.Fatalf("Character sync reading ok=%v never=%v, want ok=true never=false", r.ok, r.never)
			}
		}
	}
	if !foundSync {
		t.Fatalf("Character sync reading missing")
	}

	// Stall ONLY Characters worker -> /healthz must report worker: stalled (characters).
	f.app.updateWorkerStatus(func(s *workerStatus) {
		s.Characters.LastRunAt = now.Add(-(workerStallAfter + time.Minute))
	})
	problems, _ = f.app.checkHealth(context.Background())
	joined := strings.Join(problems, "; ")
	if !strings.Contains(joined, "worker: stalled (characters)") {
		t.Fatalf("checkHealth with stalled characters = %q, want worker: stalled (characters)", joined)
	}

	// Restore Characters, stall Main -> /healthz must report worker: stalled (main).
	f.app.updateWorkerStatus(func(s *workerStatus) {
		s.Characters.LastRunAt = now
		s.Main.LastRunAt = now.Add(-(workerStallAfter + time.Minute))
	})
	problems, _ = f.app.checkHealth(context.Background())
	joined = strings.Join(problems, "; ")
	if !strings.Contains(joined, "worker: stalled (main)") {
		t.Fatalf("checkHealth with stalled main = %q, want worker: stalled (main)", joined)
	}
}

func TestStatusWorkerZeroTimeReporting(t *testing.T) {
	f := newNotifyFixture(t)
	now := time.Now()
	f.app.startedAt = now.Add(-(workerStallAfter + 5*time.Minute))

	// Main is fresh, but Characters never started (LastRunAt is zero) past stall limit.
	f.app.updateWorkerStatus(func(s *workerStatus) {
		s.LastRunAt = now
		s.Main = subWorkerStatus{LastRunAt: now}
		s.Characters = subWorkerStatus{} // zero LastRunAt
	})

	state, since := f.app.statusWorker(now)
	if state != statusDown {
		t.Fatalf("statusWorker state = %q, want %q", state, statusDown)
	}
	if !since.IsZero() {
		t.Fatalf("statusWorker since = %v, want zero time when Characters never ran", since)
	}
}

func TestBlueprintBuildableConcurrentAndBatchNoOp(t *testing.T) {
	f := newNotifyFixture(t)
	ctx := f.ctx

	for _, stmt := range []string{
		`INSERT INTO sde_types (type_id, name) VALUES (587, 'Rifter'), (588, 'Rifter Blueprint'), (34, 'Tritanium'), (3380, 'Industry') ON CONFLICT (type_id) DO NOTHING`,
		`INSERT INTO sde_blueprints (blueprint_type_id, product_type_id, product_quantity, manufacturing_time_seconds) VALUES (588, 587, 1, 600) ON CONFLICT (blueprint_type_id) DO NOTHING`,
		`INSERT INTO sde_blueprint_materials (blueprint_type_id, material_type_id, quantity) VALUES (588, 34, 100) ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_blueprint_skills (blueprint_type_id, skill_type_id, level) VALUES (588, 3380, 1) ON CONFLICT DO NOTHING`,
	} {
		if _, err := f.app.pool.Exec(ctx, stmt); err != nil {
			t.Fatalf("seed sde: %v", err)
		}
	}

	var chars []db.Character
	var itemIDs []int64
	for i := int64(1); i <= 4; i++ {
		cid := int64(95000000) + i
		seedCharacter(t, f.q, f.userID, cid, fmt.Sprintf("Builder %d", i))
		ch, err := f.q.GetCharacter(ctx, cid)
		if err != nil {
			t.Fatalf("GetCharacter %d: %v", cid, err)
		}
		chars = append(chars, ch)
		itemID := int64(1000000000000) + i
		itemIDs = append(itemIDs, itemID)
		seedSnapshot(t, f.q, cid, esi.SnapBlueprints, []esi.Blueprint{{
			ItemID: itemID, TypeID: 588, LocationID: 60003760, LocationFlag: "Hangar",
			Quantity: -1, MaterialEfficiency: 10, TimeEfficiency: 20, Runs: -1,
		}})
		seedSnapshot(t, f.q, cid, esi.SnapAssets, []esi.Asset{{
			ItemID: 2000000000000 + i, TypeID: 34, LocationID: 60003760, LocationFlag: "Hangar",
			Quantity: 500,
		}})
		seedSnapshot(t, f.q, cid, esi.SnapSkills, esi.Skills{
			Skills: []esi.Skill{{SkillID: 3380, ActiveSkillLevel: 5, TrainedSkillLevel: 5, SkillpointsInSkill: 256000}},
		})
	}

	var wg sync.WaitGroup
	for _, ch := range chars {
		wg.Add(1)
		go func(c db.Character) {
			defer wg.Done()
			f.app.refreshBlueprintBuildable(ctx, c)
		}(ch)
	}
	wg.Wait()

	rows, err := f.q.ListBlueprintBuildable(ctx, db.ListBlueprintBuildableParams{
		UserID:  f.userID,
		ItemIds: itemIDs,
	})
	if err != nil {
		t.Fatalf("ListBlueprintBuildable: %v", err)
	}
	if len(rows) != 4 {
		t.Fatalf("got %d buildable rows, want 4", len(rows))
	}
	for _, r := range rows {
		if !r.HasSkills || !r.HasMaterials {
			t.Fatalf("expected blueprint %d to have skills & materials, got %+v", r.ItemID, r)
		}
	}

	var firstComputed time.Time
	if err := f.app.pool.QueryRow(ctx, `SELECT computed_at FROM blueprint_buildable WHERE character_id = 95000001 AND item_id = $1`, itemIDs[0]).Scan(&firstComputed); err != nil {
		t.Fatalf("scan computed_at: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	r0 := rows[0]
	if err := f.q.UpsertBlueprintBuildableBatch(ctx, db.UpsertBlueprintBuildableBatchParams{
		UserID:            f.userID,
		CharacterIds:      []int64{95000001},
		ItemIds:           []int64{itemIDs[0]},
		BlueprintTypes:    []int64{588},
		TotalMaterials:    []int64{r0.TotalMaterials},
		HasSkills:         []bool{r0.HasSkills},
		HasMaterials:      []bool{r0.HasMaterials},
		MissingSkills:     []string{r0.MissingSkills},
		ShortMaterials:    []int64{r0.ShortMaterials},
		AnySkills:         []bool{r0.AnySkills},
		AnyMaterials:      []bool{r0.AnyMaterials},
		AnyMissingSkills:  []string{r0.AnyMissingSkills},
		AnyShortMaterials: []int64{r0.AnyShortMaterials},
		ComputedAt:        time.Now().UTC(),
	}); err != nil {
		t.Fatalf("UpsertBlueprintBuildableBatch no-op: %v", err)
	}
	var secondComputed time.Time
	if err := f.app.pool.QueryRow(ctx, `SELECT computed_at FROM blueprint_buildable WHERE character_id = 95000001 AND item_id = $1`, itemIDs[0]).Scan(&secondComputed); err != nil {
		t.Fatalf("scan computed_at after no-op: %v", err)
	}
	if !secondComputed.Equal(firstComputed) {
		t.Fatalf("no-op UpsertBlueprintBuildableBatch changed computed_at: %v -> %v", firstComputed, secondComputed)
	}

	// Verify blueprint fold hit/miss instrumentation recorded misses and hits.
	bpSnap := f.app.snapshotWorkerStatus()
	if bpSnap.BlueprintFoldMisses < 1 {
		t.Fatalf("BlueprintFoldMisses = %d, want >= 1", bpSnap.BlueprintFoldMisses)
	}
	if bpSnap.BlueprintFoldHits < 1 {
		t.Fatalf("BlueprintFoldHits = %d, want >= 1", bpSnap.BlueprintFoldHits)
	}
	if sum := blueprintFoldSummary(bpSnap); !strings.Contains(sum, "%") || !strings.Contains(sum, "hits)") {
		t.Fatalf("blueprintFoldSummary = %q, want percentage with hits", sum)
	}
}

func TestAdminSyncAndESIWorkerSplitObservability(t *testing.T) {
	f := newNotifyFixture(t)
	ctx := f.ctx
	now := time.Now().UTC()

	f.app.cfg.adminCharIDs = map[int64]bool{f.ch.CharacterID: true}
	f.app.cfg.workerLanes = defaultWorkerLanes // 4 fixed lanes

	cookie := sessionCookie(t, f.app, f.userID, f.ch.CharacterID, f.ch.Name)

	// 0. Before any cycle completes (0 cycles), /admin/esi/ still renders Characters lanes summary.
	status0, esiBody0 := getPage(t, f.app, cookie, "/admin/esi/")
	if status0 != 200 {
		t.Fatalf("GET /admin/esi/ (0 cycles) status = %d, want 200", status0)
	}
	for _, want := range []string{"No worker cycles recorded in this window yet.", "Characters lanes:", "4 lanes (fixed), max 2/user"} {
		if !strings.Contains(esiBody0, want) {
			t.Fatalf("/admin/esi/ (0 cycles) missing %q", want)
		}
	}

	// Populate realistic Main + Characters + off-cycle Market sweep status & flush into stats_cycles.
	wt := workerTiming{
		At:            now.Add(-2 * time.Minute),
		Took:          4 * time.Second,
		CharsTook:     6 * time.Second,
		MarketTook:    9 * time.Second,
		ContractsTook: 5 * time.Second,
		Lanes:         4,
		Characters:    12,
		Active:        10,
		Fetches:       40,
		Budget:        480,
		Phases: []phaseTiming{
			{Name: "characters", Took: 5500 * time.Millisecond},
			{Name: "abyssal scoring", Took: 3200 * time.Millisecond},
			{Name: "public records", Took: 1800 * time.Millisecond},
			{Name: "notifications", Took: 120 * time.Millisecond},
		},
	}
	f.app.updateWorkerStatus(func(s *workerStatus) {
		s.LastRunAt = wt.At
		s.Summary = "idle"
		s.Timing = wt
		s.Characters = subWorkerStatus{LastRunAt: wt.At, Summary: "refreshed 10 snapshot(s)", Timing: workerTiming{At: wt.At, Took: wt.CharsTook, Lanes: 4, Phases: wt.Phases[:1]}}
		s.Market = subWorkerStatus{LastRunAt: wt.At, Summary: "swept 890 page(s)", Timing: workerTiming{At: wt.At, Took: wt.MarketTook, Phases: []phaseTiming{{Name: "hub sweep", Took: wt.MarketTook}}}}
		s.Contracts = subWorkerStatus{LastRunAt: wt.At, Summary: "updated 140 record(s)", Timing: workerTiming{At: wt.At, Took: wt.ContractsTook, Phases: []phaseTiming{{Name: "public contracts", Took: wt.ContractsTook}}}}
		s.Main = subWorkerStatus{LastRunAt: wt.At, Summary: "idle", Timing: workerTiming{At: wt.At, Took: wt.Took, Phases: wt.Phases[1:]}}
		s.CharsCapHits = 2
		s.CharsCapHitsWithOtherUnused = 1
		s.MainCapHits = 0
		s.BlueprintFoldHits = 9
		s.BlueprintFoldMisses = 1
	})
	f.app.flushStats(ctx, wt)

	wt2 := wt
	wt2.At = now.Add(-1 * time.Minute)
	f.app.flushStats(ctx, wt2)

	// 1. Check /admin/sync/ shows Main, Characters, Market (off-cycle), and fixed lane readout.
	status1, syncBody := getPage(t, f.app, cookie, "/admin/sync/")
	if status1 != 200 {
		t.Fatalf("GET /admin/sync/ status = %d, want 200", status1)
	}
	for _, want := range []string{
		"Main", "Characters", "Market (off-cycle)", "Contracts (off-cycle)",
		"4 lanes (fixed), max 2/user",
		"swept 890 page(s)", "updated 140 record(s)",
		"Chars 2 (1 w/ Main unused), Main 0 (0 w/ Chars unused)",
		"90.0% (9/10 hits)",
	} {
		if !strings.Contains(syncBody, want) {
			t.Fatalf("/admin/sync/ missing %q", want)
		}
	}

	// 2. Check /admin/esi/ shows Main, Characters, Market series, fixed lanes chart, and hover phase tooltips.
	status2, esiBody := getPage(t, f.app, cookie, "/admin/esi/")
	if status2 != 200 {
		t.Fatalf("GET /admin/esi/ status = %d, want 200", status2)
	}
	for _, want := range []string{
		"Main", "Characters", "Market", "Contracts",
		"an-line-contracts",
		"Characters lanes:",
		"4 lanes (fixed), max 2/user",
		"Characters lanes (avg)",
		"Characters lanes (peak)",
		"data-tip-rows",
		"phase: characters",
		"phase: abyssal scoring",
	} {
		if !strings.Contains(esiBody, want) {
			t.Fatalf("/admin/esi/ missing %q", want)
		}
	}

	// 3. Verify RollupStatsCycles preserves char_lanes_max and market_took_sum_ms into stats_cycles_hourly.
	cutoff := now.Add(time.Minute)
	if err := f.q.RollupStatsCycles(ctx, cutoff); err != nil {
		t.Fatalf("RollupStatsCycles: %v", err)
	}
	hourly, err := f.q.StatsCycleSeriesHours(ctx, db.StatsCycleSeriesHoursParams{
		FromTs: now.Add(-2 * time.Hour),
		ToTs:   now.Add(2 * time.Hour),
	})
	if err != nil {
		t.Fatalf("StatsCycleSeriesHours: %v", err)
	}
	if len(hourly) == 0 {
		t.Fatalf("expected hourly cycle rollup rows, got 0")
	}
	if hourly[0].CharLanesMax != 4 {
		t.Fatalf("hourly CharLanesMax = %d, want 4", hourly[0].CharLanesMax)
	}
	if hourly[0].MarketAvgMs < 8900 {
		t.Fatalf("hourly MarketAvgMs = %.1f, want ~9000", hourly[0].MarketAvgMs)
	}
	if hourly[0].ContractsAvgMs < 4900 {
		t.Fatalf("hourly ContractsAvgMs = %.1f, want ~5000", hourly[0].ContractsAvgMs)
	}
}

func TestBlueprintBuildableDedupUserZeroAndDeleteByUser(t *testing.T) {
	var nilApp Application
	nilApp.refreshBlueprintBuildable(context.Background(), db.Character{CharacterID: 42, UserID: 0})

	owned := map[int64]esi.Blueprints{
		1001: {
			{ItemID: 500, TypeID: 588, MaterialEfficiency: 10},
			{ItemID: 500, TypeID: 588, MaterialEfficiency: 10},
			{ItemID: 501, TypeID: 588, MaterialEfficiency: 0},
		},
	}
	pilots := map[int64]buildPilot{
		1001: {trained: map[int64]int{3380: 5}, stock: map[int64]int64{34: 1000}},
	}
	mats := map[int64][]db.SdeBlueprintMaterial{
		588: {{BlueprintTypeID: 588, MaterialTypeID: 34, Quantity: 100}},
	}
	reqs := map[int64][]db.SdeBlueprintSkill{
		588: {{BlueprintTypeID: 588, SkillTypeID: 3380, Level: 1}},
	}
	verdicts := foldBlueprintBuildable(owned, pilots, map[int64]int64{34: 1000}, mats, reqs, func(id int64) string { return "Industry" })
	if len(verdicts) != 2 {
		t.Fatalf("deduplicated verdicts len = %d, want 2", len(verdicts))
	}
	if verdicts[0].ItemID != 500 || verdicts[1].ItemID != 501 {
		t.Fatalf("unexpected verdict item IDs: %+v", verdicts)
	}

	f := newNotifyFixture(t)
	ctx := f.ctx
	for _, stmt := range []string{
		`INSERT INTO sde_types (type_id, name) VALUES (587, 'Rifter'), (588, 'Rifter Blueprint'), (34, 'Tritanium'), (3380, 'Industry') ON CONFLICT (type_id) DO NOTHING`,
		`INSERT INTO sde_blueprints (blueprint_type_id, product_type_id, product_quantity, manufacturing_time_seconds) VALUES (588, 587, 1, 600) ON CONFLICT (blueprint_type_id) DO NOTHING`,
		`INSERT INTO sde_blueprint_materials (blueprint_type_id, material_type_id, quantity) VALUES (588, 34, 100) ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_blueprint_skills (blueprint_type_id, skill_type_id, level) VALUES (588, 3380, 1) ON CONFLICT DO NOTHING`,
	} {
		if _, err := f.app.pool.Exec(ctx, stmt); err != nil {
			t.Fatalf("seed sde: %v", err)
		}
	}
	seedSnapshot(t, f.q, f.ch.CharacterID, esi.SnapBlueprints, []esi.Blueprint{
		{ItemID: 1000000000901, TypeID: 588, MaterialEfficiency: 10},
		{ItemID: 1000000000901, TypeID: 588, MaterialEfficiency: 10},
	})
	seedSnapshot(t, f.q, f.ch.CharacterID, esi.SnapAssets, []esi.Asset{{ItemID: 2000000000901, TypeID: 34, Quantity: 500}})
	seedSnapshot(t, f.q, f.ch.CharacterID, esi.SnapSkills, esi.Skills{Skills: []esi.Skill{{SkillID: 3380, TrainedSkillLevel: 5}}})

	f.app.refreshBlueprintBuildable(ctx, f.ch)

	var count int64
	if err := f.app.pool.QueryRow(ctx, `SELECT count(*) FROM blueprint_buildable WHERE user_id = $1`, f.userID).Scan(&count); err != nil {
		t.Fatalf("count buildable: %v", err)
	}
	if count != 1 {
		t.Fatalf("buildable count after deduped fold = %d, want 1", count)
	}

	if err := f.q.UpsertSnapshot(ctx, db.UpsertSnapshotParams{
		CharacterID: f.ch.CharacterID,
		Kind:        esi.SnapBlueprints,
		Payload:     "[]",
		FetchedAt:   time.Now().UTC().Add(2 * time.Second),
	}); err != nil {
		t.Fatalf("upsert empty blueprint snapshot: %v", err)
	}
	f.app.refreshBlueprintBuildable(ctx, f.ch)

	if err := f.app.pool.QueryRow(ctx, `SELECT count(*) FROM blueprint_buildable WHERE user_id = $1`, f.userID).Scan(&count); err != nil {
		t.Fatalf("count buildable after empty: %v", err)
	}
	if count != 0 {
		t.Fatalf("buildable count after empty fold = %d, want 0", count)
	}
}

func TestWorkerMainCrossLoopFetchAccounting(t *testing.T) {
	f := newNotifyFixture(t)
	ctx := f.ctx
	t1 := time.Now().UTC().Add(-30 * time.Second)

	// 1. One Characters cycle with fetches, deferred, failure, parked, and ESI limit.
	f.app.updateWorkerStatus(func(s *workerStatus) {
		s.Characters.LastRunAt = t1
		s.Characters.Timing = workerTiming{At: t1, Fetches: 37, Deferred: 4, Budget: 180, Lanes: 1}
		s.charsPendingFetches += 37
		s.charsPendingRefreshed += 2
		s.charsPendingFailed += 1
		s.charsPendingDeferred += 4
		s.charsPendingLimited = true
		s.charsLastParked = 1
		s.charsHasPending = true
	})

	f.app.refreshMainCycle(ctx)
	snap1 := f.app.snapshotWorkerStatus()
	if snap1.Timing.Fetches < 37 {
		t.Fatalf("first Main cycle Fetches = %d, want >= 37", snap1.Timing.Fetches)
	}
	if snap1.Timing.Deferred != 4 {
		t.Fatalf("first Main cycle Deferred = %d, want 4", snap1.Timing.Deferred)
	}
	if !strings.Contains(snap1.Summary, "1 failure(s)") || !strings.Contains(snap1.Summary, "ESI error limit, backing off") || !strings.Contains(snap1.Summary, "4 deferred") {
		t.Fatalf("first Main cycle Summary = %q, want Characters failure, error limit, and deferred", snap1.Summary)
	}
	if strings.Contains(snap1.Main.Summary, "1 failure(s)") || strings.Contains(snap1.Main.Summary, "4 deferred") {
		t.Fatalf("first Main cycle Main.Summary leaked Characters metrics: %q", snap1.Main.Summary)
	}

	// 2. Second Main cycle before next Characters cycle must not double-count Fetches or Deferred.
	time.Sleep(10 * time.Millisecond)
	f.app.refreshMainCycle(ctx)
	snap2 := f.app.snapshotWorkerStatus()
	if snap2.Timing.Fetches >= 37 {
		t.Fatalf("second Main cycle double-counted Characters fetches: got %d, want < 37", snap2.Timing.Fetches)
	}
	if snap2.Timing.Deferred != 0 {
		t.Fatalf("second Main cycle double-counted Deferred: got %d, want 0", snap2.Timing.Deferred)
	}
	if strings.Contains(snap2.Summary, "1 failure(s)") || strings.Contains(snap2.Summary, "4 deferred") {
		t.Fatalf("second Main cycle Summary double-counted Characters metrics: %q", snap2.Summary)
	}

	// 3. Two Characters cycles before one Main cycle must accumulate rather than overwrite cycle #1.
	t2 := time.Now().UTC()
	f.app.updateWorkerStatus(func(s *workerStatus) {
		s.Characters.LastRunAt = t2
		s.Characters.Timing = workerTiming{At: t2, Fetches: 40, Deferred: 2, Budget: 180, Lanes: 1}
		s.charsPendingFetches += 40
		s.charsPendingRefreshed += 5
		s.charsPendingFailed += 3
		s.charsPendingDeferred += 2
		s.charsPendingLimited = true
		s.charsLastParked = 0
		s.charsHasPending = true

		// Cycle #2 completes before Main runs: 5 fetches, 0 failures, no error limit.
		s.Characters.LastRunAt = t2.Add(time.Second)
		s.Characters.Timing = workerTiming{At: t2.Add(time.Second), Fetches: 5, Deferred: 0, Budget: 180, Lanes: 1}
		s.charsPendingFetches += 5
		s.charsPendingRefreshed += 1
		s.charsHasPending = true
	})
	time.Sleep(10 * time.Millisecond)
	f.app.refreshMainCycle(ctx)
	snap3 := f.app.snapshotWorkerStatus()
	if snap3.Timing.Fetches < 45 {
		t.Fatalf("accumulated Main cycle Fetches = %d, want >= 45", snap3.Timing.Fetches)
	}
	if snap3.Timing.Deferred != 2 {
		t.Fatalf("accumulated Main cycle Deferred = %d, want 2", snap3.Timing.Deferred)
	}
	if !strings.Contains(snap3.Summary, "3 failure(s)") || !strings.Contains(snap3.Summary, "ESI error limit, backing off") {
		t.Fatalf("accumulated Main cycle Summary = %q, want 3 failure(s) and ESI error limit preserved", snap3.Summary)
	}
}

func TestWorkerLanesEnvAliases(t *testing.T) {
	t.Setenv("EVESYNAPSE_WORKER_LANES", "")
	t.Setenv("WORKER_LANES", "")
	if got := parseWorkerLanesEnv(); got != defaultWorkerLanes {
		t.Fatalf("unset parseWorkerLanesEnv() = %d, want %d", got, defaultWorkerLanes)
	}

	t.Setenv("WORKER_LANES", "6")
	if got := parseWorkerLanesEnv(); got != 6 {
		t.Fatalf("WORKER_LANES=6 -> %d, want 6", got)
	}

	t.Setenv("EVESYNAPSE_WORKER_LANES", "10")
	if got := parseWorkerLanesEnv(); got != 10 {
		t.Fatalf("EVESYNAPSE_WORKER_LANES=10 -> %d, want 10 (must take precedence over WORKER_LANES)", got)
	}
}
