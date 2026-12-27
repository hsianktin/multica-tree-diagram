-- name: ListInboxItems :many
SELECT i.*,
       iss.status AS issue_status,
       iss.priority AS issue_priority
FROM inbox_item i
LEFT JOIN issue iss ON iss.id = i.issue_id
WHERE i.workspace_id = $1 AND i.recipient_type = $2 AND i.recipient_id = $3 AND i.archived = false
ORDER BY i.created_at DESC;

-- name: ListInboxGroupItems :many
-- The rows of ListInboxItems a client needs to draw one entry per issue: each
-- issue's newest notification and, when different, the newest one that carries
-- a comment anchor. Read and archive act on the whole issue or on its newest
-- row, so older rows are never shown.
WITH active AS MATERIALIZED (
    SELECT i.id,
           COALESCE(i.issue_id, i.id) AS group_id,
           i.created_at,
           NULLIF(i.details->>'comment_id', '') IS NOT NULL AS anchored
    FROM inbox_item i
    WHERE i.workspace_id = $1 AND i.recipient_type = $2 AND i.recipient_id = $3 AND i.archived = false
), selected_ids AS (
    (SELECT DISTINCT ON (group_id) id FROM active ORDER BY group_id, created_at DESC, id DESC)
    UNION
    (SELECT DISTINCT ON (group_id) id FROM active WHERE anchored ORDER BY group_id, created_at DESC, id DESC)
)
SELECT i.*,
       iss.status AS issue_status,
       iss.priority AS issue_priority
FROM inbox_item i
JOIN selected_ids selected ON selected.id = i.id
LEFT JOIN issue iss ON iss.id = i.issue_id
ORDER BY i.created_at DESC, i.id DESC;

-- name: ListArchivedInboxItems :many
-- Archived counterpart of ListInboxItems, backing the inbox's "Archived"
-- sub-view (MUL-3736).
--
-- An issue whose group still has an active row is excluded: archiving is
-- issue-level, so a NEW notification on an already-archived issue leaves the
-- old archived rows in place alongside the fresh active one. The issue belongs
-- in the main inbox at that point, and the two lists must stay mutually
-- exclusive per issue group — otherwise the same issue renders in both. The
-- exclusion lives here rather than in the client so neither list depends on
-- the other's cache being loaded. Items without an issue_id group on their own
-- id and can never have an active sibling, hence the IS NULL short-circuit.
--
-- LIMIT applies to ISSUE GROUPS, not raw notification rows. Applying it after
-- the final SELECT lets one noisy issue consume all 200 rows and hide other
-- archived issues, which makes both the visible list and its count too small.
-- The response stays bounded at two rows per group: the newest row the UI
-- renders plus, when different, the newest row carrying a comment anchor. The
-- client already merges those two rows while deduplicating, preserving direct
-- comment landing without sending every historical notification in the group.
-- Keep the materialized working set narrow: full row data is joined only for
-- the final selected ids, not copied for every archived notification scanned.
WITH eligible_archived AS MATERIALIZED (
    SELECT i.id,
           COALESCE(i.issue_id, i.id) AS group_id,
           i.created_at,
           i.details
    FROM inbox_item i
    WHERE i.workspace_id = $1
      AND i.recipient_type = $2
      AND i.recipient_id = $3
      AND i.archived = true
      AND (i.issue_id IS NULL OR NOT EXISTS (
          SELECT 1
          FROM inbox_item active
          WHERE active.workspace_id = i.workspace_id
            AND active.recipient_type = i.recipient_type
            AND active.recipient_id = i.recipient_id
            AND active.issue_id = i.issue_id
            AND active.archived = false
      ))
), newest_groups AS (
    SELECT DISTINCT ON (group_id)
           group_id,
           id AS newest_id,
           created_at AS newest_created_at
    FROM eligible_archived
    ORDER BY group_id, created_at DESC, id DESC
), limited_groups AS (
    SELECT group_id, newest_id
    FROM newest_groups
    ORDER BY newest_created_at DESC, newest_id DESC
    LIMIT 200
), comment_anchors AS (
    SELECT DISTINCT ON (archived.group_id)
           archived.group_id,
           archived.id
    FROM eligible_archived archived
    JOIN limited_groups selected USING (group_id)
    WHERE NULLIF(archived.details->>'comment_id', '') IS NOT NULL
    ORDER BY archived.group_id, archived.created_at DESC, archived.id DESC
), selected_ids AS (
    SELECT newest_id AS id FROM limited_groups
    UNION
    SELECT id FROM comment_anchors
)
SELECT i.*,
       iss.status AS issue_status,
       iss.priority AS issue_priority
FROM inbox_item i
JOIN selected_ids selected ON selected.id = i.id
LEFT JOIN issue iss ON iss.id = i.issue_id
ORDER BY i.created_at DESC, i.id DESC;

-- name: GetInboxItem :one
SELECT * FROM inbox_item
WHERE id = $1;

-- name: GetInboxItemInWorkspace :one
SELECT * FROM inbox_item
WHERE id = $1 AND workspace_id = $2;

-- name: CreateInboxItem :one
-- Research work is delivered in the project tree. Existing inbox rows remain
-- available, but issue activity in Research does not create personal items.
INSERT INTO inbox_item (
    workspace_id, recipient_type, recipient_id,
    type, severity, issue_id, title, body,
    actor_type, actor_id, details, id
)
SELECT sqlc.arg('workspace_id')::uuid, sqlc.arg('recipient_type')::text, sqlc.arg('recipient_id')::uuid,
    sqlc.arg('type')::text, sqlc.arg('severity')::text, sqlc.narg('issue_id')::uuid,
    sqlc.arg('title')::text, sqlc.narg('body')::text, sqlc.narg('actor_type')::text,
    sqlc.narg('actor_id')::uuid, sqlc.arg('details')::jsonb, COALESCE(sqlc.narg('id')::uuid, gen_random_uuid())
WHERE sqlc.arg('recipient_type')::text <> 'member' OR NOT EXISTS (
    SELECT 1 FROM issue i
    JOIN project p ON p.id = i.project_id AND p.workspace_id = i.workspace_id
    WHERE i.workspace_id = sqlc.arg('workspace_id') AND i.id = sqlc.narg('issue_id') AND p.mode = 'research'
)
RETURNING *;

-- name: CreateResearchDirectMentionInboxItem :one
-- Only the comment listener can opt a directly mentioned bridge member in.
-- The Manager listener runs first. Preserve its delivery (even if archived)
-- and use a stable primary key for concurrent replays of this mention.
INSERT INTO inbox_item (id, workspace_id, recipient_type, recipient_id, type, severity,
                        issue_id, title, actor_type, actor_id, details)
SELECT md5(concat_ws(':', 'research-mention', i.workspace_id, m.user_id, c.id))::uuid,
       i.workspace_id, 'member', m.user_id, 'mentioned', 'info',
       i.id, i.title, c.author_type, c.author_id, jsonb_build_object('comment_id', c.id)
FROM issue i
JOIN project p ON p.workspace_id = i.workspace_id AND p.id = i.project_id AND p.mode = 'research'
JOIN member m ON m.workspace_id = i.workspace_id AND m.user_id = @recipient_id
JOIN comment c ON c.workspace_id = i.workspace_id AND c.issue_id = i.id AND c.id = @comment_id
WHERE i.workspace_id = @workspace_id AND i.id = @issue_id
  AND c.type <> 'system' AND c.author_type <> 'system'
  AND NOT EXISTS (
      SELECT 1 FROM inbox_item existing
      WHERE existing.workspace_id = i.workspace_id AND existing.recipient_type = 'member'
        AND existing.recipient_id = m.user_id AND existing.details->>'comment_id' = c.id::text
  )
ON CONFLICT (id) DO NOTHING
RETURNING *;

-- name: MarkInboxRead :one
UPDATE inbox_item SET read = true
WHERE id = $1
RETURNING *;

-- name: MarkInboxUnread :one
-- Exact inverse of MarkInboxRead, and item-level for the same reason it is:
-- the inbox renders one row per issue carrying that group's NEWEST item, and
-- the group's read state is that item's read state. Flipping the whole group
-- unread would resurrect older siblings the user already dealt with and
-- inflate CountUnreadInbox (which counts raw rows), while changing nothing the
-- UI shows.
UPDATE inbox_item SET read = false
WHERE id = $1
RETURNING *;

-- name: ArchiveInboxItem :one
UPDATE inbox_item SET archived = true
WHERE id = $1
RETURNING *;

-- name: ArchiveInboxByIssue :execrows
UPDATE inbox_item SET archived = true
WHERE workspace_id = $1 AND recipient_type = $2 AND recipient_id = $3 AND issue_id = $4 AND archived = false;

-- name: UnarchiveInboxItem :one
-- Deliberately does not touch `read`: unarchiving restores an item to the main
-- inbox in the exact read/unread state it was archived in, so restoring an
-- unread item legitimately raises the unread badge again (MUL-3736).
UPDATE inbox_item SET archived = false
WHERE id = $1
RETURNING *;

-- name: UnarchiveInboxByIssue :execrows
-- Issue-level restore, mirroring ArchiveInboxByIssue: archiving one item
-- archives every sibling for the same issue, so unarchiving must bring the
-- whole group back. Leaves `read` untouched for the same reason as above.
UPDATE inbox_item SET archived = false
WHERE workspace_id = $1 AND recipient_type = $2 AND recipient_id = $3 AND issue_id = $4 AND archived = true;

-- name: ArchiveInboxByIssueAndType :many
UPDATE inbox_item SET archived = true
WHERE workspace_id = $1 AND issue_id = $2 AND type = $3 AND archived = false
RETURNING recipient_type, recipient_id;

-- name: CountUnreadInbox :one
SELECT count(*) FROM inbox_item
WHERE workspace_id = $1 AND recipient_type = $2 AND recipient_id = $3 AND read = false AND archived = false;

-- name: CountUnreadInboxByWorkspace :many
-- Per-workspace unread inbox counts for a recipient member, matching the
-- inbox UI's deduplicated view: notifications are grouped per issue
-- (Linear-style, one row per issue) and an issue counts as unread only when
-- its NEWEST non-archived item is unread. Opening an issue marks just that
-- newest item read, so counting raw unread rows would keep older siblings
-- alive and light the switcher dot for a workspace whose inbox the user sees
-- as empty (MUL-3695). Items without an issue group on their own id. The
-- member join keeps counts scoped to workspaces the user still belongs to,
-- so a stale item left behind in a workspace the user has since left cannot
-- light the dot.
SELECT newest.workspace_id, count(*) AS count
FROM (
    SELECT DISTINCT ON (i.workspace_id, COALESCE(i.issue_id, i.id))
        i.workspace_id, i.read
    FROM inbox_item i
    JOIN member m ON m.workspace_id = i.workspace_id AND m.user_id = i.recipient_id
    WHERE i.recipient_type = 'member'
      AND i.recipient_id = $1
      AND i.archived = false
    ORDER BY i.workspace_id, COALESCE(i.issue_id, i.id), i.created_at DESC
) newest
WHERE newest.read = false
GROUP BY newest.workspace_id;

-- name: MarkAllInboxRead :execrows
UPDATE inbox_item SET read = true
WHERE workspace_id = $1 AND recipient_type = 'member' AND recipient_id = $2 AND archived = false AND read = false;

-- name: ArchiveAllInbox :execrows
UPDATE inbox_item SET archived = true
WHERE workspace_id = $1 AND recipient_type = 'member' AND recipient_id = $2 AND archived = false;

-- name: ArchiveAllReadInbox :execrows
-- "Read" is the state of the one issue row the inbox renders: the newest
-- active notification in that issue group. Archive every row in groups whose
-- newest row is read, and leave an unread group wholly untouched. Updating raw
-- read rows instead makes an older unread sibling reappear after the newest
-- row is archived (and can archive an older read sibling under an unread row).
WITH newest_groups AS (
    SELECT DISTINCT ON (COALESCE(i.issue_id, i.id))
           COALESCE(i.issue_id, i.id) AS group_id,
           i.read
    FROM inbox_item i
    WHERE i.workspace_id = $1
      AND i.recipient_type = 'member'
      AND i.recipient_id = $2
      AND i.archived = false
    ORDER BY COALESCE(i.issue_id, i.id), i.created_at DESC, i.id DESC
), read_groups AS (
    SELECT group_id
    FROM newest_groups
    WHERE read = true
)
UPDATE inbox_item i SET archived = true
FROM read_groups selected
WHERE i.workspace_id = $1
  AND i.recipient_type = 'member'
  AND i.recipient_id = $2
  AND i.archived = false
  AND COALESCE(i.issue_id, i.id) = selected.group_id;

-- name: ArchiveCompletedInbox :execrows
UPDATE inbox_item i SET archived = true
WHERE i.workspace_id = $1 AND i.recipient_type = 'member' AND i.recipient_id = $2 AND i.archived = false
  AND i.issue_id IN (
    SELECT id FROM issue
    WHERE workspace_id = $1
      AND issue_effective_status(workspace_id, status) IN ('done', 'cancelled')
  );

-- name: CreateResearchManagerInboxItem :one
-- The ordinary subscriber path stays silent for every Research issue. Only
-- persisted messages from a run on the current manager's own issue qualify.
WITH source AS (
    SELECT c.source_task_id AS task_id, c.issue_id, c.content,
           c.parent_id, jsonb_build_object('comment_id', c.id) AS anchor
    FROM comment c
    WHERE c.workspace_id = @workspace_id AND c.id = sqlc.narg('comment_id')::uuid
      AND c.author_type = 'agent' AND c.author_id = @agent_id AND c.type <> 'system'
    UNION ALL
    SELECT sqlc.narg('task_id')::uuid, p.manager_issue_id, n.content,
           NULL::uuid, jsonb_build_object('message_id', n.id)
    FROM node_messages n
    JOIN project p ON p.workspace_id = n.workspace_id AND p.id = n.project_id
    WHERE n.workspace_id = @workspace_id AND n.project_id = sqlc.narg('project_id')::uuid
      AND n.id = sqlc.narg('message_id')::uuid AND n.role = 'agent'
      AND n.node_id IS NULL AND n.source_node_id IS NULL
)
INSERT INTO inbox_item (id, workspace_id, recipient_type, recipient_id, type, severity,
                        issue_id, title, body, actor_type, actor_id, details)
SELECT @id::uuid, p.workspace_id, 'member', recipient.user_id, 'new_comment', 'info',
       i.id, i.title, s.content, 'agent', p.manager_agent_id,
       s.anchor || jsonb_build_object('manager_project_id', p.id)
FROM source s
JOIN issue i ON i.workspace_id = @workspace_id AND i.id = s.issue_id
JOIN project p ON p.workspace_id = i.workspace_id AND p.id = i.project_id
    AND p.mode = 'research' AND p.manager_issue_id = i.id AND p.manager_agent_id = @agent_id
JOIN agent a ON a.workspace_id = p.workspace_id AND a.id = p.manager_agent_id AND a.archived_at IS NULL
JOIN agent_task_queue t ON t.id = s.task_id AND t.issue_id = i.id AND t.agent_id = a.id
    AND t.chat_session_id IS NULL AND COALESCE(t.context->>'proposition_node_run', 'false') = 'false'
LEFT JOIN comment parent ON parent.workspace_id = i.workspace_id AND parent.issue_id = i.id
    AND parent.id = s.parent_id AND parent.author_type = 'member'
-- Resolve the intended user before checking membership. Never reroute a
-- former member's reply to the assigner or to other issue subscribers.
JOIN member recipient ON recipient.workspace_id = p.workspace_id AND recipient.user_id = COALESCE(
    parent.author_id,
    (SELECT input.actor_id FROM task_intervention input
     WHERE input.workspace_id = p.workspace_id AND input.task_id = t.id
       AND input.actor_type = 'member' AND input.proposition_message_id IS NOT NULL
       AND input.status = 'delivered'
     ORDER BY input.created_at DESC, input.id DESC LIMIT 1),
    CASE WHEN t.context->>'proposition_main_question' = 'true' THEN t.originator_user_id END,
    p.manager_assigned_by)
WHERE NOT EXISTS (SELECT 1 FROM proposition_node_runs b WHERE b.task_id = t.id)
ON CONFLICT (id) DO NOTHING
RETURNING *;
