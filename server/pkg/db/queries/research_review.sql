-- name: GetResearchReviewer :one
-- A delegation is authoritative only while the source still manages Main or
-- the direct parent. A verdict on that parent does not retire its manager.
SELECT src.issue_id, src.agent_id
FROM agent_task_queue src
JOIN project p ON p.workspace_id = @workspace_id AND p.id = @project_id AND p.mode = 'research'
JOIN proposition_nodes n ON n.workspace_id = p.workspace_id AND n.project_id = p.id AND n.id = @node_id
LEFT JOIN proposition_nodes parent ON parent.workspace_id = p.workspace_id AND parent.project_id = p.id
    AND parent.id = n.parent_node_id
JOIN issue i ON i.workspace_id = p.workspace_id AND i.project_id = p.id AND i.id = src.issue_id
    AND i.assignee_type = 'agent' AND i.assignee_id = src.agent_id
WHERE src.id = @source_task_id AND src.chat_session_id IS NULL AND src.autopilot_run_id IS NULL
    AND n.issue_id = @worker_issue_id AND n.status IN ('pending','running')
    AND (i.id = p.manager_issue_id AND src.agent_id = p.manager_agent_id
         OR i.id = parent.issue_id AND parent.status IN ('pending','running','proved','refuted'));

-- name: RequestResearchReview :exec
UPDATE proposition_node_runs SET review_comment_id = @comment_id
WHERE workspace_id = @workspace_id AND project_id = @project_id AND task_id = @task_id;

-- name: AcknowledgeResearchReviews :exec
-- Only successful delivery to the intended reviewer releases the obligation.
UPDATE proposition_node_runs r SET review_comment_id = NULL
FROM comment c, agent_task_queue worker, agent_task_queue src
WHERE r.review_comment_id = ANY(@delivered::uuid[]) AND c.id = r.review_comment_id
  AND c.workspace_id = r.workspace_id AND c.issue_id = @issue_id
  AND worker.id = r.task_id AND src.id = worker.delegated_from_task_id AND src.agent_id = @agent_id;

-- name: GetResearchIssueReviewer :one
-- A direct worker reports to the parent node. Inherited and root-bound work
-- reports to the manager of the node it belongs to.
SELECT b.node_id::uuid AS node_id, reviewer.id AS issue_id, agent.id AS agent_id,
       COALESCE(CASE WHEN reviewer.id = p.manager_issue_id THEN p.manager_assigned_by
                     ELSE agent.owner_id END, agent.owner_id)::uuid AS invoker_id,
       (reviewer.id IS NOT DISTINCT FROM p.manager_issue_id)::boolean AS is_project_manager,
       b.binding::text AS binding
FROM research_issue_binding b
JOIN issue worker ON worker.workspace_id = b.workspace_id AND worker.id = b.issue_id
JOIN project p ON p.workspace_id = b.workspace_id AND p.id = b.project_id
JOIN proposition_nodes n ON n.workspace_id = b.workspace_id AND n.project_id = b.project_id AND n.id = b.node_id
LEFT JOIN proposition_nodes parent ON parent.workspace_id = b.workspace_id AND parent.project_id = b.project_id AND parent.id = n.parent_node_id
    AND parent.status IN ('pending','running','proved','refuted')
JOIN issue reviewer ON reviewer.workspace_id = b.workspace_id AND reviewer.project_id = b.project_id
    AND reviewer.id IN (CASE WHEN b.binding = 'direct' THEN parent.issue_id ELSE n.issue_id END, p.manager_issue_id)
    AND reviewer.id <> b.issue_id AND reviewer.assignee_type = 'agent'
    AND (reviewer.id IS DISTINCT FROM p.manager_issue_id OR (reviewer.assignee_id = p.manager_agent_id AND p.manager_assigned_by IS NOT NULL))
JOIN agent ON agent.workspace_id = b.workspace_id AND agent.id = reviewer.assignee_id
    AND agent.archived_at IS NULL AND agent.runtime_id IS NOT NULL
LEFT JOIN issue_status st ON st.workspace_id = reviewer.workspace_id AND st.key = reviewer.status
WHERE b.workspace_id = @workspace_id AND b.project_id = @project_id AND b.issue_id = @worker_issue_id
    AND worker.status = @worker_status AND b.binding <> 'manager' AND n.status NOT IN ('pruned','stale')
    AND COALESCE(st.category, reviewer.status) NOT IN ('cancelled','backlog')
    AND EXISTS (
        SELECT 1 FROM member m
        WHERE m.workspace_id = p.workspace_id
          AND m.user_id = COALESCE(CASE WHEN reviewer.id = p.manager_issue_id THEN p.manager_assigned_by ELSE agent.owner_id END, agent.owner_id)
          AND (agent.owner_id = m.user_id OR (agent.permission_mode = 'public_to' AND EXISTS (
              SELECT 1 FROM agent_invocation_target target WHERE target.agent_id = agent.id
              AND (target.target_type = 'workspace' OR (target.target_type = 'member' AND target.target_id = m.user_id)))))
    )
ORDER BY (reviewer.id = p.manager_issue_id)
LIMIT 1;

-- name: DiagnoseResearchIssueReviewer :one
-- Explains why GetResearchIssueReviewer fell back to the project manager: it
-- reports the node-level reviewer it would have preferred and that reviewer's
-- eligibility inputs. The caller turns them into a reason for the delivery.
SELECT b.binding::text AS binding, n.status::text AS node_status,
       (n.parent_node_id IS NOT NULL)::boolean AS has_parent_node,
       COALESCE(parent.status, '')::text AS parent_status,
       cand.id AS candidate_issue_id,
       COALESCE(cand.assignee_type, '')::text AS candidate_assignee_type,
       COALESCE(st.category, cand.status, '')::text AS candidate_status,
       (agent.id IS NOT NULL)::boolean AS agent_found,
       (agent.archived_at IS NOT NULL)::boolean AS agent_archived,
       (agent.runtime_id IS NOT NULL)::boolean AS agent_has_runtime
FROM research_issue_binding b
JOIN proposition_nodes n ON n.workspace_id = b.workspace_id AND n.project_id = b.project_id AND n.id = b.node_id
LEFT JOIN proposition_nodes parent ON parent.workspace_id = b.workspace_id AND parent.project_id = b.project_id
    AND parent.id = n.parent_node_id
LEFT JOIN issue cand ON cand.workspace_id = b.workspace_id AND cand.project_id = b.project_id
    AND cand.id = (CASE WHEN b.binding = 'direct' THEN parent.issue_id ELSE n.issue_id END)
LEFT JOIN issue_status st ON st.workspace_id = cand.workspace_id AND st.key = cand.status
LEFT JOIN agent ON agent.workspace_id = b.workspace_id AND agent.id = cand.assignee_id AND cand.assignee_type = 'agent'
WHERE b.workspace_id = @workspace_id AND b.project_id = @project_id AND b.issue_id = @worker_issue_id;

-- name: HasIssueDeliveryNoticeSince :one
-- A run-end delivery is redundant when a status delivery for the same issue
-- already reached the recipient during that run.
SELECT EXISTS (
    SELECT 1 FROM comment
    WHERE workspace_id = @workspace_id AND issue_id = @recipient_issue_id
      AND author_type = 'system' AND created_at >= @since::timestamptz
      AND content LIKE ANY(@patterns::text[])
)::boolean;

-- name: CreateResearchIssueReview :exec
INSERT INTO research_issue_review (workspace_id, project_id, node_id, worker_issue_id, reviewer_issue_id, agent_id, invoker_id, comment_id)
VALUES (@workspace_id, @project_id, @node_id, @worker_issue_id, @reviewer_issue_id, @agent_id, @invoker_id, @comment_id);

-- name: AcknowledgeResearchIssueReviews :exec
DELETE FROM research_issue_review
WHERE reviewer_issue_id = @issue_id AND agent_id = @agent_id AND comment_id = ANY(@delivered::uuid[]);

-- name: PendingResearchReviews :many
-- Leave late results pending while the manager's input is immutable. Merge
-- only into ordinary, unclaimed comment turns under the same human authority.
WITH requests AS MATERIALIZED (
    SELECT r.workspace_id, r.project_id, r.node_id, c.issue_id, c.id AS comment_id, c.created_at,
           src.agent_id, src.originator_user_id, worker.issue_id AS worker_issue_id
    FROM proposition_node_runs r
    JOIN comment c ON c.workspace_id = r.workspace_id AND c.id = r.review_comment_id AND c.source_task_id = r.task_id
    JOIN agent_task_queue worker ON worker.id = r.task_id
    JOIN agent_task_queue src ON src.id = worker.delegated_from_task_id AND src.issue_id = c.issue_id
    WHERE r.review_comment_id IS NOT NULL AND (sqlc.narg('target')::uuid IS NULL OR c.issue_id = sqlc.narg('target'))
), eligible AS MATERIALIZED (
    SELECT r.workspace_id, r.project_id, r.issue_id, r.comment_id, r.created_at, r.agent_id,
           CASE WHEN i.id = p.manager_issue_id THEN p.manager_assigned_by ELSE r.originator_user_id END AS invoker_id
    FROM requests r
    JOIN project p ON p.workspace_id = r.workspace_id AND p.id = r.project_id AND p.mode = 'research'
    JOIN proposition_nodes n ON n.id = r.node_id AND n.workspace_id = p.workspace_id AND n.project_id = p.id
        AND n.issue_id = r.worker_issue_id AND n.status NOT IN ('pruned','stale')
    JOIN issue i ON i.id = r.issue_id AND i.workspace_id = p.workspace_id AND i.project_id = p.id
        AND i.assignee_type = 'agent' AND i.assignee_id = r.agent_id
    LEFT JOIN issue_status st ON st.workspace_id = i.workspace_id AND st.key = i.status
    WHERE COALESCE(st.category, i.status) NOT IN ('cancelled','backlog')
      AND ((i.id = p.manager_issue_id AND p.manager_agent_id = r.agent_id) OR EXISTS (
          SELECT 1 FROM proposition_nodes parent WHERE parent.id = n.parent_node_id AND parent.issue_id = i.id
          AND parent.workspace_id = r.workspace_id AND parent.project_id = r.project_id
          AND parent.status IN ('pending','running','proved','refuted')))
    UNION ALL
    SELECT r.workspace_id, r.project_id, r.reviewer_issue_id, c.id, c.created_at, r.agent_id, r.invoker_id
    FROM research_issue_review r
    JOIN comment c ON c.workspace_id = r.workspace_id AND c.id = r.comment_id AND c.issue_id = r.reviewer_issue_id
    JOIN research_issue_binding b ON b.workspace_id = r.workspace_id AND b.project_id = r.project_id
         AND b.issue_id = r.worker_issue_id AND b.node_id = r.node_id AND b.binding <> 'manager'
    JOIN project p ON p.workspace_id = r.workspace_id AND p.id = r.project_id
    JOIN proposition_nodes n ON n.workspace_id = r.workspace_id AND n.project_id = r.project_id AND n.id = r.node_id
         AND n.status NOT IN ('pruned','stale')
    JOIN issue i ON i.workspace_id = r.workspace_id AND i.project_id = r.project_id AND i.id = r.reviewer_issue_id
         AND i.assignee_type = 'agent' AND i.assignee_id = r.agent_id
    LEFT JOIN issue_status st ON st.workspace_id = i.workspace_id AND st.key = i.status
    WHERE (sqlc.narg('target')::uuid IS NULL OR r.reviewer_issue_id = sqlc.narg('target'))
      AND COALESCE(st.category, i.status) NOT IN ('cancelled','backlog')
      AND ((i.id = p.manager_issue_id AND p.manager_agent_id = r.agent_id AND p.manager_assigned_by = r.invoker_id)
        OR (b.binding <> 'direct' AND n.issue_id = i.id)
        OR (b.binding = 'direct' AND EXISTS (
            SELECT 1 FROM proposition_nodes parent WHERE parent.id = n.parent_node_id AND parent.issue_id = i.id
            AND parent.workspace_id = r.workspace_id AND parent.project_id = r.project_id
            AND parent.status IN ('pending','running','proved','refuted'))))
)
SELECT e.workspace_id, e.project_id, e.issue_id, e.comment_id, e.agent_id, m.user_id AS invoker_id
FROM eligible e
JOIN member m ON m.workspace_id = e.workspace_id AND m.user_id = e.invoker_id
JOIN agent reviewer ON reviewer.workspace_id = e.workspace_id AND reviewer.id = e.agent_id
    AND reviewer.runtime_id IS NOT NULL AND reviewer.archived_at IS NULL
WHERE (reviewer.owner_id = m.user_id OR (reviewer.permission_mode = 'public_to' AND EXISTS (
    SELECT 1 FROM agent_invocation_target target WHERE target.agent_id = e.agent_id
      AND (target.target_type = 'workspace' OR (target.target_type = 'member' AND target.target_id = m.user_id)))))
  AND NOT EXISTS (
      SELECT 1 FROM agent_task_queue a WHERE a.issue_id = e.issue_id AND a.agent_id = e.agent_id AND (
          a.status IN ('running','dispatched','waiting_local_directory','deferred')
          OR (a.status = 'queued' AND (a.trigger_comment_id IS NULL OR a.originator_user_id IS DISTINCT FROM e.invoker_id
              OR a.trigger_comment_id = e.comment_id OR e.comment_id = ANY(a.coalesced_comment_ids)))
          OR (a.status = 'cancelled' AND (a.trigger_comment_id = e.comment_id OR e.comment_id = ANY(a.coalesced_comment_ids)))
      )
  )
  AND (SELECT count(*) FROM agent_task_queue failed WHERE failed.issue_id = e.issue_id
       AND failed.agent_id = e.agent_id AND failed.status = 'failed'
       AND (failed.trigger_comment_id = e.comment_id OR e.comment_id = ANY(failed.coalesced_comment_ids))) < 3
ORDER BY e.created_at, e.comment_id LIMIT 100;

-- name: MergeQueuedResearchReviews :execrows
-- Repeat the scope and attribution checks inside the queue update. If the
-- turn was claimed meanwhile, leave its immutable input alone.
UPDATE agent_task_queue SET coalesced_comment_ids = ARRAY(
    SELECT DISTINCT id FROM unnest(coalesced_comment_ids || @comments::uuid[]) AS inputs(id)
)
WHERE issue_id = @issue_id AND agent_id = @agent_id AND originator_user_id = @invoker_id
  AND status = 'queued' AND trigger_comment_id IS NOT NULL
  AND context->>'proposition_node_run' IS DISTINCT FROM 'true';

-- name: HasPendingResearchReviews :one
SELECT EXISTS (
    SELECT 1 FROM proposition_node_runs r
    JOIN comment c ON c.id = r.review_comment_id AND c.workspace_id = r.workspace_id
    WHERE r.review_comment_id IS NOT NULL AND c.issue_id = @issue_id
    UNION ALL
    SELECT 1 FROM research_issue_review WHERE reviewer_issue_id = @issue_id
)::boolean;

-- name: ListCompletedResearchReviewEscalations :many
-- A node review can be handed off by an agent reply in its notice thread.
-- Only an explicitly escalated decision in the last turn reports upward,
-- including when the same agent owns multiple issue conversations.
WITH RECURSIVE inputs AS (
    SELECT c.id, c.parent_id, c.created_at, c.author_type
    FROM agent_task_queue t
    JOIN comment c ON c.issue_id = t.issue_id
        AND (c.id = t.trigger_comment_id OR c.id = ANY(t.coalesced_comment_ids)
             OR c.id = ANY(t.delivered_comment_ids))
    WHERE t.id = @task_id AND c.author_type IN ('system','agent')
), ancestors AS (
    SELECT id, parent_id, created_at FROM inputs
    UNION
    SELECT c.id, c.parent_id, a.created_at FROM ancestors a JOIN comment c ON c.id = a.parent_id
), notices AS (
    SELECT DISTINCT ON (n.thread_root_id) n.*
    FROM decision_notice n
    JOIN ancestors a ON a.id = n.comment_id OR a.id = n.thread_root_id
    WHERE n.recipient_issue_id = @issue_id AND n.workspace_id = @workspace_id
      AND n.recipient_role = 'node-manager' AND n.created_at <= a.created_at
      AND n.dedupe_key LIKE 'research:%' AND n.decision = 'escalate'
    ORDER BY n.thread_root_id, n.created_at DESC, n.id DESC
), threads AS (
    SELECT n.id AS notice_id, n.thread_root_id AS comment_id FROM notices n
    UNION
    SELECT t.notice_id, c.id FROM threads t JOIN comment c ON c.parent_id = t.comment_id
)
SELECT n.id, n.next_action, n.human_reason FROM notices n
WHERE NOT EXISTS (
    SELECT 1 FROM agent_task_queue successor
    JOIN threads th ON th.notice_id = n.id
       AND (th.comment_id = successor.trigger_comment_id OR th.comment_id = ANY(successor.coalesced_comment_ids))
    JOIN agent_task_queue source_turn ON source_turn.id = @task_id
    WHERE successor.issue_id = source_turn.issue_id AND successor.id <> source_turn.id
      AND (successor.created_at, successor.id) > (source_turn.created_at, source_turn.id)
      AND successor.status IN ('queued','dispatched','running','waiting_local_directory','deferred','completed')
)
ORDER BY n.created_at, n.id;
