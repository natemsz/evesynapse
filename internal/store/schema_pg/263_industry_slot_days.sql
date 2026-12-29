-- What one job slot sells and spends in a day on each blueprint and
-- reaction formula, at full job times and before sales tax and broker
-- fees. The worker works it out once a day; the planners rank a reader's
-- own blueprints by it, with their skills and fees applied.
CREATE TABLE industry_slot_days (
  blueprint_type_id bigint PRIMARY KEY,
  is_reaction       boolean NOT NULL,
  type_id           bigint NOT NULL,
  sells             double precision NOT NULL,
  costs             double precision NOT NULL,
  blueprint_sold    boolean NOT NULL,
  computed_at       timestamptz NOT NULL
);
