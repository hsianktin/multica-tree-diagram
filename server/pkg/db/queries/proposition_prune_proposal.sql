-- name: ListStalledPropositionRuns :many
-- Only open, registered branch runs in managed projects. Before persisting
-- a proposal the caller takes the tree lock, locks these rows and rechecks.
WITH RECURSIVE candidates AS MATERIALIZED (
    SELECT binding.workspace_id, binding.project_id, binding.node_id, binding.task_id,
           t.status = 'queued' AS long_queued, t.created_at, n.parent_node_id, n.status, n.relation_type
    FROM proposition_node_runs binding
    JOIN agent_task_queue t ON t.id = binding.task_id
    JOIN proposition_nodes n ON n.workspace_id = binding.workspace_id
        AND n.project_id = binding.project_id AND n.id = binding.node_id
    JOIN project p ON p.workspace_id = binding.workspace_id AND p.id = binding.project_id
    JOIN agent a ON a.id = t.agent_id AND a.workspace_id = p.workspace_id
        AND a.archived_at IS NULL AND a.runtime_id = t.runtime_id
    JOIN agent_runtime r ON r.id = t.runtime_id AND r.workspace_id = p.workspace_id
    WHERE (sqlc.narg('task_id')::uuid IS NULL OR t.id = sqlc.narg('task_id')::uuid)
      AND p.manager_agent_id IS NOT NULL AND p.manager_issue_id IS NOT NULL
      AND n.parent_node_id IS NOT NULL AND n.status IN ('pending', 'running')
      AND t.status IN ('queued', 'running')
      AND r.status = 'online' AND COALESCE(r.last_seen_at, r.updated_at) >= @healthy_since
      AND (r.visibility = 'public' OR (r.visibility = 'private' AND r.owner_id = a.owner_id))
      AND CASE
          WHEN t.status = 'queued' THEN GREATEST(t.created_at, t.fire_at) <= @stalled_since
          WHEN t.status = 'running' AND n.progress_done = 0 AND t.started_at <= @stalled_since THEN (
              SELECT COALESCE(sum(s.input_tokens::numeric + s.cached_input_tokens + s.output_tokens), 0)
              FROM run_telemetry_spans s
              WHERE s.task_id = t.id AND s.workspace_id = p.workspace_id AND s.project_id = p.id AND s.node_id = n.id
                AND s.token_source IN ('provider', 'provider_turn')
          ) >= @token_threshold::bigint
          ELSE false
      END
      AND NOT EXISTS (
          SELECT 1 FROM node_messages m
          WHERE m.workspace_id = p.workspace_id AND m.project_id = p.id
            AND m.source_node_id = n.id AND m.node_id IS NULL AND m.tag = 'prune_proposal:' || t.id::text
      )
), ancestors AS (
    -- Match the follow-up boundary in PropositionNodeRunIsOpen.
    SELECT c.task_id, c.workspace_id, c.project_id, c.parent_node_id, c.status, c.relation_type
    FROM candidates c
    UNION ALL
    SELECT a.task_id, a.workspace_id, a.project_id, parent.parent_node_id, parent.status, parent.relation_type
    FROM ancestors a
    JOIN proposition_nodes parent ON parent.id = a.parent_node_id
        AND parent.workspace_id = a.workspace_id AND parent.project_id = a.project_id
    WHERE a.status IN ('pending', 'running')
      AND a.relation_type <> 'SUBSET'
)
SELECT c.workspace_id, c.project_id, c.node_id, c.task_id, c.long_queued
FROM candidates c
WHERE NOT EXISTS (
    SELECT 1 FROM ancestors a WHERE a.task_id = c.task_id AND a.status NOT IN ('pending', 'running')
)
ORDER BY c.created_at, c.task_id
LIMIT 50;

-- name: LockPropositionPruneProposalNode :one
SELECT id FROM proposition_nodes
WHERE workspace_id = $1 AND project_id = $2 AND id = $3
FOR SHARE;

-- name: LockPropositionPruneProposalTask :one
SELECT id FROM agent_task_queue WHERE id = $1 FOR SHARE;

-- name: QueueMainAgentPruneProposal :exec
-- Only the Main Agent receives the live input. An idle manager will see the
-- durable message in its next startup history.
WITH recipient AS (
    SELECT p.workspace_id, t.id, t.issue_id, t.agent_id, t.session_id
    FROM project p
    JOIN agent a ON a.id = p.manager_agent_id AND a.workspace_id = p.workspace_id AND a.archived_at IS NULL
    JOIN agent_task_queue t ON t.issue_id = p.manager_issue_id AND t.agent_id = a.id
    WHERE p.workspace_id = @workspace_id AND p.id = @project_id
      AND t.chat_session_id IS NULL AND t.status IN ('running', 'dispatched', 'waiting_local_directory', 'queued')
      AND COALESCE(t.context->>'proposition_node_run', 'false') = 'false'
    ORDER BY array_position(ARRAY['running', 'waiting_local_directory', 'dispatched', 'queued'], t.status::text),
             t.created_at DESC, t.id DESC
    LIMIT 1
    FOR SHARE OF t
)
INSERT INTO task_intervention (workspace_id, task_id, issue_id, agent_id, session_id,
                               actor_type, actor_id, kind, content, proposition_message_id, created_at)
SELECT r.workspace_id, r.id, r.issue_id, r.agent_id, r.session_id,
       'system', '00000000-0000-0000-0000-000000000000'::uuid, 'input', @content, @message_id, clock_timestamp()
FROM recipient r;
