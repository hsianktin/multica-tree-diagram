CREATE INDEX CONCURRENTLY IF NOT EXISTS decision_notice_recipient_idx ON decision_notice (workspace_id, recipient_issue_id, created_at DESC);
