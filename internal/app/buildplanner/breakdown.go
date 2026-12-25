package buildplanner

import (
	"fmt"

	"evesynapse/internal/app/chainmap"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
)

// planCase is one scenario under the name the page gives it.
type planCase struct {
	Name   string
	Totals *planPresetTotals
}

// cases lists the plan's scenarios in the page's order, the reader's own
// last.
func (p *planPayload) cases() []planCase {
	cases := []planCase{{"Optimized", &p.Optimized}, {"Full build", &p.Full}, {"Buy components", &p.BuyComp}}
	if p.Custom != nil {
		cases = append(cases, planCase{"Your changes", p.Custom})
	}
	return cases
}

// writeBreakdowns gives every scenario its profit pop-up, written here
// once: the page shows the first, and plan.js the one picked.
func (app *planner) writeBreakdowns(p *planPayload) {
	for _, c := range p.cases() {
		html, err := app.deps.ExecuteFragment("planner.html", "profit-breakdown-body", planBreakdown(p, c.Totals))
		if err != nil {
			logging.Errorf("planner: profit breakdown of product %d: %v", p.Product, err)
		}
		c.Totals.Breakdown = html
	}
}

// planBreakdown is one scenario's profit pop-up. What is not known stays
// unknown, and a note says why.
func planBreakdown(p *planPayload, on *planPresetTotals) chainmap.Breakdown {
	figure := func(cents int64, known bool) string {
		if !known {
			return "not known"
		}
		return isk(float64(cents) / 100)
	}
	b := chainmap.Breakdown{Scope: "The whole plan, before broker fees and sales tax."}
	if on.UsesStock {
		b.Scope += " What you own counts as free."
	}
	b.Lines = []chainmap.BreakdownLine{
		{Label: "Market value", Value: figure(on.Value, on.Known)},
		{Label: "Materials to buy", Value: figure(on.Materials, on.Complete)},
		{Label: "Job fees", Value: figure(on.Fees, on.FeesKnown)},
	}
	if on.Complete && on.Value > 0 {
		// The margin and the profit per run follow the profit after job
		// fees, or the one before them while a fee is not known.
		profit, label := on.Value-on.Materials, "Profit before job fees"
		if on.FeesKnown {
			b.Lines = append(b.Lines, chainmap.BreakdownLine{Label: label, Value: figure(profit, true), Profit: true})
			b.Bars = chainmap.Bars(float64(on.Value)/100,
				chainmap.Cost{Label: "Materials", Amount: float64(on.Materials) / 100, Kind: "in"},
				chainmap.Cost{Label: "Job fees", Amount: float64(on.Fees) / 100, Kind: "fee"})
			profit, label = profit-on.Fees, "Profit after job fees"
		}
		b.Lines = append(b.Lines, chainmap.BreakdownLine{
			Label: fmt.Sprintf("%s (%.1f%% of market value)", label, float64(profit)/float64(on.Value)*100),
			Value: figure(profit, true), Profit: true, Total: true,
		})
		if runs := p.Root.Runs; runs > 1 {
			b.Lines = append(b.Lines, chainmap.BreakdownLine{Label: "Profit per run", Value: isk(float64(profit) / 100 / float64(runs)), Profit: true})
		}
	}
	if !on.Complete {
		b.Notes = append(b.Notes, "Prices incomplete: "+countOf(int64(on.Unpriced), "item")+" to buy with no price yet, so a profit would be a guess.")
	}
	if !on.Known {
		b.Notes = append(b.Notes, "The finished item has no market price yet.")
	}

	short := func(cents int64, known bool) string {
		if !known {
			return "—"
		}
		return humanize.ISKCompact(float64(cents) / 100)
	}
	b.Cases = chainmap.BreakdownCases{Title: "Build scenarios", Heads: []string{"Scenario", "Materials", "Job fees", "Profit", "Margin"}}
	for _, c := range p.cases() {
		t, margin := c.Totals, "—"
		if t.ProfKnown {
			margin = fmt.Sprintf("%.1f%%", t.MarginPct)
		}
		b.Cases.Rows = append(b.Cases.Rows, chainmap.BreakdownCase{
			Label: c.Name, Figures: []string{short(t.Materials, t.Complete), short(t.Fees, t.FeesKnown)},
			Profit: short(t.Profit, t.ProfKnown), Margin: margin, On: t == on,
		})
	}
	return b
}
