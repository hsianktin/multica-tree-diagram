-- A default root can be named by the first explicit root creation. Keep its
-- identity so that issues and conversations never have to change nodes.
ALTER TABLE proposition_nodes ADD COLUMN is_default_root boolean NOT NULL DEFAULT false;

-- Release stale links left by moves or deletes before this migration.
UPDATE proposition_nodes n SET issue_id = NULL, updated_at = clock_timestamp()
WHERE n.issue_id IS NOT NULL AND NOT EXISTS (
    SELECT 1 FROM issue i WHERE i.id = n.issue_id AND i.workspace_id = n.workspace_id
      AND i.project_id = n.project_id
);

INSERT INTO proposition_nodes (workspace_id, project_id, relation_type, title, is_default_root)
SELECT workspace_id, id, 'ROOT', title, true FROM project WHERE mode = 'research'
ON CONFLICT (workspace_id, project_id) WHERE parent_node_id IS NULL DO NOTHING;

-- Each issue has exactly one home. Resolve against current membership so a
-- reparent, an explicit branch link or a project move takes effect atomically.
-- Restrict each hop to this project, including legacy cross-project parents.
CREATE FUNCTION research_nearest_node(uuid, uuid, uuid, uuid)
RETURNS uuid LANGUAGE sql STABLE AS $$
    WITH RECURSIVE chain AS (
        SELECT $3 AS id, $4 AS parent_issue_id, ARRAY[$3] AS path
        UNION ALL
        SELECT parent.id, parent.parent_issue_id, chain.path || parent.id
        FROM chain JOIN issue parent ON parent.id = chain.parent_issue_id
        WHERE parent.workspace_id = $1 AND parent.project_id = $2
          AND NOT parent.id = ANY(chain.path)
    )
    SELECT n.id FROM chain
    JOIN proposition_nodes n ON n.issue_id = chain.id
        AND n.workspace_id = $1 AND n.project_id = $2
    ORDER BY cardinality(chain.path) LIMIT 1
$$;

CREATE VIEW research_issue_binding AS
SELECT i.workspace_id, i.project_id, i.id AS issue_id,
       COALESCE(link.id, root.id) AS node_id,
       CASE WHEN p.manager_issue_id = i.id THEN 'manager'
            WHEN link.issue_id = i.id THEN 'direct'
            WHEN link.id IS NOT NULL THEN 'inherited'
            ELSE 'root' END AS binding
FROM issue i
JOIN project p ON p.id = i.project_id AND p.workspace_id = i.workspace_id AND p.mode = 'research'
JOIN proposition_nodes root ON root.workspace_id = i.workspace_id AND root.project_id = i.project_id
    AND root.parent_node_id IS NULL
LEFT JOIN proposition_nodes link ON link.workspace_id = i.workspace_id AND link.project_id = i.project_id
    AND p.manager_issue_id IS DISTINCT FROM i.id
    AND link.id = research_nearest_node(i.workspace_id, i.project_id, i.id, i.parent_issue_id);
