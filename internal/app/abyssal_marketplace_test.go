package app

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestAbyssalMarketplaceBrowseAndSimilar verifies /market/abyssal/ lists
// both open and off-market rolled items, filters by status and family,
// and suggests currently-listed similar items when inspecting an off-market item.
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
		(950001, 60001, 30001, 47735, 9001, '[]', $1, $1, $1, 'stasis_web', 0.85, '{"20":0.85}', '[]', 250000000, 'ladder', 'between', 10, 1, $1),
		(950002, 60001, 30001, 47735, 9001, '[]', $1, $1, $1, 'stasis_web', 0.82, '{"20":0.82}', '[]', 230000000, 'ladder', 'between', 10, 1, $1)`, now)
	// Only 950002 is currently listed on an open contract; 950001 is off market.
	exec(`INSERT INTO pub_contracts (contract_id, region_id, type, issuer_id, issuer_corporation_id,
		title, price, buyout, reward, collateral, volume, start_location_id, end_location_id,
		date_issued, date_expired, days_to_complete, items_state, last_cycle, first_seen, last_seen)
		VALUES (98001, 10000002, 'item_exchange', 9001, 9801, 'Good Web', 220000000, 0, 0, 0, 0, 60003760, 0, $1, $2, 1, 'stored', 1, $1, $1)`,
		now.Add(-time.Hour), now.Add(7*24*time.Hour))
	exec(`INSERT INTO pub_contract_items (record_id, contract_id, type_id, item_id, quantity, is_included)
		VALUES (1, 98001, 60001, 950002, 1, true)`)

	code, body := getAnon(t, app, "/market/abyssal/")
	if code != http.StatusOK {
		t.Fatalf("GET /market/abyssal/ = %d", code)
	}
	mustContain(t, "abyssal market all", body,
		"2 rolled items",
		`pick=950001`,
		`pick=950002`,
		`/contracts/search/98001/`,
		"Off market")

	// Listed-only filter excludes off-market 950001.
	_, listedBody := getAnon(t, app, "/market/abyssal/?status=listed")
	mustContain(t, "abyssal market listed", listedBody, "1 rolled item", `pick=950002`)
	if strings.Contains(listedBody, `pick=950001`) {
		t.Error("status=listed included off-market item 950001")
	}

	// Inspecting off-market 950001 shows its full item link and suggests currently-listed 950002.
	_, inspBody := getAnon(t, app, "/market/abyssal/?pick=950001")
	mustContain(t, "abyssal market inspector", inspBody,
		`/items/abyssal/950001/`,
		"Similar items listed now",
		`/contracts/search/98001/`,
		"220,000,000.00 ISK")

	// The rolled item page for off-market 950001 also shows 950002 under Similar items listed now.
	_, itemBody := getAnon(t, app, "/items/abyssal/950001/")
	mustContain(t, "item page similar listed", itemBody,
		"Similar items listed now",
		`/contracts/search/98001/`)
}
