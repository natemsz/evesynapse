-- Track sale provenance and confirmed final_price on abyssal_sightings.
-- Provenance distinguishes esi_403_accepted, esi_204, and auction_bid.
-- ASCII-only SQL comments per es-gate.

ALTER TABLE abyssal_sightings
    ADD COLUMN IF NOT EXISTS sold_provenance text,
    ADD COLUMN IF NOT EXISTS final_price double precision;

UPDATE abyssal_sightings
SET sold_provenance = 'esi_204',
    final_price = COALESCE(final_price, price)
WHERE sold_at IS NOT NULL
  AND sold_provenance IS NULL;

CREATE INDEX IF NOT EXISTS abyssal_sightings_403_backfill_idx
    ON abyssal_sightings (departed_at DESC)
    WHERE depart_kind = 'vanished'
      AND contract_type = 'item_exchange'
      AND sale_probe_status = 403
      AND sold_at IS NULL;

UPDATE abyssal_sightings s
SET sold_provenance = 'auction_bid',
    final_price = COALESCE(s.final_price, s.top_bid)
WHERE s.contract_type = 'auction'
  AND s.depart_kind = 'expired'
  AND COALESCE(s.top_bid, 0) > 0
  AND COALESCE(s.bid_count, 0) > 0
  AND s.sold_provenance IS NULL
  AND NOT (COALESCE(s.abyssal_lines, 1) > 1 OR COALESCE(s.other_lines, 0) > 0 OR COALESCE(s.wanted_lines, 0) > 0);
