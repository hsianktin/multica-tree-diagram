CREATE TABLE proposition_node_reference (
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    source_node_id uuid NOT NULL,
    target_node_id uuid NOT NULL,
    CHECK (source_node_id <> target_node_id)
);
