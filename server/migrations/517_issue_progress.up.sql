CREATE TABLE IF NOT EXISTS issue_progress_follow (
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    recipient_issue_id uuid NOT NULL,
    source_issue_id uuid NOT NULL,
    followed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK (recipient_issue_id <> source_issue_id)
);

CREATE TABLE IF NOT EXISTS issue_progress_milestone (
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    source_issue_id uuid NOT NULL,
    comment_id uuid NOT NULL,
    published_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
