-- Where stars, planets, moons, belts, stargates and NPC stations sit in
-- their system: metres from the star. The next static data import fills them.
ALTER TABLE sde_celestials
  ADD COLUMN x double precision NOT NULL DEFAULT 0,
  ADD COLUMN y double precision NOT NULL DEFAULT 0,
  ADD COLUMN z double precision NOT NULL DEFAULT 0;
ALTER TABLE sde_stations
  ADD COLUMN x double precision NOT NULL DEFAULT 0,
  ADD COLUMN y double precision NOT NULL DEFAULT 0,
  ADD COLUMN z double precision NOT NULL DEFAULT 0;
