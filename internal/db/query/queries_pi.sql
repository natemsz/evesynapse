-- name: InsertPIPlan :exec
INSERT INTO pi_plans (token, user_id, request, solution)
VALUES ($1, $2, $3, $4);

-- name: GetPIPlan :one
SELECT token, user_id, created_at, request, solution FROM pi_plans
WHERE token = $1;

-- name: SetPIPlanDone :execrows
-- Ticks one colony of a plan off, or takes the tick back. A plan made
-- on an account is its account's to tick; one made without an account
-- is anyone's who holds the address.
UPDATE pi_plans SET request = CASE WHEN sqlc.arg(done)::boolean
    THEN request || jsonb_build_object('done',
        COALESCE(request->'done', '{}'::jsonb) || jsonb_build_object(sqlc.arg(colony)::text, true))
    ELSE request #- ARRAY['done', sqlc.arg(colony)::text]
    END
WHERE token = sqlc.arg(token) AND user_id IN (0, sqlc.arg(user_id)::bigint);

-- name: DeleteStalePIPlans :exec
-- Clears plans made without an account after 30 days, a bounded slice
-- per call.
DELETE FROM pi_plans WHERE token IN (
    SELECT token FROM pi_plans
    WHERE user_id = 0 AND created_at < now() - interval '30 days'
    LIMIT 200
);
