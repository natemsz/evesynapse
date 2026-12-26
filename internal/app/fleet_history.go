package app

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
	"evesynapse/internal/standing"
)

// ---------------------------------------------------------------------------
// Past Fleets (/fleets/history/): the fleets of the viewer's corporations,
// alliances and communities and the ones their characters flew as guests,
// newest first, with what each killed and lost and a way into its report.
// Beside them, how the last 90 days went and who flew.
// ---------------------------------------------------------------------------

const (
	fleetHistoryPath  = "/fleets/history/"
	fleetHistoryShown = 50

	// The figures, the charts and the attendance cover this long. The list
	// goes back as far as there are fleets.
	fleetHistoryWeeks  = 13
	fleetHistoryDays   = 90
	fleetHistoryRecent = 30
	fleetHistoryMost   = 500 // the most fleets the figures read
	fleetHistoryReads  = 20  // the most pages read past fleets the viewer cannot see

	fleetWeekStep = 10 // a week's width on a pilot's strip
)

type fleetHistoryView struct {
	Level  string
	SignIn string
	// Owners picks one group; the first choice is all of them.
	Owners []module.OwnerOption
	Owner  string // the group picked, "" for all
	Tiles  []figureTile
	Flow   *module.ISKFlow
	Days   []fleetDay
	// Query searches fleets and systems; ClearHref drops it. Keep is what
	// a search carries along.
	Query, ClearHref string
	Keep             url.Values
	Fought           bool // only fleets with a battle
	Rows             []pastFleetRow
	// Older is the next page's link; Newest is set on every later page.
	Older, Newest string
	// Pilots is who flew, for an account; PilotCount is how many in all.
	Pilots      []fleetPilotRow
	PilotCount  int
	ViewerChars map[int64]bool
}

type pastFleetRow struct {
	Href, Title, Sub string
	At               time.Time
	Cancelled        bool
	Systems          []fleetReportSystem
	MoreSystems      int
	Battles, Pilots  int32
	SignedUp         int32 // shown when nobody's attendance was recorded
	Kills, Losses    int32
	Logs             int32 // pilots whose logs count, in the battle with the most
	Destroyed, Lost  string
	DestroyedN       float64
	LostN            float64
}

type fleetReportSystem struct {
	ID   int64
	Name string
}

// fleetDay is how many pilots a day of the week brings.
type fleetDay struct {
	Name   string
	Fleets int
	Pilots int // to a fleet, on average
	Share  float64
}

// fleetPilotRow is one pilot's attendance.
type fleetPilotRow struct {
	CharacterID   int64
	Name          string
	Recent, Total int // fleets in the last 30 days, and in the last 90
	Last          time.Time
	LastDay       string
	Weeks         []fleetWeek
}

// fleetWeek is a week in which a pilot flew, a mark on the pilot's strip.
type fleetWeek struct {
	X      int
	Weight int // 1 to 3: one fleet, two, more
	Title  string
}

func (app *Application) handleFleetHistory(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v := app.fleetViewerFor(ctx)
	view := &fleetHistoryView{Level: v.level(), SignIn: "/auth/pilot?next=" + fleetHistoryPath, ViewerChars: map[int64]bool{}}
	if view.Level != "anonymous" {
		app.fillFleetHistory(ctx, v, view, r.URL.Query(), time.Now().UTC())
	}
	data := pageData{ShellData: app.PublicShell(ctx), FleetHistory: view}
	data.HeadMeta = module.RenderPageMeta(module.PageMeta{
		Title: "Past Fleets", CanonicalPath: fleetHistoryPath,
		Description: "What your EVE Online fleets killed and lost, battle by battle, from killmails and the game logs pilots add.",
	})
	app.render(ctx, w, http.StatusOK, "fleet_history.html", data)
}

func (app *Application) fillFleetHistory(ctx context.Context, v fleetViewer, view *fleetHistoryView, q url.Values, now time.Time) {
	owners := v.owners()
	picked, only := standing.ParseAnyOwner(q.Get("owner"))
	only = only && standing.Includes(owners, picked)
	names := map[string]string{}
	view.Owners = append(view.Owners, module.OwnerOption{Name: "All your groups", Active: !only, Param: "owner", Value: "all"})
	for _, o := range owners {
		names[o.Key()] = app.OwnerName(ctx, o)
		view.Owners = append(view.Owners, module.OwnerOption{
			ID: o.ID, Name: fleetOwnerLabel(o, names[o.Key()]), Active: only && o == picked, Param: "owner", Value: o.Key(),
		})
	}
	ownerKey := ""
	if only {
		owners = []standing.Owner{picked}
		view.Owner, ownerKey = names[picked.Key()], picked.Key()
	}
	view.Query = module.Clip(strings.TrimSpace(q.Get("q")), 80)
	fought := ""
	if q.Get("fought") == "1" {
		fought, view.Fought = "1", true
	}
	href := func(query, fought, before string) string {
		return withQuery(fleetHistoryPath, url.Values{"owner": {ownerKey}, "q": {query}, "fought": {fought}, "before": {before}})
	}
	view.ClearHref = href("", fought, "")
	view.Keep = url.Values{"owner": {ownerKey}, "fought": {fought}}

	kinds, ids := ownerArrays(owners)
	find := db.ListPastFleetsParams{
		OwnerKinds: kinds, OwnerIds: ids, CharacterIds: v.characterIDs(), IncludeFlown: !only, EndedBefore: now,
	}
	for _, id := range find.CharacterIds {
		view.ViewerChars[id] = true
	}
	recent := find
	recent.Since, recent.BeforeAt = now.AddDate(0, 0, -fleetHistoryDays), now
	flown, _ := app.pastFleets(ctx, v, recent, fleetHistoryMost)
	if v.UserID != 0 {
		app.fillFleetAttendance(ctx, view, flown, owners, now)
	}
	fillFleetFigures(view, flown, now, func(fought string) string { return href(view.Query, fought, "") })

	var paged bool
	find.BeforeAt, find.BeforeID, paged = parseKillmailCursor(q)
	find.Needle, find.Fought = view.Query, view.Fought
	if paged {
		view.Newest = href(view.Query, fought, "")
	}
	rows, more := app.pastFleets(ctx, v, find, fleetHistoryShown)
	if more {
		last := rows[len(rows)-1].Op
		view.Older = href(view.Query, fought, fmt.Sprintf("%d.%d", last.StartsAt.Unix(), last.ID))
	}
	kills := app.newKillNames(ctx)
	for _, f := range rows {
		owner := opOwner(f.Op)
		if _, known := names[owner.Key()]; !known {
			names[owner.Key()] = app.OwnerName(ctx, owner)
		}
		view.Rows = append(view.Rows, pastFleetRowOf(f, names[owner.Key()], kills))
	}
}

// pastFleet is a past fleet the viewer can see. Open says they may also
// know how it went and who flew; without it the row carries neither.
// Report says there is a report to open.
type pastFleet struct {
	db.ListPastFleetsRow
	Open, Report bool
}

// pastFleets lists the viewer's next past fleets, up to limit, and says
// whether more follow. The query does not know who may see a fleet, so
// this reads on past the ones that stay hidden, and counts only fleets
// the viewer can see.
func (app *Application) pastFleets(ctx context.Context, v fleetViewer, find db.ListPastFleetsParams, limit int) (seen []pastFleet, more bool) {
	find.RowLimit = int32(limit + 1)
	for range fleetHistoryReads {
		rows, err := app.queries.ListPastFleets(ctx, find)
		if err != nil {
			logging.Errorf("fleets: past fleets: %v", err)
			return seen, false
		}
		ops := make([]db.Op, len(rows))
		for i, row := range rows {
			ops[i] = row.Op
		}
		facts := app.fleetFactsFor(ctx, v, ops)
		for _, row := range rows {
			f, ok := v.pastFleet(row, facts[row.Op.ID])
			if !ok || !f.found(find) {
				continue
			}
			if len(seen) == limit {
				return seen, true
			}
			seen = append(seen, f)
		}
		if len(rows) <= limit {
			break
		}
		last := rows[limit].Op
		find.BeforeAt, find.BeforeID = last.StartsAt, last.ID
	}
	return seen, false
}

// pastFleet is what the viewer may know of a fleet that is over, and
// false when they cannot see it at all.
func (v fleetViewer) pastFleet(row db.ListPastFleetsRow, facts fleetFacts) (pastFleet, bool) {
	facts.ViaToken = false
	f := pastFleet{ListPastFleetsRow: row, Open: v.opensReport(row.Op, facts, row.Flew)}
	if !f.Open && !v.access(row.Op, facts).View {
		return f, false
	}
	if !f.Open {
		f.Pilots = 0
	}
	f.Report = f.Open && row.Battles > 0 && !row.Op.CancelledAt.Valid
	if !f.Report {
		f.Battles, f.Kills, f.Losses, f.IskDestroyed, f.IskLost, f.Logs, f.SystemIds = 0, 0, 0, 0, 0, 0, nil
	}
	return f, true
}

// found says whether a search may show the fleet. The query also matches
// battles and their systems, which would give away a result the viewer
// may not see, so a fleet without a report is found by its title alone.
func (f pastFleet) found(find db.ListPastFleetsParams) bool {
	return f.Report || (!find.Fought && strings.Contains(strings.ToLower(f.Op.Title), strings.ToLower(find.Needle)))
}

func pastFleetRowOf(f pastFleet, owner string, kills *killNames) pastFleetRow {
	out := pastFleetRow{
		Href: module.OpURL(f.Op.ID), Title: f.Op.Title, Sub: fleetRowSub(f.Op, owner), At: f.Op.StartsAt.UTC(),
		Cancelled: f.Op.CancelledAt.Valid, Battles: f.Battles, Pilots: f.Pilots, SignedUp: f.Op.ComingCount + f.Op.MaybeCount,
		Kills: f.Kills, Losses: f.Losses, Logs: f.Logs, DestroyedN: f.IskDestroyed, LostN: f.IskLost,
	}
	if f.Report {
		out.Href = fleetReportPath(f.Op.ID)
	}
	if f.IskDestroyed > 0 {
		out.Destroyed = humanize.ISKCompact(f.IskDestroyed)
	}
	if f.IskLost > 0 {
		out.Lost = humanize.ISKCompact(f.IskLost)
	}
	seen := map[int64]bool{}
	for _, id := range f.SystemIds {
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
	return out
}

// fillFleetFigures sums up the last 90 days: the split card, the ISK by
// week and the pilots each day of the week brings. byBattle is the address
// that lists only fleets with a battle, or all of them.
func fillFleetFigures(view *fleetHistoryView, flown []pastFleet, now time.Time, byBattle func(fought string) string) {
	var fleets, fought, seats, counted int
	var kills, losses int32
	var destroyed, lost float64
	flow := module.NewISKFlow(now, fleetHistoryWeeks, 7)
	days := make([]fleetDay, 7)
	for _, f := range flown {
		if f.Op.CancelledAt.Valid {
			continue
		}
		fleets++
		if f.Pilots > 0 {
			counted++
			seats += int(f.Pilots)
			day := &days[(int(f.Op.StartsAt.UTC().Weekday())+6)%7] // Monday first
			day.Fleets++
			day.Pilots += int(f.Pilots)
		}
		if f.Report {
			fought++
			kills, losses = kills+f.Kills, losses+f.Losses
			destroyed, lost = destroyed+f.IskDestroyed, lost+f.IskLost
			flow.Add(f.Op.StartsAt, f.IskDestroyed, f.IskLost)
		}
	}
	if fleets == 0 {
		return
	}
	pilots := figureTile{Label: "Pilots to a fleet", Value: "0", Sub: "no attendance recorded"}
	if counted > 0 {
		pilots.Value, pilots.Sub = strconv.Itoa((seats+counted/2)/counted), "on average"
	}
	if view.PilotCount > 0 {
		pilots.Sub = humanize.Plural(view.PilotCount, "pilot") + " flew in all"
	}
	lostSub := fmt.Sprintf("%d losses", losses)
	if losses == 1 {
		lostSub = "1 loss"
	}
	if destroyed+lost > 0 {
		lostSub += fmt.Sprintf(", %.0f%% ISK efficiency", destroyed/(destroyed+lost)*100)
	}
	view.Tiles = []figureTile{
		{Label: "Fleets, 90 days", Value: strconv.Itoa(fleets), Sub: humanize.Plural((fleets*7+fleetHistoryDays/2)/fleetHistoryDays, "fleet") + " a week"},
		figureTile{Label: "With a battle", Value: strconv.Itoa(fought), Sub: "press to list only these"}.filters(map[bool]string{true: "1"}[view.Fought], "1", byBattle),
		pilots,
		{Label: "ISK destroyed", Value: humanize.ISKCompact(destroyed), Sub: humanize.Plural(int(kills), "kill")},
		{Label: "ISK lost", Value: humanize.ISKCompact(lost), Sub: lostSub},
	}
	view.Flow = flow.Drawn()

	most := 0
	for i := range days {
		d := &days[i]
		d.Name = time.Weekday((i + 1) % 7).String()[:3]
		if d.Fleets > 0 {
			d.Pilots = (d.Pilots + d.Fleets/2) / d.Fleets
		}
		most = max(most, d.Pilots)
	}
	if most == 0 {
		return
	}
	for i := range days {
		days[i].Share = float64(days[i].Pilots) / float64(most) * 100
	}
	view.Days = days
}

// fillFleetAttendance lists who flew the groups' fleets in the last 90
// days, each with the weeks they flew in. A fleet counts once its reading
// is over, so this does not show who is in a running one.
func (app *Application) fillFleetAttendance(ctx context.Context, view *fleetHistoryView, flown []pastFleet, owners []standing.Owner, now time.Time) {
	var ops []int64
	for _, f := range flown {
		if f.Open && !f.Op.CancelledAt.Valid && standing.Includes(owners, opOwner(f.Op)) && module.OpEnd(f.Op).Add(opCaptureTail).Before(now) {
			ops = append(ops, f.Op.ID)
		}
	}
	if len(ops) == 0 {
		return
	}
	rows, err := app.queries.ListOpsAttendance(ctx, ops)
	if err != nil {
		logging.Errorf("fleets: attendance: %v", err)
		return
	}
	first := now.Truncate(24*time.Hour).AddDate(0, 0, 1-7*fleetHistoryWeeks)
	recent := now.AddDate(0, 0, -fleetHistoryRecent)
	for _, row := range rows {
		view.PilotCount = int(row.Pilots)
		out := fleetPilotRow{
			CharacterID: row.CharacterID, Name: app.DisplayCharacter(ctx, row.CharacterID),
			Total: len(row.Flown), Last: row.Flown[0].UTC(), LastDay: row.Flown[0].UTC().Format("Jan 2"),
		}
		var weeks [fleetHistoryWeeks]int
		for _, at := range row.Flown {
			if !at.Before(recent) {
				out.Recent++
			}
			if !at.Before(first) {
				weeks[int(at.Sub(first)/(7*24*time.Hour))]++
			}
		}
		for i, n := range weeks {
			if n > 0 {
				day := first.AddDate(0, 0, 7*i)
				out.Weeks = append(out.Weeks, fleetWeek{X: i * fleetWeekStep, Weight: min(n, 3),
					Title: fmt.Sprintf("%s to %s: %s", day.Format("Jan 2"), day.AddDate(0, 0, 6).Format("Jan 2"), humanize.Plural(n, "fleet"))})
			}
		}
		view.Pilots = append(view.Pilots, out)
	}
}
