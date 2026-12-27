package app

import (
	"context"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
)

func explainPlan(t *testing.T, ctx context.Context, app *Application, query string, args ...any) string {
	t.Helper()
	rows, err := app.db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, VERBOSE) "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN failed: %v\nquery:\n%s", err, query)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan EXPLAIN line: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("EXPLAIN rows err: %v", err)
	}
	return strings.Join(lines, "\n")
}

func TestPGTempSpillFixesPlansAndBehavior(t *testing.T) {
	ctx := context.Background()
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := app.db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}

	// 1. Verify abyssal_sightings_item_first_seen_idx exists and is used,
	//    and ListAbyssalCorpusByGroupNames picks the right winning sighting
	//    and relisted_cheaper flag without carrying attributes JSONB in its sort.
	t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	t1 := t0.Add(24 * time.Hour)
	exec(`INSERT INTO sde_groups (group_id, category_id, name) VALUES (9001, 7, 'Abyssal Test Group') ON CONFLICT (group_id) DO UPDATE SET name = EXCLUDED.name`)
	exec(`INSERT INTO sde_types (type_id, group_id, name, published, market_group_id) VALUES (47740, 9001, 'Abyssal Drone Damage Amplifier', 1, 0) ON CONFLICT (type_id) DO UPDATE SET group_id = EXCLUDED.group_id`)
	exec(`INSERT INTO abyssal_items (item_id, type_id, source_type_id, mutator_type_id, family, attributes, est_value, fetched_at, first_seen_at, last_seen_at, scored_at) VALUES
		(8101, 47740, 30001, 47735, 'dda', '[{"attribute_id":64,"value":25.5}]'::jsonb, 1000000000, $1, $1, $1, $1),
		(8102, 47740, 30001, 47735, 'dda', '[{"attribute_id":64,"value":22.0}]'::jsonb, 800000000, $1, $1, $1, $1),
		(8103, 47740, 30001, 47735, 'dda', '[{"attribute_id":64,"value":24.0}]'::jsonb, 900000000, $1, $1, $1, $1)`, t0)
	// 8101: vanished at 2B, then relisted cheaper at 1.5B -> latest 1.5B wins,
	// relisted_cheaper=false. 8102: single vanished at 1B ->
	// relisted_cheaper=false. 8103: vanished at 2B, later auction expired with
	// no bids at lower price -> vanished wins with relisted_cheaper=true.
	exec(`INSERT INTO abyssal_sightings (item_id, contract_id, contract_type, price, region_id, location_id, first_seen_at, last_seen_at, departed_at, depart_kind) VALUES
		(8101, 50001, 'item_exchange', 2000000000, 10000002, 60003760, $1, $1, $2, 'vanished'),
		(8101, 50002, 'item_exchange', 1500000000, 10000002, 60003760, $2, $2, NULL, ''),
		(8102, 50003, 'item_exchange', 1000000000, 10000002, 60003760, $1, $1, $2, 'vanished'),
		(8103, 50004, 'item_exchange', 2000000000, 10000002, 60003760, $1, $1, $2, 'vanished'),
		(8103, 50005, 'auction', 1200000000, 10000002, 60003760, $2, $2, $2, 'expired')`, t0, t1)

	corpusRows, err := q.ListAbyssalCorpusByGroupNames(ctx, []string{"Abyssal Test Group"})
	if err != nil {
		t.Fatalf("ListAbyssalCorpusByGroupNames: %v", err)
	}
	if len(corpusRows) != 3 {
		t.Fatalf("corpus rows = %d, want 3", len(corpusRows))
	}
	byItem := map[int64]db.ListAbyssalCorpusByGroupNamesRow{}
	for _, r := range corpusRows {
		byItem[r.ItemID] = r
	}
	if byItem[8101].Price != 1500000000 {
		t.Errorf("item 8101 winning price = %v, want 1500000000 (later cheaper listing beats relisted vanished)", byItem[8101].Price)
	}
	if byItem[8102].Price != 1000000000 || byItem[8102].DepartKind != "vanished" || byItem[8102].RelistedCheaper {
		t.Errorf("item 8102 = %+v, want price=1e9 vanished relisted_cheaper=false", byItem[8102])
	}
	if byItem[8103].Price != 2000000000 || !byItem[8103].RelistedCheaper {
		t.Errorf("item 8103 = %+v, want price=2e9 relisted_cheaper=true", byItem[8103])
	}

	var idxDef string
	if err := app.db.QueryRowContext(ctx, `SELECT indexdef FROM pg_indexes WHERE tablename = 'abyssal_sightings' AND indexname = 'abyssal_sightings_item_first_seen_idx'`).Scan(&idxDef); err != nil {
		t.Fatalf("abyssal_sightings_item_first_seen_idx missing: %v", err)
	}
	if !strings.Contains(idxDef, "item_id, first_seen_at DESC") {
		t.Errorf("unexpected indexdef: %s", idxDef)
	}

	// Verify EXPLAIN plan inside a read-only transaction (so SET LOCAL never leaks to the pool).
	tx, err := app.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SET LOCAL enable_seqscan = off`); err != nil {
		t.Fatalf("set local enable_seqscan: %v", err)
	}
	rows, err := tx.QueryContext(ctx, `EXPLAIN (ANALYZE, BUFFERS) WITH best_sighting AS (
		SELECT DISTINCT ON (a.item_id) a.item_id, s.contract_id, g.name AS group_name
		FROM sde_groups g
		JOIN sde_types t ON t.group_id = g.group_id
		JOIN abyssal_items a ON a.type_id = t.type_id
		JOIN abyssal_sightings s ON s.item_id = a.item_id
		WHERE g.name = ANY($1::text[])
		  AND ((s.contract_type = 'item_exchange' AND s.price > 0)
		       OR (s.contract_type = 'auction' AND s.depart_kind = 'expired' AND COALESCE(s.top_bid, 0) > 0 AND COALESCE(s.bid_count, 0) > 0))
		ORDER BY a.item_id,
		  (s.sold_at IS NOT NULL OR (s.contract_type = 'auction' AND s.depart_kind = 'expired' AND COALESCE(s.top_bid, 0) > 0 AND COALESCE(s.bid_count, 0) > 0)) DESC,
		  (s.depart_kind = 'vanished' AND COALESCE(s.sale_probe_status, 0) <> 200 AND NOT EXISTS (
		      SELECT 1 FROM abyssal_sightings s2
		      WHERE s2.item_id = s.item_id AND s2.contract_id <> s.contract_id AND s2.first_seen_at >= s.first_seen_at AND s2.price > 0 AND s2.price < s.price
		  )) DESC,
		  s.first_seen_at DESC,
		  s.contract_id DESC
	)
	SELECT a.item_id, a.attributes, b.group_name,
	  (s.contract_type = 'item_exchange' AND s.depart_kind = 'vanished' AND s.sold_at IS NULL AND EXISTS (
	      SELECT 1 FROM abyssal_sightings r
	      WHERE r.item_id = s.item_id AND r.contract_id <> s.contract_id AND r.first_seen_at >= s.first_seen_at AND r.price > 0 AND r.price < s.price
	  ))::bool AS relisted_cheaper
	FROM best_sighting b
	JOIN abyssal_items a ON a.item_id = b.item_id
	JOIN abyssal_sightings s ON s.item_id = b.item_id AND s.contract_id = b.contract_id`, []string{"Abyssal Test Group"})
	if err != nil {
		t.Fatalf("EXPLAIN abyssal corpus: %v", err)
	}
	var abyssalPlanLines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan: %v", err)
		}
		abyssalPlanLines = append(abyssalPlanLines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("EXPLAIN rows err: %v", err)
	}
	rows.Close()
	_ = tx.Rollback()
	abyssalPlan := strings.Join(abyssalPlanLines, "\n")
	if !strings.Contains(abyssalPlan, "abyssal_sightings_item_first_seen_idx") {
		t.Errorf("expected abyssal_sightings_item_first_seen_idx in plan:\n%s", abyssalPlan)
	}
	if strings.Contains(abyssalPlan, "external merge") || strings.Contains(abyssalPlan, "temp written") {
		t.Errorf("unexpected temp spill in abyssal corpus plan:\n%s", abyssalPlan)
	}

	// 2. Verify ListSearchIndexPilotRecords has NO Sort node (zero payload sort spill).
	bigPayload := `{"profile":{"name":"Pilot One","bio":"` + strings.Repeat("x", 4096) + `"}}`
	exec(`INSERT INTO pilot_records (character_id, payload, state, fetched_at) VALUES
		(91001, $1, 'ready', $2),
		(91002, $1, 'ready', $2)`, bigPayload, t0)
	pilotPlan := explainPlan(t, ctx, app, `SELECT character_id, payload FROM pilot_records WHERE state = 'ready' AND payload != ''`)
	if strings.Contains(pilotPlan, "Sort") {
		t.Errorf("ListSearchIndexPilotRecords still has a Sort node:\n%s", pilotPlan)
	}
	if strings.Contains(pilotPlan, "temp written") {
		t.Errorf("ListSearchIndexPilotRecords spilled temp:\n%s", pilotPlan)
	}
	pilotRows, err := q.ListSearchIndexPilotRecords(ctx)
	if err != nil {
		t.Fatalf("ListSearchIndexPilotRecords: %v", err)
	}
	if len(pilotRows) < 2 {
		t.Fatalf("pilotRows = %d, want >= 2", len(pilotRows))
	}

	// 3. Verify per-pass corpusCache prevents re-querying the same SDE group on chunk 2.
	corpusCache := map[string][]db.ListAbyssalCorpusByGroupNamesRow{}
	dueChunk1 := []db.ListAbyssalItemsDueScoringRow{{
		ItemID: 8101, TypeID: 47740, SourceTypeID: 30001, MutatorTypeID: 47735,
		Attributes: []byte(`[{"attribute_id":64,"value":25.5}]`),
	}}
	dueChunk2 := []db.ListAbyssalItemsDueScoringRow{{
		ItemID: 8102, TypeID: 47740, SourceTypeID: 30001, MutatorTypeID: 47735,
		Attributes: []byte(`[{"attribute_id":64,"value":22.0}]`),
	}}
	_ = app.scoreAbyssalRowsWithCache(ctx, dueChunk1, t1, corpusCache)
	cached, ok := corpusCache["Abyssal Test Group"]
	if !ok || len(cached) != 3 {
		t.Fatalf("corpusCache after chunk 1: ok=%v len=%d, want ok=true len=3", ok, len(cached))
	}
	exec(`DELETE FROM abyssal_sightings WHERE item_id IN (8101, 8102, 8103)`)
	_ = app.scoreAbyssalRowsWithCache(ctx, dueChunk2, t1, corpusCache)
	if len(corpusCache["Abyssal Test Group"]) != 3 {
		t.Fatalf("corpusCache after chunk 2 = %d, want 3 (reused without re-query)", len(corpusCache["Abyssal Test Group"]))
	}

	// 4. Verify MergeMarketMoversRankedForRegion / refreshMarketMoversRanked
	// runs cleanly with SET LOCAL work_mem.
	exec(`INSERT INTO sde_types (type_id, group_id, name, published, market_group_id) VALUES
		(92001, 9001, 'Mover Test A', 1, 1),
		(92002, 9001, 'Mover Test B', 1, 1)
		ON CONFLICT (type_id) DO NOTHING`)
	exec(`INSERT INTO market_region_stats (region_id, type_id, best_sell, best_buy, sell_orders, buy_orders, sell_volume, buy_volume, avg_daily_volume, avg_orders_7d, avg_vol_7d, avg_vol_30d, isk_traded_7d, ma_trend_pct, mover_hold_days, volatility_30d, updated_at) VALUES
		(10000002, 92001, 110, 95, 10, 10, 1000, 1000, 50, 20, 50, 40, 5000000, 5.0, 5, 4.0, $1),
		(10000002, 92002, 220, 190, 10, 10, 1000, 1000, 50, 20, 50, 40, 5000000, 8.0, 5, 4.0, $1)`, t1)
	exec(`INSERT INTO market_item_prices (region_id, type_id, buy, sell, mark, mark_unconstrained, raw_best_buy, raw_best_sell, ask_best, bid_best, h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust, sell_near_orders, buy_near_orders, daily_volume_14d, confidence, source, updated_at) VALUES
		(10000002, 92001, 95, 110, 110, 110, 95, 110, 110, 95, 0, 0, 0, 0.5, 0.5, 0.5, 5, 5, 50, 'high', 'region_microstructure', $1),
		(10000002, 92002, 190, 220, 220, 220, 190, 220, 220, 190, 0, 0, 0, 0.5, 0.5, 0.5, 5, 5, 50, 'high', 'region_microstructure', $1)`, t1)
	exec(`INSERT INTO market_value_moves (region_id, type_id, chg_1d, chg_7d, chg_30d, swing_30d, signal, updated_at) VALUES
		(10000002, 92001, 5.0, 10.0, 15.0, 4.0, 'Supported', $1),
		(10000002, 92002, 8.0, 20.0, 25.0, 4.0, 'Supported', $1)`, t1)

	if err := app.refreshMarketMoversRanked(ctx, 10000002, t1); err != nil {
		t.Fatalf("refreshMarketMoversRanked: %v", err)
	}
	var rankedType int64
	if err := app.db.QueryRowContext(ctx, `SELECT type_id FROM market_movers_ranked WHERE region_id = 10000002 AND sort_by = 'confirmed' AND mode = 'rising' AND period = 7 AND rank = 1`).Scan(&rankedType); err != nil {
		t.Fatalf("query ranked mover: %v", err)
	}
	if rankedType != 92002 {
		t.Errorf("rank 1 confirmed rising 7d = %d, want 92002", rankedType)
	}

	// 5. Name searches and the abyssal marketplace search pick ids
	// first; behavior and page order hold with wide payloads and
	// JSONB joining back only for the returned rows.
	nameRows, err := q.SearchPilotRecordsByName(ctx, "pilot one")
	if err != nil {
		t.Fatalf("SearchPilotRecordsByName: %v", err)
	}
	if len(nameRows) != 2 || nameRows[0].CharacterID != 91001 || len(nameRows[0].Payload) == 0 {
		t.Errorf("SearchPilotRecordsByName = %+v, want both pilots with payloads in id order", nameRows)
	}
	// The scoring-cache checks above rescore 8101 and 8102 and move
	// their estimates; restore the seeded values the page order pins.
	exec(`UPDATE abyssal_items SET family = 'dda', est_value = CASE item_id
		WHEN 8101 THEN 1000000000 WHEN 8102 THEN 800000000 ELSE 900000000 END
		WHERE item_id IN (8101, 8102, 8103)`)
	page, err := q.SearchAbyssalMarketplace(ctx, db.SearchAbyssalMarketplaceParams{
		SortBy: "est_desc", NowAt: t1, ListedMode: "all",
		ScoreMin: -1, EstMin: -1, EstMax: -1, DerivedMin: -1,
		RollBands: []byte("{}"), PageLimit: 2,
	})
	if err != nil {
		t.Fatalf("SearchAbyssalMarketplace: %v", err)
	}
	if len(page) != 2 || page[0].ItemID != 8101 || page[1].ItemID != 8103 || len(page[0].Attributes) == 0 {
		t.Errorf("SearchAbyssalMarketplace page = %+v, want 8101 then 8103 with attributes", page)
	}

	// 6. The db counter baseline picks the newest sample at or
	// before the cutoff, else the oldest sample held.
	for _, sample := range []db.UpsertStatsDBParams{
		{Minute: t0, TempBytes: 1000, Deadlocks: 3},
		{Minute: t1, TempBytes: 2500, Deadlocks: 5},
	} {
		if err := q.UpsertStatsDB(ctx, sample); err != nil {
			t.Fatalf("UpsertStatsDB: %v", err)
		}
	}
	base, err := q.GetStatsDBBaseline(ctx, t0.Add(12*time.Hour))
	if err != nil || base.TempBytes != 1000 || base.Deadlocks != 3 {
		t.Errorf("GetStatsDBBaseline at cutoff = %+v, %v; want the t0 sample", base, err)
	}
	base, err = q.GetStatsDBBaseline(ctx, t0.Add(-time.Hour))
	if err != nil || base.TempBytes != 1000 {
		t.Errorf("GetStatsDBBaseline before samples = %+v, %v; want the oldest sample", base, err)
	}
}
