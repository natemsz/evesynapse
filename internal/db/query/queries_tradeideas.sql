-- Trade ideas for the home page: the stored
-- model answer, replaced per refresh. The widget reads this
-- row only; a failed refresh keeps the previous answer.
-- The rows column is the scanner CSV rows the
-- answer was written from, as a JSON array; the reader composes
-- each idea's figures from them.

-- name: GetTradeIdeas :one
SELECT body, rows, as_of, model FROM trade_ideas WHERE id = 1;

-- The last ask and the run of failures it ended.

-- name: GetTradeIdeasAttempt :one
SELECT attempted_at, failures FROM trade_ideas_attempts WHERE id = 1;

-- name: PutTradeIdeasAttempt :exec
INSERT INTO trade_ideas_attempts (id, attempted_at, failures)
VALUES (1, $1, $2)
ON CONFLICT (id) DO UPDATE SET
    attempted_at = excluded.attempted_at,
    failures = excluded.failures;

-- The Trade ideas page's own, longer answer: row 2.

-- name: GetTradeIdeasPage :one
SELECT body, rows, as_of, model FROM trade_ideas WHERE id = 2;

-- name: PutTradeIdeasPage :exec
INSERT INTO trade_ideas (id, body, rows, as_of, model)
VALUES (2, $1, $2, $3, $4)
ON CONFLICT (id) DO UPDATE SET
    body = excluded.body,
    rows = excluded.rows,
    as_of = excluded.as_of,
    model = excluded.model;
