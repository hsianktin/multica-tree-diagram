-- Read-only projection behind GET /api/projects/{id}/coordination. Every fact
-- comes from a stored record. Nothing here parses mentions out of prose.

-- name: ListProjectCoordinationNotices :many
-- Formal requests for a decision about, or delivered to, an issue of the
-- project. Assignment packets (role worker) ask for no decision and are left
-- out. Requests that may still be open come first, so the row cap drops
-- finished history before it drops anything unresolved.
SELECT n.id, n.issue_id, n.recipient_issue_id, n.recipient_agent_id, n.recipient_role, n.kind, n.comment_id, n.created_at,
       n.decision, n.next_action, n.next_owner_type, n.next_owner_id, n.decided_by_type, n.decided_by_id, n.decided_at,
       ack.id AS ack_id, ack.agent_id AS ack_agent_id, COALESCE(ack.status, '')::text AS ack_status,
       ack.dispatched_at AS ack_at, ack.completed_at AS ack_completed_at,
       pending.id AS pending_id, COALESCE(pending.status, '')::text AS pending_status, pending.created_at AS pending_at,
       reply.id AS reply_id, reply.issue_id AS reply_issue_id, reply.created_at AS reply_at,
       later.decided_at AS superseded_at, action.id AS action_id,
       successor.id AS successor_id, successor.agent_id AS successor_agent_id, COALESCE(successor.status, '')::text AS successor_status,
       successor.created_at AS successor_created_at, successor.started_at AS successor_started_at,
       owner_reply.id AS owner_reply_id, owner_reply.issue_id AS owner_reply_issue_id, owner_reply.created_at AS owner_reply_at,
       followup.created_at AS followup_at,
       closed.created_at AS subject_closed_at,
       (COALESCE(rs.category, r.status) IN ('done', 'cancelled'))::boolean AS recipient_closed
FROM decision_notice n
JOIN issue i ON i.id = n.issue_id AND i.workspace_id = n.workspace_id
JOIN issue r ON r.id = n.recipient_issue_id AND r.workspace_id = n.workspace_id
LEFT JOIN issue_status si ON si.workspace_id = i.workspace_id AND si.key = i.status
LEFT JOIN issue_status rs ON rs.workspace_id = r.workspace_id AND rs.key = r.status
LEFT JOIN squad ON n.next_owner_type = 'squad' AND squad.id = n.next_owner_id AND squad.workspace_id = n.workspace_id
-- The newest run whose claim receipt holds the notice.
LEFT JOIN LATERAL (
    SELECT t.id, t.agent_id, t.status, t.dispatched_at, t.completed_at FROM agent_task_queue t
    WHERE t.issue_id = n.recipient_issue_id AND n.comment_id = ANY(t.delivered_comment_ids)
    ORDER BY t.created_at DESC, t.id DESC LIMIT 1
) ack ON true
-- A run that is still going to read it.
LEFT JOIN LATERAL (
    SELECT t.id, t.status, t.created_at FROM agent_task_queue t
    WHERE t.issue_id = n.recipient_issue_id AND t.agent_id = n.recipient_agent_id
      AND t.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
      AND (t.trigger_comment_id = n.comment_id OR n.comment_id = ANY(t.coalesced_comment_ids))
    ORDER BY t.created_at DESC, t.id DESC LIMIT 1
) pending ON true
-- What the reading run wrote back: on the subject issue, or in the notice's thread.
LEFT JOIN LATERAL (
    SELECT c.id, c.issue_id, c.created_at FROM comment c
    WHERE c.workspace_id = n.workspace_id AND c.issue_id IN (n.issue_id, n.recipient_issue_id)
      AND c.source_task_id = ack.id AND c.author_type = 'agent' AND c.created_at >= n.created_at
      AND (c.issue_id = n.issue_id OR c.parent_id = n.comment_id OR c.parent_id = n.thread_root_id)
    ORDER BY c.created_at, c.id LIMIT 1
) reply ON true
-- A newer request on the same subject that did get its decision.
LEFT JOIN LATERAL (
    SELECT m.decided_at FROM decision_notice m
    WHERE m.workspace_id = n.workspace_id AND m.issue_id = n.issue_id AND m.recipient_issue_id = n.recipient_issue_id
      AND m.recipient_role <> 'worker' AND m.created_at > n.created_at AND m.decided_at IS NOT NULL
    ORDER BY m.decided_at LIMIT 1
) later ON true
-- The comment that carried the decision, found by its marker.
LEFT JOIN LATERAL (
    SELECT c.id FROM comment c
    WHERE n.decided_at IS NOT NULL AND c.workspace_id = n.workspace_id AND c.issue_id = n.issue_id AND c.created_at >= n.decided_at
      AND right(c.content, 80) LIKE '%<!-- notice-decision:' || n.id::text || ' -->'
    ORDER BY c.created_at LIMIT 1
) action ON true
-- The run a decision restarted. Same evidence as FindDecisionSuccessorRun; a
-- run that really started is preferred over one that never did.
LEFT JOIN LATERAL (
    SELECT t.id, t.agent_id, t.status, t.created_at, t.started_at FROM agent_task_queue t
    WHERE n.decided_at IS NOT NULL AND n.decision IN ('request_changes', 'reassign') AND n.next_owner_type IS DISTINCT FROM 'member'
      AND (t.id = n.reactivation_task_id
        OR (n.reactivation_task_id IS NULL AND t.issue_id = n.issue_id AND t.agent_id = COALESCE(squad.leader_id, n.next_owner_id)
          AND (t.created_at >= n.decided_at OR t.trigger_comment_id = action.id OR action.id = ANY(t.coalesced_comment_ids)
            OR (n.decision = 'reassign' AND t.status = 'queued'))))
    ORDER BY (t.started_at IS NOT NULL) DESC, (t.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')) DESC, t.created_at, t.id
    LIMIT 1
) successor ON true
LEFT JOIN LATERAL (
    SELECT c.id, c.issue_id, c.created_at FROM comment c
    WHERE n.decided_at IS NOT NULL AND n.next_owner_type = 'member'
      AND c.workspace_id = n.workspace_id AND c.issue_id IN (n.issue_id, n.recipient_issue_id)
      AND c.author_type = 'member' AND c.author_id = n.next_owner_id AND c.created_at > n.decided_at
    ORDER BY c.created_at, c.id LIMIT 1
) owner_reply ON true
-- A newer request about the same issue: the work moved on after the decision.
LEFT JOIN LATERAL (
    SELECT m.created_at FROM decision_notice m
    WHERE n.decided_at IS NOT NULL AND m.workspace_id = n.workspace_id AND m.issue_id = n.issue_id
      AND m.recipient_role <> 'worker' AND m.created_at > n.decided_at
    ORDER BY m.created_at LIMIT 1
) followup ON true
-- Only a recorded transition counts. A subject that was already finished when
-- the notice was sent still needs its decision.
LEFT JOIN LATERAL (
    SELECT l.created_at FROM activity_log l
    WHERE COALESCE(si.category, i.status) IN ('done', 'cancelled')
      AND l.issue_id = n.issue_id AND l.workspace_id = n.workspace_id AND l.action = 'status_changed'
      AND l.details->>'to' = i.status AND l.created_at > n.created_at
    ORDER BY l.created_at DESC, l.id DESC LIMIT 1
) closed ON true
WHERE n.workspace_id = @workspace_id AND n.recipient_role <> 'worker'
  AND (i.project_id = @project_id OR r.project_id = @project_id)
  AND n.created_at >= @open_since
  AND (n.created_at >= @since OR n.decided_at >= @since OR n.decided_at IS NULL
    OR n.next_owner_type = 'member' OR n.decision IN ('request_changes', 'reassign'))
ORDER BY (n.decided_at IS NULL OR (n.decision IN ('request_changes', 'reassign') AND successor.id IS NULL)
    OR (n.next_owner_type = 'member' AND owner_reply.id IS NULL)) DESC, n.created_at DESC, n.id DESC
LIMIT @max_rows;

-- name: ListProjectCoordinationMessages :many
-- Comments a run wrote on an issue other than its own. The writing run is
-- recorded on the comment, so both ends are certain. The text is not returned.
-- Comments that carry a decision are left out: the notice already shows it.
SELECT c.id, c.issue_id, t.issue_id AS source_issue_id, t.id AS task_id, t.agent_id, c.created_at
FROM issue i
JOIN comment c ON c.issue_id = i.id AND c.workspace_id = i.workspace_id AND c.created_at >= @since
JOIN agent_task_queue t ON t.id = c.source_task_id
JOIN issue src ON src.id = t.issue_id AND src.workspace_id = i.workspace_id
WHERE i.workspace_id = @workspace_id AND i.project_id = @project_id
  AND c.author_type = 'agent' AND c.author_id = t.agent_id AND t.agent_id = ANY(@allowed_agents::uuid[])
  AND t.chat_session_id IS NULL AND t.issue_id <> c.issue_id
  AND right(c.content, 80) NOT LIKE '%<!-- notice-decision:%'
ORDER BY c.created_at DESC, c.id DESC
LIMIT @max_rows;

-- name: ListProjectCoordinationDelegations :many
-- Runs another issue's run started by assignment. Runs started by a comment are
-- left out: that comment is already listed as a message or a decision.
SELECT t.id, t.issue_id, parent.issue_id AS source_issue_id, parent.agent_id AS source_agent_id, t.agent_id,
       t.status, t.created_at, t.dispatched_at, t.completed_at
FROM issue i
JOIN agent_task_queue t ON t.issue_id = i.id AND t.created_at >= @since
JOIN agent_task_queue parent ON parent.id = t.delegated_from_task_id
JOIN issue src ON src.id = parent.issue_id AND src.workspace_id = i.workspace_id
WHERE i.workspace_id = @workspace_id AND i.project_id = @project_id
  AND t.trigger_comment_id IS NULL AND parent.issue_id <> t.issue_id
  AND t.chat_session_id IS NULL AND parent.chat_session_id IS NULL
  AND t.agent_id = ANY(@allowed_agents::uuid[]) AND parent.agent_id = ANY(@allowed_agents::uuid[])
ORDER BY t.created_at DESC, t.id DESC
LIMIT @max_rows;

-- name: ListProjectCoordinationWaits :many
-- Runs that are held by something other than an agent slot.
SELECT t.id, t.issue_id, t.agent_id, t.status, COALESCE(t.wait_reason, '')::text AS wait_reason, t.created_at, t.dispatched_at, t.fire_at
FROM agent_task_queue t JOIN issue i ON i.id = t.issue_id
WHERE i.workspace_id = @workspace_id AND i.project_id = @project_id AND t.chat_session_id IS NULL
  AND t.agent_id = ANY(@allowed_agents::uuid[])
  AND (t.status = 'waiting_local_directory' OR (t.status = 'deferred' AND t.fire_at IS NOT NULL))
ORDER BY t.created_at, t.id
LIMIT @max_rows;

-- name: ListProjectCoordinationIssues :many
-- The named issues and their ancestors inside the project.
WITH RECURSIVE wanted AS (
    SELECT i.id, i.parent_issue_id, i.project_id FROM issue i
    WHERE i.workspace_id = @workspace_id AND i.id = ANY(@issue_ids::uuid[])
    UNION
    SELECT parent.id, parent.parent_issue_id, parent.project_id
    FROM wanted w JOIN issue parent ON parent.id = w.parent_issue_id AND parent.workspace_id = @workspace_id
        AND parent.project_id = w.project_id
    WHERE parent.project_id = @project_id
)
SELECT i.id, i.project_id, i.parent_issue_id, i.title, i.number, COALESCE(s.category, i.status)::text AS status,
       i.assignee_type, i.assignee_id, i.created_at,
       COALESCE(i.metadata->>'depends_on', i.metadata->>'td.depends_on', '')::text AS depends_on,
       b.node_id, COALESCE(b.binding, '')::text AS binding
FROM issue i
LEFT JOIN issue_status s ON s.workspace_id = i.workspace_id AND s.key = i.status
LEFT JOIN research_issue_binding b ON b.workspace_id = i.workspace_id AND b.project_id = i.project_id
    AND b.issue_id = i.id AND b.binding IN ('direct', 'inherited')
WHERE i.id IN (SELECT wanted.id FROM wanted)
ORDER BY i.number, i.id;

-- name: ListProjectCoordinationRuns :many
SELECT t.id, t.issue_id, t.agent_id, t.status, t.started_at, t.completed_at
FROM agent_task_queue t
WHERE t.issue_id = ANY(@issue_ids::uuid[]) AND t.agent_id = ANY(@allowed_agents::uuid[])
  AND t.chat_session_id IS NULL AND t.started_at IS NOT NULL
  AND (t.completed_at >= @since OR t.completed_at IS NULL)
ORDER BY t.started_at DESC, t.id DESC
LIMIT @max_rows;

-- name: GetProjectCoordinationScope :one
SELECT (SELECT count(*) FROM issue i WHERE i.workspace_id = @workspace_id AND i.project_id = @project_id)::bigint AS conversations,
       (SELECT n.created_at FROM decision_notice n WHERE n.workspace_id = @workspace_id ORDER BY n.created_at LIMIT 1) AS ledger_since;

-- name: ListProjectCoordinationNodes :many
SELECT id, parent_node_id, issue_id, title, status FROM proposition_nodes
WHERE workspace_id = @workspace_id AND project_id = @project_id
ORDER BY created_at, id;
