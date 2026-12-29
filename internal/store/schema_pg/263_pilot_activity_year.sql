-- A pilot's activity counts the last 365 days on record: the year ending at
-- their own latest kill or loss. Each kill keeps the pilot's part in it for
-- that long, and the counted tables are made from those rows.
CREATE TABLE pilot_activity_kills (
  character_id  bigint NOT NULL,
  killmail_id   bigint NOT NULL,
  killmail_time timestamptz NOT NULL,
  system_id     bigint NOT NULL,
  attacker      boolean NOT NULL,
  ship_flown    bigint NOT NULL,
  final_blow    boolean NOT NULL,
  gang          bigint NOT NULL,
  victim        boolean NOT NULL,
  ship_lost     bigint NOT NULL,
  PRIMARY KEY (character_id, killmail_id)
);

-- Who a pilot flew with in that year, the ten they share most kills with.
CREATE TABLE pilot_activity_companions (
  character_id   bigint NOT NULL,
  companion_id   bigint NOT NULL,
  corporation_id bigint NOT NULL,
  alliance_id    bigint NOT NULL,
  kills          bigint NOT NULL,
  PRIMARY KEY (character_id, companion_id)
);

-- gathered_at: when the pilot's stored kills were read into
-- pilot_activity_kills. recount: a kill came since the last count.
ALTER TABLE pilot_activity_profiles
  DROP COLUMN mend_cursor_time,
  DROP COLUMN mend_cursor_id,
  DROP COLUMN mended_at,
  ADD COLUMN gathered_at timestamptz,
  ADD COLUMN companions_at timestamptz,
  ADD COLUMN recount boolean DEFAULT true NOT NULL;
CREATE INDEX pilot_activity_profiles_recount_idx ON pilot_activity_profiles (updated_at ASC NULLS FIRST, character_id) WHERE recount;
-- Permanent attacker lookup so dormant pilots whose kill_attackers rows
-- aged past two-year retention keep their most recent active year.
CREATE INDEX IF NOT EXISTS kill_involvement_char_idx ON kill_involvement (character_id, killmail_id DESC) WHERE character_id > 0;

DROP TABLE pilot_activity_applied;
