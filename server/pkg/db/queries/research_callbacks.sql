-- name: ListResearchCallbackRuns :many
-- Only explicit child handoffs have a stable run-to-callback identity and
-- transactional delivery. The consumer link verifies the intended agent.
SELECT child.parent_issue_id AS target_id, t.id AS run_id, t.created_at,
       t.dispatched_at, t.started_at, t.completed_at, t.runtime_id,
       (SELECT min(c.created_at) FROM comment c
        WHERE c.issue_id = target.id AND c.workspace_id = target.workspace_id
          AND c.research_wake_key = 'child:' || t.id::text
          AND EXISTS (
              SELECT 1 FROM agent_task_queue receiver
              WHERE receiver.issue_id = target.id AND receiver.agent_id = target.assignee_id
                AND receiver.chat_session_id IS NULL
                AND (receiver.trigger_comment_id = c.id OR c.id = ANY(receiver.coalesced_comment_ids)
                     OR c.id = ANY(receiver.delivered_comment_ids))
          ))::timestamptz AS available_at
FROM issue target
JOIN issue child ON child.parent_issue_id = target.id
    AND child.workspace_id = target.workspace_id AND child.project_id = target.project_id
JOIN agent_task_queue t ON t.issue_id = child.id AND t.chat_session_id IS NULL
WHERE target.workspace_id = @workspace_id AND target.project_id = @project_id
  AND target.id = ANY(@target_ids::uuid[])
  AND (t.created_at >= @since::timestamptz OR t.status IN ('queued','dispatched','waiting_local_directory','running','deferred'));

-- name: ListResearchCallbackTargets :many
SELECT i.id, i.assignee_id, a.runtime_id
FROM issue i
JOIN agent a ON a.id = i.assignee_id AND a.workspace_id = i.workspace_id
WHERE i.workspace_id = @workspace_id AND i.project_id = @project_id AND i.assignee_type = 'agent'
  AND a.archived_at IS NULL AND a.runtime_id IS NOT NULL
  AND (i.id = @manager_issue_id::uuid OR EXISTS (
    SELECT 1 FROM proposition_nodes n JOIN proposition_nodes child
      ON child.parent_node_id = n.id AND child.workspace_id = n.workspace_id AND child.project_id = n.project_id
    WHERE n.issue_id = i.id AND n.workspace_id = i.workspace_id AND n.project_id = i.project_id
  ))
  AND i.status NOT IN ('done','cancelled','backlog');
