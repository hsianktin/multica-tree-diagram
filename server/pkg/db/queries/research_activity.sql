-- name: ListResearchActivity :many
-- One row per issue. The latest run may already have ended while an older
-- run is still working. Keep the active set separate from that history.
SELECT b.issue_id, b.node_id, b.binding, i.title, i.status, i.parent_issue_id, i.stage,
       i.assignee_type, i.assignee_id, (w.issue_prefix || '-' || i.number)::text AS identifier,
       GREATEST(i.last_activity_at, i.updated_at, comments.last_comment_at, runs.last_run_at)::timestamptz AS last_activity_at,
       comments.comment_count::bigint AS comment_count, runs.run_count::bigint AS run_count,
       runs.last_task_id::uuid AS last_task_id, COALESCE(runs.last_task_status, '')::text AS last_task_status,
       COALESCE(runs.active_task_ids, ARRAY[]::uuid[])::uuid[] AS active_task_ids
FROM research_issue_binding b
JOIN issue i ON i.id = b.issue_id AND i.workspace_id = b.workspace_id AND i.project_id = b.project_id
JOIN workspace w ON w.id = b.workspace_id
CROSS JOIN LATERAL (
    SELECT count(*) AS comment_count, max(c.updated_at) AS last_comment_at
    FROM comment c WHERE c.issue_id = i.id AND c.workspace_id = i.workspace_id AND c.type = 'comment'
) comments
CROSS JOIN LATERAL (
    SELECT count(*) AS run_count, max(GREATEST(t.created_at, t.started_at, t.completed_at)) AS last_run_at,
           (array_agg(t.id ORDER BY t.created_at DESC, t.id DESC))[1] AS last_task_id,
           (array_agg(t.status ORDER BY t.created_at DESC, t.id DESC))[1] AS last_task_status,
           array_agg(t.id ORDER BY t.created_at, t.id) FILTER (
               WHERE t.status IN ('queued', 'dispatched', 'waiting_local_directory', 'running', 'deferred')
           ) AS active_task_ids
    FROM agent_task_queue t WHERE t.issue_id = i.id AND t.chat_session_id IS NULL
) runs
WHERE b.workspace_id = @workspace_id AND b.project_id = @project_id
  AND (sqlc.narg('issue_id')::uuid IS NULL OR b.issue_id = sqlc.narg('issue_id')::uuid)
ORDER BY last_activity_at DESC, b.issue_id;

-- name: ActiveResearchIssueTask :one
-- Do not rely on the freshness window of the Front to decide whether
-- dispatch is safe. An offline, waiting or deferred task still owns work.
SELECT t.id FROM agent_task_queue t
JOIN issue i ON i.id = t.issue_id
WHERE i.workspace_id = @workspace_id AND i.project_id = @project_id AND i.id = @issue_id
  AND t.chat_session_id IS NULL
  AND t.status IN ('queued', 'dispatched', 'waiting_local_directory', 'running', 'deferred')
ORDER BY t.created_at DESC, t.id DESC LIMIT 1;

-- name: IsResearchNodeManager :one
-- Management belongs to the agent assigned to the parent's own issue.
-- Inherited issues share context without gaining a branch manager role.
SELECT EXISTS (
    SELECT 1 FROM proposition_nodes n
    JOIN issue i ON i.id = n.issue_id AND i.workspace_id = n.workspace_id AND i.project_id = n.project_id
    WHERE n.workspace_id = @workspace_id AND n.project_id = @project_id AND n.id = @node_id
      AND i.id = @issue_id AND i.assignee_type = 'agent' AND i.assignee_id = @agent_id
      AND (n.status IN ('pending','running')
           OR (@allow_concluded::boolean AND n.status IN ('proved','refuted')))
      AND EXISTS (SELECT 1 FROM proposition_nodes child WHERE child.workspace_id = n.workspace_id
          AND child.project_id = n.project_id AND child.parent_node_id = n.id)
)::boolean AS manages;

-- name: ListResearchRecoveryProjects :many
SELECT p.id, p.workspace_id, p.manager_issue_id, p.manager_agent_id, p.manager_assigned_by
FROM project p
WHERE p.mode = 'research'
AND (p.mode_changed_at IS NULL OR p.mode_changed_at <= now() - interval '15 minutes')
AND EXISTS (
    SELECT 1 FROM research_issue_binding b WHERE b.workspace_id = p.workspace_id AND b.project_id = p.id
);

-- name: ListResearchSubtreeWork :many
-- UNION also makes a malformed cyclic parent chain terminate.
WITH RECURSIVE subtree(root_id, issue_id) AS (
    SELECT i.id, i.id FROM issue i
    WHERE i.workspace_id = @workspace_id AND i.id = ANY(@root_ids::uuid[])
    UNION
    SELECT tree.root_id, child.id FROM subtree tree
    JOIN issue child ON child.parent_issue_id = tree.issue_id AND child.workspace_id = @workspace_id
), members AS (
    SELECT DISTINCT subtree.issue_id FROM subtree
), work AS (
    SELECT m.issue_id, i.status_changed_at,
           COALESCE(r.active, false)::boolean AS active_task,
           COALESCE(r.running, false)::boolean AS running_task,
           r.last_run_at::timestamptz AS last_run_at,
           r.latest_task::uuid AS latest_task,
           r.latest_work_task::uuid AS latest_work_task
    FROM members m JOIN issue i ON i.id = m.issue_id AND i.workspace_id = @workspace_id
    CROSS JOIN LATERAL (
        SELECT bool_or(t.status IN ('queued', 'dispatched', 'waiting_local_directory', 'running', 'deferred')) AS active,
               bool_or(t.status = 'running') AS running,
               max(GREATEST(t.created_at, t.started_at)) AS last_run_at,
               (array_agg(t.id ORDER BY t.created_at DESC, t.id DESC))[1] AS latest_task,
               (array_agg(t.id ORDER BY t.created_at DESC, t.id DESC) FILTER (
                   WHERE c.research_wake_key IS NULL OR c.research_wake_key NOT LIKE 'stalled:%'
               ))[1] AS latest_work_task
        FROM agent_task_queue t
        LEFT JOIN comment c ON c.id = t.trigger_comment_id AND c.workspace_id = i.workspace_id
        WHERE t.issue_id = m.issue_id AND t.chat_session_id IS NULL
    ) r
)
SELECT subtree.root_id, work.* FROM subtree JOIN work ON work.issue_id = subtree.issue_id;

-- name: LockResearchWakeIssue :one
SELECT * FROM issue WHERE id = @id AND workspace_id = @workspace_id FOR UPDATE;

-- name: GetResearchManagerTurn :one
-- The manager's latest turn in the main conversation, and the latest idle-node
-- reminder it received there.
SELECT COALESCE(bool_or(t.status IN ('queued', 'dispatched', 'waiting_local_directory', 'running', 'deferred')), false)::boolean AS active,
       max(GREATEST(t.created_at, t.started_at, t.completed_at))::timestamptz AS last_turn_at,
       (SELECT max(c.created_at) FROM comment c
        WHERE c.issue_id = @issue_id AND c.workspace_id = @workspace_id AND c.research_wake_key LIKE 'idle-nodes:%')::timestamptz AS last_reminder_at
FROM agent_task_queue t
WHERE t.issue_id = @issue_id AND t.agent_id = @agent_id AND t.chat_session_id IS NULL;

-- name: HasResearchWakeComment :one
SELECT EXISTS (
    SELECT 1 FROM comment
    WHERE issue_id = @issue_id AND workspace_id = @workspace_id AND research_wake_key = @wake_key
)::boolean;

-- name: ListCompletedComputeCallbackInputs :many
-- Delivered inputs survive comment coalescing. The trigger is retained for
-- older claims that did not persist a delivered-comment receipt. Recognize
-- the supervisor's old terminal callback format during rolling upgrades.
SELECT c.* FROM comment c
JOIN agent_task_queue submitter ON submitter.id = c.source_task_id AND submitter.agent_id = @agent_id AND submitter.issue_id = c.issue_id
WHERE c.issue_id = @issue_id AND c.workspace_id = @workspace_id
  AND c.id = ANY(@comment_ids::uuid[])
  -- Receipt-backed terminal delivery already owns conversation routing.
  AND NOT EXISTS (SELECT 1 FROM compute_event e WHERE e.workspace_id = c.workspace_id AND e.callback_comment_id = c.id)
  AND (c.compute_callback OR (
      c.author_type = 'agent'
      AND c.content LIKE '[@%'
      AND strpos(c.content, '](mention://agent/' || submitter.agent_id::text || ') Durable computation ') > 0
      AND EXISTS (
          SELECT 1 FROM agent a WHERE a.id = c.author_id AND a.workspace_id = c.workspace_id
              AND lower(btrim(a.name)) = @supervisor_name
      )
  ));

-- name: CreateComputeHandoffInboxItem :one
-- A directed handoff to a human assignee is distinct from the ordinary
-- subscriber traffic suppressed for Research issues.
INSERT INTO inbox_item (id, workspace_id, recipient_type, recipient_id, type, severity,
                        issue_id, title, body, actor_type, details)
SELECT COALESCE(sqlc.narg('id')::uuid, gen_random_uuid()), i.workspace_id, 'member',
       i.assignee_id, 'new_comment', 'action_required', i.id, i.title, c.content, 'system',
       jsonb_build_object('comment_id', c.id)
FROM issue i
JOIN member m ON m.workspace_id = i.workspace_id AND m.user_id = i.assignee_id
JOIN comment c ON c.workspace_id = i.workspace_id AND c.issue_id = i.id AND c.id = @comment_id
WHERE i.workspace_id = @workspace_id AND i.id = @issue_id AND i.assignee_type = 'member'
RETURNING *;

-- name: CreateComputeUnavailableInboxItem :one
-- A failed automatic continuation needs direct human attention even when the
-- issue belongs to a research project. Require a current workspace member and
-- a system-authored resolution comment on that same issue.
INSERT INTO inbox_item (id, workspace_id, recipient_type, recipient_id, type, severity,
                        issue_id, title, body, actor_type, details)
SELECT COALESCE(sqlc.narg('id')::uuid, gen_random_uuid()), i.workspace_id, 'member',
       m.user_id, 'new_comment', 'action_required', i.id, i.title, c.content, 'system',
       jsonb_build_object('comment_id', c.id)
FROM issue i
JOIN member m ON m.workspace_id = i.workspace_id AND m.user_id = @recipient_id
JOIN comment c ON c.workspace_id = i.workspace_id AND c.issue_id = i.id AND c.id = @comment_id
WHERE i.workspace_id = @workspace_id AND i.id = @issue_id
  AND c.author_type = 'system' AND c.research_wake_key LIKE 'compute:unavailable:%'
RETURNING *;
