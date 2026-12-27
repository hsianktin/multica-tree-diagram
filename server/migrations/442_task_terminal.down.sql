DELETE FROM task_intervention WHERE kind IN ('attach', 'detach');
ALTER TABLE task_intervention DROP CONSTRAINT task_intervention_kind_check;
ALTER TABLE task_intervention ADD CONSTRAINT task_intervention_kind_check
    CHECK (kind IN ('input', 'interrupt'));
ALTER TABLE agent_task_queue DROP COLUMN IF EXISTS terminal;
