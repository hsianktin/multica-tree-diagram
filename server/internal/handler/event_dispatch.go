package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentquota"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const EventSweepInterval = 15 * time.Second
const eventResourceCooldown = time.Minute
const eventBatchSize = 24

// Use the same source and metered windows as the dispatch view, with the
// stricter requirement that every blocking text window has a known allowance.
func eventQuotaReady(snapshot agentquota.Response, provider string, minRemaining float64, now time.Time) (map[string]any, bool) {
	if provider != "antigravity" && provider != "agy" && (!snapshot.Configured || snapshot.Error != "") {
		return nil, false
	}
	mappedAccount := agentquota.RuntimeAccountMappings()[provider]
	for _, src := range snapshot.AllowanceFor(provider) {
		if snapshot.Providers[src.Source].Stale || src.Status != agentquota.AllowanceAvailable || src.Incomplete || src.ReadAt == nil || src.Tightest == nil || src.Tightest.Remaining == nil {
			continue
		}
		at, err := time.Parse(time.RFC3339, *src.ReadAt)
		if err != nil || at.After(now) || now.Sub(at) > 2*time.Minute {
			continue
		}
		remaining := *src.Tightest.Remaining
		known := mappedAccount == ""
		// Account-level holds and missing windows are skipped by the visual
		// tightest-window helper but must block an automatic wake.
		for _, account := range snapshot.Accounts {
			if account.Provider != src.Account {
				continue
			}
			if account.Error != "" || (mappedAccount != "" && account.ReadAt == nil) {
				known = false
				break
			}
			known = true
			if account.Resets != nil && account.Resets.Until != "" {
				until, e := time.Parse(time.RFC3339, account.Resets.Until)
				if e != nil || until.After(now) {
					known = false
					break
				}
			}
			for _, w := range account.Windows {
				if w.Aside || w.Unlimited || (w.Text != nil && !*w.Text) || (w.Lane != "" && w.Lane != "text") {
					continue
				}
				if w.RemainingMissing || !(w.Remaining >= 0 && w.Remaining <= 100) || (w.Display != nil && strings.EqualFold(strings.TrimSpace(*w.Display), "unknown")) {
					known = false
					break
				}
				remaining = min(remaining, w.Remaining)
			}
		}
		for _, w := range src.Windows {
			if w.Remaining == nil {
				known = false
				break
			}
			remaining = min(remaining, *w.Remaining)
		}
		if known && remaining >= minRemaining {
			return map[string]any{"provider": provider, "account": src.Account, "remaining": remaining, "observed_at": at}, true
		}
	}
	return nil, false
}

func (h *Handler) eventRuntimeOnline(ctx context.Context, rt db.AgentRuntime, now time.Time) bool {
	if rt.Status != "online" {
		return false
	}
	if h.LivenessStore != nil {
		if alive, ok := h.LivenessStore.IsAliveBatch(ctx, []string{uuidToString(rt.ID)}); ok && alive[uuidToString(rt.ID)] {
			return true
		}
	}
	return rt.LastSeenAt.Valid && !rt.LastSeenAt.Time.After(now) && now.Sub(rt.LastSeenAt.Time) <= time.Duration(service.RuntimeClaimFreshnessSeconds)*time.Second
}

// The report's authenticated workspace is the partition. Validate the task
// lineage before persisting a terminal fact; the daemon may repeat it forever.
func (h *Handler) recordComputeEvents(ctx context.Context, rep computeReport) error {
	ws, err := util.ParseUUID(rep.WorkspaceID)
	if err != nil {
		return err
	}
	type terminalJob struct {
		JobID        string `json:"job_id"`
		OwnerTaskID  string `json:"owner_task_id"`
		OwnerIssueID string `json:"owner_issue_id"`
		OwnerAgentID string `json:"owner_agent_id"`
		Status       string `json:"status"`
	}
	jobs := make([]terminalJob, 0)
	for _, job := range rep.Jobs {
		if !terminalComputeEvent(job.Status) || len(job.ID) > 128 {
			continue
		}
		owner, err := util.ParseUUID(job.OwnerTaskID)
		if err != nil || !owner.Valid {
			continue
		}
		jobs = append(jobs, terminalJob{job.ID, uuidToString(owner), job.OwnerIssueID, job.OwnerAgentID, job.Status})
	}
	if len(jobs) == 0 {
		return nil
	}
	raw, err := json.Marshal(jobs)
	if err != nil {
		return err
	}
	_, err = h.DB.Exec(ctx, `WITH ws AS (SELECT id FROM workspace WHERE id=$1 FOR KEY SHARE)
        INSERT INTO compute_event (workspace_id,job_id,owner_task_id,status)
        SELECT ws.id,j.job_id,t.id,j.status FROM ws
        CROSS JOIN jsonb_to_recordset($2::jsonb) AS j(job_id text,owner_task_id uuid,owner_issue_id text,owner_agent_id text,status text)
        JOIN agent_task_queue t ON t.id=j.owner_task_id
        JOIN agent a ON a.id=t.agent_id AND a.workspace_id=ws.id
        WHERE t.issue_id::text=j.owner_issue_id AND t.agent_id::text=j.owner_agent_id
        ON CONFLICT (workspace_id,job_id) DO NOTHING`, ws, raw)
	return err
}

// Persist only the capacity observation needed for waits. No placement or
// reservation is made here. A missing measurement replaces any former value.
func (h *Handler) recordEventHost(ctx context.Context, rep computeReport) error {
	ws, err := util.ParseUUID(rep.WorkspaceID)
	if err != nil {
		return err
	}
	var load computeHostLoad
	var fields map[string]json.RawMessage
	valid := json.Unmarshal(rep.Host, &load) == nil && json.Unmarshal(rep.Host, &fields) == nil
	for _, name := range []string{"cpus", "load1", "jobs_cores", "mem_available_bytes"} {
		if len(fields[name]) == 0 || string(fields[name]) == "null" {
			valid = false
		}
	}
	valid = valid && load.CPUs > 0 && load.Load1 >= 0 && load.JobsCores >= 0 && load.MemAvailable >= 0
	free := pgtype.Float8{Float64: float64(load.CPUs) - max(load.Load1, float64(load.JobsCores)), Valid: valid}
	memory := pgtype.Int8{Int64: load.MemAvailable, Valid: valid}
	_, err = h.DB.Exec(ctx, `WITH ws AS (SELECT id FROM workspace WHERE id=$1 FOR KEY SHARE)
        INSERT INTO event_compute_host (workspace_id,daemon_id,machine_id,hostname,free_cores,mem_available_bytes)
        SELECT ws.id,$2,$3,$4,$5,$6 FROM ws
        ON CONFLICT (workspace_id,daemon_id) DO UPDATE SET machine_id=EXCLUDED.machine_id,hostname=EXCLUDED.hostname,
        free_cores=EXCLUDED.free_cores,mem_available_bytes=EXCLUDED.mem_available_bytes,reported_at=now()`, ws, rep.DaemonID, strings.TrimSpace(rep.MachineID), rep.Hostname, free, memory)
	return err
}

// Every replica can run this sweep. A transaction-scoped advisory lock
// serializes bounded batches, resource throttling and callback coordination.
// Queue insertion and outcome commit together; a crashed transaction leaves the
// subscription waiting. Notifications after commit are best-effort like other
// queue producers (normal daemon claims recover a missed hint).
func (h *Handler) SweepEventSubscriptions(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	if err := h.rearmComputeContinuations(ctx); err != nil {
		slog.Warn("compute continuation handoff failed", "error", err)
		return
	}
	quotas := map[string]agentquota.Response{}
	for i := 0; i < eventBatchSize; i++ {
		worked, err := h.sweepOneEvent(ctx, quotas)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("event subscription sweep failed", "error", err)
			}
			return
		}
		if !worked {
			return
		}
	}
}

// A wake receipt is provisional while its queue row or inherited retry is
// pending. Return it to the durable wait when the assignee or authority changes.
// The claim query locks the same assignment before claiming a continuation.
func (h *Handler) rearmComputeContinuations(ctx context.Context) error {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = lockEvents(ctx, tx); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `WITH stale AS (
		SELECT e.workspace_id,e.job_id,e.wake_task_id,t.id AS retire_task_id
		FROM compute_event e
		JOIN agent_task_queue t ON t.id=e.wake_task_id OR (
			t.trigger_evidence_kind='event_subscription' AND EXISTS (
				SELECT 1 FROM event_subscription es WHERE es.id=t.trigger_evidence_ref_id AND es.task_id=e.wake_task_id
				  AND es.condition->>'kind'='compute.finished'
			)
		)
		JOIN issue i ON i.id=t.issue_id AND i.workspace_id=e.workspace_id
		WHERE t.status IN ('queued','deferred') AND (
			i.assignee_type IS DISTINCT FROM 'agent'
			OR i.assignee_id IS DISTINCT FROM t.agent_id
			OR NOT EXISTS (
				SELECT 1 FROM agent recipient
				JOIN member originator ON originator.workspace_id=i.workspace_id AND originator.user_id=t.originator_user_id
				WHERE recipient.id=i.assignee_id AND recipient.workspace_id=i.workspace_id AND recipient.archived_at IS NULL
				  AND (recipient.owner_id=t.originator_user_id OR (
					recipient.permission_mode='public_to' AND EXISTS (
						SELECT 1 FROM agent_invocation_target ait WHERE ait.agent_id=recipient.id
						  AND (ait.target_type='workspace' OR (ait.target_type='member' AND ait.target_id=t.originator_user_id))
					)
				  ))
			)
			OR COALESCE((SELECT ist.category FROM issue_status ist
				WHERE ist.workspace_id=i.workspace_id AND ist.key=i.status), i.status) IN ('done','cancelled')
		)
		ORDER BY e.observed_at LIMIT 24 FOR UPDATE OF e,t SKIP LOCKED
	), retired AS (
		UPDATE agent_task_queue t SET status='cancelled', completed_at=now(),prepare_lease_expires_at=NULL
		FROM stale WHERE t.id=stale.retire_task_id AND t.status IN ('queued','deferred')
		RETURNING t.id
	), released AS (
		UPDATE compute_event e SET wake_task_id=NULL FROM stale,retired
		WHERE e.workspace_id=stale.workspace_id AND e.job_id=stale.job_id
		  AND retired.id=stale.retire_task_id RETURNING stale.wake_task_id
	), reopened AS (
		UPDATE event_subscription s SET status='waiting',next_check_at=now(),finished_at=NULL,task_id=NULL
		FROM released WHERE s.task_id=released.wake_task_id AND s.status='queued'
	)
	SELECT DISTINCT stale.workspace_id,retired.id FROM stale JOIN retired ON retired.id=stale.retire_task_id`)
	if err != nil {
		return err
	}
	cancelled := map[string][]pgtype.UUID{}
	for rows.Next() {
		var workspace, task pgtype.UUID
		if err := rows.Scan(&workspace, &task); err != nil {
			rows.Close()
			return err
		}
		cancelled[uuidToString(workspace)] = append(cancelled[uuidToString(workspace)], task)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	for workspace, ids := range cancelled {
		tasks := make([]db.AgentTaskQueue, 0, len(ids))
		for _, id := range ids {
			task, err := h.Queries.GetAgentTask(ctx, id)
			if err != nil {
				slog.Warn("cannot load retired compute wake", "task_id", id, "error", err)
				continue
			}
			tasks = append(tasks, task)
		}
		h.TaskService.BroadcastCancelledTasks(ctx, workspace, tasks)
	}
	return nil
}

func (h *Handler) sweepOneEvent(ctx context.Context, quotas map[string]agentquota.Response) (worked bool, retErr error) {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if err = lockEvents(ctx, tx); err != nil {
		return false, err
	}

	s, err := scanEvent(tx.QueryRow(ctx, "SELECT "+eventFields+" FROM event_subscription WHERE status='waiting' AND next_check_at<=now() ORDER BY LEAST(4, COALESCE(priority,2) + priority_bypasses) DESC,created_at,id LIMIT 1 FOR UPDATE SKIP LOCKED"))
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var unavailableComment db.CreateCommentRow
	var unavailableInbox db.InboxItem
	commitFinished := func() error {
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		h.publishEventWaitingChanged(s)
		if unavailableComment.ID.Valid {
			h.publish(protocol.EventCommentCreated, uuidToString(s.WorkspaceID), "system", "", map[string]any{
				"comment":        commentToResponse(unavailableComment.Comment(), nil, nil),
				"issue_revision": unavailableComment.IssueRevision,
			})
		}
		if unavailableInbox.ID.Valid {
			h.publish(protocol.EventInboxNew, uuidToString(s.WorkspaceID), "system", "", map[string]any{"item": inboxToResponse(unavailableInbox)})
		}
		return nil
	}
	if !s.Priority.Valid {
		s.Priority = pgtype.Int4{Int32: 2, Valid: true}
	}
	now := time.Now()
	// A failed queue insert (for example a concurrent ordinary enqueue) rolls
	// back the entire event. Rotate its retry separately so other due events
	// still get evaluated on the next tick.
	defer func() {
		if retErr == nil {
			return
		}
		_ = tx.Rollback(ctx)
		if ctx.Err() == nil {
			_, _ = h.DB.Exec(ctx, "UPDATE event_subscription SET next_check_at=now()+interval '1 minute' WHERE id=$1 AND status='waiting' AND next_check_at<=now()", s.ID)
		}
	}()
	// Rotate unready entries so an exhausted provider cannot starve other
	// conditions. A resource gets at most one wake per minute across replicas.
	if _, err = tx.Exec(ctx, "UPDATE event_subscription SET next_check_at=now()+interval '1 minute' WHERE id=$1", s.ID); err != nil {
		return false, err
	}
	if s.ExpiresAt.Valid && !s.ExpiresAt.Time.After(now) {
		err = finishEvent(ctx, tx, s.ID, "expired", nil, pgtype.UUID{})
		if err != nil {
			return false, err
		}
		return true, commitFinished()
	}
	q := h.Queries.WithTx(tx)
	ws := uuidToString(s.WorkspaceID)
	// An issue-owned compute wait follows the conversation. Keep the stored
	// submitter and subscription intact, and resolve the recipient under the
	// issue row lock only after terminal evidence exists.
	computeHandoff := s.Condition.Kind == "compute.finished" && s.IssueID.Valid && !s.DelegationAgentID.Valid
	var computeDestination db.Issue
	var computeOriginator pgtype.UUID
	recordUnavailable := func(reason string) error {
		evidence := map[string]any{"reason": reason}
		if computeHandoff {
			evidence["job_id"] = s.Condition.JobID
		}
		if err := finishEvent(ctx, tx, s.ID, "unavailable", evidence, pgtype.UUID{}); err != nil {
			return err
		}
		if computeHandoff && computeDestination.ID.Valid {
			var err error
			unavailableComment, unavailableInbox, err = h.recordUnavailableComputeContinuation(ctx, q, s, computeDestination, computeOriginator, reason)
			return err
		}
		return nil
	}
	if computeHandoff {
		var ownerID pgtype.UUID
		if err = tx.QueryRow(ctx, "SELECT owner_task_id FROM compute_event WHERE workspace_id=$1 AND job_id=$2", s.WorkspaceID, s.Condition.JobID).Scan(&ownerID); errors.Is(err, pgx.ErrNoRows) {
			return true, tx.Commit(ctx)
		} else if err != nil {
			return false, err
		}
		owner, ownerErr := q.GetAgentTaskInWorkspace(ctx, db.GetAgentTaskInWorkspaceParams{ID: ownerID, WorkspaceID: s.WorkspaceID})
		if ownerErr != nil && !errors.Is(ownerErr, pgx.ErrNoRows) {
			return false, ownerErr
		}
		if _, err = tx.Exec(ctx, "SELECT id FROM issue WHERE id=$1 AND workspace_id=$2 FOR SHARE", s.IssueID, s.WorkspaceID); err != nil {
			return false, err
		}
		destination, issueErr := q.GetIssue(ctx, s.IssueID)
		if issueErr != nil && !errors.Is(issueErr, pgx.ErrNoRows) {
			return false, issueErr
		}
		validOwner := ownerErr == nil && owner.OriginatorUserID.Valid && owner.IssueID == s.IssueID && !owner.ChatSessionID.Valid &&
			((s.Condition.ExpectedOwnerTaskID != "" && s.Condition.ExpectedOwnerTaskID == uuidToString(ownerID)) ||
				(s.Condition.ExpectedOwnerTaskID == "" && owner.AgentID == s.AgentID))
		if validOwner {
			nodeScoped, err := q.IsPropositionNodeRun(ctx, owner.ID)
			if err != nil {
				return false, err
			}
			validOwner = !nodeScoped
		}
		if validOwner && issueErr == nil && destination.WorkspaceID == s.WorkspaceID {
			computeDestination = destination
			computeOriginator = owner.OriginatorUserID
		}
		status := issuestatus.Effective(ctx, q, s.WorkspaceID, destination.Status)
		if !validOwner || issueErr != nil || destination.WorkspaceID != s.WorkspaceID ||
			destination.AssigneeType.String != "agent" || !destination.AssigneeID.Valid ||
			status == "done" || status == "cancelled" {
			if err = recordUnavailable("compute conversation has no eligible continuation destination"); err != nil {
				return false, err
			}
			return true, commitFinished()
		}
		s.AgentID = destination.AssigneeID
		s.CreatorUserID = owner.OriginatorUserID
		s.SourceTaskID = owner.ID
	}
	agent, err := q.GetAgent(ctx, s.AgentID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	_, memberErr := h.getWorkspaceMember(ctx, uuidToString(s.CreatorUserID), ws)
	if memberErr != nil && !errors.Is(memberErr, pgx.ErrNoRows) {
		return false, memberErr
	}
	if err != nil || memberErr != nil || agent.WorkspaceID != s.WorkspaceID || agent.ArchivedAt.Valid || (computeHandoff && !agent.RuntimeID.Valid) || !h.eventInvokeAllowed(ctx, s, agent) {
		if err = recordUnavailable("destination authorization or agent removed"); err != nil {
			return false, err
		}
		return true, commitFinished()
	}
	var issue db.Issue
	var chat db.ChatSession
	if s.IssueID.Valid {
		if s.DelegationAgentID.Valid {
			// Serialize dispatch with assignment changes in either conversation.
			if _, err = tx.Exec(ctx, "SELECT id FROM issue WHERE workspace_id=$1 AND id IN ($2,$3) ORDER BY id FOR SHARE", s.WorkspaceID, s.IssueID, s.DelegationIssueID); err != nil {
				return false, err
			}
		}
		issue, err = q.GetIssue(ctx, s.IssueID)
		if err == nil && issue.WorkspaceID != s.WorkspaceID {
			err = pgx.ErrNoRows
		}
	} else {
		chat, err = q.GetChatSession(ctx, s.ChatSessionID)
		if err == nil && (chat.WorkspaceID != s.WorkspaceID || chat.AgentID != s.AgentID || chat.CreatorID != s.CreatorUserID || chat.Status == "archived") {
			err = pgx.ErrNoRows
		}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		if err = finishEvent(ctx, tx, s.ID, "unavailable", map[string]any{"reason": "conversation removed or inaccessible"}, pgtype.UUID{}); err != nil {
			return false, err
		}
		return true, commitFinished()
	}
	if err != nil {
		return false, err
	}
	if s.DelegationAgentID.Valid && issue.ProjectID.Valid {
		if _, err = tx.Exec(ctx, "SELECT id FROM project WHERE id=$1 AND workspace_id=$2 FOR SHARE", issue.ProjectID, s.WorkspaceID); err != nil {
			return false, err
		}
	}
	if s.DelegationAgentID.Valid {
		allowed, err := h.eventDelegationAllowed(ctx, q, s, issue)
		if err != nil {
			return false, err
		}
		if !allowed {
			if err = finishEvent(ctx, tx, s.ID, "unavailable", map[string]any{"reason": "delegation authority or assignment changed"}, pgtype.UUID{}); err != nil {
				return false, err
			}
			return true, commitFinished()
		}
	}
	if s.Condition.Kind == "quota.available" {
		runtime, err := q.GetAgentRuntime(ctx, agent.RuntimeID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return false, err
		}
		if err != nil || !strings.EqualFold(runtime.Provider, s.Condition.Provider) {
			if err = finishEvent(ctx, tx, s.ID, "unavailable", map[string]any{"reason": "destination provider changed"}, pgtype.UUID{}); err != nil {
				return false, err
			}
			return true, commitFinished()
		}
	}
	var evidence map[string]any
	var existingWake, callbackComment pgtype.UUID
	switch s.Condition.Kind {
	case "quota.available":
		key := agentquota.RuntimeResourceKey(s.Condition.Provider)
		if key != s.ResourceKey {
			if _, err = tx.Exec(ctx, "UPDATE event_subscription SET resource_key=$2 WHERE id=$1", s.ID, key); err != nil {
				return false, err
			}
			s.ResourceKey = key
		}
		snapshot, ok := quotas[ws]
		if !ok {
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
			snapshot = h.loadAgentQuota(req, ws)
			quotas[ws] = snapshot
		}
		evidence, _ = eventQuotaReady(snapshot, s.Condition.Provider, s.Condition.MinRemaining, time.Now())
	case "runtime.online":
		runtime, err := q.GetAgentRuntime(ctx, parseUUID(s.Condition.RuntimeID))
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return false, err
		}
		allowed, watchErr := h.eventCanWatchRuntime(ctx, s, runtime)
		if watchErr != nil {
			return false, watchErr
		}
		if err != nil || !allowed {
			if err = finishEvent(ctx, tx, s.ID, "unavailable", map[string]any{"reason": "watched runtime removed or inaccessible"}, pgtype.UUID{}); err != nil {
				return false, err
			}
			return true, commitFinished()
		}
		if h.eventRuntimeOnline(ctx, runtime, now) {
			evidence = map[string]any{"runtime_id": s.Condition.RuntimeID, "online": true, "observed_at": now}
		}
	case "compute.capacity":
		if c, ok := h.eventHost(ctx, s.WorkspaceID, s.Condition.Host); ok && c.FreeCores.Valid && c.MemAvailable.Valid &&
			!c.ReportedAt.After(now) && now.Sub(c.ReportedAt) <= computeHostStaleAfter &&
			c.FreeCores.Float64 >= s.Condition.MinCores && c.MemAvailable.Int64 >= s.Condition.MinMemoryBytes {
			evidence = map[string]any{"daemon_id": c.DaemonID, "free_cores": c.FreeCores.Float64, "mem_available_bytes": c.MemAvailable.Int64, "observed_at": c.ReportedAt, "advisory": true}
			hostKey := c.MachineID
			if hostKey == "" {
				hostKey = c.DaemonID
			}
			key := "host:" + hostKey
			if s.ResourceKey != key {
				if _, err = tx.Exec(ctx, "UPDATE event_subscription SET resource_key=$2 WHERE id=$1", s.ID, key); err != nil {
					return false, err
				}
				s.ResourceKey = key
			}
		}
	case "compute.finished":
		var ownerID pgtype.UUID
		var status string
		var observed time.Time
		err = tx.QueryRow(ctx, "SELECT owner_task_id,status,observed_at,wake_task_id,callback_comment_id FROM compute_event WHERE workspace_id=$1 AND job_id=$2 FOR UPDATE", s.WorkspaceID, s.Condition.JobID).Scan(&ownerID, &status, &observed, &existingWake, &callbackComment)
		if errors.Is(err, pgx.ErrNoRows) {
			return true, tx.Commit(ctx)
		}
		if err != nil {
			return false, err
		}
		owner, err := q.GetAgentTaskInWorkspace(ctx, db.GetAgentTaskInWorkspaceParams{ID: ownerID, WorkspaceID: s.WorkspaceID})
		if err != nil || (!computeHandoff && owner.AgentID != s.AgentID) || owner.IssueID != s.IssueID || owner.ChatSessionID != s.ChatSessionID || (s.Condition.ExpectedOwnerTaskID != "" && s.Condition.ExpectedOwnerTaskID != uuidToString(ownerID)) {
			if err = finishEvent(ctx, tx, s.ID, "unavailable", map[string]any{"reason": "job owner no longer accessible"}, pgtype.UUID{}); err != nil {
				return false, err
			}
			return true, commitFinished()
		}
		evidence = map[string]any{"job_id": s.Condition.JobID, "terminal_state": status, "observed_at": observed}
		if s.Condition.TerminalState != "" && s.Condition.TerminalState != status {
			if err = finishEvent(ctx, tx, s.ID, "unavailable", evidence, pgtype.UUID{}); err != nil {
				return false, err
			}
			return true, commitFinished()
		}
		if existingWake.Valid {
			if err = finishEvent(ctx, tx, s.ID, "queued", evidence, existingWake); err != nil {
				return false, err
			}
			return true, commitFinished()
		}
	}
	if evidence == nil {
		return true, tx.Commit(ctx)
	}
	// Keep ready work waiting through an offline destination. Otherwise the
	// ordinary runtime sweeper can retire a queued task before it reconnects.
	runtimeID := agent.RuntimeID
	if chat.RuntimeID.Valid {
		runtimeID = chat.RuntimeID
	}
	runtime, err := q.GetAgentRuntime(ctx, runtimeID)
	if computeHandoff && errors.Is(err, pgx.ErrNoRows) {
		if err = recordUnavailable("destination runtime removed"); err != nil {
			return false, err
		}
		return true, commitFinished()
	}
	if err != nil || !h.eventRuntimeOnline(ctx, runtime, now) {
		return true, tx.Commit(ctx)
	}
	// Serialize with chat sends and completion; issue insert uses the
	// existing unique pending-slot fence as the final concurrent guard.
	if s.ChatSessionID.Valid {
		if _, err = tx.Exec(ctx, "SELECT id FROM chat_session WHERE id=$1 FOR UPDATE", s.ChatSessionID); err != nil {
			return false, err
		}
	}
	var busy bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM agent_task_queue
        WHERE agent_id=$1 AND issue_id IS NOT DISTINCT FROM $2 AND chat_session_id IS NOT DISTINCT FROM $3
        AND status IN ('queued','dispatched','running','waiting_local_directory','deferred'))`, s.AgentID, s.IssueID, s.ChatSessionID).Scan(&busy); err != nil {
		return false, err
	}
	if busy {
		return true, tx.Commit(ctx)
	}
	if s.SourceTaskID.Valid && !s.DelegationAgentID.Valid {
		if _, err := q.GetAgentTaskInWorkspace(ctx, db.GetAgentTaskInWorkspaceParams{ID: s.SourceTaskID, WorkspaceID: s.WorkspaceID}); err != nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				return false, err
			}
			if err = finishEvent(ctx, tx, s.ID, "unavailable", map[string]any{"reason": "source task no longer exists"}, pgtype.UUID{}); err != nil {
				return false, err
			}
			return true, commitFinished()
		}
	}
	bypass := func() error {
		if _, err := tx.Exec(ctx, "UPDATE event_subscription SET priority_bypasses=LEAST(4,priority_bypasses+1) WHERE id=$1", s.ID); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	// Due retries and subscriptions share the same resource ordering. The retry
	// promotion path reciprocally defers to higher-ranked due subscriptions.
	if s.Condition.Kind == "quota.available" || s.Condition.Kind == "runtime.online" {
		var higherRetry bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(
          SELECT 1 FROM agent_task_queue retry
          JOIN agent_task_queue failed ON failed.id=COALESCE(retry.retry_of_task_id,retry.parent_task_id)
          JOIN agent_runtime runtime ON runtime.id=retry.runtime_id
          WHERE retry.status='deferred' AND retry.fire_at<=now()
            AND (retry.retry_of_task_id IS NOT NULL OR (retry.attempt>1 AND retry.parent_task_id IS NOT NULL))
            AND runtime.status='online' AND COALESCE(runtime.last_seen_at,runtime.updated_at)>=now()-make_interval(secs=>$4)
            AND CASE
              WHEN failed.failure_reason IN ('runtime_offline','runtime_recovery') THEN 'runtime:'||retry.runtime_id::text
              WHEN failed.failure_reason IN ('agent_error.provider_quota_limit','agent_error.provider_capacity_or_rate_limit') THEN 'quota:'||COALESCE($6::jsonb->>lower(runtime.provider), CASE lower(runtime.provider) WHEN 'agy' THEN 'antigravity' ELSE lower(runtime.provider) END)
            END=$1
            AND (LEAST(4,retry.priority+retry.priority_bypasses),-extract(epoch FROM retry.created_at))
              > (LEAST(4,$2::integer+$5::integer),-extract(epoch FROM $3::timestamptz))
            AND NOT EXISTS (SELECT 1 FROM agent_task_queue occupant WHERE occupant.agent_id=retry.agent_id
              AND occupant.issue_id IS NOT DISTINCT FROM retry.issue_id AND occupant.chat_session_id IS NOT DISTINCT FROM retry.chat_session_id
              AND occupant.id<>retry.id AND occupant.status IN ('queued','dispatched','running','waiting_local_directory'))
        )`, s.ResourceKey, s.Priority.Int32, s.CreatedAt, float64(service.RuntimeClaimFreshnessSeconds), s.PriorityBypasses, agentquota.RuntimeAccountMappingsJSON()).Scan(&higherRetry)
		if err != nil {
			return false, err
		}
		if higherRetry {
			return true, bypass()
		}
	}

	if s.Condition.Kind == "compute.capacity" || s.Condition.Kind == "quota.available" {
		var recent bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM event_subscription WHERE
            CASE WHEN condition->>'kind'='quota.available' THEN 'quota:'||COALESCE($3::jsonb->>lower(condition->>'provider'), CASE lower(condition->>'provider') WHEN 'agy' THEN 'antigravity' ELSE lower(condition->>'provider') END)
            ELSE resource_key END=$1 AND status='queued' AND finished_at>now()-make_interval(secs=>$2))`, s.ResourceKey, eventResourceCooldown.Seconds(), agentquota.RuntimeAccountMappingsJSON()).Scan(&recent); err != nil {
			return false, err
		}
		if recent {
			return true, bypass()
		}
	}
	task, message, chatMessage, err := h.enqueueEvent(ctx, q, s, issue, chat, runtimeID, callbackComment, evidence)
	if err != nil {
		return false, err
	}
	if s.PriorityBypasses > 0 {
		if _, err = tx.Exec(ctx, "UPDATE agent_task_queue SET priority_bypasses=$2 WHERE id=$1", task.ID, s.PriorityBypasses); err != nil {
			return false, err
		}
	}
	// Only a confirmed release can age a due, healthy retry on this resource.
	if s.Condition.Kind == "quota.available" || s.Condition.Kind == "runtime.online" {
		if _, err = tx.Exec(ctx, `UPDATE agent_task_queue SET priority_bypasses=LEAST(4,priority_bypasses+1)
          WHERE id IN (SELECT retry.id FROM agent_task_queue retry
            JOIN agent_task_queue failed ON failed.id=COALESCE(retry.retry_of_task_id,retry.parent_task_id)
            JOIN agent_runtime runtime ON runtime.id=retry.runtime_id
            WHERE retry.status='deferred' AND retry.fire_at<=now()
              AND (retry.retry_of_task_id IS NOT NULL OR (retry.attempt>1 AND retry.parent_task_id IS NOT NULL))
              AND runtime.status='online' AND COALESCE(runtime.last_seen_at,runtime.updated_at)>=now()-make_interval(secs=>$2)
              AND CASE WHEN failed.failure_reason IN ('runtime_offline','runtime_recovery') THEN 'runtime:'||retry.runtime_id::text
                WHEN failed.failure_reason IN ('agent_error.provider_quota_limit','agent_error.provider_capacity_or_rate_limit') THEN 'quota:'||COALESCE($3::jsonb->>lower(runtime.provider), CASE lower(runtime.provider) WHEN 'agy' THEN 'antigravity' ELSE lower(runtime.provider) END) END=$1
              AND NOT EXISTS (SELECT 1 FROM agent_task_queue occupant WHERE occupant.agent_id=retry.agent_id
                AND occupant.issue_id IS NOT DISTINCT FROM retry.issue_id AND occupant.chat_session_id IS NOT DISTINCT FROM retry.chat_session_id
                AND occupant.id<>retry.id AND occupant.status IN ('queued','dispatched','running','waiting_local_directory'))
            FOR UPDATE OF retry SKIP LOCKED) AND status='deferred'`, s.ResourceKey, float64(service.RuntimeClaimFreshnessSeconds), agentquota.RuntimeAccountMappingsJSON()); err != nil {
			return false, err
		}
	}
	if s.Condition.Kind == "compute.finished" {
		if _, err = tx.Exec(ctx, "UPDATE compute_event SET wake_task_id=$3 WHERE workspace_id=$1 AND job_id=$2", s.WorkspaceID, s.Condition.JobID, task.ID); err != nil {
			return false, err
		}
	}
	if err = finishEvent(ctx, tx, s.ID, "queued", evidence, task.ID); err != nil {
		return false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	if message.ID.Valid {
		h.publish(protocol.EventCommentCreated, ws, "system", "", map[string]any{"comment": commentToResponse(message, nil, nil), "issue_title": issue.Title, "issue_status": issue.Status, "issue_assignee_type": textToPtr(issue.AssigneeType), "issue_assignee_id": uuidToPtr(issue.AssigneeID)})
	}
	if chatMessage.ID.Valid {
		h.publishChat(protocol.EventChatMessage, ws, "system", "", uuidToString(chat.ID), protocol.ChatMessagePayload{ChatSessionID: uuidToString(chat.ID), MessageID: uuidToString(chatMessage.ID), Role: chatMessage.Role, Content: chatMessage.Content, TaskID: uuidToString(task.ID), CreatedAt: timestampToString(chatMessage.CreatedAt)})
	}
	h.publishEventWaitingChanged(s)
	h.TaskService.BroadcastTaskQueued(ctx, task)
	h.TaskService.NotifyTaskEnqueued(ctx, task)
	return true, nil
}

func finishEvent(ctx context.Context, tx pgx.Tx, id pgtype.UUID, status string, evidence map[string]any, task pgtype.UUID) error {
	raw, err := json.Marshal(evidence)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "UPDATE event_subscription SET status=$2,evidence=$3,task_id=$4,finished_at=now() WHERE id=$1", id, status, raw, task)
	return err
}

func (h *Handler) enqueueEvent(ctx context.Context, q *db.Queries, s eventSubscription, issue db.Issue, chat db.ChatSession, runtimeID, commentID pgtype.UUID, evidence map[string]any) (db.AgentTaskQueue, db.Comment, db.ChatMessage, error) {
	raw, _ := json.Marshal(evidence)
	summary := fmt.Sprintf("Multica event subscription %s is ready (%s). Evidence: %s. Resume the work associated with this subscription.", uuidToString(s.ID), s.Condition.Kind, raw)
	origin := s.CreatorUserID
	var parentID pgtype.UUID
	source := pgtype.Text{String: "direct_human", Valid: true}
	if s.DelegationAgentID.Valid {
		origin = s.DelegationOriginatorID
		source.String = "delegation"
	} else if s.SourceTaskID.Valid {
		prior, err := q.GetAgentTask(ctx, s.SourceTaskID)
		if err != nil {
			return db.AgentTaskQueue{}, db.Comment{}, db.ChatMessage{}, err
		}
		origin = prior.OriginatorUserID
		if prior.TriggerCommentID.Valid {
			if parent, err := q.GetComment(ctx, prior.TriggerCommentID); err == nil && parent.IssueID == s.IssueID {
				parentID = parent.ID
			}
		}
		source.String = "delegation"
	}
	kind := pgtype.Text{String: "event_subscription", Valid: true}
	if s.IssueID.Valid {
		var comment db.Comment
		if !commentID.Valid {
			row, err := q.CreateComment(ctx, db.CreateCommentParams{ID: dbid.NewV7(), IssueID: issue.ID, WorkspaceID: s.WorkspaceID, AuthorType: "system", AuthorID: pgtype.UUID{Valid: true}, SourceTaskID: s.SourceTaskID, ParentID: parentID, Content: summary, Type: "comment"})
			if err != nil {
				return db.AgentTaskQueue{}, comment, db.ChatMessage{}, err
			}
			comment = row.Comment()
			commentID = comment.ID
		}
		task, err := q.CreateAgentTask(ctx, db.CreateAgentTaskParams{ID: dbid.NewV7(), AgentID: s.AgentID, RuntimeID: runtimeID, IssueID: issue.ID, Priority: s.Priority.Int32, TriggerCommentID: commentID, TriggerSummary: pgtype.Text{String: summary, Valid: true}, OriginatorUserID: origin, AccountableUserID: origin, OriginatorSource: source, DelegatedFromTaskID: s.SourceTaskID, TriggerEvidenceKind: kind, TriggerEvidenceRefID: s.ID})
		return task, comment, db.ChatMessage{}, err
	}
	task, err := q.CreateChatTask(ctx, db.CreateChatTaskParams{ID: dbid.NewV7(), AgentID: s.AgentID, RuntimeID: runtimeID, ChatSessionID: chat.ID, Priority: s.Priority.Int32, InitiatorUserID: s.CreatorUserID, OriginatorUserID: origin, AccountableUserID: origin, OriginatorSource: source, TriggerEvidenceKind: kind, TriggerEvidenceRefID: s.ID})
	if err != nil {
		return task, db.Comment{}, db.ChatMessage{}, err
	}
	task, err = q.SetChatTaskInputOwnerSelf(ctx, task.ID)
	if err != nil {
		return task, db.Comment{}, db.ChatMessage{}, err
	}
	msg, err := q.CreateChatMessage(ctx, db.CreateChatMessageParams{ID: dbid.NewV7(), ChatSessionID: chat.ID, Role: "user", Content: "[Multica system notification] " + summary, TaskID: task.ID})
	return task, db.Comment{}, msg, err
}

// Record the unavailable outcome in the conversation once, independent of how
// many subscriptions overlapped the callback. Notify a human assignee or the
// original authenticated human; never
// manufacture an agent invocation from the supervisor or a project manager.
func (h *Handler) recordUnavailableComputeContinuation(ctx context.Context, q *db.Queries, s eventSubscription, issue db.Issue, originator pgtype.UUID, reason string) (db.CreateCommentRow, db.InboxItem, error) {
	key := pgtype.Text{String: "compute:unavailable:" + s.Condition.JobID, Valid: true}
	exists, err := q.HasResearchWakeComment(ctx, db.HasResearchWakeCommentParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, WakeKey: key})
	if err != nil || exists {
		return db.CreateCommentRow{}, db.InboxItem{}, err
	}
	content := fmt.Sprintf("Compute job %s reached a terminal state. Automatic continuation is unavailable: %s. Review the job evidence and arrange a continuation if needed.", s.Condition.JobID, reason)
	comment, err := q.CreateComment(ctx, db.CreateCommentParams{ID: dbid.NewV7(), IssueID: issue.ID, WorkspaceID: issue.WorkspaceID, AuthorType: "system", AuthorID: pgtype.UUID{Valid: true}, Content: content, Type: "system", ResearchWakeKey: key})
	if err != nil {
		return comment, db.InboxItem{}, err
	}
	if issue.AssigneeType.String == "member" && issue.AssigneeID.Valid {
		item, err := q.CreateComputeHandoffInboxItem(ctx, db.CreateComputeHandoffInboxItemParams{ID: dbid.NewV7(), WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, CommentID: comment.ID})
		if !errors.Is(err, pgx.ErrNoRows) {
			return comment, item, err
		}
	}
	if !originator.Valid {
		return comment, db.InboxItem{}, nil
	}
	item, err := q.CreateComputeUnavailableInboxItem(ctx, db.CreateComputeUnavailableInboxItemParams{
		ID: dbid.NewV7(), WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, RecipientID: originator, CommentID: comment.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return comment, item, err
}
