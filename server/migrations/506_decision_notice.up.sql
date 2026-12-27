-- One row per platform notice that asks an agent for a decision. The row is
-- written in the same transaction as the notice comment, so its dedupe key is
-- the idempotency boundary for delivery. Acknowledgement and run state are not
-- stored here: they are read from agent_task_queue, which already owns them.
CREATE TABLE IF NOT EXISTS decision_notice (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    -- The issue the notice is about.
    issue_id uuid NOT NULL,
    -- The issue whose thread carries the notice, and the agent woken there.
    recipient_issue_id uuid NOT NULL,
    recipient_agent_id uuid,
    recipient_role text NOT NULL,
    kind text NOT NULL,
    dedupe_key text NOT NULL,
    comment_id uuid,
    -- First notice about issue_id on recipient_issue_id. Later ones reply to it.
    thread_root_id uuid,
    -- Set for assignment notices, which are delivered in the run's opening
    -- prompt instead of a comment.
    task_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),

    decision text,
    rationale text,
    next_action text,
    next_owner_type text,
    next_owner_id uuid,
    recover_by timestamptz,
    human_reason text,
    decided_by_type text,
    decided_by_id uuid,
    decided_at timestamptz,

    -- The successor run observed for this decision.
    reactivation_task_id uuid,
    reactivated_at timestamptz
);
