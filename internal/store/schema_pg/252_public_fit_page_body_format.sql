-- The format of a stored public fit page body. Pages stamped with
-- any other format than the running code writes are rebuilt by the
-- worker and never served, so a stored JSON shape change cannot
-- strand a page in its preparing state. Existing rows default to 0,
-- which no current code writes, so they rebuild once.
ALTER TABLE public_fit_pages
    ADD COLUMN IF NOT EXISTS body_format INTEGER NOT NULL DEFAULT 0;
