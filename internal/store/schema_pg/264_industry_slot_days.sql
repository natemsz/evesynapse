-- The market worker replaces one hub at a time. Power -1 is the recipe
-- with inputs bought. Higher powers are coefficients for the equivalent
-- reaction chain, where each reducible parent input adds one ME factor.
CREATE TABLE industry_slot_days (
 region_id bigint NOT NULL,
 blueprint_type_id bigint NOT NULL,
 power integer NOT NULL,
 is_reaction boolean NOT NULL,
 type_id bigint NOT NULL,
 product_qty bigint NOT NULL,
 seconds double precision NOT NULL,
 ask_fixed double precision NOT NULL,
 ask_variable double precision NOT NULL,
 bid_fixed double precision NOT NULL,
 bid_variable double precision NOT NULL,
 fixed_m3 double precision NOT NULL,
 variable_m3 double precision NOT NULL,
 output_m3 double precision NOT NULL,
 eiv double precision NOT NULL,
 sale_ask double precision NOT NULL,
 sale_bid double precision NOT NULL,
 sale_mark double precision NOT NULL,
 volume double precision NOT NULL,
 traded double precision NOT NULL,
 signal text NOT NULL,
 access_kind text NOT NULL DEFAULT 'other',
 inputs bigint[] NOT NULL,
 computed_at timestamptz NOT NULL,
 PRIMARY KEY(region_id, blueprint_type_id, power)
);
-- Refresh existing accounts on their next blueprint fold. Null means
-- research has not been read yet, never an assumed research level.
ALTER TABLE blueprint_buildable ADD COLUMN me bigint, ADD COLUMN te bigint,
 ADD COLUMN blueprint_quantity bigint, ADD COLUMN runs_left bigint;
-- Planner and screener have different facility defaults.
ALTER TABLE user_reaction_prefs ADD COLUMN screen_structure text NOT NULL DEFAULT '';
DELETE FROM blueprint_buildable_folds;
