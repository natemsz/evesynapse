package app

import (
	"net/http"
	"slices"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
	"evesynapse/internal/standing"
)

// ---------------------------------------------------------------------------
// Who else plans an alliance's or community's fleets, keeps its
// doctrines and handles its ship replacement. Only the people who run
// the owner by position can choose.
// A corporation makes the same choices in its settings.
// ---------------------------------------------------------------------------

const fleetPermissionsPath = "/fleets/permissions/"

// fleetPermissionsView is the page, for one owner.
type fleetPermissionsView struct {
	Head        module.OwnerHead
	OwnerKey    string // empty when the viewer runs no such owner
	Permissions *permissionsView
	// Corporations: the viewer directs a corporation, whose choices are
	// in its settings.
	Corporations bool
}

// handOverOwners lists the alliances and communities the viewer runs by
// position.
func (app *Application) handOverOwners(r *http.Request, v fleetViewer) []standing.Owner {
	var out []standing.Owner
	for _, owner := range v.owners() {
		if owner.Kind != standing.OwnerCorporation && app.HoldsProgramme(r.Context(), v.Standing, owner, permDoctrines) {
			out = append(out, owner)
		}
	}
	return out
}

// handOverChoices lists who an owner can hand a programme to, from what
// the viewer's standing already holds, with the stored choice kept.
func (app *Application) handOverChoices(r *http.Request, v fleetViewer, owner standing.Owner, permission string) []module.Option {
	ctx := r.Context()
	current := ""
	if rule, err := app.queries.GetOwnerPermission(ctx, ownerPermissionKey(owner, permission)); err == nil {
		current = ruleValue(rule.Kind, rule.Ref)
	}
	out := []module.Option{{Value: "", Label: "Nobody else", Selected: current == ""}}
	for _, who := range app.fleetRuleChoices(ctx, v, owner, current) {
		if permissionRule(owner, who.Value) {
			out = append(out, module.Option{Value: who.Value, Label: who.Label, Selected: who.Value == current})
		}
	}
	return out
}

func (app *Application) handleFleetPermissions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v := app.fleetViewerFor(ctx)
	if v.UserID == 0 {
		app.flash(ctx, "Choosing who runs fleets needs an EveSynapse account.")
		http.Redirect(w, r, fleetsPath, http.StatusSeeOther)
		return
	}
	view := &fleetPermissionsView{Corporations: len(app.directedCorps(ctx, v.UserID)) > 0}
	data := pageData{ShellData: app.PublicShell(ctx), FleetPermissions: view}
	if owner, options, ok := app.PickOwner(ctx, r, app.handOverOwners(r, v)); ok {
		data.NavOwner = owner
		view.Head, view.OwnerKey = app.OwnerHead(ctx, owner, options, module.OwnerPermissions), owner.Key()
		programmes := []string{permFleets, permDoctrines}
		if app.ModuleEnabled("srp") {
			programmes = append(programmes, permSRP)
		}
		view.Permissions = app.permissionsFor(owner, programmes, func(permission string) []module.Option {
			return app.handOverChoices(r, v, owner, permission)
		})
		view.Permissions.Save = true
		if owner.Kind == standing.OwnerCommunity {
			data.NavAs = "communities.html"
		}
	}
	app.render(ctx, w, http.StatusOK, "fleet_permissions.html", data)
}

// handleFleetPermissionsSave stores every choice or none.
func (app *Application) handleFleetPermissionsSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v := app.fleetViewerFor(ctx)
	if err := r.ParseForm(); err != nil || v.UserID == 0 {
		http.Redirect(w, r, fleetsPath, http.StatusSeeOther)
		return
	}
	owner, ok := standing.ParseAnyOwner(r.PostForm.Get("owner"))
	if !ok || !standing.Includes(app.handOverOwners(r, v), owner) {
		app.flashBack(w, r, fleetPermissionsPath)("Only the people who run it can change that.")
		return
	}
	back := app.flashBack(w, r, standing.Address(fleetPermissionsPath, owner.Key()))
	type handOver struct{ permission, value string }
	choices := []handOver{{permDoctrines, r.PostForm.Get("doctrines_who")}, {permFleets, r.PostForm.Get("fleets_who")}}
	if moduleCompiledIn("srp") && r.PostForm.Has("srp_who") {
		choices = append(choices, handOver{permSRP, r.PostForm.Get("srp_who")})
	}
	for _, choice := range choices {
		offered := app.handOverChoices(r, v, owner, choice.permission)
		if !slices.ContainsFunc(offered, func(c module.Option) bool { return c.Value == choice.value }) {
			back("That cannot be handed to the choice made; nothing was saved.")
			return
		}
	}
	by := app.OwnerActorFor(ctx, v.UserID, owner)
	err := app.inOwnerPermissionTx(r, func(q *db.Queries) error {
		for _, choice := range choices {
			kind, ref := splitRuleValue(choice.value)
			if err := storeOwnerPermission(ctx, q, owner, choice.permission, kind, ref, by); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		logging.Errorf("fleets: permissions of %s: %v", owner.Key(), err)
		back("The choices could not be saved. Try again in a moment.")
		return
	}
	logging.Infof("fleets: user %d changed who runs the fleet programmes of %s", v.UserID, owner.Key())
	back("Saved.")
}

// inOwnerPermissionTx runs fn in one transaction.
func (app *Application) inOwnerPermissionTx(r *http.Request, fn func(q *db.Queries) error) error {
	ctx := r.Context()
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := fn(app.queries.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
