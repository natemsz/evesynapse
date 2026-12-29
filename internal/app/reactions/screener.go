package reactions

import (
	"context"
	"evesynapse/internal/app/chainmap"
	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/reactionplan"
	"net/http"
	"net/url"
)

func (p *pageCtx) screen(ctx context.Context) *chainmap.Screen {
	b := chainmap.Basis{Reaction: true, Region: p.RegionID, Broker: p.broker, SalesTax: p.salesTax, Estimated: p.ratesEstimated, Time: reactionplan.SkillTimeFactor(p.Level), Skills: p.LevelNote, Level: p.Level, Haul: p.Haul, In: p.InBasis, Out: p.OutBasis}
	q := p.q
	if !q.Has("fac") && p.prefs.ScreenStructure != "" {
		saved, _ := url.ParseQuery(p.prefs.ScreenStructure)
		q = make(url.Values, len(p.q)+len(saved))
		for k, values := range p.q {
			q[k] = values
		}
		for _, k := range []string{"fac", "hull", "merig", "terig", "band", "tax", "sci"} {
			if saved.Has(k) {
				q.Set(k, saved.Get(k))
			}
		}
	}
	v := chainmap.Settings(ctx, p.deps, q, b, p.refineries)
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
		p.screenStructure = v.StructurePrefs
		p.savePrefs(ctx, "", "", "", false, false, false)
		fac := v.FacilityKey
		if fac == "none" || fac == "custom" {
			fac = ""
		}
		v.Load(ctx, deps, q, screenerPath, func(r db.ScreenIndustryRow) string {
			// Only carry a facility the planner can actually select.
			return p.link(plannerPath, carriedParams, map[string]string{"target": itoa(r.RTypeID), "fac": fac})
		})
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
