CREATE TABLE IF NOT EXISTS proposition_nodes (
    id uuid NOT NULL DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    parent_node_id uuid,
    gate_id uuid,
    relation_type text NOT NULL CHECK (relation_type IN ('ROOT', 'AND', 'OR', 'SUBSET', 'REFUTATION')),
    title text NOT NULL,
    summary text NOT NULL DEFAULT '',
    status text NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'running', 'proved', 'refuted', 'pruned', 'stale')),
    progress_done integer NOT NULL DEFAULT 0,
    progress_total integer NOT NULL DEFAULT 1,
    is_active_front boolean NOT NULL DEFAULT false,
    is_critical boolean NOT NULL DEFAULT false,
    wait_tag text NOT NULL DEFAULT '',
    pos_x double precision NOT NULL DEFAULT 0,
    pos_y double precision NOT NULL DEFAULT 0,
    last_active_at timestamptz NOT NULL DEFAULT now(),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (
        (relation_type = 'ROOT' AND parent_node_id IS NULL AND gate_id IS NULL)
        OR (relation_type <> 'ROOT' AND parent_node_id IS NOT NULL AND gate_id IS NOT NULL)
    ),
    CHECK (progress_total >= 0 AND progress_done BETWEEN 0 AND progress_total)
);

CREATE TABLE IF NOT EXISTS logic_gates (
    id uuid NOT NULL DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    parent_node_id uuid NOT NULL,
    gate_type text NOT NULL CHECK (gate_type IN ('AND', 'OR', 'SUBSET', 'REFUTATION')),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'satisfied', 'refuted')),
    pos_x double precision NOT NULL DEFAULT 0,
    pos_y double precision NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS node_messages (
    id uuid NOT NULL DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    node_id uuid,
    role text NOT NULL CHECK (role IN ('user', 'agent', 'system')),
    tag text NOT NULL DEFAULT '',
    content text NOT NULL,
    synced_to_main boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now()
);
