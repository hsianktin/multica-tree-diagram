CREATE INDEX CONCURRENTLY IF NOT EXISTS decision_notice_issue_idx ON decision_notice (workspace_id, issue_id, created_at DESC);
