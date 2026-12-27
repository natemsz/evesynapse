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

-- What an item sold for in each month before the site kept daily prices of
-- its own: the median day of the game's trade history, in The Forge or, where
-- nobody sold one there, all regions. It values kills from before then. Empty
-- until loaded.
CREATE TABLE market_item_price_monthly (
  type_id bigint NOT NULL,
  month   date NOT NULL,
  price   double precision NOT NULL,
  PRIMARY KEY (type_id, month)
);
