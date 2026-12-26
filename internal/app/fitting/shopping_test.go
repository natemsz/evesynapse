package fitting

import (
	"testing"

	"evesynapse/internal/app/module"
	"evesynapse/internal/esi"
	"evesynapse/internal/pricing"
)

// A shopping list that counts what is not free to use, or sends the reader
// to a hub that does not sell the item, costs ISK without looking wrong.
func TestShoppingCountsOnlyWhatLiesInAHangar(t *testing.T) {
	loose := map[int64]int64{}
	addLoose(loose, []esi.Asset{
		{ItemID: 1, TypeID: 587, Quantity: 1, LocationID: 60003760, LocationFlag: "Hangar"}, // a Rifter in use
		{ItemID: 2, TypeID: 484, Quantity: 1, LocationID: 1, LocationFlag: "HiSlot0"},
		{ItemID: 3, TypeID: 484, Quantity: 2, LocationID: 1, LocationFlag: "Cargo"},
		{ItemID: 4, TypeID: 484, Quantity: 1, LocationID: 60003760, LocationFlag: "AssetSafety"},
		{ItemID: 5, TypeID: 484, Quantity: 3, LocationID: 60003760, LocationFlag: "Hangar"},
		{ItemID: 6, TypeID: 484, Quantity: 4, LocationID: 7, LocationFlag: "Unlocked"},
		{ItemID: 8, TypeID: 587, Quantity: 2, LocationID: 60003760, LocationFlag: "Hangar"}, // packaged hulls
	})
	if loose[484] != 7 || loose[587] != 2 {
		t.Errorf("counted %v, want 7 guns and 2 hulls", loose)
	}
}

func TestShoppingSplitsOnlyBetweenHubsThatSell(t *testing.T) {
	line := func(cost float64, filled int64) module.AppraisedLine {
		return module.AppraisedLine{Priced: true, LineValue: cost, UnitPrice: cost, Walk: pricing.BookWalkResult{FilledQty: filled}}
	}
	need := func(name string, qty int64) fitNeed {
		n := fitNeed{name: name}
		n.TypeID, n.Quantity = int64(len(name)), qty
		return n
	}
	needs := []fitNeed{need("Hull", 1), need("Rounds", 100)}
	hubs := []hubPrices{
		{RegionOption: module.RegionOption{ID: 1, Name: "Jita"}, lines: []module.AppraisedLine{line(10, 1), line(5, 100)}, total: 15},
		{RegionOption: module.RegionOption{ID: 2, Name: "Rens"}, lines: []module.AppraisedLine{line(12, 1), line(1, 40)}, total: 13, short: 1},
	}
	if n := cheapestFor(hubs, needs, 1); n != 0 {
		t.Errorf("the rounds go to hub %d, which cannot fill them", n)
	}
	v := &shoppingView{Hub: cheapestHubs, FitID: "1"}
	v.fill(append(needs, need("Rare module", 3)), []hubPrices{
		{RegionOption: hubs[0].RegionOption, lines: append(hubs[0].lines, line(9, 1)), total: 24, short: 1},
		{RegionOption: hubs[1].RegionOption, lines: append(hubs[1].lines, line(8, 0)), total: 21, short: 2},
	})
	if len(v.Lists) != 2 || v.Lists[0].Multibuy != "Hull\t1\nRounds\t100" || v.Lists[1].Multibuy != "" || len(v.Lists[1].Lines) != 1 {
		t.Errorf("lists = %+v, want Jita's two items and the rare one apart, with nothing to copy", v.Lists)
	}
}
