-- Public battle reports: battles found in the public killmails, each
-- summed up once by the worker so a page reads one row.
CREATE TABLE battles (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    system_id  bigint NOT NULL,
    region_id  bigint NOT NULL,
    started_at timestamptz NOT NULL,
    ended_at   timestamptz NOT NULL,
    kills      integer NOT NULL,
    pilots     integer NOT NULL,
    value      double precision NOT NULL,
    -- settled: over, with the time late killmails need gone by.
    settled    boolean NOT NULL,
    built_at   timestamptz NOT NULL,
    -- sides is what a list shows of each side, as JSON. body is the
    -- whole report (internal/battle), compressed.
    sides      jsonb NOT NULL,
    body       bytea NOT NULL
);
CREATE INDEX battles_started_idx ON battles (started_at DESC, id DESC);
CREATE INDEX battles_system_idx ON battles (system_id, started_at DESC);
CREATE INDEX battles_region_idx ON battles (region_id, started_at DESC);

-- Which battle a kill belongs to, for the links on killmails.
CREATE TABLE battle_kills (
    killmail_id bigint PRIMARY KEY,
    battle_id   bigint NOT NULL REFERENCES battles (id) ON DELETE CASCADE
);
CREATE INDEX battle_kills_battle_idx ON battle_kills (battle_id);

-- A late killmail can show that two battles were one. The address of the
-- one that went leads to the one that stayed.
CREATE TABLE battle_moves (
    old_id    bigint PRIMARY KEY,
    battle_id bigint NOT NULL REFERENCES battles (id) ON DELETE CASCADE
);
CREATE INDEX battle_moves_battle_idx ON battle_moves (battle_id);

-- Systems with new kills to look at, and from when to when.
CREATE TABLE battle_queue (
    system_id bigint PRIMARY KEY,
    from_time timestamptz NOT NULL,
    to_time   timestamptz NOT NULL,
    due_at    timestamptz NOT NULL
);
CREATE INDEX battle_queue_due_idx ON battle_queue (due_at);
