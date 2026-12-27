CREATE INDEX CONCURRENTLY event_subscription_scope_idx ON event_subscription (workspace_id, creator_user_id, agent_id, created_at DESC);
