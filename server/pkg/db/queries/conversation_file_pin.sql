-- name: ListConversationFilePins :many
-- Recheck ownership on every read. An attachment that left the conversation, or
-- a path from a project the conversation has since left, is not returned.
SELECT p.label, p.path, p.attachment_id, coalesce(a.filename, '')::text AS filename,
       coalesce(a.size_bytes, 0)::bigint AS size
FROM conversation_file_pin p
LEFT JOIN attachment a ON a.workspace_id = p.workspace_id AND a.id = p.attachment_id
    AND a.source_context_id IS NULL
    AND ((p.conversation_type = 'issue' AND a.issue_id = p.conversation_id AND a.chat_session_id IS NULL)
      OR (p.conversation_type = 'chat' AND a.chat_session_id = p.conversation_id AND a.issue_id IS NULL AND a.comment_id IS NULL))
WHERE p.workspace_id = sqlc.arg(workspace_id) AND p.conversation_type = sqlc.arg(conversation_type)
    AND p.conversation_id = sqlc.arg(conversation_id)
    AND (a.id IS NOT NULL OR p.project_id = sqlc.narg(project_id)::uuid)
ORDER BY p.created_at DESC, p.label;

-- name: GetConversationAttachment :one
SELECT a.* FROM attachment a
WHERE a.workspace_id = sqlc.arg(workspace_id) AND a.id = sqlc.arg(id) AND a.source_context_id IS NULL
    AND ((sqlc.arg(conversation_type)::text = 'issue' AND a.issue_id = sqlc.arg(conversation_id)::uuid AND a.chat_session_id IS NULL)
      OR (sqlc.arg(conversation_type)::text = 'chat' AND a.chat_session_id = sqlc.arg(conversation_id)::uuid AND a.issue_id IS NULL AND a.comment_id IS NULL));

-- name: LockProjectForFilePin :one
SELECT id FROM project WHERE workspace_id = $1 AND id = $2 FOR KEY SHARE;

-- name: LockIssueForFilePin :one
-- Pins have no foreign key, so this lock is what orders a pin write against
-- LockIssueForDelete. The caller compares project_id with the one it validated.
SELECT project_id FROM issue WHERE workspace_id = $1 AND id = $2 FOR KEY SHARE;

-- name: LockChatSessionForFilePin :one
-- The chat counterpart, ordered against LockChatSessionForDelete.
SELECT project_id FROM chat_session WHERE workspace_id = $1 AND id = $2 FOR KEY SHARE;

-- name: UpsertConversationFilePin :exec
INSERT INTO conversation_file_pin (workspace_id, conversation_type, conversation_id, label, path, project_id, attachment_id)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (workspace_id, conversation_type, conversation_id, label)
DO UPDATE SET path = excluded.path, project_id = excluded.project_id, attachment_id = excluded.attachment_id;

-- name: DeleteConversationFilePin :exec
DELETE FROM conversation_file_pin
WHERE workspace_id = $1 AND conversation_type = $2 AND conversation_id = $3 AND label = $4;

-- name: DeleteConversationFilePinsByChatSession :exec
-- Callers hold LockChatSessionForDelete.
DELETE FROM conversation_file_pin
WHERE workspace_id = $1 AND conversation_type = 'chat' AND conversation_id = $2;

-- name: DeleteConversationFilePinsBySystemRuntimeAgents :exec
-- These sessions cascade away with their agent. Callers hold
-- LockChatSessionsBySystemRuntimeAgents and run this before deleting the agents.
DELETE FROM conversation_file_pin p
USING chat_session cs JOIN agent a ON a.id = cs.agent_id
WHERE p.workspace_id = cs.workspace_id AND p.conversation_type = 'chat' AND p.conversation_id = cs.id
    AND a.runtime_id = $1 AND a.kind = 'system';
