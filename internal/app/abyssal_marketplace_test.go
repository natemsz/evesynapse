package app

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestAbyssalMarketplaceBrowseAndSimilar verifies /market/abyssal/ defaults to
// Active (newest first) with tabs ordered Active, All, Off-market, supports
// multi-item contract filtering, shows a bundled module's line item
// price with the bundle total under it, in
// compact form, and suggests similar listed items for
// off-market rolls.
func TestAbyssalMarketplaceBrowseAndSimilar(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	ctx := t.Context()
	now := time.Now().UTC()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("seed %q: %v", q, err)
		}
	}
	exec(`INSERT INTO sde_regions (region_id, name) VALUES (10000002, 'The Forge')`)
	exec(`INSERT INTO sde_systems (system_id, name, region_id) VALUES (30000142, 'Jita', 10000002)`)
	exec(`INSERT INTO sde_stations (station_id, name, system_id) VALUES (60003760, 'Jita IV - Moon 4', 30000142)`)
	exec(`INSERT INTO sde_types (type_id, name) VALUES
		(60001, 'Abyssal Stasis Webifier'),
		(30001, 'Federation Navy Stasis Webifier'),
		(47735, 'Unstable Stasis Webifier Mutaplasmid')`)
	exec(`INSERT INTO abyssal_items (item_id, type_id, source_type_id, mutator_type_id, created_by,
		attributes, fetched_at, first_seen_at, last_seen_at,
		family, score, percentiles, derived_stats, est_value, est_basis, est_scope, est_comps, premium_mult, scored_at)
		VALUES
		(950001, 60001, 30001, 47735, 9001, '[]', $1, $1, $2, 'stasis_web', 0.95, '{"20":0.95}', '[]', 250000000, 'ladder', 'between', 10, 1, $3),
		(950002, 60001, 30001, 47735, 9001, '[]', $1, $1, $4, 'stasis_web', 0.82, '{"20":0.82}', '[]', 230000000, 'ladder', 'between', 10, 1, $1),
		(950003, 60001, 30001, 47735, 9001, '[]', $1, $1, $1, 'stasis_web', 0.70, '{"20":0.70}', '[]', 190000000, 'ladder', 'between', 10, 1, $1)`,
		now, now.Add(-6*time.Hour), now.Add(-5*time.Hour), now.Add(-2*time.Hour))

	// 950002 is listed on a single-item contract; 950003 is in a multi-item bundle
	// (bundle ask 999M, module TrueValue 190M); 950001 is off-market.
	exec(`INSERT INTO pub_contracts (contract_id, region_id, type, issuer_id, issuer_corporation_id,
		title, price, buyout, reward, collateral, volume, start_location_id, end_location_id,
		date_issued, date_expired, days_to_complete, total_lines, items_state, last_cycle, first_seen, last_seen)
		VALUES
		(98001, 10000002, 'item_exchange', 9001, 9801, 'Good Web', 220000000, 0, 0, 0, 0, 60003760, 0, $1, $2, 1, 1, 'stored', 1, $1, $1),
		(98002, 10000002, 'item_exchange', 9001, 9801, 'Bundle Webs', 999000000, 0, 0, 0, 0, 60003760, 0, $1, $2, 1, 3, 'stored', 1, $1, $1)`,
		now.Add(-time.Hour), now.Add(7*24*time.Hour))
	exec(`INSERT INTO pub_contract_items (record_id, contract_id, type_id, item_id, quantity, is_included)
		VALUES
		(1, 98001, 60001, 950002, 1, true),
		(2, 98002, 60001, 950003, 1, true),
		(3, 98002, 30001, 0, 2, true)`)
	exec(`INSERT INTO abyssal_sightings (item_id, contract_id, contract_type, price, region_id, first_seen_at, last_seen_at)
		VALUES
		(950002, 98001, 'item_exchange', 220000000, 10000002, $1, $1),
		(950003, 98002, 'item_exchange', 999000000, 10000002, $1, $1)`, now)

	exec(`INSERT INTO abyssal_family_fit (family, comps, n_eff, holdout_n, sales_n,
		mae_ladder, mae_model, bias_model, use_model, fitted_at, model_fingerprint,
		holdout_sales_n, mae_sales, bias_sales)
		VALUES ('stasis_web', 2271, 1800, 452, 520, 0.45, 0.30, -0.05, true, $1, 'fp_web_1', 134, 0.285179, -0.076961)`,
		now.Add(-2*time.Hour))

	// Default view opens on Active (listed), newest first (950003 before 950002),
	// excluding off-market 950001.
	code, body := getAnon(t, app, "/market/abyssal/")
	if code != http.StatusOK {
		t.Fatalf("GET /market/abyssal/ = %d", code)
	}
	mustContain(t, "abyssal market default active", body,
		"2 rolled items",
		`data-roll-hint="family">Pick a module category`,
		`pick=950002`,
		`pick=950003`,
		`/contracts/search/98001/`,
		`<b class="abm-price">999.00`+"\u00a0M ISK</b>",
		"Est. 190.00\u00a0M ISK",
		"Bundle total",
		`<b class="abm-price">220.00`+"\u00a0M ISK</b>")
	_, list := getAnon(t, app, "/market/abyssal/?view=list")
	mustContain(t, "abyssal market list", list, "abm-table", "Bundle Total: 999.00\u00a0M ISK")
	if strings.Contains(body, "999,000,000") || strings.Contains(body, "190,000,000") {
		t.Error("marketplace table showed untruncated prices")
	}
	if strings.Contains(body, `pick=950001`) {
		t.Error("default Active view included off-market item 950001")
	}
	// Verify tab order left to right: Active, All, Off-market.
	iActive := strings.Index(body, ">Active</a>")
	iAll := strings.Index(body, ">All</a>")
	iOff := strings.Index(body, ">Off-market</a>")
	if !(iActive >= 0 && iAll > iActive && iOff > iAll) {
		t.Errorf("tab order wrong: Active=%d All=%d Off-market=%d", iActive, iAll, iOff)
	}
	// Verify default ranking is newest first (950003 last_seen=now before 950002 last_seen=now-2h).
	if strings.Index(body, `pick=950003`) > strings.Index(body, `pick=950002`) {
		t.Error("default sort was not newest first (950003 should appear before 950002)")
	}

	// Exclude multi-item checkbox on Active tab hides bundled 950003 and keeps single-item 950002.
	_, exclActive := getAnon(t, app, "/market/abyssal/?exclude_multi=1")
	mustContain(t, "abyssal market exclude_multi active", exclActive, "1 rolled item", `pick=950002`, "Exclude multi-item")
	if strings.Contains(exclActive, `pick=950003`) {
		t.Error("exclude_multi=1 included bundled item 950003")
	}

	// All tab includes off-market 950001 as well.
	_, allBody := getAnon(t, app, "/market/abyssal/?status=all")
	mustContain(t, "abyssal market all", allBody, "3 rolled items", `pick=950001`, `pick=950002`, `pick=950003`)

	// Exclude multi-item on All tab drops bundled 950003 while keeping
	// single-item 950002 AND off-market 950001.
	_, exclAll := getAnon(t, app, "/market/abyssal/?status=all&exclude_multi=1")
	mustContain(t, "abyssal market exclude_multi all", exclAll, "2 rolled items", `pick=950001`, `pick=950002`, "Exclude multi-item")
	if strings.Contains(exclAll, `pick=950003`) {
		t.Error("status=all&exclude_multi=1 included bundled item 950003")
	}

	// Inspecting off-market 950001 shows canonical model stats, holdout
	// tooltip, full item link, and similar listed 950002.
	_, inspBody := getAnon(t, app, "/market/abyssal/?status=all&pick=950001")
	mustContain(t, "abyssal market inspector", inspBody,
		`/items/abyssal/950001/`,
		"Similar items listed now",
		`/contracts/search/98001/`,
		"220,000,000.00 ISK",
		"Medium, typically within 33%",
		"Tends to price about 8% high",
		"2,271 clean listings in this family (520 confirmed sales)",
		"newest 452 listings in this family, which the model had not seen when it priced them",
		"134 of those 452 were confirmed sales",
		"Model trained ",
		"Item scored ")
	if strings.Contains(inspBody, "priced without them") || strings.Contains(inspBody, "Tested on the ") {
		t.Error("inspector still contains old holdout wording")
	}

	// The inspector fragment answers a pick with the pane alone:
	// no results table, no filter form, close link back to the
	// same filtered view. Unknown items 404.
	code, frag := getAnon(t, app, "/market/abyssal/950001/panel?status=all&pick=950001")
	if code != http.StatusOK {
		t.Fatalf("GET inspector fragment = %d", code)
	}
	mustContain(t, "abyssal inspector fragment", frag,
		`class="l-pane l-pane--insp insp abm-insp"`,
		"Similar items listed now",
		`href="/market/abyssal/?status=all"`)
	if strings.Contains(frag, "abm-table") || strings.Contains(frag, "abm-filters") {
		t.Error("inspector fragment carried the results list or filter form")
	}
	if code, _ := getAnon(t, app, "/market/abyssal/999999/panel"); code != http.StatusNotFound {
		t.Errorf("GET unknown inspector fragment = %d, want 404", code)
	}

	// The rolled item page for 950001 shows the exact same model stats block and similar listed items.
	_, itemBody := getAnon(t, app, "/items/abyssal/950001/")
	mustContain(t, "item page model stats and similar listed", itemBody,
		"Similar items listed now",
		`/contracts/search/98001/`,
		"Medium, typically within 33%",
		"Tends to price about 8% high",
		"2,271 clean listings in this family (520 confirmed sales)",
		"134 of those 452 were confirmed sales",
		"Model trained ",
		"Item scored ")
	if strings.Contains(itemBody, "priced without them") || strings.Contains(itemBody, "Tested on the ") {
		t.Error("item page still contains old holdout wording")
	}
}
