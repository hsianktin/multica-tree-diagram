-- name: ListProjectReports :many
SELECT kind, version, created_at, trigger_kind, root_status, title
FROM project_report WHERE workspace_id = $1 AND project_id = $2
ORDER BY created_at DESC, kind, version DESC;

-- name: GetProjectReport :one
SELECT * FROM project_report
WHERE workspace_id = $1 AND project_id = $2 AND kind = $3 AND version = $4;

-- name: GetProjectReportSchedule :one
SELECT hours, next_at FROM project_report_schedule
WHERE workspace_id = $1 AND project_id = $2;

-- name: ClearProjectReportSchedule :exec
DELETE FROM project_report_schedule WHERE workspace_id = $1 AND project_id = $2;

-- name: SetProjectReportSchedule :exec
INSERT INTO project_report_schedule (workspace_id, project_id, hours, next_at)
VALUES (sqlc.arg(workspace_id), sqlc.arg(project_id), sqlc.arg(cadence_hours)::int, now() + sqlc.arg(cadence_hours)::int * interval '1 hour')
ON CONFLICT (workspace_id, project_id) DO UPDATE
SET hours = excluded.hours, next_at = excluded.next_at
WHERE project_report_schedule.hours <> excluded.hours;

-- name: ListDueProjectReports :many
SELECT s.workspace_id, s.project_id
FROM project_report_schedule s JOIN project p ON p.id = s.project_id AND p.workspace_id = s.workspace_id
WHERE p.mode = 'research' AND s.next_at <= now()
ORDER BY s.next_at LIMIT 100;

-- name: AdvanceProjectReportSchedule :execrows
-- Advance to the next boundary, coalescing downtime into one current snapshot.
UPDATE project_report_schedule
SET next_at = next_at + (1 + floor(extract(epoch FROM now() - next_at) / (hours * 3600))) * hours * interval '1 hour'
WHERE workspace_id = $1 AND project_id = $2 AND next_at <= now();

-- name: SaveProjectReport :one
-- All writers hold the project lock. Freeze the tree, verdict evidence and
-- consensus in a single statement so later edits cannot rewrite a report.
INSERT INTO project_report (workspace_id, project_id, kind, version, trigger_kind, root_status, title, snapshot)
SELECT root.workspace_id, root.project_id, sqlc.arg(kind)::text,
    1 + COALESCE((SELECT max(r.version) FROM project_report r WHERE r.workspace_id = root.workspace_id
        AND r.project_id = root.project_id AND r.kind = sqlc.arg(kind)::text), 0),
    sqlc.arg(trigger_kind)::text, root.status, root.title,
    jsonb_build_object(
        'nodes', (SELECT jsonb_agg(jsonb_build_object(
            'id', n.id, 'title', n.title, 'summary', n.summary, 'status', n.status,
            'relation', n.relation_type, 'parent_id', n.parent_node_id, 'wait', n.wait_tag,
            'done', n.progress_done, 'total', n.progress_total, 'evidence', (
                SELECT CASE WHEN m.tag = 'conclusion_evidence' THEN m.content END FROM node_messages m
                WHERE m.workspace_id = n.workspace_id AND m.project_id = n.project_id AND m.node_id = n.id
                    AND m.tag IN ('conclusion_evidence', 'reopened')
                ORDER BY m.created_at DESC, m.id DESC LIMIT 1
            )) ORDER BY n.created_at, n.id)
            FROM proposition_nodes n WHERE n.workspace_id = root.workspace_id AND n.project_id = root.project_id),
        'consensus', COALESCE((SELECT jsonb_agg(jsonb_build_object(
            'id', c.id, 'title', c.title, 'summary', c.summary, 'status', c.status,
            'type', c.entity_type, 'source', c.source_node_id) ORDER BY c.created_at, c.id)
            FROM consensus_entities c WHERE c.workspace_id = root.workspace_id AND c.project_id = root.project_id), '[]'::jsonb)
    )
FROM research_report_roots root
WHERE root.workspace_id = sqlc.arg(workspace_id) AND root.project_id = sqlc.arg(project_id)
    AND (sqlc.arg(kind)::text = 'status' OR root.status IN ('proved','refuted','mixed'))
RETURNING version;

-- name: GetReportRootStatus :one
SELECT status::text FROM research_report_roots WHERE workspace_id = $1 AND project_id = $2;
