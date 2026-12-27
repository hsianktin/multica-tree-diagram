CREATE TABLE event_compute_host (
    workspace_id uuid NOT NULL,
    daemon_id text NOT NULL,
    machine_id text NOT NULL,
    hostname text NOT NULL,
    free_cores double precision,
    mem_available_bytes bigint,
    reported_at timestamptz NOT NULL DEFAULT now()
);
