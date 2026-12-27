-- name: ListLegacyProjectFilePins :many
-- Project-wide pins predate conversation pins and are read-only. issue_id names
-- the conversation an attachment pin was copied to. Attachments no longer
-- readable from this project are left out.
SELECT p.label, p.path, p.attachment_id, coalesce(a.filename, '')::text AS filename,
       coalesce(a.size_bytes, 0)::bigint AS size, i.id AS issue_id
FROM project_file_pin p
LEFT JOIN attachment a ON a.workspace_id = p.workspace_id AND a.id = p.attachment_id
    AND a.source_context_id IS NULL AND a.chat_session_id IS NULL
LEFT JOIN issue i ON i.workspace_id = p.workspace_id AND i.project_id = p.project_id AND i.id = a.issue_id
WHERE p.workspace_id = $1 AND p.project_id = $2
    AND (p.attachment_id IS NULL OR i.id IS NOT NULL)
ORDER BY p.created_at DESC, p.label;

-- name: GetProjectFileAttachment :one
SELECT a.* FROM attachment a
JOIN issue i ON i.workspace_id = a.workspace_id AND i.id = a.issue_id
WHERE a.workspace_id = $1 AND i.project_id = $2 AND a.id = $3
    AND a.source_context_id IS NULL AND a.chat_session_id IS NULL;
