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
       ship_type_id, damage_taken, value_ours
FROM kills
WHERE system_id = sqlc.arg(system_id)::bigint AND killmail_time BETWEEN sqlc.arg(from_time)::timestamptz AND sqlc.arg(to_time)::timestamptz
  AND public AND NOT npc
ORDER BY killmail_time, killmail_id;

-- name: ListAttackersForBattles :many
SELECT a.killmail_id, a.character_id, a.corporation_id, a.alliance_id, a.ship_type_id, a.damage_done, a.final_blow
FROM kills k JOIN kill_attackers a ON a.killmail_id = k.killmail_id
WHERE k.system_id = sqlc.arg(system_id)::bigint AND k.killmail_time BETWEEN sqlc.arg(from_time)::timestamptz AND sqlc.arg(to_time)::timestamptz
  AND k.public AND NOT k.npc
ORDER BY a.killmail_id, a.seq;

-- The battles some kills are in now, and how many of them each holds.
-- name: ListBattlesHoldingKills :many
SELECT battle_id, count(*)::bigint AS kills FROM battle_kills
WHERE killmail_id = ANY(sqlc.arg(killmail_ids)::bigint[])
GROUP BY battle_id ORDER BY count(*) DESC, battle_id;

-- name: InsertBattle :one
INSERT INTO battles (system_id, region_id, started_at, ended_at, kills, pilots, value, settled, built_at, sides, body)
VALUES (sqlc.arg(system_id), sqlc.arg(region_id), sqlc.arg(started_at), sqlc.arg(ended_at), sqlc.arg(kills), sqlc.arg(pilots),
    sqlc.arg(value), sqlc.arg(settled), sqlc.arg(built_at), sqlc.arg(sides), sqlc.arg(body))
RETURNING id;

-- name: UpdateBattle :exec
UPDATE battles SET started_at = sqlc.arg(started_at), ended_at = sqlc.arg(ended_at), kills = sqlc.arg(kills), pilots = sqlc.arg(pilots),
    value = sqlc.arg(value), settled = sqlc.arg(settled), built_at = sqlc.arg(built_at), sides = sqlc.arg(sides), body = sqlc.arg(body)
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
SELECT * FROM battles WHERE id = sqlc.arg(id)::bigint;

-- name: GetBattleMove :one
SELECT battle_id FROM battle_moves WHERE old_id = sqlc.arg(old_id)::bigint;

-- name: ListBattleOfKills :many
SELECT killmail_id, battle_id FROM battle_kills WHERE killmail_id = ANY(sqlc.arg(killmail_ids)::bigint[]);

-- The newest battles, of one system or region or of all.
-- name: ListRecentBattles :many
SELECT id, system_id, region_id, started_at, ended_at, kills, pilots, value, settled, sides FROM battles
WHERE (sqlc.arg(system_id)::bigint = 0 OR system_id = sqlc.arg(system_id)::bigint)
  AND (sqlc.arg(region_id)::bigint = 0 OR region_id = sqlc.arg(region_id)::bigint)
  AND pilots >= sqlc.arg(min_pilots)::bigint
  AND (started_at, id) < (sqlc.arg(before_time)::timestamptz, sqlc.arg(before_id)::bigint)
ORDER BY started_at DESC, id DESC
LIMIT sqlc.arg(max_rows)::bigint;

-- The battles that cost the most since a time.
-- name: ListTopBattles :many
SELECT id, system_id, region_id, started_at, ended_at, kills, pilots, value, settled, sides FROM battles
WHERE started_at >= sqlc.arg(since)::timestamptz
ORDER BY value DESC, id DESC
LIMIT sqlc.arg(max_rows)::bigint;

-- The newest battles a pilot, corporation or alliance has a kill or a
-- loss in, read off its newest kills.
-- name: ListEntityBattles :many
SELECT b.id, b.system_id, b.region_id, b.started_at, b.ended_at, b.kills, b.pilots, b.value, b.settled, b.sides
FROM battles b
WHERE b.id IN (
    SELECT bk.battle_id FROM (
        SELECT f.killmail_id FROM kill_entity_feed f
        WHERE f.kind = sqlc.arg(kind)::text AND f.entity_id = sqlc.arg(entity_id)::bigint
        ORDER BY f.killmail_time DESC, f.killmail_id DESC LIMIT sqlc.arg(max_kills)::bigint
    ) newest JOIN battle_kills bk ON bk.killmail_id = newest.killmail_id
)
ORDER BY b.started_at DESC, b.id DESC
LIMIT sqlc.arg(max_rows)::bigint;

-- Which of these pilots, corporations and alliances have a text in
-- their name.
-- name: ListNamesHolding :many
SELECT id FROM entity_names
WHERE id = ANY(sqlc.arg(ids)::bigint[]) AND strpos(lower(name), lower(sqlc.arg(part)::text)) > 0;
