package app

// ---------------------------------------------------------------------------
// Killboard name search: the box at the head of the feed. One merged
// lookup over the local name sources (warmed pilot, corporation and
// alliance records; SDE systems, regions and ship types) answers the
// suggestion feed and the search form alike: every hit names one of
// the feed's scopes, and a pick (or the form's redirect) lands on
// /intel/kills/?<kind>=<id>. Nothing here fetches: a pilot name no
// record knows yet goes through the same name-resolution want the
// banner search notes (notePilotNameSearch), so a real but unwarmed
// pilot still resolves, a moment later.
// ---------------------------------------------------------------------------

import (
	"cmp"
	"context"
	"math"
	"net/http"
	"slices"
	"sort"
	"strings"

	json "github.com/goccy/go-json"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

// kbSearchItem is one killboard suggestion: the scope a pick opens,
// the name, and its context line (a corporation's or alliance's
// ticker, a system's region, a ship's class). A system's security
// rides in Sec and SecTier, as the banner search's hits carry it. A
// "pilot-pending" item is the not-yet-resolved name search: it
// names no scope and is never a pick.
type kbSearchItem struct {
	Kind    string `json:"kind"` // "character" | "corporation" | "alliance" | "system" | "region" | "ship" | "pilot-pending"
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Sub     string `json:"sub,omitempty"`
	Sec     string `json:"sec,omitempty"`
	SecTier int    `json:"secTier,omitempty"`
}

// kbSearchLimit caps the merged suggestions: the dropdown stays
// thumb-sized however many kinds match.
const kbSearchLimit = 10

type kbSearchCand struct {
	item kbSearchItem
	tier int
}

// killboardSearch is the killboard box's search: the best
// kbSearchLimit hits of killScopeSearch.
func (app *Application) killboardSearch(ctx context.Context, q string, userID int64) (hits []kbSearchItem, pending bool) {
	hits, pending = app.killScopeSearch(ctx, q, userID, true)
	return hits[:min(len(hits), kbSearchLimit)], pending
}

// killScopeSearch merges one query's hits from the six lookups,
// each bounded, under the app's name-match discipline (prefix
// before substring, then name). Kinds gather in the feed's own
// scope order, so a dead tie between two kinds breaks the way the
// handler itself would scope it. It also reports the pilot-name
// resolution state: pending while an unwarmed pilot's name is
// being resolved (the want is noted here, exactly as the banner
// search notes it), with a just-resolved pilot folded into the
// hits. Without ships it leaves ship types out, for Battle
// Reports, whose list no ship narrows.
func (app *Application) killScopeSearch(ctx context.Context, q string, userID int64, ships bool) (hits []kbSearchItem, pending bool) {
	q = strings.TrimSpace(q)
	if len(q) < 2 {
		return nil, false
	}
	var cands []kbSearchCand
	// addFor ranks one kind's hits against the query they answer.
	addFor := func(mq string, items []kbSearchItem) {
		sort.SliceStable(items, func(i, j int) bool {
			ti, _ := nameMatchTier(items[i].Name, mq)
			tj, _ := nameMatchTier(items[j].Name, mq)
			if ti != tj {
				return ti < tj
			}
			return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
		})
		if len(items) > kbSearchLimit {
			items = items[:kbSearchLimit]
		}
		for _, it := range items {
			tier, _ := nameMatchTier(it.Name, mq)
			cands = append(cands, kbSearchCand{item: it, tier: tier})
		}
	}
	add := func(items []kbSearchItem) { addFor(q, items) }

	// The static data kinds: systems, regions, ships. When none
	// match as typed they are read again with the misspellings
	// fixed (search_typos.go); people are never corrected.
	var shipHits []searchHit
	sdeKinds := func(mq string) int {
		found := 0
		if rows, err := app.queries.SuggestSDESystems(ctx, db.SuggestSDESystemsParams{Q: mq, Lim: kbSearchLimit}); err == nil {
			var items []kbSearchItem
			for _, row := range rows {
				if _, ok := nameMatchTier(row.Name, mq); !ok {
					continue
				}
				sec, tier := secRound(row.Security)
				items = append(items, kbSearchItem{Kind: "system", ID: row.SystemID, Name: row.Name, Sub: row.RegionName, Sec: sec, SecTier: tier})
			}
			found += len(items)
			addFor(mq, items)
		} else {
			logging.Errorf("killboard search: systems for %q: %v", mq, err)
		}
		if rows, err := app.queries.SuggestSDERegions(ctx, db.SuggestSDERegionsParams{Q: mq, Lim: kbSearchLimit}); err == nil {
			var items []kbSearchItem
			for _, row := range rows {
				items = append(items, kbSearchItem{Kind: "region", ID: row.RegionID, Name: row.Name})
			}
			found += len(items)
			addFor(mq, items)
		} else {
			logging.Errorf("killboard search: regions for %q: %v", mq, err)
		}
		if rows, err := app.queries.SuggestSDEShips(ctx, db.SuggestSDEShipsParams{Q: mq, Lim: kbSearchLimit}); err == nil {
			var items []kbSearchItem
			for _, row := range rows {
				if ships {
					items = append(items, kbSearchItem{Kind: "ship", ID: row.TypeID, Name: row.Name, Sub: row.GroupName})
				}
				if mq == q {
					// Only a ship named as typed tells the pilot
					// lookup the text is not a pilot's name.
					shipHits = append(shipHits, searchHit{Kind: "item", ID: row.TypeID, Name: row.Name})
				}
			}
			found += len(items)
			addFor(mq, items)
		} else {
			logging.Errorf("killboard search: ships for %q: %v", mq, err)
		}
		return found
	}
	if sdeKinds(q) == 0 {
		if fix, ok := app.CorrectSearch(q); ok {
			sdeKinds(fix)
		}
	}

	// People and organizations ride the banner search's tiers: the
	// in-memory index where it is built, the warmed records otherwise,
	// each already ranked and capped.
	aff := app.searchAffinityFor(ctx, userID)
	pilots, _ := app.searchPilotTier(ctx, q, nil, kbSearchLimit, aff)
	charHit := len(pilots) > 0
	add(kbItemsFromHits("character", pilots, "Pilot"))
	corps, _ := app.searchCorporationTier(ctx, q, kbSearchLimit, aff)
	add(kbItemsFromHits("corporation", corps, "Corporation"))
	alliances, _ := app.searchAllianceTier(ctx, q, kbSearchLimit, aff)
	add(kbItemsFromHits("alliance", alliances, "Alliance"))

	// No warmed pilot matched: a signed-in search for a full pilot
	// name notes the resolution want, exactly as the banner search
	// does, and a name resolved a moment ago answers at once.
	if userID > 0 && !charHit {
		p, hit := app.notePilotNameSearch(ctx, q, shipHits)
		pending = p
		if hit != nil {
			tier, _ := nameMatchTier(hit.Name, q)
			cands = append(cands, kbSearchCand{item: kbSearchItem{Kind: "character", ID: hit.ID, Name: hit.Name}, tier: tier})
		}
	}

	slices.SortStableFunc(cands, func(a, b kbSearchCand) int {
		return cmp.Or(
			cmp.Compare(a.tier, b.tier),
			cmp.Compare(strings.ToLower(a.item.Name), strings.ToLower(b.item.Name)),
		)
	})
	for _, c := range cands {
		hits = append(hits, c.item)
	}
	return hits, pending
}

// handleKillboardSuggest serves GET /intel/kills/suggest?q=: the
// killboard box's live suggestions. Local tables only, like every
// search feed in the app. While a pilot name resolves, the answer
// carries the pending row and is never cached, so the box's next
// ask sees the real suggestion when it lands.
func (app *Application) handleKillboardSuggest(w http.ResponseWriter, r *http.Request) {
	app.suggestKillScopes(w, r, app.killboardSearch)
}

// handleBattleSuggest serves GET /intel/battles/suggest?q=: the same for
// the search on Battle Reports.
func (app *Application) handleBattleSuggest(w http.ResponseWriter, r *http.Request) {
	app.suggestKillScopes(w, r, app.battleSearch)
}

// battleSearch is the search on Battle Reports. The exact name comes
// first if it is a place or has battles, then whoever has the most, so an
// alliance is not lost behind small corporations with nearly its name.
func (app *Application) battleSearch(ctx context.Context, q string, userID int64) (hits []kbSearchItem, pending bool) {
	hits, pending = app.killScopeSearch(ctx, q, userID, false)
	ids := make([]int64, len(hits))
	for i, h := range hits {
		ids[i] = h.ID
	}
	rows, err := app.queries.CountBattlesOf(ctx, ids)
	if err != nil {
		logging.Errorf("battle search: count for %q: %v", q, err)
	}
	battles := make(map[int64]int64, len(rows))
	for _, row := range rows {
		battles[row.ID] = row.Battles
	}
	for _, h := range hits {
		place := h.Kind == "system" || h.Kind == "region"
		if (place || battles[h.ID] > 0) && strings.EqualFold(h.Name, strings.TrimSpace(q)) {
			battles[h.ID] = math.MaxInt64
		}
	}
	slices.SortStableFunc(hits, func(a, b kbSearchItem) int { return cmp.Compare(battles[b.ID], battles[a.ID]) })
	return hits[:min(len(hits), kbSearchLimit)], pending
}

func (app *Application) suggestKillScopes(w http.ResponseWriter, r *http.Request, search func(ctx context.Context, q string, userID int64) ([]kbSearchItem, bool)) {
	ctx := r.Context()
	q := searchQuery(r)
	items := []kbSearchItem{}
	pending := false
	if len(q) >= 2 {
		var hits []kbSearchItem
		hits, pending = search(ctx, q, app.userID(ctx))
		items = append(items, hits...)
	}
	if pending {
		items = append(items, kbSearchItem{Kind: "pilot-pending", Name: "Searching for “" + q + "”…"})
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if pending {
		w.Header().Set("Cache-Control", "no-store")
	} else {
		w.Header().Set("Cache-Control", "private, max-age=30")
	}
	_ = json.NewEncoder(w).Encode(items)
}

// kbItemsFromHits turns one search tier's hits into killboard
// suggestions of kind: the hit's label (a pilot's corporation, an
// organization's ticker) is the sub line, and the tier's plain
// fallback label (fallback) is no sub line at all.
func kbItemsFromHits(kind string, hits []searchHit, fallback string) []kbSearchItem {
	items := make([]kbSearchItem, 0, len(hits))
	for _, h := range hits {
		sub := h.Label
		if sub == fallback {
			sub = ""
		}
		items = append(items, kbSearchItem{Kind: kind, ID: h.ID, Name: h.Name, Sub: sub})
	}
	return items
}
