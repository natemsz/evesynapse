-- ---------------------------------------------------------------------
-- Pilot intel (pilot_intel.go): what our killboard, the reader's intel
-- channels and their own scans say about one pilot. Kills count only
-- when public (posted to zKillboard); NPC kills never.
-- ---------------------------------------------------------------------

-- The pilot's latest public kills and losses, newest first.
-- The kills half walks the pilot's own entries in
-- kill_attackers_char_idx (character_id, killmail_id DESC):
-- killmail ids rise with kill time, so the newest ids are the
-- newest kills. Ordering it by killmail_time instead lets the
-- planner walk every kill by time probing for the pilot, which for
-- a pilot with no kills reads the whole table (5 s on prod).
-- The losses half names victim_character_id > 0 for the same reason
-- the kills half names character_id > 0: both indexes are partial,
-- and a cached generic plan can only use them when the query repeats
-- their condition (without it, 22 s on prod for a pilot with no losses).
-- name: ListPilotRecentKills :many
WITH pilot_kills AS (
    (SELECT k.killmail_id, k.killmail_time, k.system_id, k.ship_type_id, k.victim_character_id,
            COALESCE(k.value_ours, k.value_zkill, 0)::float8 AS value,
            true AS lost,
            COALESCE((SELECT a.ship_type_id FROM kill_attackers a WHERE a.killmail_id = k.killmail_id AND a.character_id = sqlc.arg(character_id) LIMIT 1), 0)::bigint AS flew
     FROM kills k
     WHERE k.victim_character_id = sqlc.arg(character_id) AND k.victim_character_id > 0 AND k.public AND NOT k.npc
     ORDER BY k.killmail_time DESC LIMIT sqlc.arg(max_rows)::int)
    UNION ALL
    (SELECT k.killmail_id, k.killmail_time, k.system_id, k.ship_type_id, k.victim_character_id,
            COALESCE(k.value_ours, k.value_zkill, 0)::float8 AS value,
            false AS lost,
            a.ship_type_id AS flew
     FROM kill_attackers a
     JOIN kills k ON k.killmail_id = a.killmail_id
     WHERE a.character_id = sqlc.arg(character_id) AND a.character_id > 0 AND k.victim_character_id <> sqlc.arg(character_id) AND k.public AND NOT k.npc
     ORDER BY a.character_id, a.killmail_id DESC LIMIT sqlc.arg(max_rows)::int)
    UNION ALL
    (SELECT k.killmail_id, k.killmail_time, k.system_id, k.ship_type_id, k.victim_character_id,
            COALESCE(k.value_ours, k.value_zkill, 0)::float8 AS value,
            false AS lost,
            0::bigint AS flew
     FROM kill_involvement i
     JOIN kills k ON k.killmail_id = i.killmail_id
     WHERE i.character_id = sqlc.arg(character_id) AND i.character_id > 0 AND k.victim_character_id <> sqlc.arg(character_id) AND k.public AND NOT k.npc
       AND NOT EXISTS (SELECT 1 FROM kill_attackers a WHERE a.killmail_id = i.killmail_id AND a.character_id = sqlc.arg(character_id))
     ORDER BY i.character_id, i.killmail_id DESC LIMIT sqlc.arg(max_rows)::int)
)
SELECT killmail_id, killmail_time, system_id, ship_type_id, victim_character_id, value, lost, flew
FROM pilot_kills
ORDER BY killmail_time DESC, killmail_id DESC
LIMIT sqlc.arg(max_rows)::int;

-- Latest public non-NPC kill time recorded for a pilot in kill_entity_feed
-- at or after min_time (instant probe on kill_entity_feed_page_idx).
-- name: GetPilotLatestFeedTime :one
SELECT killmail_time FROM kill_entity_feed
WHERE kind = 'character' AND entity_id = sqlc.arg(character_id)::bigint
  AND killmail_time >= sqlc.arg(min_time)::timestamptz
ORDER BY killmail_time DESC, killmail_id DESC
LIMIT 1;
-- Who the pilot flies with: the pilots on the same kills, most first. Only
-- the pilot's newest max_kills kills in the window count, so a pilot with
-- thousands of fleet kills costs no more than any other. Each companion's
-- corporation and alliance come from the same latest shared kill.
-- name: ListPilotCompanions :many
WITH mine AS (
    SELECT a.killmail_id, k.killmail_time
    FROM kill_attackers a
    JOIN kills k ON k.killmail_id = a.killmail_id
    WHERE a.character_id = sqlc.arg(character_id) AND a.character_id > 0 AND k.public AND NOT k.npc
      AND k.killmail_time >= sqlc.arg(since)::timestamptz
      AND k.killmail_time <= sqlc.arg(until)::timestamptz
    ORDER BY k.killmail_time DESC, a.killmail_id DESC
    LIMIT sqlc.arg(max_kills)::int
), top AS (
    SELECT o.character_id, COUNT(DISTINCT o.killmail_id)::bigint AS n
    FROM mine
    JOIN kill_attackers o ON o.killmail_id = mine.killmail_id AND o.character_id <> sqlc.arg(character_id) AND o.character_id > 0
    GROUP BY o.character_id
    ORDER BY n DESC, o.character_id
    LIMIT 10
)
SELECT t.character_id,
       COALESCE(lat.corporation_id, 0)::bigint AS corporation_id,
       COALESCE(lat.alliance_id, 0)::bigint AS alliance_id,
       t.n
FROM top t
LEFT JOIN LATERAL (
    SELECT o.corporation_id, o.alliance_id
    FROM mine m
    JOIN kill_attackers o ON o.killmail_id = m.killmail_id AND o.character_id = t.character_id
    ORDER BY m.killmail_time DESC, m.killmail_id DESC
    LIMIT 1
) lat ON true
ORDER BY t.n DESC, t.character_id;

-- Intel reports naming the pilot, in channels the reader can read.
-- name: ListReportsNaming :many
SELECT id, channel_id, system_id, reporter, text, hostiles, clear, seen_at
FROM intel_reports
WHERE channel_id = ANY(sqlc.arg(channel_ids)::bigint[])
  AND seen_at >= sqlc.arg(since)::timestamptz
  AND text ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
ORDER BY seen_at DESC LIMIT 10;

-- The reader's own local scans with the pilot in them.
-- name: ListScansWithPilot :many
SELECT id, system_id, created_at FROM scans
WHERE kind = 'local'
  AND ((sqlc.arg(user_id)::bigint > 0 AND user_id = sqlc.arg(user_id)::bigint AND user_id > 0) OR id = ANY(sqlc.arg(ids)::text[]))
  AND result::jsonb -> 'local' -> 'pilots' @> jsonb_build_array(jsonb_build_object('id', sqlc.arg(character_id)::bigint))
ORDER BY created_at DESC LIMIT 10;

-- Known hostiles.
-- name: AddIntelWatch :exec
INSERT INTO intel_watch (channel_id, character_id, note, added_by, added_at)
VALUES (sqlc.arg(channel_id), sqlc.arg(character_id), sqlc.arg(note), sqlc.arg(added_by), sqlc.arg(added_at))
ON CONFLICT (channel_id, character_id) DO UPDATE SET note = EXCLUDED.note;

-- name: RemoveIntelWatch :exec
DELETE FROM intel_watch WHERE channel_id = sqlc.arg(channel_id) AND character_id = sqlc.arg(character_id);

-- name: ListIntelWatch :many
SELECT channel_id, character_id, note, added_at FROM intel_watch
WHERE channel_id = ANY(sqlc.arg(channel_ids)::bigint[])
ORDER BY added_at DESC;

-- Pilot activity profiles (pilot_activity.go): the
-- stored aggregates the pilot page's activity section reads.
-- Written at ingest only: the one-time history backfill of a
-- pilot met in a reading, and the live kill stream for pilots
-- who have one.

-- name: GetPilotActivityProfile :one
SELECT character_id, backfilled_at, updated_at, kills, losses, final_blows,
       gang_total, gang_samples, usual_ship_type_id, last_active_at, gathered_at, companions_at
FROM pilot_activity_profiles
WHERE character_id = sqlc.arg(character_id);

-- The backfill claims a pilot before fetching: the row's presence
-- is what lets the live stream maintain the profile meanwhile.
-- name: ClaimPilotActivityProfile :exec
INSERT INTO pilot_activity_profiles (character_id, updated_at)
VALUES (sqlc.arg(character_id), sqlc.arg(updated_at))
ON CONFLICT (character_id) DO NOTHING;

-- name: MarkPilotActivityBackfilled :exec
UPDATE pilot_activity_profiles
SET backfilled_at = sqlc.arg(backfilled_at), updated_at = sqlc.arg(backfilled_at)
WHERE character_id = sqlc.arg(character_id);

-- Profiles backfilled before kill involvement became
-- permanent: their stored involvement was pruned before it
-- was kept, so the restoration pass offers them for one
-- fresh walk. A bounded batch, most recently active first.
-- name: ListStalePilotProfiles :many
SELECT character_id FROM pilot_activity_profiles
WHERE backfilled_at IS NOT NULL AND backfilled_at < sqlc.arg(before)::timestamptz
AND EXISTS (SELECT 1 FROM characters c WHERE c.character_id = pilot_activity_profiles.character_id)
ORDER BY last_active_at DESC NULLS LAST, character_id
LIMIT sqlc.arg(max_rows)::bigint;

-- The pilots with a profile among some pilots each get their part in one
-- kill, and are counted again. Nobody else is kept, and a kill already kept
-- is left as it is.
-- name: AddPilotActivityKill :execrows
WITH part AS (
    INSERT INTO pilot_activity_kills (character_id, killmail_id, killmail_time, system_id,
        attacker, ship_flown, final_blow, gang, victim, ship_lost)
    SELECT p.character_id, sqlc.arg(killmail_id)::bigint, sqlc.arg(killmail_time)::timestamptz, sqlc.arg(system_id)::bigint,
        t.attacker, t.ship_flown, t.final_blow, sqlc.arg(gang)::bigint, t.victim, t.ship_lost
    FROM (SELECT unnest(sqlc.arg(character_ids)::bigint[]) AS character_id, unnest(sqlc.arg(attackers)::boolean[]) AS attacker,
        unnest(sqlc.arg(ships_flown)::bigint[]) AS ship_flown, unnest(sqlc.arg(final_blows)::boolean[]) AS final_blow,
        unnest(sqlc.arg(victims)::boolean[]) AS victim, unnest(sqlc.arg(ships_lost)::bigint[]) AS ship_lost) t
    JOIN pilot_activity_profiles p ON p.character_id = t.character_id
    ON CONFLICT DO NOTHING
    RETURNING character_id
)
UPDATE pilot_activity_profiles SET recount = true
WHERE character_id IN (SELECT character_id FROM part);

-- name: ListPilotsToRecount :many
SELECT character_id, gathered_at, companions_at FROM pilot_activity_profiles
WHERE recount
ORDER BY updated_at ASC NULLS FIRST, character_id
LIMIT sqlc.arg(max_rows)::bigint;

-- A pilot's part in every stored public non-NPC kill of their last 365
-- UTC calendar days on record (inclusive of the boundary UTC day, matching
-- kill_entity_daily). Finds the latest kill via indexed LIMIT 1 probes
-- across victims, attackers, and permanent kill_involvement (so dormant
-- pilots whose two-year kill_attackers rows were pruned keep their year).
-- name: GatherPilotActivityKills :exec
WITH latest AS (
    SELECT MAX(killmail_time) AS t FROM (
        (SELECT k.killmail_time FROM kills k
         WHERE k.victim_character_id = sqlc.arg(character_id)::bigint AND k.victim_character_id > 0 AND k.public AND NOT k.npc
         ORDER BY k.killmail_time DESC LIMIT 1)
        UNION ALL
        (SELECT k.killmail_time FROM kill_attackers a JOIN kills k ON k.killmail_id = a.killmail_id
         WHERE a.character_id = sqlc.arg(character_id)::bigint AND a.character_id > 0 AND k.public AND NOT k.npc
         ORDER BY a.character_id, a.killmail_id DESC LIMIT 1)
        UNION ALL
        (SELECT k.killmail_time FROM kill_involvement i JOIN kills k ON k.killmail_id = i.killmail_id
         WHERE i.character_id = sqlc.arg(character_id)::bigint AND i.character_id > 0 AND k.public AND NOT k.npc
         ORDER BY i.character_id, i.killmail_id DESC LIMIT 1)
    ) u
), cutoff AS (
    SELECT (date_trunc('day', t AT TIME ZONE 'UTC') - INTERVAL '364 days') AT TIME ZONE 'UTC' AS since
    FROM latest WHERE t IS NOT NULL
), ids AS (
    SELECT k.killmail_id FROM kills k, cutoff c
    WHERE k.victim_character_id = sqlc.arg(character_id)::bigint AND k.victim_character_id > 0
      AND k.public AND NOT k.npc AND k.killmail_time >= c.since
    UNION
    SELECT k.killmail_id FROM kill_attackers a JOIN kills k ON k.killmail_id = a.killmail_id, cutoff c
    WHERE a.character_id = sqlc.arg(character_id)::bigint AND a.character_id > 0
      AND k.public AND NOT k.npc AND k.killmail_time >= c.since
    UNION
    SELECT k.killmail_id FROM kill_involvement i JOIN kills k ON k.killmail_id = i.killmail_id, cutoff c
    WHERE i.character_id = sqlc.arg(character_id)::bigint AND i.character_id > 0
      AND k.public AND NOT k.npc AND k.killmail_time >= c.since
)
INSERT INTO pilot_activity_kills (character_id, killmail_id, killmail_time, system_id,
    attacker, ship_flown, final_blow, gang, victim, ship_lost)
SELECT sqlc.arg(character_id)::bigint, k.killmail_id, k.killmail_time, k.system_id,
    (a.killmail_id IS NOT NULL) OR (k.victim_character_id <> sqlc.arg(character_id)::bigint AND EXISTS (
        SELECT 1 FROM kill_involvement i WHERE i.killmail_id = k.killmail_id AND i.character_id = sqlc.arg(character_id)::bigint
    )),
    COALESCE(a.ship_type_id, 0), COALESCE(a.final_blow, false), k.attacker_count,
    k.victim_character_id = sqlc.arg(character_id)::bigint,
    CASE WHEN k.victim_character_id = sqlc.arg(character_id)::bigint THEN k.ship_type_id ELSE 0 END
FROM ids
JOIN kills k ON k.killmail_id = ids.killmail_id
LEFT JOIN LATERAL (
    SELECT x.killmail_id, x.ship_type_id, x.final_blow FROM kill_attackers x
    WHERE x.killmail_id = k.killmail_id AND x.character_id = sqlc.arg(character_id)::bigint
    ORDER BY x.final_blow DESC LIMIT 1
) a ON true
ON CONFLICT DO NOTHING;

-- The rest makes a pilot's counts from the rows above, in one transaction.
-- name: LockPilotActivityProfile :one
SELECT character_id FROM pilot_activity_profiles WHERE character_id = sqlc.arg(character_id) FOR UPDATE;

-- name: DropPilotActivityKillsPastYear :exec
DELETE FROM pilot_activity_kills d
WHERE d.character_id = sqlc.arg(character_id) AND d.killmail_time < (
    SELECT (date_trunc('day', MAX(l.killmail_time) AT TIME ZONE 'UTC') - INTERVAL '364 days') AT TIME ZONE 'UTC'
    FROM pilot_activity_kills l WHERE l.character_id = sqlc.arg(character_id)
);

-- name: ClearPilotActivityCounts :exec
WITH ships AS (DELETE FROM pilot_activity_ships s WHERE s.character_id = sqlc.arg(character_id)),
     systems AS (DELETE FROM pilot_activity_systems y WHERE y.character_id = sqlc.arg(character_id))
DELETE FROM pilot_activity_hours h WHERE h.character_id = sqlc.arg(character_id);

-- name: CountPilotActivityShips :exec
INSERT INTO pilot_activity_ships (character_id, ship_type_id, flown, final_blows, lost)
SELECT sqlc.arg(character_id)::bigint, t.ship, SUM(t.flown), SUM(t.final_blow), SUM(t.lost)
FROM (
    SELECT f.ship_flown AS ship, 1 AS flown, f.final_blow::int AS final_blow, 0 AS lost
    FROM pilot_activity_kills f WHERE f.character_id = sqlc.arg(character_id) AND f.ship_flown > 0
    UNION ALL
    SELECT l.ship_lost, 0, 0, 1
    FROM pilot_activity_kills l WHERE l.character_id = sqlc.arg(character_id) AND l.ship_lost > 0
) t
GROUP BY t.ship;

-- name: CountPilotActivitySystems :exec
INSERT INTO pilot_activity_systems (character_id, system_id, events, last_at)
SELECT k.character_id, k.system_id, COUNT(*), MAX(k.killmail_time)
FROM pilot_activity_kills k
WHERE k.character_id = sqlc.arg(character_id) AND k.system_id > 0
GROUP BY k.character_id, k.system_id;

-- name: CountPilotActivityHours :exec
INSERT INTO pilot_activity_hours (character_id, hour, events)
SELECT k.character_id, EXTRACT(HOUR FROM k.killmail_time AT TIME ZONE 'UTC')::smallint, COUNT(*)
FROM pilot_activity_kills k
WHERE k.character_id = sqlc.arg(character_id)
GROUP BY 1, 2;

-- The usual hull is the ship with the most final blows.
-- name: CountPilotActivityProfile :exec
UPDATE pilot_activity_profiles p SET
    kills = t.kills, losses = t.losses, final_blows = t.final_blows,
    gang_total = t.gang_total, gang_samples = t.kills, last_active_at = t.last_at,
    usual_ship_type_id = COALESCE((
        SELECT s.ship_type_id FROM pilot_activity_ships s
        WHERE s.character_id = p.character_id AND s.final_blows > 0
        ORDER BY s.final_blows DESC, s.flown DESC, s.ship_type_id
        LIMIT 1), 0),
    updated_at = sqlc.arg(counted_at)::timestamptz,
    gathered_at = COALESCE(p.gathered_at, sqlc.arg(counted_at)::timestamptz),
    recount = false
FROM (
    SELECT COUNT(*) FILTER (WHERE k.attacker) AS kills, COUNT(*) FILTER (WHERE k.victim) AS losses,
        COUNT(*) FILTER (WHERE k.final_blow) AS final_blows,
        COALESCE(SUM(k.gang) FILTER (WHERE k.attacker), 0)::bigint AS gang_total,
        MAX(k.killmail_time)::timestamptz AS last_at
    FROM pilot_activity_kills k WHERE k.character_id = sqlc.arg(character_id)
) t
WHERE p.character_id = sqlc.arg(character_id);

-- Who the pilot flew with in that year, after ClearPilotCompanions.
-- Bounded to the pilot's newest 500 kills in the year so a heavy fleet
-- pilot stays fast; each companion's corp and alliance come from the
-- same latest shared kill with a deterministic killmail_id tie-break.
-- name: CountPilotCompanions :exec
WITH shared AS (
    SELECT m.killmail_id, m.killmail_time
    FROM pilot_activity_kills m
    JOIN kills k ON k.killmail_id = m.killmail_id AND k.public AND NOT k.npc
    WHERE m.character_id = sqlc.arg(character_id) AND m.attacker
    ORDER BY m.killmail_time DESC, m.killmail_id DESC
    LIMIT 500
), top AS (
    SELECT o.character_id AS companion_id, COUNT(DISTINCT o.killmail_id) AS n
    FROM shared s
    JOIN kill_attackers o ON o.killmail_id = s.killmail_id AND o.character_id > 0 AND o.character_id <> sqlc.arg(character_id)
    GROUP BY o.character_id
    ORDER BY n DESC, o.character_id
    LIMIT 10
), attributed AS (
    SELECT t.companion_id,
           COALESCE(lat.corporation_id, 0) AS corporation_id,
           COALESCE(lat.alliance_id, 0) AS alliance_id,
           t.n
    FROM top t
    LEFT JOIN LATERAL (
        SELECT o.corporation_id, o.alliance_id
        FROM shared s
        JOIN kill_attackers o ON o.killmail_id = s.killmail_id AND o.character_id = t.companion_id
        ORDER BY s.killmail_time DESC, s.killmail_id DESC
        LIMIT 1
    ) lat ON true
), kept AS (
    INSERT INTO pilot_activity_companions (character_id, companion_id, corporation_id, alliance_id, kills)
    SELECT sqlc.arg(character_id)::bigint, companion_id, corporation_id, alliance_id, n FROM attributed
)
UPDATE pilot_activity_profiles p SET companions_at = sqlc.arg(counted_at)::timestamptz WHERE p.character_id = sqlc.arg(character_id);

-- name: ClearPilotCompanions :exec
DELETE FROM pilot_activity_companions WHERE character_id = sqlc.arg(character_id);

-- name: ListPilotActivityCompanions :many
SELECT companion_id, corporation_id, alliance_id, kills FROM pilot_activity_companions
WHERE character_id = sqlc.arg(character_id)
ORDER BY kills DESC, companion_id;

-- name: ListPilotActivityShips :many
SELECT ship_type_id, flown, final_blows, lost
FROM pilot_activity_ships
WHERE character_id = sqlc.arg(character_id) AND (flown + lost) > 0
ORDER BY (flown + lost) DESC, ship_type_id
LIMIT sqlc.arg(max_rows)::int;

-- name: ListPilotActivitySystems :many
SELECT system_id, events, last_at
FROM pilot_activity_systems
WHERE character_id = sqlc.arg(character_id)
ORDER BY events DESC, system_id
LIMIT sqlc.arg(max_rows)::int;

-- name: ListPilotActivityHours :many
SELECT hour, events
FROM pilot_activity_hours
WHERE character_id = sqlc.arg(character_id);

-- Where each of some pilots was last seen on a public kill, since a
-- moment: the map's "Watched pilots".
-- name: ListPilotsLastSeen :many
SELECT DISTINCT ON (p.character_id) p.character_id, p.system_id, p.killmail_time
FROM (
    SELECT a.character_id, k.system_id, k.killmail_time
    FROM kill_attackers a JOIN kills k ON k.killmail_id = a.killmail_id
    WHERE a.character_id = ANY(sqlc.arg(character_ids)::bigint[]) AND a.character_id > 0
      AND k.public AND k.killmail_time >= sqlc.arg(since)::timestamptz
    UNION ALL
    SELECT v.victim_character_id, v.system_id, v.killmail_time
    FROM kills v
    WHERE v.victim_character_id = ANY(sqlc.arg(character_ids)::bigint[]) AND v.victim_character_id > 0
      AND v.public AND v.killmail_time >= sqlc.arg(since)::timestamptz
) p
ORDER BY p.character_id, p.killmail_time DESC;
