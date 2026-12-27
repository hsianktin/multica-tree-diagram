CREATE TABLE project_file_pin (
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    label text NOT NULL,
    path text NOT NULL DEFAULT '',
    attachment_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((path = '') = (attachment_id IS NOT NULL))
);
