package handler

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/proptree"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Keep resource and rate history on the job detail endpoint.
type researchProgress struct {
	Done    float64  `json:"done"`
	Total   *float64 `json:"total,omitempty"`
	Percent *float64 `json:"percent,omitempty"`
	Unit    string   `json:"unit,omitempty"`
	Message string   `json:"message,omitempty"`
}

type researchJob struct {
	Progress    *researchProgress `json:"progress,omitempty"`
	ID          string            `json:"id"`
	Status      string            `json:"status"`
	Workload    string            `json:"workload"`
	HeartbeatAt *string           `json:"heartbeat_at,omitempty"`
}

type researchActivity struct {
	db.ListResearchActivityRow
	ActiveJobs []researchJob `json:"active_jobs"`
	// WorkState is running, resource_waiting, queued, idle, review, blocked or backlog, and empty once
	// the issue is closed.
	WorkState     string              `json:"work_state"`
	ResourceWaits []AgentWaitingEvent `json:"resource_waits,omitempty"`
	Stalled       bool                `json:"stalled"`
	StalledReason string              `json:"stalled_reason,omitempty"`
	wakeEvidence  string
	modeChangedAt time.Time
}

// Read through the issue, including work that predates its current binding.
// Never replay an event into chat or create a run as a side effect of a read.
func (h *Handler) researchActivity(ctx context.Context, q *db.Queries, executor dbExecutor, scope propositionScope, issueID pgtype.UUID, allowed map[string]struct{}) ([]researchActivity, error) {
	rows, err := q.ListResearchActivity(ctx, db.ListResearchActivityParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, IssueID: issueID})
	if err != nil {
		return nil, err
	}
	project, err := q.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{ID: scope.projectID, WorkspaceID: scope.workspaceID})
	if err != nil {
		return nil, err
	}
	out := make([]researchActivity, len(rows))
	roots := make([]pgtype.UUID, 0, len(rows))
	for i, row := range rows {
		out[i] = researchActivity{ListResearchActivityRow: row, ActiveJobs: []researchJob{}, modeChangedAt: project.ModeChangedAt.Time}
		roots = append(roots, row.IssueID)
	}
	if len(rows) == 0 {
		return out, nil
	}
	subtrees, err := loadResearchSubtreeWork(ctx, q, scope.workspaceID, roots)
	if err != nil {
		return nil, err
	}
	jobs := h.researchJobs(scope.workspaceID)
	now := h.computeStore().now()
	var viewer pgtype.UUID
	if scope.userID != "" {
		viewer = parseUUID(scope.userID)
	}
	waits, err := h.readAgentWaitingEvents(ctx, executor, scope.workspaceID, viewer, db.AgentTaskQueue{}, allowed, time.Now().UTC(), nil, scope.projectID)
	if err != nil {
		return nil, err
	}
	waitsByIssue := make(map[string][]AgentWaitingEvent)
	for _, wait := range waits {
		if wait.ProjectID == scope.projectID.String() && wait.ChatSessionID == "" && wait.IssueID != "" && resourceWait(wait) {
			waitsByIssue[wait.IssueID] = append(waitsByIssue[wait.IssueID], wait)
		}
	}
	for i := range out {
		a := &out[i]
		for _, job := range jobs[a.IssueID.String()] {
			if computeJobActive(job.Status) {
				active := researchJob{ID: job.ID, Status: job.Status, Workload: job.Workload, HeartbeatAt: job.HeartbeatAt}
				if len(job.Progress) > 0 && json.Unmarshal(job.Progress, &active.Progress) != nil {
					active.Progress = nil
				}
				a.ActiveJobs = append(a.ActiveJobs, active)
			}
		}
		status := issuestatus.Effective(ctx, q, scope.workspaceID, a.Status)
		running, queued := false, false
		for _, member := range subtrees[a.IssueID] {
			running = running || member.RunningTask
			queued = queued || member.ActiveTask
			a.ResourceWaits = append(a.ResourceWaits, waitsByIssue[member.IssueID.String()]...)
			for _, job := range jobs[member.IssueID.String()] {
				running = running || job.Status == "running"
				queued = queued || computeJobActive(job.Status)
			}
		}
		if len(a.ResourceWaits) == 0 {
			a.StalledReason, a.wakeEvidence = researchStall(now, *a, status, subtrees[a.IssueID], jobs)
		}
		a.Stalled = a.StalledReason != ""
		a.WorkState = proptree.IssueWorkState(status, running)
		if a.WorkState != "" && !running {
			if len(a.ResourceWaits) > 0 {
				a.WorkState = proptree.WorkResourceWaiting
			} else if queued {
				a.WorkState = proptree.WorkQueued
			}
		}
	}
	return out, nil
}

// researchNodeWork maps the tree and the open issues bound to each node to the
// inputs of the proptree work-state rules.
func researchNodeWork(nodes []db.PropositionNode, activity []researchActivity) ([]proptree.Node, map[string][]string) {
	tree := make([]proptree.Node, len(nodes))
	for i, n := range nodes {
		tree[i] = proptree.Node{ID: uuidToString(n.ID), ParentID: uuidToString(n.ParentNodeID), Status: n.Status}
	}
	issues := make(map[string][]string)
	for _, a := range activity {
		if a.Binding == "manager" {
			continue
		}
		state := a.WorkState
		if state == "" && len(a.ResourceWaits) > 0 {
			// A closed issue can still own a durable continuation. Preserve
			// its workflow state while keeping its open node out of idle.
			state = proptree.WorkResourceWaiting
		}
		if state != "" {
			node := uuidToString(a.NodeID)
			issues[node] = append(issues[node], state)
		}
	}
	return tree, issues
}

// researchNodeStates derives the work state of each open node from the same
// snapshot the tree response carries.
func researchNodeStates(nodes []db.PropositionNode, activity []researchActivity, front proptree.FrontSnapshot) map[string]string {
	tree, issues := researchNodeWork(nodes, activity)
	live := make(map[string]bool, len(front.LiveRuns))
	for _, run := range front.LiveRuns {
		if run.RunStatus == "running" {
			live[run.NodeID] = true
		}
	}
	return proptree.NodeWorkStates(tree, issues, live)
}

const (
	researchIdleAfter     = 15 * time.Minute
	researchCallbackAfter = 15 * time.Minute
)

type researchJobsByIssue map[string][]ComputeJob

func (h *Handler) researchJobs(workspaceID pgtype.UUID) researchJobsByIssue {
	_, jobs := h.computeStore().snapshot(workspaceID.String())
	byIssue := make(researchJobsByIssue)
	for _, job := range jobs {
		byIssue[job.OwnerIssueID] = append(byIssue[job.OwnerIssueID], job)
	}
	return byIssue
}

func loadResearchSubtreeWork(ctx context.Context, q *db.Queries, workspaceID pgtype.UUID, roots []pgtype.UUID) (map[pgtype.UUID][]db.ListResearchSubtreeWorkRow, error) {
	rows, err := q.ListResearchSubtreeWork(ctx, db.ListResearchSubtreeWorkParams{WorkspaceID: workspaceID, RootIds: roots})
	if err != nil {
		return nil, err
	}
	byRoot := make(map[pgtype.UUID][]db.ListResearchSubtreeWorkRow)
	for _, row := range rows {
		byRoot[row.RootID] = append(byRoot[row.RootID], row)
	}
	return byRoot, nil
}

func researchStall(now time.Time, activity researchActivity, status string, subtree []db.ListResearchSubtreeWorkRow, jobs researchJobsByIssue) (string, string) {
	if !awaitingResearchHandoff(status) {
		return "", ""
	}
	var own db.ListResearchSubtreeWorkRow
	var stale, missed string
	lastActivity := activity.LastActivityAt.Time
	for _, member := range subtree {
		if member.ActiveTask {
			return "", ""
		}
		if member.IssueID == activity.IssueID {
			own = member
		}
		for _, job := range jobs[member.IssueID.String()] {
			if computeJobActive(job.Status) {
				heartbeat, expired := staleResearchHeartbeat(now, job)
				if heartbeat.After(lastActivity) {
					lastActivity = heartbeat
				}
				if member.IssueID != activity.IssueID || !expired {
					return "", ""
				}
				stale = latestStallEvidence(stale, heartbeat, job.ID)
				continue
			}
			if computeJobTerminal(job.Status) {
				finished := researchJobTime(job.CompletedAt)
				if finished.After(lastActivity) {
					lastActivity = finished
				}
				if (job.CallbackWakeAgent == nil || *job.CallbackWakeAgent) && member.IssueID == activity.IssueID && !finished.IsZero() && now.Sub(finished) >= researchCallbackAfter &&
					member.LastRunAt.Time.Before(finished) && member.StatusChangedAt.Time.Before(finished) {
					missed = latestStallEvidence(missed, finished, job.ID)
				}
			}
		}
	}
	// A conversion is not a work event. Untouched imported issues belong in the
	// bounded idle-node digest until an actual activity starts a new episode.
	if !activity.modeChangedAt.IsZero() && lastActivity.Before(activity.modeChangedAt) {
		return "", ""
	}
	if stale != "" {
		return "compute_heartbeat_stale", stale
	}
	if missed != "" {
		return "compute_callback_missed", missed
	}
	if lastActivity.IsZero() || now.Sub(lastActivity) < researchIdleAfter {
		return "", ""
	}
	// Both idle reasons share an episode key. A recovery turn by itself does
	// not start a new episode, even if it increases the displayed run count.
	evidence := status + ":" + own.StatusChangedAt.Time.String() + ":" + own.LatestWorkTask.String()
	if activity.RunCount == 0 {
		return "never_started", evidence
	}
	if status == issuestatus.InProgress {
		return "idle_without_handoff", evidence
	}
	return "", ""
}

func staleResearchHeartbeat(now time.Time, job ComputeJob) (time.Time, bool) {
	if job.Status != "running" {
		return time.Time{}, false
	}
	at := researchJobTime(job.HeartbeatAt)
	if at.IsZero() {
		at = researchJobTime(job.StartedAt)
	}
	return at, !at.IsZero() && now.Sub(at) >= computeHostStaleAfter
}

func researchJobTime(raw *string) time.Time {
	if raw == nil {
		return time.Time{}
	}
	at, _ := time.Parse(time.RFC3339Nano, *raw)
	return at.UTC()
}

func latestStallEvidence(current string, at time.Time, jobID string) string {
	return max(current, at.Format("2006-01-02T15:04:05.000000000Z")+":"+jobID)
}

func awaitingResearchHandoff(status string) bool {
	return status == issuestatus.Todo || status == issuestatus.InProgress
}
