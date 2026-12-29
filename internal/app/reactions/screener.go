package reactions

import (
	"context"
	"evesynapse/internal/app/chainmap"
	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/reactionplan"
	"net/http"
)

func (p *pageCtx) screen(ctx context.Context) *chainmap.Screen {
	b := chainmap.Basis{Reaction: true, Region: p.RegionID, Broker: p.broker, SalesTax: p.salesTax, Estimated: p.ratesEstimated, Time: reactionplan.SkillTimeFactor(p.Level), Skills: p.LevelNote, Level: p.Level, Haul: p.Haul, In: p.InBasis, Out: p.OutBasis}
	v := chainmap.Settings(ctx, p.deps, p.q, b, p.refineries)
	v.Levels = p.Levels
	v.LevelSet = p.LevelSet
	return v
}

func handleScreener(deps module.Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		q := r.URL.Query()
		p := newPageCtx(ctx, deps, q, screenerPath)
		v := p.screen(ctx)
		v.Load(ctx, deps, q, screenerPath, func(r db.ScreenIndustryRow) string { return p.startHref(r.RTypeID) })
		data := &PageData{ShellData: deps.PageShell(ctx), Ctx: p, Screener: v}
		deps.Render(ctx, w, http.StatusOK, "reactions.html", data)
	}
}

func signedPct(v float64) string {
	s := pct(v, 1)
	if v > 0 {
		s = "+" + s
	}
	return s
}
