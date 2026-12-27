-- An attachment pin has a provenance: the issue holding the attachment. Copy it
-- there when it is still readable from the pin's project. Path pins record no
-- conversation, so they are not guessed. project_file_pin keeps every row and
-- stays readable at GET /api/projects/{id}/files/pins?legacy=true.
INSERT INTO conversation_file_pin (workspace_id, conversation_type, conversation_id, label, attachment_id, created_at)
SELECT p.workspace_id, 'issue', i.id, p.label, p.attachment_id, p.created_at
FROM project_file_pin p
JOIN attachment a ON a.workspace_id = p.workspace_id AND a.id = p.attachment_id
    AND a.source_context_id IS NULL AND a.chat_session_id IS NULL
JOIN issue i ON i.workspace_id = p.workspace_id AND i.project_id = p.project_id AND i.id = a.issue_id
ON CONFLICT (workspace_id, conversation_type, conversation_id, label) DO NOTHING;
