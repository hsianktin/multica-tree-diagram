-- Tree reorganization (move, merge, demote). Every query runs under the
-- project tree write lock taken by beginPropositionTx.

-- name: GetPropositionNodeRedirect :one
SELECT * FROM proposition_node_redirects
WHERE workspace_id = @workspace_id AND project_id = @project_id AND node_id = @node_id;

-- name: ListPropositionNodeRedirects :many
-- Each retired id with the live node it resolves to now. A chain of merges
-- (A into B, then B into C) resolves A to C. A chain whose end is no longer
-- a live node resolves to NULL; the snapshot still names the retired node.
WITH RECURSIVE chain AS (
    SELECT r.node_id, r.target_id AS current_id, ARRAY[r.node_id] AS path
    FROM proposition_node_redirects r
    WHERE r.workspace_id = @workspace_id AND r.project_id = @project_id
    UNION ALL
    SELECT chain.node_id, next.target_id, chain.path || next.node_id
    FROM chain
    JOIN proposition_node_redirects next ON next.workspace_id = @workspace_id
        AND next.project_id = @project_id AND next.node_id = chain.current_id
    WHERE NOT next.node_id = ANY(chain.path)
)
SELECT r.node_id, r.target_id, r.action, r.issue_id, r.created_at,
       (r.snapshot->>'title')::text AS title,
       (SELECT live.id FROM chain c
        JOIN proposition_nodes live ON live.workspace_id = r.workspace_id
            AND live.project_id = r.project_id AND live.id = c.current_id
        WHERE c.node_id = r.node_id LIMIT 1)::uuid AS resolved_id
FROM proposition_node_redirects r
WHERE r.workspace_id = @workspace_id AND r.project_id = @project_id
ORDER BY r.created_at, r.node_id;

-- name: CountPropositionNodeActiveWork :one
-- Work that would lose its node if the node left the tree: unfinished runs
-- bound to it (research runs and node chats) and unfinished tasks on its
-- directly linked issue.
SELECT (
    (SELECT count(*) FROM proposition_node_runs b JOIN agent_task_queue t ON t.id = b.task_id
     WHERE b.workspace_id = @workspace_id AND b.project_id = @project_id AND b.node_id = @node_id
       AND t.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred'))
    + (SELECT count(*) FROM proposition_nodes n JOIN agent_task_queue t ON t.issue_id = n.issue_id
       WHERE n.workspace_id = @workspace_id AND n.project_id = @project_id AND n.id = @node_id
         AND t.chat_session_id IS NULL
         AND t.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred'))
)::bigint AS active;

-- name: CountPropositionPendingReviews :one
-- A pending review is delivered to the reviewer chosen by the node's current
-- parent. Changing the parent would strand it.
SELECT count(*)::bigint FROM proposition_node_runs
WHERE workspace_id = @workspace_id AND project_id = @project_id
  AND node_id = ANY(@node_ids::uuid[]) AND review_comment_id IS NOT NULL;

-- name: ReparentPropositionNode :one
UPDATE proposition_nodes
SET parent_node_id = @parent_node_id, gate_id = @gate_id, relation_type = @relation_type,
    updated_at = clock_timestamp()
WHERE workspace_id = @workspace_id AND project_id = @project_id AND id = @id AND parent_node_id IS NOT NULL
RETURNING *;

-- name: DeleteEmptyLogicGates :exec
-- Gates of a retired node. Their members have moved to the target's gates.
DELETE FROM logic_gates g
WHERE g.workspace_id = @workspace_id AND g.project_id = @project_id AND g.parent_node_id = @parent_node_id
  AND NOT EXISTS (SELECT 1 FROM proposition_nodes n WHERE n.workspace_id = g.workspace_id
      AND n.project_id = g.project_id AND n.gate_id = g.id);

-- name: TransferPropositionNodeHistory :exec
-- Node chat, run bindings and telemetry move to the absorbing node. A
-- verdict's evidence keeps its text but is retagged, so the absorbing node's
-- reports never present the retired node's evidence as its own verdict.
WITH messages AS (
    UPDATE node_messages m
    SET node_id = @target_id,
        tag = CASE WHEN m.tag IN ('conclusion_evidence', 'reopened') THEN 'retired_' || m.tag ELSE m.tag END
    WHERE m.workspace_id = @workspace_id AND m.project_id = @project_id AND m.node_id = @node_id
), runs AS (
    UPDATE proposition_node_runs b SET node_id = @target_id
    WHERE b.workspace_id = @workspace_id AND b.project_id = @project_id AND b.node_id = @node_id
), telemetry AS (
    UPDATE run_telemetry_spans s SET node_id = @target_id
    WHERE s.workspace_id = @workspace_id AND s.project_id = @project_id AND s.node_id = @node_id
)
UPDATE consensus_entities c
SET source_node_id = CASE WHEN c.source_node_id = @node_id THEN @target_id::uuid ELSE c.source_node_id END,
    cited_node_ids = ARRAY(
        SELECT u.x FROM unnest(array_replace(c.cited_node_ids, @node_id::uuid, @target_id::uuid)) WITH ORDINALITY AS u(x, i)
        GROUP BY u.x ORDER BY min(u.i)
    ),
    updated_at = clock_timestamp()
WHERE c.workspace_id = @workspace_id AND c.project_id = @project_id
  AND (c.source_node_id = @node_id OR @node_id::uuid = ANY(c.cited_node_ids));

-- name: RetirePropositionNode :one
-- Removes the node from the live tree, keeping its full row as the redirect's
-- snapshot so the old id still resolves.
WITH retired AS (
    DELETE FROM proposition_nodes n
    WHERE n.workspace_id = @workspace_id AND n.project_id = @project_id AND n.id = @node_id
      AND n.parent_node_id IS NOT NULL
    RETURNING n.*
), deleted_proof AS (
    DELETE FROM proposition_proof p USING retired r
    WHERE p.workspace_id = r.workspace_id AND p.project_id = r.project_id AND p.node_id = r.id
)
INSERT INTO proposition_node_redirects (workspace_id, project_id, node_id, target_id, action, issue_id, snapshot, actor_type, actor_id)
SELECT retired.workspace_id, retired.project_id, retired.id, @target_id, @action, sqlc.narg('issue_id'),
       to_jsonb(retired), @actor_type, sqlc.narg('actor_id')
FROM retired
RETURNING *;

-- name: LinkPropositionIssueOnMerge :one
UPDATE proposition_nodes SET issue_id = @issue_id, updated_at = clock_timestamp()
WHERE workspace_id = @workspace_id AND project_id = @project_id AND id = @id AND issue_id IS NULL
RETURNING *;

-- name: IsIssueAncestorOrSelf :one
-- Whether @ancestor_id is @issue_id or one of its parents.
WITH RECURSIVE chain AS (
    SELECT i.id, i.parent_issue_id, ARRAY[i.id] AS path FROM issue i
    WHERE i.workspace_id = @workspace_id AND i.id = @issue_id
    UNION ALL
    SELECT p.id, p.parent_issue_id, chain.path || p.id
    FROM chain JOIN issue p ON p.workspace_id = @workspace_id AND p.id = chain.parent_issue_id
    WHERE NOT p.id = ANY(chain.path)
)
SELECT EXISTS (SELECT 1 FROM chain WHERE chain.id = sqlc.arg(ancestor_id)::uuid)::boolean;

-- name: SetResearchIssueParent :one
-- Places an issue under the absorbing node's issue. Status, assignee and
-- history are untouched; stage is relative to the old parent, so it resets.
UPDATE issue
SET parent_issue_id = @parent_issue_id, stage = NULL, revision = revision + 1,
    last_activity_at = GREATEST(COALESCE(last_activity_at, updated_at), now()), updated_at = now()
WHERE workspace_id = @workspace_id AND id = @id AND parent_issue_id IS DISTINCT FROM @parent_issue_id
RETURNING *;
