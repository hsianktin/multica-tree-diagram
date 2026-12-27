-- Run telemetry spans: the eight-state wall-clock breakdown of a daemon run
-- (ISS-13). Each row is one contiguous interval spent in a single atomic state,
-- with the token counts that interval is responsible for.
--
-- The daemon is the only writer and the only authority on these intervals: it
-- is the process that observes the provider stream, so it alone can tell
-- `thinking` from `generating`, or a tool call from a local command. The server
-- validates and stores what it is handed.
--
-- node_id is nullable on purpose. A run belongs to a proposition-tree node only
-- when the project opened one for it; issue, chat, autopilot and quick-create
-- runs have none, and refusing their telemetry would leave exactly the runs
-- this table exists to account for without any rows.
--
-- run_id carries no foreign key (repo rule): the task row can legitimately be
-- deleted before its spans are swept, and dependent cleanup is done by the
-- application in DeleteRunTelemetrySpansByTask.
--
-- The daemon names each row by a deterministic id (task + call id + state +
-- start instant). That id is the replay identity: the insert upserts on the
-- PRIMARY KEY, so a retried batch is a no-op for every state rather than only
-- for tool spans. No separate uniqueness constraint is needed, and a partial
-- one on (task_id, call_id) would not have worked — most spans have no call id
-- — which is also why ON CONFLICT needs this key to exist at all.
CREATE TABLE IF NOT EXISTS run_telemetry_spans (
    id                  uuid NOT NULL DEFAULT gen_random_uuid() PRIMARY KEY,
    task_id             uuid NOT NULL,
    workspace_id        uuid NOT NULL,
    project_id          uuid,
    node_id             uuid,
    run_id              uuid NOT NULL,
    -- call_id is the provider's tool-use call id. It links a `tool`/`exec_cmd`
    -- span, which the daemon opens at tool_use, to the completion observed at
    -- tool_result, which is where the durable row is finally written.
    call_id             text NOT NULL DEFAULT '',
    -- tool_name is the provider tool that produced the interval (Bash, Read,
    -- exec_command, ...). Empty for states that are not a tool invocation.
    tool_name           text NOT NULL DEFAULT '',
    state_kind          text NOT NULL CHECK (state_kind IN (
                            'queue_key', 'wait_reply', 'pending_sched', 'wait_bg',
                            'thinking', 'generating', 'exec_cmd', 'tool'
                        )),
    started_at          timestamptz NOT NULL,
    ended_at            timestamptz,
    duration_ms         bigint NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
    input_tokens        bigint NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    output_tokens       bigint NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    cached_input_tokens bigint NOT NULL DEFAULT 0 CHECK (cached_input_tokens >= 0),
    -- inference_tokens > 0 means the provider reported a fresh prompt
    -- evaluation for this interval (i.e. the model was actually invoked), so a
    -- later span in the same run that reports the same prompt size is a cache
    -- hit. This is what makes input vs. cached-input attribution unambiguous
    -- without knowing each provider's cache-reporting convention.
    inference_tokens    bigint NOT NULL DEFAULT 0 CHECK (inference_tokens >= 0),
    created_at          timestamptz NOT NULL DEFAULT now(),
    CHECK (ended_at IS NULL OR ended_at >= started_at)
);
