package app

import (
	"context"
	"errors"
	"math"
	"math/rand"
	"net/http"
	"testing"
	"time"

	"evesynapse/internal/esi"
)

// learnFixture draws n comps over two monotone features in [0, 1] plus a
// ladder anchor zL, with target f(x) plus noise, seen one hour apart across
// distinct sellers.
func learnFixture(n int, seed int64, f func(x []float64) float64, noise float64) []abyssalLearnRow {
	rng := rand.New(rand.NewSource(seed))
	t0 := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	rows := make([]abyssalLearnRow, n)
	for i := range rows {
		x0, x1 := rng.Float64(), rng.Float64()
		zL := 0.2 * (x0 + x1 - 1)
		x := []float64{x0, x1, zL}
		rows[i] = abyssalLearnRow{
			ItemID:   int64(1000 + i),
			IssuerID: int64(5000 + i%40),
			X:        x,
			W:        1,
			ZL:       zL,
			Y:        f(x) + noise*rng.NormFloat64(),
			Seen:     t0.Add(time.Duration(i) * time.Hour),
		}
	}
	return rows
}

func testFeatureSpec() abyssalFeatureSpec {
	return abyssalFeatureSpec{
		Family:      "test_family",
		Monotone:    []int{+1, +1, +1},
		HasLadderZL: true,
	}
}

// TestAbyssalXGOBoostMonotone: whatever the data says, a better stat
// never lowers the predicted price -- even trained on data where the
// second stat runs backwards -- and negative EVE stats (web strength)
// plus ADC duration orient in the true gameplay direction.
func TestAbyssalXGOBoostMonotone(t *testing.T) {
	rows := learnFixture(300, 1, func(x []float64) float64 { return 0.8*x[0] - 0.4*x[1] }, 0.05)
	m := fitAbyssalTobitXGOBoost(abyssalWeightRows(rows), []int{+1, +1, +1}, false, 80, 42, nil)
	if m == nil {
		t.Fatal("xgoboost returned nil model")
	}
	for _, other := range []float64{0.1, 0.5, 0.9} {
		prev0, prev1 := math.Inf(-1), math.Inf(-1)
		for v := 0.0; v <= 1.0; v += 0.02 {
			p0 := m.Predict([]float64{v, other, 0})
			p1 := m.Predict([]float64{other, v, 0})
			if p0 < prev0-1e-9 || p1 < prev1-1e-9 {
				t.Fatalf("prediction fell as a stat improved at %v (other %v): p0=%v<%v p1=%v<%v",
					v, other, p0, prev0, p1, prev1)
			}
			prev0, prev1 = p0, p1
		}
	}
	if d := m.Predict([]float64{0.9, 0.5, 0}) - m.Predict([]float64{0.1, 0.5, 0}); d < 0.3 {
		t.Errorf("the first stat's premium went unlearned: %v", d)
	}
	// Negative-base stat orientation: -66.93% stasis web is strictly better than -60%.
	if dir := abyssalAttrDirection("stasis_web", 20, true, -60); dir >= 0 {
		t.Errorf("stasis_web speedFactor direction = %v, want -1", dir)
	}
	// Assault Damage Control active duration: longer is strictly better.
	if dir := abyssalAttrDirection("damage_control", abyssalDurationAttr, false, 13000); dir <= 0 {
		t.Errorf("damage_control duration direction = %v, want +1", dir)
	}
}

// TestAbyssalLearnGate: a type whose asks carry a real premium the ladder
// misses earns xgoboost on newer comps it never saw; pure noise or a thin
// corpus stays on the ladder.
func TestAbyssalLearnGate(t *testing.T) {
	spec := testFeatureSpec()
	premium := learnFixture(240, 2, func(x []float64) float64 {
		base := x[2]
		if x[0] > 0.65 {
			base += 0.85 // strong non-linear primary premium above ladder
		}
		return base
	}, 0.08)
	l := abyssalLearnModel(premium, spec)
	if !l.Fit.HasBacktest || !l.Fit.UseModel {
		t.Fatalf("a real premium must earn xgoboost: %+v", l.Fit)
	}
	if !(l.Fit.MAEModel < l.Fit.MAELadder) {
		t.Errorf("model error %v must beat ladder %v", l.Fit.MAEModel, l.Fit.MAELadder)
	}
	const mType = 100e6
	hi, hiLo, hiHi, okHi := l.Predict([]float64{0.9, 0.5, 0.08}, 0.08, 0.08, 0, mType)
	lo, _, _, okLo := l.Predict([]float64{0.2, 0.5, -0.06}, -0.06, -0.06, 0, mType)
	if !okHi || !okLo || !(hi > lo*1.5) {
		t.Errorf("xgoboost must lift premium rolls cleanly: hi=%v lo=%v ok=%v/%v", hi, lo, okHi, okLo)
	}
	if !(hiLo < hi && hi < hiHi) {
		t.Errorf("conformal band must bracket prediction: [%v, %v, %v]", hiLo, hi, hiHi)
	}

	// God-roll tail extrapolation above zLMax must climb strictly rather than flat-clamp.
	atMax, _, _, _ := l.Predict([]float64{1.0, 1.0, l.zLMax}, l.zLMax, l.zLMax, 0, mType)
	pastMax, _, _, _ := l.Predict([]float64{1.0, 1.0, l.zLMax + 0.5}, l.zLMax+0.5, l.zLMax+0.5, 0, mType)
	if !(pastMax > atMax*1.4) {
		t.Errorf("god-roll past zLMax must extrapolate monotonically: atMax=%v pastMax=%v", atMax, pastMax)
	}

	noise := learnFixture(240, 3, func(x []float64) float64 { return x[2] }, 0.35)
	if n := abyssalLearnModel(noise, spec); n.Fit.UseModel {
		t.Errorf("noise over exact ladder must not earn model: %+v", n.Fit)
	}
	if thin := abyssalLearnModel(premium[:20], spec); thin.Fit.HasBacktest || thin.Fit.UseModel {
		t.Errorf("a thin corpus stays on the ladder: %+v", thin.Fit)
	}
}

// TestAbyssalTobitAndBaitResistance: delusional expired asks exert zero upward
// pull via Tobit right-censoring, and a single seller's bait wall cannot move
// the model materially.
func TestAbyssalTobitAndBaitResistance(t *testing.T) {
	spec := testFeatureSpec()
	clean := learnFixture(160, 11, func(x []float64) float64 { return 1.2 * x[0] }, 0.06)
	baseModel := abyssalLearnModel(clean, spec)
	if !baseModel.Fit.UseModel {
		t.Fatalf("baseline model should pass gate: %+v", baseModel.Fit)
	}
	probe := []float64{0.7, 0.5, 0.04}
	baseVal, _, _, _ := baseModel.Predict(probe, 0.04, 0.04, 0, 100e6)

	// Add 50 delusional expired listings asking 10x truth (log +2.3).
	withExpired := append([]abyssalLearnRow(nil), clean...)
	t0 := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 50; i++ {
		withExpired = append(withExpired, abyssalLearnRow{
			ItemID:   int64(9000 + i),
			IssuerID: int64(8000 + i),
			X:        []float64{0.7, 0.5, 0.04},
			Y:        1.2*0.7 + 2.3,
			W:        1.0,
			ZL:       0.04,
			Seen:     t0.Add(time.Duration(i*2) * time.Hour),
			Censored: true,
		})
	}
	expModel := abyssalLearnModel(withExpired, spec)
	expVal, _, _, ok := expModel.Predict(probe, 0.04, 0.04, 0, 100e6)
	if !ok {
		t.Fatalf("model with expired listings failed gate: %+v", expModel.Fit)
	}
	if ratio := expVal / baseVal; ratio > 1.12 {
		t.Errorf("delusional expired asks pulled estimate up too far: base=%v withExpired=%v (%.2fx)", baseVal, expVal, ratio)
	}

	// Add a 15-listing bait wall from a single seller at 10x price.
	withBait := append([]abyssalLearnRow(nil), clean...)
	for i := 0; i < 15; i++ {
		withBait = append(withBait, abyssalLearnRow{
			ItemID:   int64(9500 + i),
			IssuerID: 777777,
			X:        []float64{0.7, 0.5, 0.04},
			Y:        1.2*0.7 + 2.3,
			W:        1.0,
			ZL:       0.04,
			Seen:     t0.Add(time.Duration(i*3) * time.Hour),
		})
	}
	baitModel := abyssalLearnModel(withBait, spec)
	baitVal, _, _, ok := baitModel.Predict(probe, 0.04, 0.04, 0, 100e6)
	if !ok {
		t.Fatalf("model with bait wall failed gate: %+v", baitModel.Fit)
	}
	if ratio := baitVal / baseVal; ratio > 1.10 {
		t.Errorf("single-seller bait wall shifted estimate too far: base=%v withBait=%v (%.2fx)", baseVal, baitVal, ratio)
	}
}

// TestAbyssalLearnTrim: extreme mispaste typos never reach the fit while
// normal listings survive.
func TestAbyssalLearnTrim(t *testing.T) {
	rows := learnFixture(60, 4, func([]float64) float64 { return 0 }, 0.05)
	rows[3].Y, rows[7].Y = 6, -6 // ~400x and 1/400x mispaste
	kept := trimLearnOutliers(rows)
	for _, r := range kept {
		if math.Abs(r.Y) > 1 {
			t.Fatalf("an outlier survived trimming: %+v", r)
		}
	}
	if len(kept) < 55 {
		t.Errorf("trimming took ordinary comps too: kept %d of 60", len(kept))
	}
}

// TestContractExitFromStatus: only a 204 before expiry is a sale,
// and a 403 is final without being one.
func TestContractExitFromStatus(t *testing.T) {
	now := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	status := func(code int) error { return &esi.StatusError{Method: "GET", Code: code} }
	cases := []struct {
		name    string
		err     error
		expires time.Time
		want    contractExit
	}{
		{"still listed", nil, now.Add(48 * time.Hour), exitLive},
		{"accepted before expiry", status(http.StatusNoContent), now.Add(48 * time.Hour), exitSold},
		{"accepted, expiry unknown but ruled out", status(http.StatusNoContent), time.Time{}, exitSold},
		{"204 after expiry", status(http.StatusNoContent), now.Add(-time.Hour), exitGone},
		{"deleted", status(http.StatusNotFound), now.Add(48 * time.Hour), exitGone},
		{"no longer public", status(http.StatusForbidden), now.Add(48 * time.Hour), exitClosed},
		{"server error", status(http.StatusBadGateway), now.Add(48 * time.Hour), exitUnknown},
		{"transport error", errors.New("dial"), now.Add(48 * time.Hour), exitUnknown},
	}
	for _, c := range cases {
		if got := contractExitFromStatus(c.err, c.expires, now); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// TestAbyssalModelCacheParity: reusing a cached family model over identical
// corpus inputs produces identical estimates to a fresh fit, skips refits
// while the corpus is unchanged or inside the hourly window, refits once
// stale and changed, and leaves departed items frozen out of the due queue.
func TestAbyssalModelCacheParity(t *testing.T) {
	ctx := context.Background()
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := app.db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	t0 := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

	exec(`INSERT INTO sde_groups (group_id, name) VALUES (501, 'Test Damage Thing')`)
	exec(`INSERT INTO sde_types (type_id, name, group_id, market_group_id) VALUES
		(60001, 'Abyssal Test Damage', 501, 0), (30001, 'Test Damage II', 501, 9),
		(30010, 'Faction Test Damage', 501, 9), (30011, 'Officer Test Damage', 501, 9),
		(47735, 'Test Mutaplasmid', 501, 0)`)
	exec(`INSERT INTO sde_attribute_types (attribute_id, name, stackable, high_is_good, unit_id, default_value) VALUES
		(64, 'damageMultiplier', 1, 1, 0, 0), (6, 'capacitorNeed', 1, 0, 0, 0), (50, 'cpu', 1, 0, 0, 0)`)
	exec(`INSERT INTO sde_type_attributes (type_id, attribute_id, value) VALUES
		(30001, 64, 2.0), (30001, 6, 10), (30001, 50, 20),
		(30010, 64, 2.3), (30010, 6, 9.5), (30010, 50, 20),
		(30011, 64, 2.6), (30011, 6, 9), (30011, 50, 22)`)
	exec(`INSERT INTO abyssal_family_weights (family, attribute_id, weight, penalty_only) VALUES
		('test_damage_thing', 64, 1.0, false), ('test_damage_thing', 6, 0.25, false),
		('test_damage_thing', 50, 0.5, true)`)
	exec(`INSERT INTO abyssal_ranges (mutator_type_id, attribute_id, min_mult, max_mult) VALUES
		(47735, 64, 0.90, 1.25), (47735, 6, 0.90, 1.20), (47735, 50, 0.85, 1.40)`)
	exec(`INSERT INTO market_region_stats (region_id, type_id, best_sell, isk_traded_7d, avg_vol_7d, updated_at) VALUES
		(10000002, 30001, 100000000, 100000000, 1, $1), (10000002, 47735, 60000000, 60000000, 1, $1),
		(10000002, 30010, 300000000, 300000000, 1, $1), (10000002, 30011, 2000000000, 2000000000, 1, $1)`, t0)

	r64 := abyssalRange{MinMult: 0.90, MaxMult: 1.25}
	r6 := abyssalRange{MinMult: 0.90, MaxMult: 1.20}
	r50 := abyssalRange{MinMult: 0.85, MaxMult: 1.40}
	seedItem := func(itemID, contractID int64, p64, p6, p50, ask float64, seen time.Time, departed bool) {
		t.Helper()
		attrs := mustAbyssalJSON(t, []abyssalRollKV{
			{AttributeID: 64, Value: rollAt(2.0, r64, p64, true)},
			{AttributeID: 6, Value: rollAt(10, r6, p6, false)},
			{AttributeID: 50, Value: rollAt(20, r50, p50, false)},
		})
		exec(`INSERT INTO abyssal_items (item_id, type_id, source_type_id, mutator_type_id, created_by,
			attributes, fetched_at, first_seen_at, last_seen_at)
			VALUES ($1, 60001, 30001, 47735, 9001, $2, $3, $3, $3)`, itemID, attrs, seen)
		if departed {
			exec(`INSERT INTO abyssal_sightings (item_id, contract_id, contract_type, price, region_id,
				location_id, date_expired, first_seen_at, last_seen_at, departed_at, depart_kind,
				issuer_id, abyssal_lines, wanted_lines, other_lines, other_unpriced, other_value)
				VALUES ($1, $2, 'item_exchange', $3, 10000002, 60003760, $4, $5, $5, $6, 'expired',
				$7, 1, 0, 0, 0, 0)`,
				itemID, contractID, ask, seen.Add(7*24*time.Hour), seen, seen.Add(2*time.Hour), itemID)
		} else {
			exec(`INSERT INTO abyssal_sightings (item_id, contract_id, contract_type, price, region_id,
				location_id, date_expired, first_seen_at, last_seen_at,
				issuer_id, abyssal_lines, wanted_lines, other_lines, other_unpriced, other_value)
				VALUES ($1, $2, 'item_exchange', $3, 10000002, 60003760, $4, $5, $5,
				$6, 1, 0, 0, 0, 0)`,
				itemID, contractID, ask, seen.Add(7*24*time.Hour), seen, itemID)
		}
	}

	// Seed 80 live items with a clear monotone premium on top damage rolls
	// so the learned correction earns UseModel = true on holdout backtest.
	const liveCount = 80
	rng := rand.New(rand.NewSource(42))
	for i := 0; i < liveCount; i++ {
		p64 := rng.Float64()
		p6 := rng.Float64()
		p50 := 0.3 + 0.6*rng.Float64()
		baseAsk := 100e6 * math.Exp(2.2*p64)
		if p64 > 0.7 {
			baseAsk *= 1.45
		}
		baseAsk *= math.Exp(0.04 * rng.NormFloat64())
		seedItem(int64(910000+i), int64(710000+i), p64, p6, p50, baseAsk, t0.Add(-time.Duration(liveCount-i)*time.Hour), false)
	}
	// Seed one already-scored departed item; it must stay frozen.
	frozenAt := t0.Add(-12 * time.Hour)
	seedItem(999001, 799001, 0.5, 0.5, 0.5, 180e6, t0.Add(-24*time.Hour), true)
	exec(`UPDATE abyssal_items SET family = 'test_damage_thing', score = 0.5, est_value = 180000000, ladder_value = 180000000, scored_at = $1 WHERE item_id = 999001`, frozenAt)

	// Initial scoring populates score and ladder_value on the 80 live items.
	if n := app.scoreAbyssalItemsAtWithin(ctx, t0, abyssalScoreBatch, 0); n != liveCount {
		t.Fatalf("initial pass scored %d, want %d (departed item must stay frozen)", n, liveCount)
	}
	frozen, err := q.GetAbyssalItem(ctx, 999001)
	if err != nil || !frozen.ScoredAt.Valid || !frozen.ScoredAt.Time.Equal(frozenAt) {
		t.Fatalf("departed item rescored: %+v (err=%v)", frozen.ScoredAt, err)
	}

	// Capture the pre-pass state of all 80 live items so we can run both a
	// fresh-fit pass and a cached-model pass from the exact same DB snapshot
	// at the exact same timestamp t1.
	t1 := t0.Add(4 * time.Hour)
	type itemSnap struct {
		id                         int64
		score, est, lo, hi, ladder float64
		basis, scope, mBasis       string
		comps                      int64
		premium, calib             float64
	}
	readSnaps := func() []itemSnap {
		t.Helper()
		out := make([]itemSnap, liveCount)
		for i := 0; i < liveCount; i++ {
			id := int64(910000 + i)
			ab, err := q.GetAbyssalItem(ctx, id)
			if err != nil {
				t.Fatalf("get item %d: %v", id, err)
			}
			out[i] = itemSnap{
				id: id, score: ab.Score.Float64, est: ab.EstValue.Float64,
				lo: ab.EstLow.Float64, hi: ab.EstHigh.Float64, ladder: ab.LadderValue.Float64,
				basis: ab.EstBasis, scope: ab.EstScope, mBasis: ab.MarketBasis,
				comps: ab.EstComps, premium: ab.PremiumMult, calib: ab.MarketCalib,
			}
		}
		return out
	}
	pre := readSnaps()
	restorePre := func(scoredAt time.Time) {
		t.Helper()
		for _, s := range pre {
			exec(`UPDATE abyssal_items SET score = $2, est_value = $3, est_low = $4, est_high = $5,
				ladder_value = $6, est_basis = $7, est_scope = $8, market_basis = $9,
				est_comps = $10, premium_mult = $11, market_calib = $12, scored_at = $13
				WHERE item_id = $1`,
				s.id, s.score, s.est, s.lo, s.hi, s.ladder, s.basis, s.scope, s.mBasis, s.comps, s.premium, s.calib, scoredAt)
		}
	}

	// Pass A (fresh fit): empty cache at t1.
	app.abyssalModelsMu.Lock()
	app.abyssalModels = nil
	app.abyssalModelsMu.Unlock()
	restorePre(t1.Add(-4 * time.Hour))
	if n := app.scoreAbyssalItemsAtWithin(ctx, t1, abyssalScoreBatch, 0); n != liveCount {
		t.Fatalf("fresh pass scored %d, want %d", n, liveCount)
	}
	freshOut := readSnaps()
	fitA, err := q.GetAbyssalFamilyFit(ctx, "test_damage_thing")
	if err != nil {
		t.Fatalf("read family fit: %v", err)
	}
	if !fitA.UseModel || !fitA.FittedAt.Equal(t1) {
		t.Fatalf("fresh fit = %+v, want UseModel=true FittedAt=%v", fitA, t1)
	}

	// Pass B (cached model): identical DB state and timestamp t1, cache warm.
	restorePre(t1.Add(-4 * time.Hour))
	if n := app.scoreAbyssalItemsAtWithin(ctx, t1, abyssalScoreBatch, 0); n != liveCount {
		t.Fatalf("cached pass scored %d, want %d", n, liveCount)
	}
	cachedOut := readSnaps()
	for i := range freshOut {
		if freshOut[i] != cachedOut[i] {
			t.Fatalf("item %d mismatch: fresh=%+v cached=%+v", freshOut[i].id, freshOut[i], cachedOut[i])
		}
	}

	// Unchanged corpus after > 1h: must still hit cache and skip refit.
	t2 := t1.Add(4 * time.Hour)
	if n := app.scoreAbyssalItemsAtWithin(ctx, t2, abyssalScoreBatch, 0); n != liveCount {
		t.Fatalf("unchanged pass at t2 scored %d, want %d", n, liveCount)
	}
	fitAfterUnchanged, err := q.GetAbyssalFamilyFit(ctx, "test_damage_thing")
	if err != nil || !fitAfterUnchanged.FittedAt.Equal(t1) {
		t.Fatalf("unchanged corpus refit at t2: fitted_at=%v, want %v (err=%v)", fitAfterUnchanged.FittedAt, t1, err)
	}

	// New sighting inside 1h of t1: hourly refit cap still reuses cached model.
	tWithin := t1.Add(30 * time.Minute)
	seedItem(920001, 720001, 0.85, 0.6, 0.7, 900e6, tWithin, false)
	if n := app.scoreAbyssalItemsAtWithin(ctx, tWithin, abyssalScoreBatch, 0); n != 1 {
		t.Fatalf("new item pass scored %d, want 1", n)
	}
	fitThrottled, err := q.GetAbyssalFamilyFit(ctx, "test_damage_thing")
	if err != nil || !fitThrottled.FittedAt.Equal(t1) {
		t.Fatalf("refit inside 1h window: fitted_at=%v, want %v (err=%v)", fitThrottled.FittedAt, t1, err)
	}

	// Once >= 1h has elapsed and the corpus changed, the next pass refits.
	tAfter := t1.Add(90 * time.Minute)
	seedItem(920002, 720002, 0.82, 0.55, 0.65, 850e6, tAfter, false)
	if n := app.scoreAbyssalItemsAtWithin(ctx, tAfter, abyssalScoreBatch, 0); n != 1 {
		t.Fatalf("post-window item pass scored %d, want 1", n)
	}
	fitRefit, err := q.GetAbyssalFamilyFit(ctx, "test_damage_thing")
	if err != nil || !fitRefit.FittedAt.Equal(tAfter) {
		t.Fatalf("changed corpus after 1h did not refit: fitted_at=%v, want %v (err=%v)", fitRefit.FittedAt, tAfter, err)
	}

	// The departed item remained frozen through every pass.
	frozen, err = q.GetAbyssalItem(ctx, 999001)
	if err != nil || !frozen.ScoredAt.Valid || !frozen.ScoredAt.Time.Equal(frozenAt) {
		t.Fatalf("departed item was rescored: %+v (err=%v)", frozen.ScoredAt, err)
	}
}

// TestAbyssalTailNoDoubleCountOrRecreationOvershoot: an officer-tier roll
// inside the top 2% of training data or with an extreme recreation cost
// must stay anchored to the learned market price rather than double-counting
// the 98th-to-100th percentile jump or inflating toward expected rolling cost.
func TestAbyssalTailNoDoubleCountOrRecreationOvershoot(t *testing.T) {
	rng := rand.New(rand.NewSource(29))
	t0 := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	spec := abyssalFeatureSpec{
		Family:      "test_officer_tail",
		Monotone:    []int{+1, +1, +1, +1},
		HasLadderZL: true,
		HasRecZ:     true,
	}
	var rows []abyssalLearnRow
	// 200 rolls spanning T2 -> Faction -> Deadspace (zL in [-0.4, 1.2], zRec in [0, 2.2]).
	for i := 0; i < 200; i++ {
		x0, x1 := rng.Float64()*0.85, rng.Float64()*0.85
		zL := 1.4*x0 + 0.3*x1 - 0.3
		zRec := 1.8*x0 + 0.6*x1 + 0.1
		y := 2.2*x0 + 0.5*x1 + 0.08*rng.NormFloat64()
		rows = append(rows, abyssalLearnRow{
			ItemID:   int64(2000 + i),
			IssuerID: int64(6000 + i%40),
			X:        []float64{x0, x1, zL, zRec},
			W:        1,
			ZL:       zL,
			ZRec:     zRec,
			Y:        y,
			Seen:     t0.Add(time.Duration(i) * time.Hour),
		})
	}
	// 12 top-tier Officer rolls (top ~5%): zL = 1.6, zRec in [3.2, 3.8], market price ~ 3.0 in log (20x M_type).
	for i := 0; i < 12; i++ {
		x0 := 0.90 + 0.08*rng.Float64()
		x1 := 0.85 + 0.10*rng.Float64()
		zL := 1.6
		zRec := 3.2 + 0.6*rng.Float64()
		y := 3.0 + 0.06*rng.NormFloat64()
		rows = append(rows, abyssalLearnRow{
			ItemID:   int64(3000 + i),
			IssuerID: int64(7000 + i),
			X:        []float64{x0, x1, zL, zRec},
			W:        1,
			ZL:       zL,
			ZRec:     zRec,
			Y:        y,
			Seen:     t0.Add(time.Duration(200+i) * time.Hour),
		})
	}

	l := abyssalLearnModel(rows, spec)
	if !l.Fit.UseModel {
		t.Fatalf("expected xgoboost model to pass gate: %+v", l.Fit)
	}
	if l.zLMax < 1.59 {
		t.Fatalf("expected officer rows to survive outlier trimming: zLMax=%v", l.zLMax)
	}

	const mType = 1e9 // 1B basket -> officer market ~20B, extreme recreation ~88B (zRec ~ 4.48)
	zL := l.zLMax
	zRec := math.Log(88.0)
	x := []float64{0.97, 0.90, zL, zRec}
	val, lo, hi, ok := l.Predict(x, zL, zRec, 0, mType)
	if !ok {
		t.Fatal("Predict returned !ok")
	}
	// Point estimate must stay grounded near the learned ~20B officer market,
	// not double-count or shoot up toward the 88B recreation cost.
	if val > 35e9 {
		t.Errorf("extreme zRec inflated point estimate toward recreation cost: got %.2fB (want <= 35B)", val/1e9)
	}
	if !(lo < val && val < hi) {
		t.Errorf("likely band must bracket estimate: [%.2fB, %.2fB, %.2fB]", lo/1e9, val/1e9, hi/1e9)
	}
	// Higher zRec past zRecMax must widen upper band without inflating point estimate.
	valAtMax, _, hiAtMax, ok := l.Predict([]float64{0.97, 0.90, zL, l.zRecMax}, zL, l.zRecMax, 0, mType)
	if !ok {
		t.Fatal("Predict at zRecMax returned !ok")
	}
	if val > valAtMax*1.01 {
		t.Errorf("zRec past zRecMax inflated point estimate: atMax=%.2fB pastMax=%.2fB", valAtMax/1e9, val/1e9)
	}
	if !(hi > hiAtMax) {
		t.Errorf("zRec past zRecMax should widen upper uncertainty band: hiAtMax=%.2fB hi=%.2fB", hiAtMax/1e9, hi/1e9)
	}
}
