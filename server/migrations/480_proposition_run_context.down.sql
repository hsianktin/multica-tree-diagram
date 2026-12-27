ALTER TABLE IF EXISTS proposition_nodes DROP COLUMN IF EXISTS issue_id;
ALTER TABLE task_intervention DROP COLUMN IF EXISTS proposition_message_id;
ALTER TABLE IF EXISTS node_messages DROP COLUMN IF EXISTS actor_user_id;
