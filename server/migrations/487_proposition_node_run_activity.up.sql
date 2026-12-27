-- A node run's own latest heartbeat (progress or transcript), so the Active
-- Front keeps each heartbeat with the run that sent it. NULL until the run
-- reports one; its creation, claim and start come from agent_task_queue.
ALTER TABLE proposition_node_runs ADD COLUMN IF NOT EXISTS last_active_at timestamptz;
