package app

import (
	"context"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	db "evesynapse/internal/db/sqlc"
)

// The worker refreshes several characters at once. Each character is
// worked through by one goroutine from start to finish, in due order,
// so one slow answer from ESI does not hold up everybody behind it.
// Everything a character's pass stores is keyed by that character, and
// what the passes share (the fetch allowance, the ESI client, the name
// caches) was already safe to use from several goroutines, because
// pages fetch alongside the worker.

// Bounds on EVESYNAPSE_WORKER_LANES / WORKER_LANES and WORKER_LANES_MAX.
// ESI's rate limits are per character, so lanes do not add up against
// one budget; what they share is the application's error limit, the
// fixed per-cycle fetch allowance, and the database pool.
const (
	defaultWorkerLanes    = 4
	defaultWorkerLanesMax = 12
	mostWorkerLanes       = 16
	// maxLanesPerUser caps how many characters of the same user_id
	// may run concurrently, so one heavy multi-alt account cannot
	// starve other users' characters.
	maxLanesPerUser = 2

	adaptiveLaneStep          = 2
	adaptiveScaleUpStreak     = 2
	adaptiveScaleDownStreak   = 3
	adaptivePoolMinReserve    = 6
	adaptiveESIMinClampRemain = 50
	adaptiveESICapRemain      = 75
)

// fetchesPerLane sizes the default fetch allowance: what one lane,
// fetching one after another at about 0.3 seconds each, gets through
// in well under the cycle's minute.
const fetchesPerLane = 120

// parseWorkerLanes reads WORKER_LANES / EVESYNAPSE_WORKER_LANES: the
// default when unset or unreadable, else the number kept between 1
// and mostWorkerLanes.
func parseWorkerLanes(raw string) int {
	return intSetting("WORKER_LANES", raw, 1, mostWorkerLanes, defaultWorkerLanes)
}

func workerLanesEnvRaw() (string, bool) {
	if raw := strings.TrimSpace(os.Getenv("EVESYNAPSE_WORKER_LANES")); raw != "" {
		return raw, true
	}
	if raw := strings.TrimSpace(os.Getenv("WORKER_LANES")); raw != "" {
		return raw, true
	}
	return "", false
}

func parseWorkerLanesEnv() int {
	lanes, _ := parseWorkerLanesEnvConfig()
	return lanes
}

// parseWorkerLanesEnvConfig returns the configured baseline/fixed lane
// count and whether WORKER_LANES / EVESYNAPSE_WORKER_LANES was explicitly
// set (which pins fixed lanes and disables adaptive scaling).
func parseWorkerLanesEnvConfig() (lanes int, fixed bool) {
	raw, set := workerLanesEnvRaw()
	if !set {
		return defaultWorkerLanes, false
	}
	return parseWorkerLanes(raw), true
}

// parseWorkerLanesMax reads WORKER_LANES_MAX: defaultWorkerLanesMax when
// unset or unreadable, else kept between defaultWorkerLanes and
// mostWorkerLanes.
func parseWorkerLanesMax(raw string) int {
	return intSetting("WORKER_LANES_MAX", raw, defaultWorkerLanes, mostWorkerLanes, defaultWorkerLanesMax)
}

func parseWorkerLanesMaxEnv() int {
	return parseWorkerLanesMax(os.Getenv("WORKER_LANES_MAX"))
}

// workerLanes is the configured baseline or fixed lane count. A Config
// that was not loaded from the environment (the test fixtures) has one
// lane: the cycle in its old order, one character at a time.
// fetchesPerCycle uses this baseline so adaptive scaling never multiplies
// the total per-cycle ESI fetch budget.
func (app *Application) workerLanes() int {
	if app.cfg.workerLanes > 0 {
		return app.cfg.workerLanes
	}
	return 1
}

// adaptiveLanesEnabled reports whether multi-user adaptive lane scaling
// is active (WORKER_LANES unset and WORKER_LANES_MAX configured).
func (app *Application) adaptiveLanesEnabled() bool {
	return !app.cfg.workerLanesFixed && app.cfg.workerLanesMax > 0
}

// adaptiveLaneBounds returns the floor and ceiling for adaptive scaling.
func (app *Application) adaptiveLaneBounds() (minLanes, maxLanes int) {
	minLanes = app.workerLanes()
	if minLanes < defaultWorkerLanes {
		minLanes = defaultWorkerLanes
	}
	maxLanes = app.cfg.workerLanesMax
	if maxLanes < minLanes {
		maxLanes = minLanes
	}
	if maxLanes > mostWorkerLanes {
		maxLanes = mostWorkerLanes
	}
	return minLanes, maxLanes
}

// currentWorkerLanes returns the active Characters lane count (the
// adaptive controller's current value when adaptive mode is enabled,
// otherwise the fixed/baseline workerLanes).
func (app *Application) currentWorkerLanes() int {
	if !app.adaptiveLanesEnabled() {
		return app.workerLanes()
	}
	minLanes, _ := app.adaptiveLaneBounds()
	return app.adaptiveLanes.currentLanes(minLanes)
}

// adaptiveLaneInput holds one cycle's backlog and safety-headroom
// measurements for adaptiveLaneController.evaluate.
type adaptiveLaneInput struct {
	MinLanes       int
	MaxLanes       int
	DueChars       int
	DueUsers       int
	OverdueUsers   int
	OverdueMax     time.Duration
	PoolMaxConns   int
	PoolInUse      int
	ESIHardLimited bool
	ESIErrorRemain int
	ESIErrorKnown  bool
}

// adaptiveLaneController tracks stateful multi-user lane scaling with
// hysteresis (2 backlogged cycles to step up by +2, 3 clear cycles to
// step down by -2) and immediate safety clamps on DB pool or ESI error
// budget pressure.
type adaptiveLaneController struct {
	mu         sync.Mutex
	current    int
	upStreak   int
	downStreak int
}

func (c *adaptiveLaneController) currentLanes(minLanes int) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current < minLanes {
		return minLanes
	}
	return c.current
}

// evaluate computes and stores the lane count for the next Characters
// cycle. Single-user backlogs (DueUsers < 2) never trigger scale-up;
// DB pool and ESI error-budget ceilings clamp immediately without
// waiting for cooldown.
func (c *adaptiveLaneController) evaluate(in adaptiveLaneInput) int {
	minLanes := in.MinLanes
	if minLanes < 1 {
		minLanes = defaultWorkerLanes
	}
	maxLanes := in.MaxLanes
	if maxLanes < minLanes {
		maxLanes = minLanes
	}
	if maxLanes > mostWorkerLanes {
		maxLanes = mostWorkerLanes
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.current < minLanes {
		c.current = minLanes
	}
	if c.current > maxLanes {
		c.current = maxLanes
	}

	// Hard safety ceilings apply immediately (no hysteresis delay).
	safetyCap := maxLanes
	if in.PoolMaxConns > 0 {
		reserve := in.PoolMaxConns / 3
		if reserve < adaptivePoolMinReserve {
			reserve = adaptivePoolMinReserve
		}
		available := in.PoolMaxConns - in.PoolInUse - reserve
		if available < minLanes {
			available = minLanes
		}
		if available < safetyCap {
			safetyCap = available
		}
	}
	if in.ESIHardLimited || (in.ESIErrorKnown && in.ESIErrorRemain <= adaptiveESIMinClampRemain) {
		safetyCap = minLanes
	} else if in.ESIErrorKnown && in.ESIErrorRemain < adaptiveESICapRemain {
		esiCap := minLanes + adaptiveLaneStep
		if esiCap > maxLanes {
			esiCap = maxLanes
		}
		if esiCap < safetyCap {
			safetyCap = esiCap
		}
	}
	if safetyCap < minLanes {
		safetyCap = minLanes
	}

	if safetyCap < c.current {
		c.current = safetyCap
		c.upStreak = 0
		c.downStreak = 0
		return c.current
	}

	// Multi-user backlog gating: a single heavy account (DueUsers < 2)
	// must never trigger adaptive scale-up.
	desired := minLanes
	if in.DueUsers >= 2 && in.DueChars > minLanes {
		target := in.DueUsers
		if target < minLanes {
			target = minLanes
		}
		if in.OverdueUsers >= 2 {
			switch {
			case in.OverdueMax >= 5*time.Minute:
				target += 4
			case in.OverdueMax >= 2*time.Minute:
				target += 2
			}
		}
		if target > in.DueChars {
			target = in.DueChars
		}
		if target > desired {
			desired = target
		}
	}
	if desired > safetyCap {
		desired = safetyCap
	}
	if desired < minLanes {
		desired = minLanes
	}

	switch {
	case desired > c.current:
		c.upStreak++
		c.downStreak = 0
		if c.upStreak >= adaptiveScaleUpStreak {
			next := c.current + adaptiveLaneStep
			if next > desired {
				next = desired
			}
			c.current = next
			c.upStreak = 0
		}
	case desired < c.current:
		c.downStreak++
		c.upStreak = 0
		if c.downStreak >= adaptiveScaleDownStreak {
			next := c.current - adaptiveLaneStep
			if next < desired {
				next = desired
			}
			if next < minLanes {
				next = minLanes
			}
			c.current = next
			c.downStreak = 0
		}
	default:
		c.upStreak = 0
		c.downStreak = 0
	}

	return c.current
}

// minTierHold returns the shortest hold interval for tier so dormant and
// asleep characters held back by design do not look overdue to adaptive
// lane scaling.
func minTierHold(tier warmTier) time.Duration {
	switch tier {
	case tierWatched:
		return 2 * time.Minute
	case tierRecent:
		return 5 * time.Minute
	case tierDormant:
		return 30 * time.Minute
	case tierAsleep:
		return 2 * time.Hour
	}
	return 0
}

// selectWorkerLanes picks the lane count for the Characters cycle:
// fixed override when WORKER_LANES is set or test fixtures run without
// adaptive config, otherwise evaluated through adaptiveLanes.
func (app *Application) selectWorkerLanes(now time.Time, eligible []db.Character, due map[int64]time.Time) int {
	if !app.adaptiveLanesEnabled() {
		return app.workerLanes()
	}
	minLanes, maxLanes := app.adaptiveLaneBounds()
	dueUserSet := make(map[int64]struct{})
	overdueUserSet := make(map[int64]struct{})
	dueChars := 0
	var overdueMax time.Duration

	for _, ch := range eligible {
		ukey := ch.UserID
		if ukey == 0 {
			ukey = -ch.CharacterID
		}
		if due == nil {
			dueChars++
			dueUserSet[ukey] = struct{}{}
			continue
		}
		tier := app.tierOf(ch, now)
		at, known := due[ch.CharacterID]
		if !known || at.IsZero() {
			dueChars++
			dueUserSet[ukey] = struct{}{}
			if tier == tierActive || tier == tierWatched || tier == tierRecent {
				overdueUserSet[ukey] = struct{}{}
				if overdueMax < 2*time.Minute {
					overdueMax = 2 * time.Minute
				}
			}
			continue
		}
		effectiveDue := at.Add(minTierHold(tier))
		if !effectiveDue.After(now) {
			dueChars++
			dueUserSet[ukey] = struct{}{}
			if age := now.Sub(effectiveDue); age >= 2*time.Minute {
				overdueUserSet[ukey] = struct{}{}
				if age > overdueMax {
					overdueMax = age
				}
			}
		}
	}

	in := adaptiveLaneInput{
		MinLanes:     minLanes,
		MaxLanes:     maxLanes,
		DueChars:     dueChars,
		DueUsers:     len(dueUserSet),
		OverdueUsers: len(overdueUserSet),
		OverdueMax:   overdueMax,
	}
	if app.pool != nil {
		stat := app.pool.Stat()
		in.PoolMaxConns = int(stat.MaxConns())
		in.PoolInUse = int(stat.AcquiredConns())
	}
	if app.esi != nil {
		in.ESIHardLimited = app.esi.HardLimitActive(now)
		remain, resetUnix := app.esi.ErrorBudgetStatus()
		if resetUnix > 0 && now.Unix() < resetUnix {
			in.ESIErrorKnown = true
			in.ESIErrorRemain = remain
		}
	}
	return app.adaptiveLanes.evaluate(in)
}

type budgetRole string

const (
	budgetRoleCharacters budgetRole = "characters"
	budgetRoleMain       budgetRole = "main"
	cycleBudgetWindow               = time.Minute
)

// partitionCycleFetches splits the fixed total cycle fetch ceiling into
// three buckets: Characters' 50% guaranteed reserve, Main's 25% guaranteed
// reserve, and a 25% shared pool available first-come-first-served to either
// worker. Small totals are handled explicitly so the three buckets always sum
// to total.
func partitionCycleFetches(total int) (charsReserve, mainReserve, shared int) {
	if total <= 0 {
		return 0, 0, 0
	}
	switch total {
	case 1:
		return 1, 0, 0
	case 2:
		return 1, 1, 0
	case 3:
		return 2, 1, 0
	}
	charsReserve = total / 2
	mainReserve = total / 4
	shared = total - charsReserve - mainReserve
	return charsReserve, mainReserve, shared
}

// sharedCycleBudget is a contemporaneous, mutex-protected 3-bucket fetch
// allowance shared between Characters and Main within a single cycle window.
// Characters draws from charsReserve first and then shared; Main draws from
// mainReserve first and then shared. Neither side can starve the other's
// reserve and charsTaken + mainTaken <= total holds at every instant.
type sharedCycleBudget struct {
	mu           sync.Mutex
	windowStart  time.Time
	total        int
	charsReserve int
	mainReserve  int
	shared       int
	charsTaken   int
	mainTaken    int

	charsCapHit                bool
	charsCapHitWithOtherUnused bool
	mainCapHit                 bool
	mainCapHitWithOtherUnused  bool
}

func newSharedCycleBudget(total int, now time.Time) *sharedCycleBudget {
	if total < 0 {
		total = 0
	}
	cRes, mRes, sh := partitionCycleFetches(total)
	return &sharedCycleBudget{
		windowStart:  now,
		total:        total,
		charsReserve: cRes,
		mainReserve:  mRes,
		shared:       sh,
	}
}

func (s *sharedCycleBudget) forRole(role budgetRole) *fetchBudget {
	return &fetchBudget{
		shared: s,
		role:   role,
	}
}

func (s *sharedCycleBudget) take(role budgetRole) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch role {
	case budgetRoleCharacters:
		if s.charsReserve > 0 {
			s.charsReserve--
			s.charsTaken++
			return true
		}
		if s.shared > 0 {
			s.shared--
			s.charsTaken++
			return true
		}
		s.charsCapHit = true
		if s.mainReserve > 0 {
			s.charsCapHitWithOtherUnused = true
		}
		return false
	case budgetRoleMain:
		if s.mainReserve > 0 {
			s.mainReserve--
			s.mainTaken++
			return true
		}
		if s.shared > 0 {
			s.shared--
			s.mainTaken++
			return true
		}
		s.mainCapHit = true
		if s.charsReserve > 0 {
			s.mainCapHitWithOtherUnused = true
		}
		return false
	default:
		return false
	}
}

func (s *sharedCycleBudget) exhausted(role budgetRole) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch role {
	case budgetRoleCharacters:
		return s.charsReserve <= 0 && s.shared <= 0
	case budgetRoleMain:
		return s.mainReserve <= 0 && s.shared <= 0
	default:
		return true
	}
}

func (s *sharedCycleBudget) taken(role budgetRole) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch role {
	case budgetRoleCharacters:
		return s.charsTaken
	case budgetRoleMain:
		return s.mainTaken
	default:
		return 0
	}
}

func (s *sharedCycleBudget) hitCap(role budgetRole) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch role {
	case budgetRoleCharacters:
		return s.charsCapHit
	case budgetRoleMain:
		return s.mainCapHit
	default:
		return false
	}
}

func (s *sharedCycleBudget) hitCapWithOtherUnused(role budgetRole) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch role {
	case budgetRoleCharacters:
		return s.charsCapHitWithOtherUnused
	case budgetRoleMain:
		return s.mainCapHitWithOtherUnused
	default:
		return false
	}
}

func (s *sharedCycleBudget) otherUnused(role budgetRole) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch role {
	case budgetRoleCharacters:
		return s.mainReserve > 0
	case budgetRoleMain:
		return s.charsReserve > 0
	default:
		return false
	}
}

func (app *Application) resetCycleBudget() {
	app.cycleBudgetMu.Lock()
	app.cycleBudget = nil
	app.cycleBudgetMu.Unlock()
}

func (app *Application) cycleFetchBudget(role budgetRole, now time.Time) *fetchBudget {
	total := app.fetchesPerCycle()
	app.cycleBudgetMu.Lock()
	defer app.cycleBudgetMu.Unlock()
	if app.cycleBudget == nil || app.cycleBudget.total != total || now.Sub(app.cycleBudget.windowStart) >= cycleBudgetWindow || now.Before(app.cycleBudget.windowStart) {
		app.cycleBudget = newSharedCycleBudget(total, now)
	}
	return app.cycleBudget.forRole(role)
}

// interleaveCharactersByUser reorders characters into priority buckets
// (priority-flagged characters first, then Active -> Watched -> Recent
// -> Dormant -> Asleep) and interleaves characters round-robin by
// user_id within each bucket. Each user's internal due order is
// preserved, and users are ordered by their earliest character's
// position in the bucket so the most-overdue user still goes first.
func interleaveCharactersByUser(characters []db.Character, priorityIDs []int64, tierOf func(db.Character) warmTier) []db.Character {
	if len(characters) <= 1 {
		return characters
	}
	prioritySet := make(map[int64]bool, len(priorityIDs))
	for _, id := range priorityIDs {
		prioritySet[id] = true
	}
	const numBuckets = 6 // 0: priority, 1: active, 2: watched, 3: recent, 4: dormant, 5: asleep
	var buckets [numBuckets][]db.Character
	for _, ch := range characters {
		b := 4
		if prioritySet[ch.CharacterID] {
			b = 0
		} else {
			switch tierOf(ch) {
			case tierActive:
				b = 1
			case tierWatched:
				b = 2
			case tierRecent:
				b = 3
			case tierDormant:
				b = 4
			case tierAsleep:
				b = 5
			}
		}
		buckets[b] = append(buckets[b], ch)
	}
	out := make([]db.Character, 0, len(characters))
	for _, bucket := range buckets {
		out = append(out, roundRobinByUser(bucket)...)
	}
	return out
}

// roundRobinByUser deals characters round-robin across user_id while
// keeping each user's internal order and ordering users by first
// appearance. Characters with UserID == 0 are treated as distinct
// independent entries so they do not bucket together.
func roundRobinByUser(chars []db.Character) []db.Character {
	if len(chars) <= 1 {
		return chars
	}
	var userOrder []int64
	byUser := make(map[int64][]db.Character)
	for _, ch := range chars {
		key := ch.UserID
		if key == 0 {
			key = -ch.CharacterID
		}
		if _, seen := byUser[key]; !seen {
			userOrder = append(userOrder, key)
		}
		byUser[key] = append(byUser[key], ch)
	}
	if len(userOrder) <= 1 {
		return chars
	}
	out := make([]db.Character, 0, len(chars))
	for round := 0; len(out) < len(chars); round++ {
		for _, uid := range userOrder {
			list := byUser[uid]
			if round < len(list) {
				out = append(out, list[round])
			}
		}
	}
	return out
}

// keyedLocks is one lock per id, made the first time the id is locked.
// They are never dropped: one small lock per character or user ever seen.
type keyedLocks struct {
	mu    sync.Mutex
	locks map[int64]*sync.Mutex
}

// lock takes id's lock and returns what releases it.
func (k *keyedLocks) lock(id int64) (unlock func()) {
	k.mu.Lock()
	if k.locks == nil {
		k.locks = map[int64]*sync.Mutex{}
	}
	l := k.locks[id]
	if l == nil {
		l = &sync.Mutex{}
		k.locks[id] = l
	}
	k.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// refreshCharactersWithLanes runs the character pass with up to lanes
// concurrent goroutines while capping concurrency per user_id at
// maxLanesPerUser (2) so one heavy multi-alt user cannot starve
// everyone else. Lanes skip queued characters of a user currently at
// cap rather than blocking behind them. UserID == 0 is exempt from the
// per-user cap, and totalInFlight == 0 guarantees progress without
// stalling. It stops handing out characters once the fetch allowance is
// spent (the rest are counted as deferred), once ESI says to back off,
// or when ctx ends.
func (c *cycleState) refreshCharactersWithLanes(ctx context.Context, characters []db.Character, lanes int) {
	if len(characters) == 0 {
		return
	}
	if lanes < 1 {
		lanes = 1
	}
	if lanes > len(characters) {
		lanes = len(characters)
	}

	pending := append([]db.Character(nil), characters...)
	inFlight := make(map[int64]int)
	totalInFlight := 0
	var mu sync.Mutex
	cond := sync.NewCond(&mu)
	deferredRecorded := false

	stopWake := context.AfterFunc(ctx, func() {
		mu.Lock()
		cond.Broadcast()
		mu.Unlock()
	})
	defer stopWake()

	nextJob := func() (db.Character, bool) {
		mu.Lock()
		defer mu.Unlock()
		for {
			if len(pending) == 0 || ctx.Err() != nil || c.halt.Load() {
				return db.Character{}, false
			}
			if c.allowance.exhausted() {
				if !deferredRecorded {
					c.deferred = len(pending)
					deferredRecorded = true
				}
				pending = nil
				cond.Broadcast()
				return db.Character{}, false
			}
			// Pick the first character whose user has room under maxLanesPerUser.
			for i, ch := range pending {
				if lanes == 1 || ch.UserID == 0 || inFlight[ch.UserID] < maxLanesPerUser {
					pending = append(pending[:i], pending[i+1:]...)
					if ch.UserID != 0 {
						inFlight[ch.UserID]++
					}
					totalInFlight++
					return ch, true
				}
			}
			// Safety fallback: if no lane is running, never stall on a remaining user.
			if totalInFlight == 0 {
				ch := pending[0]
				pending = pending[1:]
				if ch.UserID != 0 {
					inFlight[ch.UserID]++
				}
				totalInFlight++
				return ch, true
			}
			// Every remaining character belongs to a user currently at its
			// per-user cap; wait until a running lane finishes one.
			cond.Wait()
		}
	}

	doneJob := func(userID int64, one *cycleState) {
		mu.Lock()
		if userID != 0 {
			inFlight[userID]--
			if inFlight[userID] <= 0 {
				delete(inFlight, userID)
			}
		}
		totalInFlight--
		c.absorb(one)
		cond.Broadcast()
		mu.Unlock()
	}

	var wg sync.WaitGroup
	for i := 0; i < lanes; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				ch, ok := nextJob()
				if !ok {
					return
				}
				one := c.forCharacter()
				one.refreshCharacterGuarded(ctx, ch)
				doneJob(ch.UserID, one)
			}
		}()
	}
	wg.Wait()
}

// forCharacter is a cycle state for one character's pass: its own
// counts, and the cycle's allowance and stop signal.
func (c *cycleState) forCharacter() *cycleState {
	return &cycleState{app: c.app, allowance: c.allowance, halt: c.halt}
}

// absorb adds one character's counts to the cycle's.
func (c *cycleState) absorb(one *cycleState) {
	c.refreshed += one.refreshed
	c.namesResolved += one.namesResolved
	c.failed += one.failed
	c.rateHeld += one.rateHeld
	c.limited = c.limited || one.limited
	c.times.merge(one.times)
}

// refreshCharacterGuarded is refreshCharacter under the worker's panic
// guard. The guard sits per character: a lane that died would stop
// taking characters and leave the cycle waiting on it.
func (c *cycleState) refreshCharacterGuarded(ctx context.Context, ch db.Character) {
	defer recoverWorkerPanic("character refresh")
	c.refreshCharacter(ctx, ch)
}

// newHalt is a cycle's stop signal, not yet given.
func newHalt() *atomic.Bool { return new(atomic.Bool) }
