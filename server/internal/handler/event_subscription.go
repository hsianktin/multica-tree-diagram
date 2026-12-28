package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

const eventLock = "multica:event-subscriptions"
const eventFields = "id,workspace_id,creator_user_id,agent_id,issue_id,chat_session_id,source_task_id,condition,resource_key,idempotency_key,status,evidence,task_id,created_at,next_check_at,expires_at,finished_at,priority,priority_bypasses"

type eventCondition struct {
	Kind                string  `json:"kind"`
	Provider            string  `json:"provider,omitempty"`
	MinRemaining        float64 `json:"min_remaining,omitempty"`
	RuntimeID           string  `json:"runtime_id,omitempty"`
	JobID               string  `json:"job_id,omitempty"`
	ExpectedOwnerTaskID string  `json:"expected_owner_task_id,omitempty"`
	TerminalState       string  `json:"terminal_state,omitempty"`
	Host                string  `json:"host,omitempty"`
	MinCores            float64 `json:"min_cores,omitempty"`
	MinMemoryBytes      int64   `json:"min_memory_bytes,omitempty"`
}

type eventSubscribeRequest struct {
	Priority       string         `json:"priority,omitempty"`
	Condition      eventCondition `json:"condition"`
	IssueID        string         `json:"issue_id,omitempty"`
	ChatSessionID  string         `json:"chat_session_id,omitempty"`
	AgentID        string         `json:"agent_id,omitempty"`
	IdempotencyKey string         `json:"idempotency_key,omitempty"`
	ExpiresAt      *time.Time     `json:"expires_at,omitempty"`
}

type eventSubscription struct {
	ID               pgtype.UUID        `json:"id"`
	WorkspaceID      pgtype.UUID        `json:"workspace_id"`
	CreatorUserID    pgtype.UUID        `json:"creator_user_id"`
	AgentID          pgtype.UUID        `json:"agent_id"`
	IssueID          pgtype.UUID        `json:"issue_id"`
	ChatSessionID    pgtype.UUID        `json:"chat_session_id"`
	SourceTaskID     pgtype.UUID        `json:"source_task_id"`
	Condition        eventCondition     `json:"condition"`
	ResourceKey      string             `json:"-"`
	IdempotencyKey   pgtype.Text        `json:"idempotency_key"`
	Status           string             `json:"status"`
	Evidence         json.RawMessage    `json:"evidence"`
	TaskID           pgtype.UUID        `json:"task_id"`
	CreatedAt        time.Time          `json:"created_at"`
	NextCheckAt      time.Time          `json:"next_check_at"`
	ExpiresAt        pgtype.Timestamptz `json:"expires_at"`
	PriorityBypasses int32              `json:"-"`
	Priority         pgtype.Int4        `json:"priority"`
	FinishedAt       pgtype.Timestamptz `json:"finished_at"`
}

type eventScanner interface{ Scan(...any) error }

func scanEvent(row eventScanner) (eventSubscription, error) {
	var s eventSubscription
	var condition []byte
	err := row.Scan(&s.ID, &s.WorkspaceID, &s.CreatorUserID, &s.AgentID, &s.IssueID, &s.ChatSessionID, &s.SourceTaskID, &condition, &s.ResourceKey, &s.IdempotencyKey, &s.Status, &s.Evidence, &s.TaskID, &s.CreatedAt, &s.NextCheckAt, &s.ExpiresAt, &s.FinishedAt, &s.Priority, &s.PriorityBypasses)
	if err == nil {
		err = json.Unmarshal(condition, &s.Condition)
	}
	return s, err
}

func lockEvents(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", eventLock)
	return err
}

func (h *Handler) eventActor(w http.ResponseWriter, r *http.Request) (pgtype.UUID, pgtype.UUID, db.AgentTaskQueue, bool) {
	ws := h.resolveWorkspaceID(r)
	member, ok := h.workspaceMember(w, r, ws)
	if !ok {
		return pgtype.UUID{}, pgtype.UUID{}, db.AgentTaskQueue{}, false
	}
	var task db.AgentTaskQueue
	if r.Header.Get("X-Actor-Source") == "task_token" {
		id, err := util.ParseUUID(r.Header.Get("X-Task-ID"))
		if err == nil {
			task, err = h.Queries.GetAgentTaskInWorkspace(r.Context(), db.GetAgentTaskInWorkspaceParams{ID: id, WorkspaceID: member.WorkspaceID})
		}
		if err != nil || uuidToString(task.AgentID) != r.Header.Get("X-Agent-ID") || (!task.IssueID.Valid && !task.ChatSessionID.Valid) {
			writeError(w, http.StatusForbidden, "task has no authorized conversation")
			return pgtype.UUID{}, pgtype.UUID{}, db.AgentTaskQueue{}, false
		}
	}
	return member.WorkspaceID, member.UserID, task, true
}

func (h *Handler) SubscribeEvent(w http.ResponseWriter, r *http.Request) {
	ws, user, source, ok := h.eventActor(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	var req eventSubscribeRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid subscription")
		return
	}
	if len(req.IdempotencyKey) > 128 || strings.ContainsRune(req.IdempotencyKey, 0) || (req.ExpiresAt != nil && !req.ExpiresAt.After(time.Now())) {
		writeError(w, http.StatusBadRequest, "invalid idempotency key or expiry")
		return
	}
	s := eventSubscription{ID: dbid.NewV7(), WorkspaceID: ws, CreatorUserID: user, SourceTaskID: source.ID, Condition: req.Condition}
	if req.Priority != "" {
		value, valid := waitPriority(req.Priority)
		if !valid {
			writeError(w, 400, "invalid priority")
			return
		}
		s.Priority = pgtype.Int4{Int32: value, Valid: true}
	}
	if req.IdempotencyKey != "" {
		s.IdempotencyKey = pgtype.Text{String: req.IdempotencyKey, Valid: true}
	}
	if req.ExpiresAt != nil {
		s.ExpiresAt = pgtype.Timestamptz{Time: req.ExpiresAt.Truncate(time.Microsecond), Valid: true}
	}
	if source.ID.Valid {
		if (req.AgentID != "" && req.AgentID != uuidToString(source.AgentID)) ||
			(req.IssueID != "" && req.IssueID != uuidToString(source.IssueID)) ||
			(req.ChatSessionID != "" && req.ChatSessionID != uuidToString(source.ChatSessionID)) {
			writeError(w, http.StatusForbidden, "task subscriptions must target their own conversation and agent")
			return
		}
		if source.Status != "running" && source.Status != "dispatched" {
			writeError(w, http.StatusConflict, "register from an active task")
			return
		}
		s.AgentID, s.IssueID, s.ChatSessionID = source.AgentID, source.IssueID, source.ChatSessionID
		nodeScoped, err := h.Queries.IsPropositionNodeRun(ctx, source.ID)
		if err != nil {
			writeError(w, 500, "cannot verify task conversation")
			return
		}
		if nodeScoped {
			writeError(w, http.StatusBadRequest, "node-specific conversations are not supported")
			return
		}
		if s.IssueID.Valid {
			if _, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: s.IssueID, WorkspaceID: ws}); err != nil {
				writeError(w, http.StatusForbidden, "task issue not accessible")
				return
			}
		} else {
			chat, err := h.Queries.GetChatSessionInWorkspace(ctx, db.GetChatSessionInWorkspaceParams{ID: s.ChatSessionID, WorkspaceID: ws})
			if err != nil || chat.AgentID != s.AgentID || chat.CreatorID != user {
				writeError(w, http.StatusForbidden, "task chat not accessible")
				return
			}
		}

	} else {
		if (req.IssueID == "") == (req.ChatSessionID == "") {
			writeError(w, http.StatusBadRequest, "select exactly one issue or chat session")
			return
		}
		if req.IssueID != "" {
			issue, ok := h.loadIssueForUser(w, r, req.IssueID)
			if !ok {
				return
			}
			s.IssueID = issue.ID
			s.AgentID, ok = parseUUIDOrBadRequest(w, req.AgentID, "agent_id")
			if !ok {
				return
			}
		} else {
			session, ok := h.loadChatSessionForUser(w, r, uuidToString(user), uuidToString(ws), req.ChatSessionID)
			if !ok {
				return
			}
			s.ChatSessionID, s.AgentID = session.ID, session.AgentID
			if req.AgentID != "" && req.AgentID != uuidToString(s.AgentID) {
				writeError(w, http.StatusBadRequest, "agent does not own chat")
				return
			}
		}
	}
	agent, err := h.Queries.GetAgent(ctx, s.AgentID)
	if err != nil || agent.WorkspaceID != ws || agent.ArchivedAt.Valid || !agent.RuntimeID.Valid ||
		!h.canInvokeAgent(ctx, agent, "member", uuidToString(user), "", uuidToString(ws)) {
		writeError(w, http.StatusForbidden, "destination agent unavailable or not invocable")
		return
	}
	if err = h.validateEventCondition(ctx, &s, agent); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, 500, "cannot create subscription")
		return
	}
	defer tx.Rollback(ctx)
	if err = lockEvents(ctx, tx); err != nil {
		writeError(w, 500, "cannot lock subscriptions")
		return
	}
	if s.IdempotencyKey.Valid {
		old, e := scanEvent(tx.QueryRow(ctx, "SELECT "+eventFields+" FROM event_subscription WHERE workspace_id=$1 AND creator_user_id=$2 AND agent_id=$3 AND issue_id IS NOT DISTINCT FROM $4 AND chat_session_id IS NOT DISTINCT FROM $5 AND idempotency_key=$6", s.WorkspaceID, s.CreatorUserID, s.AgentID, s.IssueID, s.ChatSessionID, s.IdempotencyKey))
		if e == nil {
			if old.Condition != s.Condition || (s.Priority.Valid && old.Priority != s.Priority) || old.ExpiresAt.Valid != s.ExpiresAt.Valid || (old.ExpiresAt.Valid && !old.ExpiresAt.Time.Equal(s.ExpiresAt.Time)) {
				writeError(w, http.StatusConflict, "idempotency key already used for a different subscription")
				return
			}
			writeJSON(w, http.StatusOK, old)
			return
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			writeError(w, 500, "cannot read subscription")
			return
		}
	}
	s, err = insertEvent(ctx, tx, s)
	if err != nil || tx.Commit(ctx) != nil {
		writeError(w, 500, "cannot create subscription")
		return
	}
	h.publishEventWaitingChanged(s)
	writeJSON(w, http.StatusCreated, s)
}

func insertEvent(ctx context.Context, tx pgx.Tx, s eventSubscription) (eventSubscription, error) {
	var workspace pgtype.UUID
	if err := tx.QueryRow(ctx, "SELECT id FROM workspace WHERE id=$1 FOR KEY SHARE", s.WorkspaceID).Scan(&workspace); err != nil {
		return s, err
	}
	if !s.Priority.Valid {
		var priority string
		if s.IssueID.Valid {
			if err := tx.QueryRow(ctx, "SELECT priority FROM issue WHERE id=$1 AND workspace_id=$2", s.IssueID, s.WorkspaceID).Scan(&priority); err != nil {
				return s, err
			}
		} else {
			priority = "medium"
		}
		value, _ := waitPriority(priority)
		s.Priority = pgtype.Int4{Int32: value, Valid: true}
	}
	condition, err := json.Marshal(s.Condition)
	if err != nil {
		return s, err
	}
	return scanEvent(tx.QueryRow(ctx, `INSERT INTO event_subscription (id,workspace_id,creator_user_id,agent_id,issue_id,chat_session_id,source_task_id,condition,resource_key,idempotency_key,expires_at,priority)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING `+eventFields,
		s.ID, s.WorkspaceID, s.CreatorUserID, s.AgentID, s.IssueID, s.ChatSessionID, s.SourceTaskID, condition, s.ResourceKey, s.IdempotencyKey, s.ExpiresAt, s.Priority))
}

func (h *Handler) validateEventCondition(ctx context.Context, s *eventSubscription, agent db.Agent) error {
	c := &s.Condition
	ws := uuidToString(s.WorkspaceID)
	switch c.Kind {
	case "quota.available":
		c.Provider = strings.ToLower(strings.TrimSpace(c.Provider))
		if c.Provider == "" || !(c.MinRemaining > 0 && c.MinRemaining <= 100) {
			return fmt.Errorf("provider and min_remaining (0,100] are required")
		}
		runtime, err := h.Queries.GetAgentRuntime(ctx, agent.RuntimeID)
		if err != nil || !strings.EqualFold(runtime.Provider, c.Provider) {
			return fmt.Errorf("provider must match destination runtime provider")
		}
		providerKey := c.Provider
		if providerKey == "agy" {
			providerKey = "antigravity"
		}
		s.ResourceKey = "quota:" + providerKey
	case "runtime.online":
		id, err := util.ParseUUID(c.RuntimeID)
		if err != nil {
			return fmt.Errorf("runtime_id must be a runtime UUID")
		}
		rt, err := h.Queries.GetAgentRuntime(ctx, id)
		member, me := h.getWorkspaceMember(ctx, uuidToString(s.CreatorUserID), ws)
		if err != nil || me != nil || rt.WorkspaceID != s.WorkspaceID || !canUseRuntimeForAgent(member, rt) {
			return fmt.Errorf("runtime not accessible")
		}
		c.RuntimeID = uuidToString(id)
		s.ResourceKey = "runtime:" + c.RuntimeID
	case "compute.finished":
		if c.JobID == "" || len(c.JobID) > 128 || (c.TerminalState != "" && !terminalComputeEvent(c.TerminalState)) {
			return fmt.Errorf("job_id and valid terminal state required")
		}
		owner, err := h.eventComputeOwner(ctx, s.WorkspaceID, c.JobID)
		// Local submission returns before the next daemon report. An active
		// task can register a UUID prospectively, bound to its own task ID.
		// A later report must prove that precise owner before any wake.
		if errors.Is(err, pgx.ErrNoRows) && s.SourceTaskID.Valid {
			if _, parseErr := util.ParseUUID(c.JobID); parseErr != nil {
				return fmt.Errorf("unknown compute job")
			}
			c.ExpectedOwnerTaskID = uuidToString(s.SourceTaskID)
		} else if err != nil || owner.AgentID != s.AgentID || owner.IssueID != s.IssueID || owner.ChatSessionID != s.ChatSessionID {
			return fmt.Errorf("compute job not accessible in destination conversation")
		} else {
			nodeScoped, err := h.Queries.IsPropositionNodeRun(ctx, owner.ID)
			if err != nil || nodeScoped {
				return fmt.Errorf("compute job conversation is not supported")
			}
			c.ExpectedOwnerTaskID = uuidToString(owner.ID)
		}
		s.ResourceKey = "job:" + ws + ":" + c.JobID
	case "compute.capacity":
		if c.Host == "" || len(c.Host) > 256 || !(c.MinCores > 0) || c.MinMemoryBytes <= 0 {
			return fmt.Errorf("host, positive min_cores and min_memory_bytes required")
		}
		candidate, ok := h.eventHost(ctx, s.WorkspaceID, c.Host)
		if !ok {
			return fmt.Errorf("unknown or ambiguous compute host; use daemon ID")
		}
		c.Host = candidate.DaemonID
		hostKey := candidate.MachineID
		if hostKey == "" {
			hostKey = candidate.DaemonID
		}
		s.ResourceKey = "host:" + hostKey
	default:
		return fmt.Errorf("unsupported condition: %s", c.Kind)
	}
	return nil
}

func terminalComputeEvent(status string) bool {
	return status == "succeeded" || status == "failed" || status == "cancelled"
}

func (h *Handler) eventComputeOwner(ctx context.Context, ws pgtype.UUID, jobID string) (db.AgentTaskQueue, error) {
	var id pgtype.UUID
	err := h.DB.QueryRow(ctx, "SELECT owner_task_id FROM compute_event WHERE workspace_id=$1 AND job_id=$2", ws, jobID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		_, jobs := h.computeStore().snapshot(uuidToString(ws))
		for _, job := range jobs {
			if job.ID == jobID {
				id, err = util.ParseUUID(job.OwnerTaskID)
				break
			}
		}
	}
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	return h.Queries.GetAgentTaskInWorkspace(ctx, db.GetAgentTaskInWorkspaceParams{ID: id, WorkspaceID: ws})
}

type eventHostSnapshot struct {
	DaemonID     string
	MachineID    string
	Hostname     string
	FreeCores    pgtype.Float8
	MemAvailable pgtype.Int8
	ReportedAt   time.Time
}

func (h *Handler) eventHost(ctx context.Context, ws pgtype.UUID, host string) (eventHostSnapshot, bool) {
	rows, err := h.DB.Query(ctx, `SELECT daemon_id,machine_id,hostname,free_cores,mem_available_bytes,reported_at
        FROM event_compute_host WHERE workspace_id=$1 AND (daemon_id=$2 OR lower(hostname)=lower($2))
        AND reported_at>now()-interval '24 hours'`, ws, host)
	if err != nil {
		return eventHostSnapshot{}, false
	}
	defer rows.Close()
	var found eventHostSnapshot
	matches := 0
	for rows.Next() {
		var candidate eventHostSnapshot
		if err = rows.Scan(&candidate.DaemonID, &candidate.MachineID, &candidate.Hostname, &candidate.FreeCores, &candidate.MemAvailable, &candidate.ReportedAt); err != nil {
			return eventHostSnapshot{}, false
		}
		if candidate.DaemonID == host {
			return candidate, true
		}
		found = candidate
		matches++
	}
	return found, matches == 1 && rows.Err() == nil
}

func (h *Handler) ListEventSubscriptions(w http.ResponseWriter, r *http.Request) {
	ws, user, task, ok := h.eventActor(w, r)
	if !ok {
		return
	}
	rows, err := h.DB.Query(r.Context(), "SELECT "+eventFields+" FROM event_subscription WHERE workspace_id=$1 AND creator_user_id=$2 AND ($3::uuid IS NULL OR (agent_id=$3 AND issue_id IS NOT DISTINCT FROM $4 AND chat_session_id IS NOT DISTINCT FROM $5)) ORDER BY created_at DESC,id DESC LIMIT 200", ws, user, task.AgentID, task.IssueID, task.ChatSessionID)
	if err != nil {
		writeError(w, 500, "cannot list subscriptions")
		return
	}
	defer rows.Close()
	out := []eventSubscription{}
	for rows.Next() {
		s, err := scanEvent(rows)
		if err != nil {
			writeError(w, 500, "cannot list subscriptions")
			return
		}
		out = append(out, s)
	}
	if rows.Err() != nil {
		writeError(w, 500, "cannot list subscriptions")
		return
	}
	writeJSON(w, 200, out)
}

func (h *Handler) GetEventSubscription(w http.ResponseWriter, r *http.Request) {
	h.eventDetail(w, r, false)
}
func (h *Handler) CancelEventSubscription(w http.ResponseWriter, r *http.Request) {
	h.eventDetail(w, r, true)
}

func (h *Handler) eventDetail(w http.ResponseWriter, r *http.Request, cancel bool) {
	ws, user, task, ok := h.eventActor(w, r)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "subscriptionId"), "subscription_id")
	if !ok {
		return
	}
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, 500, "cannot load subscription")
		return
	}
	defer tx.Rollback(ctx)
	s, err := scanEvent(tx.QueryRow(ctx, "SELECT "+eventFields+" FROM event_subscription WHERE id=$1 AND workspace_id=$2 AND creator_user_id=$3 AND ($4::uuid IS NULL OR (agent_id=$4 AND issue_id IS NOT DISTINCT FROM $5 AND chat_session_id IS NOT DISTINCT FROM $6)) FOR UPDATE", id, ws, user, task.AgentID, task.IssueID, task.ChatSessionID))
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 404, "subscription not found")
		return
	}
	if err != nil {
		writeError(w, 500, "cannot load subscription")
		return
	}
	if cancel && s.Status != "waiting" {
		writeError(w, 409, "event is no longer waiting")
		return
	}
	changed := cancel && s.Status == "waiting"
	if changed {
		s, err = scanEvent(tx.QueryRow(ctx, "UPDATE event_subscription SET status='cancelled',finished_at=now() WHERE id=$1 RETURNING "+eventFields, id))
		if err != nil {
			writeError(w, 500, "cannot cancel subscription")
			return
		}
	}
	if tx.Commit(ctx) != nil {
		writeError(w, 500, "cannot finish subscription request")
		return
	}
	if changed {
		h.publishEventWaitingChanged(s)
	}
	writeJSON(w, 200, s)
}

func waitPriority(name string) (int32, bool) {
	for i, p := range []string{"none", "low", "medium", "high", "urgent"} {
		if p == name {
			return int32(i), true
		}
	}
	return 0, false
}
func waitPriorityName(value int32) string {
	names := []string{"none", "low", "medium", "high", "urgent"}
	if value < 0 {
		return names[0]
	}
	if value > 4 {
		return names[4]
	}
	return names[value]
}
