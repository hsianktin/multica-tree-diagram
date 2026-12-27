DROP VIEW research_report_roots;

CREATE OR REPLACE VIEW research_issue_binding AS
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
