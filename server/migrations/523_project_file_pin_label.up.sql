CREATE UNIQUE INDEX CONCURRENTLY project_file_pin_label ON project_file_pin (workspace_id, project_id, label);
