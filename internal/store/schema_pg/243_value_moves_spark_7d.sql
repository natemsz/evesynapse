-- 7-day sparkline alongside the 30-day line on market_value_moves so
-- Trends and Home Movers draw a line that matches the selected period,
-- plus credibility-weighted book_price (bookAt) on market_item_prices
-- so signals compare spot book price against VWAP (7d) without 14-day
-- anchor lag.
ALTER TABLE market_value_moves
    ADD COLUMN IF NOT EXISTS spark_7d TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS low_7d DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS high_7d DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS mean_7d DOUBLE PRECISION NOT NULL DEFAULT 0;

ALTER TABLE market_item_prices
    ADD COLUMN IF NOT EXISTS book_price DOUBLE PRECISION NOT NULL DEFAULT 0;
