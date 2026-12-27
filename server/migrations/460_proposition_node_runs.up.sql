-- Links an agent task (a node run) to the proposition node it is working on, so
-- gate evaluation can cancel the runs of pruned nodes. A task belongs to at most
-- one node; the link outlives the task's terminal state for post-mortem review.
CREATE TABLE IF NOT EXISTS proposition_node_runs (
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    node_id uuid NOT NULL,
    task_id uuid NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
