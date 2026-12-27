-- DEMO1-383: human interventions in a running agent session (live terminal).
-- Each row is one thing a member typed into a run already in progress: an
-- input appended to the session, or an interrupt (optionally redirecting the
-- run). The daemon delivers pending rows into the live session and reports the
-- outcome, so the table is also the audit trail of who intervened, when, what
-- they sent, into which task/issue/session, and what happened.
CREATE TABLE task_intervention (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    task_id      UUID NOT NULL REFERENCES agent_task_queue(id) ON DELETE CASCADE,
    issue_id     UUID,
    agent_id     UUID NOT NULL,
    session_id   TEXT,
    actor_type   TEXT NOT NULL,
    actor_id     UUID NOT NULL,
    kind         TEXT NOT NULL CHECK (kind IN ('input', 'interrupt')),
    content      TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL DEFAULT 'pending'
                 CHECK (status IN ('pending', 'delivered', 'failed', 'expired')),
    error        TEXT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    delivered_at TIMESTAMPTZ
);

CREATE INDEX idx_task_intervention_task_created
    ON task_intervention (task_id, created_at);
