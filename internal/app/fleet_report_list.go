package app

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
	"evesynapse/internal/standing"
)

// ---------------------------------------------------------------------------
// Fleet Reports (/fleets/reports/): every fleet report the viewer can
// open, across their corporations, alliances and communities and the
// fleets their characters flew as guests, newest first.
// ---------------------------------------------------------------------------

const (
	fleetReportsPath  = "/fleets/reports/"
	fleetReportsShown = 50
)

type fleetReportRow struct {
	Href, Title, Owner string
	When               string
	At                 time.Time
	Systems            []fleetReportSystem
	MoreSystems        int
	Battles, Pilots    int32
	Kills, Losses      int32
	Logs               int32 // pilots whose logs count, in the battle with the most
	Destroyed, Lost    string
	DestroyedN, LostN  float64
}

type fleetReportSystem struct {
	ID   int64
	Name string
}

type fleetReportsView struct {
	Level  string
	SignIn string
	// Owners picks one group; the first choice is all of them.
	Owners   []module.OwnerOption
	Owner    string // the group picked, "" for all
	OwnerKey string
	// Query searches fleets and systems; ClearHref drops it.
	Query, ClearHref string
	Rows             []fleetReportRow
	// Older is the next page's link; Newest is set on every later page.
	Older, Newest string
}

func (app *Application) handleFleetReports(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v := app.fleetViewerFor(ctx)
	view := &fleetReportsView{Level: v.level(), SignIn: "/auth/pilot?next=" + fleetReportsPath}
	if view.Level != "anonymous" {
		app.fillFleetReports(ctx, r, v, view)
	}
	data := pageData{ShellData: app.PublicShell(ctx), FleetReports: view}
	data.HeadMeta = module.RenderPageMeta(module.PageMeta{
		Title: "Fleet Reports", CanonicalPath: fleetReportsPath,
		Description: "What your EVE Online fleets killed and lost, battle by battle, from killmails and the game logs pilots add.",
	})
	app.render(ctx, w, http.StatusOK, "fleet_reports.html", data)
}

func (app *Application) fillFleetReports(ctx context.Context, r *http.Request, v fleetViewer, view *fleetReportsView) {
	owners := v.owners()
	picked, only := standing.ParseAnyOwner(r.URL.Query().Get("owner"))
	only = only && standing.Includes(owners, picked)
	names := map[string]string{}
	view.Owners = append(view.Owners, module.OwnerOption{Name: "All your groups", Active: !only, Param: "owner", Value: "all"})
	for _, o := range owners {
		names[o.Key()] = app.OwnerName(ctx, o)
		view.Owners = append(view.Owners, module.OwnerOption{
			ID: o.ID, Name: fleetOwnerLabel(o, names[o.Key()]), Active: only && o == picked, Param: "owner", Value: o.Key(),
		})
	}
	keep := url.Values{}
	href := func() string {
		if len(keep) == 0 {
			return fleetReportsPath
		}
		return fleetReportsPath + "?" + keep.Encode()
	}
	if only {
		owners = []standing.Owner{picked}
		view.Owner, view.OwnerKey = names[picked.Key()], picked.Key()
		keep.Set("owner", view.OwnerKey)
	}
	view.ClearHref = href()
	if view.Query = module.Clip(strings.TrimSpace(r.URL.Query().Get("q")), 80); view.Query != "" {
		keep.Set("q", view.Query)
	}
	beforeAt, beforeID, paged := parseKillmailCursor(r.URL.Query())
	if paged {
		view.Newest = href()
	}
	p := db.ListFleetReportsParams{
		CharacterIds: v.characterIDs(), IncludeFlown: !only, Needle: view.Query,
		BeforeAt: beforeAt, BeforeID: beforeID, RowLimit: fleetReportsShown,
	}
	for _, o := range owners {
		p.OwnerKinds = append(p.OwnerKinds, o.Kind)
		p.OwnerIds = append(p.OwnerIds, o.ID)
	}
	rows, err := app.queries.ListFleetReports(ctx, p)
	if err != nil {
		logging.Errorf("fleets: list reports: %v", err)
		return
	}
	if len(rows) == fleetReportsShown {
		last := rows[len(rows)-1].Op
		keep.Set("before", fmt.Sprintf("%d.%d", last.StartsAt.Unix(), last.ID))
		view.Older = href()
	}
	ops := make([]db.Op, 0, len(rows))
	for _, row := range rows {
		ops = append(ops, row.Op)
	}
	facts := app.fleetFactsFor(ctx, v, ops)
	kills := app.newKillNames(ctx)
	for _, row := range rows {
		if !v.opensReport(row.Op, facts[row.Op.ID], row.Flew) {
			continue
		}
		owner := opOwner(row.Op)
		name, known := names[owner.Key()]
		if !known {
			name = app.OwnerName(ctx, owner)
			names[owner.Key()] = name
		}
		out := fleetReportRow{
			Href: fleetReportPath(row.Op.ID), Title: row.Op.Title, Owner: name,
			When: row.Op.StartsAt.UTC().Format("2006-01-02 15:04"), At: row.Op.StartsAt.UTC(),
			Battles: row.Battles, Kills: row.Kills, Losses: row.Losses, Pilots: row.Pilots, Logs: row.Logs,
			DestroyedN: row.IskDestroyed, LostN: row.IskLost,
		}
		if row.IskDestroyed > 0 {
			out.Destroyed = humanize.ISKCompact(row.IskDestroyed)
		}
		if row.IskLost > 0 {
			out.Lost = humanize.ISKCompact(row.IskLost)
		}
		seen := map[int64]bool{}
		for _, id := range row.SystemIds {
			system := kills.system(id).Name
			if id == 0 || system == "" || seen[id] {
				continue
			}
			seen[id] = true
			if len(out.Systems) == 2 {
				out.MoreSystems++
				continue
			}
			out.Systems = append(out.Systems, fleetReportSystem{ID: id, Name: system})
		}
		view.Rows = append(view.Rows, out)
	}
}

// opensReport: the viewer can open a started fleet's report. They
// belong to its owner and may see it, one of their characters flew it,
// or they run it. A share link and a pilot's public corporation do not
// count.
func (v fleetViewer) opensReport(op db.Op, facts fleetFacts, flew bool) bool {
	facts.ViaToken = false
	a := v.access(op, facts)
	return flew || a.Manage || (a.View && v.readsDoctrine(opOwner(op), module.DoctrineMembers))
}

// fleetFightLink is the fleet report one of the account's own battle
// reports went into.
type fleetFightLink struct {
	Href, Title string
}

// fleetReportsOfFights is each fight's fleet report, for the fights that
// went into one the account can open.
func (app *Application) fleetReportsOfFights(ctx context.Context, fights []int64, viewer map[int64]bool) map[int64]*fleetFightLink {
	if len(fights) == 0 || len(viewer) == 0 {
		return nil
	}
	rows, err := app.queries.ListFleetBattlesOfFights(ctx, db.ListFleetBattlesOfFightsParams{FightIds: fights, CharacterIds: slices.Sorted(maps.Keys(viewer))})
	if err != nil {
		logging.Errorf("fleets: reports of an account's fights: %v", err)
		return nil
	}
	out := make(map[int64]*fleetFightLink, len(rows))
	for _, row := range rows {
		if out[row.FightID] == nil {
			out[row.FightID] = &fleetFightLink{Href: fmt.Sprintf("%s?battle=%d", fleetReportPath(row.OpID), row.Seq), Title: row.Title}
		}
	}
	return out
}
