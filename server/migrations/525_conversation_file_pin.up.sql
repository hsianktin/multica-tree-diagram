-- Preview pins owned by one issue or chat conversation. project_id records the
-- project a path was validated against, so a pin never resolves in another
-- project after its conversation moves. Attachment pins have no project.
CREATE TABLE conversation_file_pin (
    workspace_id uuid NOT NULL,
    conversation_type text NOT NULL CHECK (conversation_type IN ('issue', 'chat')),
    conversation_id uuid NOT NULL,
    label text NOT NULL,
    path text NOT NULL DEFAULT '',
    project_id uuid,
    attachment_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((path = '') = (attachment_id IS NOT NULL)),
    CHECK ((path = '') = (project_id IS NULL))
);
