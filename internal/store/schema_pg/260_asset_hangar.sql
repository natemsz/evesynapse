-- The hangar a corporation keeps an asset in: "1" to "7" for its divisions,
-- "deliveries", "impounded", "safety", "structure" or "space". Empty on a
-- pilot's own assets. A corporation's rows carry its id as character_id and
-- the account of the pilot who may list them as user_id.
ALTER TABLE asset_item_values ADD COLUMN hangar text NOT NULL DEFAULT '';
