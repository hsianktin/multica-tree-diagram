ALTER TABLE event_subscription ADD COLUMN priority integer;
ALTER TABLE event_subscription ADD COLUMN priority_bypasses integer NOT NULL DEFAULT 0;
ALTER TABLE agent_task_queue ADD COLUMN priority_bypasses integer NOT NULL DEFAULT 0;
