-- What each corporation structure has fitted, from the structures and
-- assets a character may read, so the fitting tool opens one by its id.
-- items_json is '' while the character may not read the assets.
CREATE TABLE corp_structure_fits (
    character_id bigint NOT NULL REFERENCES characters (character_id) ON DELETE CASCADE,
    structure_id bigint NOT NULL,
    type_id      bigint NOT NULL,
    system_id    bigint NOT NULL DEFAULT 0,
    name         text NOT NULL DEFAULT '',
    items_json   text NOT NULL DEFAULT '',
    PRIMARY KEY (character_id, structure_id)
);
CREATE INDEX corp_structure_fits_structure_idx ON corp_structure_fits (structure_id);

-- The structures and assets already stored, of the characters that hold a
-- structure and whose last fetch of the list worked. Every other
-- character's rows come with its next sync.
WITH holders AS (
    SELECT s.character_id
    FROM character_snapshots s
    JOIN snapshot_fetch_state f ON f.character_id = s.character_id AND f.kind = s.kind AND f.state = 'ok'
    WHERE s.kind = 'corp_structures' AND s.payload LIKE '[{%' AND f.attempted_at > now() - interval '2 days'
), snaps AS (
    SELECT s.character_id, s.kind,
           CASE WHEN pg_input_is_valid(payload, 'jsonb') AND left(ltrim(payload), 1) = '[' THEN payload::jsonb ELSE '[]'::jsonb END AS rows
    FROM character_snapshots s
    JOIN holders USING (character_id)
    JOIN snapshot_fetch_state f ON f.character_id = s.character_id AND f.kind = s.kind AND f.state = 'ok'
    WHERE s.kind IN ('corp_structures', 'corp_assets') AND f.attempted_at > now() - interval '2 days'
), structures AS (
    SELECT DISTINCT ON (s.character_id, (e ->> 'structure_id')::bigint)
           s.character_id, (e ->> 'structure_id')::bigint AS structure_id, (e ->> 'type_id')::bigint AS type_id,
           COALESCE((e ->> 'system_id')::bigint, 0) AS system_id, COALESCE(e ->> 'name', '') AS name
    FROM snaps s CROSS JOIN LATERAL jsonb_array_elements(s.rows) e
    WHERE s.kind = 'corp_structures' AND (e ->> 'structure_id')::bigint > 0 AND (e ->> 'type_id')::bigint > 0
), fitted AS (
    SELECT a.character_id, (e ->> 'location_id')::bigint AS structure_id,
           jsonb_agg(jsonb_build_object('type_id', (e ->> 'type_id')::bigint, 'quantity', (e ->> 'quantity')::bigint, 'flag', e ->> 'location_flag')
                     ORDER BY e ->> 'location_flag', (e ->> 'type_id')::bigint) AS items
    FROM snaps a CROSS JOIN LATERAL jsonb_array_elements(a.rows) e
    WHERE a.kind = 'corp_assets'
      AND e ->> 'location_flag' ~ '^(HiSlot|MedSlot|LoSlot|RigSlot|ServiceSlot|FighterTube|FighterBay$|Cargo$)'
    GROUP BY 1, 2
)
INSERT INTO corp_structure_fits (character_id, structure_id, type_id, system_id, name, items_json)
SELECT st.character_id, st.structure_id, st.type_id, st.system_id, st.name,
       CASE WHEN f.items IS NOT NULL THEN f.items::text
            WHEN EXISTS (SELECT 1 FROM snaps a WHERE a.character_id = st.character_id AND a.kind = 'corp_assets') THEN '[]'
            ELSE '' END
FROM structures st
LEFT JOIN fitted f ON f.character_id = st.character_id AND f.structure_id = st.structure_id;
