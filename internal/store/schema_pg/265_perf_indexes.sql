-- Index market_best_beats by (region_id, at) for the 12h station heat
-- rollup and 24h prune, and add partial fetched_at indexes on ready
-- pilot_records and corporation_records so drain queries avoid full
-- table scans on every cycle.
CREATE INDEX IF NOT EXISTS idx_market_best_beats_region_at
    ON market_best_beats (region_id, at);
CREATE INDEX IF NOT EXISTS idx_pilot_records_ready_fetched
    ON pilot_records (fetched_at) WHERE state = 'ready';
CREATE INDEX IF NOT EXISTS idx_corporation_records_ready_fetched
    ON corporation_records (fetched_at) WHERE state = 'ready';
