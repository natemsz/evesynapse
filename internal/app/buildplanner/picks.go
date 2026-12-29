package buildplanner

import (
	"context"
	"fmt"
	"net/url"
	"time"

	"evesynapse/internal/app/chainmap"
	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

// keepBuildSlotDays works out what a slot earns on every blueprint, once
// a day.
func keepBuildSlotDays(ctx context.Context, deps module.Deps) {
	chainmap.KeepSlotDays(ctx, deps.DB(), false, func(now time.Time) error {
		return deps.DB().StoreBuildSlotDays(ctx, db.StoreBuildSlotDaysParams{RegionID: plannerForgeRegionID, ComputedAt: now})
	})
}

// picks is what an empty planner offers: the account's pinned blueprints,
// and its own that earn the most, or with none the ones for sale that do.
func (app *planner) picks(ctx context.Context, q url.Values) []*chainmap.PickList {
	userID := app.deps.UserID(ctx)
	reader := app.reader(ctx, q)
	note := "What one job slot earns in a day in The Forge, after your sales tax and broker fee and with your industry skills. Materials and job fees are for a rigged null security Sotiyo. Worked out once a day."
	top := &chainmap.PickList{}
	if userID != 0 {
		top = reader.Top(ctx, app.queries, false, userID, &chainmap.PickList{Title: "Your most profitable blueprints", Note: note}, planHref)
	} else {
		note = "What one job slot earns in a day in The Forge, after sales tax and broker fee, with every skill at V. Materials and job fees are for a rigged null security Sotiyo. Worked out once a day."
	}
	if len(top.Rows) == 0 {
		top = reader.Top(ctx, app.queries, false, 0, &chainmap.PickList{Title: "Most profitable to build", Note: note}, planHref)
	}
	return []*chainmap.PickList{chainmap.Pinned(ctx, app.queries, userID, false, planHref), top}
}

// reader is the acting pilot's fees and industry skills, every skill at V
// for a reader who is not signed in.
func (app *planner) reader(ctx context.Context, q url.Values) chainmap.Reader {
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
	r := chainmap.Reader{TimeFactor: factor}
	if station, ok := app.deps.MarketHubStation(plannerForgeRegionID); ok {
		broker, salesTax, _ := app.deps.TradePricer(ctx, q, "/planner/").Rates(ctx, station)
		r.Fees = broker + salesTax
	}
	return r
}

// planHref plans a build of the item.
func planHref(typeID int64) string { return fmt.Sprintf("/planner/?product=%d", typeID) }
