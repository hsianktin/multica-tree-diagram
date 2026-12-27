CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS project_report_version_idx ON project_report (workspace_id, project_id, kind, version);
