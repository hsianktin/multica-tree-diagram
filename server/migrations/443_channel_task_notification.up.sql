-- DEMO1-1104: proactive "agent finished a task" notices sent to a bound chat
-- user, and the routing a quote-reply to one of them needs: the platform
-- message id maps back to the task, issue, agent and the agent's final comment.
CREATE TABLE IF NOT EXISTS channel_task_notification (
    installation_id    UUID        NOT NULL REFERENCES channel_installation(id) ON DELETE CASCADE,
    channel_type       TEXT        NOT NULL,
    channel_message_id TEXT        NOT NULL,
    workspace_id       UUID        NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    task_id            UUID        NOT NULL,
    issue_id           UUID        NOT NULL REFERENCES issue(id) ON DELETE CASCADE,
    agent_id           UUID        NOT NULL,
    comment_id         UUID        REFERENCES comment(id) ON DELETE SET NULL,
    recipient_user_id  UUID        NOT NULL,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (installation_id, channel_message_id)
);
CREATE INDEX IF NOT EXISTS idx_channel_task_notification_task ON channel_task_notification(task_id);
