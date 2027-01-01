package app

// The contract search's server-side behavior:
// the buyout cap (not floor), the price window testing the
// figure each row shows, courier-drawer gating, the roll
// quality preset and position floor, the net-spread sort,
// active-filter chips and drawer state, the inspector a
// row pick opens, and the item family / type / quantity
// filters.

import (
	"context"
	"io/fs"
	"strings"
	"testing"
	"time"
)

func TestContractSearchBuyoutCap(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	// The auction's 2,000 ISK buyout breaks a 1,000 cap;
	// contracts with no buyout pass any cap.
	_, body := getAnon(t, app, "/contracts/search/?buyout_max=1000")
	mustContain(t, "buyout cap pass", body, "Cheap Tritanium")
	if strings.Contains(body, "Rare Relic") {
		t.Error("buyout cap 1000 matched a 2000 buyout")
	}
	_, body = getAnon(t, app, "/contracts/search/?buyout_max=2500")
	mustContain(t, "buyout cap 2500", body, "Rare Relic")
}

func TestContractSearchPriceWindowUsesRowFigure(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	// The courier's price figure is its 5,000,000 reward:
	// a 1m floor keeps it and drops every cheap exchange.
	_, body := getAnon(t, app, "/contracts/search/?price_min=1000000")
	mustContain(t, "price floor on reward", body, "Move My Stuff")
	if strings.Contains(body, "Cheap Tritanium") {
		t.Error("price floor 1m matched an 850 ISK exchange")
	}
	_, body = getAnon(t, app, "/contracts/search/?price_min=6000000")
	if strings.Contains(body, "Move My Stuff") {
		t.Error("price floor 6m matched a 5m reward")
	}
}

func TestContractSearchCourierFiltersGateToCouriers(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	// Any courier-drawer filter narrows to couriers alone.
	_, body := getAnon(t, app, "/contracts/search/?volume_min=500")
	mustContain(t, "courier volume gate", body, "Move My Stuff")
	if strings.Contains(body, "Cheap Tritanium") {
		t.Error("a courier filter matched an exchange contract")
	}
	_, body = getAnon(t, app, "/contracts/search/?volume_min=2000")
	if strings.Contains(body, "Move My Stuff") {
		t.Error("volume floor 2000 matched a 1000 m3 courier")
	}
}

func TestContractSearchMarginSort(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	// Net spread: 7001 spreads 150 (1000 value, 850 ask),
	// 7007 spreads 90 (100 value, 10 ask).
	_, body := getAnon(t, app, "/contracts/search/?sort=margin_desc")
	i, j := strings.Index(body, "Cheap Tritanium"), strings.Index(body, "Half Known")
	if i < 0 || j < 0 || i > j {
		t.Error("margin sort should rank the 150 ISK spread above the 90 ISK spread")
	}
}

func TestContractSearchChipsAndDrawerState(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	_, body := getAnon(t, app, "/contracts/search/?me_min=10&spec=blueprints")
	mustContain(t, "chips and drawer", body,
		`data-sheet-open="cs-specs" hidden`,
		`data-sheet-title="Filters" data-sheet-count="0"`,
		`id="cs-specs" data-narrow="sheet" data-sheet-fit data-sheet-title="Specialty filters" data-sheet-count="1"`,
		"Min ME: 10", "Reset Blueprint Filters",
		"Reset Abyssal Filters", "Reset Courier Filters",
		"Abyssal mutaplasmid roll &amp; valuation filters",
		"Courier logistic &amp; hauling filters")
	// The blueprints drawer renders open, the others closed.
	if !strings.Contains(body, `<section class="cs-drawer" data-drawer-panel="blueprints">`) {
		t.Error("blueprints drawer should render open")
	}
	if !strings.Contains(body, `<section class="cs-drawer" data-drawer-panel="abyssal" hidden>`) {
		t.Error("abyssal drawer should render closed")
	}
	// The chip removes just its own filter, keeping the rest.
	if !strings.Contains(body, `href="/contracts/search/?spec=blueprints"`) {
		t.Error("the ME chip should link to the search without me_min")
	}
	// Without the spec param the drawer stays closed, so the
	// results are what the reader sees; its tab counts the filter.
	_, body = getAnon(t, app, "/contracts/search/?me_min=10")
	mustContain(t, "closed drawer", body,
		`<section class="cs-drawer" data-drawer-panel="blueprints" hidden>`,
		`Blueprints <span class="cs-count">1</span>`)
}

func TestContractSearchRollPositionAndQuality(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedAbyssalPage(t, conn)

	// The seed item's primary roll (damage, weight 1.0) sits
	// at the 80th percentile; the CPU penalty roll does not
	// count as a position.
	_, body := getAnon(t, app, "/contracts/search/?pos_min=70")
	mustContain(t, "position floor 70", body, "Bricked But Pretty")
	_, body = getAnon(t, app, "/contracts/search/?pos_min=85")
	if strings.Contains(body, "Bricked But Pretty") {
		t.Error("position floor 85 matched a primary roll at 80")
	}
	// The quality preset is a score floor: the 45-score item
	// fails both presets, and an unknown preset is ignored.
	_, body = getAnon(t, app, "/contracts/search/?quality=75")
	if strings.Contains(body, "Bricked But Pretty") {
		t.Error("quality 75 matched a 45 roll score")
	}
	_, body = getAnon(t, app, "/contracts/search/?quality=40")
	mustContain(t, "unknown quality ignored", body, "Bricked But Pretty")
	// The row carries the score and position figures.
	_, body = getAnon(t, app, "/contracts/search/")
	mustContain(t, "row roll", body, "Roll 45/100, Top 20%")

	// Of two modules the row leads with the dearer one and shows
	// that one's roll; the other's stays beside its own name.
	ctx, now := context.Background(), time.Now().UTC()
	for _, q := range []string{
		`INSERT INTO pub_contract_items (record_id, contract_id, type_id, item_id, quantity, is_included,
			unit_price, line_value, price_tier, price_asof)
			VALUES (2, 8501, 60001, 900002, 1, true, 400000000, 400000000, 'abyssal', $1)`,
		`INSERT INTO abyssal_items (item_id, type_id, source_type_id, mutator_type_id, created_by,
			attributes, fetched_at, first_seen_at, last_seen_at, family, score, percentiles, derived_stats, est_value, scored_at)
			SELECT 900002, type_id, source_type_id, mutator_type_id, created_by, attributes, $1, $1, $1,
			family, 0.9, percentiles, derived_stats, 400000000, $1 FROM abyssal_items WHERE item_id = 900001`,
	} {
		if _, err := conn.ExecContext(ctx, q, now); err != nil {
			t.Fatalf("seed the second module: %v", err)
		}
	}
	_, body = getAnon(t, app, "/contracts/search/")
	mustContain(t, "two rolls", body, `<p class="cs-spec ab">Roll 90/100`, "(Roll 45/100)")
}

func TestContractSearchStructure(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	// The zones: the search bar's type selector and deals
	// switch, the specs panel, and the results in their own
	// section.
	_, body := getAnon(t, app, "/contracts/search/?deals=1&spec=couriers")
	mustContain(t, "search structure", body,
		`<div class="l-seg cs-types"`,
		`<label class="box cs-deals"`,
		`<div class="cs-specbox"`,
		`<section class="l-pane l-pane--main cs-results"`,
		`class="cs-region-search"`)
	// Every filter field survives the restructure.
	for _, name := range []string{
		"q_item", "item_dir", "type", "deals", "region", "place",
		"item_family", "item_group", "qty_min", "qty_max",
		"price_min", "price_max", "buyout_max", "q_title", "q_issuer",
		"for_corp", "issued_hrs", "expiring_hrs", "sort", "place_end",
	} {
		if !strings.Contains(body, `name="`+name+`"`) {
			t.Errorf("field %q missing after restructure", name)
		}
	}
	// The page title is the styled h1 every other page
	// renders, not bare text in the page head.
	mustContain(t, "styled page title", body,
		`<h1><span class="gt">Public contracts</span></h1>`)
	// The Item filter group stands above Price / Reward in
	// the rail, and the console carries the shared
	// inspector's depth and over-the-list placement.
	mustContain(t, "item group", body,
		`<h3>Item</h3>`, `<option value="">All categories</option>`,
		`<option value="">All groups</option>`, "Min quantity", "Max quantity",
		`data-depth="1" data-insp="over"`)
	if i, j := strings.Index(body, "<h3>Item</h3>"), strings.Index(body, "<h3>Price / Reward</h3>"); i < 0 || j < 0 || i > j {
		t.Error("the Item group should stand above Price / Reward")
	}
	// The quick hunts, each chip carrying its glyph (the
	// flame shown here).
	mustContain(t, "quick hunts", body,
		`<nav class="fchips cs-hunts"`,
		`<svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><path d="M12 2c1 4-3 5-3 8`)
	// The open spec tab says so, and the result rows render
	// inside the results section.
	if !strings.Contains(body, `data-drawer-tab="couriers" aria-expanded="true">`) {
		t.Error("the courier tab should render open")
	}
	// The results render as one table inside the results
	// section, its price and spread columns headed by their
	// sort links.
	_, plain := getAnon(t, app, "/contracts/search/")
	mustContain(t, "results table", plain,
		`<table class="cs-table" data-nosort data-narrow="scroll">`,
		`<th>Contents</th>`,
		`<th class="n"><a class="cs-sorthead" href="/contracts/search/?sort=price_desc" aria-label="Sort by price or reward">Price / Reward <span class="cs-sortchev" aria-hidden="true">↕</span></a></th>`,
		`<th class="n">Cost to buy</th>`,
		`<th class="n"><a class="cs-sorthead" href="/contracts/search/?sort=margin_desc" aria-label="Sort by spread">Spread <span class="cs-sortchev" aria-hidden="true">↕</span></a></th>`, `<th>Location</th>`)
	i, j := strings.Index(body, `l-pane--main cs-results"`), strings.Index(body, `class="cs-table"`)
	if i < 0 || j < 0 || i > j {
		t.Error("the results table should render inside the results section")
	}
}

// TestContractSearchCardRows pins what a results row says, on a
// phone's card and in the table alike: an exchange shows its
// issuer, the deal, the cost to buy and the spread in ISK and as a
// share; a courier shows its reward, its collateral by name, the
// volume and the rate per cubic meter, and no appraised value,
// coverage or spread at all (its cargo is private and never
// appraised).
func TestContractSearchCardRows(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	_, body := getAnon(t, app, "/contracts/search/")
	row := func(id string) string {
		t.Helper()
		start := strings.Index(body, `data-contract="`+id+`"`)
		if start < 0 {
			t.Fatalf("row %s missing from the results", id)
		}
		rest := body[start:]
		if next := strings.Index(rest[1:], `data-contract="`); next >= 0 {
			rest = rest[:next+1]
		} else if end := strings.Index(rest, "</tbody>"); end >= 0 {
			rest = rest[:end]
		}
		return rest
	}

	exchange := row("7001")
	mustContain(t, "exchange card face", exchange,
		"Cheap Tritanium",
		"Issuer One",
		`<span class="cs-deal">Deal</span>`, "15% below cost",
		"1.00\u00a0K ISK", "&#43;150 ISK</span>",
		"Jita IV - Moon 4")

	courier := row("7003")
	mustContain(t, "courier card face", courier,
		"Move My Stuff",
		"Issuer One",
		"Reward", "5.00\u00a0M ISK", "100.00\u00a0K ISK</span>",
		"collateral", "5,000 ISK/m³", "1,000 m³")
	for _, banned := range []string{`l-fig pos`, `l-fig neg`, ">priced ", "below cost", "above cost"} {
		if strings.Contains(courier, banned) {
			t.Errorf("courier card face carries %q; couriers have no appraised value, coverage or spread", banned)
		}
	}
}

// TestContractSearchSwapRewiring pins the contracts.js
// swap contract: an in-page swap replaces the results DOM
// without re-running the script, so the page wiring must
// re-run on the shell's content-ready event (guarded by the
// form's identity, like pi.js), without it, the inspector
// pick and every other wired behavior are dead after any
// same-page navigation such as a quick-hunt click.
func TestContractSearchSwapRewiring(t *testing.T) {
	raw, err := fs.ReadFile(staticFS, "static/contracts.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(raw)
	for _, want := range []string{
		`document.addEventListener("evesynapse:content-ready", init)`,
		"form === wiredForm",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("contracts.js missing swap re-wiring pin %q", want)
		}
	}
}

func TestContractPanelFragment(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	code, body := getAnon(t, app, "/contracts/search/7001/panel")
	if code != 200 {
		t.Fatalf("panel: status %d, want 200", code)
	}
	mustContain(t, "panel 7001", body,
		`<aside class="l-pane l-pane--insp insp cs-insp"`,
		`<a class="l-scrim cs-scrim" href="/contracts/search/"`,
		`<a class="l-close" href="/contracts/search/"`,
		"Cheap Tritanium",
		"Contract Line Appraisal (Forge Sweep)", "Tritanium",
		"×10",
		"Retired Forge sell price (old appraisal): 1.00\u00a0K ISK",
		"ID: 7001", "Issued by Issuer One (Pilot)",
		"Deal Execution Summary", "Asking Price:", "850 ISK",
		"Cost to buy:", "Spread vs cost to buy:", "150 ISK (15.0%)",
		"Full contract page",
		"Copy Contract Link", "contract:10000002//7001")
	if strings.Contains(body, "<html") || strings.Contains(body, "pagetitle") {
		t.Error("the panel must be a bare fragment, not a full page")
	}

	// The courier inspector sets the reward against the
	// collateral; collateral minus reward is not a spread, so
	// none renders.
	_, body = getAnon(t, app, "/contracts/search/7003/panel")
	mustContain(t, "panel 7003", body,
		"Contract Line Appraisal (Route Hauling Rate)",
		"Reward:", "5.00\u00a0M ISK", "Collateral:", "100.00\u00a0K ISK")
	if strings.Contains(body, "Spread vs cost to buy:") {
		t.Error("the courier inspector renders a spread figure")
	}

	// A blueprint line reads quantity first, its modifier
	// chip under the name; no type or group chip stands
	// beside it. A wanted line is marked as wanted.
	_, body = getAnon(t, app, "/contracts/search/7006/panel")
	mustContain(t, "panel 7006", body,
		`<span class="cs-aq">×1</span>`, "Test Blueprint",
		`<span class="cs-aline-tags"><span class="cs-gchip">BPC · ME 5 · TE 10 · 5 runs</span></span>`)
	if i, j := strings.Index(body, "Test Blueprint"), strings.Index(body, "BPC · ME 5"); i < 0 || j < 0 || i > j {
		t.Error("the blueprint modifier chip should sit under the name")
	}
	_, body = getAnon(t, app, "/contracts/search/7002/panel")
	mustContain(t, "panel 7002", body,
		`class="cs-aline want"`, `<span class="cs-gchip want">Wants</span>`,
		`<span class="cs-aq">×100</span>`, "Tritanium")

	if code, _ := getAnon(t, app, "/contracts/search/999999/panel"); code != 404 {
		t.Errorf("unknown panel: status %d, want 404", code)
	}
}

func TestContractPanelAbyssal(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedAbyssalPage(t, conn)

	code, body := getAnon(t, app, "/contracts/search/8501/panel")
	if code != 200 {
		t.Fatalf("abyssal panel: status %d, want 200", code)
	}
	// The inspector: the appraisal card credits the abyssal
	// model and prices the line from the stored estimate;
	// the deal summary stands beside the telemetry, whose
	// estimate box carries the figure, the likely range and
	// its basis, and whose rolls render in full with their
	// percentile bars, the panel's notes under them.
	mustContain(t, "panel 8501", body,
		"Contract Line Appraisal (Abyssal Neural Model)",
		"Abyssal Test Damage", "[Roll 45/100]",
		"Our abyssal estimate: 205.00\u00a0M ISK",
		"Deal Execution Summary", "Asking Price:", "300.00\u00a0M ISK",
		"Cost to buy:", "205.00\u00a0M ISK",
		"Mutaplasmid Attributes",
		`class="abm-estbox"`, "Roll 45 / 100",
		"205.00\u00a0M ISK", "Likely 180.00\u00a0M to 240.00\u00a0M ISK",
		"from 8 current and recent listings of this module",
		"Damage Multiplier", `attr-delta">(&#43;18.0%)`, `attr-pos">Roll 80%`,
		"Capacitor Need", "CPU", `attr-rollbar-fill" x="0" width="80"`, `attr-rollbar-fill is-bad" x="0" width="98"`,
		"Mutated from", "Held back by: CPU fitting cost",
		"Full item page", "Full contract page")
}

// TestContractPanelUnchangedRollsShown pins the inspector's
// full rolls: a roll that left its stat at the base
// module's value keeps its row beside the rolls that moved
// theirs, the way the Abyssal Market inspector and the
// detail page show every roll.
func TestContractPanelUnchangedRollsShown(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedAbyssalPage(t, conn)

	// The fixture's capacitor roll sits a hair off its
	// base (10.2 against 10); store the roll at the base
	// value itself, so the roll changed nothing.
	ctx := context.Background()
	if _, err := conn.ExecContext(ctx, `UPDATE abyssal_items SET attributes =
		'[{"attribute_id":64,"value":2.36},{"attribute_id":6,"value":10},{"attribute_id":50,"value":27.9}]'
		WHERE item_id = 900001`); err != nil {
		t.Fatal(err)
	}

	code, body := getAnon(t, app, "/contracts/search/8501/panel")
	if code != 200 {
		t.Fatalf("abyssal panel: status %d, want 200", code)
	}
	mustContain(t, "panel unchanged rolls", body,
		"Mutaplasmid Attributes", "Likely 180.00\u00a0M to 240.00\u00a0M ISK",
		"Damage Multiplier", "Capacitor Need", "CPU")

	_, body = getAnon(t, app, "/contracts/search/8501/")
	mustContain(t, "detail unchanged rolls", body, "Capacitor Need")
}

// TestContractSearchNegativeSpread pins the spread's
// other direction: a contract whose stored value falls
// short of its cost shows the shortfall, signed and in
// the negative tone, in the row's value column and the
// inspector's summary alike -- while a courier of the same
// shape stays spread-free, as couriers always are.
func TestContractSearchNegativeSpread(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	ctx := context.Background()
	now := time.Now().UTC()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("spread seed %q: %v", query, err)
		}
	}
	contract := func(id int64, typ, title string, price, reward, collateral, volume float64,
		endLoc int64, state string) {
		t.Helper()
		exec(`INSERT INTO pub_contracts (contract_id, region_id, type, issuer_id, issuer_corporation_id,
			title, price, buyout, reward, collateral, volume, start_location_id, end_location_id,
			date_issued, date_expired, days_to_complete, items_state, last_cycle, first_seen, last_seen)
			VALUES ($1, 10000002, $2, 9001, 9801, $3, $4, 0, $5, $6, $7, 60003760, $8, $9, $10, 1, $11, 1, $9, $9)`,
			id, typ, title, price, reward, collateral, volume, endLoc,
			now.Add(-time.Hour), now.Add(7*24*time.Hour), state)
	}

	// Priced at 2000, appraised at 1000: a 1000 shortfall.
	contract(7021, "item_exchange", "Underwater Lot", 2000, 0, 0, 0, 0, "stored")
	exec(`INSERT INTO pub_contract_items (record_id, contract_id, type_id, quantity, is_included,
		unit_price, line_value, price_tier, price_asof)
		VALUES (201, 7021, 34, 20, true, 50, 1000, 'typical', $1)`, now)
	exec(`UPDATE pub_contracts SET offered_value=1000, want_value=0, priced_lines=1, total_lines=1,
		tier_mix='typical:1', priced_at=$1 WHERE contract_id=7021`, now)

	// A courier in the same shape: reward over the
	// collateral it asks the hauler to risk.
	contract(7022, "courier", "Heavy Haul Light Pay", 0, 5000, 1000, 1000, 60003761, "private")

	_, body := getAnon(t, app, "/contracts/search/")
	mustContain(t, "negative spread row", body,
		"-1.00\u00a0K ISK</span>", "100% above cost")
	if n := strings.Count(body, `class="l-fig neg"`); n != 1 {
		t.Errorf("negative spread rows: got %d, want 1 (the underwater exchange only)", n)
	}

	_, body = getAnon(t, app, "/contracts/search/7021/panel")
	mustContain(t, "panel 7021", body,
		"Spread vs cost to buy:", "-1.00\u00a0K ISK (-100.0%)", `cs-srow sp neg`)

	_, body = getAnon(t, app, "/contracts/search/7022/panel")
	mustContain(t, "panel 7022", body,
		"Reward:", "5.00\u00a0K ISK", "Collateral:", "1.00\u00a0K ISK")
	if strings.Contains(body, "Spread vs cost to buy:") {
		t.Error("the courier summary renders a spread")
	}
}

// TestContractSearchBarterSpread pins the barter cost basis:
// an exchange asking ISK plus wanted items judges the
// offered value against the full cost -- price plus the
// valued wanted side -- in the row's spread and the
// inspector's summary alike. The asking line shows that same
// total, never the ISK alone.
func TestContractSearchBarterSpread(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	ctx := context.Background()
	now := time.Now().UTC()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("spread seed %q: %v", query, err)
		}
	}

	// Offered at 2000, asking 10 ISK plus 7000 of wanted
	// items: a 5010 shortfall against the 7010 total cost.
	exec(`INSERT INTO pub_contracts (contract_id, region_id, type, issuer_id, issuer_corporation_id,
		title, price, buyout, reward, collateral, volume, start_location_id, end_location_id,
		date_issued, date_expired, days_to_complete, items_state, last_cycle, first_seen, last_seen)
		VALUES (7031, 10000002, 'item_exchange', 9001, 9801, 'Barter Lot', 10, 0, 0, 0, 0, 60003760, 0,
		$1, $2, 1, 'stored', 1, $1, $1)`,
		now.Add(-time.Hour), now.Add(7*24*time.Hour))
	exec(`INSERT INTO pub_contract_items (record_id, contract_id, type_id, quantity, is_included,
		unit_price, line_value, price_tier, price_asof)
		VALUES (301, 7031, 34, 20, true, 100, 2000, 'typical', $1),
		(302, 7031, 35, 10, false, 700, 7000, 'typical', $1)`, now)
	exec(`UPDATE pub_contracts SET offered_value=2000, want_value=7000, priced_lines=1, total_lines=1,
		tier_mix='typical:2', priced_at=$1 WHERE contract_id=7031`, now)

	_, body := getAnon(t, app, "/contracts/search/")
	mustContain(t, "barter spread row", body, "-5.01\u00a0K ISK</span>", "7.01\u00a0K ISK</span>")
	if n := strings.Count(body, `class="l-fig neg"`); n != 1 {
		t.Errorf("negative spread rows: got %d, want 1 (the barter exchange only)", n)
	}

	_, body = getAnon(t, app, "/contracts/search/7031/panel")
	mustContain(t, "panel 7031", body,
		"Asking Price:", "7.01\u00a0K ISK",
		"Cost to buy:", "2.00\u00a0K ISK",
		"Spread vs cost to buy:", "-5.01\u00a0K ISK (-250.5%)", `cs-srow sp neg`)
}

// TestContractSearchContentsCap pins how much of a contract its
// row shows: the lead item and three more, and two of the items
// it wants. The rest never render in the row; "and N more" is a
// inspector toggle, and the inspector lists the full contents.
func TestContractSearchContentsCap(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	ctx := context.Background()
	now := time.Now().UTC()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("cap seed %q: %v", query, err)
		}
	}
	contract := func(id int64, title string) {
		t.Helper()
		exec(`INSERT INTO pub_contracts (contract_id, region_id, type, issuer_id, issuer_corporation_id,
			title, price, buyout, reward, collateral, volume, start_location_id, end_location_id,
			date_issued, date_expired, days_to_complete, items_state, last_cycle, first_seen, last_seen)
			VALUES ($1, 10000002, 'item_exchange', 9001, 9801, $2, 100, 0, 0, 0, 0, 60003760, 0, $3, $4, 1, 'stored', 1, $3, $3)`,
			id, title, now.Add(-30*time.Minute), now.Add(7*24*time.Hour))
	}
	item := func(rec, contractID, typeID, qty int64, included bool) {
		t.Helper()
		exec(`INSERT INTO pub_contract_items (record_id, contract_id, type_id, quantity, is_included)
			VALUES ($1, $2, $3, $4, $5)`, rec, contractID, typeID, qty, included)
	}

	// Eight different items offered: four show, four do not.
	contract(7010, "Bulk Haul")
	for i := range int64(8) {
		item(100+i, 7010, 34+i, 11+i, true)
	}
	// Three stacks of one item read as one line; of the four
	// items wanted, two are named.
	contract(7011, "Mixed Swap")
	for i := range int64(3) {
		item(120+i, 7011, 34, 21+i, true)
	}
	for i := range int64(4) {
		item(130+i, 7011, 35+i, 31+i, false)
	}

	_, body := getAnon(t, app, "/contracts/search/")
	mustContain(t, "contents cap", body,
		`<button type="button" class="cs-morelines" data-more-toggle aria-expanded="false">and 4 more</button>`)

	// Row-scoped checks. rowChunk slices one result row out
	// of the results table.
	rowChunk := func(id string) string {
		t.Helper()
		start := strings.Index(body, `data-contract="`+id+`"`)
		if start < 0 {
			t.Fatalf("row %s not in the results page", id)
		}
		rest := body[start:]
		if next := strings.Index(rest[len(`data-contract="`):], `data-contract="`); next >= 0 {
			rest = rest[:next+len(`data-contract="`)]
		}
		if end := strings.Index(rest, "</tbody>"); end >= 0 {
			rest = rest[:end]
		}
		return rest
	}
	// Quantities x11..x18: the row stops at x14 and the
	// inspector panel carries the remainder.
	bulk := rowChunk("7010")
	mustContain(t, "bulk row", bulk, "×11", "×14", "and 4 more")
	for _, hiddenQty := range []string{"×15", "×16", "×17", "×18"} {
		if strings.Contains(bulk, hiddenQty) {
			t.Errorf("the bulk row's cell renders the capped line %s", hiddenQty)
		}
	}
	// The stacks x21, x22 and x23 add up; the last two wanted
	// lines (x33, x34) are only counted.
	mixed := rowChunk("7011")
	mustContain(t, "mixed row", mixed, "×66", "×31", "×32", "and 2 more")
	for _, hiddenQty := range []string{"×33", "×34"} {
		if strings.Contains(mixed, hiddenQty) {
			t.Errorf("the mixed row's cell renders the capped line %s", hiddenQty)
		}
	}
	// The full contents still live one click away: the
	// inspector panel for the bulk contract lists all eight.
	_, panel := getAnon(t, app, "/contracts/search/7010/panel")
	if !strings.Contains(panel, "×18") {
		t.Error("the bulk contract's inspector panel lost its eighth line")
	}
}

// TestContractSearchInspectorPick pins the shared inspector:
// a row's name link carries ?pick= over the same filtered
// list, the server renders the pane and marks the row, the
// close link drops only the pick, and a pick naming no
// stored contract leaves the plain list. No drawer row
// renders under any result.
func TestContractSearchInspectorPick(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	_, body := getAnon(t, app, "/contracts/search/")
	mustContain(t, "pick links", body,
		`<a class="cs-pick" href="/contracts/search/?pick=7001" data-l-step="in">`,
		`data-depth="1" data-insp="over"`)
	if strings.Contains(body, "cs-drow") || strings.Contains(body, "l-pane--insp") {
		t.Error("the plain list renders a drawer row or an inspector pane")
	}

	_, body = getAnon(t, app, "/contracts/search/?q_item=Tritanium&pick=7001")
	mustContain(t, "picked list", body,
		`data-depth="2" data-insp="over"`,
		`<aside class="l-pane l-pane--insp insp cs-insp"`,
		`<a class="l-scrim cs-scrim" href="/contracts/search/?q_item=Tritanium"`,
		`<a class="l-back" data-l-step="out" href="/contracts/search/?q_item=Tritanium">Results</a>`,
		`href="/contracts/search/?pick=7001&amp;q_item=Tritanium"`,
		"Deal Execution Summary", "Full contract page")
	if !strings.Contains(body, `cs-result deal yours" data-contract="7001"`) {
		t.Error("the picked row is not marked")
	}
	// The matched line is pinned in the inspector, as the
	// panel fragment pins it.
	if n := strings.Count(body, `class="cs-aline matched"`); n != 1 {
		t.Errorf("matched lines in the picked inspector: got %d, want 1", n)
	}

	_, body = getAnon(t, app, "/contracts/search/?pick=999999")
	mustContain(t, "unknown pick", body, `data-depth="1"`)
	if strings.Contains(body, "l-pane--insp") {
		t.Error("an unknown pick renders an inspector pane")
	}
}

// TestContractSearchItemFilters pins the item family (SDE
// category), item type (SDE group) and quantity band: one
// stored line must carry all of them on the side item_dir
// names, couriers (no stored lines) drop out, the group
// options follow the chosen family, and the chips remove
// one filter at a time.
func TestContractSearchItemFilters(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO sde_categories (category_id, name) VALUES (4, 'Material'), (6, 'Ship'), (9, 'Blueprint')`,
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES
			(18, 'Mineral', 4), (19, 'Ice Product', 4), (25, 'Frigate', 6), (105, 'Blueprint', 9)`,
		`UPDATE sde_types SET group_id = 18 WHERE type_id IN (34, 35)`,
		`UPDATE sde_types SET group_id = 105 WHERE type_id = 9999`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatalf("seed item taxonomy %q: %v", q, err)
		}
	}

	// Family: materials only, no blueprints, no courier.
	_, body := getAnon(t, app, "/contracts/search/?item_family=4")
	mustContain(t, "family material", body, "Cheap Tritanium", "Swap Meet",
		`<option value="4" selected>Material</option>`,
		"Item category: Material")
	for _, banned := range []string{"Original For Sale", "Copy For Sale", "Move My Stuff"} {
		if strings.Contains(body, banned) {
			t.Errorf("item_family=4 matched %q", banned)
		}
	}
	// The group options follow the family: its groups only.
	mustContain(t, "dependent groups", body,
		`<option value="18">Mineral</option>`, `<option value="19">Ice Product</option>`)
	if strings.Contains(body, `<option value="25">Frigate</option>`) {
		t.Error("the group options ignore the chosen family")
	}
	// Without a family every group is offered.
	_, body = getAnon(t, app, "/contracts/search/")
	mustContain(t, "all groups", body,
		`<option value="18">Mineral</option>`, `<option value="25">Frigate</option>`,
		`<option value="105">Blueprint</option>`)

	// Blueprints by family and by group; the count agrees.
	_, body = getAnon(t, app, "/contracts/search/?item_family=9")
	mustContain(t, "family blueprint", body, "Original For Sale", "Copy For Sale",
		"<strong>2</strong> contracts match")
	if strings.Contains(body, "Cheap Tritanium") {
		t.Error("item_family=9 matched a mineral contract")
	}
	_, body = getAnon(t, app, "/contracts/search/?item_group=105")
	mustContain(t, "group blueprint", body, "Original For Sale", "Item group: Blueprint",
		`<option value="105" selected>Blueprint</option>`)

	// Family and group must hold on the same line: a mineral
	// family beside a blueprint group matches nothing.
	_, body = getAnon(t, app, "/contracts/search/?item_family=4&item_group=105")
	mustContain(t, "family and group apart", body, "No public contracts match")
	// The chosen group still renders, selected, under its
	// own name even though the family does not hold it.
	mustContain(t, "stale group option", body, `<option value="105" selected>Blueprint</option>`)

	// Quantity reads the line's own stack, on item_dir's
	// side: the swap wants 100, offers 5; the cheap lot
	// offers 10.
	_, body = getAnon(t, app, "/contracts/search/?qty_min=50")
	mustContain(t, "qty floor either", body, "Swap Meet", "Qty ≥ 50",
		`name="qty_min" min="0" value="50"`)
	if strings.Contains(body, "Cheap Tritanium") || strings.Contains(body, "Move My Stuff") {
		t.Error("qty_min=50 matched a 10-stack or a courier")
	}
	_, body = getAnon(t, app, "/contracts/search/?qty_min=50&item_dir=offered")
	if strings.Contains(body, "Swap Meet") {
		t.Error("qty_min=50 offered matched a wanted-side stack")
	}
	_, body = getAnon(t, app, "/contracts/search/?qty_max=5")
	mustContain(t, "qty cap", body, "Swap Meet", "Half Known", "Qty ≤ 5")
	if strings.Contains(body, "Cheap Tritanium") {
		t.Error("qty_max=5 matched a 10-stack")
	}
	// Same line: a blueprint group with a quantity floor
	// above its single copy matches nothing, while the
	// mineral family with the wanted stack does.
	_, body = getAnon(t, app, "/contracts/search/?item_group=105&qty_min=2")
	mustContain(t, "group and qty apart", body, "No public contracts match")
	_, body = getAnon(t, app, "/contracts/search/?item_family=4&qty_min=50&item_dir=wanted")
	mustContain(t, "family qty wanted", body, "Swap Meet")

	// Chips remove one filter and keep the rest.
	_, body = getAnon(t, app, "/contracts/search/?item_family=4&qty_min=50")
	if !strings.Contains(body, `href="/contracts/search/?qty_min=50"`) {
		t.Error("the family chip should link to the search without item_family")
	}
	if !strings.Contains(body, `href="/contracts/search/?item_family=4"`) {
		t.Error("the qty chip should link to the search without qty_min")
	}
}
