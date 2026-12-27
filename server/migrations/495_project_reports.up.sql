CREATE TABLE IF NOT EXISTS project_report (
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    kind text NOT NULL CHECK (kind IN ('status', 'final')),
    version integer NOT NULL CHECK (version > 0),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    trigger_kind text NOT NULL CHECK (trigger_kind IN ('manual', 'scheduled', 'verdict')),
    root_status text NOT NULL,
    title text NOT NULL,
    snapshot jsonb NOT NULL
);

CREATE TABLE IF NOT EXISTS project_report_schedule (
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    hours integer NOT NULL CHECK (hours IN (1, 24, 168)),
    next_at timestamptz NOT NULL
);
