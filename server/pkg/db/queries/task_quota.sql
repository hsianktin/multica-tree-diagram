-- name: LockTaskQuotaPool :exec
-- Every server replica takes the same transaction lock before admitting work to a pool.
SELECT pg_advisory_xact_lock(hashtextextended('multica:task-quota:' || @pool_id::text, 0));

-- name: RecordTaskQuotaClaimPoll :many
-- A new poll replaces the daemon's previous advertisement. Only requested
-- bindings can use its slots, and all of them share the same budget.
WITH bindings AS (
    SELECT id FROM agent_runtime
    WHERE id = ANY(@shared_runtime_ids::uuid[])
      AND (id = ANY(@runtime_ids::uuid[]) OR NULLIF(daemon_id, '') IN (
          SELECT daemon_id FROM agent_runtime WHERE id = ANY(@runtime_ids::uuid[])
      ))
    ORDER BY id
    FOR NO KEY UPDATE
), updated AS (
    UPDATE agent_runtime r
    SET last_quota_claim_poll_at = statement_timestamp(),
        quota_claim_poll_id = @poll_id::uuid,
        quota_claim_poll_tree_capable = @tree_capable::boolean,
        quota_claim_poll_slots = CASE WHEN r.id = ANY(@runtime_ids::uuid[]) THEN @slots::int ELSE 0 END
    FROM bindings b
    WHERE r.id = b.id
    RETURNING r.id, r.quota_claim_poll_slots
)
SELECT id FROM updated WHERE quota_claim_poll_slots > 0;

-- name: LockTaskQuotaClaimPoll :one
-- Lock before agent/task rows, in the same order as a new poll. A newer
-- advertisement may supersede this request between individual claims.
SELECT count(*) FROM (
    SELECT id FROM agent_runtime
    WHERE id = ANY(@runtime_ids::uuid[]) AND quota_claim_poll_id = @poll_id
      AND quota_claim_poll_slots > 0
    ORDER BY id
    FOR NO KEY UPDATE
) AS bindings;

-- name: ConsumeTaskQuotaClaimPoll :exec
UPDATE agent_runtime
SET quota_claim_poll_slots = quota_claim_poll_slots - @used_slots::int
WHERE id = ANY(@runtime_ids::uuid[]) AND quota_claim_poll_id = @poll_id;

-- name: GetTaskQuotaPoolDepth :one
SELECT count(*) FILTER (WHERE status = 'queued') AS queued,
       count(*) FILTER (WHERE status IN ('dispatched', 'running', 'waiting_local_directory')) AS active
FROM agent_task_queue
WHERE runtime_id = ANY(@runtime_ids::uuid[])
  AND status IN ('queued', 'dispatched', 'running', 'waiting_local_directory');

-- name: ListTaskQuotaPoolLimits :many
SELECT failure_reason, error, attempt, completed_at
FROM agent_task_queue
WHERE runtime_id = ANY(@runtime_ids::uuid[])
  AND status = 'failed' AND completed_at >= @since
  AND failure_reason = ANY(@reasons::text[]);
