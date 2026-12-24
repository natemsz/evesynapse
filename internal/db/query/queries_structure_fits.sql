-- name: ReplaceCorpStructureFits :exec
-- What a corporation's structures have fitted, as one character's latest
-- structures and assets lists have it: the ones gone from the list are
-- dropped, the rest written when something changed.
WITH gone AS (
    DELETE FROM corp_structure_fits
    WHERE character_id = sqlc.arg(character_id)
      AND NOT (structure_id = ANY(sqlc.arg(structure_ids)::bigint[]))
)
INSERT INTO corp_structure_fits AS f (character_id, structure_id, type_id, system_id, name, items_json)
SELECT sqlc.arg(character_id), unnest(sqlc.arg(structure_ids)::bigint[]), unnest(sqlc.arg(type_ids)::bigint[]),
       unnest(sqlc.arg(system_ids)::bigint[]), unnest(sqlc.arg(names)::text[]), unnest(sqlc.arg(items)::text[])
ON CONFLICT (character_id, structure_id) DO UPDATE SET
    type_id    = EXCLUDED.type_id,
    system_id  = EXCLUDED.system_id,
    name       = EXCLUDED.name,
    items_json = EXCLUDED.items_json
WHERE (f.type_id, f.system_id, f.name, f.items_json) IS DISTINCT FROM (EXCLUDED.type_id, EXCLUDED.system_id, EXCLUDED.name, EXCLUDED.items_json);

-- name: DeleteCorpStructureFits :exec
-- What a character stored of the corporation it left.
DELETE FROM corp_structure_fits WHERE character_id = $1;
-- name: GetCorpStructureFit :one
-- One structure as the account's own characters may read it, the one that
-- reads its modules first. A character's row counts while it holds the
-- corporation's structures list, and its modules while it holds the assets
-- list. A role lost in game, a corporation left or a login that lapsed takes
-- a list away (corp_worker.go), and one not refreshed for two days does not
-- count. A new sign-in or one failed fetch leaves both.
SELECT f.type_id, f.system_id, f.name,
       (CASE WHEN assets.character_id IS NOT NULL THEN f.items_json ELSE '' END)::text AS items_json
FROM corp_structure_fits f
JOIN characters c ON c.character_id = f.character_id
JOIN character_snapshots st ON st.character_id = f.character_id AND st.kind = 'corp_structures'
 AND st.fetched_at > now() - interval '2 days'
LEFT JOIN character_snapshots assets ON assets.character_id = f.character_id AND assets.kind = 'corp_assets'
 AND assets.fetched_at > now() - interval '2 days'
WHERE f.structure_id = sqlc.arg(structure_id) AND c.user_id = sqlc.arg(user_id)
ORDER BY (assets.character_id IS NOT NULL AND f.items_json <> '') DESC, st.fetched_at DESC
LIMIT 1;

-- name: ListLocalFittingsForHulls :many
-- An account's newest saved fits of some hulls.
SELECT id, name, ship_type_id FROM local_fittings
WHERE user_id = sqlc.arg(user_id) AND NOT is_draft AND ship_type_id = ANY(sqlc.arg(hulls)::bigint[])
ORDER BY updated_at DESC, id DESC
LIMIT 12;
