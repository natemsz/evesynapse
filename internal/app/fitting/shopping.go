package fitting

import (
	"cmp"
	"context"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/go-chi/chi/v5"
	json "github.com/goccy/go-json"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/fitview"
	"evesynapse/internal/humanize"
	"evesynapse/internal/itemsheet"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// Fit shopping list: everything a saved fit takes, priced at each trade hub
// by walking its sell orders for the quantity.
// ---------------------------------------------------------------------------

const (
	// shoppingMost caps the fits and the loads of ammo on one list.
	shoppingMost = 1000
	// cheapestHubs, as the hub, buys each item at the hub where it costs
	// the least.
	cheapestHubs = "cheapest"
)

// shoppingView is the page.
type shoppingView struct {
	FitID, FitName string
	Ship           itemsheet.ItemRef
	Fits, Loads    int64
	Hub            string // the hub in force: a region, or cheapestHubs
	LeaveOwned     bool   // what the account has loose is left off the list
	Hubs           []shoppingHub
	Lists          []shoppingList
	LeftOff        int // items left off because the account has enough
}

// shoppingHub is what the whole list costs at one hub.
type shoppingHub struct {
	Label, Total, Exact, Sub, Href string
	On                             bool
}

// shoppingList is what to buy at one hub.
type shoppingList struct {
	Hub, Region string
	Total       string
	Basket      string // the name it gets as a market basket, "" for a part of the list
	Multibuy    string
	ByContract  int // items no market sells, which Multibuy leaves out
	Lines       []shoppingLine
}

type shoppingLine struct {
	Item     itemsheet.ItemRef
	Quantity string
	Owned    string // loose in the account's hangars, "" for none
	Best     string // the lowest sell order
	Unit     string // what one costs on average, "" without a price
	Orders   int    // how many sell orders the quantity takes
	Cost     string
	Note     string        // why the price is not simply that of the orders
	Spark    template.HTML // the unit price's hover card
}

// fitNeed is one line of what a fit takes, with how much of it the account
// has loose.
type fitNeed struct {
	module.AppraisalLine
	name  string
	owned int64
}

// onMarket is whether the market sells it: blueprint copies and mutated
// modules change hands by contract only.
func (n fitNeed) onMarket() bool { return !n.BlueprintCopy && n.ItemID == 0 }

// hubPrices is the list priced at one hub, line for line.
type hubPrices struct {
	module.RegionOption
	lines []module.AppraisedLine
	total float64
	short int // lines its sell orders cannot fill
}

func (app *tool) handleFitShopping(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := &PageData{ShellData: app.deps.PageShell(ctx)}
	defer func() { app.deps.Render(ctx, w, http.StatusOK, "fit_shopping.html", data) }()

	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		data.Error = "Invalid fit ID."
		return
	}
	row, err := app.queries.GetLocalFitting(ctx, db.GetLocalFittingParams{ID: id, UserID: app.deps.UserID(ctx)})
	if err != nil {
		logging.Errorf("fit shopping: load fit %d: %v", id, err)
		data.Error = "Could not load fit."
		return
	}
	var doc fitview.FitDoc
	if err := json.Unmarshal([]byte(row.ItemsJson), &doc); err != nil {
		logging.Errorf("fit shopping: parse fit %d: %v", id, err)
		data.Error = "Could not parse fit."
		return
	}
	q := r.URL.Query()
	view := &shoppingView{
		FitID: strconv.FormatInt(id, 10), FitName: cmp.Or(row.Name, doc.Name),
		Ship: itemsheet.NewItemRef(doc.ShipTypeID, app.deps.TypeNameOrID(ctx, doc.ShipTypeID)).ItemPage(),
		Fits: atMost(q.Get("fits")), Loads: atMost(q.Get("loads")),
		Hub: cmp.Or(q.Get("hub"), strconv.FormatInt(module.TheForgeRegionID, 10)), LeaveOwned: q.Get("owned") == "0",
	}
	data.Shopping = view
	needs := app.fitNeeds(ctx, &doc, view.Fits, view.Loads)
	app.countOwned(ctx, needs)
	if view.LeaveOwned {
		all := len(needs)
		needs = slices.DeleteFunc(needs, func(n fitNeed) bool { return n.owned >= n.Quantity })
		for i := range needs {
			needs[i].Quantity -= needs[i].owned
		}
		view.LeftOff = all - len(needs)
	}
	view.fill(needs, app.priceAtHubs(ctx, needs))
	app.addSparks(ctx, view)
}

// atMost reads a count from 1 to shoppingMost, 1 when none is given.
func atMost(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return max(1, min(n, shoppingMost))
}

// fitNeeds is what fits copies of a fit take: the hull, everything on or
// in the ship, and loads full loads of the charges in its modules.
func (app *tool) fitNeeds(ctx context.Context, doc *fitview.FitDoc, fits, loads int64) []fitNeed {
	var needs []fitNeed
	add := func(ln module.AppraisalLine, qty int64) {
		if ln.TypeID <= 0 || qty <= 0 {
			return
		}
		ln.Included = true
		at := slices.IndexFunc(needs, func(n fitNeed) bool {
			ln.Quantity = n.Quantity // the same line, whatever its quantity
			return n.AppraisalLine == ln
		})
		if at < 0 {
			ln.Quantity = 0
			at, needs = len(needs), append(needs, fitNeed{AppraisalLine: ln, name: app.deps.TypeNameOrID(ctx, ln.TypeID)})
		}
		needs[at].Quantity += qty * fits
	}
	add(module.AppraisalLine{TypeID: doc.ShipTypeID}, 1)
	magazine := app.magazines(ctx, doc)
	for i := range doc.Items {
		it := &doc.Items[i]
		ln := module.AppraisalLine{TypeID: it.TypeID, ItemID: it.AbyssalItemID}
		if bp := it.Blueprint; bp != nil {
			ln.BlueprintCopy, ln.Runs, ln.MaterialEfficiency, ln.TimeEfficiency = bp.Copy, bp.Runs, bp.ME, bp.TE
		}
		add(ln, int64(it.Qty))
		if it.Cargo {
			continue
		}
		for n := range it.Qty {
			charge := doc.ChargeAt(it, n)
			add(module.AppraisalLine{TypeID: charge}, loads*magazine(it.TypeID, charge))
		}
	}
	return needs
}

// magazines returns how many of a charge a module of the fit holds, 1 when
// the static data does not say.
func (app *tool) magazines(ctx context.Context, doc *fitview.FitDoc) func(moduleID, chargeID int64) int64 {
	var ids []int64
	for _, p := range doc.LoadedChargePairs() {
		ids = append(ids, p.Weapon, p.Charge)
	}
	physics := map[int64]db.SdeTypePhysic{}
	if len(ids) > 0 {
		rows, err := app.queries.ListSDETypePhysicsByIDs(ctx, ids)
		if err != nil {
			logging.Errorf("fit shopping: magazine sizes: %v", err)
		}
		for _, row := range rows {
			physics[row.TypeID] = row
		}
	}
	return func(moduleID, chargeID int64) int64 {
		size := physics[chargeID].Volume
		if size <= 0 {
			return 1
		}
		// The slack keeps 1.0 m³ of 0.0125 m³ rounds at 80, not 79.
		return max(1, int64(physics[moduleID].Capacity/size+1e-6))
	}
}

// countOwned sets how much of each need lies loose in the hangars of the
// account's characters.
func (app *tool) countOwned(ctx context.Context, needs []fitNeed) {
	characters, err := app.queries.ListCharactersByUser(ctx, app.deps.UserID(ctx))
	if err != nil {
		logging.Errorf("fit shopping: list characters: %v", err)
		return
	}
	loose := map[int64]int64{}
	for _, ch := range characters {
		var assets []esi.Asset
		if app.deps.LoadSnapshot(ctx, ch.CharacterID, esi.SnapAssets, &assets) {
			addLoose(loose, assets)
		}
	}
	for i := range needs {
		if n := &needs[i]; n.onMarket() {
			n.owned = loose[n.TypeID]
			loose[n.TypeID] -= min(n.owned, n.Quantity)
		}
	}
}

// hangarFlags are where an asset lies in a hangar or in a container there.
// Anything else is on a character, in a ship, or out of reach in asset
// safety.
var hangarFlags = map[string]bool{"Hangar": true, "Unlocked": true, "Locked": true, "AutoFit": true, "Deliveries": true}

// addLoose adds up the assets that are free to use: in a hangar, and not a
// ship that has something fitted.
func addLoose(loose map[int64]int64, assets []esi.Asset) {
	inUse := map[int64]bool{}
	for _, a := range assets {
		if fitview.SlotFamily(a.LocationFlag) != "" {
			inUse[a.LocationID] = true
		}
	}
	for _, a := range assets {
		if a.Quantity > 0 && !a.IsBlueprintCopy && hangarFlags[a.LocationFlag] && !inUse[a.ItemID] {
			loose[a.TypeID] += a.Quantity
		}
	}
}

// priceAtHubs prices the needs at every trade hub at what it costs to buy
// there now. A type with nothing on sale falls back to the house order
// (stored estimate, labeled fallback, build cost).
func (app *tool) priceAtHubs(ctx context.Context, needs []fitNeed) []hubPrices {
	lines := make([]module.AppraisalLine, len(needs))
	for i, n := range needs {
		lines[i] = n.AppraisalLine
	}
	var hubs []hubPrices
	for _, region := range app.deps.MarketRegions() {
		priced, err := app.deps.AppraiseLinesWithBasis(ctx, lines, module.AppraisalBasis{
			RegionID: region.ID, Mode: module.AppraisalModeSell, Percent: 100, CostToBuy: true,
		})
		if err != nil {
			logging.Errorf("fit shopping: prices in %s: %v", region.Name, err)
			continue
		}
		hub := hubPrices{RegionOption: region, lines: priced.Lines}
		for i, ln := range hub.lines {
			hub.total += ln.LineValue
			if needs[i].onMarket() && !hub.sells(needs, i) {
				hub.short++
			}
		}
		hubs = append(hubs, hub)
	}
	return hubs
}

// sells is whether the hub's sell orders fill all of line i.
func (h hubPrices) sells(needs []fitNeed, i int) bool {
	return needs[i].onMarket() && h.lines[i].Walk.FilledQty >= needs[i].Quantity
}

// cheapestFor is the hub that sells all of line i for the least, -1 when
// none sells all of it.
func cheapestFor(hubs []hubPrices, needs []fitNeed, i int) int {
	best := -1
	for n, h := range hubs {
		if h.sells(needs, i) && (best < 0 || h.lines[i].LineValue < hubs[best].lines[i].LineValue) {
			best = n
		}
	}
	return best
}

// fill shapes the hub figures and the lists of the hub in force.
func (v *shoppingView) fill(needs []fitNeed, hubs []hubPrices) {
	if len(needs) == 0 || len(hubs) == 0 {
		return
	}
	picked := slices.IndexFunc(hubs, func(h hubPrices) bool { return strconv.FormatInt(h.ID, 10) == v.Hub })
	if picked < 0 && v.Hub != cheapestHubs {
		picked = 0
	}
	// The cheapest hub that has everything; the others are measured by it.
	floor := 0.0
	for _, h := range hubs {
		if h.short == 0 && (floor == 0 || h.total < floor) {
			floor = h.total
		}
	}
	for n, h := range hubs {
		sub := "all on sale"
		if h.short > 0 {
			sub = strconv.Itoa(h.short) + " not on sale in full"
		}
		switch {
		case h.short > 0 || floor == 0: // its total leaves something out
		case h.total == floor:
			sub = "Cheapest, " + sub
		default:
			sub = fmt.Sprintf("%+.1f%%, %s", 100*(h.total/floor-1), sub)
		}
		v.Hubs = append(v.Hubs, v.hub(h.Name, strconv.FormatInt(h.ID, 10), h.total, sub, n == picked))
	}
	cheapest := make([][]int, len(hubs)) // the lines each hub is cheapest for
	var elsewhere []int                  // the ones no hub sells in full
	split, stops := 0.0, 0
	for i := range needs {
		n := cheapestFor(hubs, needs, i)
		if n < 0 {
			elsewhere = append(elsewhere, i)
			split += hubs[0].lines[i].LineValue
			continue
		}
		if cheapest[n] == nil {
			stops++
		}
		cheapest[n] = append(cheapest[n], i)
		split += hubs[n].lines[i].LineValue
	}
	sub := humanize.Plural(stops, "hub")
	if floor > split {
		sub += ", saves " + humanize.ISKCompact(floor-split) + " ISK"
	}
	if len(elsewhere) > 0 {
		sub += fmt.Sprintf(", %d not on sale in full", len(elsewhere))
	}
	v.Hubs = append(v.Hubs, v.hub("Each at its cheapest", cheapestHubs, split, sub, picked < 0))

	if picked >= 0 {
		all := make([]int, len(needs))
		for i := range all {
			all[i] = i
		}
		v.Lists = []shoppingList{v.list(hubs[picked], needs, all)}
		return
	}
	for n, h := range hubs {
		if cheapest[n] != nil {
			v.Lists = append(v.Lists, v.list(h, needs, cheapest[n]))
		}
	}
	if elsewhere != nil {
		// Shown at the first hub's prices, and with nothing to copy.
		list := v.list(hubs[0], needs, elsewhere)
		list.Hub, list.Multibuy = "Not on sale in full at any hub", ""
		v.Lists = append(v.Lists, list)
	}
}

// hub is one hub's figure, linked to its list.
func (v *shoppingView) hub(label, key string, total float64, sub string, on bool) shoppingHub {
	q := url.Values{"hub": {key}}
	if v.Fits > 1 {
		q.Set("fits", strconv.FormatInt(v.Fits, 10))
	}
	if v.Loads > 1 {
		q.Set("loads", strconv.FormatInt(v.Loads, 10))
	}
	if v.LeaveOwned {
		q.Set("owned", "0")
	}
	return shoppingHub{Label: label, Total: humanize.ISKCompact(total) + " ISK", Exact: module.ISK(total), Sub: sub, Href: "/fittings/shopping/" + v.FitID + "/?" + q.Encode(), On: on}
}

// list is the lines at of the needs, bought at hub h, the dearest first.
func (v *shoppingView) list(h hubPrices, needs []fitNeed, at []int) shoppingList {
	slices.SortStableFunc(at, func(a, b int) int { return cmp.Compare(h.lines[b].LineValue, h.lines[a].LineValue) })
	out := shoppingList{Hub: h.Name, Region: strconv.FormatInt(h.ID, 10)}
	if v.Hub != cheapestHubs {
		out.Basket = v.FitName
	}
	var buy humanize.Multibuy
	total := 0.0
	for _, i := range at {
		need, priced := needs[i], h.lines[i]
		line := shoppingLine{Item: itemsheet.NewItemRef(need.TypeID, need.name).ItemPage(), Quantity: esi.FormatInt(need.Quantity), Orders: priced.Walk.OrdersUsed}
		if need.owned > 0 {
			line.Owned = esi.FormatInt(need.owned)
		}
		if priced.Priced {
			line.Unit, line.Cost = esi.FormatISK(priced.UnitPrice), esi.FormatISK(priced.LineValue)
			total += priced.LineValue
		}
		if priced.Walk.BestUnitPrice > 0 {
			line.Best = esi.FormatISK(priced.Walk.BestUnitPrice)
		}
		switch {
		case !need.onMarket():
			line.Note = "Sold by contract only"
		case !h.sells(needs, i):
			line.Note = priced.DepthNote
		}
		if need.onMarket() {
			buy.Add(need.name, need.Quantity)
		} else {
			out.ByContract++
		}
		out.Lines = append(out.Lines, line)
	}
	out.Total, out.Multibuy = module.ISK(total), buy.String()
	return out
}

// addSparks gives every priced line its price's hover card.
func (app *tool) addSparks(ctx context.Context, v *shoppingView) {
	var keys []module.SparkKey
	key := func(list shoppingList, line shoppingLine) module.SparkKey {
		region, _ := strconv.ParseInt(list.Region, 10, 64)
		return module.SparkKey{RegionID: region, TypeID: line.Item.TypeID}
	}
	for _, list := range v.Lists {
		for _, line := range list.Lines {
			keys = append(keys, key(list, line))
		}
	}
	cards := app.deps.PriceSparks(ctx, keys)
	for _, list := range v.Lists {
		for i, line := range list.Lines {
			list.Lines[i].Spark = cards[key(list, line)]
		}
	}
}
