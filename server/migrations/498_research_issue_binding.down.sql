DROP VIEW research_issue_binding;
DROP FUNCTION research_nearest_node(uuid, uuid, uuid, uuid);
-- Retain roots and any work authored against them.
ALTER TABLE proposition_nodes DROP COLUMN is_default_root;
