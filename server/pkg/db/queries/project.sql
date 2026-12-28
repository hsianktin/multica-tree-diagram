-- name: ListProjects :many
SELECT * FROM project
WHERE workspace_id = $1
  AND (sqlc.narg('status')::text IS NULL OR status = sqlc.narg('status'))
  AND (sqlc.narg('priority')::text IS NULL OR priority = sqlc.narg('priority'))
ORDER BY created_at DESC;

-- name: GetProjectInWorkspace :one
SELECT * FROM project
WHERE id = $1 AND workspace_id = $2;

-- name: LockProjectForChatSessionCreate :one
-- Conflicts with project deletion so a chat session cannot commit a soft
-- project reference after the delete transaction has swept existing sessions.
SELECT id FROM project
WHERE id = $1 AND workspace_id = $2
FOR KEY SHARE;

-- name: CreateProject :one
WITH saved AS (
INSERT INTO project (
    workspace_id, title, description, icon, status,
    lead_type, lead_id, priority, start_date, due_date, mode
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, COALESCE(sqlc.narg('mode')::text, 'development')
) RETURNING *
), ensure_root AS (
    INSERT INTO proposition_nodes (workspace_id, project_id, relation_type, title, is_default_root)
    SELECT s.workspace_id, s.id, 'ROOT', s.title, true FROM saved s
    WHERE s.mode = 'research' AND NOT EXISTS (
        SELECT 1 FROM proposition_nodes n
        WHERE n.workspace_id = s.workspace_id AND n.project_id = s.id AND n.parent_node_id IS NULL
    )
)
SELECT * FROM saved;

-- name: UpdateProject :one
WITH saved AS (
UPDATE project SET
    title = COALESCE(sqlc.narg('title'), title),
    description = sqlc.narg('description'),
    icon = sqlc.narg('icon'),
    status = COALESCE(sqlc.narg('status'), status),
    priority = COALESCE(sqlc.narg('priority'), priority),
    mode_changed_at = CASE WHEN mode IS DISTINCT FROM COALESCE(sqlc.narg('mode'), mode) THEN now() ELSE mode_changed_at END,
    mode = COALESCE(sqlc.narg('mode'), mode),
    default_node_manager_agent_id = CASE
        WHEN COALESCE(sqlc.narg('mode')::text, mode) <> 'research' THEN NULL
        WHEN sqlc.arg('set_default_node_manager')::boolean THEN sqlc.narg('default_node_manager_agent_id')::uuid
        ELSE default_node_manager_agent_id
    END,
    lead_type = sqlc.narg('lead_type'),
    lead_id = sqlc.narg('lead_id'),
    start_date = sqlc.narg('start_date'),
    due_date = sqlc.narg('due_date'),
    updated_at = now()
WHERE project.id = $1
RETURNING *
), ensure_root AS (
    INSERT INTO proposition_nodes (workspace_id, project_id, relation_type, title, is_default_root)
    SELECT s.workspace_id, s.id, 'ROOT', s.title, true FROM saved s
    WHERE s.mode = 'research' AND NOT EXISTS (
        SELECT 1 FROM proposition_nodes n
        WHERE n.workspace_id = s.workspace_id AND n.project_id = s.id AND n.parent_node_id IS NULL
    )
)
SELECT * FROM saved;

-- name: DeleteProject :exec
-- Defense-in-depth: workspace_id is a SQL-layer tenant guard. See DeleteIssue.
WITH pins AS (DELETE FROM project_file_pin WHERE project_id = $1 AND project_file_pin.workspace_id = $2),
conversation_pins AS (DELETE FROM conversation_file_pin WHERE conversation_file_pin.project_id = $1 AND conversation_file_pin.workspace_id = $2)
DELETE FROM project WHERE project.id = $1 AND project.workspace_id = $2;

-- name: CountIssuesByProject :one
SELECT count(*) FROM issue i
WHERE i.project_id = $1
  AND NOT EXISTS (SELECT 1 FROM project mp WHERE mp.workspace_id = i.workspace_id AND mp.manager_issue_id = i.id);

-- name: GetProjectIssueStats :many
SELECT project_id,
       count(*)::bigint AS total_count,
       count(*) FILTER (WHERE issue_effective_status(workspace_id, status) IN ('done', 'cancelled'))::bigint AS done_count
FROM issue i
WHERE i.project_id = ANY(sqlc.arg('project_ids')::uuid[])
  AND NOT EXISTS (SELECT 1 FROM project mp WHERE mp.workspace_id = i.workspace_id AND mp.manager_issue_id = i.id)
GROUP BY project_id;
