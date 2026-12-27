-- name: InsertRunTelemetrySpans :many
-- Persists one batch of daemon-reported spans. Parallel single-argument unnest
-- calls expand in lockstep, the same shape CreateTaskMessages uses because
-- sqlc's analyzer only understands the one-argument signature.
--
-- Identity: rows are named by the daemon's deterministic id, which is derived
-- from task + call id + state + start instant. The primary key alone is that
-- identity, so the conflict target covers EVERY state — not only tool spans —
-- and a replayed batch of waits or model intervals is equally a no-op. (The
-- earlier partial index on (task_id, call_id) could not deduplicate spans with
-- no call id, which is most of them: three identical generating spans became
-- three rows and tripled the run's duration.)
--
-- Conflict policy is DO UPDATE, not DO NOTHING, so a replay also corrects a row
-- whose closing instant was not yet known when it was first written. The
-- figures are overwritten from the same interval, never summed, so a retry
-- cannot inflate them.
WITH incoming AS (
    SELECT
        unnest(sqlc.arg('ids')::uuid[]) AS id,
        unnest(sqlc.arg('call_ids')::text[]) AS call_id,
        unnest(sqlc.arg('tool_names')::text[]) AS tool_name,
        unnest(sqlc.arg('state_kinds')::text[]) AS state_kind,
        unnest(sqlc.arg('started_at')::timestamptz[]) AS started_at,
        unnest(sqlc.arg('ended_at')::timestamptz[]) AS ended_at,
        unnest(sqlc.arg('durations_ms')::int8[]) AS duration_ms,
        unnest(sqlc.arg('input_tokens')::int8[]) AS input_tokens,
        unnest(sqlc.arg('output_tokens')::int8[]) AS output_tokens,
        unnest(sqlc.arg('cached_input_tokens')::int8[]) AS cached_input_tokens,
        unnest(sqlc.arg('inference_tokens')::int8[]) AS inference_tokens,
        unnest(sqlc.arg('token_sources')::text[]) AS token_source,
        unnest(sqlc.arg('parallelisms')::boolean[]) AS parallelism
), inserted AS (
    INSERT INTO run_telemetry_spans (
        id, task_id, workspace_id, project_id, node_id, run_id, call_id, tool_name,
        state_kind, started_at, ended_at, duration_ms,
        input_tokens, output_tokens, cached_input_tokens, inference_tokens, token_source, parallelism
    )
    SELECT
        s.id,
        sqlc.arg('task_id')::uuid,
        sqlc.arg('workspace_id')::uuid,
        sqlc.narg('project_id')::uuid,
        sqlc.narg('node_id')::uuid,
        sqlc.arg('run_id')::uuid,
        s.call_id,
        s.tool_name,
        s.state_kind,
        s.started_at,
        s.ended_at,
        s.duration_ms,
        s.input_tokens,
        s.output_tokens,
        s.cached_input_tokens,
        s.inference_tokens,
        s.token_source,
        s.parallelism
    FROM incoming AS s
    ON CONFLICT (id) DO UPDATE SET
        -- The end only ever moves forward. A stale replay of the span as it was
        -- first sent — still open, so ended_at equals started_at — must not
        -- erase the correction a later batch made. GREATEST ignores a NULL end,
        -- so a row written without one is completed rather than protected.
        ended_at            = GREATEST(run_telemetry_spans.ended_at, EXCLUDED.ended_at),
        duration_ms         = (
            EXTRACT(EPOCH FROM (
                GREATEST(run_telemetry_spans.ended_at, EXCLUDED.ended_at)
                - run_telemetry_spans.started_at
            )) * 1000
        )::bigint,
        input_tokens        = EXCLUDED.input_tokens,
        output_tokens       = EXCLUDED.output_tokens,
        cached_input_tokens = EXCLUDED.cached_input_tokens,
        inference_tokens    = EXCLUDED.inference_tokens,
        token_source        = EXCLUDED.token_source,
        -- Attribution can become available after the first write (a node run
        -- bound a moment later), so a replay fills it in rather than keeping a
        -- NULL that the first attempt wrote.
        project_id          = COALESCE(EXCLUDED.project_id, run_telemetry_spans.project_id),
        node_id             = COALESCE(EXCLUDED.node_id, run_telemetry_spans.node_id)
    -- Only a write that CHANGES the row returns it. A replay of a batch whose
    -- response was lost is byte-identical to what is stored, so it updates in
    -- place without appearing here; the handler publishes the append event per
    -- returned row, and a no-op replay therefore broadcasts nothing. Without
    -- this WHERE every retry re-announced the same interval to every client.
    WHERE (run_telemetry_spans.ended_at IS NULL OR EXCLUDED.ended_at >= run_telemetry_spans.ended_at)
      AND (run_telemetry_spans.ended_at IS DISTINCT FROM GREATEST(run_telemetry_spans.ended_at, EXCLUDED.ended_at)
       OR run_telemetry_spans.input_tokens        IS DISTINCT FROM EXCLUDED.input_tokens
       OR run_telemetry_spans.output_tokens       IS DISTINCT FROM EXCLUDED.output_tokens
       OR run_telemetry_spans.cached_input_tokens IS DISTINCT FROM EXCLUDED.cached_input_tokens
       OR run_telemetry_spans.inference_tokens    IS DISTINCT FROM EXCLUDED.inference_tokens
       OR run_telemetry_spans.token_source        IS DISTINCT FROM EXCLUDED.token_source
       OR (run_telemetry_spans.node_id IS NULL AND EXCLUDED.node_id IS NOT NULL))
    RETURNING *, (xmax = 0) AS inserted
)
SELECT * FROM inserted ORDER BY started_at ASC, state_kind ASC;

-- name: ListRunTelemetrySpans :many
-- One run's spans in wall-clock order. The task index (migration 471) covers
-- this lookup exactly.
SELECT * FROM run_telemetry_spans
WHERE task_id = $1
ORDER BY started_at ASC, state_kind ASC;

-- name: ListProjectRunTelemetrySpans :many
-- Include spans crossing the left edge. Task status is independent of whether
-- the node has converged, and the same node can have several attempts.
SELECT sqlc.embed(run_telemetry_spans), COALESCE(agent_task_queue.status, '')::text AS task_status
FROM run_telemetry_spans
LEFT JOIN agent_task_queue ON agent_task_queue.id = run_telemetry_spans.task_id
WHERE run_telemetry_spans.project_id = sqlc.arg(project_id)
  AND run_telemetry_spans.workspace_id = sqlc.arg(workspace_id)
  AND run_telemetry_spans.started_at BETWEEN sqlc.arg(earliest)::timestamptz AND sqlc.arg(window_end)::timestamptz
  AND (run_telemetry_spans.started_at >= sqlc.arg(window_start)::timestamptz OR run_telemetry_spans.ended_at > sqlc.arg(window_start)::timestamptz)
ORDER BY run_telemetry_spans.node_id ASC NULLS FIRST, run_telemetry_spans.started_at ASC, run_telemetry_spans.id ASC
LIMIT sqlc.arg(row_limit);

-- name: DeleteRunTelemetrySpansByTask :exec
DELETE FROM run_telemetry_spans WHERE task_id = $1;

-- name: DeleteRunTelemetrySpansByProject :exec
-- Application-layer dependent cleanup: spans go before the project's nodes,
-- because node_id has no foreign key to delete them for us.
DELETE FROM run_telemetry_spans WHERE workspace_id = $1 AND project_id = $2;

-- name: DeleteRunTelemetrySpansByWorkspace :exec
DELETE FROM run_telemetry_spans WHERE workspace_id = $1;

-- name: GetTaskProjectForTelemetry :one
-- Prefer the immutable launch node. Issue runs use their current Research
-- binding, while Development and unrelated chat spans stay unassigned.
SELECT p.id AS project_id, COALESCE(r.node_id, b.node_id)::uuid AS node_id
FROM agent_task_queue atq
JOIN issue i ON i.id = atq.issue_id
JOIN project p ON p.id = i.project_id AND p.workspace_id = i.workspace_id
LEFT JOIN proposition_node_runs r ON r.task_id = atq.id AND r.workspace_id = p.workspace_id AND r.project_id = p.id
LEFT JOIN research_issue_binding b ON b.issue_id = i.id AND b.workspace_id = p.workspace_id
    AND b.project_id = p.id AND b.binding <> 'manager' AND atq.chat_session_id IS NULL
WHERE atq.id = $1;
