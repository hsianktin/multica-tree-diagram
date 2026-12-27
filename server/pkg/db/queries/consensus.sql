-- name: CountConsensusLinkNodes :one
SELECT count(*) FROM proposition_nodes
WHERE workspace_id = $1 AND project_id = $2 AND id = ANY(sqlc.arg('node_ids')::uuid[]);

-- name: ListConsensusEntities :many
SELECT id, workspace_id, project_id, entity_type, title, summary, status,
    source_node_id, cited_node_ids, created_at, updated_at
FROM consensus_entities
WHERE workspace_id = $1 AND project_id = $2
ORDER BY created_at, id;

-- name: GetConsensusEntity :one
SELECT id, workspace_id, project_id, entity_type, title, summary, status,
    source_node_id, cited_node_ids, created_at, updated_at
FROM consensus_entities
WHERE workspace_id = $1 AND project_id = $2 AND id = $3;

-- name: CreateConsensusEntity :one
INSERT INTO consensus_entities (workspace_id, project_id, entity_type, title, summary, source_node_id, cited_node_ids, embedding)
VALUES ($1, $2, $3, $4, $5, $6, $7, sqlc.narg('embedding')::text::vector(1536))
RETURNING id;

-- name: UpdateConsensusEntity :execrows
UPDATE consensus_entities
SET entity_type = sqlc.arg('entity_type'), title = sqlc.arg('title'), summary = sqlc.arg('summary'),
    source_node_id = sqlc.narg('source_node_id'), cited_node_ids = sqlc.arg('cited_node_ids'),
    embedding = CASE
        WHEN sqlc.narg('embedding')::text IS NOT NULL THEN sqlc.narg('embedding')::text::vector(1536)
        WHEN title = sqlc.arg('title') AND summary = sqlc.arg('summary') THEN embedding
        ELSE NULL
    END,
    updated_at = clock_timestamp()
WHERE workspace_id = sqlc.arg('workspace_id') AND project_id = sqlc.arg('project_id') AND id = sqlc.arg('id');

-- name: UpdateConsensusNodeLinks :execrows
UPDATE consensus_entities
SET source_node_id = sqlc.narg('source_node_id'), cited_node_ids = sqlc.arg('cited_node_ids'),
    updated_at = clock_timestamp()
WHERE workspace_id = sqlc.arg('workspace_id') AND project_id = sqlc.arg('project_id') AND id = sqlc.arg('id');

-- name: SearchConsensusEntities :many
SELECT id, workspace_id, project_id, entity_type, title, summary, status,
    source_node_id, cited_node_ids, created_at, updated_at,
    (1 - (embedding <=> (sqlc.arg('embedding')::text::vector(1536))))::double precision AS similarity
FROM consensus_entities
WHERE workspace_id = sqlc.arg('workspace_id') AND project_id = sqlc.arg('project_id')
  AND embedding IS NOT NULL
  AND (sqlc.narg('entity_type')::text IS NULL OR entity_type = sqlc.narg('entity_type'))
  AND (sqlc.narg('status')::text IS NULL OR status = sqlc.narg('status'))
ORDER BY similarity DESC, id
LIMIT sqlc.arg('result_limit')::integer;

-- name: ListConsensusEdges :many
SELECT * FROM consensus_edges
WHERE workspace_id = $1 AND project_id = $2
ORDER BY created_at, id;

-- name: CreateConsensusEdge :one
INSERT INTO consensus_edges (workspace_id, project_id, from_entity_id, to_entity_id, edge_type)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (workspace_id, project_id, from_entity_id, to_entity_id, edge_type)
DO UPDATE SET edge_type = excluded.edge_type
RETURNING *;

-- name: DeleteConsensusEdge :execrows
DELETE FROM consensus_edges
WHERE workspace_id = $1 AND project_id = $2 AND id = $3;

-- name: RefuteConsensusAssumption :execrows
UPDATE consensus_entities
SET status = 'refuted', updated_at = clock_timestamp()
WHERE workspace_id = $1 AND project_id = $2 AND id = $3
  AND entity_type = 'ASSUMPTION' AND status <> 'refuted';

-- name: CascadeConsensusStale :one
WITH RECURSIVE descendants AS (
    SELECT e.id, e.entity_type
    FROM consensus_edges ce
    JOIN consensus_entities e ON e.id = ce.from_entity_id
        AND e.workspace_id = ce.workspace_id AND e.project_id = ce.project_id
    WHERE ce.workspace_id = $1 AND ce.project_id = $2 AND ce.to_entity_id = $3
      AND ce.edge_type IN ('DEPENDS_ON', 'DERIVES')
    UNION
    SELECT e.id, e.entity_type
    FROM descendants d
    JOIN consensus_edges ce ON ce.to_entity_id = d.id
        AND ce.workspace_id = $1 AND ce.project_id = $2
        AND ce.edge_type IN ('DEPENDS_ON', 'DERIVES')
    JOIN consensus_entities e ON e.id = ce.from_entity_id
        AND e.workspace_id = ce.workspace_id AND e.project_id = ce.project_id
), stale_entities AS (
    UPDATE consensus_entities e
    SET status = 'stale', updated_at = clock_timestamp()
    WHERE e.workspace_id = $1 AND e.project_id = $2
      AND e.id IN (SELECT id FROM descendants)
      AND e.entity_type IN ('LEMMA', 'ARTIFACT') AND e.status <> 'stale'
    RETURNING e.id, e.source_node_id, e.cited_node_ids
), affected_entities AS MATERIALIZED (
    -- Read links from the full reachable lemma/artifact set, not just rows
    -- whose status changed: citations can be added after an entity became
    -- stale. Include the refuted assumption for its direct node links, but
    -- never collect links from reachable entities outside REQ-402's scope.
    SELECT id FROM descendants
    WHERE entity_type IN ('LEMMA', 'ARTIFACT')
    UNION
    SELECT $3
), affected_nodes AS MATERIALIZED (
    SELECT unnest(CASE WHEN source_node_id IS NOT NULL
        THEN ARRAY[source_node_id] ELSE '{}'::uuid[] END) AS id
    FROM consensus_entities
    WHERE workspace_id = $1 AND project_id = $2
      AND id IN (SELECT id FROM affected_entities)
    UNION
    SELECT unnest(cited_node_ids) AS id
    FROM consensus_entities
    WHERE workspace_id = $1 AND project_id = $2
      AND id IN (SELECT id FROM affected_entities)
), stale_nodes AS (
    UPDATE proposition_nodes n
    SET status = 'stale', updated_at = clock_timestamp()
    WHERE n.workspace_id = $1 AND n.project_id = $2
      AND n.id IN (SELECT id FROM affected_nodes WHERE id IS NOT NULL)
      AND n.status <> 'stale'
    RETURNING n.id, n.project_id, n.status
)
SELECT
    ARRAY(SELECT id FROM stale_entities)::uuid[] AS stale_entity_ids,
    ARRAY(SELECT id FROM stale_nodes)::uuid[] AS stale_node_ids;

-- name: DeleteConsensusEntity :execrows
WITH deleted_edges AS (
    DELETE FROM consensus_edges
    WHERE consensus_edges.workspace_id = $1 AND consensus_edges.project_id = $2
      AND (consensus_edges.from_entity_id = $3 OR consensus_edges.to_entity_id = $3)
)
DELETE FROM consensus_entities
WHERE consensus_entities.workspace_id = $1 AND consensus_entities.project_id = $2 AND consensus_entities.id = $3;

-- name: DeleteConsensusByProject :exec
WITH deleted_edges AS (
    DELETE FROM consensus_edges WHERE consensus_edges.workspace_id = $1 AND consensus_edges.project_id = $2
)
DELETE FROM consensus_entities WHERE consensus_entities.workspace_id = $1 AND consensus_entities.project_id = $2;

-- name: DeleteConsensusByWorkspace :exec
WITH deleted_edges AS (
    DELETE FROM consensus_edges WHERE consensus_edges.workspace_id = $1
)
DELETE FROM consensus_entities WHERE consensus_entities.workspace_id = $1;

-- name: ListConsensusContextCandidates :many
-- Entries a node run may be started with (ISS-11): valid LEMMAs and DEAD_ENDs
-- that have not been overturned. Similarity is -2 (below any cosine similarity)
-- when no query embedding is given or the entry has none; relevance is decided
-- in internal/contextpack.
SELECT id, entity_type, title, summary, status, source_node_id, cited_node_ids, created_at,
    (CASE WHEN sqlc.narg('embedding')::text IS NULL OR embedding IS NULL THEN -2
        ELSE 1 - (embedding <=> (sqlc.narg('embedding')::text::vector(1536))) END)::double precision AS similarity
FROM consensus_entities
WHERE workspace_id = sqlc.arg('workspace_id') AND project_id = sqlc.arg('project_id')
  AND ((entity_type = 'LEMMA' AND status = 'valid')
    OR (entity_type = 'DEAD_END' AND status IN ('valid', 'dead_end')))
ORDER BY created_at, id
LIMIT 5000;

-- name: GetPropositionNodeRunByTask :one
SELECT * FROM proposition_node_runs WHERE task_id = $1;
