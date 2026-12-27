CREATE INDEX CONCURRENTLY IF NOT EXISTS proposition_pending_review_idx ON proposition_node_runs (review_comment_id) WHERE review_comment_id IS NOT NULL;
