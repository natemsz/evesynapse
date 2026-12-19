-- Per-minute samples of the pg_stat_database cumulative counters
-- (temp_bytes, deadlocks) so the admin System tab can show a
-- 24-hour delta. The counters themselves never reset, so the
-- cumulative total alone cannot show a current rate. Rows are
-- pruned with the other per-minute stats after the 7-day window.
CREATE TABLE IF NOT EXISTS stats_db_minute (
    minute     TIMESTAMPTZ PRIMARY KEY,
    temp_bytes BIGINT NOT NULL DEFAULT 0,
    deadlocks  BIGINT NOT NULL DEFAULT 0
);
