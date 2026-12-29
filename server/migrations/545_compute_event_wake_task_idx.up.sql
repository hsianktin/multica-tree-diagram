CREATE INDEX CONCURRENTLY compute_event_wake_task_idx ON compute_event (wake_task_id) WHERE wake_task_id IS NOT NULL;
