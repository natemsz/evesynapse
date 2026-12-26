package app

import (
	"context"

	"evesynapse/internal/app/module"
	"evesynapse/internal/logging"
	"evesynapse/internal/standing"
)

// ---------------------------------------------------------------------------
// The pages a corporation, alliance or community is run from: its
// settings, its permissions, its groups and its Discord server. They
// share one head, with the owner's other pages as tabs, and one block
// for choosing who else can run a programme.
// ---------------------------------------------------------------------------

const communitiesPath = "/fleets/communities/"

func communityPath(slug string) string { return communitiesPath + slug + "/" }

// OwnerHead is the head of one of an owner's pages (module.Deps).
func (app *Application) OwnerHead(ctx context.Context, owner standing.Owner, options []module.OwnerOption, on string) module.OwnerHead {
	head := module.OwnerHead{Kind: owner.Kind, Options: options}
	add := func(page, href string) {
		head.Tabs = append(head.Tabs, module.NavLink{Label: page, Href: href, Active: page == on})
	}
	settings, closed := "", false
	switch owner.Kind {
	case standing.OwnerCorporation:
		head.Name = app.CorpDisplayName(ctx, owner.ID)
		settings = module.CorpAddress(corpSettingsPath, owner.ID)
	case standing.OwnerCommunity:
		community, err := app.queries.GetCommunity(ctx, owner.ID)
		if err != nil {
			logging.Errorf("owner pages: community %d: %v", owner.ID, err)
			return head
		}
		head.Name, closed = community.Name, community.ArchivedAt.Valid
		settings = communityPath(community.Slug) + "settings"
		add(module.OwnerPeople, communityPath(community.Slug))
	default:
		head.Name = app.OwnerName(ctx, owner)
	}
	if !closed {
		if owner.Kind != standing.OwnerCommunity && app.ModuleEnabled("discord") {
			add(module.OwnerDiscord, standing.Address("/discord/servers", owner.Key()))
		}
		if app.ModuleEnabled("groups") {
			add(module.OwnerGroups, standing.Address("/groups/", owner.Key()))
		}
		if owner.Kind != standing.OwnerCorporation {
			add(module.OwnerPermissions, module.PermissionsAddress(owner))
		}
	}
	if settings != "" {
		add(module.OwnerSettings, settings)
	}
	return head
}

// permissionsView is the block that hands an owner's programmes to more
// people. Always says who can run them whatever is chosen.
type permissionsView struct {
	Always     string
	Rows       []permissionRow
	GroupsHref string
	// Save: the block is the whole form, so its button closes the panel.
	Save bool
}

// permissionRow is one programme: what it lets people do, and who else
// may. Field is its name on the form.
// Href is where it is used: Fleets and Channels list what the reader can
// reach under every owner, so their links name none.
type permissionRow struct {
	Field, Name, Hint string
	Href, Open        string
	Choices           []module.Option
}

// permissionsFor lays out the programmes an owner can hand over, in the
// order given. choices lists who each can go to.
func (app *Application) permissionsFor(owner standing.Owner, permissions []string, choices func(permission string) []module.Option) *permissionsView {
	view := &permissionsView{Always: "The leader and admins can always do these."}
	switch owner.Kind {
	case standing.OwnerCorporation:
		view.Always = "Directors and the CEO can always do these."
	case standing.OwnerAlliance:
		view.Always = "Directors of the executor corporation can always do these."
	}
	key := owner.Key()
	for _, permission := range permissions {
		row := permissionRow{Choices: choices(permission)}
		switch permission {
		case permFleets:
			row.Field, row.Name = "fleets_who", "Plan fleets"
			row.Hint = "Plan fleets, and choose who can see and join them."
			row.Href, row.Open = fleetsPath, "Fleets"
			if roles := app.cfg.opsManagerRolesText(); owner.Kind == standing.OwnerCorporation && roles != "Director" {
				row.Hint += " Holders of " + roles + " always can."
			}
		case permDoctrines:
			row.Field, row.Name = "doctrines_who", "Keep doctrines"
			row.Hint = "Make, change and delete doctrines and their fits. Every member can read them."
			row.Href, row.Open = standing.Address("/doctrines/", key), "Doctrines"
		case permSRP:
			row.Field, row.Name = "srp_who", "Handle ship replacement"
			row.Hint = "See every request, and mark it paid or deny it. The policy stays yours to write."
			row.Href, row.Open = standing.Address("/srp/", key), "Requests"
		case permIntel:
			row.Field, row.Name = "intel_who", "Run intel channels"
			row.Hint = "Make, rename and delete the corporation's channels, and choose who can read and post."
			row.Href, row.Open = "/intel/channels/", "Channels"
		default:
			logging.Errorf("owner pages: no words for the permission %q", permission)
			continue
		}
		view.Rows = append(view.Rows, row)
	}
	if app.ModuleEnabled("groups") {
		view.GroupsHref = standing.Address("/groups/", key)
	}
	return view
}
