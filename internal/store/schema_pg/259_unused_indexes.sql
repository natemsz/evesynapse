-- Indexes no query reads, written on every change of their tables:
-- nothing looks attackers up by alliance or best-price beats by station,
-- and the export of refused sale probes was made once and is gone.
DROP INDEX IF EXISTS kill_attackers_alliance_idx;
DROP INDEX IF EXISTS market_best_beats_pair_idx;
DROP INDEX IF EXISTS abyssal_sightings_403_backfill_idx;
