-- DEMO1-383 phase 2: terminal mode. A run whose agent CLI runs in a
-- daemon-owned tmux session records where it can be attached
-- ({"socket","session","host"}), reported by the daemon when the session
-- starts. NULL for headless runs.
ALTER TABLE agent_task_queue ADD COLUMN IF NOT EXISTS terminal JSONB;

-- Attaching to and detaching from a run's terminal are audited next to the
-- interventions typed into it.
ALTER TABLE task_intervention DROP CONSTRAINT task_intervention_kind_check;
ALTER TABLE task_intervention ADD CONSTRAINT task_intervention_kind_check
    CHECK (kind IN ('input', 'interrupt', 'attach', 'detach'));
