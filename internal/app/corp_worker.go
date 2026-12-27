package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	json "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/eveid"
	"evesynapse/internal/logging"
	"evesynapse/internal/reactionplan"
)

// ---------------------------------------------------------------------------
// Corporation worker pass: keeps every corp_* snapshot warm for one
// character, keyed by that character's corporation.
//
// Corporation endpoints are role-gated in-game: member tracking,
// assets and corp killmails need Director; orders need Accountant
// or Trader; wallets need Accountant or Junior Accountant;
// structures need Station Manager. A 403 is therefore an expected
// state, not a failure: it is recorded in snapshot_fetch_state
// (state "role_missing" plus the role label), the kind backs off
// for roleMissingBackoff instead of retrying every minute, what an
// earlier fetch stored is deleted (refuseCorpKind), and the pages
// render a plain "needs the role" state from the record. A refusal that names
// the login instead (a 401, or a 403 naming the scope) settles
// under the shared refusal policy (fetch_refusal.go). Other
// errors are recorded as "error" and the pass moves on; only
// CCP's error limit (420/429) stops it, like every other
// worker pass.
// ---------------------------------------------------------------------------

const (
	// corpMappingMaxAge bounds how long the cached character to
	// corporation mapping is trusted before the worker re-reads
	// the public character sheet (characters move corps; pages key
	// corp data by the mapping).
	corpMappingMaxAge = 24 * time.Hour
	// roleMissingBackoff is how long a recorded 403 keeps a kind
	// out of the fetch rotation when a character's roles snapshot is
	// not available. Roles change slowly, and every retry without the
	// role costs ESI error budget, so fallback retries wait a week.
	roleMissingBackoff = 7 * 24 * time.Hour
	// fetchErrorBackoff is how long a transient failure of a
	// name lookup waits before it is tried again.
	fetchErrorBackoff = 6 * time.Hour
	// corpOwnFetchMaxAge bounds how long a member's own successful
	// fetch of a corporation kind lets it copy a fellow member's
	// fresh answer instead of asking ESI: past it the member asks
	// ESI itself, which re-checks its in-game role. It is also the
	// longest a role revoked in-game can keep showing that
	// member's corporation data, so it stays at fifteen minutes.
	corpOwnFetchMaxAge = 15 * time.Minute
	// corpUncheckedKeep is how long a corporation list stays once
	// its character's access can no longer be checked: the login
	// expired, was revoked or gave up the permission.
	corpUncheckedKeep = 48 * time.Hour
	// maxCorpAssetNameItemsPerCycle caps the singleton-name POST
	// batches per character per cycle (ESI accepts 1,000 IDs per
	// call, so one cycle is at most one call).
	maxCorpAssetNameItemsPerCycle = 1000
)

// corpFetchOutcome is one corporation kind's result for a cycle.
type corpFetchOutcome int

const (
	corpFetchOK          corpFetchOutcome = iota
	corpFetchSkipped                      // fresh snapshot, or role-missing backoff active
	corpFetchRoleMissing                  // ESI answered 403
	corpFetchFailed                       // transient error, recorded; the pass continues
	corpFetchLimited                      // ESI error limit: the caller must stop
)

// refreshCorpSnapshots runs the corporation pass for one character
// and reports how many snapshots it stored.
func (app *Application) refreshCorpSnapshots(ctx context.Context, ch db.Character) int {
	corpID, ok := app.corpIDForCharacter(ctx, ch)
	if !ok {
		return 0
	}
	return app.refreshCorpSnapshotsFor(ctx, ch, corpID, true)
}

// refreshCorpSnapshotsFor is refreshCorpSnapshots against a known
// corporation. mayRetryMembers allows one stale-mapping retry (see
// the members case below).
func (app *Application) refreshCorpSnapshotsFor(ctx context.Context, ch db.Character, corpID int64, mayRetryMembers bool) int {
	refreshed := 0
	granted := scopeSet(ch.Scopes)
	walletsRefused := false
	rigRefresh := false
	// What the new lists say of each structure is stored however the pass
	// ends: ESI's limit can stop it right after they were read, and the
	// next pass finds them fresh and has nothing to do.
	defer func() {
		if rigRefresh && ctx.Err() == nil {
			app.storeCorpIndustryRigs(ctx, ch, corpID)
			app.storeCorpStructureFits(ctx, ch)
		}
	}()
	for _, kind := range corpSnapshotKinds() {
		if ctx.Err() != nil {
			return refreshed
		}
		if kindExcludedByGrants(granted, kind) {
			continue // the login never granted this kind's scope: not planned
		}
		// The division journals and transactions need the same
		// Accountant role as the wallet list: once the wallet list
		// is refused this pass, record the 14 division kinds as
		// refused too instead of spending a 403 on each.
		if walletsRefused && (strings.HasPrefix(kind, esi.SnapCorpJournalPrefix) || strings.HasPrefix(kind, esi.SnapCorpTxnsPrefix)) {
			app.refuseCorpKind(ctx, ch.CharacterID, kind)
			continue
		}
		outcome := app.fetchCorpKind(ctx, ch, corpID, kind)
		if kind == esi.SnapCorpWallets && outcome == corpFetchRoleMissing {
			walletsRefused = true
		}
		switch outcome {
		case corpFetchOK:
			refreshed++
			if kind == esi.SnapCorpStructures {
				// The structures payload names the structures:
				// seed the place cache so assets/orders elsewhere
				// in the corp can title them.
				app.seedStructurePlaceNames(ctx, ch)
				// And its Ansiblexes, for the whole alliance's map.
				app.storeCorpBridges(ctx, ch, corpID)
				rigRefresh = true
			}
			if kind == esi.SnapCorpAssets {
				rigRefresh = true
			}
		case corpFetchLimited:
			return refreshed
		case corpFetchRoleMissing:
			// The members list takes no role. A 403 there means
			// the recorded corporation is stale, not that a role
			// is missing: re-resolve the mapping once and, if the
			// corporation changed, restart against the new one.
			if kind == esi.SnapCorpMembers && mayRetryMembers {
				if newID, ok := app.refreshCorpMapping(ctx, ch); ok && newID != corpID {
					logging.Infof("worker: character %d moved from corporation %d to %d; restarting corporation pass", ch.CharacterID, corpID, newID)
					return refreshed + app.refreshCorpSnapshotsFor(ctx, ch, newID, false)
				}
			}
		}
	}

	// Singleton names for the assets we just (or earlier) stored.
	app.warmCorpAssetNames(ctx, ch, corpID)
	// The rows its assets page reads, from the same list.
	app.foldAssets(ctx, corpAssets(ch.UserID, corpID, "", ch.CharacterID), false)
	return refreshed
}

// corpKindRequiredRoles lists the in-game corporation roles that
// satisfy kind (Director satisfies every role-gated corp endpoint).
// Empty for kinds any corporation member can read.
func corpKindRequiredRoles(kind string) []string {
	switch kind {
	case esi.SnapCorpMemberTracking, esi.SnapCorpDivisions, esi.SnapCorpAssets, esi.SnapCorpKillmails:
		return []string{"Director"}
	case esi.SnapCorpOrders:
		return []string{"Director", "Accountant", "Trader"}
	case esi.SnapCorpStructures:
		return []string{"Director", "Station_Manager"}
	case esi.SnapCorpWallets:
		return []string{"Director", "Accountant", "Junior_Accountant"}
	}
	if _, ok := divisionOfKind(kind); ok {
		return []string{"Director", "Accountant", "Junior_Accountant"}
	}
	return nil
}

// corpKindRolePermitted checks whether ch can hold the in-game role
// required for kind before asking ESI: NPC corporations never grant
// player roles, and a stored SnapCorpRoles snapshot tells us directly
// whether the character holds any required role. known is false when
// no roles snapshot is stored yet (callers then fall back to ESI).
func (app *Application) corpKindRolePermitted(ctx context.Context, characterID, corpID int64, kind string) (permitted, known bool) {
	req := corpKindRequiredRoles(kind)
	if len(req) == 0 {
		return true, true
	}
	if eveid.Of(corpID) == eveid.NPCCorporation {
		return false, true
	}
	var roles esi.CharacterRoles
	if !app.LoadSnapshot(ctx, characterID, esi.SnapCorpRoles, &roles) {
		return true, false
	}
	for _, held := range roles.Roles {
		if slices.Contains(req, held) {
			return true, true
		}
	}
	return false, true
}

// fetchCorpKind refreshes one corporation snapshot kind when it is
// due, recording the outcome. A fresh snapshot or a recorded
// refusal still in its window skips the ESI call entirely.
func (app *Application) fetchCorpKind(ctx context.Context, ch db.Character, corpID int64, kind string) corpFetchOutcome {
	snap, serr := app.queries.GetSnapshot(ctx, db.GetSnapshotParams{CharacterID: ch.CharacterID, Kind: kind})
	switch {
	case serr == nil && esi.SnapshotFresh(snap):
		return corpFetchSkipped
	case serr != nil && !errors.Is(serr, pgx.ErrNoRows):
		logging.Errorf("worker: read %s snapshot for character %d: %v", kind, ch.CharacterID, serr)
	}

	permitted, rolesKnown := app.corpKindRolePermitted(ctx, ch.CharacterID, corpID, kind)
	if !permitted {
		app.refuseCorpKind(ctx, ch.CharacterID, kind)
		return corpFetchRoleMissing
	}

	// A recorded refusal backs this kind off instead of retrying
	// every minute; the pages keep showing the refusal state from
	// the record in the meantime (fetch_refusal.go). When the stored
	// roles snapshot confirms the character now holds the role, clear
	// a prior role_missing backoff immediately.
	if app.refusalSettled(ctx, ch.CharacterID, kind) {
		if !rolesKnown || len(corpKindRequiredRoles(kind)) == 0 {
			return corpFetchSkipped
		}
		if st, err := app.queries.GetSnapshotFetchState(ctx, db.GetSnapshotFetchStateParams{CharacterID: ch.CharacterID, Kind: kind}); err != nil || st.State != fetchStateRoleMissing {
			return corpFetchSkipped
		}
	}

	// Another member of the corporation may already hold this
	// window's answer: copy it rather than ask ESI again.
	if app.copySiblingCorpSnapshot(ctx, ch, corpID, kind) {
		return corpFetchOK
	}

	if err := app.esi.FetchAndStoreCorpSnapshot(ctx, ch, corpID, kind); err != nil {
		switch {
		case errors.Is(err, esi.ErrErrorLimit):
			logging.Warnf("worker: ESI error limit hit refreshing %s for character %d; backing off until next cycle", kind, ch.CharacterID)
			return corpFetchLimited
		case scopeNamedRefusal(err):
			// A 401 (or a 403 naming the scope) is the login's
			// grant, not an in-game role: it settles under the
			// shared refusal policy.
			app.recordFetchRefusal(ctx, ch.CharacterID, kind, err)
			return corpFetchFailed
		case esi.IsForbidden(err):
			role := corpKindRole(kind)
			if role == "" {
				role = "corporation membership"
			}
			app.refuseCorpKind(ctx, ch.CharacterID, kind)
			logging.Infof("worker: %s for character %d refused by ESI (403); recorded as needing the %s role in-game", kind, ch.CharacterID, role)
			return corpFetchRoleMissing
		default:
			logging.Errorf("worker: refresh %s for corporation %d (character %d): %v", kind, corpID, ch.CharacterID, err)
			app.recordCorpFetchState(ctx, ch.CharacterID, kind, fetchStateError, err.Error())
			return corpFetchFailed
		}
	}
	app.recordCorpFetchState(ctx, ch.CharacterID, kind, module.FetchStateOK, "")
	return corpFetchOK
}

// copySiblingCorpSnapshot stores, as ch's own, a corporation dataset
// another member of ch's corporation fetched inside its current ESI
// cache window: every member's corporation endpoints answer the same
// corp-level data, so asking once per window is enough. Access stays
// per member, and ESI keeps deciding it: ch may copy only while its
// own last ESI fetch of the kind succeeded within corpOwnFetchMaxAge,
// so a member who lost the role in-game, or left the corporation,
// hits ESI's 403 on its next own fetch within that bound and stops
// seeing the data. The public corporation sheet (SnapCorpInfo)
// carries no access to prove and copies freely. Reports whether it
// copied.
func (app *Application) copySiblingCorpSnapshot(ctx context.Context, ch db.Character, corpID int64, kind string) bool {
	// The corporation's public sheet is readable by anyone, so no
	// access needs proving to copy it. Every other kind is read by
	// role or by membership, which leaving the corporation revokes.
	if kind != esi.SnapCorpInfo {
		state, err := app.queries.GetSnapshotFetchState(ctx, db.GetSnapshotFetchStateParams{CharacterID: ch.CharacterID, Kind: kind})
		if err != nil || state.State != module.FetchStateOK || time.Since(state.AttemptedAt) >= corpOwnFetchMaxAge {
			return false
		}
	}
	now := time.Now().UTC()
	sib, err := app.queries.GetFreshSiblingCorpSnapshot(ctx, db.GetFreshSiblingCorpSnapshotParams{
		CorporationID: corpID, Kind: kind, CharacterID: ch.CharacterID, Now: now,
	})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("worker: read sibling %s snapshot for corporation %d: %v", kind, corpID, err)
		}
		return false
	}
	if err := app.queries.UpsertSnapshot(ctx, db.UpsertSnapshotParams{
		CharacterID: ch.CharacterID, Kind: kind, Payload: sib.Payload,
		FetchedAt: sib.FetchedAt, CachedUntil: sib.CachedUntil, Etag: sib.Etag,
	}); err != nil {
		logging.Errorf("worker: copy %s snapshot to character %d: %v", kind, ch.CharacterID, err)
		return false
	}
	app.esi.NoteCharacterChanged(ch.CharacterID)
	return true
}

// refuseCorpKind records that a character may not read a corporation
// kind and deletes what it stored while it could, so nothing that reads
// the stored lists (these pages, the home page, the map) goes on showing
// them to someone who lost the role.
func (app *Application) refuseCorpKind(ctx context.Context, characterID int64, kind string) {
	app.recordCorpFetchState(ctx, characterID, kind, fetchStateRoleMissing, corpKindRole(kind))
	app.deleteSnapshots(ctx, characterID, []string{kind})
}

// deleteSnapshots deletes what a character stored under kinds.
func (app *Application) deleteSnapshots(ctx context.Context, characterID int64, kinds []string) {
	gone, err := app.queries.DeleteSnapshots(ctx, db.DeleteSnapshotsParams{CharacterID: characterID, Kinds: kinds})
	if err != nil {
		logging.Errorf("worker: delete stored corporation data of character %d: %v", characterID, err)
		return
	}
	if gone > 0 {
		app.esi.NoteCharacterChanged(characterID)
	}
}

// storeCorpMapping records which corporation a character is in. One that
// moved leaves behind what it stored about the corporation it left, and
// the refusals recorded there, so the next pass reads the new one afresh.
func (app *Application) storeCorpMapping(ctx context.Context, characterID, corpID int64) {
	known, err := app.queries.GetCharacterCorporation(ctx, characterID)
	moved := err == nil && known.CorporationID != corpID
	if err := app.queries.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
		CharacterID: characterID, CorporationID: corpID, UpdatedAt: time.Now().UTC(),
	}); err != nil {
		logging.Errorf("worker: store corporation mapping for character %d: %v", characterID, err)
		return
	}
	if !moved {
		return
	}
	kinds := append(corpSnapshotKinds(), corpAssetNamesKind)
	app.deleteSnapshots(ctx, characterID, kinds)
	if err := app.queries.DeleteCorpStructureFits(ctx, characterID); err != nil {
		logging.Errorf("worker: forget the old corporation's structure fits of character %d: %v", characterID, err)
	}
	if err := app.queries.DeleteSnapshotFetchStates(ctx, db.DeleteSnapshotFetchStatesParams{CharacterID: characterID, Kinds: kinds}); err != nil {
		logging.Errorf("worker: forget the old corporation's fetch states of character %d: %v", characterID, err)
	}
}

// dropUncheckedCorpLists deletes, at most once an hour, the corporation
// lists no login could check for corpUncheckedKeep: its owner may have lost
// the role or left since. The pages then say why (CorpSection). The public
// corporation sheet needs no access and stays. The asset rows folded from
// lists that are gone, a pilot's or a corporation's, go with them.
func (app *Application) dropUncheckedCorpLists(ctx context.Context, now time.Time) {
	last := corpListsCheckedAt.Load()
	if now.Unix()-last < int64(time.Hour/time.Second) || !corpListsCheckedAt.CompareAndSwap(last, now.Unix()) {
		return
	}
	kinds := slices.DeleteFunc(corpSnapshotKinds(), func(kind string) bool { return kind == esi.SnapCorpInfo })
	gone, err := app.queries.DeleteUncheckedCorpSnapshots(ctx, db.DeleteUncheckedCorpSnapshotsParams{
		Kinds: kinds, Before: now.Add(-corpUncheckedKeep), DemoUser: app.demoUserID(ctx),
	})
	if err != nil {
		logging.Errorf("worker: drop unchecked corporation lists: %v", err)
	} else if gone > 0 {
		logging.Infof("worker: dropped %d corporation list(s) no login could check for %s", gone, corpUncheckedKeep)
	}
	if _, err := app.queries.DeleteUnownedAssetValues(ctx, esi.SnapCorpAssets); err != nil {
		logging.Errorf("worker: drop asset rows without a list: %v", err)
	}
}

// corpListsCheckedAt is when dropUncheckedCorpLists last ran (unix seconds).
var corpListsCheckedAt atomic.Int64

// recordCorpFetchState upserts one fetch-outcome row (best-effort:
// a logging failure must not break the pass).
func (app *Application) recordCorpFetchState(ctx context.Context, characterID int64, kind, state, detail string) {
	if err := app.queries.UpsertSnapshotFetchState(ctx, db.UpsertSnapshotFetchStateParams{
		CharacterID: characterID,
		Kind:        kind,
		State:       state,
		Detail:      detail,
		AttemptedAt: time.Now().UTC(),
	}); err != nil {
		logging.Errorf("worker: record fetch state %s/%s for character %d: %v", kind, state, characterID, err)
	}
}

// corpIDForCharacter resolves the character's corporation from the
// local mapping, refreshing it from the public character sheet
// when missing or older than corpMappingMaxAge. The stored value
// survives a failed refresh (a transient error shouldn't blank the
// corporation pages).
func (app *Application) corpIDForCharacter(ctx context.Context, ch db.Character) (int64, bool) {
	row, err := app.queries.GetCharacterCorporation(ctx, ch.CharacterID)
	if err == nil {
		if time.Since(row.UpdatedAt) < corpMappingMaxAge {
			return row.CorporationID, true
		}
		if newID, ok := app.corpMappingFromProfile(ctx, ch, row); ok {
			return newID, true
		}
		if newID, ok := app.refreshCorpMapping(ctx, ch); ok {
			return newID, true
		}
		return row.CorporationID, true
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		logging.Errorf("worker: read corporation mapping for character %d: %v", ch.CharacterID, err)
	}
	return app.refreshCorpMapping(ctx, ch)
}

// corpMappingFromProfile renews the mapping from the character's
// stored profile snapshot while it is inside its ESI cache window:
// the core pass already fetched the same /characters/{id}/ sheet,
// so the mapping needs no call of its own. A sheet read before the
// mapping was does not move the character back to the corporation it
// left.
func (app *Application) corpMappingFromProfile(ctx context.Context, ch db.Character, known db.CharacterCorporation) (int64, bool) {
	snap, err := app.queries.GetSnapshot(ctx, db.GetSnapshotParams{CharacterID: ch.CharacterID, Kind: esi.SnapProfile})
	if err != nil || !esi.SnapshotFresh(snap) {
		return 0, false
	}
	var profile esi.Character
	if json.Unmarshal([]byte(snap.Payload), &profile) != nil || profile.CorporationID <= 0 {
		return 0, false
	}
	if profile.CorporationID != known.CorporationID && snap.FetchedAt.Before(known.UpdatedAt) {
		return 0, false
	}
	app.storeCorpMapping(ctx, ch.CharacterID, profile.CorporationID)
	return profile.CorporationID, true
}

// refreshCorpMapping re-reads the character's corporation from the
// public character sheet (no token needed) and stores it. It
// reports the corporation ID and whether it is trustworthy.
func (app *Application) refreshCorpMapping(ctx context.Context, ch db.Character) (int64, bool) {
	var pub esi.Character
	if err := app.esi.Get(ctx, "", fmt.Sprintf("/characters/%d/", ch.CharacterID), &pub); err != nil {
		if !errors.Is(err, esi.ErrErrorLimit) && ctx.Err() == nil {
			logging.Errorf("worker: resolve corporation for character %d: %v", ch.CharacterID, err)
		}
		return 0, false
	}
	if pub.CorporationID <= 0 {
		return 0, false
	}
	app.storeCorpMapping(ctx, ch.CharacterID, pub.CorporationID)
	return pub.CorporationID, true
}

// seedStructurePlaceNames stores the corp's structure names from
// the structures snapshot into the ESI client's place cache, so
// location titles elsewhere (orders, tracking) can use them. The
// snapshot's facts also land in the durable structure_context
// store (and its names in structure_names) behind the structure
// page.
func (app *Application) seedStructurePlaceNames(ctx context.Context, ch db.Character) {
	var structures esi.CorpStructures
	if !app.LoadSnapshot(ctx, ch.CharacterID, esi.SnapCorpStructures, &structures) {
		return
	}
	app.persistStructureContexts(ctx, structures)
	for _, s := range structures {
		if s.Name != "" {
			app.esi.StorePlaceName(s.StructureID, s.Name)
		}
	}
}

// warmCorpAssetNames resolves player-given names for the corp's
// singleton asset items (fitted ships, renamed containers) via
// POST /corporations/{id}/assets/names/, at most
// maxCorpAssetNameItemsPerCycle unresolved items per cycle. The
// names POST needs the same Director role as the assets list;
// outcomes are recorded under the corp_asset_names pseudo-kind so
// a refusal, or a 404 batch rejection, backs off instead of
// retrying every minute. CCP reports "None" for unnamed items,
// those are skipped (and retried next time the item still lacks
// a name, which costs nothing while the cycle cap holds).
func (app *Application) warmCorpAssetNames(ctx context.Context, ch db.Character, corpID int64) {
	var items []esi.Asset
	if !app.LoadSnapshot(ctx, ch.CharacterID, esi.SnapCorpAssets, &items) {
		return // no assets snapshot yet; nothing to name
	}

	if kindExcludedByGrants(scopeSet(ch.Scopes), esi.SnapCorpAssets) {
		return // the login never granted the corp assets scope: not planned
	}
	if permitted, _ := app.corpKindRolePermitted(ctx, ch.CharacterID, corpID, esi.SnapCorpAssets); !permitted {
		app.recordCorpFetchState(ctx, ch.CharacterID, corpAssetNamesKind, fetchStateRoleMissing, corpKindRole(esi.SnapCorpAssets))
		return
	}
	// Respect a recent refusal or failure on the names endpoint
	// itself. A 403 means the Director role is missing; a 404
	// (ESI rejects the whole batch when even one submitted item
	// no longer resolves, e.g. a snapshot outlived its assets)
	// won't heal by retrying every minute either. Either way the
	// next attempt waits out the usual backoff, which also keeps
	// the failure log to one line per backoff window. A recorded
	// refusal (401, or a 403 naming the scope) settles under the
	// shared policy's longer window (fetch_refusal.go).
	if app.refusalSettled(ctx, ch.CharacterID, corpAssetNamesKind) {
		return
	}
	if state, err := app.queries.GetSnapshotFetchState(ctx, db.GetSnapshotFetchStateParams{CharacterID: ch.CharacterID, Kind: corpAssetNamesKind}); err == nil {
		age := time.Since(state.AttemptedAt)
		if (state.State == fetchStateRoleMissing && age < roleMissingBackoff) || (state.State == fetchStateError && age < fetchErrorBackoff) {
			return
		}
	}

	// Only items ESI can name are asked about: assembled ships and
	// singletons with something inside them (nameableAssets, the
	// character pass's rule). Anything else 404s and splits the
	// batch. Items already named, or settled unnamed, are skipped in
	// one read.
	nameable := slices.Compact(app.nameableAssets(ctx, items))
	named := make(map[int64]bool, len(nameable))
	if len(nameable) > 0 {
		rows, err := app.queries.ListItemNamesByIDs(ctx, nameable)
		if err != nil {
			logging.Errorf("worker: read corp item names for corporation %d: %v", corpID, err)
			return
		}
		for _, r := range rows {
			named[r.ItemID] = true
		}
	}
	var missing []int64
	for _, id := range nameable {
		if !named[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return
	}
	slices.Sort(missing)
	if len(missing) > maxCorpAssetNameItemsPerCycle {
		missing = missing[:maxCorpAssetNameItemsPerCycle]
	}

	splits := corpAssetNameSplitCalls
	names, resolvedIDs, invalid, err := app.fetchCorpAssetNamesIsolating(ctx, ch, corpID, missing, &splits)
	// Persist every resolved batch (named and unnamed alike) plus any
	// isolated invalid item before handling a trailing split error, so
	// successful halves are never re-queried on the next pass.
	answered := make(map[int64]string, len(names))
	for _, n := range names {
		name := n.Name
		if name == "None" {
			name = "" // CCP's placeholder for an unnamed item
		}
		answered[n.ItemID] = name
	}
	stored := 0
	for _, id := range resolvedIDs {
		name := answered[id] // absent or "None" settles as unnamed
		if serr := app.queries.UpsertItemName(ctx, db.UpsertItemNameParams{ItemID: id, Name: name}); serr != nil {
			logging.Errorf("worker: store item name %d: %v", id, serr)
			continue
		}
		if name != "" {
			stored++
		}
	}
	for _, id := range invalid {
		if serr := app.queries.UpsertItemName(ctx, db.UpsertItemNameParams{ItemID: id, Name: ""}); serr != nil {
			logging.Errorf("worker: settle invalid item %d: %v", id, serr)
		}
	}
	if len(invalid) > 0 {
		logging.Infof("worker: corp asset names for corporation %d: %d item(s) ESI no longer resolves, settled as unnamed", corpID, len(invalid))
	}
	if stored > 0 {
		logging.Infof("worker: stored %d corp asset name(s) for corporation %d", stored, corpID)
	}
	if err != nil {
		switch {
		case scopeNamedRefusal(err):
			app.recordFetchRefusal(ctx, ch.CharacterID, corpAssetNamesKind, err)
		case esi.IsForbidden(err):
			app.recordCorpFetchState(ctx, ch.CharacterID, corpAssetNamesKind, fetchStateRoleMissing, corpKindRole(esi.SnapCorpAssets))
			logging.Infof("worker: corp asset names for corporation %d refused by ESI (403); needs the %s role in-game", corpID, corpKindRole(esi.SnapCorpAssets))
		case errors.Is(err, esi.ErrErrorLimit):
			logging.Warnf("worker: ESI error limit hit warming corp asset names for corporation %d", corpID)
		default:
			logging.Errorf("worker: corp asset names for corporation %d: %v", corpID, err)
			app.recordCorpFetchState(ctx, ch.CharacterID, corpAssetNamesKind, fetchStateError, err.Error())
		}
		return
	}
	app.recordCorpFetchState(ctx, ch.CharacterID, corpAssetNamesKind, module.FetchStateOK, "")
}

// storeCorpIndustryRigs records the reaction or manufacturing rig
// tiers fitted to each corporation refinery and engineering complex
// when corp assets sync, so Industry planners and Profit read a small
// indexed table instead of scanning corp assets at render.
func (app *Application) storeCorpIndustryRigs(ctx context.Context, ch db.Character, corpID int64) {
	var items []esi.Asset
	if !app.LoadSnapshot(ctx, ch.CharacterID, esi.SnapCorpAssets, &items) {
		return
	}
	byStruct := map[int64]industryRigs{}
	var structs esi.CorpStructures
	if app.LoadSnapshot(ctx, ch.CharacterID, esi.SnapCorpStructures, &structs) {
		for _, s := range structs {
			if industryfac.IsRefinery(s.TypeID) || industryfac.IsComplex(s.TypeID) {
				byStruct[s.StructureID] = noIndustryRigs
			}
		}
	}
	var rigs []int64
	for _, a := range items {
		if strings.HasPrefix(a.LocationFlag, "RigSlot") && !slices.Contains(rigs, a.TypeID) {
			rigs = append(rigs, a.TypeID)
		}
	}
	tiers := app.industryRigTiers(ctx, rigs)
	for _, a := range items {
		if !strings.HasPrefix(a.LocationFlag, "RigSlot") {
			continue
		}
		if rig, ok := tiers[a.TypeID]; ok {
			fitted, listed := byStruct[a.LocationID]
			if !listed {
				fitted = noIndustryRigs
			}
			byStruct[a.LocationID] = fitted.with(rig)
		}
	}
	for sid, p := range byStruct {
		_ = app.queries.UpsertCorpStructureRig(ctx, db.UpsertCorpStructureRigParams{
			StructureID: sid,
			CorpID:      corpID,
			MeRig:       string(p.ME),
			TeRig:       string(p.TE),
			RigsKnown:   true,
		})
	}
}

// industryRigs is what a structure's rigs do for industry jobs.
type industryRigs struct{ ME, TE reactionplan.RigTier }

var noIndustryRigs = industryRigs{reactionplan.RigNone, reactionplan.RigNone}

// with adds a rig: the better of each tier counts. The tiers sort by
// name, none before t1 before t2.
func (r industryRigs) with(rig industryRigs) industryRigs {
	return industryRigs{max(r.ME, rig.ME), max(r.TE, rig.TE)}
}

// industryRigTiers reads which of some rigs help reactions or
// manufacturing, and how much. A rig that does neither is left out.
func (app *Application) industryRigTiers(ctx context.Context, rigs []int64) map[int64]industryRigs {
	tiers := map[int64]industryRigs{}
	var others []int64
	for _, id := range rigs {
		if rig := reactorRigTier(id); rig != noIndustryRigs {
			tiers[id] = rig
		} else {
			others = append(others, id)
		}
	}
	if len(others) == 0 {
		return tiers
	}
	groups, err := app.queries.ListSDETypeGroupsByIDs(ctx, others)
	if err != nil {
		logging.Errorf("industry rigs: groups: %v", err)
		return tiers
	}
	makes := map[int64]bool{}
	for _, row := range groups {
		makes[row.TypeID] = isManufacturingRigGroup(row.GroupID)
	}
	attrs, err := app.queries.ListSDETypeAttributesByIDs(ctx, others)
	if err != nil {
		logging.Errorf("industry rigs: attributes: %v", err)
		return tiers
	}
	// tier reads a bonus: t2 from the full one, t1 from anything less.
	tier := func(value, full float64) reactionplan.RigTier {
		switch {
		case value <= full:
			return reactionplan.RigT2
		case value < 0:
			return reactionplan.RigT1
		}
		return reactionplan.RigNone
	}
	for _, row := range attrs {
		rig := noIndustryRigs
		switch row.AttributeID {
		case 2594: // Standup manufacturing ME rig bonus
			rig.ME = tier(row.Value, -2.4)
		case 2593: // Standup manufacturing TE rig bonus
			rig.TE = tier(row.Value, -24)
		}
		if rig == noIndustryRigs || !makes[row.TypeID] {
			continue
		}
		if known, ok := tiers[row.TypeID]; ok {
			rig = rig.with(known)
		}
		tiers[row.TypeID] = rig
	}
	return tiers
}

// storeCorpStructureFits stores what each of the corporation's
// structures has fitted when its structures or assets sync, so opening
// one in the fitting tool reads one row instead of the whole asset list.
// The rows belong to the character whose lists they came from: only
// their account opens them, and only while that character still holds the
// lists (GetCorpStructureFit).
func (app *Application) storeCorpStructureFits(ctx context.Context, ch db.Character) {
	var structures esi.CorpStructures
	if !app.LoadSnapshot(ctx, ch.CharacterID, esi.SnapCorpStructures, &structures) {
		return
	}
	var items []esi.Asset
	readsAssets := app.LoadSnapshot(ctx, ch.CharacterID, esi.SnapCorpAssets, &items)
	fitted := map[int64][]esi.FittingItem{}
	for _, it := range items {
		if structureFitFlag(it.LocationFlag) {
			fitted[it.LocationID] = append(fitted[it.LocationID], esi.FittingItem{TypeID: it.TypeID, Quantity: it.Quantity, Flag: it.LocationFlag})
		}
	}
	p := db.ReplaceCorpStructureFitsParams{CharacterID: ch.CharacterID,
		StructureIds: []int64{}, TypeIds: []int64{}, SystemIds: []int64{}, Names: []string{}, Items: []string{}}
	for _, st := range structures {
		if slices.Contains(p.StructureIds, st.StructureID) {
			continue // listed twice across pages
		}
		held := ""
		if readsAssets {
			modules := fitted[st.StructureID]
			slices.SortStableFunc(modules, func(a, b esi.FittingItem) int {
				return cmp.Or(strings.Compare(a.Flag, b.Flag), cmp.Compare(a.TypeID, b.TypeID))
			})
			raw, err := json.Marshal(append([]esi.FittingItem{}, modules...))
			if err != nil {
				logging.Errorf("worker: fit of structure %d: %v", st.StructureID, err)
				continue
			}
			held = string(raw)
		}
		p.StructureIds = append(p.StructureIds, st.StructureID)
		p.TypeIds = append(p.TypeIds, st.TypeID)
		p.SystemIds = append(p.SystemIds, st.SystemID)
		p.Names = append(p.Names, st.Name)
		p.Items = append(p.Items, held)
	}
	if err := app.queries.ReplaceCorpStructureFits(ctx, p); err != nil {
		logging.Errorf("worker: structure fits of character %d: %v", ch.CharacterID, err)
	}
}

// structureFitFlag reports whether an asset with this flag is part of a
// structure's fit: a module, a rig, a service, a fighter or ammunition.
// Its fuel and what members keep in it are not.
func structureFitFlag(flag string) bool {
	switch flag {
	case "Cargo", "FighterBay":
		return true
	}
	for _, slot := range []string{"HiSlot", "MedSlot", "LoSlot", "RigSlot", "ServiceSlot", "FighterTube"} {
		if strings.HasPrefix(flag, slot) {
			return true
		}
	}
	return false
}

// isManufacturingRigGroup reports whether an SDE group holds Standup
// manufacturing rigs (M-Set 1816..1841, L-Set 1850..1862, XL-Set
// 1867..1869), excluding research, copy and invention rigs.
func isManufacturingRigGroup(g int64) bool {
	return (g >= 1816 && g <= 1841) || (g >= 1850 && g <= 1862) || (g >= 1867 && g <= 1869)
}

// reactorRigTier is what a Standup Reactor rig does for reactions. The
// L-Set rigs of a Tatara apply to both material and time.
func reactorRigTier(typeID int64) industryRigs {
	const none, t1, t2 = reactionplan.RigNone, reactionplan.RigT1, reactionplan.RigT2
	switch typeID {
	case 46496: // Standup L-Set Reactor Efficiency I
		return industryRigs{t1, t1}
	case 46497: // Standup L-Set Reactor Efficiency II
		return industryRigs{t2, t2}
	case 46486, 46490, 46494: // Standup M-Set Composite/Hybrid/Biochemical ME I
		return industryRigs{t1, none}
	case 46487, 46491, 46495: // Standup M-Set Composite/Hybrid/Biochemical ME II
		return industryRigs{t2, none}
	case 46484, 46488, 46492: // Standup M-Set Composite/Hybrid/Biochemical TE I
		return industryRigs{none, t1}
	case 46485, 46489, 46493: // Standup M-Set Composite/Hybrid/Biochemical TE II
		return industryRigs{none, t2}
	}
	return noIndustryRigs
}

// corpAssetNameSplitCalls bounds the extra names calls one pass may
// spend finding the items that fail a batch: about two per halving,
// so one bad item in a full batch of 1,000 is found well inside it.
const corpAssetNameSplitCalls = 24

// fetchCorpAssetNamesIsolating asks for the names of ids. ESI
// rejects the whole batch with a 404 when even one item no longer
// resolves, so a rejected batch is split in halves and each asked
// again, down to the items that fail alone, which come back in
// invalid. The splitting spends from *splits; once that is gone the
// rejection is returned as it came.
func (app *Application) fetchCorpAssetNamesIsolating(ctx context.Context, ch db.Character, corpID int64, ids []int64, splits *int) (names []esi.AssetName, resolvedIDs []int64, invalid []int64, err error) {
	names, err = app.esi.FetchCorpAssetNames(ctx, ch, corpID, ids)
	if err == nil {
		return names, ids, nil, nil
	}
	if code, ok := esi.StatusCode(err); !ok || code != http.StatusNotFound {
		return nil, nil, nil, err
	}
	if len(ids) == 1 {
		return nil, nil, ids, nil
	}
	if *splits < 2 {
		return nil, nil, nil, err
	}
	*splits -= 2
	mid := len(ids) / 2
	for _, half := range [][]int64{ids[:mid], ids[mid:]} {
		n, okIDs, bad, herr := app.fetchCorpAssetNamesIsolating(ctx, ch, corpID, half, splits)
		names = append(names, n...)
		resolvedIDs = append(resolvedIDs, okIDs...)
		invalid = append(invalid, bad...)
		if herr != nil {
			return names, resolvedIDs, invalid, herr
		}
	}
	return names, resolvedIDs, invalid, nil
}

// warmCorpKillmailDetails warms killmail detail payloads for the
// corporation's recent list into the shared killmail_details
// store, same bound and contract as the character pass.
func (app *Application) warmCorpKillmailDetails(ctx context.Context, ch db.Character) (fetched int, limited bool) {
	return app.warmKillmailDetailsFor(ctx, ch, esi.SnapCorpKillmails)
}
