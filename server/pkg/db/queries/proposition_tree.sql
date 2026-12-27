-- name: LockProjectForTreeRead :one
-- Keep the node and gate reads on the same committed version of the tree.
SELECT mode FROM project WHERE workspace_id = $1 AND id = $2 FOR SHARE;

-- name: LockProjectForTreeWrite :one
-- Serialize writes to a project tree with each other and project deletion.
SELECT mode FROM project WHERE workspace_id = $1 AND id = $2 FOR UPDATE;

-- name: LockProjectForNodeClaim :one
-- Order node admission against mode changes and tree writes. The claim takes
-- this share lock before locking its agent, matching the node launcher.
SELECT p.mode
FROM proposition_node_runs b
JOIN project p ON p.id = b.project_id AND p.workspace_id = b.workspace_id
WHERE b.task_id = $1
FOR SHARE OF p;

-- name: ListPropositionNodes :many
SELECT * FROM proposition_nodes
WHERE workspace_id = $1 AND project_id = $2
ORDER BY created_at, id;

-- name: ListLogicGates :many
SELECT * FROM logic_gates
WHERE workspace_id = $1 AND project_id = $2
ORDER BY created_at, id;

-- name: GetPropositionNode :one
SELECT * FROM proposition_nodes
WHERE workspace_id = $1 AND project_id = $2 AND id = $3;

-- name: GetPropositionNodeInWorkspace :one
-- Resolves a node named by a comment, which carries no project.
SELECT * FROM proposition_nodes WHERE workspace_id = $1 AND id = $2;

-- name: LinkPropositionIssue :one
UPDATE proposition_nodes SET issue_id = $4, updated_at = clock_timestamp()
WHERE workspace_id = $1 AND project_id = $2 AND id = $3 AND issue_id IS NULL
RETURNING *;

-- name: ConfigureDefaultPropositionRoot :one
UPDATE proposition_nodes
SET title = $3, summary = $4, issue_id = sqlc.narg('issue_id'),
    is_default_root = false, updated_at = clock_timestamp()
WHERE workspace_id = $1 AND project_id = $2 AND parent_node_id IS NULL
  AND is_default_root AND issue_id IS NULL AND status = 'pending' AND summary = ''
RETURNING *;

-- name: CreatePropositionRoot :one
INSERT INTO proposition_nodes (workspace_id, project_id, relation_type, title, summary, issue_id)
VALUES ($1, $2, 'ROOT', $3, $4, sqlc.narg('issue_id'))
RETURNING *;

-- name: GetLogicGateForBranch :one
SELECT * FROM logic_gates
WHERE workspace_id = $1 AND project_id = $2 AND parent_node_id = $3 AND gate_type = $4;

-- name: CreateLogicGate :one
INSERT INTO logic_gates (workspace_id, project_id, parent_node_id, gate_type)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: CreatePropositionBranch :one
INSERT INTO proposition_nodes (workspace_id, project_id, parent_node_id, gate_id, relation_type, title, summary, issue_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, sqlc.narg('issue_id'))
RETURNING *;

-- name: UpdatePropositionSummary :one
UPDATE proposition_nodes
SET summary = $4, updated_at = clock_timestamp()
WHERE workspace_id = $1 AND project_id = $2 AND id = $3
RETURNING *;

-- name: UpdatePropositionStatus :one
UPDATE proposition_nodes
SET status = $4, updated_at = clock_timestamp(), last_active_at = clock_timestamp()
WHERE workspace_id = $1 AND project_id = $2 AND id = $3
RETURNING *;

-- name: ListNodeMessages :many
SELECT * FROM node_messages
WHERE workspace_id = $1 AND project_id = $2
  AND (node_id = sqlc.narg('node_id')::uuid OR (sqlc.narg('node_id')::uuid IS NULL AND node_id IS NULL))
ORDER BY created_at, id;

-- name: ListNodeMessagesPage :many
-- Keep each branch eligible for the scope index, even on a generic plan.
SELECT * FROM (
    (SELECT m.* FROM node_messages AS m
     WHERE m.workspace_id = @workspace_id AND m.project_id = @project_id
       AND m.node_id = sqlc.narg('node_id')::uuid
       AND (m.created_at, m.id) < (@before_created_at::timestamptz, @before_id::uuid)
       AND (m.created_at, m.id) >= (@from_created_at::timestamptz, @from_id::uuid)
     ORDER BY m.created_at DESC, m.id DESC LIMIT @row_limit)
    UNION ALL
    (SELECT m.* FROM node_messages AS m
     WHERE m.workspace_id = @workspace_id AND m.project_id = @project_id
       AND sqlc.narg('node_id')::uuid IS NULL AND m.node_id IS NULL
       AND (m.created_at, m.id) < (@before_created_at::timestamptz, @before_id::uuid)
       AND (m.created_at, m.id) >= (@from_created_at::timestamptz, @from_id::uuid)
     ORDER BY m.created_at DESC, m.id DESC LIMIT @row_limit)
) AS scoped
ORDER BY created_at DESC, id DESC;

-- name: CreateNodeMessage :one
INSERT INTO node_messages (workspace_id, project_id, node_id, role, content, synced_to_main, source_node_id, id, created_at, actor_user_id, tag)
VALUES ($1, $2, $3, $4, $5, $6, $7, COALESCE(sqlc.narg('id')::uuid, gen_random_uuid()), clock_timestamp(), sqlc.narg('actor_user_id'), @tag)
ON CONFLICT (workspace_id, project_id, id) DO NOTHING
RETURNING *;

-- name: GetNodeMessage :one
SELECT * FROM node_messages
WHERE workspace_id = $1 AND project_id = $2 AND id = $3;

-- name: GetSyncedPropositionResult :one
SELECT * FROM node_messages
WHERE workspace_id = @workspace_id AND project_id = @project_id AND node_id IS NULL
  AND source_node_id = @source_node_id AND tag IN (@tag, @already_synced_tag) AND synced_to_main;

-- name: GetLegacyPropositionResultMirror :one
-- ISS-03 inserted the scoped reply and mirror consecutively under the project
-- write lock using clock_timestamp() for each row. Find the next write in this
-- node's history before checking its content, so identical replies stay distinct.
SELECT candidate.* FROM node_messages source
CROSS JOIN LATERAL (
    SELECT m.* FROM node_messages m
    WHERE m.workspace_id = source.workspace_id AND m.project_id = source.project_id
      AND (m.node_id = source.node_id OR m.source_node_id = source.node_id)
      AND m.created_at > source.created_at
    ORDER BY m.created_at, m.id
    LIMIT 1
) candidate
WHERE source.workspace_id = @workspace_id AND source.project_id = @project_id
  AND source.id = @source_message_id AND source.node_id IS NOT NULL AND source.synced_to_main
  AND candidate.node_id IS NULL AND candidate.source_node_id = source.node_id
  AND candidate.role = 'agent' AND candidate.synced_to_main AND candidate.tag = ''
  AND candidate.content = source.content;

-- name: ConfirmPropositionResultShare :one
-- Prefer the manager's owner, then preserve an existing authorized share.
-- When an ineligible mirror gains an authorized sharer, give it a new position
-- in startup history while keeping its display time. Retries keep that position.
WITH candidates AS (
    SELECT m.actor_user_id AS user_id, 0 AS priority
    FROM node_messages m
    WHERE m.workspace_id = @workspace_id AND m.project_id = @project_id AND m.id = @id
    UNION ALL SELECT sqlc.narg('syncing_member')::uuid, 1
), authorized_sharer AS (
    SELECT sharer.user_id, (a.owner_id = sharer.user_id) AS is_owner,
           bool_or(sharer.priority = 0) OVER () AS already_authorized
    FROM project p
    JOIN agent a ON a.id = p.manager_agent_id AND a.workspace_id = p.workspace_id AND a.archived_at IS NULL
    CROSS JOIN candidates sharer
    WHERE p.workspace_id = @workspace_id AND p.id = @project_id
      AND (a.owner_id = sharer.user_id OR (
          a.permission_mode = 'public_to' AND EXISTS (
              SELECT 1 FROM member wm WHERE wm.workspace_id = p.workspace_id AND wm.user_id = sharer.user_id
          ) AND EXISTS (
              SELECT 1 FROM agent_invocation_target ait WHERE ait.agent_id = a.id
                AND (ait.target_type = 'workspace' OR (ait.target_type = 'member' AND ait.target_id = sharer.user_id))
          )
      ))
    ORDER BY is_owner DESC NULLS LAST, sharer.priority
    LIMIT 1
)
UPDATE node_messages m
SET tag = sqlc.arg('tag'),
    actor_user_id = COALESCE((SELECT user_id FROM authorized_sharer), m.actor_user_id, sqlc.narg('syncing_member')::uuid),
    share_confirmed_at = CASE
        WHEN (SELECT NOT already_authorized FROM authorized_sharer) THEN clock_timestamp()
        ELSE m.share_confirmed_at
    END
WHERE m.workspace_id = @workspace_id AND m.project_id = @project_id AND m.id = @id
RETURNING m.*;

-- name: MarkPropositionResultSynced :one
UPDATE node_messages SET synced_to_main = TRUE
WHERE workspace_id = $1 AND project_id = $2 AND node_id = $3 AND id = $4
RETURNING *;

-- name: CancelPropositionTasksByProject :many
-- Run under the project lock before deleting the live bindings. The task's
-- classification flag and terminal history survive on the backing issue.
UPDATE agent_task_queue t
SET status = 'cancelled', completed_at = now(), prepare_lease_expires_at = NULL
WHERE t.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
  AND EXISTS (
      SELECT 1 FROM proposition_node_runs b
      WHERE b.workspace_id = $1 AND b.project_id = $2 AND b.task_id = t.id
  )
RETURNING t.*;

-- name: DeletePropositionTreeByProject :exec
WITH deleted_reviews AS (
    DELETE FROM research_issue_review WHERE workspace_id = $1 AND project_id = $2
), deleted_issue_follows AS (
    DELETE FROM issue_progress_follow WHERE workspace_id = $1 AND project_id = $2
), deleted_issue_milestones AS (
    DELETE FROM issue_progress_milestone WHERE workspace_id = $1 AND project_id = $2
), deleted_node_references AS (
    DELETE FROM proposition_node_reference WHERE workspace_id = $1 AND project_id = $2
), deleted_proofs AS (
    DELETE FROM proposition_proof WHERE workspace_id = $1 AND project_id = $2
), deleted_project_report AS (
    DELETE FROM project_report WHERE project_report.workspace_id = $1 AND project_report.project_id = $2
), deleted_project_report_schedule AS (
    DELETE FROM project_report_schedule WHERE project_report_schedule.workspace_id = $1 AND project_report_schedule.project_id = $2
), deleted_runs AS (
    DELETE FROM proposition_node_runs WHERE proposition_node_runs.workspace_id = $1 AND proposition_node_runs.project_id = $2
), deleted_messages AS (
    DELETE FROM node_messages WHERE node_messages.workspace_id = $1 AND node_messages.project_id = $2
), deleted_gates AS (
    DELETE FROM logic_gates WHERE logic_gates.workspace_id = $1 AND logic_gates.project_id = $2
), deleted_redirects AS (
    DELETE FROM proposition_node_redirects WHERE proposition_node_redirects.workspace_id = $1 AND proposition_node_redirects.project_id = $2
)
DELETE FROM proposition_nodes WHERE proposition_nodes.workspace_id = $1 AND proposition_nodes.project_id = $2;

-- name: DeletePropositionTreesByWorkspace :exec
WITH deleted_reviews AS (
    DELETE FROM research_issue_review WHERE workspace_id = $1
), deleted_issue_follows AS (
    DELETE FROM issue_progress_follow WHERE workspace_id = $1
), deleted_issue_milestones AS (
    DELETE FROM issue_progress_milestone WHERE workspace_id = $1
), deleted_node_references AS (
    DELETE FROM proposition_node_reference WHERE workspace_id = $1
), deleted_proofs AS (
    DELETE FROM proposition_proof WHERE workspace_id = $1
), deleted_project_report AS (
    DELETE FROM project_report WHERE project_report.workspace_id = $1
), deleted_project_report_schedule AS (
    DELETE FROM project_report_schedule WHERE project_report_schedule.workspace_id = $1
), deleted_runs AS (
    DELETE FROM proposition_node_runs WHERE proposition_node_runs.workspace_id = $1
), deleted_messages AS (
    DELETE FROM node_messages WHERE node_messages.workspace_id = $1
), deleted_gates AS (
    DELETE FROM logic_gates WHERE logic_gates.workspace_id = $1
), deleted_redirects AS (
    DELETE FROM proposition_node_redirects WHERE proposition_node_redirects.workspace_id = $1
)
DELETE FROM proposition_nodes WHERE proposition_nodes.workspace_id = $1;

-- name: PropositionParentHandledSince :one
-- Called under the tree lock after the child notice commits. A concurrent
-- launch can already have picked it up in opening history.
SELECT EXISTS (
    SELECT 1 FROM proposition_node_runs b JOIN agent_task_queue t ON t.id = b.task_id
    WHERE b.workspace_id = @workspace_id AND b.project_id = @project_id AND b.node_id = @node_id
      AND (t.status IN ('running', 'dispatched', 'waiting_local_directory', 'queued', 'deferred')
           OR b.created_at >= @notice_at::timestamptz)
) AS handled;

-- name: QueuePropositionChildConclusion :execrows
-- A live parent receives the same notice reserved for its next startup.
-- Never target the Main Agent or other active nodes.
INSERT INTO task_intervention (workspace_id, task_id, issue_id, agent_id, session_id,
                               actor_type, actor_id, kind, content, proposition_message_id, created_at)
SELECT n.workspace_id, t.id, t.issue_id, t.agent_id, t.session_id,
       'system', '00000000-0000-0000-0000-000000000000'::uuid, 'input', @content, @message_id, clock_timestamp()
FROM proposition_nodes n
LEFT JOIN issue i ON i.id = n.issue_id AND i.workspace_id = n.workspace_id AND i.project_id = n.project_id
JOIN agent_task_queue t ON t.chat_session_id IS NULL AND (
    EXISTS (SELECT 1 FROM proposition_node_runs b WHERE b.task_id = t.id AND b.workspace_id = n.workspace_id
        AND b.project_id = n.project_id AND b.node_id = n.id)
    OR (t.issue_id = i.id AND i.assignee_type = 'agent' AND t.agent_id = i.assignee_id
        AND COALESCE(t.context->>'proposition_node_run', 'false') = 'false')
)
JOIN agent a ON a.id = t.agent_id AND a.workspace_id = n.workspace_id AND a.archived_at IS NULL
WHERE n.workspace_id = @workspace_id AND n.project_id = @project_id AND n.id = @node_id
  AND t.status IN ('running', 'dispatched', 'waiting_local_directory', 'queued', 'deferred')
ORDER BY array_position(ARRAY['running', 'waiting_local_directory', 'dispatched', 'queued', 'deferred'], t.status::text),
         t.created_at DESC, t.id DESC
LIMIT 1
FOR SHARE OF t;

-- name: QueuePropositionSteer :many
-- A node receives input through its registered run, including before claim.
WITH project_scope AS (
    SELECT * FROM project p WHERE p.workspace_id = @workspace_id AND p.id = @project_id
), recipients AS (
    SELECT n.workspace_id, t.id, t.issue_id, t.agent_id, t.session_id
    FROM project_scope p
    JOIN proposition_nodes n ON n.workspace_id = p.workspace_id AND n.project_id = p.id
    JOIN LATERAL (
        SELECT t.id, t.issue_id, t.agent_id, t.session_id
        FROM proposition_node_runs b
        JOIN agent_task_queue t ON t.id = b.task_id
        WHERE b.workspace_id = n.workspace_id AND b.project_id = n.project_id AND b.node_id = n.id
          AND t.chat_session_id IS NULL AND t.status IN ('running', 'dispatched', 'waiting_local_directory', 'queued', 'deferred')
          -- Only the current assignee receives direct questions. A closed
          -- node can continue a chat, never an old research run or global steer.
          AND (n.status IN ('pending','running') OR (
              n.id = sqlc.narg('node_id')::uuid AND t.context->>'proposition_node_question' = 'true'
          ))
          AND (sqlc.narg('node_id')::uuid IS NULL OR EXISTS (
              SELECT 1 FROM issue i WHERE i.workspace_id = n.workspace_id AND i.project_id = n.project_id
                AND i.id = n.issue_id AND i.id = t.issue_id
                AND i.assignee_type = 'agent' AND i.assignee_id = t.agent_id
          ))
        ORDER BY array_position(ARRAY['running', 'waiting_local_directory', 'dispatched', 'queued', 'deferred'], t.status::text),
                 t.created_at DESC, t.id DESC
        LIMIT 1
    ) t ON true
    WHERE n.id = sqlc.narg('node_id')::uuid OR (sqlc.narg('node_id')::uuid IS NULL AND n.is_active_front)
    UNION ALL
    SELECT p.workspace_id, t.id, t.issue_id, t.agent_id, t.session_id
    FROM project_scope p
    JOIN LATERAL (
        SELECT t.id, t.issue_id, t.agent_id, t.session_id
        FROM agent_task_queue t
        WHERE t.issue_id = p.manager_issue_id AND t.agent_id = p.manager_agent_id
          AND t.chat_session_id IS NULL AND t.status IN ('running', 'dispatched', 'waiting_local_directory', 'queued', 'deferred')
          AND COALESCE(t.context->>'proposition_node_run', 'false') = 'false'
        ORDER BY array_position(ARRAY['running', 'waiting_local_directory', 'dispatched', 'queued', 'deferred'], t.status::text),
                 t.created_at DESC, t.id DESC
        LIMIT 1
    ) t ON true
    WHERE sqlc.narg('node_id')::uuid IS NULL
)
INSERT INTO task_intervention (workspace_id, task_id, issue_id, agent_id, session_id,
                               actor_type, actor_id, kind, content, proposition_message_id, created_at)
SELECT r.workspace_id, r.id, r.issue_id, r.agent_id, r.session_id, 'member', @actor_id, 'input', @content, @message_id, clock_timestamp()
FROM recipients r
JOIN agent a ON a.id = r.agent_id AND a.workspace_id = r.workspace_id AND a.archived_at IS NULL
WHERE a.owner_id = @actor_id OR (
    a.permission_mode = 'public_to' AND EXISTS (
        SELECT 1 FROM agent_invocation_target ait WHERE ait.agent_id = a.id
          AND (ait.target_type = 'workspace' OR (ait.target_type = 'member' AND ait.target_id = @actor_id))
    )
)
RETURNING task_id, issue_id, agent_id;

-- name: QueuePropositionManagerOpening :exec
-- The new manager task is still private to this transaction. Attach the
-- question as an opening input without steering the Front a second time.
INSERT INTO task_intervention (workspace_id, task_id, issue_id, agent_id,
                              actor_type, actor_id, kind, content, proposition_message_id, created_at)
VALUES (@workspace_id, @task_id, @issue_id, @agent_id, 'member', @actor_id,
        'input', @content, @message_id, clock_timestamp());

-- name: GetPropositionTaskScope :one
-- Lock workspace before project: retry inserts also take a workspace lock,
-- which conflicts with workspace deletion. The caller holds a transaction.
WITH target AS MATERIALIZED (
    SELECT w.id AS workspace_id, p.id AS project_id, b.node_id, i.id AS issue_id, t.agent_id
    FROM agent_task_queue t
    JOIN agent a ON a.id = t.agent_id AND a.archived_at IS NULL
    JOIN workspace w ON w.id = a.workspace_id
    LEFT JOIN proposition_node_runs b ON b.task_id = t.id AND b.workspace_id = a.workspace_id
    LEFT JOIN issue i ON b.task_id IS NULL AND i.id = t.issue_id AND i.workspace_id = a.workspace_id
      AND COALESCE(t.context->>'proposition_node_run', 'false') = 'false'
    JOIN project p ON p.id = COALESCE(b.project_id, i.project_id) AND p.workspace_id = a.workspace_id
    WHERE t.id = @task_id AND t.chat_session_id IS NULL
    FOR KEY SHARE OF w
)
SELECT p.workspace_id, p.id AS project_id, target.node_id
FROM target JOIN project p ON p.id = target.project_id AND p.workspace_id = target.workspace_id
WHERE target.node_id IS NOT NULL OR (p.manager_issue_id = target.issue_id AND p.manager_agent_id = target.agent_id)
FOR SHARE OF p;

-- name: GetResearchNodeForIssue :one
-- This binding supplies issue context, not delivery or retry ownership.
SELECT node_id::uuid AS id, (binding = 'direct')::boolean AS direct, binding::text AS binding
FROM research_issue_binding
WHERE workspace_id = @workspace_id AND project_id = @project_id AND issue_id = @issue_id
  AND binding <> 'manager';

-- name: ListResearchIssueContext :many
-- An issue comment can commit before its trigger task is enqueued. Bound
-- history at dispatch and exclude inputs still owned by any active issue turn.
SELECT c.id, c.parent_id, c.author_type, c.author_id, left(c.content, 500)::text AS content
FROM comment c
JOIN agent a ON a.id = @agent_id AND a.workspace_id = c.workspace_id AND a.archived_at IS NULL
LEFT JOIN agent_task_queue source ON c.author_type = 'agent' AND source.id = c.source_task_id AND source.agent_id = c.author_id
CROSS JOIN LATERAL (
    SELECT CASE WHEN c.author_type = 'member' THEN c.author_id ELSE source.originator_user_id END AS user_id
) actor
WHERE c.workspace_id = @workspace_id AND c.issue_id = @issue_id
  AND c.created_at <= @dispatched_at AND c.updated_at <= @dispatched_at
  AND c.type = 'comment' AND c.author_type IN ('member', 'agent')
  AND ((c.author_type = 'agent' AND c.author_id = a.id) OR a.owner_id = actor.user_id OR (
      a.permission_mode = 'public_to' AND EXISTS (
          SELECT 1 FROM member wm WHERE wm.workspace_id = c.workspace_id AND wm.user_id = actor.user_id
      ) AND EXISTS (
          SELECT 1 FROM agent_invocation_target ait WHERE ait.agent_id = a.id
            AND (ait.target_type = 'workspace' OR (ait.target_type = 'member' AND ait.target_id = actor.user_id))
      )
  ))
  AND NOT EXISTS (
      SELECT 1 FROM agent_task_queue active
      WHERE active.issue_id = c.issue_id AND active.agent_id = a.id
        AND active.status IN ('queued', 'dispatched', 'waiting_local_directory', 'running', 'deferred')
        AND (active.trigger_comment_id = c.id OR c.id = ANY(active.coalesced_comment_ids))
  )
ORDER BY c.created_at DESC, c.id DESC
LIMIT @excerpt_limit::integer;

-- name: ListPropositionTaskHistory :many
-- Pending inputs have their own startup or live delivery path. A failed or
-- expired row does not hide the underlying scoped history.
SELECT m.id, m.role, CASE
    WHEN m.node_id IS NULL AND m.source_node_id IS NOT NULL AND m.synced_to_main
         AND starts_with(m.tag, 'synced_result:')
    THEN 'Synced from node ' || m.source_node_id::text || E'\n' || left(m.content, 500)
    ELSE left(m.content, 500)
END::text AS content
FROM node_messages m
JOIN agent a ON a.id = @agent_id AND a.workspace_id = m.workspace_id AND a.archived_at IS NULL
JOIN project p ON p.workspace_id = m.workspace_id AND p.id = m.project_id AND p.mode = 'research'
WHERE m.workspace_id = @workspace_id AND m.project_id = @project_id
  AND (m.node_id = sqlc.narg('node_id')::uuid OR (m.node_id IS NULL AND sqlc.narg('node_id')::uuid IS NULL))
  AND (m.tag = 'run_reply'
       OR (m.node_id IS NOT NULL AND m.role = 'system' AND m.tag = 'child_conclusion')
       OR (m.node_id IS NULL AND m.role = 'system' AND starts_with(m.tag, 'prune_proposal:'))
       OR a.owner_id = m.actor_user_id OR (
      a.permission_mode = 'public_to' AND EXISTS (
          SELECT 1 FROM member wm WHERE wm.workspace_id = m.workspace_id AND wm.user_id = m.actor_user_id
      ) AND EXISTS (
          SELECT 1 FROM agent_invocation_target ait WHERE ait.agent_id = a.id
            AND (ait.target_type = 'workspace' OR (ait.target_type = 'member' AND ait.target_id = m.actor_user_id))
      )
  ))
  AND NOT EXISTS (
      SELECT 1 FROM task_intervention v
      WHERE v.task_id = @task_id AND v.proposition_message_id = m.id
        AND v.status IN ('pending', 'delivered')
  )
ORDER BY COALESCE(m.share_confirmed_at, m.created_at) DESC, m.id DESC
LIMIT @excerpt_limit::integer;

-- name: RegisterPropositionNodeRun :exec
INSERT INTO proposition_node_runs (workspace_id, project_id, node_id, task_id)
VALUES ($1, $2, $3, $4);

-- name: PropositionQuestionStillAssigned :one
-- No row for an ordinary research run. A chat retry must still belong to
-- the same agent on the directly linked issue, regardless of verdict.
SELECT EXISTS (
    SELECT 1 FROM proposition_node_runs b
    JOIN proposition_nodes n ON n.workspace_id = b.workspace_id AND n.project_id = b.project_id AND n.id = b.node_id
    JOIN issue i ON i.workspace_id = n.workspace_id AND i.project_id = n.project_id AND i.id = n.issue_id
    JOIN project p ON p.workspace_id = n.workspace_id AND p.id = n.project_id AND p.mode = 'research'
    WHERE b.workspace_id = @workspace_id AND b.task_id = t.id
      AND i.id = t.issue_id AND i.assignee_type = 'agent' AND i.assignee_id = t.agent_id
    FOR SHARE OF i
)::boolean AS assigned
FROM agent_task_queue t WHERE t.id = @task_id AND t.context->>'proposition_node_question' = 'true';

-- name: PropositionNodeRunIsOpen :one
-- Callers hold the tree lock. An independent SUBSET ends the
-- open-ancestry check. The target itself must always be open.
WITH RECURSIVE ancestry AS (
    SELECT root.id, root.parent_node_id, root.status, root.relation_type FROM proposition_nodes root
    WHERE root.workspace_id = @workspace_id AND root.project_id = @project_id AND root.id = @node_id
    UNION ALL
    SELECT n.id, n.parent_node_id, n.status, n.relation_type
    FROM proposition_nodes n JOIN ancestry a ON a.parent_node_id = n.id
    WHERE n.workspace_id = @workspace_id AND n.project_id = @project_id
      AND a.relation_type <> 'SUBSET'
)
SELECT (COALESCE(bool_and(status IN ('pending', 'running')), false) AND EXISTS (
    SELECT 1 FROM project p WHERE p.workspace_id = @workspace_id AND p.id = @project_id AND p.mode = 'research'
))::boolean AS is_open FROM ancestry;

-- name: ReservePropositionOpeningInputs :many
WITH reserved AS (
    UPDATE task_intervention
    SET opening_prompt = true
    WHERE task_id = @task_id AND status = 'pending' AND proposition_message_id IS NOT NULL
    RETURNING actor_type, content, proposition_message_id, created_at, id
)
SELECT actor_type, content, proposition_message_id FROM reserved ORDER BY created_at, id;

-- name: ListPropositionOpeningInputs :many
SELECT actor_type, content, proposition_message_id FROM task_intervention
WHERE task_id = $1 AND status = 'pending' AND opening_prompt
ORDER BY created_at, id;

-- name: HasPropositionMemberInput :one
-- An issue activation remains in the management log unless a member also
-- addressed the running manager in Main Agent. System notices are not chat.
SELECT EXISTS (
    SELECT 1 FROM task_intervention
    WHERE workspace_id = @workspace_id AND task_id = @task_id
      AND actor_type = 'member' AND proposition_message_id IS NOT NULL
      AND status = 'delivered'
);

-- name: DeliverPropositionOpeningInputs :exec
UPDATE task_intervention
SET status = 'delivered', delivered_at = clock_timestamp()
WHERE task_id = $1 AND status = 'pending' AND opening_prompt;

-- name: CopyPendingPropositionInputsToRetry :exec
-- Preserve the original audit rows; the retry has its own delivery record.
INSERT INTO task_intervention (workspace_id, task_id, issue_id, agent_id,
                               actor_type, actor_id, kind, content, proposition_message_id, created_at)
SELECT workspace_id, @child_task_id, issue_id, agent_id, actor_type, actor_id,
       kind, content, proposition_message_id, created_at
FROM task_intervention
WHERE task_intervention.task_id = @parent_task_id AND proposition_message_id IS NOT NULL
  AND (status = 'pending' OR (status = 'expired' AND error = 'run ended before delivery'));

-- name: GetPropositionNodeRunNodeID :one
SELECT node_id FROM proposition_node_runs WHERE task_id = $1;

-- name: IsPropositionNodeRun :one
-- The task keeps its classification even after its live binding is removed.
SELECT EXISTS (SELECT 1 FROM agent_task_queue t WHERE t.id = $1 AND t.context->>'proposition_node_run' = 'true');

-- name: GetOrdinaryIssueTaskRerunSource :one
SELECT t.* FROM agent_task_queue t
WHERE t.id = $1 AND COALESCE(t.context->>'proposition_node_run', 'false') = 'false';

-- name: LockPersonalResearchOwner :one
-- A running task may delegate locally in a single-owner workspace. Lock
-- both bindings until the launch commits, even across different providers.
SELECT m.user_id
FROM member m
JOIN agent caller ON caller.workspace_id = m.workspace_id AND caller.owner_id = m.user_id
JOIN agent_task_queue t ON t.agent_id = caller.id AND t.runtime_id = caller.runtime_id
JOIN agent_runtime src ON src.id = t.runtime_id AND src.workspace_id = m.workspace_id AND src.owner_id = m.user_id
JOIN agent_runtime dst ON dst.workspace_id = m.workspace_id AND dst.owner_id = m.user_id AND dst.daemon_id = src.daemon_id
WHERE m.workspace_id = @workspace_id AND m.user_id = @owner_id AND m.role = 'owner'
  AND NOT EXISTS (SELECT 1 FROM member other WHERE other.workspace_id = m.workspace_id AND other.user_id <> m.user_id)
  AND caller.id = @caller_id AND caller.archived_at IS NULL AND caller.kind = 'user'
  AND t.id = @task_id AND t.status = 'running' AND t.originator_user_id IS NULL
  AND (t.accountable_user_id IS NULL OR t.accountable_user_id = m.user_id)
  AND src.runtime_mode = 'local' AND dst.runtime_mode = 'local'
  AND src.daemon_id = @daemon_id::text AND dst.id = @runtime_id
FOR SHARE OF m, caller, t, src, dst;

-- name: LockPropositionLaunchTarget :one
SELECT i.id FROM issue i JOIN agent a ON a.id = i.assignee_id AND a.workspace_id = i.workspace_id
WHERE i.id = @issue_id AND i.workspace_id = @workspace_id AND i.project_id = @project_id
  AND i.assignee_type = 'agent' AND a.id = @agent_id AND a.runtime_id = @runtime_id
  AND a.owner_id = @owner_id AND a.archived_at IS NULL AND a.kind = 'user'
  AND (sqlc.arg('is_agent')::boolean OR EXISTS (
      SELECT 1 FROM member m WHERE m.workspace_id = i.workspace_id AND m.user_id = sqlc.narg('invoker_id')
  ))
  AND (a.owner_id = sqlc.narg('invoker_id') OR (a.permission_mode = 'public_to' AND EXISTS (
      SELECT 1 FROM agent_invocation_target ait WHERE ait.agent_id = a.id
        AND (ait.target_type = 'workspace' OR (ait.target_type = 'member' AND ait.target_id = sqlc.narg('invoker_id')))
  )))
FOR SHARE OF i, a;
-- name: ConcludePropositionNode :one
-- Conclude or prune a node only while it is still open. The status guard is the
-- optimistic lock against a pruned run reporting its conclusion late.
UPDATE proposition_nodes
SET status = $4, updated_at = clock_timestamp(), last_active_at = clock_timestamp()
WHERE workspace_id = $1 AND project_id = $2 AND id = $3 AND status IN ('pending', 'running')
RETURNING *;

-- name: ReopenPropositionNode :one
-- Keep progress on pruned nodes, which never reached a verdict.
UPDATE proposition_nodes
SET status = 'running', progress_done = CASE WHEN status = 'pruned' THEN progress_done ELSE 0 END, wait_tag = '',
    is_active_front = false, is_critical = false,
    updated_at = clock_timestamp(), last_active_at = clock_timestamp()
WHERE workspace_id = $1 AND project_id = $2 AND id = $3 AND status IN ('proved', 'refuted', 'pruned')
RETURNING *;

-- name: UpdateLogicGateStatus :one
UPDATE logic_gates
SET status = $4, updated_at = clock_timestamp()
WHERE workspace_id = $1 AND project_id = $2 AND id = $3
RETURNING *;

-- name: CancelPrunedPropositionNodeRuns :many
-- Cancels research work, preserving direct questions, inside the gate
-- evaluation transaction, so pruning and cancellation commit together. Mirrors
-- CancelAgentTaskWithReason. Bound runs are issue tasks, never chat turns, so
-- no chat session lock precedes the task rows.
UPDATE agent_task_queue atq
SET status = 'cancelled',
    completed_at = now(),
    error = sqlc.arg('error'),
    failure_reason = sqlc.arg('failure_reason'),
    prepare_lease_expires_at = NULL
FROM proposition_node_runs pnr
WHERE pnr.task_id = atq.id
  AND pnr.workspace_id = sqlc.arg('workspace_id') AND pnr.project_id = sqlc.arg('project_id')
  AND pnr.node_id = ANY(sqlc.arg('node_ids')::uuid[])
  AND atq.context->>'proposition_node_question' IS DISTINCT FROM 'true'
  AND atq.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
RETURNING atq.*;

-- name: ListPruneCancelledPropositionRuns :many
-- Runs that gate evaluation cancelled in this project, newest first: the
-- recovery set a retried conclusion re-signals when the first attempt's
-- post-commit hints were lost (crash, restart, or a dropped daemon socket).
SELECT atq.*
FROM proposition_node_runs pnr
JOIN agent_task_queue atq ON atq.id = pnr.task_id
JOIN proposition_nodes pn ON pn.id = pnr.node_id AND pn.workspace_id = pnr.workspace_id AND pn.project_id = pnr.project_id
WHERE pnr.workspace_id = $1 AND pnr.project_id = $2
  AND pn.status = 'pruned'
  AND atq.status = 'cancelled' AND atq.failure_reason = sqlc.arg('failure_reason')
  AND atq.completed_at > now() - sqlc.arg('within')::interval
ORDER BY atq.completed_at DESC, atq.id
LIMIT 500;

-- name: ListPropositionFrontRuns :many
-- The unfinished runs of a project's nodes, each with its own latest activity:
-- the run's creation, claim, or start, or its last heartbeat
-- (proposition_node_runs.last_active_at). A heartbeat never counts for a
-- different run of the same node.
SELECT pnr.node_id, t.id AS task_id, t.agent_id, t.status AS task_status,
       GREATEST(pnr.last_active_at, t.created_at, t.dispatched_at, t.started_at)::timestamptz AS last_active_at,
       false::boolean AS issue_run
FROM proposition_node_runs pnr
JOIN agent_task_queue t ON t.id = pnr.task_id
WHERE pnr.workspace_id = $1 AND pnr.project_id = $2
  AND t.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
UNION ALL
-- A run launched from an issue contributes activity without acquiring the
-- delivery, cancellation or retry semantics of a Tree-launched run.
SELECT b.node_id, t.id, t.agent_id, t.status,
       GREATEST(t.created_at, t.dispatched_at, t.started_at, (
           SELECT m.created_at FROM task_message m WHERE m.task_id = t.id
           ORDER BY m.seq DESC LIMIT 1
       ))::timestamptz, true::boolean
FROM research_issue_binding b
JOIN agent_task_queue t ON t.issue_id = b.issue_id
WHERE b.workspace_id = $1 AND b.project_id = $2 AND b.binding <> 'manager'
  AND t.chat_session_id IS NULL AND t.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
  AND NOT EXISTS (SELECT 1 FROM proposition_node_runs r WHERE r.task_id = t.id)
ORDER BY 1, 2;

-- name: ListResearchComputeOwnerNodes :many
-- The node each compute job owner issue works on, with the same binding an
-- issue-launched run uses. The project manager's issue owns no node.
SELECT b.project_id, b.issue_id, b.node_id
FROM research_issue_binding b
WHERE b.workspace_id = @workspace_id AND b.issue_id = ANY(@issue_ids::uuid[]) AND b.binding <> 'manager'
ORDER BY b.project_id, b.issue_id;

-- name: GetPropositionNodeRunScope :one
SELECT workspace_id, project_id, node_id FROM proposition_node_runs WHERE proposition_node_runs.task_id = $1
UNION ALL
SELECT b.workspace_id, b.project_id, b.node_id
FROM agent_task_queue t JOIN research_issue_binding b ON b.issue_id = t.issue_id
WHERE t.id = $1 AND t.chat_session_id IS NULL AND b.binding <> 'manager'
  AND NOT EXISTS (SELECT 1 FROM proposition_node_runs r WHERE r.task_id = t.id);

-- name: TouchPropositionNodeRunActivity :exec
-- Records a heartbeat on the run that sent it, and on its node, while the run
-- is unfinished and the node is open. A callback from a run that already
-- finished, or for a node that closed, changes nothing.
--
-- Lock order: node, then task, the same order as gate evaluation, which
-- concludes or prunes the node before it cancels the node's runs. Taking the
-- task first deadlocked against a concurrent prune. The MATERIALIZED node CTE
-- runs before live_run can lock the task, since live_run filters on it. Each
-- lock re-checks its row after waiting, so a prune that commits first leaves
-- no open node, and a completion that commits first leaves no live run.
WITH node AS MATERIALIZED (
    SELECT n.id, n.workspace_id, n.project_id
    FROM proposition_node_runs pnr
    JOIN proposition_nodes n ON n.id = pnr.node_id AND n.workspace_id = pnr.workspace_id AND n.project_id = pnr.project_id
    WHERE pnr.task_id = $1 AND n.status IN ('pending', 'running')
    FOR NO KEY UPDATE OF n
), live_run AS MATERIALIZED (
    SELECT t.id FROM agent_task_queue t
    WHERE t.id = $1
      AND t.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
      AND EXISTS (SELECT 1 FROM node)
    FOR SHARE OF t
), run AS (
    UPDATE proposition_node_runs pnr
    SET last_active_at = clock_timestamp()
    FROM live_run, node
    WHERE pnr.task_id = live_run.id
      AND pnr.node_id = node.id AND pnr.workspace_id = node.workspace_id AND pnr.project_id = node.project_id
    RETURNING pnr.workspace_id, pnr.project_id, pnr.node_id, pnr.last_active_at
)
UPDATE proposition_nodes n
SET last_active_at = run.last_active_at
FROM run
WHERE n.id = run.node_id AND n.workspace_id = run.workspace_id AND n.project_id = run.project_id;

-- name: SetPropositionNodeRunProgress :one
-- Records an unfinished run's step report (step of total) as its node's
-- progress, with the heartbeat on the run and the node, while the node is
-- open. Returns no row when the run has finished or the node is closed, so a
-- late callback from a finished run cannot overwrite the progress of the run
-- that replaced it, and a callback racing a prune leaves the pruned node as
-- the prune left it. Locks node then task, as TouchPropositionNodeRunActivity
-- explains.
WITH node AS MATERIALIZED (
    SELECT n.id, n.workspace_id, n.project_id
    FROM proposition_node_runs pnr
    JOIN proposition_nodes n ON n.id = pnr.node_id AND n.workspace_id = pnr.workspace_id AND n.project_id = pnr.project_id
    WHERE pnr.task_id = sqlc.arg('task_id') AND n.status IN ('pending', 'running')
    FOR NO KEY UPDATE OF n
), live_run AS MATERIALIZED (
    SELECT t.id FROM agent_task_queue t
    WHERE t.id = sqlc.arg('task_id')
      AND t.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
      AND EXISTS (SELECT 1 FROM node)
    FOR SHARE OF t
), run AS (
    UPDATE proposition_node_runs pnr
    SET last_active_at = clock_timestamp()
    FROM live_run, node
    WHERE pnr.task_id = live_run.id
      AND pnr.node_id = node.id AND pnr.workspace_id = node.workspace_id AND pnr.project_id = node.project_id
    RETURNING pnr.workspace_id, pnr.project_id, pnr.node_id, pnr.last_active_at
)
UPDATE proposition_nodes n
SET last_active_at = run.last_active_at,
    progress_total = GREATEST(sqlc.arg('total')::int, 0),
    progress_done = LEAST(GREATEST(sqlc.arg('done')::int, 0), GREATEST(sqlc.arg('total')::int, 0))
FROM run
WHERE n.id = run.node_id AND n.workspace_id = run.workspace_id AND n.project_id = run.project_id
RETURNING n.*;

-- name: SetPropositionFrontFlags :exec
-- Stores the computed Active Front and critical path on the nodes, writing only
-- the rows whose flags change.
UPDATE proposition_nodes
SET is_active_front = (id = ANY(@front_ids::uuid[])),
    is_critical = (id = ANY(@critical_ids::uuid[]))
WHERE workspace_id = @workspace_id AND project_id = @project_id
  AND (is_active_front <> (id = ANY(@front_ids::uuid[])) OR is_critical <> (id = ANY(@critical_ids::uuid[])));

-- name: ListPropositionFrontProjects :many
-- Projects whose stored Front is not empty, to re-evaluate after a restart.
SELECT DISTINCT workspace_id, project_id FROM proposition_nodes WHERE is_active_front;
