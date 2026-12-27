package handler

import (
	"time"

	"github.com/multica-ai/multica/server/internal/service"
)

// Compute jobs on the Active Front. An unfinished job keeps the node of its
// owner issue live after the submitting agent has exited (see
// proptree.ComputeFront). The Front reads the jobs from this store, and every
// change to which jobs are unfinished, or to their state, recomputes the
// projects of the owner issues involved. Routine reports that change nothing
// but the report time do not: the Front re-reads them when it next evaluates,
// at the latest when the last report it saw would expire.

// frontJobs lists the workspace's unfinished compute jobs with the latest
// report that listed each one. A placement not yet picked up counts from its
// submission.
func (s *ComputeStore) frontJobs(workspaceID string) []service.FrontComputeJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []service.FrontComputeJob
	add := func(job ComputeJob, at time.Time) {
		if computeJobActive(job.Status) {
			out = append(out, service.FrontComputeJob{
				ID: job.ID, Status: job.Status, OwnerIssueID: job.OwnerIssueID,
				OwnerAgentID: job.OwnerAgentID, OwnerTaskID: job.OwnerTaskID, ReportedAt: at,
			})
		}
	}
	for _, st := range s.hosts[workspaceID] {
		for _, job := range st.jobs {
			add(job, st.reportedAt)
		}
	}
	now := s.now()
	for _, p := range s.placements[workspaceID] {
		if now.Sub(p.createdAt) <= computePlacementExpireAfter {
			add(ComputeJob{ID: p.placement.JobID, Status: "queued", OwnerIssueID: p.placement.OwnerIssueID, OwnerAgentID: p.placement.OwnerAgentID, OwnerTaskID: p.placement.OwnerTaskID}, p.createdAt)
		}
	}
	return out
}

// trackComputeFront runs change against the store and recomputes the Front of
// the projects whose owner issues gained, lost or changed an unfinished job.
func (h *Handler) trackComputeFront(workspaceID string, change func()) {
	store := h.computeStore()
	before := store.frontJobs(workspaceID)
	change()
	if h.PropositionFront == nil {
		return
	}
	issues := changedComputeOwners(before, store.frontJobs(workspaceID))
	if len(issues) > 0 {
		h.PropositionFront.MarkComputeIssues(workspaceID, issues)
	}
}

// changedComputeOwners returns the owner issues of jobs that appear, vanish,
// or change state or ownership between two job lists.
func changedComputeOwners(before, after []service.FrontComputeJob) []string {
	type state struct{ status, owner string }
	index := func(jobs []service.FrontComputeJob) map[string]state {
		m := make(map[string]state, len(jobs))
		for _, job := range jobs {
			// A job listed twice (a placement its target already reported)
			// keeps its reported state.
			if cur, ok := m[job.ID]; !ok || cur.status == "queued" {
				m[job.ID] = state{job.Status, job.OwnerIssueID}
			}
		}
		return m
	}
	was, is := index(before), index(after)
	seen := map[string]bool{}
	var out []string
	note := func(issue string) {
		if issue != "" && !seen[issue] {
			seen[issue] = true
			out = append(out, issue)
		}
	}
	for id, old := range was {
		if cur, ok := is[id]; !ok || cur != old {
			note(old.owner)
			if ok {
				note(cur.owner)
			}
		}
	}
	for id, cur := range is {
		if _, ok := was[id]; !ok {
			note(cur.owner)
		}
	}
	return out
}
