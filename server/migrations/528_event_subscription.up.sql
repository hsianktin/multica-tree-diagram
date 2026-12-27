CREATE TABLE event_subscription (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    creator_user_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    issue_id uuid,
    chat_session_id uuid,
    source_task_id uuid,
    condition jsonb NOT NULL,
    resource_key text NOT NULL,
    idempotency_key text,
    status text NOT NULL DEFAULT 'waiting',
    evidence jsonb,
    task_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    next_check_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz,
    finished_at timestamptz,
    CHECK ((issue_id IS NULL) <> (chat_session_id IS NULL)),
    CHECK (status IN ('waiting', 'queued', 'cancelled', 'expired', 'unavailable'))
);

CREATE TABLE compute_event (
    workspace_id uuid NOT NULL,
    job_id text NOT NULL,
    owner_task_id uuid NOT NULL,
    status text NOT NULL,
    observed_at timestamptz NOT NULL DEFAULT now(),
    callback_comment_id uuid,
    wake_task_id uuid
);
