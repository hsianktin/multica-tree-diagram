-- name: LockProjectManagerCandidate :one
SELECT * FROM agent WHERE id = $1 AND workspace_id = $2 AND kind = 'user' FOR SHARE;

-- name: SetProjectManager :one
-- The manager issue survives a replacement or removal: it carries the log.
UPDATE project
SET manager_agent_id = sqlc.narg('manager_agent_id'),
    manager_assigned_by = sqlc.narg('manager_assigned_by'),
    manager_issue_id = sqlc.narg('manager_issue_id'),
    updated_at = now()
WHERE id = sqlc.arg('id') AND workspace_id = sqlc.arg('workspace_id')
RETURNING *;

-- name: HasProjectManagerEvent :one
-- A completion key identifies one issue revision or one terminal root.
-- Redelivery stays silent even after the manager has finished its turn.
SELECT EXISTS (
    SELECT 1 FROM comment c
    WHERE c.workspace_id = @workspace_id AND c.issue_id = @manager_issue_id
      AND c.author_type = 'system' AND c.type = 'system'
      AND right(c.content, length(@dedupe_marker::text)) = @dedupe_marker::text
) AS present;

-- name: MergeSystemNoticeIntoQueuedIssueTask :one
-- These platform-owned inputs can be folded into a queued issue turn
-- without replacing the turn's original attribution.
UPDATE agent_task_queue
SET coalesced_comment_ids = (
    SELECT COALESCE(array_agg(DISTINCT e), '{}')
    FROM unnest(array_append(coalesced_comment_ids, sqlc.arg('comment_id')::uuid)) AS e
    WHERE e IS NOT NULL
)
WHERE status = 'queued' AND id = (
    SELECT t.id FROM agent_task_queue t
    WHERE t.issue_id = sqlc.arg('issue_id')
      AND t.agent_id = sqlc.arg('agent_id')
      AND t.status = 'queued'
      AND COALESCE(t.context->>'proposition_node_run', 'false') = 'false'
      AND (COALESCE(sqlc.narg('head_sha')::text, '') = '' OR t.context->>'head_sha' = sqlc.narg('head_sha')::text)
    ORDER BY t.created_at DESC
    LIMIT 1
)
RETURNING *;

-- name: ClearProjectManagerForAgent :many
-- Clear the assignment and park its issue in the same statement. A concurrent
-- replacement takes the same project row lock before changing the assignee.
WITH cleared AS (
    UPDATE project p
    SET manager_agent_id = NULL, manager_assigned_by = NULL, updated_at = now()
    WHERE p.workspace_id = $1 AND p.manager_agent_id = $2
    RETURNING p.*
), parked AS (
    UPDATE issue i
    SET assignee_type = NULL, assignee_id = NULL, status = 'cancelled', revision = i.revision + 1, updated_at = now()
    FROM cleared p WHERE i.id = p.manager_issue_id AND i.workspace_id = p.workspace_id
)
SELECT * FROM cleared;

-- name: LockProjectForManagerChange :one
-- Serializes assignment, memory revision appends, and deletion.
SELECT * FROM project WHERE id = $1 AND workspace_id = $2 FOR UPDATE;

-- name: GetProjectByManagerIssue :one
SELECT * FROM project WHERE workspace_id = $1 AND manager_issue_id = $2 AND id = sqlc.arg('project_id');

-- name: SetProjectManagerIssueAssignee :one
-- Points the manager issue at the current manager (or none) and reopens or
-- parks it. Bypasses the assignment handler on purpose: the manager issue is
-- woken by milestones and comments, never by being assigned.
UPDATE issue
SET assignee_type = sqlc.narg('assignee_type'),
    assignee_id = sqlc.narg('assignee_id'),
    status = sqlc.arg('status'),
    revision = revision + 1,
    updated_at = now()
WHERE id = sqlc.arg('id') AND workspace_id = sqlc.arg('workspace_id')
RETURNING *;

-- name: GetProjectManagerMemory :one
-- Joining the project distinguishes a deleted project from an empty memory.
SELECT p.id AS project_id, COALESCE(m.revision, 0)::bigint AS revision,
       COALESCE(m.body, '')::text AS body,
       COALESCE(m.editor_type, '')::text AS editor_type, m.editor_id, COALESCE(m.note, '')::text AS note, m.created_at
FROM project p
LEFT JOIN LATERAL (
    SELECT r.revision, r.body, r.editor_type, r.editor_id, r.note, r.created_at
    FROM project_manager_memory_revision r
    WHERE r.workspace_id = p.workspace_id AND r.project_id = p.id
      AND (sqlc.narg('revision')::bigint IS NULL OR r.revision = sqlc.narg('revision'))
    ORDER BY r.revision DESC
    LIMIT 1
) AS m ON true
WHERE p.id = sqlc.arg('project_id') AND p.workspace_id = sqlc.arg('workspace_id');

-- name: ListProjectManagerMemoryRevisions :many
-- History without bodies, newest first. before_revision pages backwards.
SELECT revision, editor_type, editor_id, note, octet_length(body)::bigint AS size_bytes, created_at
FROM project_manager_memory_revision
WHERE workspace_id = sqlc.arg('workspace_id') AND project_id = sqlc.arg('project_id')
  AND (sqlc.narg('before_revision')::bigint IS NULL OR revision < sqlc.narg('before_revision'))
ORDER BY revision DESC
LIMIT sqlc.arg('limit_count');

-- name: AppendProjectManagerMemory :one
INSERT INTO project_manager_memory_revision (workspace_id, project_id, revision, body, editor_type, editor_id, note)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: DeleteProjectManagerMemory :exec
DELETE FROM project_manager_memory_revision WHERE workspace_id = $1 AND project_id = $2;
