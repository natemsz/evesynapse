CREATE TABLE map_territory (
    kind text PRIMARY KEY CHECK (kind IN ('geometry', 'holders')),
    source text NOT NULL,
    etag text NOT NULL,
    payload bytea NOT NULL
);
