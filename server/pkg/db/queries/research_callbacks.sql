-- name: ListResearchCallbackRuns :many
-- Delegated node runs need not be issue children. Select the route before
-- looking at its outcome so unreturned work is also present during replay.
-- A queued child wake is consumable immediately. Decision notices require a
-- claim receipt, with the original comment time marking queue availability.
WITH targets AS (
    SELECT i.id, i.workspace_id, i.project_id, i.assignee_id FROM issue i
    WHERE i.workspace_id = @workspace_id AND i.project_id = @project_id
      AND i.id = ANY(@target_ids::uuid[]) AND i.assignee_type = 'agent'
), received AS (
    SELECT target.id AS target_id, d.issue_id, c.source_task_id, min(c.created_at) AS available_at
    FROM targets target
    JOIN decision_notice d ON d.workspace_id = target.workspace_id
        AND d.recipient_issue_id = target.id AND d.recipient_agent_id = target.assignee_id
    JOIN comment c ON c.id = d.comment_id AND c.workspace_id = target.workspace_id
        AND c.issue_id = target.id AND c.source_task_id IS NOT NULL
    WHERE EXISTS (
        SELECT 1 FROM agent_task_queue receiver
        WHERE receiver.issue_id = target.id AND receiver.agent_id = target.assignee_id
          AND receiver.chat_session_id IS NULL AND c.id = ANY(receiver.delivered_comment_ids)
    )
    GROUP BY target.id, d.issue_id, c.source_task_id
)
SELECT target.id AS target_id, t.id AS run_id, t.created_at,
       t.dispatched_at, t.started_at, t.completed_at, t.runtime_id,
       LEAST(received.available_at, (SELECT min(c.created_at) FROM comment c
        WHERE c.issue_id = target.id AND c.workspace_id = target.workspace_id
          AND c.research_wake_key = 'child:' || t.id::text
          AND EXISTS (
              SELECT 1 FROM agent_task_queue receiver
              WHERE receiver.issue_id = target.id AND receiver.agent_id = target.assignee_id
                AND receiver.chat_session_id IS NULL
                AND (receiver.trigger_comment_id = c.id OR c.id = ANY(receiver.coalesced_comment_ids)
                     OR c.id = ANY(receiver.delivered_comment_ids))
          )))::timestamptz AS available_at
FROM targets target
JOIN issue child ON child.workspace_id = target.workspace_id AND child.project_id = target.project_id
    AND child.id <> target.id
JOIN agent_task_queue t ON t.issue_id = child.id AND t.chat_session_id IS NULL
LEFT JOIN received ON received.target_id = target.id AND received.issue_id = child.id
    AND received.source_task_id = t.id
WHERE (child.parent_issue_id = target.id OR EXISTS (
    SELECT 1 FROM agent_task_queue delegator
    WHERE delegator.id = t.delegated_from_task_id AND delegator.issue_id = target.id
      AND delegator.agent_id = target.assignee_id AND delegator.chat_session_id IS NULL
))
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
