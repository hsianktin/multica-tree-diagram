-- Existing manager assignments predate the issue-backed log. Allocate issue
-- numbers through the same workspace counter used by normal issue creation.
DO $$
DECLARE
    managed project%ROWTYPE;
    issue_number integer;
    manager_issue uuid;
BEGIN
    FOR managed IN
        SELECT * FROM project
        WHERE manager_agent_id IS NOT NULL AND manager_assigned_by IS NOT NULL
          AND manager_issue_id IS NULL
        ORDER BY workspace_id, id
        FOR UPDATE
    LOOP
        UPDATE workspace SET issue_counter = issue_counter + 1
        WHERE id = managed.workspace_id RETURNING issue_counter INTO issue_number;

        INSERT INTO issue (
            workspace_id, project_id, title, status, assignee_type, assignee_id,
            creator_type, creator_id, number
        ) VALUES (
            managed.workspace_id, managed.id, 'Manage project: ' || managed.title,
            'in_progress', 'agent', managed.manager_agent_id, 'member',
            managed.manager_assigned_by, issue_number
        ) RETURNING id INTO manager_issue;

        UPDATE project SET manager_issue_id = manager_issue WHERE id = managed.id;
    END LOOP;
END
$$;
