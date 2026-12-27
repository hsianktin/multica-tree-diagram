ALTER TABLE comment
    ADD COLUMN IF NOT EXISTS compute_callback boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS research_wake_key text;

ALTER TABLE issue ADD COLUMN IF NOT EXISTS status_changed_at timestamptz;

CREATE OR REPLACE FUNCTION record_issue_status_change() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    NEW.status_changed_at := clock_timestamp();
    RETURN NEW;
END;
$$;

CREATE OR REPLACE TRIGGER record_issue_status_change
BEFORE UPDATE OF status ON issue
FOR EACH ROW WHEN (OLD.status IS DISTINCT FROM NEW.status)
EXECUTE FUNCTION record_issue_status_change();
