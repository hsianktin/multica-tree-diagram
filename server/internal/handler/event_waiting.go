package handler

import (
	"encoding/json"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
)

// AgentWaitingEvent is a read-only projection for the workspace and conversation UI.
// Subscription management remains scoped to the registering member or task.
type AgentWaitingEvent struct {
	ID            string         `json:"id"`
	AgentID       string         `json:"agent_id"`
	IssueID       string         `json:"issue_id,omitempty"`
	ChatSessionID string         `json:"chat_session_id,omitempty"`
	Title         string         `json:"title"`
	ProjectID     string         `json:"project_id,omitempty"`
	Since         string         `json:"since"`
	JobTitle      string         `json:"job_title,omitempty"`
	HostLabel     string         `json:"host_label,omitempty"`
	Condition     eventCondition `json:"condition"`
	RetryReason   string         `json:"retry_reason,omitempty"`
	FireAt        string         `json:"fire_at,omitempty"`
}

func (h *Handler) ListAgentWaitingEvents(w http.ResponseWriter, r *http.Request) {
	ws, user, task, ok := h.eventActor(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	workspaceID := uuidToString(ws)
	member, err := h.getWorkspaceMember(ctx, uuidToString(user), workspaceID)
	if err != nil {
		writeError(w, 403, "workspace access required")
		return
	}
	actorType, actorID := h.resolveActor(r, requestUserID(r), workspaceID)
	allowed, ok := h.accessibleAgentIDs(ctx, workspaceID, actorType, actorID, member.Role)
	if !ok {
		writeError(w, 500, "cannot resolve agent access")
		return
	}

	// The issue surface has workspace visibility, while a direct chat is private
	// to its creator. Retry reasons come from the actual failed parent attempt.
	rows, err := h.DB.Query(ctx, `WITH waits AS (
        SELECT s.id,s.agent_id,s.issue_id,s.chat_session_id,s.condition,''::text AS retry_reason,
            NULL::timestamptz AS fire_at,s.created_at
        FROM event_subscription s
        WHERE s.workspace_id=$1 AND s.status='waiting' AND (s.expires_at IS NULL OR s.expires_at>now())
        UNION ALL
        SELECT t.id,t.agent_id,t.issue_id,t.chat_session_id,
            jsonb_build_object('kind',CASE WHEN t.status='waiting_local_directory' THEN 'directory' ELSE 'retry' END),
            COALESCE(p.failure_reason,''),t.fire_at,t.created_at
        FROM agent_task_queue t JOIN agent a ON a.id=t.agent_id AND a.workspace_id=$1
        LEFT JOIN agent_task_queue p ON p.id=COALESCE(t.retry_of_task_id,t.parent_task_id) AND p.agent_id=t.agent_id
        WHERE t.status='waiting_local_directory' OR (t.status='deferred' AND (t.retry_of_task_id IS NOT NULL OR (t.attempt>1 AND t.parent_task_id IS NOT NULL)))
    ) SELECT w.id,w.agent_id,w.issue_id,w.chat_session_id,COALESCE(i.title,c.title,''),w.condition,w.retry_reason,w.fire_at,COALESCE(host.hostname,''),COALESCE(i.project_id,c.project_id),w.created_at
    FROM waits w JOIN agent a ON a.id=w.agent_id AND a.workspace_id=$1 AND a.archived_at IS NULL
    LEFT JOIN issue i ON i.id=w.issue_id AND i.workspace_id=$1
    LEFT JOIN chat_session c ON c.id=w.chat_session_id AND c.workspace_id=$1 AND c.creator_id=$2 AND c.status<>'archived'
    LEFT JOIN event_compute_host host ON host.workspace_id=$1 AND host.daemon_id=w.condition->>'host' AND w.condition->>'kind'='compute.capacity'
    WHERE ((w.chat_session_id IS NULL AND i.id IS NOT NULL) OR c.id IS NOT NULL)
      AND ($3::uuid IS NULL OR (w.agent_id=$3 AND w.issue_id IS NOT DISTINCT FROM $4 AND w.chat_session_id IS NOT DISTINCT FROM $5))
    ORDER BY w.created_at,w.id`, ws, user, task.AgentID, task.IssueID, task.ChatSessionID)
	if err != nil {
		writeError(w, 500, "cannot read waiting events")
		return
	}
	defer rows.Close()
	out := []AgentWaitingEvent{}
	var computeJobs map[string]ComputeJob
	for rows.Next() {
		var id, agent, issue, chat, project pgtype.UUID
		var fire, since pgtype.Timestamptz
		var raw []byte
		var row AgentWaitingEvent
		if err := rows.Scan(&id, &agent, &issue, &chat, &row.Title, &raw, &row.RetryReason, &fire, &row.HostLabel, &project, &since); err != nil {
			writeError(w, 500, "cannot read waiting event")
			return
		}
		if _, ok := allowed[uuidToString(agent)]; !ok {
			continue
		}
		if err := json.Unmarshal(raw, &row.Condition); err != nil {
			writeError(w, 500, "cannot read waiting condition")
			return
		}
		row.Condition.ExpectedOwnerTaskID = ""
		row.ID, row.AgentID, row.IssueID, row.ChatSessionID = uuidToString(id), uuidToString(agent), uuidToString(issue), uuidToString(chat)
		row.ProjectID, row.Since = uuidToString(project), timestampToString(since)
		if row.Condition.Kind == "compute.finished" {
			if computeJobs == nil {
				_, jobs := h.computeStore().snapshot(workspaceID)
				computeJobs = make(map[string]ComputeJob, len(jobs))
				for _, job := range jobs {
					computeJobs[job.ID] = job
				}
			}
			if job, ok := computeJobs[row.Condition.JobID]; ok && job.OwnerIssueID == row.IssueID && job.OwnerAgentID == row.AgentID {
				row.JobTitle = job.Workload
			}
			if row.JobTitle == "" {
				row.JobTitle = row.Title
			}
		}
		if fire.Valid {
			row.FireAt = timestampToString(fire)
		}
		out = append(out, row)
	}
	if rows.Err() != nil {
		writeError(w, 500, "cannot read waiting events")
		return
	}
	writeJSON(w, 200, out)
}
