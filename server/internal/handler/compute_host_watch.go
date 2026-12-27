package handler

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Compute host disconnect notices.
//
// A daemon reports its compute host every few seconds while it has jobs. When
// one that held queued or running jobs stops reporting, the jobs' owner
// issues get a compute-supervisor notice that mentions the submitting agents,
// so they learn that results are delayed instead of waiting on a callback
// that cannot arrive. When the daemon reports again, the same issues get a
// note with the jobs' current status; that note mentions nobody.
//
// The state lives in the in-memory ComputeStore, like the snapshots it reads.
// A server restart forgets which hosts were already reported offline; a host
// that never reports after the restart is unknown and gets no notice.

const (
	// DefaultComputeHostNoticeDelay is the grace before an outage notification. It is longer than the
	// UI's stale mark so that one slow report does not notify anybody.
	DefaultComputeHostNoticeDelay = 10 * time.Minute
	// DefaultComputeHostRenoticeDelay is the cooldown after recovery. A host is not reported
	// offline again, so a flapping link notifies once.
	DefaultComputeHostRenoticeDelay = time.Hour
	// ComputeHostWatchInterval is how often the server checks.
	ComputeHostWatchInterval = 30 * time.Second
)

// computeHostNotice is one host transition to report on the owner issues of
// Jobs.
type computeHostNotice struct {
	WorkspaceID string
	DaemonID    string
	Hostname    string
	// Online is false when the host went silent, true when it reports again.
	Online bool
	// LastReport is the host's last report before it went silent.
	LastReport time.Time
	At         time.Time
	// Jobs are the affected jobs: their last known state when the host
	// went silent; their current state, or the state they had, on reconnect.
	Jobs []ComputeJob
	// Missing lists, on reconnect, the jobs the host no longer reports.
	Missing map[string]bool
}

type computeOfflineState struct {
	lastReport time.Time
	jobs       []ComputeJob
}

// sweepOffline records hosts that have just gone silent and returns the
// notices to post: the hosts that went offline since the last sweep, then the
// reconnects that apply has queued.
func (s *ComputeStore) sweepOffline() []computeHostNotice {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.offline == nil {
		s.offline = map[string]map[string]*computeOfflineState{}
	}
	var out []computeHostNotice
	workspaces := make([]string, 0, len(s.hosts))
	for ws := range s.hosts {
		workspaces = append(workspaces, ws)
	}
	sort.Strings(workspaces)
	for _, ws := range workspaces {
		byDaemon := s.hosts[ws]
		// Jobs a fresh daemon reports are not lost, even if an older daemon
		// on the same machine listed them too.
		fresh := map[string]bool{}
		for _, st := range byDaemon {
			if now.Sub(st.reportedAt) <= s.hostNoticeDelay {
				for _, job := range st.jobs {
					fresh[job.ID] = true
				}
			}
		}
		daemons := make([]string, 0, len(byDaemon))
		for id := range byDaemon {
			daemons = append(daemons, id)
		}
		sort.Strings(daemons)
		for _, daemonID := range daemons {
			st := byDaemon[daemonID]
			if now.Sub(st.reportedAt) <= s.hostNoticeDelay || s.offline[ws][daemonID] != nil {
				continue
			}
			var jobs []ComputeJob
			for _, job := range st.jobs {
				if computeJobActive(job.Status) && !fresh[job.ID] {
					jobs = append(jobs, job)
				}
			}
			for _, p := range s.placements[ws] {
				if p.daemonID == daemonID && !fresh[p.placement.JobID] {
					jobs = append(jobs, ComputeJob{ID: p.placement.JobID, Workload: p.workload, Class: p.class, Status: "queued", StatusText: "placed here, not picked up yet", OwnerIssueID: p.placement.OwnerIssueID, OwnerAgentID: p.placement.OwnerAgentID, OwnerAgentName: p.placement.OwnerAgentName, OwnerTaskID: p.placement.OwnerTaskID, CreatedAt: p.placement.CreatedAt})
				}
			}
			if len(jobs) == 0 {
				continue
			}
			// Keep checking a suppressed outage so a sustained disconnect
			// still receives one notice when the cooldown expires.
			if at, ok := s.recovered[ws+"|"+daemonID]; ok && now.Sub(at) < s.hostRenoticeDelay {
				continue
			}
			state := &computeOfflineState{lastReport: st.reportedAt, jobs: jobs}
			out = append(out, computeHostNotice{WorkspaceID: ws, DaemonID: daemonID, Hostname: st.hostname, LastReport: st.reportedAt, At: now, Jobs: jobs})
			if s.offline[ws] == nil {
				s.offline[ws] = map[string]*computeOfflineState{}
			}
			s.offline[ws][daemonID] = state
		}
	}
	// Forget hosts whose snapshot was dropped.
	for ws, m := range s.offline {
		for id := range m {
			if s.hosts[ws][id] == nil {
				delete(m, id)
			}
		}
		if len(m) == 0 {
			delete(s.offline, ws)
		}
	}
	out = append(out, s.reconnects...)
	s.reconnects = nil
	return out
}

// noteReconnectLocked runs inside apply, before the new snapshot replaces the
// old one: a host reported offline that reports again queues a reconnect
// notice with its jobs' current state.
func (s *ComputeStore) noteReconnectLocked(rep computeReport, now time.Time) {
	state := s.offline[rep.WorkspaceID][rep.DaemonID]
	if state == nil {
		return
	}
	delete(s.offline[rep.WorkspaceID], rep.DaemonID)
	if s.recovered == nil {
		s.recovered = map[string]time.Time{}
	}
	s.recovered[rep.WorkspaceID+"|"+rep.DaemonID] = now
	for key, at := range s.recovered {
		if now.Sub(at) > s.hostRenoticeDelay {
			delete(s.recovered, key)
		}
	}
	current := make(map[string]ComputeJob, len(rep.Jobs))
	for _, job := range rep.Jobs {
		current[job.ID] = job
	}
	jobs := make([]ComputeJob, 0, len(state.jobs))
	missing := map[string]bool{}
	for _, was := range state.jobs {
		if job, ok := current[was.ID]; ok {
			jobs = append(jobs, job)
			continue
		}
		missing[was.ID] = true
		jobs = append(jobs, was)
	}
	s.reconnects = append(s.reconnects, computeHostNotice{WorkspaceID: rep.WorkspaceID, DaemonID: rep.DaemonID, Hostname: rep.Hostname, Online: true, LastReport: state.lastReport, At: now, Jobs: jobs, Missing: missing})
}

// ConfigureComputeHostNotices sets the grace period and repeat cooldown for
// infrastructure notices. The live UI freshness and terminal callbacks do not
// depend on these delays.
func (h *Handler) ConfigureComputeHostNotices(delay, cooldown time.Duration) {
	s := h.computeStore()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hostNoticeDelay = max(delay, computeHostStaleAfter)
	s.hostRenoticeDelay = max(cooldown, s.hostNoticeDelay)
}

// SweepComputeHosts posts the notices for compute hosts that went offline or
// came back since the last sweep. It runs on a timer in the server process.
func (h *Handler) SweepComputeHosts(ctx context.Context) {
	for _, notice := range h.computeStore().sweepOffline() {
		byIssue := map[string][]ComputeJob{}
		var issues []string
		for _, job := range notice.Jobs {
			if job.OwnerIssueID == "" {
				continue
			}
			if _, ok := byIssue[job.OwnerIssueID]; !ok {
				issues = append(issues, job.OwnerIssueID)
			}
			byIssue[job.OwnerIssueID] = append(byIssue[job.OwnerIssueID], job)
		}
		for _, issueID := range issues {
			if err := h.postComputeHostNotice(ctx, notice, issueID, byIssue[issueID]); err != nil && ctx.Err() == nil {
				slog.Warn("compute host notice failed", "error", err, "issue_id", issueID, "daemon_id", notice.DaemonID, "online", notice.Online)
			}
		}
	}
}

func (h *Handler) postComputeHostNotice(ctx context.Context, notice computeHostNotice, issueID string, jobs []ComputeJob) error {
	issueUUID, err := util.ParseUUID(issueID)
	if err != nil {
		return fmt.Errorf("owner issue id: %w", err)
	}
	issue, err := h.Queries.GetIssue(ctx, issueUUID)
	if err != nil {
		return fmt.Errorf("load issue: %w", err)
	}
	if uuidToString(issue.WorkspaceID) != notice.WorkspaceID {
		return fmt.Errorf("issue is not in workspace %s", notice.WorkspaceID)
	}
	agents, err := h.Queries.ListAllAgents(ctx, issue.WorkspaceID)
	if err != nil {
		return fmt.Errorf("load agents: %w", err)
	}
	var supervisor *db.Agent
	names := map[string]string{}
	for i, a := range agents {
		names[uuidToString(a.ID)] = a.Name
		if a.Name == ComputeSupervisorAgentName && !a.ArchivedAt.Valid {
			supervisor = &agents[i]
		}
	}
	if supervisor == nil {
		return fmt.Errorf("workspace has no active %s agent", ComputeSupervisorAgentName)
	}

	// The submitting task on this issue lends the notice its lineage, as a
	// job callback does.
	var task db.AgentTaskQueue
	var sourceTask pgtype.UUID
	for _, job := range jobs {
		id, err := util.ParseUUID(job.OwnerTaskID)
		if err != nil {
			continue
		}
		if t, err := h.Queries.GetAgentTask(ctx, id); err == nil && t.IssueID == issue.ID {
			task, sourceTask = t, t.ID
			break
		}
	}

	var mentions []string
	if !notice.Online {
		seen := map[string]bool{}
		for _, job := range jobs {
			if job.OwnerAgentID == "" || seen[job.OwnerAgentID] {
				continue
			}
			seen[job.OwnerAgentID] = true
			name := names[job.OwnerAgentID]
			if name == "" {
				name = job.OwnerAgentName
			}
			mentions = append(mentions, computeCallbackMention(name, job.OwnerAgentID))
		}
	}
	content := computeHostNoticeContent(notice, jobs, mentions)

	supervisorID := uuidToString(supervisor.ID)
	created, err := h.Queries.CreateComment(ctx, db.CreateCommentParams{
		ID:           dbid.NewV7(),
		IssueID:      issue.ID,
		WorkspaceID:  issue.WorkspaceID,
		AuthorType:   "agent",
		AuthorID:     supervisor.ID,
		Content:      content,
		Type:         "comment",
		SourceTaskID: sourceTask,
	})
	if err != nil {
		return fmt.Errorf("create comment: %w", err)
	}
	comment := created.Comment()
	resp := commentToResponse(comment, nil, nil)
	resp.IssueRevision = created.IssueRevision
	h.publish(protocol.EventCommentCreated, notice.WorkspaceID, "agent", supervisorID, map[string]any{
		"comment":             resp,
		"issue_title":         issue.Title,
		"issue_assignee_type": textToPtr(issue.AssigneeType),
		"issue_assignee_id":   uuidToPtr(issue.AssigneeID),
		"issue_status":        issue.Status,
		"issue_revision":      created.IssueRevision,
	})
	if notice.Online {
		// The reconnect note is a record, not a request: it wakes nobody.
		return nil
	}
	originator := ""
	if task.ID.Valid {
		originator = uuidToString(task.OriginatorUserID)
	}
	delegationAuthority := h.autopilotDelegationAuthority(ctx, issue, "agent", supervisorID, task)
	h.triggerTasksForComment(ctx, issue, comment, nil, "agent", supervisorID, originator, delegationAuthority, nil)
	return nil
}

// computeHostNoticeContent renders the notice body.
func computeHostNoticeContent(notice computeHostNotice, jobs []ComputeJob, mentions []string) string {
	host := strings.TrimSpace(notice.Hostname)
	if host == "" {
		host = notice.DaemonID
	}
	var b strings.Builder
	if len(mentions) > 0 {
		b.WriteString(strings.Join(mentions, " "))
		b.WriteString(" ")
	}
	last := notice.LastReport.UTC().Format("2006-01-02 15:04 UTC")
	if notice.Online {
		fmt.Fprintf(&b, "Compute host **%s** is reporting again after %s offline (last report before the outage: %s). Current state of this issue's jobs there:\n\n", host, roundDuration(notice.At.Sub(notice.LastReport)), last)
	} else {
		fmt.Fprintf(&b, "Compute host **%s** has stopped reporting: no report for %s (last report %s). This issue had %d queued or running job(s) there; their last known state:\n\n", host, roundDuration(notice.At.Sub(notice.LastReport)), last, len(jobs))
	}
	for _, job := range jobs {
		state := job.Status
		if notice.Online && notice.Missing[job.ID] {
			state = "no longer reported by the host (last known: " + job.Status + ")"
		} else if text := strings.TrimSpace(job.StatusText); text != "" {
			state += " — " + text
		}
		label := job.Workload
		if job.Class != "" {
			label += " · " + job.Class
		}
		fmt.Fprintf(&b, "- `%s` (%s): %s\n", job.ID, strings.TrimSpace(label), state)
	}
	if notice.Online {
		b.WriteString("\nFinished jobs post their usual result callback; check `multica compute status <job-id>` for the rest.")
	} else {
		b.WriteString("\nThe daemon keeps its jobs across a disconnect, so they may still be running; results and callbacks arrive when the host reports again, and a note follows here when it does. Resubmit elsewhere only if the result cannot wait (`multica compute submit --host <other>`); a cancel requested meanwhile is applied when the host reconnects.")
	}
	return b.String()
}

func roundDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return d.Round(time.Second).String()
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Round(time.Minute)/time.Minute))
	default:
		return d.Round(time.Minute).String()
	}
}
