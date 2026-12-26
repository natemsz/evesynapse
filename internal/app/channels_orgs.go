package app

// ---------------------------------------------------------------------------
// Intel channels owned by a corporation or alliance, shared by the same
// rules as everything else an organization runs here (schema 082).
//
// A personal channel is managed by the account that made it, as
// before. A corporation's channel is managed like its other programmes
// (owner_permissions.go): its directors and CEO, and whoever they hand
// "intel channels" to in the corporation's settings. An alliance's
// channel is managed by the directors of its executor corporation, as
// its Discord server is.
//
// Besides naming a pilot, corporation, alliance or group (channels.go),
// an organization's channel is shared by rule: members, one corporation
// of the alliance, CEOs, an in-game role, a group, or everyone who has
// connected EveSynapse -- the rules Discord roles are given by,
// judged against the reader's standing the same way (internal/standing).
// A new organization channel starts shared with its members.
// ---------------------------------------------------------------------------

import (
	"context"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
	"evesynapse/internal/standing"
)

// permIntel is the programme "intel channels" (owner_permissions).
// Stored: never rename.
const permIntel = "intel_channels"

// accessChannel is one channel an account can read: whether it may
// post, and whether it manages the channel.
type accessChannel struct {
	db.ListAccessibleChannelsRow
	Manage bool
}

// Org is the channel's owner organization; ok is false for a personal
// channel.
func (c accessChannel) Org() (standing.Owner, bool) {
	if c.OwnerKind == "" {
		return standing.Owner{}, false
	}
	return standing.Owner{Kind: c.OwnerKind, ID: c.OwnerID}, true
}

// intelManagedOrgs lists the corporations and alliances whose channels
// an account of that standing manages.
func (app *Application) intelManagedOrgs(ctx context.Context, st standing.Standing) []standing.Owner {
	if !st.Working {
		return nil
	}
	corps := slices.Sorted(maps.Keys(st.Corps))
	var out []standing.Owner
	checked := make(map[int64]bool, len(corps))
	for _, corp := range corps {
		if own := (standing.Owner{Kind: standing.OwnerCorporation, ID: corp}); app.OwnerPermits(ctx, st, own, permIntel) {
			out = append(out, own)
		}
		// Any member corporation's pilot can hold an alliance's hand-off,
		// so every alliance is asked once, not only the executor's.
		if alliance, _ := app.CorpAlliance(ctx, corp); alliance != 0 && !checked[alliance] {
			checked[alliance] = true
			if a := (standing.Owner{Kind: standing.OwnerAlliance, ID: alliance}); app.OwnerPermits(ctx, st, a, permIntel) {
				out = append(out, a)
			}
		}
	}
	return out
}

// managesChannel reports whether the identity manages a channel.
func (id intelIdentity) managesChannel(ownerKind string, ownerID, ownerUserID int64) bool {
	if id.userID == 0 {
		return false
	}
	if ownerKind == "" {
		return ownerUserID == id.userID
	}
	return standing.Includes(id.managed, standing.Owner{Kind: ownerKind, ID: ownerID})
}

// accessibleChannels lists the channels an account can read: its own,
// those granted to its characters, corporations, alliances and groups,
// the organization channels whose rules it meets, and every channel of
// the organizations it manages. Sorted by name.
func (app *Application) accessibleChannels(ctx context.Context, id intelIdentity) []accessChannel {
	if id.userID == 0 {
		return nil
	}
	nz := func(s []int64) []int64 {
		if s == nil {
			return []int64{}
		}
		return s
	}
	rows, err := app.queries.ListAccessibleChannels(ctx, db.ListAccessibleChannelsParams{
		UserID: id.userID, CharacterIds: nz(id.characters), CorporationIds: nz(id.corporations),
		AllianceIds: nz(id.alliances), GroupIds: nz(id.groups),
	})
	if err != nil {
		logging.Warnf("channels: accessible for user %d: %v", id.userID, err)
	}
	byID := map[int64]*accessChannel{}
	var order []int64
	add := func(r db.ListAccessibleChannelsRow, canPost, manage bool) {
		if c := byID[r.ID]; c != nil {
			c.CanPost = c.CanPost || canPost
			c.Manage = c.Manage || manage
			return
		}
		r.CanPost = r.CanPost || canPost
		byID[r.ID] = &accessChannel{ListAccessibleChannelsRow: r, Manage: manage}
		order = append(order, r.ID)
	}
	for _, r := range rows {
		add(r, r.CanPost, id.managesChannel(r.OwnerKind, r.OwnerID, r.OwnerUserID))
	}
	if id.standing.Working {
		rules, err := app.queries.ListIntelChannelRuleGrants(ctx)
		if err != nil {
			logging.Warnf("channels: rule grants: %v", err)
		}
		for _, g := range rules {
			owner := standing.Owner{Kind: g.OwnerKind, ID: g.OwnerID}
			if !id.standing.Meets(owner, standing.Rule{Kind: g.RuleKind, Ref: g.RuleRef}) {
				continue
			}
			add(db.ListAccessibleChannelsRow{ID: g.ChannelID, OwnerUserID: g.OwnerUserID, Name: g.Name, Description: g.Description,
				CreatedAt: g.CreatedAt, OwnerKind: g.OwnerKind, OwnerID: g.OwnerID}, g.CanPost, id.managesChannel(g.OwnerKind, g.OwnerID, g.OwnerUserID))
		}
	}
	for _, o := range id.managed {
		chans, err := app.queries.ListOrgIntelChannels(ctx, db.ListOrgIntelChannelsParams{OwnerKind: o.Kind, OwnerID: o.ID})
		if err != nil {
			logging.Warnf("channels: channels of %s: %v", o.Key(), err)
			continue
		}
		for _, c := range chans {
			add(db.ListAccessibleChannelsRow{ID: c.ID, OwnerUserID: c.OwnerUserID, Name: c.Name, Description: c.Description,
				CreatedAt: c.CreatedAt, OwnerKind: c.OwnerKind, OwnerID: c.OwnerID}, true, true)
		}
	}
	out := make([]accessChannel, 0, len(order))
	for _, cid := range order {
		out = append(out, *byID[cid])
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if a != b {
			return a < b
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// channelRows are channels as the channel list shows them, each with its
// newest report.
func (app *Application) channelRows(ctx context.Context, channels []accessChannel) []channelRow {
	rows := make([]channelRow, len(channels))
	at := make(map[int64]*channelRow, len(channels))
	ids := make([]int64, len(channels))
	for i, c := range channels {
		rows[i] = channelRow{ID: c.ID, Name: c.Name, Description: c.Description, Owner: c.Manage, CanPost: c.CanPost}
		if o, ok := c.Org(); ok {
			rows[i].Org = app.OwnerName(ctx, o)
		}
		ids[i], at[c.ID] = c.ID, &rows[i]
	}
	now := time.Now()
	active, err := app.queries.ListIntelChannelActivity(ctx, db.ListIntelChannelActivityParams{ChannelIds: ids, Since: now.Add(-24 * time.Hour), Newest: channelDayMost})
	if err != nil {
		logging.Warnf("channels: activity: %v", err)
	}
	names := app.newKillNames(ctx)
	for _, a := range active {
		sys := names.system(a.SystemID)
		last := &channelLast{Kind: intelKindLabels[a.Kind], SystemID: a.SystemID, SystemName: sys.Name, Ago: ageText(now, a.SeenAt), Time: a.SeenAt}
		last.SecText, last.SecTier = secRound(sys.Security)
		at[a.ChannelID].Last, at[a.ChannelID].Day = last, a.Day
	}
	return rows
}

// channelOwnerOption is one owner a new channel can have.
type channelOwnerOption struct {
	Value, Label string
}

// channelOwnerOptions: just me, then the organizations the account
// manages channels for.
func (app *Application) channelOwnerOptions(ctx context.Context, id intelIdentity) []channelOwnerOption {
	out := []channelOwnerOption{{Value: "", Label: "Just me"}}
	for _, o := range id.managed {
		out = append(out, channelOwnerOption{Value: o.Key(), Label: app.OwnerName(ctx, o)})
	}
	return out
}

// channelRuleGrants lists an organization channel's rule grants as the
// access list shows them.
func (app *Application) channelRuleGrants(ctx context.Context, owner standing.Owner, channelID int64) []grantView {
	rows, err := app.queries.ListIntelChannelRules(ctx, channelID)
	if err != nil {
		return nil
	}
	out := make([]grantView, 0, len(rows))
	for _, g := range rows {
		who := g.RuleKind
		if g.RuleRef != "" {
			who += ":" + g.RuleRef
		}
		out = append(out, grantView{Kind: "rule", Who: who, CanPost: g.CanPost,
			Name: app.ruleWho(ctx, owner, db.DiscordRoleRule{Kind: g.RuleKind, Ref: g.RuleRef})})
	}
	return out
}

// addChannelRule shares an organization channel with everyone who
// meets a rule. raw is a "Who" choice ("kind" or "kind:ref").
func (app *Application) addChannelRule(ctx context.Context, owner standing.Owner, channelID int64, raw string, canPost bool) (label string, ok bool) {
	kind, ref, valid := app.ParseRuleWho(ctx, owner, raw)
	if !valid {
		return "", false
	}
	if err := app.queries.UpsertIntelChannelRule(ctx, db.UpsertIntelChannelRuleParams{ChannelID: channelID, RuleKind: kind, RuleRef: ref, CanPost: canPost, CreatedAt: time.Now().UTC()}); err != nil {
		logging.Errorf("channels: rule %s on channel %d: %v", raw, channelID, err)
		return "", false
	}
	return app.ruleWho(ctx, owner, db.DiscordRoleRule{Kind: kind, Ref: ref}), true
}
