package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// AgentWaitingEvent is the permission-scoped projection for current waits and history.
type AgentWaitingEvent struct {
	Source           string         `json:"source"`
	Priority         string         `json:"priority"`
	CanManage        bool           `json:"can_manage"`
	ManagementReason string         `json:"management_reason,omitempty"`
	ID               string         `json:"id"`
	AgentID          string         `json:"agent_id"`
	IssueID          string         `json:"issue_id,omitempty"`
	ChatSessionID    string         `json:"chat_session_id,omitempty"`
	Title            string         `json:"title"`
	ProjectID        string         `json:"project_id,omitempty"`
	Since            string         `json:"since,omitempty"`
	Until            string         `json:"until,omitempty"`
	JobTitle         string         `json:"job_title,omitempty"`
	HostLabel        string         `json:"host_label,omitempty"`
	Condition        eventCondition `json:"condition"`
	RetryReason      string         `json:"retry_reason,omitempty"`
	FireAt           string         `json:"fire_at,omitempty"`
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

	out, err := h.readAgentWaitingEvents(ctx, h.DB, ws, user, task, allowed, time.Now().UTC(), nil, pgtype.UUID{})
	if err != nil {
		writeError(w, 500, "cannot read waiting events")
		return
	}
	for i := range out {
		out[i].CanManage = out[i].CanManage || (task.ID.Valid && out[i].Source != "directory") || (!task.ID.Valid && roleAllowed(member.Role, "owner", "admin") && out[i].Source != "directory")
	}
	writeJSON(w, 200, out)
}

// resourceWait distinguishes contention from ordinary retries and external events.
func resourceWait(row AgentWaitingEvent) bool {
	switch row.Condition.Kind {
	case "quota.available", "runtime.online", "compute.finished", "compute.capacity", "directory":
		return true
	case "retry":
		switch row.RetryReason {
		case "runtime_offline", "runtime_recovery", "agent_error.provider_quota_limit", "agent_error.provider_capacity_or_rate_limit":
			return true
		}
	}
	return false
}

// Send only an invalidation hint. Resource IDs and details are read through
// the permission-scoped projection, never through a workspace broadcast.
func (h *Handler) publishEventWaitingChanged(s eventSubscription) {
	if !resourceWait(AgentWaitingEvent{Condition: s.Condition}) {
		return
	}
	if s.IssueID.Valid {
		h.publish(protocol.EventWaitingChanged, uuidToString(s.WorkspaceID), "system", "", struct{}{})
	} else if s.ChatSessionID.Valid {
		h.Bus.Publish(events.Event{Type: protocol.EventWaitingChanged, WorkspaceID: uuidToString(s.WorkspaceID), ActorType: "member", ActorID: uuidToString(s.CreatorUserID), ChatSessionID: uuidToString(s.ChatSessionID), Payload: struct{}{}})
	}
}

// The same permission-scoped projection serves current status and Home history.
// Only durable subscriptions have a recorded end to their waiting interval.
// A directory lock has no recorded entry time, so it supplies state only.
func (h *Handler) readAgentWaitingEvents(ctx context.Context, executor dbExecutor, ws, user pgtype.UUID, task db.AgentTaskQueue, allowed map[string]struct{}, asOf time.Time, since *time.Time, projectFilter pgtype.UUID) ([]AgentWaitingEvent, error) {
	workspaceID := uuidToString(ws)
	// The issue surface has workspace visibility, while a direct chat is private
	// to its creator. Retry reasons come from the actual failed parent attempt.
	rows, err := executor.Query(ctx, `WITH waits AS (
        SELECT s.id,s.agent_id,s.issue_id,s.chat_session_id,s.condition,''::text AS retry_reason,
            NULL::timestamptz AS fire_at,s.created_at,'subscription' AS source,COALESCE(s.priority,2) AS priority,s.creator_user_id AS owner,s.delegation_agent_id,s.delegation_issue_id,
            CASE WHEN LEAST(s.finished_at, s.expires_at) <= $6 THEN LEAST(s.finished_at, s.expires_at) END AS ended_at
        FROM event_subscription s
        WHERE s.workspace_id=$1 AND s.created_at <= $6
          AND (((s.status='waiting' OR s.finished_at > $6) AND (s.expires_at IS NULL OR s.expires_at>$6))
           OR ($7::timestamptz IS NOT NULL AND s.issue_id IS NOT NULL
               AND LEAST(s.finished_at,s.expires_at) BETWEEN $7 AND $6))
        UNION ALL
        SELECT t.id,t.agent_id,t.issue_id,t.chat_session_id,
            jsonb_build_object('kind',CASE WHEN t.status='waiting_local_directory' THEN 'directory' ELSE 'retry' END),
            COALESCE(p.failure_reason,''),t.fire_at,CASE WHEN t.status='deferred' THEN t.created_at END,CASE WHEN t.status='deferred' THEN 'retry' ELSE 'directory' END,t.priority,COALESCE(t.originator_user_id,t.initiator_user_id),NULL::uuid,NULL::uuid,NULL::timestamptz
        FROM agent_task_queue t JOIN agent a ON a.id=t.agent_id AND a.workspace_id=$1
        LEFT JOIN agent_task_queue p ON p.id=COALESCE(t.retry_of_task_id,t.parent_task_id) AND p.agent_id=t.agent_id
        WHERE t.created_at <= $6 AND (t.status='waiting_local_directory' OR (t.status='deferred' AND (t.retry_of_task_id IS NOT NULL OR (t.attempt>1 AND t.parent_task_id IS NOT NULL))))
    ) SELECT w.id,w.agent_id,w.issue_id,w.chat_session_id,COALESCE(i.title,c.title,''),w.condition,w.retry_reason,w.fire_at,COALESCE(host.hostname,''),COALESCE(i.project_id,c.project_id),w.created_at,w.ended_at,w.source,w.priority,COALESCE(w.owner=$2,false)
    FROM waits w JOIN agent a ON a.id=w.agent_id AND a.workspace_id=$1 AND a.archived_at IS NULL
    LEFT JOIN issue i ON i.id=w.issue_id AND i.workspace_id=$1
    LEFT JOIN chat_session c ON c.id=w.chat_session_id AND c.workspace_id=$1 AND c.creator_id=$2 AND c.status<>'archived'
    LEFT JOIN event_compute_host host ON host.workspace_id=$1 AND host.daemon_id=w.condition->>'host' AND w.condition->>'kind'='compute.capacity'
    WHERE ((w.chat_session_id IS NULL AND i.id IS NOT NULL) OR c.id IS NOT NULL)
      AND ($3::uuid IS NULL OR (w.agent_id=$3 AND w.issue_id IS NOT DISTINCT FROM $4 AND w.chat_session_id IS NOT DISTINCT FROM $5) OR (w.owner=$2 AND w.delegation_agent_id=$3 AND w.delegation_issue_id=$4))
      AND ($3::uuid IS NULL OR w.delegation_agent_id IS NULL OR (i.assignee_type='agent' AND i.assignee_id=w.agent_id))
      AND ($8::uuid IS NULL OR COALESCE(i.project_id,c.project_id)=$8)
    ORDER BY w.created_at,w.id`, ws, user, task.AgentID, task.IssueID, task.ChatSessionID, asOf, since, projectFilter)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AgentWaitingEvent{}
	var computeJobs map[string]ComputeJob
	for rows.Next() {
		var id, agent, issue, chat, project pgtype.UUID
		var fire, start, end pgtype.Timestamptz
		var raw []byte
		var row AgentWaitingEvent
		var priority int32
		if err := rows.Scan(&id, &agent, &issue, &chat, &row.Title, &raw, &row.RetryReason, &fire, &row.HostLabel, &project, &start, &end, &row.Source, &priority, &row.CanManage); err != nil {
			return nil, err
		}
		if _, ok := allowed[uuidToString(agent)]; allowed != nil && !ok {
			continue
		}
		if err := json.Unmarshal(raw, &row.Condition); err != nil {
			return nil, err
		}
		row.Condition.ExpectedOwnerTaskID = ""
		row.ID, row.AgentID, row.IssueID, row.ChatSessionID = uuidToString(id), uuidToString(agent), uuidToString(issue), uuidToString(chat)
		row.ProjectID = uuidToString(project)
		row.Priority = waitPriorityName(priority)
		row.CanManage = row.CanManage && row.Source != "directory"
		if row.Source == "directory" {
			row.ManagementReason = "directory_lock"
		}
		if start.Valid {
			row.Since = timestampToString(start)
		}
		if end.Valid {
			// Do not claim a historical interval without both valid endpoints.
			if !start.Valid || end.Time.Before(start.Time) {
				continue
			}
			row.Until = timestampToString(end)
			row.CanManage = false
		}
		if since != nil && (!resourceWait(row) || row.IssueID == "" || row.ChatSessionID != "") {
			continue
		}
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
	return out, rows.Err()
}

// ManageAgentWaitingEvent applies an action only while the visible resource is waiting.
func (h *Handler) ManageAgentWaitingEvent(w http.ResponseWriter, r *http.Request) {
	ws, user, task, ok := h.eventActor(w, r)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "subscriptionId"), "event_id")
	if !ok {
		return
	}
	ctx := r.Context()
	member, err := h.getWorkspaceMember(ctx, uuidToString(user), uuidToString(ws))
	if err != nil {
		writeError(w, 403, "workspace access required")
		return
	}
	actorType, actorID := h.resolveActor(r, requestUserID(r), uuidToString(ws))
	allowed, ok := h.accessibleAgentIDs(ctx, uuidToString(ws), actorType, actorID, member.Role)
	if !ok {
		writeError(w, 500, "cannot resolve agent access")
		return
	}
	rows, err := h.readAgentWaitingEvents(ctx, h.DB, ws, user, task, allowed, time.Now().UTC(), nil, pgtype.UUID{})
	if err != nil {
		writeError(w, 500, "cannot read waiting events")
		return
	}
	var row AgentWaitingEvent
	for _, item := range rows {
		if item.ID == uuidToString(id) {
			row = item
			break
		}
	}
	if row.ID == "" {
		writeError(w, 409, "event is no longer waiting or unavailable")
		return
	}
	if row.Source == "directory" {
		writeError(w, 403, "directory lock waits cannot be cancelled or reprioritized")
		return
	}
	if !row.CanManage && !task.ID.Valid && !roleAllowed(member.Role, "owner", "admin") {
		writeError(w, 403, "waiting event cannot be managed")
		return
	}
	priority := int32(0)
	if r.Method == http.MethodPatch {
		var req struct {
			Priority string `json:"priority"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil {
			writeError(w, 400, "invalid priority")
			return
		}
		var valid bool
		priority, valid = waitPriority(req.Priority)
		if !valid {
			writeError(w, 400, "invalid priority")
			return
		}
	}
	if row.Source == "retry" && r.Method == http.MethodDelete {
		_, err = h.TaskService.CancelTaskWithResult(ctx, id, service.CancelTaskOptions{UserInitiated: true, DeferredRetryOnly: true})
		if errors.Is(err, service.ErrTaskNoLongerQueued) {
			writeError(w, 409, "retry is no longer waiting")
			return
		}
	} else {
		var query string
		args := []any{id}
		if r.Method == http.MethodPatch {
			args = append(args, priority)
			if row.Source == "retry" {
				query = "UPDATE agent_task_queue SET priority=$2,priority_bypasses=0 WHERE id=$1 AND status='deferred'"
			} else {
				query = "UPDATE event_subscription SET priority=$2,priority_bypasses=0 WHERE id=$1 AND status='waiting'"
			}
		} else {
			query = "UPDATE event_subscription SET status='cancelled',finished_at=now() WHERE id=$1 AND status='waiting'"
		}
		var updated pgtype.UUID
		err = h.DB.QueryRow(ctx, query+" RETURNING id", args...).Scan(&updated)
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, 409, "event is no longer waiting")
			return
		}
	}
	if err != nil {
		writeError(w, 500, "cannot manage waiting event")
		return
	}
	if row.IssueID != "" {
		h.publish(protocol.EventWaitingChanged, uuidToString(ws), "system", "", struct{}{})
	} else if row.ChatSessionID != "" {
		h.Bus.Publish(events.Event{Type: protocol.EventWaitingChanged, WorkspaceID: uuidToString(ws), ActorType: "member", ActorID: uuidToString(user), ChatSessionID: row.ChatSessionID, Payload: struct{}{}})
	}
	writeJSON(w, 200, struct {
		ID string `json:"id"`
	}{row.ID})
}
