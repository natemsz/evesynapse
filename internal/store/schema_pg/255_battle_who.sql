-- Everyone in a battle: its pilots, corporations and alliances, by id.
-- The list finds the battles of any of them with it, in any order.
ALTER TABLE battles ADD COLUMN who bigint[] NOT NULL DEFAULT '{}';

-- The battles already stored get theirs from their killmails.
UPDATE battles SET who = fought.who
FROM (
    SELECT bk.battle_id, array_agg(DISTINCT f.entity_id) AS who
    FROM battle_kills bk JOIN kill_entity_feed f ON f.killmail_id = bk.killmail_id
    WHERE f.kind IN ('character', 'corporation', 'alliance') AND f.entity_id > 0
    GROUP BY bk.battle_id
) fought
WHERE fought.battle_id = battles.id;

CREATE INDEX battles_who_idx ON battles USING gin (who);

-- One index for each order the list can take.
CREATE INDEX battles_value_idx ON battles (value DESC, id DESC);
CREATE INDEX battles_pilots_idx ON battles (pilots DESC, id DESC);
CREATE INDEX battles_kills_idx ON battles (kills DESC, id DESC);
