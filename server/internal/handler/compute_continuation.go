package handler

import (
	"context"
	"log/slog"

	"github.com/multica-ai/multica/server/internal/issuestatus"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// A successful turn can yield to durable compute. Its terminal callback, addressed
// to the current issue assignee, is the continuation; an implicit manager notice now
// would cause another agent turn while the work is still running.
func (h *Handler) hasActiveComputeContinuation(ctx context.Context, q *db.Queries, issue db.Issue, task db.AgentTaskQueue) bool {
	if task.Status != "completed" || !task.AgentID.Valid ||
		!awaitingResearchHandoff(issuestatus.Effective(ctx, q, issue.WorkspaceID, issue.Status)) {
		return false
	}
	agentID := task.AgentID.String()
	nodeScoped, err := q.IsPropositionNodeRun(ctx, task.ID)
	if err != nil {
		return false
	}
	if !nodeScoped && issue.AssigneeType.String == "agent" && issue.AssigneeID == task.AgentID {
		agentID = ""
	}
	ids := h.computeStore().continuationJobs(issue.WorkspaceID.String(), issue.ID.String(), agentID)
	if len(ids) == 0 {
		return false
	}
	pending, err := q.HasPendingComputeContinuation(ctx, db.HasPendingComputeContinuationParams{
		WorkspaceID: issue.WorkspaceID, JobIds: ids,
	})
	if err != nil {
		slog.Warn("compute continuation lookup failed", "issue_id", issue.ID, "error", err)
		return false
	}
	return pending
}

func (s *ComputeStore) continuationJobs(workspaceID, issueID, agentID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	active := map[string]bool{}
	terminal := map[string]bool{}
	consider := func(job ComputeJob) {
		if job.ID == "" || job.OwnerIssueID != issueID || (agentID != "" && job.OwnerAgentID != agentID) {
			return
		}
		if terminalComputeEvent(job.Status) {
			terminal[job.ID] = true
		} else if computeJobActive(job.Status) && job.Class != "worker" &&
			(job.CallbackWakeAgent == nil || *job.CallbackWakeAgent) {
			active[job.ID] = true
		}
	}
	for _, host := range s.hosts[workspaceID] {
		if now.Sub(host.reportedAt) > computeHostStaleAfter {
			continue
		}
		for _, job := range host.jobs {
			consider(job)
		}
	}
	for _, job := range s.pendingJobsLocked(workspaceID, now) {
		consider(job)
	}
	var ids []string
	for id := range active {
		if !terminal[id] {
			ids = append(ids, id)
		}
	}
	return ids
}
