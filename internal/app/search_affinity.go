package app

import (
	"context"
	"sync"
	"time"

	"evesynapse/internal/app/module"
	"evesynapse/internal/esi"
)

// ---------------------------------------------------------------------------
// Per-user search affinity (search_affinity.go): scores pilots,
// corporations, alliances, systems and regions that sit inside a
// signed-in user's own constellation (own corporations and alliances,
// corp mates, contacts, recent mail senders/recipients, and current
// system/region). Built from stored snapshots only (zero ESI calls)
// and cached briefly per user so typing keystrokes reads memory only.
// ---------------------------------------------------------------------------

const (
	searchAffinityTTL = 2 * time.Minute
	searchAffinityCap = 512
)

type searchAffinity struct {
	ownCorps     map[int64]bool
	ownAlliances map[int64]bool
	corpMates    map[int64]bool
	pilots       map[int64]int
	corps        map[int64]int
	alliances    map[int64]int
	systems      map[int64]int
	regions      map[int64]int
}

type searchAffinityEntry struct {
	aff       *searchAffinity
	fetchedAt time.Time
}

type searchAffinityCache struct {
	mu      sync.RWMutex
	entries map[int64]searchAffinityEntry
}

func (a *searchAffinity) pilotScore(id, corpID, allianceID int64) int {
	if a == nil {
		return 0
	}
	score := a.pilots[id]
	switch {
	case (corpID > 0 && a.ownCorps[corpID]) || a.corpMates[id]:
		score += 40
	case allianceID > 0 && a.ownAlliances[allianceID]:
		score += 20
	}
	return score
}

func (a *searchAffinity) corpScore(id int64) int {
	if a == nil {
		return 0
	}
	return a.corps[id]
}

func (a *searchAffinity) allianceScore(id int64) int {
	if a == nil {
		return 0
	}
	return a.alliances[id]
}

func (a *searchAffinity) systemScore(id, regionID int64) int {
	if a == nil {
		return 0
	}
	if s := a.systems[id]; s > 0 {
		return s
	}
	if regionID > 0 && a.regions[regionID] > 0 {
		return 10
	}
	return 0
}

func (a *searchAffinity) regionScore(id int64) int {
	if a == nil {
		return 0
	}
	return a.regions[id]
}

// searchAffinityFor returns the signed-in user's cached social and
// location affinity map, rebuilding from stored snapshots when stale.
// Anonymous callers (userID <= 0) get nil.
func (app *Application) searchAffinityFor(ctx context.Context, userID int64) *searchAffinity {
	if userID <= 0 {
		return nil
	}
	now := time.Now()
	app.searchAff.mu.RLock()
	if e, ok := app.searchAff.entries[userID]; ok && now.Sub(e.fetchedAt) < searchAffinityTTL {
		app.searchAff.mu.RUnlock()
		return e.aff
	}
	app.searchAff.mu.RUnlock()

	aff := app.buildSearchAffinity(ctx, userID)
	app.searchAff.mu.Lock()
	if app.searchAff.entries == nil {
		app.searchAff.entries = make(map[int64]searchAffinityEntry)
	}
	if len(app.searchAff.entries) >= searchAffinityCap {
		// Evict expired entries first; if still full, drop oldest.
		for k, v := range app.searchAff.entries {
			if now.Sub(v.fetchedAt) >= searchAffinityTTL {
				delete(app.searchAff.entries, k)
			}
		}
		if len(app.searchAff.entries) >= searchAffinityCap {
			var oldestKey int64
			var oldestAt time.Time
			for k, v := range app.searchAff.entries {
				if oldestAt.IsZero() || v.fetchedAt.Before(oldestAt) {
					oldestKey, oldestAt = k, v.fetchedAt
				}
			}
			delete(app.searchAff.entries, oldestKey)
		}
	}
	app.searchAff.entries[userID] = searchAffinityEntry{aff: aff, fetchedAt: now}
	app.searchAff.mu.Unlock()
	return aff
}

func (app *Application) buildSearchAffinity(ctx context.Context, userID int64) *searchAffinity {
	aff := &searchAffinity{
		ownCorps:     map[int64]bool{},
		ownAlliances: map[int64]bool{},
		corpMates:    map[int64]bool{},
		pilots:       map[int64]int{},
		corps:        map[int64]int{},
		alliances:    map[int64]int{},
		systems:      map[int64]int{},
		regions:      map[int64]int{},
	}
	chars, err := app.queries.ListCharactersByUser(ctx, userID)
	if err != nil || len(chars) == 0 {
		return aff
	}
	ownChars := make(map[int64]bool, len(chars))
	for _, ch := range chars {
		ownChars[ch.CharacterID] = true
	}

	// Own corporations and alliances.
	if corpRows, err := app.queries.ListCharacterCorporationsByUser(ctx, userID); err == nil {
		for _, cr := range corpRows {
			if cr.CorporationID <= 0 {
				continue
			}
			if !aff.ownCorps[cr.CorporationID] {
				aff.ownCorps[cr.CorporationID] = true
				aff.corps[cr.CorporationID] = max(aff.corps[cr.CorporationID], 60)
				if rec, err := app.queries.GetCorporationRecord(ctx, cr.CorporationID); err == nil && rec.Payload != "" {
					if p, ok := module.DecodeCorpPayload(rec.Payload); ok && p.Corp.AllianceID > 0 {
						aff.ownAlliances[p.Corp.AllianceID] = true
						aff.alliances[p.Corp.AllianceID] = max(aff.alliances[p.Corp.AllianceID], 60)
					}
				}
			}
		}
	}

	pilotContact := map[int64]int{}
	corpContact := map[int64]int{}
	allianceContact := map[int64]int{}
	pilotMail := map[int64]int{}
	corpMail := map[int64]int{}
	allianceMail := map[int64]int{}
	loadedCorpMembers := map[int64]bool{}

	for _, ch := range chars {
		cid := ch.CharacterID

		// Personal contacts: positive standing or watched contacts get a
		// slightly stronger boost; any contact still matters.
		var contacts esi.Contacts
		if app.LoadSnapshot(ctx, cid, esi.SnapContacts, &contacts) {
			for _, c := range contacts {
				if c.ContactID <= 0 || c.IsBlocked {
					continue
				}
				bonus := 30
				if c.Standing > 0 || c.IsWatched {
					bonus = 40
				}
				switch c.ContactType {
				case "character":
					if !ownChars[c.ContactID] && bonus > pilotContact[c.ContactID] {
						pilotContact[c.ContactID] = bonus
					}
				case "corporation":
					if bonus > corpContact[c.ContactID] {
						corpContact[c.ContactID] = bonus
					}
				case "alliance":
					if bonus > allianceContact[c.ContactID] {
						allianceContact[c.ContactID] = bonus
					}
				}
			}
		}

		// Recent mail interactions (senders and direct recipients).
		var mail esi.MailHeaders
		if app.LoadSnapshot(ctx, cid, esi.SnapMail, &mail) {
			for _, m := range mail {
				if m.From > 0 && !ownChars[m.From] {
					pilotMail[m.From]++
				}
				for _, rec := range m.Recipients {
					if rec.RecipientID <= 0 {
						continue
					}
					switch rec.RecipientType {
					case "character":
						if !ownChars[rec.RecipientID] {
							pilotMail[rec.RecipientID]++
						}
					case "corporation":
						corpMail[rec.RecipientID]++
					case "alliance":
						allianceMail[rec.RecipientID]++
					}
				}
			}
		}

		// Corporation members roster (when stored on a corp-scoped character).
		var members []int64
		if !loadedCorpMembers[cid] && app.LoadSnapshot(ctx, cid, esi.SnapCorpMembers, &members) {
			loadedCorpMembers[cid] = true
			for _, mid := range members {
				if mid > 0 && !ownChars[mid] {
					aff.corpMates[mid] = true
				}
			}
		}

		// Current solar system and region.
		var loc esi.Location
		if app.LoadSnapshot(ctx, cid, esi.SnapLocation, &loc) && loc.SolarSystemID > 0 {
			aff.systems[loc.SolarSystemID] = 40
			if regID := app.systemRegionID(ctx, loc.SolarSystemID); regID > 0 {
				aff.regions[regID] = 20
			}
		}
	}

	for id, bonus := range pilotContact {
		aff.pilots[id] += bonus
	}
	for id, n := range pilotMail {
		aff.pilots[id] += min(n*10, 40)
	}
	for id, bonus := range corpContact {
		aff.corps[id] += bonus
	}
	for id, n := range corpMail {
		aff.corps[id] += min(n*10, 30)
	}
	for id, bonus := range allianceContact {
		aff.alliances[id] += bonus
	}
	for id, n := range allianceMail {
		aff.alliances[id] += min(n*10, 30)
	}
	return aff
}

func (app *Application) systemRegionID(ctx context.Context, systemID int64) int64 {
	if snap := app.searchSnapshot(); snap != nil {
		for _, s := range snap.systems {
			if s.id == systemID {
				return s.regionID
			}
		}
	}
	if row, err := app.queries.GetSDESystem(ctx, systemID); err == nil {
		return row.RegionID
	}
	return 0
}
