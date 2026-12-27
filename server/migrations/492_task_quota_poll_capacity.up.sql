ALTER TABLE agent_runtime
    ADD COLUMN quota_claim_poll_id uuid,
    ADD COLUMN quota_claim_poll_slots integer NOT NULL DEFAULT 1;
