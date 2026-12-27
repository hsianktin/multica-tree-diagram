CREATE INDEX CONCURRENTLY activity_log_workspace_status_time
    ON activity_log (workspace_id, created_at DESC) WHERE action = 'status_changed';
