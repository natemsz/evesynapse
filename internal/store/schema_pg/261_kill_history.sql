-- What every pilot, corporation and alliance did each month, counted once
-- from the public archive of all killmails, up to and with the day in
-- kill_history. Later kills are in kill_entity_daily. Both tables are empty
-- until the archive's figures are loaded. An EVE id names one thing, so the
-- kind of entity is not stored.
CREATE TABLE kill_history (
  through date NOT NULL
);
CREATE UNIQUE INDEX kill_history_one_row ON kill_history ((true));

CREATE TABLE kill_entity_months (
  entity_id  bigint NOT NULL,
  month      date NOT NULL,
  kills      integer NOT NULL,
  solo       integer NOT NULL,
  losses     integer NOT NULL,
  isk_killed double precision NOT NULL,
  isk_lost   double precision NOT NULL,
  PRIMARY KEY (entity_id, month)
);
