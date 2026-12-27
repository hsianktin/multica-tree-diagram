-- name: ListPropositionReferences :many
SELECT source_node_id, target_node_id
FROM proposition_node_reference
WHERE workspace_id = $1 AND project_id = $2
ORDER BY source_node_id, target_node_id;

-- name: CreatePropositionReference :execrows
INSERT INTO proposition_node_reference (workspace_id, project_id, source_node_id, target_node_id)
VALUES ($1, $2, $3, $4)
ON CONFLICT DO NOTHING;

-- name: DeletePropositionReference :exec
DELETE FROM proposition_node_reference
WHERE workspace_id = $1 AND project_id = $2 AND source_node_id = $3 AND target_node_id = $4;

-- name: CopyMergedPropositionReferences :exec
INSERT INTO proposition_node_reference (workspace_id, project_id, source_node_id, target_node_id)
SELECT ref.workspace_id, ref.project_id,
       CASE WHEN ref.source_node_id = @retired_id::uuid THEN @survivor_id::uuid ELSE ref.source_node_id END,
       CASE WHEN ref.target_node_id = @retired_id::uuid THEN @survivor_id::uuid ELSE ref.target_node_id END
FROM proposition_node_reference AS ref
WHERE ref.workspace_id = $1 AND ref.project_id = $2
  AND (ref.source_node_id = @retired_id OR ref.target_node_id = @retired_id)
  AND ref.source_node_id <> @survivor_id AND ref.target_node_id <> @survivor_id
ON CONFLICT DO NOTHING;

-- name: DeleteReferencesForPropositionNode :exec
DELETE FROM proposition_node_reference
WHERE workspace_id = $1 AND project_id = $2
  AND (source_node_id = @node_id OR target_node_id = @node_id);
