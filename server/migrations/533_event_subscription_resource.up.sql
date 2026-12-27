CREATE INDEX CONCURRENTLY event_subscription_resource_idx ON event_subscription (resource_key, finished_at DESC) WHERE status = 'queued';
