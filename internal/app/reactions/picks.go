package reactions

import (
	"context"
	"evesynapse/internal/app/chainmap"
	db "evesynapse/internal/db/sqlc"
)

func (p *pageCtx) picks(ctx context.Context) []*chainmap.PickList {
	v := p.screen(ctx)
	href := func(id int64) string {
		if v.FacilityKey == "none" || v.FacilityKey == "custom" {
			return p.link(plannerPath, planParams, map[string]string{"target": itoa(id), "fac": ""})
		}
		return p.link(plannerPath, planParams, map[string]string{"target": itoa(id), "fac": v.FacilityKey})
	}
	return []*chainmap.PickList{
		chainmap.Pinned(ctx, p.deps.DB(), p.userID, true, href),
		chainmap.Top(ctx, p.deps.DB(), v.A, "Most profitable reactions", v.Region+" · "+v.Summary+" · ISK after fees with all inputs bought, before formula costs", func(r db.ScreenIndustryRow) string { return href(r.RTypeID) }),
	}
}
