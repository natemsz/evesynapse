-- Per-type_id abyssal model fit statistics so multi-size families
-- (MWD, afterburner, shield boosters, armor repairers, armor plates, etc.)
-- report confidence, bias, error, and training counts for the item's own
-- size/kind rather than a family-wide blend. Tier-2 pooled items fall back
-- to abyssal_family_fit when no type_id row exists.
CREATE TABLE IF NOT EXISTS abyssal_type_fit (
    type_id          BIGINT PRIMARY KEY,
    family           TEXT NOT NULL,
    comps            BIGINT NOT NULL DEFAULT 0,
    n_eff            DOUBLE PRECISION NOT NULL DEFAULT 0,
    holdout_n        BIGINT NOT NULL DEFAULT 0,
    sales_n          BIGINT NOT NULL DEFAULT 0,
    mae_ladder       DOUBLE PRECISION,
    mae_model        DOUBLE PRECISION,
    bias_model       DOUBLE PRECISION,
    use_model        BOOLEAN NOT NULL DEFAULT false,
    fitted_at        TIMESTAMPTZ NOT NULL,
    model_fingerprint TEXT NOT NULL DEFAULT '',
    holdout_sales_n  INTEGER NOT NULL DEFAULT 0,
    mae_sales        DOUBLE PRECISION,
    bias_sales       DOUBLE PRECISION
);

CREATE INDEX IF NOT EXISTS abyssal_type_fit_family_idx
    ON abyssal_type_fit (family);
