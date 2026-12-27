package app

import (
	"context"
	"fmt"
	"net/http"
	"strconv"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

// ---------------------------------------------------------------------------
// Corporation cluster: shared scaffolding for the corporation
// subpages and the worker's corporation pass.
//
// Corporation payloads ride the per-character snapshot table under
// corp_* kinds: each linked character's worker pass fetches its own
// corporation's data with its own token, so pages follow the
// selected character's corporation exactly like the per-character
// pages do, and character/corporation ID collisions in EVE's
// numeric space can never cross-contaminate (everything is keyed
// by the viewing character).
//
// Role-gated endpoints (member tracking, wallets, orders, assets,
// structures, corp killmails) answer 403 when the character lacks
// the in-game role. The worker records that in snapshot_fetch_state
// instead of retrying every cycle, and the pages
// render a plain "needs the role" state from it. Handlers read
// snapshots and local tables only, never ESI.
// ---------------------------------------------------------------------------

// Fetch-state values stored in snapshot_fetch_state.state.
const (
	fetchStateRoleMissing = "role_missing"
	fetchStateError       = "error"
	// fetchStateDead marks a definitive market failure (the
	// request itself is wrong -- a bad type id, or a type with
	// no such data in that region): marketFetchDue gates it
	// like a success, since retrying sooner fails the same way.
	fetchStateDead = "dead"
)

// corpAssetNamesKind is the worker pseudo-kind under which the
// corp-assets name-warming pass records its attempts in
// snapshot_fetch_state (it throttles the names POST; no snapshot
// is ever stored under it).
const corpAssetNamesKind = "corp_asset_names"

// corpSnapshotKinds lists every corporation snapshot kind the
// worker maintains per character, in fetch order: identity and
// membership first (the member-tracking 403 retry logic keys off
// the members fetch), then the role-gated datasets.
func corpSnapshotKinds() []string {
	kinds := []string{
		esi.SnapCorpInfo,
		esi.SnapCorpMembers,
		esi.SnapCorpMemberTracking,
		esi.SnapCorpWallets,
	}
	for d := int64(1); d <= module.WalletDivisionCount; d++ {
		kinds = append(kinds, esi.CorpJournalKind(d))
	}
	for d := int64(1); d <= module.WalletDivisionCount; d++ {
		kinds = append(kinds, esi.CorpTxnsKind(d))
	}
	return append(kinds,
		esi.SnapCorpOrders,
		esi.SnapCorpDivisions,
		esi.SnapCorpAssets,
		esi.SnapCorpStructures,
		esi.SnapCorpKillmails,
		esi.SnapCorpContracts,
	)
}

// corpKindRole returns the human label of the in-game role an ESI
// 403 on kind means the viewing character lacks (from each
// endpoint's x-required-roles in CCP's OpenAPI document). "" for
// kinds any corp member can read.
func corpKindRole(kind string) string {
	switch kind {
	case esi.SnapCorpMemberTracking, esi.SnapCorpDivisions, esi.SnapCorpAssets, esi.SnapCorpKillmails:
		return "Director"
	case esi.SnapCorpOrders:
		return "Accountant or Trader"
	case esi.SnapCorpStructures:
		return "Station Manager"
	case esi.SnapCorpWallets:
		return "Accountant or Junior Accountant"
	}
	if _, ok := divisionOfKind(kind); ok {
		return "Accountant or Junior Accountant"
	}
	return ""
}

// divisionOfKind extracts the wallet division from a per-division
// snapshot kind (corp_journal_3 / corp_txns_5).
func divisionOfKind(kind string) (int64, bool) {
	for _, prefix := range []string{esi.SnapCorpJournalPrefix, esi.SnapCorpTxnsPrefix} {
		if len(kind) > len(prefix) && kind[:len(prefix)] == prefix {
			var d int64
			if _, err := fmt.Sscanf(kind[len(prefix):], "%d", &d); err == nil && d >= 1 && d <= module.WalletDivisionCount {
				return d, true
			}
		}
	}
	return 0, false
}

// ---------------------------------------------------------------------------
// Handler-side loaders: snapshot rows and fetch state, DB only.
// ---------------------------------------------------------------------------

// corpKindState returns the recorded fetch outcome for
// (character, kind): state ("ok"/"role_missing"/"error") plus its
// detail (role label or error text). found=false when the worker
// has never attempted the kind.
func (app *Application) corpKindState(ctx context.Context, characterID int64, kind string) (state, detail string, found bool) {
	row, err := app.queries.GetSnapshotFetchState(ctx, db.GetSnapshotFetchStateParams{CharacterID: characterID, Kind: kind})
	if err != nil {
		return "", "", false
	}
	return row.State, row.Detail, true
}

// CorpSection resolves the display state for one snapshot kind:
// a recorded role refusal wins, whatever is still stored; then a
// decoded snapshot; otherwise the section is warming. A character
// whose login lapsed is not warming, and neither is one that did not
// grant the scope behind the kind or any of the module that reads it:
// nobody feeds this section, and the state carries the sign-in link
// that would change that.
func (app *Application) CorpSection(ctx context.Context, characterID int64, kind string, out any) module.CorpSectionState {
	state, detail, found := app.corpKindState(ctx, characterID, kind)
	refused := found && state == fetchStateRoleMissing
	if !refused {
		if at, ok := app.loadSnapshotAt(ctx, characterID, kind, out); ok {
			return module.CorpSectionState{Loaded: true, FetchedAt: at}
		}
	}
	ch, err := app.queries.GetCharacter(ctx, characterID)
	if err == nil && !module.CharacterSyncs(ch) {
		why, signIn := lapsedLogin(ch)
		return module.CorpSectionState{Lapsed: why, SignInURL: signIn}
	}
	if refused {
		return module.CorpSectionState{Forbidden: true, RoleMissing: detail}
	}
	if m, ok := snapshotModule(kind); ok && err == nil {
		if granted := scopeSet(ch.Scopes); kindLockedOut(granted, kind) || kindExcludedByGrants(granted, kind) {
			return module.CorpSectionState{Warming: true, NoFeeder: true, AddScopesURL: relinkURL(m.ID, characterID)}
		}
	}
	return module.CorpSectionState{Warming: true}
}

// lapsedLogin says why a character that no longer syncs does not, and
// where to sign it in again when that is what it takes.
func lapsedLogin(ch db.Character) (why, signIn string) {
	signIn = "/auth/eve?character=" + strconv.FormatInt(ch.CharacterID, 10)
	switch ch.LinkState {
	case linkStateOwnerChanged:
		return ch.Name + " moved to another EVE account", signIn
	case linkStateNotAllowed:
		return "No character on this account belongs to a corporation or alliance this site allows", ""
	}
	return ch.Name + "'s EVE sign-in has expired or was revoked", signIn
}

// ---------------------------------------------------------------------------
// Page scaffolding: the selected character, its corporation, and
// the display identity of that corporation.
// ---------------------------------------------------------------------------

// PickCorpPage resolves the corporation subpage context: the
// corporation of the character in use (pickCharacter), which of the
// account's characters in it the page reads kind through, a chooser of
// the account's corporations, and the corporation's display identity from
// its stored public payload. ok=false means the session has no user or
// no characters yet.
func (app *Application) PickCorpPage(ctx context.Context, r *http.Request, kind string) (module.CorpPageSelection, bool, error) {
	characters, active, _, err := app.pickCharacter(ctx, r)
	if err != nil {
		return module.CorpPageSelection{}, false, err
	}
	if len(characters) == 0 {
		return module.CorpPageSelection{}, false, nil
	}
	rows, err := app.queries.ListCorpReadersByUser(ctx, db.ListCorpReadersByUserParams{UserID: app.userID(ctx), Kind: kind})
	if err != nil {
		return module.CorpPageSelection{}, false, err
	}
	seats := make(map[int64]db.ListCorpReadersByUserRow, len(rows))
	for _, row := range rows {
		seats[row.CharacterID] = row
	}
	corp := seats[active.CharacterID].CorporationID
	var corps []int64
	readers := make(map[int64]db.Character)
	for _, ch := range characters {
		seat, known := seats[ch.CharacterID]
		if !known {
			continue
		}
		reader, seen := readers[seat.CorporationID]
		if !seen {
			corps = append(corps, seat.CorporationID)
		}
		// One with a copy to show, and among those the character in use.
		reads, inUse := seats[reader.CharacterID].Reads, ch.CharacterID == active.CharacterID
		if !seen || seat.Reads && !reads || inUse && seat.Reads == reads {
			readers[seat.CorporationID] = ch
		}
	}
	if reader, ok := readers[corp]; ok {
		active = reader
	}

	sel := module.CorpPageSelection{Active: active}
	for _, id := range corps {
		sel.Corps = append(sel.Corps, module.OwnerOption{
			ID: id, Name: app.CorpDisplayName(ctx, id), Active: id == corp,
			Param: "character", Value: strconv.FormatInt(readers[id].CharacterID, 10),
		})
	}
	base := module.CorpViewBase{
		CharacterName: active.Name,
		CharacterID:   active.CharacterID,
		CorpTitle:     "Corporation",
		CorpID:        corp,
	}
	if corp != 0 {
		base.CorpTitle = fmt.Sprintf("Corporation #%d", corp)
	}
	var info esi.Corporation
	if app.LoadSnapshot(ctx, active.CharacterID, esi.SnapCorpInfo, &info) && info.Name != "" {
		base.CorpTitle = info.Name
		if info.Ticker != "" {
			base.CorpTitle = fmt.Sprintf("%s [%s]", info.Name, info.Ticker)
		}
		base.MemberCount = esi.FormatInt(info.MemberCount)
	}
	sel.Base = base
	return sel, true, nil
}

// CorpStructureNames decodes the stored structures snapshot into a
// structure ID to name map (payload names, no ESI), used to title
// structure locations on the orders/assets pages.
func (app *Application) CorpStructureNames(ctx context.Context, characterID int64) map[int64]string {
	var structures esi.CorpStructures
	if !app.LoadSnapshot(ctx, characterID, esi.SnapCorpStructures, &structures) {
		return nil
	}
	names := make(map[int64]string, len(structures))
	for _, s := range structures {
		if s.Name != "" {
			names[s.StructureID] = s.Name
		}
	}
	return names
}

// CorpLocationTitle renders an order/tracking location: NPC
// station and system names from the local caches, player
// structures from the structures snapshot when it named them,
// then the resolved structure-name cache (structures.go), and
// "#<id>" fallbacks otherwise.
func (app *Application) CorpLocationTitle(ctx context.Context, locationID int64, structureNames map[int64]string) string {
	if name, ok := app.esi.CachedPlaceName(ctx, locationID); ok {
		return name
	}
	if name, ok := structureNames[locationID]; ok {
		return name
	}
	if name := app.ResolvedStructureTitle(ctx, locationID); name != "" {
		return name
	}
	// Upwell structure IDs live up around 1e12, far above the
	// station (6e7) and system (3e7) ranges.
	if locationID > 1_000_000_000 {
		return fmt.Sprintf("Structure #%d", locationID)
	}
	return fmt.Sprintf("Location #%d", locationID)
}
