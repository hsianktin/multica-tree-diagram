-- A non-null pointer is a pending delivery, not a scientific verdict.
-- Existing runs stay silent. Tree deletion already removes their bindings.
ALTER TABLE proposition_node_runs ADD COLUMN IF NOT EXISTS review_comment_id uuid;
