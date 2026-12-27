-- ---------------------------------------------------------------------
-- Public battle reports (public_battles.go): battles found in the public
-- killmails. The worker builds them; pages read one row or a short list.
-- ---------------------------------------------------------------------

-- A new public kill: its system is looked at once due_at has come. A
-- system already waiting keeps its time, so a long fight cannot put its
-- own report off.
-- name: QueueBattleSystem :exec
INSERT INTO battle_queue (system_id, from_time, to_time, due_at)
VALUES (sqlc.arg(system_id)::bigint, sqlc.arg(from_time)::timestamptz, sqlc.arg(to_time)::timestamptz, sqlc.arg(due_at)::timestamptz)
ON CONFLICT (system_id) DO UPDATE SET
    from_time = LEAST(battle_queue.from_time, EXCLUDED.from_time),
    to_time = GREATEST(battle_queue.to_time, EXCLUDED.to_time);

-- name: TakeDueBattleSystems :many
DELETE FROM battle_queue q USING (
    SELECT d.system_id FROM battle_queue d
    WHERE d.due_at <= sqlc.arg(now)::timestamptz
    ORDER BY d.due_at LIMIT sqlc.arg(max_rows)::bigint
) due
WHERE q.system_id = due.system_id
RETURNING q.system_id, q.from_time, q.to_time;

-- When the players' kills in a system happened, to find the quiet times
-- around a battle.
-- name: ListSystemKillTimes :many
SELECT killmail_time FROM kills
WHERE system_id = sqlc.arg(system_id)::bigint AND killmail_time BETWEEN sqlc.arg(from_time)::timestamptz AND sqlc.arg(to_time)::timestamptz
  AND public AND NOT npc
ORDER BY killmail_time;

-- name: ListKillsForBattles :many
SELECT killmail_id, killmail_time, region_id, victim_character_id, victim_corporation_id, victim_alliance_id,
       ship_type_id, damage_taken, value_ours, awox
FROM kills
WHERE system_id = sqlc.arg(system_id)::bigint AND killmail_time BETWEEN sqlc.arg(from_time)::timestamptz AND sqlc.arg(to_time)::timestamptz
  AND public AND NOT npc
ORDER BY killmail_time, killmail_id;

-- name: ListAttackersForBattles :many
SELECT a.killmail_id, a.character_id, a.corporation_id, a.alliance_id, a.ship_type_id, a.damage_done, a.final_blow
FROM kills k JOIN kill_attackers a ON a.killmail_id = k.killmail_id
WHERE k.system_id = sqlc.arg(system_id)::bigint AND k.killmail_time BETWEEN sqlc.arg(from_time)::timestamptz AND sqlc.arg(to_time)::timestamptz
  AND k.public AND NOT k.npc AND NOT k.awox
ORDER BY a.killmail_id, a.seq;

-- The battles some kills are in now, and how many of them each holds.
-- name: ListBattlesHoldingKills :many
SELECT battle_id, count(*)::bigint AS kills FROM battle_kills
WHERE killmail_id = ANY(sqlc.arg(killmail_ids)::bigint[])
GROUP BY battle_id ORDER BY count(*) DESC, battle_id;

-- name: InsertBattle :one
INSERT INTO battles (system_id, region_id, started_at, ended_at, kills, pilots, value, settled, built_at, sides, who, body)
VALUES (sqlc.arg(system_id), sqlc.arg(region_id), sqlc.arg(started_at), sqlc.arg(ended_at), sqlc.arg(kills), sqlc.arg(pilots),
    sqlc.arg(value), sqlc.arg(settled), sqlc.arg(built_at), sqlc.arg(sides), sqlc.arg(who)::bigint[], sqlc.arg(body))
RETURNING id;

-- name: UpdateBattle :exec
UPDATE battles SET started_at = sqlc.arg(started_at), ended_at = sqlc.arg(ended_at), kills = sqlc.arg(kills), pilots = sqlc.arg(pilots),
    value = sqlc.arg(value), settled = sqlc.arg(settled), built_at = sqlc.arg(built_at), sides = sqlc.arg(sides), who = sqlc.arg(who)::bigint[], body = sqlc.arg(body)
WHERE id = sqlc.arg(id);

-- name: SetBattleKills :exec
INSERT INTO battle_kills (killmail_id, battle_id)
SELECT unnest(sqlc.arg(killmail_ids)::bigint[]), sqlc.arg(battle_id)::bigint
ON CONFLICT (killmail_id) DO UPDATE SET battle_id = EXCLUDED.battle_id
WHERE battle_kills.battle_id <> EXCLUDED.battle_id;

-- Kills a rebuild left out of the battle they were in.
-- name: DropBattleKills :exec
DELETE FROM battle_kills WHERE battle_id = sqlc.arg(battle_id)::bigint AND NOT (killmail_id = ANY(sqlc.arg(killmail_ids)::bigint[]));

-- name: MoveBattle :exec
WITH follow AS (
    UPDATE battle_moves SET battle_id = sqlc.arg(battle_id)::bigint WHERE battle_moves.battle_id = sqlc.arg(old_id)::bigint
)
INSERT INTO battle_moves (old_id, battle_id) VALUES (sqlc.arg(old_id)::bigint, sqlc.arg(battle_id)::bigint)
ON CONFLICT (old_id) DO UPDATE SET battle_id = EXCLUDED.battle_id;

-- name: DeleteBattle :exec
DELETE FROM battles WHERE id = sqlc.arg(id)::bigint;

-- The systems of one day where a battle can have been, for the backfill.
-- name: ListBattleSystemsOfDay :many
SELECT system_id, min(killmail_time)::timestamptz AS from_time, max(killmail_time)::timestamptz AS to_time FROM kills
WHERE killmail_time >= sqlc.arg(from_time)::timestamptz AND killmail_time < sqlc.arg(to_time)::timestamptz AND public AND NOT npc
GROUP BY system_id HAVING count(*) >= sqlc.arg(min_kills)::bigint
ORDER BY system_id;

-- How many public kills each of the last days holds, newest first.
-- name: CountPublicKillsByDay :many
SELECT date_trunc('day', killmail_time, 'UTC')::timestamptz AS day, count(*)::bigint AS kills FROM kills
WHERE killmail_time >= sqlc.arg(from_time)::timestamptz AND killmail_time < sqlc.arg(to_time)::timestamptz AND public
GROUP BY 1 ORDER BY 1 DESC;

-- name: GetBattle :one
SELECT id, system_id, region_id, started_at, ended_at, kills, pilots, value, settled, built_at, sides, body FROM battles WHERE id = sqlc.arg(id)::bigint;

-- name: GetBattleMove :one
SELECT battle_id FROM battle_moves WHERE old_id = sqlc.arg(old_id)::bigint;

-- name: ListBattleOfKills :many
SELECT killmail_id, battle_id FROM battle_kills WHERE killmail_id = ANY(sqlc.arg(killmail_ids)::bigint[]);

-- A page of battles: of one system or region, of everyone or of one
-- pilot, corporation or alliance, in the order asked for. before_id is
-- the last battle of the page before, 0 for the first page, and
-- before_key what that battle was sorted by. Each order and its page
-- mark match one index, so a page reads only its own rows.
-- name: ListBattles :many
SELECT id, system_id, region_id, started_at, ended_at, kills, pilots, value, settled, sides FROM battles
WHERE (sqlc.arg(system_id)::bigint = 0 OR system_id = sqlc.arg(system_id)::bigint)
  AND (sqlc.arg(region_id)::bigint = 0 OR region_id = sqlc.arg(region_id)::bigint)
  AND (sqlc.arg(who)::bigint = 0 OR who @> ARRAY[sqlc.arg(who)::bigint])
  AND (sqlc.arg(min_pilots)::bigint = 0 OR pilots >= sqlc.arg(min_pilots)::bigint)
  AND (sqlc.arg(before_id)::bigint = 0 OR CASE sqlc.arg(sort)::text
    WHEN 'old' THEN (started_at, id) > (to_timestamp(sqlc.arg(before_key)::double precision), sqlc.arg(before_id)::bigint)
    WHEN 'isk' THEN (value, id) < (sqlc.arg(before_key)::double precision, sqlc.arg(before_id)::bigint)
    WHEN 'isklow' THEN (value, id) > (sqlc.arg(before_key)::double precision, sqlc.arg(before_id)::bigint)
    WHEN 'pilots' THEN (pilots, id) < (sqlc.arg(before_key)::double precision::bigint, sqlc.arg(before_id)::bigint)
    WHEN 'pilotslow' THEN (pilots, id) > (sqlc.arg(before_key)::double precision::bigint, sqlc.arg(before_id)::bigint)
    WHEN 'losses' THEN (kills, id) < (sqlc.arg(before_key)::double precision::bigint, sqlc.arg(before_id)::bigint)
    WHEN 'losseslow' THEN (kills, id) > (sqlc.arg(before_key)::double precision::bigint, sqlc.arg(before_id)::bigint)
    ELSE (started_at, id) < (to_timestamp(sqlc.arg(before_key)::double precision), sqlc.arg(before_id)::bigint)
  END)
ORDER BY
  CASE WHEN sqlc.arg(sort)::text = 'new' THEN started_at END DESC,
  CASE WHEN sqlc.arg(sort)::text = 'old' THEN started_at END ASC,
  CASE WHEN sqlc.arg(sort)::text = 'isk' THEN value END DESC,
  CASE WHEN sqlc.arg(sort)::text = 'isklow' THEN value END ASC,
  CASE WHEN sqlc.arg(sort)::text = 'pilots' THEN pilots END DESC,
  CASE WHEN sqlc.arg(sort)::text = 'pilotslow' THEN pilots END ASC,
  CASE WHEN sqlc.arg(sort)::text = 'losses' THEN kills END DESC,
  CASE WHEN sqlc.arg(sort)::text = 'losseslow' THEN kills END ASC,
  CASE WHEN sqlc.arg(sort)::text IN ('old', 'isklow', 'pilotslow', 'losseslow') THEN id END ASC,
  CASE WHEN sqlc.arg(sort)::text NOT IN ('old', 'isklow', 'pilotslow', 'losseslow') THEN id END DESC
LIMIT sqlc.arg(max_rows)::bigint;

-- The battles that cost the most since a time.
-- name: ListTopBattles :many
SELECT id, system_id, region_id, started_at, ended_at, kills, pilots, value, settled, sides FROM battles
WHERE started_at >= sqlc.arg(since)::timestamptz
ORDER BY value DESC, id DESC
LIMIT sqlc.arg(max_rows)::bigint;

-- How many battles each of these systems, regions, pilots, corporations
-- and alliances has.
-- name: CountBattlesOf :many
SELECT i.id::bigint AS id, (
    SELECT count(*) FROM battles b WHERE b.system_id = i.id OR b.region_id = i.id OR b.who @> ARRAY[i.id]
)::bigint AS battles
FROM unnest(sqlc.arg(ids)::bigint[]) AS i(id);

-- Which of these pilots, corporations and alliances have a text in
-- their name.
-- name: ListNamesHolding :many
SELECT id FROM entity_names
WHERE id = ANY(sqlc.arg(ids)::bigint[]) AND strpos(lower(name), lower(sqlc.arg(part)::text)) > 0;
