ALTER TABLE IF EXISTS proposition_nodes ADD COLUMN IF NOT EXISTS issue_id uuid;
ALTER TABLE task_intervention ADD COLUMN IF NOT EXISTS proposition_message_id uuid;
ALTER TABLE IF EXISTS node_messages ADD COLUMN IF NOT EXISTS actor_user_id uuid;
