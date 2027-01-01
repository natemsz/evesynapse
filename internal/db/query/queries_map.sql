-- ---------------------------------------------------------------------
-- The universe map: the builder's reads over the SDE
-- geometry, and the one stored payload. Known space only: region IDs
-- from 11000000 up are wormhole space and the abyssal and void
-- pockets, none of which has a place on a stargate map.
-- ---------------------------------------------------------------------

-- name: ListMapSystems :many
SELECT system_id, name, region_id, constellation_id, security,
    x, y, z, position2d_x, position2d_y, faction_id, security_class
FROM sde_systems
WHERE region_id > 0 AND region_id < 11000000
  AND (x <> 0 OR y <> 0 OR z <> 0)
ORDER BY system_id;

-- The systems holding at least one NPC station: a prominence
-- input for the map's label tiers.
-- name: ListMapStationSystems :many
SELECT DISTINCT system_id FROM sde_stations
WHERE system_id > 0
ORDER BY 1;

-- name: ListMapRegions :many
SELECT region_id, name FROM sde_regions
WHERE region_id < 11000000
ORDER BY region_id;

-- name: ListMapConstellations :many
SELECT constellation_id, name, region_id FROM sde_constellations
WHERE region_id < 11000000
ORDER BY constellation_id;

-- Each stargate pair once (the dump lists both directions).
-- name: ListMapJumps :many
SELECT LEAST(from_system_id, to_system_id)::bigint AS a,
    GREATEST(from_system_id, to_system_id)::bigint AS b
FROM sde_system_jumps
GROUP BY 1, 2
ORDER BY 1, 2;

-- name: GetMapUniverseMeta :one
SELECT version, etag, systems, built_at FROM map_universe WHERE id = 1;

-- name: GetMapUniversePayload :one
SELECT etag, payload FROM map_universe WHERE id = 1;

-- name: UpsertMapUniverse :exec
INSERT INTO map_universe (id, version, etag, payload, systems, built_at)
VALUES (1, sqlc.arg(version)::integer, sqlc.arg(etag)::text, sqlc.arg(payload)::bytea,
    sqlc.arg(systems)::integer, sqlc.arg(built_at)::timestamptz)
ON CONFLICT (id) DO UPDATE SET
    version = EXCLUDED.version, etag = EXCLUDED.etag, payload = EXCLUDED.payload,
    systems = EXCLUDED.systems, built_at = EXCLUDED.built_at;

-- The live layers payload.
-- name: GetMapLayersMeta :one
SELECT sources, etag, built_at FROM map_layers WHERE id = 1;

-- name: GetMapLayersPayload :one
SELECT etag, payload FROM map_layers WHERE id = 1;

-- name: UpsertMapLayers :exec
INSERT INTO map_layers (id, sources, etag, payload, built_at)
VALUES (1, sqlc.arg(sources)::text, sqlc.arg(etag)::text, sqlc.arg(payload)::bytea,
    sqlc.arg(built_at)::timestamptz)
ON CONFLICT (id) DO UPDATE SET
    sources = EXCLUDED.sources, etag = EXCLUDED.etag,
    payload = EXCLUDED.payload, built_at = EXCLUDED.built_at;

-- ---------------------------------------------------------------------
-- Place activity: the collector's gate, the ingest-time
-- distillation into the per-system and per-region figures the place
-- pages read, and the pages' own bounded reads. The hourly history
-- itself is written with set-based inserts in the collector (the
-- guide-prices unnest pattern), not through queries here.
-- ---------------------------------------------------------------------

-- name: GetPlaceStatsMeta :one
SELECT kind, fetched_at, cached_until, source_etag FROM place_stats_meta
WHERE kind = sqlc.arg(kind)::text;

-- name: UpsertPlaceStatsMeta :exec
INSERT INTO place_stats_meta (kind, fetched_at, cached_until, source_etag)
VALUES (sqlc.arg(kind)::text, sqlc.arg(fetched_at)::timestamptz, sqlc.arg(cached_until)::timestamptz, sqlc.arg(source_etag)::text)
ON CONFLICT (kind) DO UPDATE SET
    fetched_at = EXCLUDED.fetched_at, cached_until = EXCLUDED.cached_until,
    source_etag = EXCLUDED.source_etag;

-- The 30-day retention, applied at ingest.
-- name: PruneSystemActivityHours :execrows
DELETE FROM system_activity_hours
WHERE hour < sqlc.arg(cutoff)::timestamptz;

-- name: ClearSystemActivityStats :exec
DELETE FROM system_activity_stats;

-- DistillSystemActivityStats rebuilds the per-system figures from
-- the hourly history as of a moment: the newest collected hour's
-- values count as "last hour" only while that hour is still current
-- (inside two hours of the moment); the 24h columns sum the
-- trailing day; the daily averages scale the trailing 7 days' sums
-- by the hours of collection behind them -- a system missing from
-- a collected hour had no activity that hour, so the denominator
-- is the collection's own coverage (the coverage CTE), which
-- hours_covered reports for the pages' partial-window labels.
-- Systems with no history inside 7 days get no row: their pages
-- show the not-collected state, not stale zeros.
-- name: DistillSystemActivityStats :exec
WITH coverage AS (
    SELECT COUNT(*)::int AS hours
    FROM (
        SELECT hour
        FROM system_activity_hours
        WHERE hour > sqlc.arg(now)::timestamptz - INTERVAL '7 days'
        GROUP BY hour
    ) h
),
latest AS (
    SELECT DISTINCT ON (h.system_id) h.system_id,
           h.ship_kills, h.pod_kills, h.npc_kills, h.ship_jumps
    FROM system_activity_hours h
    WHERE h.hour > sqlc.arg(now)::timestamptz - INTERVAL '2 hours'
    ORDER BY h.system_id, h.hour DESC
),
win AS (
    SELECT h.system_id,
           COALESCE(SUM(h.ship_kills) FILTER (WHERE h.hour > sqlc.arg(now)::timestamptz - INTERVAL '24 hours'), 0) AS sk24,
           COALESCE(SUM(h.pod_kills)  FILTER (WHERE h.hour > sqlc.arg(now)::timestamptz - INTERVAL '24 hours'), 0) AS pk24,
           COALESCE(SUM(h.npc_kills)  FILTER (WHERE h.hour > sqlc.arg(now)::timestamptz - INTERVAL '24 hours'), 0) AS nk24,
           COALESCE(SUM(h.ship_jumps) FILTER (WHERE h.hour > sqlc.arg(now)::timestamptz - INTERVAL '24 hours'), 0) AS j24,
           SUM(h.ship_kills) AS sk7, SUM(h.pod_kills) AS pk7,
           SUM(h.npc_kills) AS nk7, SUM(h.ship_jumps) AS j7
    FROM system_activity_hours h
    WHERE h.hour > sqlc.arg(now)::timestamptz - INTERVAL '7 days'
    GROUP BY h.system_id
)
INSERT INTO system_activity_stats (
    system_id, ship_kills_1h, pod_kills_1h, npc_kills_1h, jumps_1h,
    ship_kills_24h, pod_kills_24h, npc_kills_24h, jumps_24h,
    ship_kills_day, pod_kills_day, npc_kills_day, jumps_day,
    hours_covered, updated_at)
SELECT w.system_id,
       COALESCE(l.ship_kills, 0),
       COALESCE(l.pod_kills, 0),
       COALESCE(l.npc_kills, 0),
       COALESCE(l.ship_jumps, 0),
       w.sk24, w.pk24, w.nk24, w.j24,
       w.sk7 * 24.0 / GREATEST(c.hours, 1),
       w.pk7 * 24.0 / GREATEST(c.hours, 1),
       w.nk7 * 24.0 / GREATEST(c.hours, 1),
       w.j7 * 24.0 / GREATEST(c.hours, 1),
       c.hours,
       sqlc.arg(now)::timestamptz
FROM win w
CROSS JOIN coverage c
LEFT JOIN latest l ON l.system_id = w.system_id;

-- name: ClearRegionActivityStats :exec
DELETE FROM region_activity_stats;

-- DistillRegionActivityStats is DistillSystemActivityStats summed
-- over each region's member systems: reads the per-system rows just
-- written into system_activity_stats instead of rescanning the
-- hourly history.
-- name: DistillRegionActivityStats :exec
INSERT INTO region_activity_stats (
    region_id, ship_kills_1h, pod_kills_1h, npc_kills_1h, jumps_1h,
    ship_kills_24h, pod_kills_24h, npc_kills_24h, jumps_24h,
    ship_kills_day, pod_kills_day, npc_kills_day, jumps_day,
    hours_covered, updated_at)
SELECT s.region_id,
       SUM(a.ship_kills_1h)::bigint,
       SUM(a.pod_kills_1h)::bigint,
       SUM(a.npc_kills_1h)::bigint,
       SUM(a.jumps_1h)::bigint,
       SUM(a.ship_kills_24h)::bigint,
       SUM(a.pod_kills_24h)::bigint,
       SUM(a.npc_kills_24h)::bigint,
       SUM(a.jumps_24h)::bigint,
       SUM(a.ship_kills_day)::double precision,
       SUM(a.pod_kills_day)::double precision,
       SUM(a.npc_kills_day)::double precision,
       SUM(a.jumps_day)::double precision,
       MAX(a.hours_covered)::int,
       sqlc.arg(now)::timestamptz
FROM system_activity_stats a
JOIN sde_systems s ON s.system_id = a.system_id
GROUP BY s.region_id;

-- name: ClearSystemSovereignty :exec
DELETE FROM system_sovereignty;

-- The previous pass's faction names, so a pass whose factions fetch
-- failed keeps the names it already had instead of blanking them.
-- name: ListSystemSovereigntyFactionNames :many
SELECT system_id, faction_name FROM system_sovereignty
WHERE faction_id > 0 AND faction_name <> '';

-- name: GetSystemActivityStats :one
SELECT system_id, ship_kills_1h, pod_kills_1h, npc_kills_1h, jumps_1h,
       ship_kills_24h, pod_kills_24h, npc_kills_24h, jumps_24h,
       ship_kills_day, pod_kills_day, npc_kills_day, jumps_day,
       hours_covered, updated_at
FROM system_activity_stats
WHERE system_id = sqlc.arg(system_id)::bigint;

-- The same distilled figures for a set of systems at once: a
-- system's neighbours, for the workbench's gate cards.
-- name: ListSystemActivityStatsByIDs :many
SELECT system_id, ship_kills_1h, pod_kills_1h, npc_kills_1h, jumps_1h,
       ship_kills_24h, pod_kills_24h, npc_kills_24h, jumps_24h,
       ship_kills_day, pod_kills_day, npc_kills_day, jumps_day,
       hours_covered, updated_at
FROM system_activity_stats
WHERE system_id = ANY(sqlc.arg(system_ids)::bigint[]);

-- name: GetRegionActivityStats :one
SELECT region_id, ship_kills_1h, pod_kills_1h, npc_kills_1h, jumps_1h,
       ship_kills_24h, pod_kills_24h, npc_kills_24h, jumps_24h,
       ship_kills_day, pod_kills_day, npc_kills_day, jumps_day,
       hours_covered, updated_at
FROM region_activity_stats
WHERE region_id = sqlc.arg(region_id)::bigint;

-- name: GetSystemSovereignty :one
SELECT system_id, alliance_id, corporation_id, faction_id, faction_name, updated_at
FROM system_sovereignty
WHERE system_id = sqlc.arg(system_id)::bigint;

-- ListRegionSystemsWithActivity: one region's systems for its page,
-- with each system's trailing-24h kills and jumps from the distilled
-- stats (0 until collection reaches the system).
-- name: ListRegionSystemsWithActivity :many
SELECT s.system_id, s.name, s.security,
       COALESCE(st.ship_kills_24h, 0) AS ship_kills_24h,
       COALESCE(st.jumps_24h, 0) AS jumps_24h
FROM sde_systems s
LEFT JOIN system_activity_stats st ON st.system_id = s.system_id
WHERE s.region_id = sqlc.arg(region_id)::bigint
ORDER BY s.name;

-- CountRegionSystemsBySecurity: a region's systems split by the
-- display bands secRound gives (high from 0.45, low above 0, null at
-- or below 0), counted in SQL for the region's summary card.
-- name: CountRegionSystemsBySecurity :one
SELECT COUNT(*) FILTER (WHERE security >= 0.45)::bigint AS high,
       COUNT(*) FILTER (WHERE security > 0 AND security < 0.45)::bigint AS low,
       COUNT(*) FILTER (WHERE security <= 0)::bigint AS null_sec
FROM sde_systems
WHERE region_id = sqlc.arg(region_id)::bigint;

-- ListRegionSovereigntyBreakdown: a region's current holders by
-- systems held, most first; the caller bounds the list.
-- name: ListRegionSovereigntyBreakdown :many
SELECT sov.alliance_id, sov.corporation_id, sov.faction_id, sov.faction_name,
       COUNT(*)::bigint AS systems
FROM system_sovereignty sov
JOIN sde_systems s ON s.system_id = sov.system_id
WHERE s.region_id = sqlc.arg(region_id)::bigint
GROUP BY sov.alliance_id, sov.corporation_id, sov.faction_id, sov.faction_name
ORDER BY systems DESC, sov.alliance_id, sov.corporation_id, sov.faction_id
LIMIT sqlc.arg(lim)::bigint;

-- The small tracker map has two independent sources: the SDE
-- geometry and the sovereignty snapshot. Page reads only need hashes.
-- name: GetTerritoryMeta :one
SELECT source, etag FROM map_territory WHERE kind = $1;

-- name: GetTerritoryPayload :one
SELECT etag, payload FROM map_territory WHERE kind = $1;

-- name: UpsertTerritoryPayload :exec
INSERT INTO map_territory (kind, source, etag, payload)
VALUES ($1, $2, $3, $4)
ON CONFLICT (kind) DO UPDATE SET
    source = EXCLUDED.source, etag = EXCLUDED.etag, payload = EXCLUDED.payload;
