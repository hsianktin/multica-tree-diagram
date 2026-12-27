-- name: ListIssueProgressSources :many
SELECT COALESCE(n.id, i.id)::uuid AS id, i.id AS issue_id, COALESCE(n.title, i.title)::text AS title,
       (f.source_issue_id IS NOT NULL)::boolean AS following
FROM issue i
LEFT JOIN proposition_nodes n ON n.workspace_id = i.workspace_id AND n.project_id = i.project_id
    AND n.issue_id = i.id AND n.parent_node_id = sqlc.narg('parent_id')::uuid
LEFT JOIN issue_progress_follow f ON f.workspace_id = i.workspace_id AND f.project_id = i.project_id
    AND f.recipient_issue_id = @recipient_issue_id AND f.source_issue_id = i.id
WHERE i.workspace_id = @workspace_id AND i.project_id = @project_id AND i.id <> @recipient_issue_id
    AND (sqlc.narg('parent_id')::uuid IS NULL OR n.id IS NOT NULL)
    AND (sqlc.narg('source_key')::uuid IS NULL OR COALESCE(n.id, i.id) = sqlc.narg('source_key')::uuid)
ORDER BY COALESCE(n.title, i.title), COALESCE(n.id, i.id);

-- name: LockIssueProgressParticipants :many
-- Match the ID order of bulk issue deletion. Holding these locks first also
-- gives comment deletion and milestone publication the same issue -> comment order.
SELECT id, assignee_type, assignee_id
FROM issue
WHERE workspace_id = @workspace_id AND project_id = @project_id AND id = ANY(@issue_ids::uuid[])
ORDER BY id
FOR SHARE;

-- name: FollowIssueProgress :exec
INSERT INTO issue_progress_follow (workspace_id, project_id, recipient_issue_id, source_issue_id)
VALUES (@workspace_id, @project_id, @recipient_issue_id, @source_issue_id)
ON CONFLICT (workspace_id, project_id, recipient_issue_id, source_issue_id) DO NOTHING;

-- name: UnfollowIssueProgress :exec
DELETE FROM issue_progress_follow
WHERE workspace_id = @workspace_id AND project_id = @project_id
    AND recipient_issue_id = @recipient_issue_id AND source_issue_id = @source_issue_id;

-- name: PublishIssueProgressMilestone :execrows
INSERT INTO issue_progress_milestone (workspace_id, project_id, source_issue_id, comment_id)
SELECT c.workspace_id, @project_id, c.issue_id, c.id
FROM comment c
WHERE c.workspace_id = @workspace_id AND c.issue_id = @source_issue_id AND c.id = @comment_id
    AND c.type IN ('comment', 'progress_update')
FOR KEY SHARE OF c
ON CONFLICT (workspace_id, project_id, source_issue_id, comment_id)
DO UPDATE SET published_at = issue_progress_milestone.published_at;

-- name: ListFollowedIssueProgress :many
WITH followed AS (
    SELECT f.workspace_id, f.project_id, f.source_issue_id, f.followed_at
    FROM issue_progress_follow f
    JOIN issue i ON i.workspace_id = f.workspace_id AND i.project_id = f.project_id AND i.id = f.source_issue_id
    WHERE f.workspace_id = @workspace_id AND f.project_id = @project_id AND f.recipient_issue_id = @recipient_issue_id
        AND f.source_issue_id = ANY(@allowed_sources::uuid[])
), status_updates AS (
    SELECT DISTINCT ON (f.source_issue_id, a.details->>'revision')
        a.id, f.source_issue_id AS issue_id, 'status'::text AS source_type,
        (a.details->>'issue_progress')::text AS kind, (a.details->>'occurred_at')::timestamptz AS occurred_at
    FROM followed f
    JOIN activity_log a ON a.workspace_id = f.workspace_id AND a.issue_id = f.source_issue_id
    WHERE a.created_at >= f.followed_at AND a.action = 'status_changed'
        AND a.details->>'issue_progress' IN ('done', 'blocked')
        AND a.details->>'project_id' = f.project_id::text
        AND (a.details->>'occurred_at')::timestamptz >= f.followed_at
    ORDER BY f.source_issue_id, a.details->>'revision', a.created_at, a.id
)
SELECT id, issue_id, source_type, kind, occurred_at FROM status_updates
UNION ALL
SELECT c.id, f.source_issue_id, 'comment'::text, 'milestone'::text, m.published_at
FROM followed f
JOIN issue_progress_milestone m ON m.workspace_id = f.workspace_id AND m.project_id = f.project_id
    AND m.source_issue_id = f.source_issue_id AND m.published_at >= f.followed_at
JOIN comment c ON c.workspace_id = f.workspace_id AND c.issue_id = f.source_issue_id AND c.id = m.comment_id
ORDER BY occurred_at DESC, id DESC LIMIT 50;

-- name: DeliverIssueProgress :many
-- Resolve the audience at delivery time. Only explicit follows and current
-- workspace members or assigned agents can receive a passive inbox item.
WITH progress AS (
    SELECT a.workspace_id, (a.details->>'project_id')::uuid AS project_id, a.issue_id,
           a.id AS anchor_id, 'activity_id'::text AS anchor_type,
           'status:' || (a.details->>'revision') AS event_key,
           a.details->>'issue_progress' AS kind,
           (a.details->>'occurred_at')::timestamptz AS occurred_at,
           a.actor_type, a.actor_id
    FROM activity_log a
    WHERE a.id = sqlc.narg('activity_id')::uuid AND a.action = 'status_changed'
        AND a.details->>'issue_progress' IN ('done', 'blocked')
    UNION ALL
    SELECT m.workspace_id, m.project_id, m.source_issue_id, c.id, 'comment_id',
           'milestone:' || c.id, 'milestone', m.published_at, c.author_type, c.author_id
    FROM issue_progress_milestone m
    JOIN comment c ON c.workspace_id = m.workspace_id AND c.issue_id = m.source_issue_id AND c.id = m.comment_id
    WHERE m.workspace_id = sqlc.arg('workspace_id')::uuid AND m.project_id = sqlc.arg('project_id')::uuid
        AND m.source_issue_id = sqlc.arg('source_issue_id')::uuid AND m.comment_id = sqlc.narg('comment_id')::uuid
), source AS MATERIALIZED (
    -- Match issue deletion's lock order before locking the follows.
    SELECT progress.*, i.title
    FROM progress
    JOIN issue i ON i.workspace_id = progress.workspace_id AND i.project_id = progress.project_id
        AND i.id = progress.issue_id
    FOR KEY SHARE OF i
), follows AS MATERIALIZED (
    SELECT source.*, recipient.id AS recipient_issue_id, recipient.assignee_type, recipient.assignee_id
    FROM source
    JOIN project p ON p.workspace_id = source.workspace_id AND p.id = source.project_id
    JOIN issue_progress_follow f ON f.workspace_id = source.workspace_id AND f.project_id = source.project_id
        AND f.source_issue_id = source.issue_id AND f.followed_at <= source.occurred_at
    JOIN issue recipient ON recipient.workspace_id = f.workspace_id AND recipient.project_id = f.project_id
        AND recipient.id = f.recipient_issue_id
    WHERE p.mode = 'development' OR (p.mode = 'research' AND EXISTS (
        SELECT 1 FROM proposition_nodes a
        JOIN proposition_nodes b ON b.workspace_id = a.workspace_id AND b.project_id = a.project_id
            AND b.parent_node_id = a.parent_node_id
        WHERE a.workspace_id = p.workspace_id AND a.project_id = p.id
            AND a.issue_id = source.issue_id AND b.issue_id = recipient.id
    ))
    FOR SHARE OF f
), audience AS (
    SELECT f.*, m.user_id AS recipient_id, 'member'::text AS recipient_type
    FROM follows f
    JOIN LATERAL (
        SELECT user_id FROM issue_subscriber
        WHERE issue_id = f.recipient_issue_id AND user_type = 'member' AND unsubscribed_at IS NULL
        UNION
        SELECT f.assignee_id WHERE f.assignee_type = 'member'
    ) s ON true
    JOIN member m ON m.workspace_id = f.workspace_id AND m.user_id = s.user_id
    UNION ALL
    SELECT f.*, a.id, 'agent'
    FROM follows f
    JOIN agent a ON a.workspace_id = f.workspace_id AND a.id = f.assignee_id AND f.assignee_type = 'agent'
)
INSERT INTO inbox_item (
    id, workspace_id, recipient_type, recipient_id, type, severity,
    issue_id, title, actor_type, actor_id, details
)
-- The existing inbox primary key deduplicates event replay per recipient.
SELECT md5(concat_ws(':', 'issue-progress', workspace_id, issue_id, event_key, recipient_type, recipient_id))::uuid,
       workspace_id, recipient_type, recipient_id, 'issue_progress', 'info',
       issue_id, title, actor_type, actor_id,
       jsonb_build_object(anchor_type, anchor_id, 'progress_kind', kind)
FROM audience a
WHERE (a.actor_type = 'member' AND a.actor_id = a.recipient_id AND a.recipient_type = 'member') IS NOT TRUE
    AND NOT EXISTS (
        -- The status listener runs before activity delivery. Match the exact
        -- issue revision, including notifications bubbled from parent issues.
        -- Muted, unsubscribed or Research-suppressed status delivery leaves no row.
        SELECT 1 FROM inbox_item i
        WHERE a.anchor_type = 'activity_id' AND a.recipient_type = 'member'
            AND i.workspace_id = a.workspace_id AND i.issue_id = a.issue_id
            AND i.recipient_type = a.recipient_type AND i.recipient_id = a.recipient_id
            AND i.type = 'status_changed' AND 'status:' || (i.details->>'revision') = a.event_key
    )
ON CONFLICT (id) DO NOTHING
RETURNING *;
