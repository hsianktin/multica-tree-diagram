-- name: UpsertTaskCacheObservation :execrows
-- Lock the task against teardown; workspace ownership comes from the agent and
-- the daemon handler also checks the task's conversation authority.
WITH task AS (
    SELECT t.id,t.agent_id,t.issue_id,t.chat_session_id,t.runtime_id,t.session_id,t.work_dir,t.force_fresh_session,a.workspace_id
    FROM agent_task_queue t JOIN agent a ON a.id = t.agent_id
    WHERE t.id = sqlc.arg(task_id) AND a.workspace_id = sqlc.arg(workspace_id)
    FOR UPDATE OF t
), payload AS (
    SELECT sqlc.arg(observation)::jsonb AS o
)
INSERT INTO task_cache_observation (
    task_id, workspace_id, agent_id, runtime_id, session_key, environment_key,
    provider, model, role, first_request_at, first_request_key, last_request_at, last_request_key,
    first_input_tokens, first_cache_read_tokens, first_cache_write_tokens,
    last_input_tokens, last_cache_read_tokens, last_cache_write_tokens,
    first_model_inferred, last_model_inferred, preceding_request_at, preceding_request_key,
    is_compacted, is_fresh_session, missing_reason, measurement_version, observed_at, source
)
SELECT t.id, t.workspace_id, t.agent_id, t.runtime_id,
    CASE WHEN COALESCE(NULLIF(o->>'session_id',''), t.session_id, '') <> ''
        THEN md5(jsonb_build_array(t.agent_id,t.issue_id,t.chat_session_id,COALESCE(NULLIF(o->>'session_id',''),t.session_id))::text) END,
    md5(NULLIF(COALESCE(NULLIF(o->>'work_dir',''),t.work_dir),'')),
    o->>'provider', o->>'model',
    CASE WHEN t.chat_session_id IS NOT NULL THEN 'chat'
        WHEN p.mode='research' AND (p.manager_issue_id=i.id OR EXISTS (
            SELECT 1 FROM proposition_nodes n JOIN proposition_nodes child
                ON child.parent_node_id=n.id AND child.project_id=n.project_id
            WHERE n.project_id=p.id AND n.issue_id=i.id)) THEN 'manager'
        ELSE 'other' END,
    (o->'first'->>'at')::timestamptz, o->'first'->>'key', (o->'last'->>'at')::timestamptz, o->'last'->>'key',
    (o->'first'->>'input')::bigint, (o->'first'->>'cache_read')::bigint, (o->'first'->>'cache_write')::bigint,
    (o->'last'->>'input')::bigint, (o->'last'->>'cache_read')::bigint, (o->'last'->>'cache_write')::bigint,
    COALESCE((o->'first'->>'model_inferred')::boolean,false), COALESCE((o->'last'->>'model_inferred')::boolean,false),
    (o->>'preceding_request_at')::timestamptz, o->>'preceding_request_key',
    (o->>'compacted')::boolean, t.force_fresh_session OR (o->>'fresh_session')::boolean,
    o->>'missing_reason', (o->>'version')::integer, (o->>'observed_at')::timestamptz, sqlc.arg(source)
FROM task t CROSS JOIN payload
LEFT JOIN issue i ON i.id=t.issue_id AND i.workspace_id=t.workspace_id
LEFT JOIN project p ON p.id=i.project_id AND p.workspace_id=t.workspace_id
ON CONFLICT (task_id) DO UPDATE SET
    session_key=EXCLUDED.session_key,
    environment_key=EXCLUDED.environment_key,
    provider=EXCLUDED.provider,
    model=EXCLUDED.model,
    role=EXCLUDED.role,
    first_request_at=EXCLUDED.first_request_at,
    first_request_key=EXCLUDED.first_request_key,
    last_request_at=EXCLUDED.last_request_at,
    last_request_key=EXCLUDED.last_request_key,
    first_input_tokens=EXCLUDED.first_input_tokens,
    first_cache_read_tokens=EXCLUDED.first_cache_read_tokens,
    first_cache_write_tokens=EXCLUDED.first_cache_write_tokens,
    last_input_tokens=EXCLUDED.last_input_tokens,
    last_cache_read_tokens=EXCLUDED.last_cache_read_tokens,
    last_cache_write_tokens=EXCLUDED.last_cache_write_tokens,
    first_model_inferred=EXCLUDED.first_model_inferred,
    last_model_inferred=EXCLUDED.last_model_inferred,
    preceding_request_at=EXCLUDED.preceding_request_at,
    preceding_request_key=EXCLUDED.preceding_request_key,
    is_compacted=EXCLUDED.is_compacted,
    is_fresh_session=EXCLUDED.is_fresh_session,
    missing_reason=EXCLUDED.missing_reason,
    measurement_version=EXCLUDED.measurement_version,
    observed_at=EXCLUDED.observed_at,
    received_at=clock_timestamp(),
    source=EXCLUDED.source
-- An unavailable or partial transcript cannot erase a measured boundary.
-- At equal completeness, prefer the newer measurement version, then live data.
WHERE task_cache_observation.workspace_id=EXCLUDED.workspace_id
    AND (task_cache_observation.first_request_at IS NULL OR EXCLUDED.first_request_at IS NOT NULL)
    AND (task_cache_observation.last_request_at IS NULL OR EXCLUDED.last_request_at IS NOT NULL)
    AND (EXCLUDED.measurement_version, (EXCLUDED.first_request_at IS NOT NULL)::int + (EXCLUDED.last_request_at IS NOT NULL)::int,
         EXCLUDED.source='live', EXCLUDED.observed_at)
        > (task_cache_observation.measurement_version,
           (task_cache_observation.first_request_at IS NOT NULL)::int + (task_cache_observation.last_request_at IS NOT NULL)::int,
           task_cache_observation.source='live', task_cache_observation.observed_at);

-- name: DeleteTaskCacheObservationsByWorkspace :exec
DELETE FROM task_cache_observation WHERE workspace_id = $1;
