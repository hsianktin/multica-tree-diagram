-- manager_issue_id is the project's manager issue: the one issue every
-- manager run happens on, so runs share one agent session and one visible
-- log. It is soft (no FK); the issue is hidden from issue lists and counts.
-- manager_chat_session_id (444) is no longer read or written.
ALTER TABLE project ADD COLUMN IF NOT EXISTS manager_issue_id uuid;
