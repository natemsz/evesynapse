-- 7-day sparkline alongside the 30-day line on market_value_moves so
-- Trends and Home Movers draw a line that matches the selected period.
ALTER TABLE market_value_moves
    ADD COLUMN IF NOT EXISTS spark_7d TEXT NOT NULL DEFAULT '';
