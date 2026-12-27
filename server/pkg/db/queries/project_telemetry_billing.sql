-- name: AggregateProjectTelemetryBilling :many
-- Keep exact token counts on the window containing the span start (the same
-- attribution as ListProjectRunTelemetrySpans). Clip elapsed time at both window
-- edges. Parallel call lifetimes duplicate time already on the exclusive lane.
WITH billing_spans AS (
    SELECT node_id, state_kind, token_source,
        CASE
            WHEN started_at >= sqlc.arg('since')::timestamptz
             AND ended_at <= sqlc.arg('until')::timestamptz THEN duration_ms
            WHEN ended_at IS NOT NULL THEN GREATEST(0, trunc(EXTRACT(EPOCH FROM (
                LEAST(ended_at, sqlc.arg('until')::timestamptz)
                - GREATEST(started_at, sqlc.arg('since')::timestamptz)
            )) * 1000)::bigint)
            ELSE 0
        END AS wall_ms,
        started_at >= sqlc.arg('since')::timestamptz AS count_tokens,
        input_tokens, output_tokens, cached_input_tokens, inference_tokens
    FROM run_telemetry_spans
    WHERE workspace_id = sqlc.arg('workspace_id')::uuid
      AND project_id = sqlc.arg('project_id')::uuid
      AND started_at < sqlc.arg('until')::timestamptz
      AND (started_at >= sqlc.arg('since')::timestamptz OR ended_at > sqlc.arg('since')::timestamptz)
      AND NOT parallelism
)
SELECT node_id, token_source,
    COALESCE(SUM(input_tokens) FILTER (WHERE count_tokens), 0)::bigint AS input_tokens,
    COALESCE(SUM(output_tokens) FILTER (WHERE count_tokens), 0)::bigint AS output_tokens,
    COALESCE(SUM(cached_input_tokens) FILTER (WHERE count_tokens), 0)::bigint AS cached_input_tokens,
    COALESCE(SUM(inference_tokens) FILTER (WHERE count_tokens), 0)::bigint AS inference_tokens,
    COALESCE(SUM(wall_ms), 0)::bigint AS wall_ms,
    COALESCE(SUM(wall_ms) FILTER (WHERE state_kind = 'queue_key'), 0)::bigint AS queue_key_ms,
    COALESCE(SUM(wall_ms) FILTER (WHERE state_kind IN ('thinking', 'generating', 'exec_cmd', 'tool')), 0)::bigint AS effective_ms
FROM billing_spans
GROUP BY node_id, token_source;

-- name: CountProjectTelemetryOccupiedSlots :one
-- Use the same slot-bearing statuses as CountRunningTasks. Scope through the
-- issue, which is also the source of project attribution during span ingestion.
SELECT count(*)
FROM issue i
JOIN agent_task_queue t ON t.issue_id = i.id
WHERE i.workspace_id = $1 AND i.project_id = $2
  AND t.status IN ('dispatched', 'running', 'waiting_local_directory');

-- name: CountProjectTelemetryPruneReleasedSlots :many
-- A queued cancellation avoids a run but does not free an occupied slot. Only
-- count prune cancellations with evidence of dispatch or start.
SELECT b.node_id, count(DISTINCT t.id)::bigint AS released_slots
FROM proposition_node_runs b
JOIN agent_task_queue t ON t.id = b.task_id
JOIN issue i ON i.id = t.issue_id AND i.workspace_id = b.workspace_id AND i.project_id = b.project_id
WHERE b.workspace_id = sqlc.arg('workspace_id')
  AND b.project_id = sqlc.arg('project_id')
  AND t.status = 'cancelled' AND t.failure_reason = sqlc.arg('failure_reason')
  AND t.completed_at >= sqlc.arg('since') AND t.completed_at < sqlc.arg('until')
  AND (t.dispatched_at IS NOT NULL OR t.started_at IS NOT NULL)
GROUP BY b.node_id;
