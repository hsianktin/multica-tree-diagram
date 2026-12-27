-- name: HasPendingComputeContinuation :one
-- A terminal observation or callback overrides an older active daemon report.
SELECT EXISTS (
    SELECT 1 FROM unnest(sqlc.arg(job_ids)::text[]) AS job(job_id)
    WHERE NOT EXISTS (
        SELECT 1 FROM compute_event e
        WHERE e.workspace_id = sqlc.arg(workspace_id) AND e.job_id = job.job_id
    )
)::boolean;
