package reactions

import (
	"context"
	"evesynapse/internal/app/chainmap"
	db "evesynapse/internal/db/sqlc"
)

func (p *pageCtx) picks(ctx context.Context) []*chainmap.PickList {
	v := p.screen(ctx)
	return []*chainmap.PickList{
		chainmap.Pinned(ctx, p.deps.DB(), p.userID, true, p.startHref),
		chainmap.Top(ctx, p.deps.DB(), v.A, "Most profitable reactions", v.Region+" · "+v.Summary+" · ISK after fees with all inputs bought", func(r db.ScreenIndustryRow) string { return p.startHref(r.RTypeID) }),
	}
}
