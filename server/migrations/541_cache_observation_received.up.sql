ALTER TABLE task_cache_observation ADD COLUMN received_at timestamptz NOT NULL DEFAULT clock_timestamp();
