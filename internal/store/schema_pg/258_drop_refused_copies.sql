-- Corporation lists stored by characters who have since been refused them.
-- A refusal deletes the copy from now on; these are the ones from before.
DELETE FROM character_snapshots s
USING snapshot_fetch_state f
WHERE f.character_id = s.character_id AND f.kind = s.kind AND f.state = 'role_missing';
