-- name: CreateDecisionNotice :one
-- No row means another delivery already owns this dedupe key.
INSERT INTO decision_notice (id, workspace_id, issue_id, recipient_issue_id, recipient_agent_id, recipient_role, kind, dedupe_key, comment_id, thread_root_id, task_id)
VALUES (@id, @workspace_id, @issue_id, @recipient_issue_id, sqlc.narg('recipient_agent_id'), @recipient_role, @kind, @dedupe_key, sqlc.narg('comment_id'), sqlc.narg('thread_root_id'), sqlc.narg('task_id'))
ON CONFLICT (workspace_id, dedupe_key) DO NOTHING
RETURNING *;

-- name: GetDecisionNotice :one
SELECT * FROM decision_notice WHERE id = $1 AND workspace_id = $2;

-- name: GetDecisionNoticeByKey :one
SELECT * FROM decision_notice WHERE workspace_id = $1 AND dedupe_key = $2;

-- name: LockDecisionNotice :one
SELECT * FROM decision_notice WHERE id = $1 AND workspace_id = $2 FOR UPDATE;

-- name: GetDecisionNoticeThreadRoot :one
-- The canonical thread for one subject issue on one recipient issue. A deleted
-- root comment releases the thread, and the next notice starts a new one.
SELECT c.id FROM decision_notice n
JOIN comment c ON c.id = n.comment_id AND c.issue_id = n.recipient_issue_id AND c.parent_id IS NULL
WHERE n.workspace_id = @workspace_id AND n.issue_id = @issue_id AND n.recipient_issue_id = @recipient_issue_id
ORDER BY n.created_at, n.id
LIMIT 1;

-- name: ListDecisionNotices :many
-- Notices about an issue and notices delivered to it, newest first. The ack is
-- the newest run whose claim receipt contains the notice.
SELECT sqlc.embed(n),
       ack.id AS ack_task_id, COALESCE(ack.status, '')::text AS ack_task_status, ack.dispatched_at AS acked_at,
       pending.id AS pending_task_id, COALESCE(pending.status, '')::text AS pending_task_status,
       COALESCE(successor.status, '')::text AS reactivation_status
FROM decision_notice n
LEFT JOIN LATERAL (
    SELECT t.id, t.status, t.dispatched_at FROM agent_task_queue t
    WHERE (t.issue_id = n.recipient_issue_id AND n.comment_id = ANY(t.delivered_comment_ids))
       OR (t.id = n.task_id AND t.started_at IS NOT NULL)
    ORDER BY t.created_at DESC LIMIT 1
) ack ON true
LEFT JOIN LATERAL (
    SELECT t.id, t.status FROM agent_task_queue t
    WHERE t.issue_id = n.recipient_issue_id AND t.agent_id = n.recipient_agent_id
      AND t.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory')
      AND (t.trigger_comment_id = n.comment_id OR n.comment_id = ANY(t.coalesced_comment_ids) OR t.id = n.task_id)
    ORDER BY t.created_at DESC LIMIT 1
) pending ON true
LEFT JOIN agent_task_queue successor ON successor.id = n.reactivation_task_id
WHERE n.workspace_id = @workspace_id
  AND (sqlc.narg('notice_id')::uuid IS NULL OR n.id = sqlc.narg('notice_id')::uuid)
  AND (sqlc.narg('issue_id')::uuid IS NULL OR n.issue_id = sqlc.narg('issue_id')::uuid OR n.recipient_issue_id = sqlc.narg('issue_id')::uuid)
ORDER BY n.created_at DESC, n.id DESC
LIMIT @limit_count;

-- name: DecideDecisionNotice :one
-- The first decision wins. The caller holds the row lock and compares replays.
UPDATE decision_notice
SET decision = @decision, rationale = @rationale, next_action = @next_action,
    next_owner_type = sqlc.narg('next_owner_type'), next_owner_id = sqlc.narg('next_owner_id'),
    recover_by = sqlc.narg('recover_by'), human_reason = sqlc.narg('human_reason'),
    decided_by_type = @decided_by_type, decided_by_id = @decided_by_id, decided_at = clock_timestamp()
WHERE id = @id AND workspace_id = @workspace_id AND decided_at IS NULL
RETURNING *;

-- name: FindDecisionSuccessorRun :one
-- Evidence that the decision restarted work: a run of the named agent on the
-- subject issue that was created after the decision or was handed the comment
-- that carries it. A run that was merely active already proves nothing, except
-- after a reassignment, where a run not yet claimed will read the new handoff.
SELECT id, status, created_at FROM agent_task_queue
WHERE issue_id = @issue_id AND agent_id = @agent_id
  AND (created_at >= @decided_at::timestamptz
    OR trigger_comment_id = sqlc.narg('action_comment_id')::uuid
    OR sqlc.narg('action_comment_id')::uuid = ANY(coalesced_comment_ids)
    OR (@reassigned::boolean AND status = 'queued'))
ORDER BY (status IN ('queued', 'dispatched', 'running', 'waiting_local_directory')) DESC, created_at DESC
LIMIT 1;

-- name: RecordDecisionReactivation :one
UPDATE decision_notice SET reactivation_task_id = @task_id, reactivated_at = clock_timestamp()
WHERE id = @id AND workspace_id = @workspace_id AND decided_at IS NOT NULL
RETURNING *;

-- name: FindDecisionActionComment :one
-- The comment that carried a decision to its owner. The marker makes a retried
-- decision reuse it instead of posting the instruction twice.
SELECT id FROM comment
WHERE workspace_id = @workspace_id AND issue_id = @issue_id
  AND right(content, length(@marker::text)) = @marker::text
ORDER BY created_at LIMIT 1;

-- name: ListNoticeRuns :many
-- Recent runs without their large payload columns.
SELECT t.id, t.agent_id, COALESCE(a.name, '')::text AS agent_name, t.status, t.created_at, t.completed_at,
       COALESCE(t.failure_reason, '')::text AS failure_reason
FROM agent_task_queue t LEFT JOIN agent a ON a.id = t.agent_id
WHERE t.issue_id = $1
ORDER BY t.created_at DESC, t.id DESC LIMIT 20;

-- name: GetNoticeEvidenceComment :one
-- The newest reply written by a person or an agent.
SELECT c.id, COALESCE(c.parent_id, c.id)::uuid AS thread_id, c.author_type, c.author_id, c.created_at,
       left(c.content, 600)::text AS excerpt
FROM comment c
WHERE c.workspace_id = @workspace_id AND c.issue_id = @issue_id AND c.author_type IN ('member', 'agent')
ORDER BY (c.author_type = 'agent') DESC, c.created_at DESC, c.id DESC LIMIT 1;

-- name: GetEscalationContact :one
-- A member id, or a member name when it is unique in the workspace.
SELECT u.id, u.name FROM member m JOIN "user" u ON u.id = m.user_id
WHERE m.workspace_id = @workspace_id AND (u.id::text = @contact::text OR lower(u.name) = lower(@contact::text))
ORDER BY (u.id::text = @contact::text) DESC, m.created_at LIMIT 1;

-- name: ListUnreadNoticesOfRun :many
-- Undecided notices planned for a run whose claim receipt does not hold them.
SELECT n.* FROM decision_notice n JOIN agent_task_queue t
  ON t.issue_id = n.recipient_issue_id AND t.agent_id = n.recipient_agent_id
WHERE t.id = @task_id AND n.decided_at IS NULL
  AND (n.comment_id = t.trigger_comment_id OR n.comment_id = ANY(t.coalesced_comment_ids))
  AND NOT (n.comment_id = ANY(t.delivered_comment_ids))
ORDER BY n.created_at, n.id;
