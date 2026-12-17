-- Add per-family model corpus fingerprint, view-triggered rescore queue,
-- canonical holdout sales metrics, and partial index on scored_at for
-- bounded oldest-first candidate queries.
-- ASCII-only SQL comments per es-gate.

ALTER TABLE abyssal_items
    ADD COLUMN IF NOT EXISTS model_fingerprint text DEFAULT ''::text NOT NULL,
    ADD COLUMN IF NOT EXISTS rescore_requested_at timestamptz;

ALTER TABLE abyssal_family_fit
    ADD COLUMN IF NOT EXISTS model_fingerprint text DEFAULT ''::text NOT NULL,
    ADD COLUMN IF NOT EXISTS holdout_sales_n integer DEFAULT 0 NOT NULL,
    ADD COLUMN IF NOT EXISTS mae_sales double precision,
    ADD COLUMN IF NOT EXISTS bias_sales double precision;

CREATE INDEX IF NOT EXISTS abyssal_items_rescore_requested_idx
    ON abyssal_items (rescore_requested_at ASC, item_id ASC)
    WHERE rescore_requested_at IS NOT NULL;

CREATE INDEX IF NOT EXISTS abyssal_items_scored_at_idx
    ON abyssal_items (scored_at ASC, item_id ASC)
    WHERE scored_at IS NOT NULL;
