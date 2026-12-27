-- Keep existing node tasks in the node pending slot on upgrade. New tasks
-- stamp the same flag in the transaction that creates their node binding.
UPDATE agent_task_queue AS task
SET context = COALESCE(task.context, '{}'::jsonb) || '{"proposition_node_run":true}'::jsonb
FROM proposition_node_runs AS binding
WHERE binding.task_id = task.id
  AND task.context->>'proposition_node_run' IS DISTINCT FROM 'true';
