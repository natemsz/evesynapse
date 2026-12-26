package buildplanner

import (
	"fmt"
	"net/http"
	"time"

	"evesynapse/internal/app/module"
	"evesynapse/internal/buildplan"
	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
)

// servePlannerCSV writes the full build as a CSV download: every part of
// the tree, then the shopping list.
func (app *planner) servePlannerCSV(w http.ResponseWriter, plan *planView) {
	header := []string{"Item", "Per run", "Need", "Have", "From another job", "To buy", "Build", "ME/TE", "Time", "Unit price", "Buy cost", "Buy vs build"}
	var rows [][]string
	buildplan.Walk(plan.root, func(n *buildplan.Node) { rows = append(rows, csvRow(n, plan.nameOf(n.TypeID))) })
	if list := plan.Meta.Full.Shopping; len(list) > 0 {
		rows = append(rows, []string{}, []string{"Shopping list", "Qty", "Unit price", "Line cost"})
		for _, line := range list {
			row := []string{line.Name, esi.FormatInt(line.Qty), "no price data", ""}
			if line.Known {
				row[2], row[3] = module.ISK(float64(line.Unit)/100), module.ISK(float64(line.Cost)/100)
			}
			rows = append(rows, row)
		}
	}
	app.deps.ServeCSV(w, "build-plan", header, rows)
}

// csvRow is one part of the plan.
func csvRow(n *buildplan.Node, name string) []string {
	var perRun, have, spare, toBuy, build, research, took, unitPrice, cost, saves string
	if n.BasePerRun > 0 {
		perRun = "×" + esi.FormatInt(n.BasePerRun)
	}
	if n.Have > 0 {
		have = esi.FormatInt(n.Have)
	}
	if n.Spare > 0 {
		spare = esi.FormatInt(n.Spare)
	}
	switch {
	case n.Blueprint != nil:
		build = runsLine(n.Runs, n.Jobs) + " → " + esi.FormatInt(n.ProducedQty)
		research = researchLine(n)
		took = humanize.Duration(time.Duration(n.TimeSeconds) * time.Second)
		cost = "partial"
		if n.CostComplete {
			cost = module.ISK(n.LineCost)
		}
		if isk, known := n.Saves(); known {
			switch {
			case isk > 0:
				saves = "Build saves " + module.ISK(isk)
			case isk < 0:
				saves = "Buy saves " + module.ISK(-isk)
			default:
				saves = "Even"
			}
		}
	case n.Shortfall > 0:
		toBuy, unitPrice = esi.FormatInt(n.Shortfall), "no price data"
		if n.PriceKnown {
			unitPrice, cost = module.ISK(n.UnitPrice), module.ISK(n.LineCost)
		}
	}
	return []string{name, perRun, esi.FormatInt(n.RequiredQty), have, spare, toBuy, build, research, took, unitPrice, cost, saves}
}

// researchFrom says where a blueprint's ME or TE comes from (plan.js
// has the same words).
var researchFrom = map[string]string{"owned": "owned blueprint", "override": "set by you", "assumed": "not owned"}

// researchLine writes a job's ME and TE and where they come from, once
// when it is the same for both.
func researchLine(n *buildplan.Node) string {
	if n.Blueprint.Reaction {
		return "Reaction formula"
	}
	me, te := fmt.Sprintf("ME %d%%", n.ME), fmt.Sprintf("TE %d%% (%s)", n.TE, researchFrom[n.TESource])
	if n.MESource != n.TESource {
		me += " (" + researchFrom[n.MESource] + ")"
	}
	return me + " · " + te
}
