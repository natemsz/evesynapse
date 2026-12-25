package chainmap

import (
	"strconv"

	"evesynapse/internal/humanize"
)

// Breakdown is the pop-up behind a planner's margin tile: where the
// revenue goes, the figures line by line, and the same plan under other
// choices. Both planners fill one in for the "profit-breakdown" template.
type Breakdown struct {
	Scope string // what the figures cover
	Bars  []BreakdownBar
	Lines []BreakdownLine
	Notes []string // what is not known
	Cases BreakdownCases
}

// BreakdownBar is one part of the bar: a cost or the profit, as a share
// of whichever is larger, the revenue or the costs.
type BreakdownBar struct {
	Label, Value, Pct string
	W                 string // width in percent
	Kind              string // in, fee, haul, tax or profit: the color
}

// BreakdownLine is one figure. A Profit takes the color of its sign, and
// the Total is the one the tile shows.
type BreakdownLine struct {
	Label, Value  string
	Profit, Total bool
}

// BreakdownCases compares the plan with other ways to sell or build it.
type BreakdownCases struct {
	Title string
	Heads []string
	Rows  []BreakdownCase
}

// BreakdownCase is one of them. Figures fills the columns between its
// name and its profit; On marks the one the page shows.
type BreakdownCase struct {
	Label, Note    string
	Figures        []string
	Profit, Margin string
	On             bool
}

// Cost is one part of what a plan costs, in ISK.
type Cost struct {
	Label  string
	Amount float64
	Kind   string
}

// Bars divides the revenue over the costs and what is left.
func Bars(revenue float64, costs ...Cost) []BreakdownBar {
	left := revenue
	for _, c := range costs {
		left -= c.Amount
	}
	whole := max(revenue, revenue-left)
	var bars []BreakdownBar
	for _, c := range append(costs, Cost{"Net profit", left, "profit"}) {
		if c.Amount <= 0 {
			continue
		}
		share := c.Amount / whole * 100
		bars = append(bars, BreakdownBar{
			Label: c.Label, Value: humanize.ISKCompact(c.Amount), Kind: c.Kind,
			Pct: strconv.FormatFloat(share, 'f', 1, 64) + "%",
			W:   strconv.FormatFloat(share, 'f', 2, 64),
		})
	}
	return bars
}
