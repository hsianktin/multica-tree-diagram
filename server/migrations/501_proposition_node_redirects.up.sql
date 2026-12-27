-- A node retired by a Tree merge or demotion keeps its identity here. Old
-- links resolve by following target_id (chains are followed at read time);
-- snapshot is the full retired row, so title, summary, verdict, issue link
-- and position survive the removal from the live tree.
CREATE TABLE IF NOT EXISTS proposition_node_redirects (
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    node_id uuid NOT NULL,
    target_id uuid NOT NULL,
    action text NOT NULL CHECK (action IN ('merge', 'demote')),
    issue_id uuid,
    snapshot jsonb NOT NULL,
    actor_type text NOT NULL,
    actor_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (node_id <> target_id)
);
