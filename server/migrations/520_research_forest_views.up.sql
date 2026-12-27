-- Keep the original root as the fallback for unlinked issues and the shared
-- Manager. Explicit issue links still take precedence, anywhere in the forest.
CREATE OR REPLACE VIEW research_issue_binding AS
SELECT i.workspace_id, i.project_id, i.id AS issue_id,
       COALESCE(link.id, root.id) AS node_id,
       CASE WHEN p.manager_issue_id = i.id THEN 'manager'
            WHEN link.issue_id = i.id THEN 'direct'
            WHEN link.id IS NOT NULL THEN 'inherited'
            ELSE 'root' END AS binding
FROM issue i
JOIN project p ON p.id = i.project_id AND p.workspace_id = i.workspace_id AND p.mode = 'research'
JOIN LATERAL (
    SELECT n.id FROM proposition_nodes n
    WHERE n.workspace_id = i.workspace_id AND n.project_id = i.project_id AND n.parent_node_id IS NULL
    ORDER BY n.created_at, n.id LIMIT 1
) root ON true
LEFT JOIN proposition_nodes link ON link.workspace_id = i.workspace_id AND link.project_id = i.project_id
    AND p.manager_issue_id IS DISTINCT FROM i.id
    AND link.id = research_nearest_node(i.workspace_id, i.project_id, i.id, i.parent_issue_id);

CREATE VIEW research_report_roots AS
SELECT n.workspace_id, n.project_id,
       CASE WHEN count(*) = 1 THEN min(n.title) ELSE p.title END AS title,
       CASE WHEN count(*) = 1 THEN min(n.status)
            WHEN bool_or(n.status = 'running') THEN 'running'
            WHEN bool_or(n.status = 'pending') THEN 'pending'
            WHEN bool_or(n.status NOT IN ('proved', 'refuted')) THEN 'stale'
            WHEN min(n.status) = max(n.status) THEN min(n.status)
            ELSE 'mixed' END AS status
FROM proposition_nodes n
JOIN project p ON p.workspace_id = n.workspace_id AND p.id = n.project_id
WHERE n.parent_node_id IS NULL
GROUP BY n.workspace_id, n.project_id, p.title;
