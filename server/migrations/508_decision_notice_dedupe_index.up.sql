CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS decision_notice_dedupe_idx ON decision_notice (workspace_id, dedupe_key);
