CREATE INDEX CONCURRENTLY event_subscription_due_idx ON event_subscription (next_check_at, created_at, id) WHERE status = 'waiting';
