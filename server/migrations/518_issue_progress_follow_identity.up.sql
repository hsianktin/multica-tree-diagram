CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS issue_progress_follow_identity ON issue_progress_follow (workspace_id, project_id, recipient_issue_id, source_issue_id);
