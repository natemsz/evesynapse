package buildplanner

import (
	"context"
	"evesynapse/internal/app/industryfac"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"evesynapse/internal/app/chainmap"
	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

const screenPath = "/planner/screener/"

func handleScreen(deps module.Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		q := r.URL.Query()
		app := newPlanner(deps)
		v := app.screen(ctx, q, true)
		v.Load(ctx, deps, q, screenPath, buildLink(v.A.Hub))
		data := &PageData{ShellData: deps.PageShell(ctx), Screener: v}
		deps.Render(ctx, w, http.StatusOK, "blueprint_screener.html", data)
	}
}

func buildLink(hub int64) func(db.ScreenIndustryRow) string {
	return func(r db.ScreenIndustryRow) string {
		return fmt.Sprintf("%s&market=%d&me_%d=%d&te_%d=%d", planHref(r.RTypeID), hub, r.RBp, r.RActualMe, r.RBp, r.RActualTe)
	}
}

func (app *planner) picks(ctx context.Context, q url.Values) []*chainmap.PickList {
	v := app.screen(ctx, url.Values{"region": {q.Get("market")}}, false)
	a := v.A
	link := buildLink(a.Hub)
	top := &chainmap.PickList{}
	if a.Account > 0 {
		a.Owned = true
		top = chainmap.Top(ctx, app.queries, a, "Your most profitable blueprints", v.Region+" · Actual ME/TE · Signed-in pilot’s skills · No structure bonuses · Copies capped at runs left · Before blueprint costs", link)
	}
	if len(top.Rows) == 0 {
		a.Owned = false
		a.Sourcing = "standard"
		top = chainmap.Top(ctx, app.queries, a, "Most profitable to build", v.Region+" · Market or invention · ME 5 / TE 10 · No structure bonuses · ISK after fees before blueprint costs", link)
	}
	return []*chainmap.PickList{chainmap.Pinned(ctx, app.queries, a.Account, false, func(id int64) string { return fmt.Sprintf("%s&market=%d", planHref(id), a.Hub) }), top}
}

func (app *planner) screen(ctx context.Context, q url.Values, showOptions bool) *chainmap.Screen {
	pilot, data := &allVPilot, plannerScopeData{}
	if app.deps.UserID(ctx) != 0 {
		pilot = &db.Character{CharacterID: app.deps.SessionCharacterID(ctx)}
		var skills esi.Skills
		if app.deps.LoadSnapshot(ctx, pilot.CharacterID, esi.SnapSkills, &skills) {
			trained := make(map[int64]int, len(skills.Skills))
			for _, s := range skills.Skills {
				trained[s.SkillID] = s.TrainedSkillLevel
			}
			data.Skills = map[int64]map[int64]int{pilot.CharacterID: trained}
		}
	}
	factor, _ := planTimeFactor("", app.planTimeSkills(ctx), data, pilot)

	b := chainmap.Basis{Region: plannerForgeRegionID, Time: factor, Skills: "All skills at V", In: q.Get("in"), Out: q.Get("out")}
	if app.deps.UserID(ctx) > 0 {
		b.Skills = "Signed-in pilot’s industry skills"
		if !data.hasSkills(pilot) {
			b.Skills = "Full job times (skills unavailable)"
		}
	}
	if id, err := strconv.ParseInt(q.Get("region"), 10, 64); err == nil {
		if _, ok := app.deps.MarketHubStation(id); ok {
			b.Region = id
		}
	}
	if station, ok := app.deps.MarketHubStation(b.Region); ok {
		b.Broker, b.SalesTax, b.Estimated = app.deps.TradePricer(ctx, q, screenPath).Rates(ctx, station)
	}
	var options []industryfac.Option
	if showOptions {
		options = industryfac.Complexes(ctx, app.deps, app.deps.UserID(ctx), nil)
	}
	return chainmap.Settings(ctx, app.deps, q, b, options)
}

// planHref plans a build of the item.
func planHref(typeID int64) string { return fmt.Sprintf("/planner/?product=%d", typeID) }
