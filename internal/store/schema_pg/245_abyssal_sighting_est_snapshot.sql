-- Snapshot the item's then-current EveSynapse estimate onto each sighting
-- when it is first opened so anti-echo damping survives later rescores.
ALTER TABLE abyssal_sightings
    ADD COLUMN IF NOT EXISTS est_value_at_seen DOUBLE PRECISION;

-- Backfill existing sightings from daily value history strictly before the
-- sighting's first_seen_at UTC day, falling back to abyssal_items.est_value
-- when scored_at still predates first_seen_at.
UPDATE abyssal_sightings s
SET est_value_at_seen = snap.est_value
FROM (
    SELECT s2.item_id, s2.contract_id,
        COALESCE(
            (
                SELECT d.value
                FROM abyssal_item_values_daily d
                WHERE d.item_id = s2.item_id
                  AND d.day < (s2.first_seen_at AT TIME ZONE 'UTC')::date
                  AND d.value > 0
                ORDER BY d.day DESC
                LIMIT 1
            ),
            (
                SELECT a.est_value
                FROM abyssal_items a
                WHERE a.item_id = s2.item_id
                  AND a.est_value > 0
                  AND a.scored_at IS NOT NULL
                  AND a.scored_at < s2.first_seen_at
            )
        ) AS est_value
    FROM abyssal_sightings s2
    WHERE s2.est_value_at_seen IS NULL
) snap
WHERE s.item_id = snap.item_id
  AND s.contract_id = snap.contract_id
  AND snap.est_value IS NOT NULL;
