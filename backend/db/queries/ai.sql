-- name: InsertAIUsage :exec
INSERT INTO ai_usage (user_id, provider, model, kind, input_tokens, output_tokens, cost_usd, request_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8);

-- name: SumUserTokensSince :one
SELECT COALESCE(sum(input_tokens + output_tokens), 0)::bigint AS total
FROM ai_usage WHERE user_id = $1 AND created_at >= $2;

-- name: UsageSummarySince :one
SELECT count(*) AS requests,
       COALESCE(sum(input_tokens), 0)::bigint AS input_tokens,
       COALESCE(sum(output_tokens), 0)::bigint AS output_tokens,
       COALESCE(sum(cost_usd), 0)::double precision AS cost_usd
FROM ai_usage WHERE user_id = $1 AND created_at >= $2;
