-- Worker split telemetry (Main / Characters / off-cycle Market & Contracts)
-- and Characters lane history. Existing rows default to 0 so historical
-- windows continue to render cleanly.
ALTER TABLE stats_cycles
    ADD COLUMN IF NOT EXISTS chars_took_ms BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS market_took_ms BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS contracts_took_ms BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS char_lanes INTEGER NOT NULL DEFAULT 0;

ALTER TABLE stats_cycles_hourly
    ADD COLUMN IF NOT EXISTS chars_took_sum_ms BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS market_took_sum_ms BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS contracts_took_sum_ms BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS char_lanes_sum BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS char_lanes_max INTEGER NOT NULL DEFAULT 0;
