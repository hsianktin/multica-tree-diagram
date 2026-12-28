-- name: WorkspaceProgressProjects :many
SELECT id, title, mode, status, lead_type, lead_id FROM project
WHERE workspace_id = @workspace_id AND (sqlc.narg('project_id')::uuid IS NULL OR id = sqlc.narg('project_id'))
ORDER BY title, id;

-- name: WorkspaceProgressNodes :many
SELECT n.id, n.project_id, n.title, n.status
FROM proposition_nodes n JOIN project p ON p.id = n.project_id AND p.workspace_id = n.workspace_id
WHERE n.workspace_id = @workspace_id AND p.mode = 'research'
  AND (sqlc.narg('project_id')::uuid IS NULL OR n.project_id = sqlc.narg('project_id'))
ORDER BY n.created_at, n.id;

-- name: WorkspaceProgressIssues :many
SELECT i.id, i.project_id, i.parent_issue_id, i.title, i.number, COALESCE(s.category, i.status)::text AS status,
       i.assignee_type, i.assignee_id, i.creator_type, i.creator_id, b.node_id, latest.run_at, COALESCE(latest.run_status, '')::text AS run_status
FROM issue i
JOIN project p ON p.workspace_id = i.workspace_id AND p.id = i.project_id
-- The latest actual execution is independent of the timeline window and event cap.
-- Apply the same visibility rules as the timeline before choosing the latest run.
LEFT JOIN LATERAL (
    SELECT COALESCE(t.completed_at, t.started_at)::timestamptz AS run_at, t.status AS run_status
    FROM agent_task_queue t
    JOIN agent a ON a.id = t.agent_id AND a.workspace_id = i.workspace_id
    WHERE t.issue_id = i.id AND t.chat_session_id IS NULL AND t.started_at IS NOT NULL
      AND t.agent_id = ANY(@allowed_agents::uuid[])
    ORDER BY run_at DESC, t.id DESC
    LIMIT 1
) latest ON TRUE
LEFT JOIN issue_status s ON s.workspace_id = i.workspace_id AND s.key = i.status
LEFT JOIN research_issue_binding b ON b.workspace_id = i.workspace_id AND b.project_id = i.project_id
    AND b.issue_id = i.id AND b.binding IN ('direct', 'inherited')
WHERE i.workspace_id = @workspace_id AND i.id IS DISTINCT FROM p.manager_issue_id
  AND (sqlc.narg('project_id')::uuid IS NULL OR i.project_id = sqlc.narg('project_id'))
ORDER BY i.number, i.id;

-- name: WorkspaceProgressSegments :many
-- Ignore comments and updated_at. Only execution intervals, actual status
-- transitions and explicitly published milestones belong on the timeline.
WITH events AS (
    SELECT t.id, t.issue_id, 'run'::text AS kind, t.status,
           COALESCE(t.started_at, t.created_at)::timestamptz AS started_at,
           t.completed_at, a.name AS label
    FROM agent_task_queue t
    JOIN agent a ON a.id = t.agent_id AND a.workspace_id = @workspace_id
    WHERE t.agent_id = ANY(@allowed_agents::uuid[]) AND t.chat_session_id IS NULL AND t.issue_id IS NOT NULL
      AND (t.completed_at >= @since OR t.status IN ('queued','dispatched','running','waiting_local_directory','deferred'))
    UNION ALL
    SELECT l.id, l.issue_id, 'status', COALESCE(s.category, l.details->>'to', ''), l.created_at,
           l.created_at, ''
    FROM activity_log l
    LEFT JOIN issue_status s ON s.workspace_id = l.workspace_id AND s.key = l.details->>'to'
    WHERE l.workspace_id = @workspace_id AND l.action = 'status_changed' AND l.created_at >= @since
    UNION ALL
    SELECT m.comment_id, m.source_issue_id, 'milestone', 'milestone', m.published_at, m.published_at, ''
    FROM issue_progress_milestone m
    JOIN comment c ON c.id = m.comment_id AND c.workspace_id = m.workspace_id AND c.issue_id = m.source_issue_id
    JOIN issue src ON src.workspace_id = m.workspace_id AND src.id = m.source_issue_id AND src.project_id = m.project_id
    WHERE m.workspace_id = @workspace_id AND m.published_at >= @since
)
SELECT e.* FROM events e
JOIN issue i ON i.id = e.issue_id AND i.workspace_id = @workspace_id
JOIN project p ON p.workspace_id = i.workspace_id AND p.id = i.project_id
WHERE i.id IS DISTINCT FROM p.manager_issue_id
  AND (sqlc.narg('project_id')::uuid IS NULL OR i.project_id = sqlc.narg('project_id'))
ORDER BY e.completed_at DESC NULLS FIRST, e.started_at DESC, e.id
LIMIT @max_events;

-- name: WorkspaceProgressMentions :many
-- Open issues where someone else named this member and is still waiting: the
-- newest explicit mention that has no later comment by the member, is not
-- resolved, and whose notification is not archived. A review or blocked status
-- is not a request for the member, and neither is a mention of everyone or of a squad.
-- Manager issues and issues without a project have no Home row but count here.
WITH named AS (
    SELECT c.issue_id, c.id AS comment_id, c.author_type, c.author_id, c.created_at
    FROM comment c
    WHERE c.workspace_id = sqlc.arg('workspace_id') AND c.resolved_at IS NULL
      AND NOT (c.author_type = 'member' AND c.author_id = sqlc.arg('member_id')::uuid)
      AND lower(c.content) LIKE sqlc.arg('mention_pattern')::text
    UNION ALL
    SELECT i.id, NULL::uuid, i.creator_type, i.creator_id, i.created_at
    FROM issue i
    WHERE i.workspace_id = sqlc.arg('workspace_id')
      AND NOT (i.creator_type = 'member' AND i.creator_id = sqlc.arg('member_id')::uuid)
      AND i.status NOT IN ('done', 'cancelled') AND i.description LIKE sqlc.arg('mention_pattern')::text
)
SELECT DISTINCT ON (i.id) i.id AS issue_id, i.project_id, i.title, i.number, i.status, n.comment_id, n.created_at,
       COALESCE(a.name, u.name, '')::text AS author
FROM named n
JOIN issue i ON i.id = n.issue_id AND i.workspace_id = sqlc.arg('workspace_id')
LEFT JOIN issue_status s ON s.workspace_id = i.workspace_id AND s.key = i.status
LEFT JOIN agent a ON n.author_type = 'agent' AND a.id = n.author_id AND a.workspace_id = i.workspace_id
LEFT JOIN "user" u ON n.author_type = 'member' AND u.id = n.author_id
WHERE COALESCE(s.category, i.status) NOT IN ('done', 'cancelled')
  AND (sqlc.narg('project_id')::uuid IS NULL OR i.project_id = sqlc.narg('project_id'))
  AND NOT EXISTS (
      SELECT 1 FROM comment r
      WHERE r.issue_id = i.id AND r.author_type = 'member' AND r.author_id = sqlc.arg('member_id')::uuid
        AND r.created_at > n.created_at
  )
  AND NOT EXISTS (
      SELECT 1 FROM inbox_item x
      WHERE x.workspace_id = i.workspace_id AND x.recipient_type = 'member' AND x.recipient_id = sqlc.arg('member_id')::uuid
        AND x.issue_id = i.id AND x.archived
        AND CASE WHEN n.comment_id IS NULL THEN x.type = 'mentioned' AND x.details->>'comment_id' IS NULL
                 ELSE x.details->>'comment_id' = n.comment_id::text END
  )
ORDER BY i.id, n.created_at DESC, n.comment_id;
