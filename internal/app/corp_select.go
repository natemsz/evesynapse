package app

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
	"evesynapse/internal/standing"
)

// ---------------------------------------------------------------------------
// One corporation per page.
//
// The pages a corporation runs here (doctrines, its fits, ship
// replacement, its settings) show one corporation at a time. Which one
// is named in the address (?corporation=); the corporation selector at
// the top of the page, the character selector's look, switches between
// the ones the page is offered for.
// ---------------------------------------------------------------------------

// npcCorporation reports whether an id is one of the game's own
// corporations, which nobody runs: they have no directors, so no
// doctrines, replacement or settings here.
func npcCorporation(id int64) bool { return id >= 1_000_000 && id < 2_000_000 }

// playerCorps lists the player corporations an account has a character
// in, in the order of its characters.
func (app *Application) playerCorps(ctx context.Context, userID int64) []int64 {
	var out []int64
	for _, corp := range app.UserCorps(ctx, userID) {
		if !npcCorporation(corp) {
			out = append(out, corp)
		}
	}
	return out
}

// pickCorporation chooses the page's corporation among those offered:
// the one the address names, else the one the character in use is in,
// else the first. It returns 0 when none is offered.
func (app *Application) pickCorporation(ctx context.Context, r *http.Request, offered []int64) (int64, []module.OwnerOption) {
	if len(offered) == 0 {
		return 0, nil
	}
	has := func(id int64) bool {
		return slices.Contains(offered, id)
	}
	active := offered[0]
	if row, err := app.queries.GetCharacterCorporation(ctx, sessionCharID(app.sessions, ctx)); err == nil && has(row.CorporationID) {
		active = row.CorporationID
	}
	if id, err := strconv.ParseInt(r.URL.Query().Get("corporation"), 10, 64); err == nil && has(id) {
		active = id
	}
	options := make([]module.OwnerOption, 0, len(offered))
	for _, corp := range offered {
		options = append(options, module.OwnerOption{ID: corp, Name: app.CorpDisplayName(ctx, corp), Active: corp == active, Param: "corporation", Value: strconv.FormatInt(corp, 10)})
	}
	return active, options
}

// PickOwner does the same for the pages that a corporation's or an
// alliance's directors run (groups, Discord servers): among the owners
// offered, the one the address names (?owner=), else the corporation
// the character in use is in, else the first.
func (app *Application) PickOwner(ctx context.Context, r *http.Request, offered []standing.Owner) (standing.Owner, []module.OwnerOption, bool) {
	if len(offered) == 0 {
		return standing.Owner{}, nil, false
	}
	active := offered[0]
	if row, err := app.queries.GetCharacterCorporation(ctx, sessionCharID(app.sessions, ctx)); err == nil {
		if mine := (standing.Owner{Kind: standing.OwnerCorporation, ID: row.CorporationID}); standing.Includes(offered, mine) {
			active = mine
		}
	}
	if id, err := strconv.ParseInt(r.URL.Query().Get("corporation"), 10, 64); err == nil {
		// An address from before the page had owners.
		if named := (standing.Owner{Kind: standing.OwnerCorporation, ID: id}); standing.Includes(offered, named) {
			active = named
		}
	}
	if named, ok := standing.ParseAnyOwner(r.URL.Query().Get("owner")); ok && standing.Includes(offered, named) {
		active = named
	}
	options := make([]module.OwnerOption, 0, len(offered))
	for _, owner := range offered {
		name := app.OwnerName(ctx, owner)
		switch owner.Kind {
		case standing.OwnerAlliance:
			name += " (alliance)"
		case standing.OwnerCommunity:
			name += " (community)"
		}
		options = append(options, module.OwnerOption{ID: owner.ID, Name: name, Active: owner == active, Param: "owner", Value: owner.Key()})
	}
	return active, options, true
}

// freeSRPPolicyName is a name no policy of the owner has.
func freeSRPPolicyName(policies []db.SrpPolicy) string {
	name := "Standard"
	for i := 2; slices.ContainsFunc(policies, func(p db.SrpPolicy) bool { return strings.EqualFold(p.Name, name) }); i++ {
		name = "Standard " + strconv.Itoa(i)
	}
	return name
}

// ---------------------------------------------------------------------------
// Corporation settings: what a corporation's directors decide about
// how it runs here, on one page. Who handles ship replacement and what
// the pilots are told about it, and who keeps the doctrines
// (owner_permissions.go). Groups and the Discord server have pages of
// their own, linked from here.
// ---------------------------------------------------------------------------

const corpSettingsPath = "/corporations/settings/"

type corpSettingsView struct {
	Head        module.OwnerHead
	ID          int64
	Permissions *permissionsView
	SRPPolicy   string
}

// directedCorps lists the corporations an account has a director, or
// the CEO, of.
func (app *Application) directedCorps(ctx context.Context, userID int64) []int64 {
	st, err := app.StandingFor(ctx, userID)
	if err != nil {
		logging.Errorf("corporation settings: standing of user %d: %v", userID, err)
		return nil
	}
	var out []int64
	for _, corp := range app.playerCorps(ctx, userID) {
		if st.Directs(corp) {
			out = append(out, corp)
		}
	}
	return out
}

func (app *Application) handleCorpSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.page(ctx)
	view := &corpSettingsView{}
	data.CorpSettings = view
	corp, options := app.pickCorporation(ctx, r, app.directedCorps(ctx, app.userID(ctx)))
	if corp != 0 {
		owner := standing.Owner{Kind: standing.OwnerCorporation, ID: corp}
		view.ID, view.Head = corp, app.OwnerHead(ctx, owner, options, module.OwnerSettings)
		// Fleets are offered only to holders of the ops manager roles, so
		// a setting cannot be used to get around OPS_MANAGER_ROLES.
		programmes := []string{permDoctrines, permSRP, permIntel}
		if st, err := app.StandingFor(ctx, app.userID(ctx)); err == nil && app.HoldsProgramme(ctx, st, owner, permFleets) {
			programmes = append([]string{permFleets}, programmes...)
		}
		view.Permissions = app.permissionsFor(owner, programmes, func(permission string) []permissionChoice {
			return app.permissionChoices(ctx, owner, permission)
		})
		if policy, err := app.queries.GetDefaultSRPPolicy(ctx, db.GetDefaultSRPPolicyParams{OwnerKind: owner.Kind, OwnerID: owner.ID}); err == nil {
			view.SRPPolicy = policy.PolicyText
		}
	}
	app.render(ctx, w, http.StatusOK, "corp_settings.html", data)
}

// handleCorpSettingsSave saves a corporation's settings
// (POST /corporations/settings/save). Directors and the CEO only, and
// all or nothing: one choice that cannot be made saves none of them.
func (app *Application) handleCorpSettingsSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.userID(ctx)
	_ = r.ParseForm()
	corp, _ := strconv.ParseInt(r.Form.Get("corporation"), 10, 64)
	back := app.flashBack(w, r, module.CorpAddress(corpSettingsPath, corp))
	st, err := app.StandingFor(ctx, userID)
	if err != nil || corp == 0 || !st.Directs(corp) {
		app.flashBack(w, r, corpSettingsPath)("Only a director or the CEO of the corporation can change its settings.")
		return
	}
	owner := standing.Owner{Kind: standing.OwnerCorporation, ID: corp}
	// Only a holder of the ops manager roles hands fleets on, and a form
	// without the field leaves the choice alone.
	setsFleets := r.Form.Has("fleets_who") && app.HoldsProgramme(ctx, st, owner, permFleets)
	wanted := []struct{ permission, raw string }{
		{permSRP, r.Form.Get("srp_who")}, {permDoctrines, r.Form.Get("doctrines_who")}, {permIntel, r.Form.Get("intel_who")},
	}
	if setsFleets {
		wanted = append(wanted, struct{ permission, raw string }{permFleets, r.Form.Get("fleets_who")})
	}
	choices := make([]corpHandOff, 0, len(wanted))
	for _, w := range wanted {
		choice := corpHandOff{permission: w.permission}
		if w.raw != "" {
			var ok bool
			choice.kind, choice.ref, ok = app.ParseRuleWho(ctx, owner, w.raw)
			if !ok || !permissionRule(owner, choice.kind+":"+choice.ref) {
				back("That cannot be handed to the choice made; nothing was saved.")
				return
			}
		}
		choices = append(choices, choice)
	}
	by := app.CorpActorFor(ctx, userID, corp).CharacterID
	text := module.Clip(strings.TrimSpace(r.Form.Get("srp_policy")), srpPolicyMax)
	if err := app.saveCorpSettings(ctx, owner, choices, text, by, time.Now().UTC()); err != nil {
		logging.Errorf("corporation settings: save for corporation %d: %v", corp, err)
		back("The settings could not be saved; check the server log.")
		return
	}
	logging.Infof("corporation settings: user %d changed the settings of corporation %d", userID, corp)
	back("Saved.")
}

// corpHandOff is one programme's choice on the settings form.
type corpHandOff struct {
	permission, kind, ref string
}

// saveCorpSettings stores the whole form in one transaction, so a save
// that fails part way changes nothing.
func (app *Application) saveCorpSettings(ctx context.Context, owner standing.Owner, choices []corpHandOff, policy string, by int64, now time.Time) error {
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := app.queries.WithTx(tx)
	for _, c := range choices {
		if err := storeOwnerPermission(ctx, q, owner, c.permission, c.kind, c.ref, by); err != nil {
			return err
		}
	}
	policies, err := q.ListSRPPolicies(ctx, db.ListSRPPoliciesParams{OwnerKind: owner.Kind, OwnerID: owner.ID})
	if err != nil {
		return err
	}
	if err := q.SetDefaultSRPPolicyText(ctx, db.SetDefaultSRPPolicyTextParams{
		OwnerKind: owner.Kind, OwnerID: owner.ID, NewName: freeSRPPolicyName(policies), PolicyText: policy, UpdatedBy: by, UpdatedAt: now,
	}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
