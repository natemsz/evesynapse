package reactions

import (
	"context"
	"net/url"
	"time"

	"evesynapse/internal/app/chainmap"
	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/reactionplan"
)

// keepReactionSlotDays works out what a slot earns on every reaction
// whose slot-day sells within a week, once a day: the Screener's figures
// for a signed-out reader, at full job times.
func keepReactionSlotDays(ctx context.Context, deps module.Deps) {
	chainmap.KeepSlotDays(ctx, deps.DB(), true, func(now time.Time) error {
		rows := db.StoreReactionSlotDaysParams{ComputedAt: now}
		for _, r := range newPageCtx(ctx, deps, url.Values{"rx": {"0"}}, screenerPath).screenRows(ctx) {
			if r.Priced && r.Sellable {
				rows.TypeIds, rows.Sells, rows.Costs = append(rows.TypeIds, r.TypeID), append(rows.Sells, r.sellsDay), append(rows.Costs, r.costsDay)
			}
		}
		return deps.DB().StoreReactionSlotDays(ctx, rows)
	})
}

// picks is what an empty planner offers: the account's pinned formulas
// and the reactions that earn the most.
func (p *pageCtx) picks(ctx context.Context) []*chainmap.PickList {
	reader := chainmap.Reader{Fees: p.broker + p.salesTax, TimeFactor: reactionplan.SkillTimeFactor(p.Level)}
	return []*chainmap.PickList{
		chainmap.Pinned(ctx, p.deps.DB(), p.userID, true, p.startHref),
		reader.Top(ctx, p.deps.DB(), true, 0, &chainmap.PickList{
			Title: "Most profitable reactions",
			Note:  "What one slot earns in a day in The Forge with every input bought, after job fees, sales tax and broker fee. " + p.LevelNote + ". Worked out once a day.",
		}, p.startHref),
	}
}
