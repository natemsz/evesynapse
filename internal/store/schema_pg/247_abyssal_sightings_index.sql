-- Index abyssal_sightings by (item_id, first_seen_at DESC, contract_id DESC)
-- with price included so correlated relisting EXISTS/NOT EXISTS checks in
-- ListAbyssalCorpusByGroupNames run as index-only lookups without sorting or
-- scanning wide sighting rows.
CREATE INDEX IF NOT EXISTS abyssal_sightings_item_first_seen_idx
    ON abyssal_sightings (item_id, first_seen_at DESC, contract_id DESC)
    INCLUDE (price);
