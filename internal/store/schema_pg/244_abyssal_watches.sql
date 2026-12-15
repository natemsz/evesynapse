-- Saved rolled-item watches: one row per user watch, matching either
-- the exact abyssal item or similar rolls within tolerance_pct on every
-- rolled attribute. Digest state keeps alerts to at most one per day.
CREATE TABLE IF NOT EXISTS abyssal_watches (
    id             BIGSERIAL PRIMARY KEY,
    user_id        BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    item_id        BIGINT NOT NULL DEFAULT 0,
    type_id        BIGINT NOT NULL,
    family         TEXT NOT NULL DEFAULT '',
    label          TEXT NOT NULL,
    roll_bands     JSONB NOT NULL DEFAULT '{}'::jsonb,
    tolerance_pct  DOUBLE PRECISION NOT NULL DEFAULT 10,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_alert_at  TIMESTAMPTZ,
    last_match_ids JSONB NOT NULL DEFAULT '[]'::jsonb
);
CREATE INDEX IF NOT EXISTS abyssal_watches_user_idx ON abyssal_watches (user_id, created_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS abyssal_watches_user_item_idx ON abyssal_watches (user_id, item_id) WHERE item_id > 0;
