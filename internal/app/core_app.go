// Package app is the EveSynapse web application: configuration,
// EVE SSO auth and sessions, the HTTP routes and page handlers, and
// the background refresh worker. The database and its schema are
// the store package's. The two entrypoints
// (cmd/evesynapse for release, cmd/evesynapse-dev for local dev)
// only wire configuration into New and serve Handler.
package app

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"evesynapse/internal/standing"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alexedwards/scs/pgxstore"
	"github.com/alexedwards/scs/v2"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/klauspost/compress/gzhttp"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/fitview"
	"evesynapse/internal/logging"
	"evesynapse/internal/store"
	"evesynapse/internal/webpush"
)

//go:embed templates/*.html templates/widgets/*.html
var templatesFS embed.FS

//go:embed static
var staticFS embed.FS

//go:embed version.txt
var versionFile string

// appVersion is the product version rendered in the footer
// ("v0.3.00.002"). version.txt is the single source of truth:
// every shipped build bumps it, nothing else stamps versions.
var appVersion = "v" + strings.TrimSpace(versionFile)

// Application is the EveSynapse server: config, sessions, the sqlc
// handle, the ESI client, and the in-memory caches the page
// handlers share. Construct with New.
type Application struct {
	cfg      Config
	sessions *scs.SessionManager
	queries  *db.Queries
	jwks     *jwksCache

	// intelSystems is the system-name dictionary pasted intel chat
	// lines are read against (channels.go).
	intelSystems systemDict

	// searchIdx is the in-memory search index (search_index.go):
	// the snapshot the search bar reads instead of scanning the
	// record and SDE tables per keystroke.
	searchIdx searchIndexState

	// nameMarks records which snapshots the name warm-up last
	// harvested in a complete pass (worker_name_marks.go).
	nameMarks nameHarvestMarks

	// orbit caches each character's orbit coverage types under its
	// snapshot and contract-list stamps (market_orbit_cache.go).
	orbit orbitTypeCache

	// statPackIdx is the in-memory market stat pack snapshot
	// (market_stat_pack.go): the snapshot market readers serve
	// from RAM instead of Postgres.
	statPackIdx statPackIndexState

	// recentKills is the in-memory ring of the 100 most recent public
	// kills streamed in by the killfeed (killfeed.go): served directly
	// on the /intel/kills/ front page without touching Postgres.
	recentKills recentKillsState

	// killLive is the live kill feed's fan-out (livefeed.go): the
	// subscribers watching /intel/kills/stream for new kills.
	killLive killLiveHub

	// marketLive is the live market feed's fan-out (livefeed.go):
	// the subscribers watching /market/stream for stat-pack updates.
	marketLive marketLiveHub
	// heatLive tells open Sector HMAP pages (/market/stream/heat) that
	// a hub sweep rewrote their region's tiles (livefeed.go).
	heatLive heatLiveHub
	// fleetLive tells open Composition tabs that their fleet's stored
	// read changed (fleet_live.go).
	fleetLive fleetLiveHub

	// webauthnQR holds short-lived cross-device passkey handoffs
	// for browsers without the WebAuthn hybrid transport.
	webauthnQR webauthnQRHandoffs

	// liveFeeds holds the named broadcast feeds modules open
	// through Deps.LiveFeed (livefeed.go), by name.
	liveFeeds sync.Map

	// sdeTopology is the in-memory universe topology (sde_memory.go):
	// systems, regions, and types held in RAM for immediate resolution.
	sdeTopology sdeTopologyState

	// entityDir is the in-memory entity resolution directory
	// (entity_directory.go): pilots, corps, alliances, and structures in RAM.
	entityDir entityDirectoryState

	// threatState is the in-memory solar system threat heatmap (map_threat_memory.go):
	// system activity, live threat scores, and camp detections held in RAM.
	threatState threatMemoryState

	// fleetOverview is the in-memory multi-character fleet overview cache
	// (fleet_overview_memory.go): per-user aggregated fleet metrics held in RAM.
	fleetOverview fleetOverviewState

	// Parsed scan results, remembered (scans are immutable once
	// stored; intel_analysis.go).
	scanMemoMu sync.Mutex
	scanMemo   map[string]scanResult

	// esi is the ESI client: HTTP access, the snapshot cache, and
	// the type/group/place name-resolution caches.
	esi *esi.Client

	// push is the server's identity to browser push services; nil
	// when no VAPID key pair is configured, which turns push off.
	// pushClient is the HTTP client sends go through (tests swap it).
	push       *webpush.VAPID
	pushClient *http.Client

	// discord is the Discord client (discord_link.go), nil when the
	// install has no Discord settings.
	// discordHTTP and discordBase inject the Discord API for tests; nil
	// and empty mean the real one (read by the Discord module through
	// Deps.DiscordConfig).
	discordHTTP *http.Client
	discordBase string

	// db, pool, and stopWorker/workerDone are the resources Close
	// releases: it cancels the worker, waits for workerDone to
	// signal the worker has fully stopped, and only then closes
	// the handles.
	db         *sql.DB
	pool       *pgxpool.Pool
	stopWorker context.CancelFunc
	workerDone chan struct{}
	workerCtx  context.Context // the worker's context, captured in New for background jobs (SDE import)
	startedAt  time.Time       // when New built this application; /healthz measures a worker that never ran from here

	// The Admin analytics recorder (stats_recorder.go): created
	// lazily by recorder() so every Application construction has
	// one.
	statsMu sync.Mutex
	stats   *statsRecorder

	// /healthz's last check (core_health.go): the answer is
	// cached for a few seconds, and its error logging throttled,
	// so a flood of health checks cannot become a flood of
	// database pings and log lines.
	healthMu          sync.Mutex
	healthCacheAt     time.Time
	healthCacheResult []string
	healthLogAt       time.Time

	// allianceSeedMu guards lastAllianceSeed, the worker's daily
	// full-universe alliance seeding pass (intel_org_worker.go).
	allianceSeedMu   sync.Mutex
	lastAllianceSeed time.Time

	// demoMu guards the cached demo account id (demo.go).
	demoMu           sync.Mutex
	demoUserIDCached int64
	demoUserKnown    bool

	allowCheckMu   sync.Mutex
	lastAllowCheck time.Time

	// tokenLocks serializes access-token refreshes one character at a
	// time: CCP rotates refresh tokens on every refresh, so two
	// concurrent refreshes on the same stored token could invalidate
	// each other. Different characters' tokens have nothing to do with
	// each other, and one character's slow refresh does not hold up
	// anyone else's.
	tokenLocks keyedLocks

	// blueprintFoldLocks serializes account-level blueprint buildability
	// folds per user_id so concurrent alt refreshes never contend on
	// the same rows.
	blueprintFoldLocks keyedLocks

	// cycleBudgetMu guards cycleBudget, the contemporaneous 3-bucket
	// per-minute fetch allowance shared by Characters and Main.
	cycleBudgetMu sync.Mutex
	cycleBudget   *sharedCycleBudget

	// tokens seals and opens the EVE SSO tokens stored in the
	// characters table (auth_tokencrypt.go). Its key comes from
	// the configured provider (auth_tokenkey.go); with no key it
	// stores tokens as they are.
	tokens *tokenBox

	// fetchMu serializes the market-history, pilot-record, and
	// type-detail fetch passes between the minute cycle and the
	// urgent want drain, so the two never fetch the same queue row
	// in the same moment.
	fetchMu sync.Mutex
	// orgFetchMu serializes organization record drains (cycle and
	// urgent) on their own, so a long pass under fetchMu (a market
	// sweep) never keeps a name someone is looking at waiting.
	orgFetchMu sync.Mutex
	// histFetchMu serializes market history fetches (cycle and urgent)
	// apart from fetchMu, for the same reason.
	histFetchMu sync.Mutex
	// historyLaneMu guards historyLaneDone: ESI's latest history day
	// the history lane has read every pair since
	// (market_history_lane.go).
	historyLaneMu   sync.Mutex
	historyLaneDone time.Time
	// historyHeld lists the pairs the walk reads with no stats row,
	// built once for ESI's latest history day, historyHeldDay
	// (historyHeldPairs). Guarded by historyLaneMu.
	historyHeldDay time.Time
	historyHeld    []marketKey
	// intelAnalysisMu serializes the intel reports' name and
	// affiliation lookups (intel_analysis.go).
	intelAnalysisMu sync.Mutex
	// nameFetchMu serializes pilot name lookups (cycle, urgent drain
	// and the search box's nudge) on their own, so a name being
	// typed resolves within a moment whatever holds fetchMu.
	nameFetchMu sync.Mutex
	// corpContractWarm lets one character at a time warm a
	// corporation's contract item lists (economy_worker.go).
	corpContractWarm corpWarmGate
	// nameNudge wakes the urgent drain's name lookup the moment a
	// search notes a name no local tier knows (search.go).
	nameNudge chan struct{}
	// inviteNudge wakes the fleet lane to send invites the moment a
	// commander queues them (fleet_invites.go).
	inviteNudge chan struct{}

	// urgentMu guards urgentHoldUntil: after ESI pushes back, the
	// urgent drain stays quiet for a while instead of nudging
	// every few seconds into a wall.
	urgentMu        sync.Mutex
	urgentHoldUntil time.Time

	// In-memory cache of GET /markets/prices/ keyed by type ID,
	// refreshed once stale per the response Expires header
	// (market.go).
	pricesMu     sync.Mutex
	prices       map[int64]esi.MarketPrice
	pricesExpiry time.Time

	// Exact-name type lookups a market search set going in the
	// background (market.go): the normalized query and when its
	// resolution was last attempted, so a name ESI cannot settle
	// is not re-asked on every search. In memory only; a restart
	// forgets, and the stored type_names cache is the durable
	// half.
	typeLookupMu    sync.Mutex
	typeLookupTried map[string]time.Time

	// sweepMu serializes whole-region book sweep passes (P1
	// region stats, market_region_stats.go): regions advance in
	// parallel inside one pass, but passes never overlap, so a
	// region's staged book (schema 034) has exactly one writer.
	// Sweep progress lives on disk, not in this struct; a
	// restart resumes from the staged cursor.
	sweepMu sync.Mutex

	// sweepPaceMu guards sweepPace, the per-region failure
	// backoff and adaptive page-window state for the region
	// sweep (market_region_stats.go). In memory only by design
	// for this hotfix: a restart forgets the backoff and grants
	// each region one fresh attempt, which is harmless.
	sweepPaceMu sync.Mutex
	sweepPace   map[int64]*sweepRegionPace
	// sweepPartials is each region's interrupted read, kept so it can
	// resume inside the same cache window. Guarded by sweepPaceMu.
	sweepPartials map[int64]*sweepPartial

	// hubBooksMu guards hubBooks, each swept region's whole order
	// book from its last sweep (market_hub_book.go), and
	// hubWindows, ESI's cache window on each region's last page 1.
	hubBooksMu sync.RWMutex
	hubBooks   map[int64]*hubBook
	hubWindows map[int64]esiWindow

	// structuresNoted holds the structure ids already queued in
	// structure_names this process (rows there are never deleted), so
	// a market view does not upsert every structure order again.
	structuresNoted sync.Map

	// outerRegionsMu guards outerRegions, the K-space regions outside
	// the trade hubs (market_outer_regions.go), read from the SDE at
	// outerRegionsAt. outerSweepBusy is set while the outer regions'
	// reads run beside the hub pass.
	outerRegionsMu sync.Mutex
	outerRegions   []int64
	outerRegionsAt time.Time
	outerSweepBusy atomic.Bool
	// regionTypeCounts is how many items each region's last sweep
	// found orders for (noteRegionTypeCount). Guarded by
	// outerRegionsMu.
	regionTypeCounts map[int64]int
	// aggregateCoverage is each made-up region's last build
	// (market_aggregate.go). Guarded by outerRegionsMu.
	aggregateCoverage map[int64]aggregateCoverage
	// aggregateBusy is set while the aggregate pass runs;
	// aggregateAt is when it last started (unix seconds).
	aggregateBusy atomic.Bool
	aggregateAt   atomic.Int64
	// aggregateMu keeps a made-up region's store and its history
	// lane refresh apart: both rewrite its stats rows, and two
	// many-row writes in different orders deadlock.
	aggregateMu sync.Mutex

	// histMem is market history in memory (market_history_mem.go);
	// nil on a low-RAM install.
	histMem *historyMem
	// anchorStore, priceStore, and blueprintStore hold Layer 2 HistoryAnchor,
	// Layer 3 ItemPrice, and blueprint pricing snapshots in RAM
	// (pricing_store.go); nil on a low-RAM install.
	anchorStore    *anchorStore
	priceStore     *priceStore
	blueprintStore *blueprintStore
	// regionStatLocks: region id -> *sync.Mutex (regionStatLock).
	regionStatLocks sync.Map
	// regionVerified: region id -> time.Time, when the region's last sweep
	// verified its whole book (market_region_sweeps; regionVerifiedTimes).
	regionVerified sync.Map
	// historyPrunedOn is the UTC day (histToday) history was last
	// pruned to its window.
	historyPrunedOn atomic.Int32
	// dailySnapshotOn is the UTC day (histToday) market_item_price_daily
	// last wrote its immutable daily snapshot.
	dailySnapshotOn atomic.Int32

	// hubConfirmMu serializes post-commit cross-hub confirmation updates
	// across the trade hub regions so concurrent hub sweeps always see
	// each other's committed stats without lock-ordering conflicts.
	hubConfirmMu sync.Mutex
	// movers holds the ranked-mover rebuilds history ingest asked for
	// (markMoversDirty, rebuildDirtyMovers).
	movers moversRebuilds

	// abyssalModelsMu guards abyssalModels, the per-family cached
	// learned correction models reused across scoring passes while
	// each family's corpus fingerprint is unchanged or within the
	// hourly refit window (abyssal.go).
	abyssalModelsMu sync.Mutex
	abyssalModels   map[string]abyssalCachedModel
	abyssalFamilyFP map[string]string
	abyssalTypeFP   map[int64]string

	// lpFullRefreshedMu guards lpFullRefreshed, tracking which hub
	// regions have completed one full lp_offer_values sync since
	// process start so subsequent sweeps can refresh incrementally
	// (market_lp.go, market_region_stats.go).
	lpFullRefreshedMu sync.Mutex
	lpFullRefreshed   map[int64]bool
	// regionSeededMu guards regionSeeded, the fetch-state records of
	// the one-time full region rewrites known done (regionSeedDue:
	// schema 200's point trends, schema 204's trimmed typicals).
	regionSeededMu sync.Mutex
	regionSeeded   map[string]bool

	// esiExpires holds, per fetch kind, the Expires ESI gave the
	// last answer (string -> time.Time), for the passes that wait
	// out ESI's own cache window instead of a fixed gate.
	esiExpiresMu sync.Mutex
	esiExpires   map[string]time.Time

	// globalRetryAt holds, per global snapshot kind, when a failed
	// refresh may be tried again (string -> time.Time), so a route
	// that keeps failing is asked once per marketFetchErrorGate
	// instead of every cycle.
	globalRetryAt sync.Map

	// pubContractMu serializes public-contract sweep passes
	// (pub_contracts.go): one pass walks every region's cursor,
	// and passes never overlap.
	pubContractMu sync.Mutex

	// The worker-stored market guide (market_guide_prices.go), cached
	// in memory under its fetched_at stamp so renders reload
	// only when a refresh has landed.
	storedPricesMu    sync.Mutex
	storedPricesCache map[int64]esi.MarketPrice
	storedPricesStamp time.Time

	// The types ESI market history can know (market_worker.go),
	// cached briefly under its load time: the history candidate
	// gate reads it on the cycle and on urgent ticks alike.
	historyTypesMu sync.Mutex
	historyTypes   map[int64]bool
	historyTypesAt time.Time

	// The Forge's liquid core (market_worker.go), cached under its
	// ranking time: the ranking reads the whole history table, and
	// every history candidate build asks for it.
	liquidCoreMu sync.Mutex
	liquidCore   []int64
	liquidCoreAt time.Time

	// The worker's true values (truevalue.go), cached in
	// memory for a short window so renders and valuation
	// reload the table only a few times an hour; and the
	// pricing pass's own progress between cycles
	// (truevalue_worker.go): sweep cursor, the input
	// fingerprint the stored rows were computed under, and
	// the public-contract samples gathered so far.
	trueValuesMu     sync.Mutex
	trueValuesCache  map[int64]db.TrueValue
	trueValuesLoaded time.Time
	trueValuePass    tvPassState

	// The killboard (killfeed.go): each system's region, loaded
	// once from the SDE for kill ingest, and when retention last
	// pruned the year-old details.
	killRegionsMu sync.Mutex
	killRegions   map[int64]int64
	// killSDEIndex is the SDE in memory for the killboard's stream
	// filters and the sov fight correlation (killboard_filter.go).
	killSDEIndex killSDEIndex
	// sovFights indexes the open sov fights for the kill ingest
	// (sov_fights.go).
	sovFights sovFightState
	// memView is the last measured memory breakdown for the admin
	// page (admin_memory.go), written by the stats flush.
	memView atomic.Pointer[memoryView]
	// Kill-name misses that must not be re-asked every minute,
	// and when intel retention last pruned (channels.go). The
	// mutex guards the map now that render-kicked resolution
	// reads and writes it beside the worker.
	killNameMisses   map[int64]time.Time
	killNameMissesMu sync.Mutex
	intelLastPruned  time.Time

	// The render-kicked name resolution pass (killboard.go):
	// single-flight guard for the goroutine a render starts.
	nameResolveMu      sync.Mutex
	nameResolveRunning bool

	// War details (intel_worker.go): what the last pass learned
	// about each war, so settled wars cost no per-cycle read.
	warDetailMemo map[int64]warDetailMemoEntry

	// Summary cards (cards.go): the drawn-card and picture caches,
	// made on first use. cardFetch, when set, replaces the picture
	// fetch from images.evetech.net (the test rig sets it).
	cardOnce  sync.Once
	cards     *cardState
	cardFetch func(ctx context.Context, url string) ([]byte, error)

	// Pilot activity profiles (pilot_activity.go): the backfill
	// queue, which keeps a much-reported pilot queued once.
	pilotBackfill backfillQueue
	// New pilots signed-out views may queue (intel_pilot_guard.go).
	pilotWants pilotWantBudget
	// Where the abyssal probe pass reads from (pub_contracts_warm.go).
	abyssalProbeScan abyssalProbeScan
	// When kill involvement became permanent (schema step
	// 127's applied_at), read once and cached: profiles
	// backfilled before it are offered one restoration walk
	// (pilot_activity.go).
	involvementCutoffMu   sync.Mutex
	involvementCutoff     time.Time
	involvementCutoffRead bool
	// Corporation killboard coverage (corp_backfill.go): the
	// corp backfill queue.
	corpBackfill backfillQueue
	// The pilot orbit's per-character snapshot stamp: a
	// character whose orbit snapshots have not moved since
	// the last scan is not walked again (intel_pilot_worker.go).
	pilotOrbitSeen map[int64]time.Time

	// The game log queue for fight analyses (battle_queue.go),
	// made on first use.
	battleQueueOnce sync.Once
	battleLogs      *battleQueue

	// The residue step (residue_model.go): settled reports
	// offered for a pass over what their readings left unparsed.
	// The channel is made on first use; the engine is the
	// embedded pure-Go classifier (internal/inteltag).
	residueMu     sync.Mutex
	residueCh     chan int64
	residueQueued map[int64]bool
	residueEng    residueEngine

	// The stargate graph (intel_gangs.go): system adjacency
	// for jump distances, loaded once from the SDE jumps and
	// kept for the process's life (the SDE is static per
	// deploy). A nil map with gateGraphDone set means the load
	// failed and distances read as unknown.
	gateGraphMu   sync.Mutex
	gateGraph     map[int64][]int64
	gateGraphDone bool
	hubJumps      map[int64]map[int64]int

	// Character IDs flagged for first-in-line warm-up on the next
	// worker cycle (fresh SSO logins, Sync-page re-warm requests).
	// activity is when each account was last seen, which sets how
	// often the worker refreshes its characters (worker_tiers.go).
	activity    activityLog
	admins      adminOwners
	notifyQuiet notifyQuietLog // which accounts' data the notification pass has read lately (notify_quiet.go)
	notices     noticeState    // global notices: the banner cache and the write lock (notices.go)
	// foresight is what warming on game events keeps between cycles
	// (foresight.go), and books the order books fetched lately
	// (market_book.go).
	foresight foresightState
	books     bookCache
	// viewedReads caps the items read live for signed-in views
	// (market_viewed_book.go).
	viewedReads   viewedBookReads
	priorityMu    sync.Mutex
	priorityChars map[int64]bool

	// Public fit page views counted since the worker last wrote
	// them (char_fit_public_store.go).
	fitViews fitViewCounter

	// Per-address throttles on the expensive anonymous routes
	// (core_throttle.go), made on first use.
	anonThrottleOnce        sync.Once
	anonPageThrottle        *anonThrottle
	anonSimThrottle         *anonThrottle
	anonAbyssalViewThrottle *anonThrottle
	// anonThrottleOff is set only by the dev entrypoint
	// (DisableAnonThrottle), before Handler builds the routes.
	anonThrottleOff bool

	// Abyssal roll lookups (market_api_abyssal.go): each requester's
	// allowance of new ESI lookups, and the newest stored mutated
	// item ID that bounds what a pasted ID can be.
	abyssalLookupOnce     sync.Once
	abyssalLookupThrottle *anonThrottle
	abyssalNewestMu       sync.Mutex
	abyssalNewestID       int64
	abyssalNewestAt       time.Time
	abyssalReading        sync.Map // item IDs being read from ESI now

	// The bot guard's behavioral watches (core_bot_guard.go):
	// per-fingerprint page/asset counts and the enumeration
	// flood valve, made on first use.
	botWatchOnce sync.Once
	botWatch     *botFingerprintWatch
	enumWatch    *enumFloodWatch
	// botGuardOff is set only by the dev entrypoint
	// (DisableBotGuard), before Handler builds the routes.
	botGuardOff bool
	// botGuardKey is the install's stored guard secret, loaded by
	// New (core_bot_guard_engine.go); botGuardSecret fills in a
	// random one where there is none.
	botGuardKey     []byte
	botGuardKeyOnce sync.Once
	// crawlerCheck verifies search engine crawlers for both guards
	// (verifiedCrawler, core_bot_guard_engine.go).
	crawlerCheck     func(*http.Request) bool
	crawlerCheckOnce sync.Once

	// The public service summary's cache and throttle
	// (core_status.go).
	status statusCache

	// The worker's user-visible status (Sync/Admin pages).
	workerMu sync.Mutex
	worker   workerStatus

	// The SDE importer's user-visible status (Sync page), guarded
	// the same way as the worker status. See sde.go.
	sdeMu sync.Mutex
	sde   sdeStatus

	// Current-page wants (worker_pagewants.go): what each signed-in page
	// is still waiting on, keyed by page scope, so the banner
	// sync indicator can count it. Guarded by pageWantMu.
	pageWantMu sync.Mutex
	pageWants  map[string]map[string]pageWant

	// Page-serve metrics (sync_metrics.go): page renders and the
	// ages of the records they showed, for the Sync page. Guarded
	// by serveMu.
	serveMu       sync.Mutex
	serveRenders  uint64
	serveFull     uint64
	serveViews    uint64
	serveAgeHour  uint64 // rendered records under an hour old
	serveAgeOlder uint64 // ... over a day old (the rest fall between)

	// Typing-intent guess sequences (worker_typing.go): one
	// keystroke's replace-plus-note must land as one step, or two
	// keystrokes in a box interleave and the older one's guesses
	// survive beside the newer. The step is per box, so the lock
	// is too: setTypingGuesses holds the box's stripe for the
	// replace and the notes, and nothing else. Searching happens
	// before it, unlocked.
	typingLocks [typingLockStripes]sync.Mutex
	// typingPrunedAt is when the guess ledger was last pruned
	// (unix seconds).
	typingPrunedAt atomic.Int64

	// fleetLeadersAt is when the fleet leaderboards were last ranked
	// (unix seconds).
	fleetLeadersAt atomic.Int64

	// Trade ideas (tradeideas.go): the model client and the Meta and
	// Gemini API bases, set in tests; production builds a timeout
	// client per refresh and calls the real endpoints.
	tradeIdeasHTTP *http.Client
	metaAIAPIBase  string
	geminiAPIBase  string
	// bgMu guards bgClosed so startBackground never calls moduleWG.Add
	// after Close begins waiting. Close waits on moduleWG after the
	// worker stops and before closing the DB.
	bgMu     sync.Mutex
	bgClosed bool
	moduleWG sync.WaitGroup

	// names writes learned character, corporation and alliance
	// names to entity_names (entity_names.go).
	names   *nameWriter
	namesWG sync.WaitGroup // the first-start bulk name fill

	// anonMarketOffState is the live anonymous-market switch
	// (market_anon.go): seeded from the stored setting or the
	// MARKET_ANON boot default at startup, flipped by the Admin
	// page without a restart.
	anonMarketOffState atomic.Bool
	// The Admin page's runtime switches (admin_switches.go), seeded
	// from their stored settings at startup.
	signUpsPausedState atomic.Bool
	heavyToolsOffState atomic.Bool
	warmingPausedState atomic.Bool
}

// New opens the database (applying the embedded baseline schema
// on first boot), builds the application, and starts the
// background worker and the one-shot SSO reachability probe.
// Call Close to stop the worker and release the database.
func New(cfg Config) (*Application, error) {
	applyMemoryLimit()
	trustCFConnectingIP.Store(!cfg.ignoreCFConnectingIP)
	tokens, tokenKeyProvider, err := tokenBoxForConfig(cfg)
	if err != nil {
		return nil, err
	}
	if err := validateCredentialSources(cfg); err != nil {
		return nil, err
	}
	if cfg.creds == nil {
		cfg.creds = newCredentialStore()
	}
	if tokenKeyFetchedRemotely(tokenKeyProvider) && cfg.tokenKey != "" {
		// The provider wins; the env key stays only as the
		// operator's way back (TOKEN_KEY_PROVIDER=env).
		logging.Warnf("evesynapse: TOKEN_ENCRYPTION_KEY is set but TOKEN_KEY_PROVIDER=%s, so the env key is ignored", tokenKeyProvider)
	}
	if cfg.signUp.err != nil {
		return nil, cfg.signUp.err
	}
	if cfg.publicTools.err != nil {
		return nil, cfg.publicTools.err
	}
	if p := cfg.signUp; p.restricted() {
		logging.Infof("evesynapse: new accounts are limited to %d listed character(s), %d corporation(s) and %d alliance(s)",
			len(p.characterIDs), len(p.corporationIDs), len(p.allianceIDs))
	} else {
		logging.Infof("evesynapse: new accounts are open to anyone who can sign in with EVE (EVE_ALLOWED_*_IDS limits that)")
	}

	dbConn, pool, err := store.OpenSized(context.Background(), cfg.databaseURL, cfg.dbConns)
	if err != nil {
		return nil, fmt.Errorf("open the database: %w", err)
	}
	if cfg.dbConns > 0 {
		store.SizePool(dbConn, cfg.dbConns)
	}

	sessionManager := newSessionManager(pgxstore.New(pool), cfg)
	warnIfServedInTheClear(cfg)

	app := &Application{
		nameNudge:     make(chan struct{}, 1),
		inviteNudge:   make(chan struct{}, 1),
		cfg:           cfg,
		push:          pushConfigFromEnv(cfg),
		sessions:      sessionManager,
		queries:       db.New(pool),
		jwks:          &jwksCache{},
		db:            dbConn,
		pool:          pool,
		prices:        make(map[int64]esi.MarketPrice),
		priorityChars: make(map[int64]bool),
		pageWants:     make(map[string]map[string]pageWant),
		tokens:        tokens,
	}
	app.esi = esi.New(esi.NewHTTPClient(), app.queries, app.validAccessToken)
	app.esi.SetBulkHTTPClient(esi.NewBulkHTTPClient())
	app.esi.SetHistoryHTTPClient(esi.NewHistoryHTTPClient(historyPoolConns))
	if !cfg.lowRAMMode {
		app.histMem = newHistoryMem()
		app.anchorStore = newAnchorStore()
		app.priceStore = newPriceStore()
		app.blueprintStore = newBlueprintStore()
	}
	app.esi.SetUserAgent(cfg.esiUserAgent())
	// Every stored name is in memory before the first request, and
	// every name learned from here on is kept (entity_names.go).
	app.loadAnonMarketSetting(context.Background())
	app.loadAdminSwitches(context.Background())
	app.loadBotGuardSecret(context.Background())
	app.loadEntityNames(context.Background())
	app.names = newNameWriter(app.db)
	app.esi.SetNameSink(app.names.enqueue)

	// Before anything reads a token: check the stored ones open
	// with the configured key, and encrypt any that predate it.
	// A remote provider's key has not arrived yet (it comes from
	// the network, in the background, see startTokenKeyUnlock),
	// so its pass runs at unlock instead; the app serves meanwhile.
	if tokenKeyFetchedRemotely(tokenKeyProvider) {
		logging.Infof("evesynapse: the token encryption key comes from the %s provider; stored tokens unlock when it answers", tokenKeyProvider)
	} else if err := app.prepareStoredTokens(context.Background()); err != nil {
		dbConn.Close()
		pool.Close()
		return nil, err
	}

	// Each module starts once the store is open; a module whose
	// settings are wrong stops the start (the swarm refuses to share
	// unsigned, for one).
	for _, m := range registeredModules {
		if m.Init == nil {
			continue
		}
		if err := m.Init(app); err != nil {
			dbConn.Close()
			pool.Close()
			return nil, err
		}
	}

	// When each account was last seen, from before this start
	// (worker_activity.go).
	app.loadActivity(context.Background())
	app.admins.load(context.Background(), app)

	workerCtx, stopWorker := context.WithCancel(context.Background())
	app.stopWorker = stopWorker
	app.workerCtx = workerCtx
	app.startedAt = time.Now()
	if tokenKeyFetchedRemotely(tokenKeyProvider) {
		app.startTokenKeyUnlock(workerCtx)
	}
	// The working credentials' external sources resolve the
	// same way (auth_credentials.go): in the background, each
	// taking effect through the Config accessors as it lands.
	if hasExternalCredentials(cfg) {
		app.startCredentialResolution(workerCtx)
	}
	if !cfg.noWorker {
		app.workerDone = make(chan struct{})
		go func() {
			defer close(app.workerDone)
			app.runWorker(workerCtx)
		}()
		// A database that has never been filled with names fills
		// itself once, in the background (entity_names_populate.go).
		app.namesWG.Add(1)
		go func() {
			defer app.namesWG.Done()
			app.populateNamesIfEmpty(workerCtx)
		}()
	}

	// The shared demo account (demo.go): created and seeded here
	// so the landing page's Try it now button always has an
	// account to open. A failure is a warning, not a boot
	// failure: the sign-in route retries, and the worker's
	// reset pass keeps retrying until the seed lands.
	// A closed demo (demoOpen) is not prepared at all.
	if !app.demoOpen() {
		logging.Infof("demo: closed on this install, not prepared")
	} else if err := app.ensureDemoAccount(context.Background()); err != nil {
		logging.Warnf("demo: prepare the demo account: %v", err)
	}

	// One-shot reachability probe so phone (Termux) logs immediately
	// show whether CCP is reachable, DNS trouble there otherwise only
	// surfaces midway through a login attempt.
	app.startBackground(func() {
		ctx, cancel := context.WithTimeout(workerCtx, 8*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, eveDiscoveryURL, nil)
		if err != nil {
			return
		}
		resp, err := loginHTTPClient.Do(req)
		if err != nil {
			logging.Warnf("evesynapse: EVE SSO discovery not reachable: %v", err)
			return
		}
		defer resp.Body.Close()
		logging.Infof("evesynapse: EVE SSO discovery reachable (HTTP %d)", resp.StatusCode)
	})

	return app, nil
}

// Close shuts the application down in dependency order: cancel the
// worker's context, wait for the worker (and every pass it runs) to
// fully stop, and only then close the database handle and the session
// pool. Closing the handle first would flood the log with "sql:
// database is closed": the worker passes still in flight would be
// querying a dead handle.
func (app *Application) Close() {
	if app.stopWorker != nil {
		app.stopWorker()
	}
	if app.workerDone != nil {
		<-app.workerDone
	}
	app.bgMu.Lock()
	app.bgClosed = true
	app.bgMu.Unlock()
	app.moduleWG.Wait()
	app.namesWG.Wait()
	if app.names != nil {
		app.names.close()
	}
	app.saveHubBooks(context.Background())
	// History that landed in memory and is not in the table yet: one
	// version comparison, and a write only of what changed.
	if n, err := app.writeHistoryMem(context.Background()); err != nil {
		logging.Errorf("market history: write at shutdown: %v", err)
	} else if app.histMem != nil {
		logging.Infof("market history: %d pairs written at shutdown (0: the table was current)", n)
	}
	if app.db != nil {
		// Views counted since the worker last wrote them.
		app.flushFitViews(context.Background())
		app.db.Close()
	}
	if app.pool != nil {
		app.pool.Close()
	}
}

// RouteHook registers extra routes on the application's router. The
// dev entrypoint passes devtools.Register; the release entrypoint
// passes none, so dev-only routes are absent from the release
// binary entirely.
type RouteHook func(r chi.Router, a *Application)

// Handler builds the application's HTTP handler. Optional hooks run
// during route setup (the dev-only routes); production routes are
// identical with or without hooks.
func (app *Application) Handler(hooks ...RouteHook) http.Handler {
	r := chi.NewRouter()
	// Anonymous visitors to the routes that cost real work are
	// throttled per address (core_throttle.go).
	pageThrottle, _ := app.anonThrottles()
	anonPages := app.throttleAnon(pageThrottle)
	authStart := app.throttleAnon(newAnonThrottle(20, 10))
	r.Use(requestLogger)
	r.Use(app.countRequests)
	r.Use(middleware.Recoverer)
	// The response compressor surrounds the bot guard so it can add
	// proof and robots tags before compressing the body.
	if compress, err := gzhttp.NewWrapper(gzhttp.CompressionLevel(5)); err == nil {
		r.Use(func(next http.Handler) http.Handler { return compress(next) })
	} else {
		logging.Errorf("gzip middleware: %v", err)
		r.Use(middleware.Compress(5))
	}
	// The bot guard: a linked engine, else the built-in one
	// (core_bot_guard_engine.go).
	r.Use(app.botGuardMiddleware())
	r.Use(app.securityHeaders)
	// The market API's own host answers /api/ only (market_api.go).
	r.Use(app.marketAPIHostGate)
	r.Use(navStateMiddleware)
	r.Use(app.crossOriginGuard())
	r.Use(markPrefetch)
	r.Use(app.sessions.LoadAndSave)
	r.Use(withReqUserChars)
	r.Use(app.slideSession)
	r.Use(app.holdPendingFactor)
	r.Use(app.gatePublicTools)
	r.Use(app.shedHeavyTools)
	r.Use(app.trackActivity)
	r.Use(app.pageWantScopeMiddleware)
	// The demo account's write safeguards (demo.go): turns away
	// mutating requests from demo sessions before any handler
	// runs. Inert for every other session.
	r.Use(app.demoWriteGate)

	app.mountHomeAndSiteRoutes(r)
	app.mountAuthRoutes(r, anonPages, authStart)

	// Route hooks (dev entrypoint only) mount here.
	for _, hook := range hooks {
		hook(r, app)
	}

	app.mountAdminRoutes(r)
	app.mountAccountRoutes(r)
	app.mountFleetRoutes(r, anonPages)
	app.mountLabelRoutes(r, anonPages)
	app.mountMarketAndItemRoutes(r, anonPages)
	app.mountCharacterAndPlaceRoutes(r, anonPages)
	app.mountIntelRoutes(r, anonPages)
	app.mountIntelAPIRoutes(r, anonPages)
	app.mountMapAndStructureRoutes(r, anonPages)
	app.mountCharacterManagementRoutes(r)
	app.mountCrawlerAndLegacyRoutes(r, anonPages)
	app.mountIndustryRoutes(r, anonPages)
	app.mountSyncRoutes(r)

	for _, m := range registeredModules {
		if m.Routes != nil {
			m.Routes(r, app)
		}
	}

	return r
}

// handleFavicon serves the app icon as a real .ico (16, 32 and 48px
// PNG images inside), which is what browsers that ignore SVG icons
// (Safari, older Edge, feed readers, link previews) and the default
// /favicon.ico request expect. The same drawing, as SVG, is linked from
// base.html as /static/favicon.svg for the browsers that use it.
// The cache is a day, not a week: when the logo changes, a favicon
// should not linger.
func handleFavicon(w http.ResponseWriter, r *http.Request) {
	icon, err := fs.ReadFile(staticFS, "static/favicon.ico")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/x-icon")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(icon)
}

// requireAuth gates the admin on the session "authenticated" flag, which
// is only set by a completed EVE SSO login (or the dev-only /dev-login).
func (app *Application) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !app.sessions.GetBool(r.Context(), sessionAuthenticated) {
			// The page asked for waits for the sign-in (auth_return.go).
			app.rememberReturnTo(r)
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		if uid := app.userID(r.Context()); app.accountBlockedByPolicy(r.Context(), uid) {
			_ = app.sessions.Destroy(r.Context())
			http.Redirect(w, r, "/?error=notallowed", http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// holdPendingFactor keeps a session that still owes its second
// factor on the factor pages (factorGate, auth_webauthn.go). It
// runs for every route, because a pending session already carries
// its account: a page outside requireAuth would otherwise render
// for that account. A page request goes to the factor page;
// anything else is refused.
func (app *Application) holdPendingFactor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target, blocked := app.factorGate(r)
		if !blocked {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") {
			app.rememberReturnTo(r)
			http.Redirect(w, r, target, http.StatusSeeOther)
			return
		}
		http.Error(w, "Finish signing in first.", http.StatusForbidden)
	})
}

// isAdmin reports whether the request's session belongs to an
// administrator's account (Issues 23/24): authenticated, and one of
// the characters linked to the account is listed in
// EVE_ADMIN_CHARACTER_IDS. It is the account that is admin, not
// whichever of its characters is selected at the moment: choosing
// an alt in the header switcher must not make the Admin and Sync
// pages disappear.
func (app *Application) isAdmin(ctx context.Context) bool {
	if len(app.cfg.adminCharIDs) == 0 || !app.sessions.GetBool(ctx, sessionAuthenticated) ||
		app.sessions.GetBool(ctx, session2FAPending) {
		return false
	}
	return app.adminAmong(app.sessionCharacters(ctx))
}

// adminAmong reports whether any of an account's characters is an
// administrator (auth_admin.go).
func (app *Application) adminAmong(characters []db.Character) bool {
	for _, ch := range characters {
		if app.adminHolds(ch) {
			return true
		}
	}
	return false
}

// requireAdmin gates debugging/dev pages (Admin, Sync) on an admin
// account, not just login. Non-admins get 403.
func (app *Application) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !app.isAdmin(r.Context()) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requestLogger logs method, path, status and duration. The query string
// is deliberately never logged: /auth/callback carries an OAuth
// authorization code and error details that don't belong in logs.
// A request the server itself failed (5xx) is logged as an error;
// every other request, refusals included, is routine. An arrival
// from another site is the only signal for how a new player found
// us, so an external referrer on an entry page is logged with the
// request, as its origin only (no path or query). Same-origin
// referrers are navigation inside the app, not arrivals.
func requestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		logf := logging.Infof
		switch {
		case ww.Status() >= http.StatusInternalServerError:
			logf = logging.Errorf
		case r.URL.Path == notifyBadgePath:
			// Every open page asks this every few seconds; at info
			// it would bury everything else in the log.
			logf = logging.Debugf
		}
		referrer := ""
		if r.URL.Path == "/" || r.URL.Path == "/auth/link" {
			if ref := r.Referer(); ref != "" && !isSameOriginReferer(ref, r.Host) && !isSameOriginReferer(ref, r.Header.Get("X-Forwarded-Host")) {
				if u, err := url.Parse(ref); err == nil && u.Host != "" {
					referrer = " referrer " + u.Scheme + "://" + u.Host
				}
			}
		}
		logf("%s %s -> %d (%s)%s", r.Method, r.URL.Path, ww.Status(),
			time.Since(start).Round(time.Millisecond), referrer)
	})
}

// --- module.Deps implementation ---

var _ module.Deps = (*Application)(nil)

func (app *Application) DB() *db.Queries {
	return app.queries
}

func (app *Application) ValuationPrices(ctx context.Context) map[int64]esi.MarketPrice {
	return app.valuationPrices(ctx)
}

func (app *Application) LoadCorpSnapshot(ctx context.Context, characterID int64, kind string, out any) bool {
	return app.loadCorpSnapshot(ctx, characterID, kind, out)
}

func (app *Application) PINotEnabled(ctx context.Context, ch db.Character) bool {
	return app.piNotEnabled(ctx, ch)
}

func (app *Application) PublicShell(ctx context.Context) module.ShellData {
	loggedIn := app.sessions.GetBool(ctx, sessionAuthenticated)
	return module.ShellData{
		LoggedIn:      loggedIn,
		CharacterName: app.sessions.GetString(ctx, sessionCharacterName),
		SSOConfigured: app.cfg.SSOConfigured(),
	}
}

func (app *Application) PickCharacter(ctx context.Context, r *http.Request, path string) ([]db.Character, db.Character, []module.CharLink, error) {
	return app.pickCharacter(ctx, r)
}

func (app *Application) Render(ctx context.Context, w http.ResponseWriter, status int, page string, data any) {
	app.render(ctx, w, status, page, data)
}

func (app *Application) UserID(ctx context.Context) int64 { return app.userID(ctx) }

func (app *Application) LoadGlobalSnapshot(ctx context.Context, kind string, out any) bool {
	return app.loadGlobalSnapshot(ctx, kind, out)
}

func (app *Application) UserCorporationIDs(ctx context.Context, userID int64) map[int64]bool {
	return app.userCorporationIDs(ctx, userID)
}

func (app *Application) OrgLink(ctx context.Context, corporationID, allianceID int64) template.HTML {
	return app.orgDisplay(ctx, corporationID, allianceID)
}

func (app *Application) SystemRef(ctx context.Context, systemID int64) module.PlaceRef {
	return app.linkPlace(ctx, systemID, app.locationTitle(ctx, systemID, "solar_system"))
}

// SystemSecurity mirrors the fleet overview's location badge: the
// stored sde_systems row's security, rounded by secRound.
func (app *Application) SystemSecurity(ctx context.Context, systemID int64) (string, int, bool) {
	if sys, ok := app.sdeSystem(systemID); ok {
		return sys.SecText, sys.SecTier, true
	}
	sys, err := app.queries.GetSDESystem(ctx, systemID)
	if err != nil {
		return "", 0, false
	}
	text, tier := secRound(sys.Security)
	return text, tier, true
}

// SystemRegion resolves a system's region name from the stored
// SDE rows (the system's region_id, then the region's name).
func (app *Application) SystemRegion(ctx context.Context, systemID int64) (string, bool) {
	if sys, ok := app.sdeSystem(systemID); ok {
		if sys.RegionName != "" {
			return sys.RegionName, true
		}
		if sys.RegionID > 0 {
			if rName, ok := app.sdeRegion(sys.RegionID); ok && rName != "" {
				return rName, true
			}
		}
	}
	sys, err := app.queries.GetSDESystem(ctx, systemID)
	if err != nil || sys.RegionID <= 0 {
		return "", false
	}
	reg, err := app.queries.GetSDERegion(ctx, sys.RegionID)
	if err != nil || reg.Name == "" {
		return "", false
	}
	return reg.Name, true
}

func (app *Application) ConstellationName(id int64) (string, bool) {
	return app.esi.CachedConstellationName(id)
}

func (app *Application) FormatFinish(ts string) string { return formatFinish(ts) }

func (app *Application) HumanizeEnum(s string) string { return humanizeEnum(s) }

func (app *Application) WarDetailWindow() int { return maxWarsShown }

func (app *Application) ModelConfig() module.ModelConfig {
	return module.ModelConfig{
		MetaKey:             app.cfg.MetaAIKey(),
		GeminiModel:         app.cfg.geminiModel,
		CloudflareAccountID: app.cfg.cloudflareAccountID,
		CloudflareToken:     app.cfg.cloudflareAuthToken,
		HTTP:                app.tradeIdeasHTTP,
		MetaAPIBase:         app.metaAIAPIBase,
		GeminiAPIBase:       app.geminiAPIBase,
	}
}

// startBackground runs fn on moduleWG unless Close has already started
// draining background work. Callers holding a single-flight flag clear
// it when startBackground returns false.
func (app *Application) startBackground(fn func()) bool {
	app.bgMu.Lock()
	if app.bgClosed {
		app.bgMu.Unlock()
		return false
	}
	app.moduleWG.Add(1)
	app.bgMu.Unlock()
	go func() {
		defer app.moduleWG.Done()
		fn()
	}()
	return true
}

func (app *Application) Background(fn func()) {
	app.startBackground(fn)
}

func (app *Application) TypeName(ctx context.Context, typeID int64) string {
	name := app.typeNameOrID(ctx, typeID)
	if strings.HasPrefix(name, "Type #") {
		if sName, ok := app.sdeTypeName(typeID); ok && sName != "" {
			return sName
		}
		// The SDE knows most types by name; fall back to the local SDE
		// row before settling for the placeholder.
		if row, err := app.queries.GetSDEType(ctx, typeID); err == nil && row.Name != "" {
			name = row.Name
		}
	}
	return name
}

func (app *Application) StationRef(ctx context.Context, memo map[int64]module.PlaceRef, locationID int64) module.PlaceRef {
	return app.scannerStationRef(ctx, memo, locationID)
}

func (app *Application) SpreadDefaults() (float64, int) {
	return defaultScannerMinSpreadPct, scannerRowCap
}

func (app *Application) RequireAuth() func(http.Handler) http.Handler { return app.requireAuth }

func (app *Application) Sessions() *scs.SessionManager { return app.sessions }

func (app *Application) Flash(ctx context.Context, msg string) { app.flash(ctx, msg) }

func (app *Application) FlashBack(w http.ResponseWriter, r *http.Request, path string) func(string) {
	return app.flashBack(w, r, path)
}

func (app *Application) SiteURL(path string) string {
	return app.cfg.publicOrigin() + notifyViewTarget(path)
}

func (app *Application) PageShell(ctx context.Context) module.ShellData {
	return app.page(ctx).ShellData
}

func (app *Application) Fragment(page, define string, data any) (template.HTML, error) {
	ts, err := parsedTemplate(&fragmentTemplates, "fragment", page, "templates/balancechart.html", "templates/walletflow.html", "templates/charselector.html", "templates/fit_workbench.html", "templates/item_components.html", "templates/locked.html", "templates/sectiontabs.html", "templates/chain_map.html")
	if err != nil {
		return "", err
	}
	buf := new(bytes.Buffer)
	if err := ts.ExecuteTemplate(buf, define, data); err != nil {
		return "", err
	}
	return template.HTML(buf.String()), nil
}

func (app *Application) PGPool() *pgxpool.Pool { return app.pool }

func (app *Application) SealToken(plain string, userID int64, field string) (string, error) {
	return app.tokens.seal(plain, userID, field)
}

func (app *Application) OpenToken(sealed string, userID int64, field string) (string, error) {
	return app.tokens.open(sealed, userID, field)
}

func (app *Application) DiscordConfig() module.DiscordConfig {
	return module.DiscordConfig{
		ClientID:     app.cfg.discordClientID,
		ClientSecret: app.cfg.DiscordClientSecret(),
		BotToken:     app.cfg.DiscordBotToken(),
		HTTP:         app.discordHTTP,
		BaseURL:      app.discordBase,
	}
}

func (app *Application) StandingFor(ctx context.Context, userID int64) (standing.Standing, error) {
	return app.standingFor(ctx, userID)
}

func (app *Application) ManageableOwners(ctx context.Context, userID int64) []standing.Owner {
	return app.manageableOwners(ctx, userID)
}

func (app *Application) OwnerName(ctx context.Context, o standing.Owner) string {
	return app.ownerName(ctx, o)
}

func (app *Application) CorpAlliance(ctx context.Context, corpID int64) (int64, int64) {
	return app.corpAlliance(ctx, corpID)
}

func (app *Application) WhoChoices(ctx context.Context, owner standing.Owner) []module.WhoChoice {
	var out []module.WhoChoice
	for _, c := range app.whoChoices(ctx, owner) {
		out = append(out, module.WhoChoice{Value: c.Value, Label: c.Label})
	}
	return out
}

func (app *Application) RuleWho(ctx context.Context, owner standing.Owner, rule standing.Rule) string {
	return app.ruleWho(ctx, owner, db.DiscordRoleRule{Kind: rule.Kind, Ref: rule.Ref})
}

func (app *Application) ParseRuleWho(ctx context.Context, owner standing.Owner, raw string) (string, string, bool) {
	return app.parseRuleWho(ctx, owner, raw)
}

func (app *Application) PickOwner(ctx context.Context, r *http.Request, offered []standing.Owner) (standing.Owner, []module.OwnerOption, bool) {
	return app.pickOwner(ctx, r, offered)
}

func (app *Application) ResolvedCorpName(ctx context.Context, corpID int64) (string, bool) {
	return app.resolvedCorpName(ctx, corpID)
}

func (app *Application) DisplayCharacter(ctx context.Context, characterID int64) string {
	return app.displayCharacter(ctx, characterID)
}

func (app *Application) AnonSim() func(http.Handler) http.Handler {
	_, simThrottle := app.anonThrottles()
	return app.throttleAnon(simThrottle)
}

func (app *Application) CachedTypeNames(ctx context.Context, ids []int64) map[int64]string {
	return app.esi.CachedTypeNames(ctx, ids)
}

func (app *Application) CachedPlaceName(ctx context.Context, id int64) (string, bool) {
	return app.esi.CachedPlaceName(ctx, id)
}

func (app *Application) NotePlaceWant(ctx context.Context, id int64) {
	app.notePageWantFromContext(ctx, pageWantPlace, id)
}

func (app *Application) SessionCharacterID(ctx context.Context) int64 {
	return sessionCharID(app.sessions, ctx)
}

func (app *Application) SlotSkillIDs(ctx context.Context) map[string]int64 {
	return app.slotSkillIDs(ctx)
}

func (app *Application) WriteSuggest(w http.ResponseWriter, rows []module.SuggestItem) {
	out := make([]suggestItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, suggestItem(r))
	}
	writeSuggestJSON(w, out)
}

func (app *Application) ServeCSV(w http.ResponseWriter, filename string, header []string, rows [][]string) {
	serveCSV(w, filename, header, rows)
}

func (app *Application) SkillsViewOpened(ctx context.Context, userID, characterID int64) {
	app.foresightOpened(ctx, userID, foresightSkillsView(characterID))
}

func (app *Application) LiveSkillqueue(queue esi.Skillqueue, now time.Time) esi.Skillqueue {
	return liveSkillqueue(queue, now)
}

func (app *Application) RenderFragmentStatus(w http.ResponseWriter, status int, page, define string, data any) {
	app.renderFragmentStatus(w, status, page, define, data)
}

func (app *Application) MarketRegions() []module.RegionOption {
	out := make([]module.RegionOption, 0, len(marketRegions))
	for _, r := range marketRegions {
		out = append(out, module.RegionOption{ID: r.ID, Name: r.Name})
	}
	return out
}

func (app *Application) MarketHubStation(regionID int64) (int64, bool) {
	id, ok := marketHubStations[regionID]
	return id, ok
}

func (app *Application) DefaultMarketRegion() int64 { return defaultMarketRegion }

func (app *Application) GlobalMarketRegion() int64 { return globalMarketRegion }

func (app *Application) MarketRegionName(ctx context.Context, id int64) (string, bool) {
	return app.marketRegionName(ctx, id)
}

func (app *Application) MarketHubName(id int64) (string, bool) { return marketStaticRegionName(id) }

func (app *Application) MarketAllRegions(ctx context.Context) []int64 {
	return app.marketAllRegions(ctx)
}

func (app *Application) MarketCombinedRegions() []int64 { return app.marketCombinedRegions() }

func (app *Application) RegionPicks(ctx context.Context, ids []int64, current int64, href func(regionID int64) string) []module.RegionPick {
	return app.regionPicks(ctx, ids, current, href)
}

func (app *Application) QueueHistoryWant(ctx context.Context, regionID, typeID int64) error {
	if isBotRequest(ctx) {
		return nil
	}
	return app.queries.UpsertMarketHistoryWant(ctx, db.UpsertMarketHistoryWantParams{
		RegionID: regionID, TypeID: typeID, LastRequestedAt: time.Now().UTC(), Priority: wantOrbit,
	})
}

func (app *Application) AgeText(t time.Time) string { return ageText(time.Now(), t) }

func (app *Application) TypeNameOrID(ctx context.Context, typeID int64) string {
	return app.typeNameOrID(ctx, typeID)
}

func (app *Application) DoctrineChosenFor(ctx context.Context, userID int64, raw string) *module.NamedChoice {
	return app.doctrineChosenFor(ctx, userID, raw)
}

func (app *Application) FleetRoles() []string { return opFleetRoles }

func (app *Application) FitViewsPending(ctx context.Context, fitID int64) int64 {
	if isPrefetch(ctx) {
		return app.fitViews.peek(fitID)
	}
	return app.fitViews.count(fitID)
}

func (app *Application) PublicPageURL(path string) string { return app.publicPageURL(path) }

func (app *Application) HeadMeta(meta module.PageMeta) template.HTML {
	return module.RenderPageMeta(meta)
}

func (app *Application) RefreshPublicFitPages(ctx context.Context) int {
	return app.refreshPublicFitPages(ctx)
}

func (app *Application) FlushFitViews(ctx context.Context) { app.flushFitViews(ctx) }

func (app *Application) StoredSnapshot(ctx context.Context, ch db.Character, kind string, out any) error {
	return app.storedSnapshot(ctx, ch, kind, out)
}

func (app *Application) RenderFragment(w http.ResponseWriter, page, define string, data any) {
	app.renderFragment(w, page, define, data)
}

func (app *Application) SuggestTypes(ctx context.Context, query, pool string, limit int64) []module.SuggestItem {
	rows := app.suggestTypes(ctx, query, pool, limit)
	out := make([]module.SuggestItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, module.SuggestItem(r))
	}
	return out
}

func (app *Application) AccessToken(ctx context.Context, ch db.Character) (string, error) {
	return app.validAccessToken(ctx, ch)
}

func (app *Application) PostESI(ctx context.Context, token, path string, body, out any) error {
	return app.esi.PostJSONAuthed(ctx, token, path, body, out)
}

// PostESINoContent is module.Deps.PostESINoContent.
func (app *Application) PostESINoContent(ctx context.Context, token, path string, body any) error {
	return app.esi.PostAuthedNoContent(ctx, token, path, body)
}

func (app *Application) RefreshSnapshot(ctx context.Context, ch db.Character, kind string) error {
	return app.esi.FetchAndStoreSnapshot(ctx, ch, kind)
}

func (app *Application) ModuleEnabled(id string) bool { return moduleCompiledIn(id) }

func (app *Application) StorePublicFitPageNow(ctx context.Context, fitID int64) {
	app.storePublicFitPageNow(ctx, fitID)
}

func (app *Application) DoctrineFitDoc(ctx context.Context, userID, fitID int64) (*fitview.FitDoc, bool) {
	return app.doctrineFitDoc(ctx, userID, fitID)
}

func (app *Application) KillFitEFT(ctx context.Context, killID int64) (string, int64, bool) {
	return app.killFitEFTFor(ctx, killID)
}

func (app *Application) CorpSection(ctx context.Context, characterID int64, kind string, out any) module.CorpSectionState {
	return app.corpSection(ctx, characterID, kind, out)
}

func (app *Application) PickCorpPage(ctx context.Context, r *http.Request) (module.CorpPageSelection, bool, error) {
	return app.pickCorpPage(ctx, r)
}

func (app *Application) CorpStructureNames(ctx context.Context, characterID int64) map[int64]string {
	return app.corpStructureNames(ctx, characterID)
}

func (app *Application) CorpLocationTitle(ctx context.Context, locationID int64, structureNames map[int64]string) string {
	return app.corpLocationTitle(ctx, locationID, structureNames)
}

func (app *Application) LinkPlaceMemo(ctx context.Context, memo map[int64]module.PlaceRef, locationID int64, title string) module.PlaceRef {
	return app.linkPlaceMemo(ctx, memo, locationID, title)
}

func (app *Application) ResolvedStructureTitle(ctx context.Context, structureID int64) string {
	return app.resolvedStructureTitle(ctx, structureID)
}

func (app *Application) TxnCounterparty(ctx context.Context, id int64) (string, bool, bool) {
	return app.txnCounterparty(ctx, id)
}

func (app *Application) AssetLocations(ctx context.Context, items []esi.Asset, extraTitles, nameOverrides map[int64]string) any {
	return app.buildAssetLocationsWith(ctx, items, extraTitles, nameOverrides)
}

func (app *Application) OrderHealthText(myPrice float64, status string, stationBest, regionBest float64) (string, bool) {
	return orderHealthText(myPrice, status, stationBest, regionBest)
}

func (app *Application) CorpDisplayName(ctx context.Context, corpID int64) string {
	return app.corpDisplayName(ctx, corpID)
}

func (app *Application) OwnerPermits(ctx context.Context, st standing.Standing, owner standing.Owner, permission string) bool {
	return app.ownerPermits(ctx, st, owner, permission)
}

func (app *Application) OwnerCorporations(ctx context.Context, o standing.Owner) []int64 {
	return app.ownerCorporations(ctx, o)
}

func (app *Application) SendEVEMail(ctx context.Context, from db.Character, recipientID int64, recipientType, subject, body string, approvedCost int) error {
	return app.sendEVEMail(ctx, from, recipientID, recipientType, subject, body, approvedCost)
}

func (app *Application) ESIRefusalDetail(err error) string { return esiRefusalDetail(err) }

func (app *Application) EconSection(ctx context.Context, characterID int64, kind string, out any) module.EconSectionState {
	return app.econSection(ctx, characterID, kind, out)
}

func (app *Application) RelinkURL(moduleID string, characterID int64) string {
	return relinkURL(moduleID, characterID)
}

func (app *Application) CharLinkHTML(ctx context.Context, characterID int64, name string) template.HTML {
	return charLink(app.viewerCharSet(ctx), characterID, name)
}

func (app *Application) NoteCharacterWant(ctx context.Context, characterID int64) {
	app.notePageWant(ctx, pageWantCharacter, characterID, 0)
}

func (app *Application) MarkMailReadLocally(ctx context.Context, characterID, mailID int64) {
	app.markMailReadLocally(ctx, characterID, mailID)
}

func (app *Application) AttachWalletGraph(ctx context.Context, userID, characterID int64, journal esi.WalletJournal, journalLoaded bool, rangeKey string) any {
	return app.attachWalletGraph(ctx, userID, characterID, journal, journalLoaded, rangeKey)
}

func (app *Application) EmptyWalletGraph() any { return &walletGraphView{State: walletGraphEmpty} }

func (app *Application) WalletFlow(ctx context.Context, ch db.Character) any {
	bundles := app.loadCharSnaps(ctx, ch.UserID, []db.Character{ch}, widgetNeeds(widgetWalletFlow))
	return app.buildWalletFlow(bundles)
}

func (app *Application) AllianceDisplayName(ctx context.Context, allianceID int64) string {
	return app.allianceDisplayName(ctx, allianceID)
}

func (app *Application) ResolvedCharacterName(ctx context.Context, characterID int64) (string, bool) {
	return app.resolvedCharacterName(ctx, characterID)
}

func (app *Application) CharacterLabelPending(ctx context.Context, characterID int64) bool {
	return app.characterLabelPending(ctx, characterID)
}

func (app *Application) CachedCharacterName(id int64) (string, bool) {
	return app.esi.CachedCharacterName(id)
}

func (app *Application) CachedCorpName(id int64) (string, bool) { return app.esi.CachedCorpName(id) }

func (app *Application) LinkPlace(ctx context.Context, locationID int64, title string) module.PlaceRef {
	return app.linkPlace(ctx, locationID, title)
}

func (app *Application) EconLocationTitle(ctx context.Context, locationID int64) string {
	return app.econLocationTitle(ctx, locationID)
}

func (app *Application) RewriteSnapshot(ctx context.Context, characterID int64, kind string, edit func(payload string) (string, bool)) {
	app.rewriteSnapshot(ctx, characterID, kind, edit)
}

func (app *Application) PutESI(ctx context.Context, token, path string, body any) error {
	return app.esi.PutJSONAuthed(ctx, token, path, body)
}

func (app *Application) PostESIPublic(ctx context.Context, path string, body, out any) error {
	return app.esi.PostJSON(ctx, path, body, out)
}

func (app *Application) HistoryDueAmong(ctx context.Context, candidates []module.MarketKey, limit int) []module.MarketKey {
	return app.historyDueAmong(ctx, candidates, limit)
}

func (app *Application) RecordMarketFetchAt(ctx context.Context, kind, state, detail string, at time.Time) {
	app.recordMarketFetchAt(ctx, kind, state, detail, at)
}

func (app *Application) HistoryCandidates(ctx context.Context) ([]module.MarketKey, error) {
	return app.historyCandidates(ctx)
}

func (app *Application) FetchMarketHistory(ctx context.Context, key module.MarketKey) ([]esi.MarketHistoryDay, error) {
	return app.fetchMarketHistory(ctx, key)
}

func (app *Application) NoteStructureIDs(ctx context.Context, ids ...int64) {
	app.noteStructureIDs(ctx, ids...)
}

func (app *Application) WantCorporation(ctx context.Context, id, closeness int64) error {
	return app.wantCorporation(ctx, id, closeness)
}

func (app *Application) WantAlliance(ctx context.Context, id, closeness int64) error {
	return app.wantAlliance(ctx, id, closeness)
}

func (app *Application) ESIGet(ctx context.Context, path string, out any) error {
	return app.esi.Get(ctx, "", path, out)
}

func (app *Application) FetchStructure(ctx context.Context, ch db.Character, id int64) (esi.UniverseStructure, error) {
	return app.esi.FetchStructure(ctx, ch, id)
}

func (app *Application) LearnTypeName(id int64, name string) { app.esi.LearnTypeName(id, name) }

// NoteSearchRecord is the module.Deps face of the search index's
// record hooks (search_index.go): a corporation or alliance
// record applied from a peer becomes searchable in the same pass.
func (app *Application) NoteSearchRecord(kind string, id int64, state, payload string) {
	switch kind {
	case "corporation":
		app.noteSearchCorporationRecord(id, state, payload)
	case "alliance":
		app.noteSearchAllianceRecord(id, state, payload)
	}
}

func (app *Application) ForgetTypeName(id int64) { app.esi.ForgetTypeName(id) }

func (app *Application) MissingTypeNames(limit int) []int64 { return app.esi.MissingTypeNames(limit) }

func (app *Application) NoteTypeNameMiss(id int64) { app.esi.NoteTypeNameMiss(id) }

func (app *Application) PublicOrigin() string { return app.cfg.publicOrigin() }

func (app *Application) RequireAdmin() func(http.Handler) http.Handler { return app.requireAdmin }

// FitBuilder is the fit foundation over this application's stored state.
func (app *Application) FitBuilder() *fitview.Builder { return app.fitBuilder() }

func (app *Application) fitBuilder() *fitview.Builder { return fitview.New(app.queries, app) }

// CachedGroupNames, LoadSnapshot, LocationTitle and SnapshotRoleMissing
// complete fitview.Env (the name caches, snapshots and price guide the
// foundation reads).
func (app *Application) CachedGroupNames(ctx context.Context, ids []int64) map[int64]string {
	return app.esi.CachedGroupNames(ctx, ids)
}

func (app *Application) LoadSnapshot(ctx context.Context, characterID int64, kind string, out any) bool {
	return app.loadCorpSnapshot(ctx, characterID, kind, out)
}

func (app *Application) LocationTitle(ctx context.Context, id int64, locType string) string {
	return app.locationTitle(ctx, id, locType)
}

func (app *Application) SnapshotRoleMissing(ctx context.Context, characterID int64, kind string) bool {
	state, _, found := app.corpKindState(ctx, characterID, kind)
	return found && state == fetchStateRoleMissing
}

func (app *Application) AnonPages() func(http.Handler) http.Handler {
	pageThrottle, _ := app.anonThrottles()
	return app.throttleAnon(pageThrottle)
}
