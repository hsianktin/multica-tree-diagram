-- Derive gaps from the current task ledger, so out-of-order measurement delivery
-- never freezes a wrong predecessor. Old daemons and missing measurements remain
-- adjacency barriers. A cancelled task cannot constitute a successful pair.
CREATE VIEW task_cache_observation_gaps AS
WITH observations AS (
    SELECT t.id AS task_id,a.workspace_id,t.agent_id,t.issue_id,t.chat_session_id,
        t.runtime_id,t.status,t.started_at,t.completed_at,t.created_at,
        COALESCE(c.session_key,CASE WHEN COALESCE(t.session_id,'')<>'' THEN md5(jsonb_build_array(t.agent_id,t.issue_id,t.chat_session_id,t.session_id)::text) END) session_key,
        COALESCE(c.environment_key,md5(NULLIF(t.work_dir,''))) environment_key,
        COALESCE(c.provider,usage.provider) AS provider, COALESCE(c.model,usage.model) AS model,
        COALESCE(c.role, CASE WHEN t.chat_session_id IS NOT NULL THEN 'chat'
            WHEN p.mode='research' AND (p.manager_issue_id=i.id OR EXISTS (
                SELECT 1 FROM proposition_nodes n JOIN proposition_nodes child
                    ON child.parent_node_id=n.id AND child.project_id=n.project_id
                WHERE n.project_id=p.id AND n.issue_id=i.id)) THEN 'manager'
            ELSE 'other' END) AS role,
        c.first_request_at,c.first_request_key,c.last_request_at,c.last_request_key,
        c.preceding_request_at,c.preceding_request_key,
        c.first_input_tokens,c.first_cache_read_tokens,c.first_cache_write_tokens,
        c.last_input_tokens,c.last_cache_read_tokens,c.last_cache_write_tokens,
        c.first_model_inferred,c.last_model_inferred,c.is_compacted,
        t.force_fresh_session OR COALESCE(c.is_fresh_session,false) AS is_fresh_session,
        COALESCE(c.missing_reason,'not_reported') AS missing_reason,c.measurement_version,c.source
    FROM agent_task_queue t JOIN agent a ON a.id=t.agent_id
    LEFT JOIN task_cache_observation c ON c.task_id=t.id AND c.workspace_id=a.workspace_id
    LEFT JOIN issue i ON i.id=t.issue_id AND i.workspace_id=a.workspace_id
    LEFT JOIN project p ON p.id=i.project_id AND p.workspace_id=a.workspace_id
    LEFT JOIN LATERAL (
        SELECT min(u.provider) AS provider,min(u.model) AS model
        FROM task_usage u WHERE u.task_id=t.id AND c.task_id IS NULL
        HAVING count(*)=1
    ) usage ON true
), adjacent AS (
    SELECT o.*,
        lag(task_id) OVER w AS previous_task_id,
        lag(status) OVER w AS previous_status,
        lag(runtime_id) OVER w AS previous_runtime_id,
        lag(environment_key) OVER w AS previous_environment_key,
        lag(provider) OVER w AS previous_provider,
        lag(model) OVER w AS previous_model,
        lag(started_at) OVER w AS previous_started_at,
        lag(completed_at) OVER w AS previous_completed_at,
        lag(last_request_at) OVER w AS previous_last_request_at,
        lag(last_request_key) OVER w AS previous_last_request_key,
        lag(last_model_inferred) OVER w AS previous_model_inferred
    FROM observations o
    WINDOW w AS (PARTITION BY workspace_id, session_key ORDER BY started_at NULLS LAST, task_id)
)
SELECT adjacent.*,
    CASE WHEN session_key IS NOT NULL AND started_at >= previous_completed_at
        THEN extract(epoch FROM started_at-previous_completed_at) END AS legacy_gap_seconds,
    CASE WHEN session_key IS NOT NULL AND first_request_at >= previous_last_request_at
        THEN extract(epoch FROM first_request_at-previous_last_request_at) END AS request_gap_seconds,
    COALESCE(session_key IS NOT NULL AND NOT is_fresh_session
        AND status='completed' AND previous_status='completed'
        AND runtime_id=previous_runtime_id AND environment_key=previous_environment_key
        AND provider=previous_provider AND model<>'' AND model=previous_model
        AND started_at>=previous_completed_at AND previous_started_at<=previous_completed_at
        AND first_request_at BETWEEN date_trunc('milliseconds',started_at) AND date_trunc('milliseconds',completed_at)
        AND previous_last_request_at BETWEEN date_trunc('milliseconds',previous_started_at) AND date_trunc('milliseconds',previous_completed_at)
        AND preceding_request_at=previous_last_request_at
        AND preceding_request_key=previous_last_request_key,false) AS is_eligible_pair
FROM adjacent;
