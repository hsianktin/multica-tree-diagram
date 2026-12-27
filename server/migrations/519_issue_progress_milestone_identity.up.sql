CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS issue_progress_milestone_identity ON issue_progress_milestone (workspace_id, project_id, source_issue_id, comment_id);
