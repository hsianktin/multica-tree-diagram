-- manager_assigned_by is the member accountable for automatic manager runs.
-- manager_chat_session_id is the canonical session that milestone wakes and
-- "Talk to manager" share; it is soft (no FK) and re-created when stale.
ALTER TABLE project ADD COLUMN manager_agent_id uuid;
ALTER TABLE project ADD COLUMN manager_assigned_by uuid;
ALTER TABLE project ADD COLUMN manager_chat_session_id uuid;

CREATE TABLE project_manager_memory_revision (
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    revision bigint NOT NULL CHECK (revision > 0),
    body text NOT NULL CHECK (octet_length(body) <= 65536),
    editor_type text NOT NULL CHECK (editor_type IN ('member', 'agent')),
    editor_id uuid NOT NULL,
    note text NOT NULL DEFAULT '' CHECK (char_length(note) <= 500),
    created_at timestamptz NOT NULL DEFAULT now()
);
