package contracts

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"sort"
	"strings"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

// rowLead is a contract's contents the way the new style's results row
// reads them: the one item the contract is about, with its picture, and
// the rest on a line. The item is the offered line worth the most at the
// stored appraisal, or the first wanted line when nothing is offered.
type rowLead struct {
	Name string
	Qty  string // "" for a single one
	Note string // a blueprint's facts, "BPC, 10 runs, ME 10% / TE 20%"
	Icon string
	// Wanted: nothing is offered, so the lead is what the issuer wants.
	Wanted bool
	Rest   string // the next lines, "Ward Console, Arkonor ×40"
	More   int    // lines in neither the lead nor Rest
	Asks   string // what the issuer wants besides the price, "PLEX ×1,100"
	// AsksMore counts the wanted lines past the ones Asks names.
	AsksMore int
	// Total is everything the buyer hands over, the ask plus the priced
	// wanted items; "" when nothing is wanted or a wanted line has no
	// price. The spread is the cost to buy less this figure.
	Total, TotalTitle string
	// Gap says the spread as a share of the cost to buy, "36% below cost".
	Gap string
	// To is where a courier contract is delivered; PerM3 its reward per
	// cubic meter.
	To    module.PlaceRef
	PerM3 string
}

// noteSpread records what the buyer hands over against the cost to buy.
func (l *rowLead) noteSpread(cost, offered float64, wants bool) {
	if wants {
		l.Total, l.TotalTitle = formatShortISK(cost), formatFullISK(cost)
	}
	if offered <= 0 {
		return
	}
	switch pct := int(math.Round((offered - cost) / offered * 100)); {
	case pct > 0:
		l.Gap = fmt.Sprintf("%d%% below cost", pct)
	case pct < 0 && pct > -1000:
		l.Gap = fmt.Sprintf("%d%% above cost", -pct)
	case pct < 0:
		l.Gap = "far above cost"
	default:
		l.Gap = "about the cost"
	}
}

const (
	leadRestLines = 3
	leadAskLines  = 2
)

// leadFor shapes a row's contents. lines are the row's items with their
// display lines, in the order searchRow walked them.
func (app *mod) leadFor(ctx context.Context, memo map[int64]module.PlaceRef, row db.SearchPublicContractsRow, items []db.PubContractItem, names map[int64]string) *rowLead {
	out := &rowLead{}
	if row.Type == "courier" {
		if row.Volume > 0 {
			out.PerM3 = esi.FormatInt(int64(row.Reward/row.Volume + 0.5))
		}
		if row.EndLocationID > 0 {
			out.To = app.deps.LinkPlaceMemo(ctx, memo, row.EndLocationID, app.deps.EconLocationTitle(ctx, row.EndLocationID))
		}
		return out
	}
	var offered, wanted []db.PubContractItem
	for _, it := range items {
		if it.IsIncluded {
			offered = append(offered, it)
		} else {
			wanted = append(wanted, it)
		}
	}
	offered, wanted = mergeStacks(offered), mergeStacks(wanted)
	sort.SliceStable(offered, func(i, j int) bool { return offered[i].LineValue.Float64 > offered[j].LineValue.Float64 })
	if len(offered) == 0 {
		offered, wanted, out.Wanted = wanted, nil, true
	}
	if len(offered) == 0 {
		return out
	}
	lead := offered[0]
	out.Name = names[lead.TypeID]
	if lead.Quantity > 1 {
		out.Qty = esi.FormatInt(lead.Quantity)
	}
	category := int64(0)
	if lead.MaterialEfficiency.Valid {
		category = BlueprintCategoryID
	}
	out.Note = leadBlueprint(lead, true)
	out.Icon = TypeCategoryIconURL(lead.TypeID, category, 64)

	out.Rest, out.More = lineList(offered[1:], names, leadRestLines)
	out.Asks, out.AsksMore = lineList(wanted, names, leadAskLines)
	return out
}

// mergeStacks adds up the lines that are the same thing, so three
// loose rigs read "×3" and not as three lines. A blueprint matches on
// its runs and research too, and abyssal modules never match: each has
// a roll of its own.
func mergeStacks(items []db.PubContractItem) []db.PubContractItem {
	type stack struct {
		typeID       int64
		copied       bool
		runs, me, te sql.NullInt64
	}
	at := make(map[stack]int, len(items))
	out := make([]db.PubContractItem, 0, len(items))
	for _, it := range items {
		k := stack{it.TypeID, it.IsBlueprintCopy, it.Runs, it.MaterialEfficiency, it.TimeEfficiency}
		i, seen := at[k]
		if !seen || it.PriceTier == module.AppraisalTierAbyssal {
			at[k] = len(out)
			out = append(out, it)
			continue
		}
		out[i].Quantity += it.Quantity
		if it.LineValue.Valid {
			out[i].LineValue.Float64 += it.LineValue.Float64
			out[i].LineValue.Valid = true
		}
	}
	return out
}

// lineList names the first limit lines and counts the rest.
func lineList(items []db.PubContractItem, names map[int64]string, limit int) (string, int) {
	parts := make([]string, 0, limit)
	for _, it := range items {
		if len(parts) == limit {
			break
		}
		part := names[it.TypeID]
		if it.Quantity > 1 {
			part += " ×" + esi.FormatInt(it.Quantity)
		}
		if note := leadBlueprint(it, false); note != "" {
			part += " (" + note + ")"
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, ", "), len(items) - len(parts)
}

// leadBlueprint is a blueprint line's facts in a few words: "BPO", or
// "BPC, 10 runs", with its research levels when asked for.
func leadBlueprint(it db.PubContractItem, research bool) string {
	if !it.MaterialEfficiency.Valid {
		return ""
	}
	parts := []string{"BPO"}
	if it.IsBlueprintCopy {
		parts[0] = "BPC"
		if it.Runs.Valid && it.Runs.Int64 == 1 {
			parts = append(parts, "1 run")
		} else if it.Runs.Valid && it.Runs.Int64 > 0 {
			parts = append(parts, esi.FormatInt(it.Runs.Int64)+" runs")
		}
	}
	if research {
		parts = append(parts, fmt.Sprintf("ME %d%% / TE %d%%", it.MaterialEfficiency.Int64, it.TimeEfficiency.Int64))
	}
	return strings.Join(parts, ", ")
}
