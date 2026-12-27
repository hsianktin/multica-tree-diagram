CREATE TABLE IF NOT EXISTS research_issue_review (
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    node_id uuid NOT NULL,
    worker_issue_id uuid NOT NULL,
    reviewer_issue_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    invoker_id uuid NOT NULL,
    comment_id uuid NOT NULL
);
