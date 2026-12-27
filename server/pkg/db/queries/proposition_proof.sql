-- name: ListPropositionProofs :many
SELECT node_id, revision, review
FROM proposition_proof
WHERE workspace_id = $1 AND project_id = $2;

-- name: SavePropositionProof :exec
INSERT INTO proposition_proof (workspace_id, project_id, node_id, review)
VALUES ($1, $2, $3, $4)
ON CONFLICT (workspace_id, project_id, node_id) DO UPDATE
SET review = EXCLUDED.review, revision = proposition_proof.revision + 1;
