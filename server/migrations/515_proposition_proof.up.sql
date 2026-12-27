CREATE TABLE proposition_proof (
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    node_id uuid NOT NULL,
    revision integer NOT NULL DEFAULT 1,
    review jsonb NOT NULL
);
