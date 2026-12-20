-- The scanner and route pages need the latest sweep in a region,
-- including when the user filters out every opportunity.
CREATE INDEX idx_market_station_stats_stamp ON market_station_stats (region_id, updated_at);
CREATE INDEX idx_market_region_stats_stamp ON market_region_stats (region_id, updated_at);
