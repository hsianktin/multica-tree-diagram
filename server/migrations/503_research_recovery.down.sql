DROP TRIGGER IF EXISTS record_issue_status_change ON issue;
DROP FUNCTION IF EXISTS record_issue_status_change();
ALTER TABLE issue DROP COLUMN IF EXISTS status_changed_at;
ALTER TABLE comment DROP COLUMN IF EXISTS research_wake_key, DROP COLUMN IF EXISTS compute_callback;
