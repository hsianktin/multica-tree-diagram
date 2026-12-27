CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE IF NOT EXISTS consensus_entities (
    id uuid NOT NULL DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    entity_type text NOT NULL CHECK (entity_type IN ('ASSUMPTION', 'LEMMA', 'DEAD_END', 'ARTIFACT')),
    title text NOT NULL,
    summary text NOT NULL,
    status text NOT NULL DEFAULT 'valid' CHECK (status IN ('valid', 'stale', 'refuted', 'dead_end')),
    source_node_id uuid,
    cited_node_ids uuid[] NOT NULL DEFAULT '{}',
    embedding vector(1536),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS consensus_edges (
    id uuid NOT NULL DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    from_entity_id uuid NOT NULL,
    to_entity_id uuid NOT NULL,
    edge_type text NOT NULL CHECK (edge_type IN ('DEPENDS_ON', 'DERIVES', 'CONTRADICTS')),
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (from_entity_id <> to_entity_id)
);
