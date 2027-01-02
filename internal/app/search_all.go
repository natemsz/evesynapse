package app

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	json "github.com/goccy/go-json"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

// searchLimits caps each kind of hit one search gathers: the top
// bar's few, or the results page's many.
type searchLimits struct {
	characters, items, systems, regions, orgs, pilots int
}

// topbarLimits are the top bar's and the quick-jump palette's.
var topbarLimits = searchLimits{characters: 4, items: 6, systems: 4, regions: 3, orgs: 4, pilots: 4}

// searchSystem is a system hit with what the results page filters
// systems by.
type searchSystem struct {
	searchHit
	RegionID   int64
	RegionName string
	Security   float64
}

// searchSet is everything one query finds, kind by kind, local
// tables only: the signed-in user's characters, items, systems,
// regions, warmed corporation, alliance and pilot records, and a
// pilot name no local tier knows yet (Pending, or a pilot resolved
// a moment ago and still warming, in Pilots).
type searchSet struct {
	Characters, Items, Regions, Corporations, Alliances, Pilots []searchHit
	Systems                                                     []searchSystem
	Pending                                                     bool
	// Fix is the corrected query the static data tiers answer when
	// the query as typed found none of them (search_typos.go); "" when
	// they answer it as typed. People and organizations are never
	// corrected.
	Fix string
	// guesses are the pages a pick is likely to open next, for the
	// typing warm-up (setTypingGuesses).
	guesses []typingGuess
}

// searchQuery is a request's query as typed, trimmed.
func searchQuery(r *http.Request) string {
	return strings.TrimSpace(r.URL.Query().Get("q"))
}

// searchAll gathers one query's hits under lim. It never fetches:
// a name the app does not know yet is noted for the worker
// (notePilotNameSearch), which only a signed-in search may do.
// The signed-in user's own characters resolve first (the pilot
// tier needs the own-id set); every other tier then gathers
// concurrently, from the in-memory index when a snapshot exists
// and from SQL when it does not. The set is assembled in the
// fixed tier order, and typing guesses in the order the tiers
// have always noted them: items, corporations, alliances, pilots.
func (app *Application) searchAll(ctx context.Context, q string, userID int64, lim searchLimits) searchSet {
	var set searchSet
	ownIDs := map[int64]bool{}
	var aff *searchAffinity
	if userID > 0 {
		aff = app.searchAffinityFor(ctx, userID)
		if chars, err := app.queries.ListCharactersByUser(ctx, userID); err == nil {
			for _, ch := range chars {
				ownIDs[ch.CharacterID] = true
				if _, ok := nameMatchTier(ch.Name, q); ok && ch.Name != "" {
					set.Characters = append(set.Characters, searchHit{
						Kind: "character", ID: ch.CharacterID, Name: ch.Name, Label: "Your character",
					})
				}
			}
			if len(set.Characters) == 0 {
				if fm := newFuzzyNameMatcher(q); fm.active {
					for _, ch := range chars {
						if ch.Name == "" {
							continue
						}
						lower := strings.ToLower(ch.Name)
						if dist, ok := fm.match(lower, letterMask(lower)); ok {
							set.Characters = append(set.Characters, searchHit{
								Kind: "character", ID: ch.CharacterID, Name: ch.Name, Label: "Your character",
								fuzzyDist: dist,
							})
						}
					}
				}
			}
			sortHitsByName(set.Characters, q)
			set.Characters = capHits(set.Characters, lim.characters)
		} else {
			logging.Errorf("search: list characters for user %d: %v", userID, err)
		}
	}

	var (
		itemFix, systemFix, regionFix     string
		itemHits, regionHits              []searchHit
		corpHits, allianceHits, pilotHits []searchHit
		systems                           []searchSystem
		itemGuesses, corpGuesses          []typingGuess
		allianceGuesses, pilotGuesses     []typingGuess
	)
	var wg sync.WaitGroup
	wg.Add(6)
	go func() {
		defer wg.Done()
		itemHits, itemGuesses, itemFix = app.searchItemTier(ctx, q, lim.items)
	}()
	go func() {
		defer wg.Done()
		systems, systemFix = app.searchSystemTier(ctx, q, lim.systems, aff)
	}()
	go func() {
		defer wg.Done()
		regionHits, regionFix = app.searchRegionTier(ctx, q, lim.regions, aff)
	}()
	go func() {
		defer wg.Done()
		corpHits, corpGuesses = app.searchCorporationTier(ctx, q, lim.orgs, aff)
	}()
	go func() {
		defer wg.Done()
		allianceHits, allianceGuesses = app.searchAllianceTier(ctx, q, lim.orgs, aff)
	}()
	go func() {
		defer wg.Done()
		pilotHits, pilotGuesses = app.searchPilotTier(ctx, q, ownIDs, lim.pilots, aff)
	}()
	wg.Wait()

	set.Items = itemHits
	set.Systems = systems
	for _, fix := range []string{itemFix, systemFix, regionFix} {
		if fix != "" {
			set.Fix = fix
			break
		}
	}
	set.Regions = regionHits
	set.Corporations = corpHits
	set.Alliances = allianceHits
	set.Pilots = pilotHits
	set.guesses = append(set.guesses, itemGuesses...)
	set.guesses = append(set.guesses, corpGuesses...)
	set.guesses = append(set.guesses, allianceGuesses...)
	set.guesses = append(set.guesses, pilotGuesses...)

	// No character of either kind matched: if the query reads as
	// a full pilot name, note the one-per-name resolution want and
	// say the search is under way instead of silently offering
	// nothing; a name resolved a moment ago answers as its pilot.
	if userID > 0 && len(set.Characters) == 0 && len(set.Pilots) == 0 {
		pending, hit := app.notePilotNameSearch(ctx, q, set.Items)
		set.Pending = pending
		if hit != nil && !ownIDs[hit.ID] {
			set.Pilots = append(set.Pilots, *hit)
		}
	}
	return set
}

// searchItemTier is the items tier: the shared suggestion feed,
// plus the warming guesses landing on any of these should trigger
// (a jump to a result should land on a warming chart, not a cold
// one).
func (app *Application) searchItemTier(ctx context.Context, q string, limItems int) (hits []searchHit, guesses []typingGuess, fix string) {
	items, fix := app.suggestTypesFix(ctx, q, suggestPoolAll, int64(limItems))
	for i, it := range items {
		hits = append(hits, searchHit{Kind: "item", ID: it.ID, Name: it.Name, Label: it.Label})
		if i < suggestedWarmed {
			guesses = append(guesses, typingGuess{kind: pageWantHistory, id: it.ID, region: defaultMarketRegion})
		}
	}
	return hits, guesses, fix
}

// searchSystemTier is the systems tier: the local star map. A
// system names its region and carries its security status.
func (app *Application) searchSystemTier(ctx context.Context, q string, limSystems int, aff *searchAffinity) ([]searchSystem, string) {
	if snap := app.searchSnapshot(); snap != nil {
		out := snap.searchSystems(q, int64(limSystems), aff)
		if len(out) == 0 && snap.vocab != nil {
			if fix, ok := snap.vocab.correct(q); ok {
				return snap.searchSystems(fix, int64(limSystems), aff), fix
			}
		}
		return out, ""
	}
	var out []searchSystem
	if rows, err := app.queries.SuggestSDESystems(ctx, db.SuggestSDESystemsParams{Q: q, Lim: int64(limSystems)}); err == nil {
		for _, row := range rows {
			sec, tier := secRound(row.Security)
			out = append(out, searchSystem{
				searchHit: searchHit{Kind: "system", ID: row.SystemID, Name: row.Name, Label: "System · " + row.RegionName,
					Sec: sec, SecTier: tier, affinity: aff.systemScore(row.SystemID, row.RegionID)},
				RegionID: row.RegionID, RegionName: row.RegionName, Security: row.Security,
			})
		}
		if aff != nil && len(out) > 1 {
			slices.SortStableFunc(out, func(a, b searchSystem) int {
				ti, _ := nameMatchTier(a.Name, q)
				tj, _ := nameMatchTier(b.Name, q)
				return cmp.Or(cmp.Compare(ti, tj), cmp.Compare(b.affinity, a.affinity), cmp.Compare(a.Name, b.Name))
			})
		}
	} else {
		logging.Errorf("search: systems for %q: %v", q, err)
	}
	return out, ""
}

func (app *Application) searchRegionTier(ctx context.Context, q string, limRegions int, aff *searchAffinity) ([]searchHit, string) {
	if snap := app.searchSnapshot(); snap != nil {
		out := snap.searchRegions(q, int64(limRegions), aff)
		if len(out) == 0 && snap.vocab != nil {
			if fix, ok := snap.vocab.correct(q); ok {
				return snap.searchRegions(fix, int64(limRegions), aff), fix
			}
		}
		return out, ""
	}
	var out []searchHit
	if rows, err := app.queries.SuggestSDERegions(ctx, db.SuggestSDERegionsParams{Q: q, Lim: int64(limRegions)}); err == nil {
		for _, row := range rows {
			out = append(out, searchHit{Kind: "region", ID: row.RegionID, Name: row.Name, Label: "Region", affinity: aff.regionScore(row.RegionID)})
		}
		if aff != nil && len(out) > 1 {
			sortHitsByName(out, q)
		}
	} else {
		logging.Errorf("search: regions for %q: %v", q, err)
	}
	return out, ""
}

// searchCorporationTier and searchAllianceTier are the
// corporations and alliances tiers: the warmed public records, so a
// name the app knows links straight to its record page.
func (app *Application) searchCorporationTier(ctx context.Context, q string, limOrgs int, aff *searchAffinity) (hits []searchHit, guesses []typingGuess) {
	return app.searchOrgTier(ctx, q, limOrgs, "corporation", "Corporation", pageWantCorporation, aff,
		func(q string, lim int) ([]searchHit, bool) { return app.searchIndexCorporations(q, lim, aff) },
		func(id int64) int { return aff.corpScore(id) },
		func(ctx context.Context, q string) ([]orgSearchRecord, error) {
			rows, err := app.queries.SearchCorporationRecordsByName(ctx, q)
			out := make([]orgSearchRecord, 0, len(rows))
			for _, row := range rows {
				if payload, ok := module.DecodeCorpPayload(row.Payload); ok {
					out = append(out, orgSearchRecord{id: row.CorporationID, name: payload.Corp.Name, ticker: payload.Corp.Ticker})
				}
			}
			return out, err
		})
}

func (app *Application) searchAllianceTier(ctx context.Context, q string, limOrgs int, aff *searchAffinity) (hits []searchHit, guesses []typingGuess) {
	return app.searchOrgTier(ctx, q, limOrgs, "alliance", "Alliance", pageWantAlliance, aff,
		func(q string, lim int) ([]searchHit, bool) { return app.searchIndexAlliances(q, lim, aff) },
		func(id int64) int { return aff.allianceScore(id) },
		func(ctx context.Context, q string) ([]orgSearchRecord, error) {
			rows, err := app.queries.SearchAllianceRecordsByName(ctx, q)
			out := make([]orgSearchRecord, 0, len(rows))
			for _, row := range rows {
				if payload, ok := module.DecodeAlliancePayload(row.Payload); ok {
					out = append(out, orgSearchRecord{id: row.AllianceID, name: payload.Alliance.Name, ticker: payload.Alliance.Ticker})
				}
			}
			return out, err
		})
}

// orgSearchRecord is one decoded corporation or alliance record
// from the SQL search path.
type orgSearchRecord struct {
	id           int64
	name, ticker string
}

// searchOrgTier is the shared corporation and alliance tier: the
// in-memory index when it has landed, otherwise the SQL records,
// matched, labeled, sorted and capped the same way. Every hit is
// noted as a typing guess of kind want.
func (app *Application) searchOrgTier(ctx context.Context, q string, lim int, kind, fallback string, want pageWantKind, aff *searchAffinity,
	indexed func(q string, lim int) ([]searchHit, bool),
	scoreOf func(int64) int,
	records func(ctx context.Context, q string) ([]orgSearchRecord, error)) (hits []searchHit, guesses []typingGuess) {
	if found, ok := indexed(q, lim); ok {
		hits = found
	} else if rows, err := records(ctx, q); err == nil {
		collect := func(src []orgSearchRecord, fuzzy bool) {
			var fm *fuzzyNameMatcher
			if fuzzy {
				fm = newFuzzyNameMatcher(q)
				if !fm.active {
					return
				}
			}
			for _, row := range src {
				dist := 0
				if fuzzy {
					lower := strings.ToLower(row.name)
					d, ok := fm.match(lower, letterMask(lower))
					if !ok {
						continue
					}
					dist = d
				} else if _, ok := nameMatchTier(row.name, q); !ok {
					continue
				}
				hits = append(hits, searchHit{
					Kind: kind, ID: row.id, Name: row.name, Label: orgTickerLabel(row.ticker, fallback),
					affinity: scoreOf(row.id), fuzzyDist: dist,
				})
			}
		}
		collect(rows, false)
		if len(hits) == 0 {
			if tok := longestSearchWord(q); tok != "" {
				if wide, werr := records(ctx, tok); werr == nil {
					collect(wide, false)
					if len(hits) == 0 {
						collect(wide, true)
					}
				}
			}
		}
		sortHitsByName(hits, q)
		hits = capHits(hits, lim)
	} else {
		logging.Errorf("search: %s records for %q: %v", kind, q, err)
	}
	for _, h := range hits {
		guesses = append(guesses, typingGuess{kind: want, id: h.ID})
	}
	return hits, guesses
}

// searchPilotTier is the pilots tier: the warmed pilot records,
// skipping the searcher's own characters (they answer in the
// characters tier).
func (app *Application) searchPilotTier(ctx context.Context, q string, ownIDs map[int64]bool, limPilots int, aff *searchAffinity) (hits []searchHit, guesses []typingGuess) {
	if indexed, ok := app.searchIndexPilots(q, ownIDs, limPilots, aff); ok {
		hits = indexed
	} else if rows, err := app.queries.SearchPilotRecordsByName(ctx, q); err == nil {
		collect := func(src []db.SearchPilotRecordsByNameRow, fuzzy bool) {
			var fm *fuzzyNameMatcher
			if fuzzy {
				fm = newFuzzyNameMatcher(q)
				if !fm.active {
					return
				}
			}
			for _, row := range src {
				if ownIDs[row.CharacterID] || row.Payload == "" {
					continue
				}
				var payload pilotPayload
				if jerr := json.Unmarshal([]byte(row.Payload), &payload); jerr != nil || payload.Profile.Name == "" {
					continue
				}
				dist := 0
				if fuzzy {
					lower := strings.ToLower(payload.Profile.Name)
					d, ok := fm.match(lower, letterMask(lower))
					if !ok {
						continue
					}
					dist = d
				} else if _, ok := nameMatchTier(payload.Profile.Name, q); !ok {
					continue
				}
				label := "Pilot"
				if payload.Corp.Name != "" {
					label = payload.Corp.Name
				}
				hits = append(hits, searchHit{
					Kind: "pilot", ID: row.CharacterID, Name: payload.Profile.Name, Label: label,
					affinity:  aff.pilotScore(row.CharacterID, payload.Profile.CorporationID, payload.Profile.AllianceID),
					fuzzyDist: dist,
				})
			}
		}
		collect(rows, false)
		if len(hits) == 0 {
			if tok := longestSearchWord(q); tok != "" {
				if wide, werr := app.queries.SearchPilotRecordsByName(ctx, tok); werr == nil {
					collect(wide, false)
					if len(hits) == 0 {
						collect(wide, true)
					}
				}
			}
		}
		sortHitsByName(hits, q)
		hits = capHits(hits, limPilots)
	} else {
		logging.Errorf("search: pilot records for %q: %v", q, err)
	}
	for _, h := range hits {
		guesses = append(guesses, typingGuess{kind: pageWantPilot, id: h.ID})
	}
	return hits, guesses
}

// SuggestPeople is the pilot, corporation and alliance tiers in one list,
// for a box that takes any of them: the exact name first, then names that
// begin with q, pilots before corporations before alliances. A pilot no
// tier knows is looked up in EVE, and the row that says so is asked about
// again.
func (app *Application) SuggestPeople(ctx context.Context, q string, limit int) []module.SuggestItem {
	each := (limit + 2) / 3
	aff := app.searchAffinityFor(ctx, app.userID(ctx))
	pilots, _ := app.searchPilotTier(ctx, q, nil, each, aff)
	pending := false
	if len(pilots) == 0 {
		var found *searchHit
		if pending, found = app.notePilotNameSearch(ctx, q, nil); found != nil {
			pilots = append(pilots, *found)
		}
	}
	corporations, _ := app.searchCorporationTier(ctx, q, each, aff)
	alliances, _ := app.searchAllianceTier(ctx, q, each, aff)
	var out []module.SuggestItem
	for _, kind := range []struct {
		word string
		hits []searchHit
	}{{"Pilot", pilots}, {"Corporation", corporations}, {"Alliance", alliances}} {
		for _, h := range kind.hits {
			label := kind.word
			if h.Label != label {
				label += " · " + h.Label
			}
			out = append(out, module.SuggestItem{ID: h.ID, Name: h.Name, Label: label, Kind: h.Kind})
		}
	}
	rank := func(row module.SuggestItem) int {
		if strings.EqualFold(row.Name, q) {
			return -1
		}
		tier, _ := nameMatchTier(row.Name, q)
		return tier
	}
	slices.SortStableFunc(out, func(a, b module.SuggestItem) int { return cmp.Compare(rank(a), rank(b)) })
	out = out[:min(len(out), limit)]
	if pending {
		p := pilotPendingHit(q)
		out = append(out, module.SuggestItem{Name: p.Name, Label: p.Label, Kind: p.Kind})
	}
	return out
}

// pilotPendingHit is the row that says a pilot's name is being looked up.
func pilotPendingHit(q string) searchHit {
	return searchHit{Kind: "pilot-pending", Name: "Searching for “" + q + "”…", Label: "Pilot"}
}

func capHits(hits []searchHit, n int) []searchHit {
	if len(hits) > n {
		return hits[:n]
	}
	return hits
}

// exactFirst moves the hits named just as typed to the front, places
// before the rest: "jita" is the system before a corporation of that
// name, and both before a shirt with Jita on it.
func exactFirst(hits []searchHit, q string) {
	rank := func(h searchHit) int {
		switch {
		case !strings.EqualFold(h.Name, q):
			return 2
		case h.Kind == "system" || h.Kind == "region":
			return 0
		}
		return 1
	}
	slices.SortStableFunc(hits, func(a, b searchHit) int { return cmp.Compare(rank(a), rank(b)) })
}

// rankTopbarHits orders non-own-character results for the banner box:
// exact places, then exact names, then clean matches inside the
// user's constellation (corp mates, contacts, mail interactions, own
// orgs, current system), then word-start/prefix matches before
// mid-word substrings, and finally typo-corrected matches.
func rankTopbarHits(hits []searchHit, q string) {
	lowerQ := strings.ToLower(strings.TrimSpace(q))
	bucket := func(h searchHit) int {
		switch {
		case h.fuzzyDist > 0:
			return 5
		case strings.EqualFold(h.Name, q) && (h.Kind == "system" || h.Kind == "region"):
			return 0
		case strings.EqualFold(h.Name, q):
			return 1
		case h.affinity > 0:
			return 2
		case isWordStartMatch(strings.ToLower(h.Name), lowerQ):
			return 3
		default:
			return 4
		}
	}
	slices.SortStableFunc(hits, func(a, b searchHit) int {
		ba, bb := bucket(a), bucket(b)
		if ba != bb {
			return cmp.Compare(ba, bb)
		}
		if ba == 2 && a.affinity != b.affinity {
			return cmp.Compare(b.affinity, a.affinity)
		}
		if ba == 5 {
			if a.fuzzyDist != b.fuzzyDist {
				return cmp.Compare(a.fuzzyDist, b.fuzzyDist)
			}
			if a.affinity != b.affinity {
				return cmp.Compare(b.affinity, a.affinity)
			}
		}
		return 0
	})
}

// handleTopbarSearch serves GET /search.json?q=: the signed-in
// user's characters first (they're the highest-intent match),
// then what is named exactly as typed, then items, systems, regions,
// corporations, alliances, and warmed pilot records. It also backs the Ctrl+K quick-jump
// palette, which renders the same hits grouped by kind. Every hit
// notes the page a pick would open as a typing guess, so whichever
// result the user jumps to is already warming.
func (app *Application) handleTopbarSearch(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := searchQuery(r)
	hits := []searchHit{}
	if len(q) < 2 {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(hits)
		return
	}
	userID := app.userID(ctx)
	set := app.searchAll(ctx, q, userID, topbarLimits)
	hits = append(hits, set.Characters...)
	hits = append(hits, set.Items...)
	for _, s := range set.Systems {
		hits = append(hits, s.searchHit)
	}
	hits = append(hits, set.Regions...)
	hits = append(hits, set.Corporations...)
	hits = append(hits, set.Alliances...)
	hits = append(hits, set.Pilots...)
	rankTopbarHits(hits[len(set.Characters):], q)
	if userID > 0 { // anonymous typing warms nothing ahead of a visit
		app.setTypingGuesses(ctx, app.typingBox(ctx, "topbar"), set.guesses, time.Now().UTC())
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if set.Pending {
		hits = append(hits, pilotPendingHit(q))
		// The box re-asks while a name resolves; a cached pending
		// answer would hide the real suggestion when it lands.
		w.Header().Set("Cache-Control", "no-store")
	} else {
		w.Header().Set("Cache-Control", "private, max-age=30")
	}
	if r.URL.Query().Get("all") == "1" {
		// The banner box's last row: the results page, every kind
		// of match with its filters (the palette adds its own).
		hits = append(hits, searchHit{Kind: "all", Name: "All results for “" + q + "”", Label: "Search"})
	}
	_ = json.NewEncoder(w).Encode(hits)
}
