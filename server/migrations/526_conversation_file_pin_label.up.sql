CREATE UNIQUE INDEX CONCURRENTLY conversation_file_pin_label ON conversation_file_pin (workspace_id, conversation_type, conversation_id, label);
