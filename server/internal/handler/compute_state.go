package handler

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/agentquota"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Compute supervision state (E3, E6).
//
// Durable compute jobs live in the daemon on the host that runs them. Each
// daemon reports a snapshot of its host and its jobs to the server; the server
// keeps the latest snapshot per (workspace, daemon) in memory and broadcasts a
// compute:updated event so clients refetch. The daemon stays the source of
// truth: after a server restart the view is empty until the next report
// (seconds while jobs run, at most a minute otherwise).
//
// Cancellation requested from the UI is queued here and handed to the daemon
// in its next report response; the daemon cancels and reports the result.

const (
	// A host whose daemon has not reported for this long is shown offline.
	computeHostStaleAfter = 2 * time.Minute
	// Snapshots older than this are dropped entirely.
	computeHostForgetAfter = 24 * time.Hour
	computeReportMaxBytes  = 4 << 20
	computeMaxDescendants  = 500
)

// ComputeJob is one job as the daemon reports it. The server treats the
// nested objects as opaque JSON so daemon-side additions reach clients
// without a server change; the fields it filters on are typed.
type ComputeJob struct {
	ID                     string          `json:"id"`
	Workload               string          `json:"workload"`
	Class                  string          `json:"class"`
	Status                 string          `json:"status"`
	StatusText             string          `json:"status_text,omitempty"`
	OwnerIssueID           string          `json:"owner_issue_id"`
	OwnerAgentID           string          `json:"owner_agent_id"`
	OwnerAgentName         string          `json:"owner_agent_name,omitempty"`
	IssueAssigneeAgentID   string          `json:"issue_assignee_agent_id,omitempty"`
	IssueAssigneeAgentName string          `json:"issue_assignee_agent_name,omitempty"`
	OwnerTaskID            string          `json:"owner_task_id,omitempty"`
	CallbackWakeAgent      *bool           `json:"callback_wake_agent,omitempty"`
	CreatedAt              string          `json:"created_at"`
	StartedAt              *string         `json:"started_at,omitempty"`
	CompletedAt            *string         `json:"completed_at,omitempty"`
	HeartbeatAt            *string         `json:"heartbeat_at,omitempty"`
	Exit                   json.RawMessage `json:"exit,omitempty"`
	Progress               json.RawMessage `json:"progress,omitempty"`
	Resources              json.RawMessage `json:"resources,omitempty"`
	Prediction             json.RawMessage `json:"prediction,omitempty"`
	Admission              json.RawMessage `json:"admission,omitempty"`
	Actual                 json.RawMessage `json:"actual,omitempty"`
	CodeRevision           string          `json:"code_revision,omitempty"`
	Dirty                  bool            `json:"dirty,omitempty"`
	Fingerprint            json.RawMessage `json:"fingerprint,omitempty"`
	CancelPending          bool            `json:"cancel_pending,omitempty"`
	// Placement is set on jobs routed here by the server (DEMO1-1185): where
	// the shared workdir was staged and how the copy-back went.
	Placement *computeJobPlacement `json:"placement,omitempty"`
	// Gang is set on the parts of a multi-host gang (DEMO1-1186).
	Gang *computeJobGang `json:"gang,omitempty"`

	// Filled by the server on read.
	ProjectID    string `json:"project_id,omitempty"`
	ProjectTitle string `json:"project_title,omitempty"`
	NodeID       string `json:"node_id,omitempty"`
	NodeTitle    string `json:"node_title,omitempty"`
	IssueTitle   string `json:"issue_title,omitempty"`
	DaemonID     string `json:"daemon_id,omitempty"`
	Hostname     string `json:"hostname,omitempty"`
}

// computeJobPlacement is the placement part of a job. Pending is set by the
// server while the target daemon has not picked the job up; the rest is the
// daemon's report, kept opaque.
type computeJobPlacement struct {
	Pending            bool            `json:"pending,omitempty"`
	Reason             string          `json:"reason,omitempty"`
	Staging            json.RawMessage `json:"staging,omitempty"`
	CopyBack           json.RawMessage `json:"copy_back,omitempty"`
	SharedWorkDir      string          `json:"shared_workdir,omitempty"`
	SharedArtifactRoot string          `json:"shared_artifact_root,omitempty"`
}

// ComputeHost is one machine: the reports of every daemon on it merged,
// plus server-side liveness. DaemonID is the most recently reporting daemon;
// DaemonIDs lists all of them.
type ComputeHost struct {
	DaemonID   string          `json:"daemon_id"`
	DaemonIDs  []string        `json:"daemon_ids"`
	MachineID  string          `json:"machine_id,omitempty"`
	Hostname   string          `json:"hostname"`
	Host       json.RawMessage `json:"host"`
	ReportedAt string          `json:"reported_at"`
	Online     bool            `json:"online"`
	// ComputeOnly is true when every daemon on the machine runs in
	// compute-only mode: it hosts no agent runtimes (DEMO1-1184).
	ComputeOnly bool `json:"compute_only"`
	// AcceptsPlacement is true when a daemon on the machine takes jobs
	// routed by the server; SharedRoot is the path its placed jobs must live
	// under (DEMO1-1185).
	AcceptsPlacement bool   `json:"accepts_placement"`
	SharedRoot       string `json:"shared_root,omitempty"`
}

type computeReport struct {
	WorkspaceID string          `json:"workspace_id"`
	DaemonID    string          `json:"daemon_id"`
	ComputeOnly bool            `json:"compute_only"`
	MachineID   string          `json:"machine_id"`
	Hostname    string          `json:"hostname"`
	Host        json.RawMessage `json:"host"`
	Jobs        []ComputeJob    `json:"jobs"`
	// AcceptsPlacement and SharedRoot advertise that the daemon runs jobs
	// placed by the server, staged from under SharedRoot.
	AcceptsPlacement bool   `json:"accepts_placement"`
	SharedRoot       string `json:"shared_root"`
	// Antigravity is the reporting host's agy quota reading (DEMO1-2865).
	Antigravity *agentquota.AntigravityReading `json:"antigravity,omitempty"`
}

type computeReportResponse struct {
	// Cancel lists job ids a user asked to cancel since the last report.
	Cancel []string `json:"cancel"`
	// Place lists jobs routed to this daemon that it has not reported yet.
	Place []ComputePlacement `json:"place"`
}

type computeHostState struct {
	daemonID    string
	computeOnly bool
	machineID   string
	hostname    string
	host        json.RawMessage
	jobs        []ComputeJob
	reportedAt  time.Time

	acceptsPlacement bool
	sharedRoot       string
	antigravity      *agentquota.AntigravityReading
}

// ComputeStore holds the latest compute snapshot per workspace and daemon.
type ComputeStore struct {
	mu      sync.Mutex
	hosts   map[string]map[string]*computeHostState // workspace → daemon → state
	cancels map[string]map[string]bool              // workspace → job id
	// computeOnly maps a daemon id to when it last reported itself as
	// compute-only. It is workspace-independent: such a daemon must not
	// register runtimes or claim tasks in any workspace.
	computeOnly map[string]time.Time
	// placements are jobs routed to a daemon and not yet reported by it,
	// per workspace (DEMO1-1185).
	placements map[string][]*pendingPlacement
	// offline holds the hosts found silent with active jobs, per workspace
	// and daemon; recovered is when a host last came back, by
	// "workspace|daemon"; reconnects are notices queued for the next sweep
	// (compute_host_watch.go).
	offline           map[string]map[string]*computeOfflineState
	recovered         map[string]time.Time
	reconnects        []computeHostNotice
	hostNoticeDelay   time.Duration
	hostRenoticeDelay time.Duration
	now               func() time.Time
}

func NewComputeStore() *ComputeStore {
	return &ComputeStore{hosts: map[string]map[string]*computeHostState{}, cancels: map[string]map[string]bool{}, computeOnly: map[string]time.Time{}, placements: map[string][]*pendingPlacement{}, now: time.Now, hostNoticeDelay: DefaultComputeHostNoticeDelay, hostRenoticeDelay: DefaultComputeHostRenoticeDelay}
}

// isComputeOnly reports whether the daemon last reported itself as
// compute-only. The flag lives as long as the daemon's snapshots; a daemon
// restarted in normal mode clears it with its next report.
func (s *ComputeStore) isComputeOnly(daemonID string) bool {
	if daemonID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	at, ok := s.computeOnly[daemonID]
	return ok && s.now().Sub(at) <= computeHostForgetAfter
}

var fallbackComputeStore = NewComputeStore()

func (h *Handler) computeStore() *ComputeStore {
	if h.Compute != nil {
		return h.Compute
	}
	return fallbackComputeStore
}

// apply stores a report and returns the cancellations and placements to hand
// back.
func (s *ComputeStore) apply(rep computeReport) ([]string, []ComputePlacement) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	byDaemon := s.hosts[rep.WorkspaceID]
	if byDaemon == nil {
		byDaemon = map[string]*computeHostState{}
		s.hosts[rep.WorkspaceID] = byDaemon
	}
	if rep.ComputeOnly {
		s.computeOnly[rep.DaemonID] = now
	} else {
		delete(s.computeOnly, rep.DaemonID)
	}
	s.noteReconnectLocked(rep, now)
	sharedRoot := strings.TrimSpace(rep.SharedRoot)
	if sharedRoot != "" && !filepath.IsAbs(sharedRoot) {
		sharedRoot = ""
	}
	byDaemon[rep.DaemonID] = &computeHostState{daemonID: rep.DaemonID, computeOnly: rep.ComputeOnly, machineID: strings.TrimSpace(rep.MachineID), hostname: rep.Hostname, host: rep.Host, jobs: rep.Jobs, reportedAt: now, acceptsPlacement: rep.AcceptsPlacement, sharedRoot: sharedRoot, antigravity: rep.Antigravity}
	for ws, m := range s.hosts {
		for id, st := range m {
			if now.Sub(st.reportedAt) > computeHostForgetAfter {
				delete(m, id)
			}
		}
		if len(m) == 0 {
			delete(s.hosts, ws)
		}
	}
	for id, at := range s.computeOnly {
		if now.Sub(at) > computeHostForgetAfter {
			delete(s.computeOnly, id)
		}
	}
	// A gang whose master ended or whose worker group failed loses its other
	// parts; this daemon's share of those cancellations goes back now.
	s.cascadeGangsLocked(rep.WorkspaceID, now)
	var out []string
	pending := s.cancels[rep.WorkspaceID]
	for _, job := range rep.Jobs {
		if pending[job.ID] {
			out = append(out, job.ID)
			// A terminal job no longer needs the request.
			if job.Status == "succeeded" || job.Status == "failed" || job.Status == "cancelled" {
				delete(pending, job.ID)
			}
		}
	}
	return out, s.placementsForLocked(rep, now)
}

// antigravity returns the most recently reported agy quota reading in the
// workspace and when its daemon reported, or nil when no daemon sends one.
func (s *ComputeStore) antigravity(workspaceID string) (*agentquota.AntigravityReading, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var best *computeHostState
	for _, st := range s.hosts[workspaceID] {
		if st.antigravity == nil {
			continue
		}
		if best == nil || st.reportedAt.After(best.reportedAt) || (st.reportedAt.Equal(best.reportedAt) && st.daemonID < best.daemonID) {
			best = st
		}
	}
	if best == nil {
		return nil, time.Time{}
	}
	return best.antigravity, best.reportedAt
}

func (s *ComputeStore) snapshot(workspaceID string) ([]ComputeHost, []ComputeJob) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	var jobs []ComputeJob
	pending := s.cancels[workspaceID]
	groups := map[string][]*computeHostState{}
	for _, st := range s.hosts[workspaceID] {
		key := "daemon:" + st.daemonID
		if st.machineID != "" {
			key = "machine:" + st.machineID
		}
		groups[key] = append(groups[key], st)
		for _, job := range st.jobs {
			job.DaemonID, job.Hostname = st.daemonID, st.hostname
			if pending[job.ID] {
				job.CancelPending = true
			}
			jobs = append(jobs, job)
		}
	}
	jobs = append(jobs, s.pendingJobsLocked(workspaceID, now)...)
	hosts := make([]ComputeHost, 0, len(groups))
	for _, members := range groups {
		hosts = append(hosts, mergeComputeHost(members, now))
	}
	sort.Slice(hosts, func(i, j int) bool {
		if hosts[i].Hostname != hosts[j].Hostname {
			return hosts[i].Hostname < hosts[j].Hostname
		}
		return hosts[i].DaemonID < hosts[j].DaemonID
	})
	sort.Slice(jobs, func(i, j int) bool {
		ai, aj := computeJobActive(jobs[i].Status), computeJobActive(jobs[j].Status)
		if ai != aj {
			return ai
		}
		return jobs[i].CreatedAt > jobs[j].CreatedAt
	})
	return hosts, jobs
}

// computeHostDaemonCounters are the host-snapshot fields that count one
// daemon's own jobs; they are summed across the daemons of a machine. Every
// other field (CPUs, memory, load, disk) describes the whole machine and is
// taken from the freshest report.
var computeHostDaemonCounters = []string{"jobs_running", "jobs_queued", "jobs_rss_bytes", "reserved_bytes", "jobs_cores"}

// mergeComputeHost folds the reports of the daemons on one machine into a
// single host. Offline daemons still contribute their last job counts, since
// their jobs stay listed too; the host is online if any daemon is.
func mergeComputeHost(members []*computeHostState, now time.Time) ComputeHost {
	sort.Slice(members, func(i, j int) bool {
		if !members[i].reportedAt.Equal(members[j].reportedAt) {
			return members[i].reportedAt.After(members[j].reportedAt)
		}
		return members[i].daemonID < members[j].daemonID
	})
	fresh := members[0]
	out := ComputeHost{DaemonID: fresh.daemonID, MachineID: fresh.machineID, Hostname: fresh.hostname, Host: fresh.host, ReportedAt: fresh.reportedAt.UTC().Format(time.RFC3339), ComputeOnly: true}
	for _, st := range members {
		if !st.computeOnly {
			out.ComputeOnly = false
		}
		if st.acceptsPlacement && now.Sub(st.reportedAt) <= computeHostStaleAfter {
			out.AcceptsPlacement = true
			if out.SharedRoot == "" {
				out.SharedRoot = st.sharedRoot
			}
		}
		out.DaemonIDs = append(out.DaemonIDs, st.daemonID)
		if now.Sub(st.reportedAt) <= computeHostStaleAfter {
			out.Online = true
		}
	}
	sort.Strings(out.DaemonIDs)
	if len(members) == 1 {
		return out
	}
	var merged map[string]any
	if err := json.Unmarshal(fresh.host, &merged); err != nil || merged == nil {
		return out
	}
	for _, key := range computeHostDaemonCounters {
		var total float64
		for _, st := range members {
			var h map[string]any
			if json.Unmarshal(st.host, &h) != nil {
				continue
			}
			if v, ok := h[key].(float64); ok {
				total += v
			}
		}
		merged[key] = total
	}
	if raw, err := json.Marshal(merged); err == nil {
		out.Host = raw
	}
	return out
}

func computeJobActive(status string) bool {
	return status == "running" || status == "queued" || status == "starting"
}

// requestCancel queues a cancellation if the job is known and still active.
func (s *ComputeStore) requestCancel(workspaceID, jobID string) (ComputeJob, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, st := range s.hosts[workspaceID] {
		for _, job := range st.jobs {
			if job.ID != jobID {
				continue
			}
			if !computeJobActive(job.Status) {
				return job, false
			}
			if s.cancels[workspaceID] == nil {
				s.cancels[workspaceID] = map[string]bool{}
			}
			s.cancels[workspaceID][jobID] = true
			if job.Gang != nil {
				// Cancelling any part of a gang cancels all of it.
				s.cancelGangOfLocked(workspaceID, job.Gang.ID)
			}
			job.CancelPending, job.DaemonID, job.Hostname = true, st.daemonID, st.hostname
			return job, true
		}
	}
	// A placement not picked up yet is simply withdrawn.
	list := s.placements[workspaceID]
	for i, p := range list {
		if p.placement.JobID != jobID {
			continue
		}
		s.placements[workspaceID] = append(list[:i:i], list[i+1:]...)
		if p.gang != nil {
			s.cancelGangOfLocked(workspaceID, p.gang.ID)
		}
		job := ComputeJob{ID: jobID, Workload: p.workload, Class: p.class, Status: "cancelled", StatusText: "withdrawn before pickup", OwnerIssueID: p.placement.OwnerIssueID, OwnerAgentID: p.placement.OwnerAgentID, OwnerTaskID: p.placement.OwnerTaskID, CreatedAt: p.placement.CreatedAt, DaemonID: p.daemonID, Hostname: p.hostname}
		return job, true
	}
	return ComputeJob{}, false
}

// ReportCompute receives a daemon's host and job snapshot
// (POST /api/daemon/compute/report).
func (h *Handler) ReportCompute(w http.ResponseWriter, r *http.Request) {
	var rep computeReport
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, computeReportMaxBytes)).Decode(&rep); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	rep.DaemonID = strings.TrimSpace(rep.DaemonID)
	if rep.DaemonID == "" {
		writeError(w, http.StatusBadRequest, "daemon_id is required")
		return
	}
	if daemonID := middleware.DaemonIDFromContext(r.Context()); daemonID != "" && daemonID != rep.DaemonID {
		writeError(w, http.StatusForbidden, "daemon identity does not match report")
		return
	}
	if !h.requireDaemonWorkspaceAccess(w, r, rep.WorkspaceID) {
		return
	}
	kept := rep.Jobs[:0]
	for _, job := range rep.Jobs {
		if job.ID != "" {
			kept = append(kept, job)
		}
	}
	rep.Jobs = kept
	if err := h.recordEventHost(r.Context(), rep); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to persist compute capacity observation")
		return
	}
	if err := h.recordComputeEvents(r.Context(), rep); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to persist compute terminal events")
		return
	}
	var cancels []string
	var places []ComputePlacement
	h.trackComputeFront(rep.WorkspaceID, func() { cancels, places = h.computeStore().apply(rep) })
	h.publish(protocol.EventComputeUpdated, rep.WorkspaceID, "system", "", map[string]any{"daemon_id": rep.DaemonID})
	writeJSON(w, http.StatusOK, computeReportResponse{Cancel: append([]string{}, cancels...), Place: append([]ComputePlacement{}, places...)})
}

type computeListResponse struct {
	Hosts []ComputeHost `json:"hosts"`
	Jobs  []ComputeJob  `json:"jobs"`
}

// ListCompute returns the workspace's compute hosts and jobs
// (GET /api/compute). With issue_id it returns only jobs owned by that issue
// and, unless descendants=false, by any of its descendants. With project_id
// it returns only jobs whose owning issue is in that project. active_only
// is the status bar snapshot without hosts, finished jobs or sample series.
func (h *Handler) ListCompute(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	if _, ok := requireUserID(w, r); !ok {
		return
	}
	if _, ok := h.workspaceMember(w, r, workspaceID); !ok {
		return
	}
	hosts, jobs := h.computeStore().snapshot(workspaceID)
	if r.URL.Query().Get("active_only") == "true" {
		hosts = nil
		active := jobs[:0]
		for _, job := range jobs {
			if !computeJobActive(job.Status) {
				continue
			}
			job.Resources, job.Fingerprint = nil, nil
			if len(job.Progress) > 0 {
				var progress map[string]json.RawMessage
				if json.Unmarshal(job.Progress, &progress) == nil {
					delete(progress, "rate_series")
					job.Progress, _ = json.Marshal(progress)
				}
			}
			active = append(active, job)
		}
		jobs = active
	}
	if issueRef := r.URL.Query().Get("issue_id"); issueRef != "" {
		issue, ok := h.loadIssueForUser(w, r, issueRef)
		if !ok {
			return
		}
		scope := map[string]bool{uuidToString(issue.ID): true}
		if r.URL.Query().Get("descendants") != "false" {
			if err := h.collectDescendantIssueIDs(r, issue.ID, scope); err != nil {
				writeError(w, http.StatusInternalServerError, "failed to load sub-issues")
				return
			}
		}
		filtered := jobs[:0]
		for _, job := range jobs {
			if scope[job.OwnerIssueID] {
				filtered = append(filtered, job)
			}
		}
		jobs = filtered
	}
	var projectID pgtype.UUID
	if projectRef := r.URL.Query().Get("project_id"); projectRef != "" {
		project, ok := h.loadProjectForResource(w, r, projectRef)
		if !ok {
			return
		}
		projectID = project.ID
	}
	jobs, err := h.scopeComputeJobs(r, parseUUID(workspaceID), projectID, jobs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load compute issue scopes")
		return
	}
	if hosts == nil {
		hosts = []ComputeHost{}
	}
	if jobs == nil {
		jobs = []ComputeJob{}
	}
	writeJSON(w, http.StatusOK, computeListResponse{Hosts: hosts, Jobs: jobs})
}

// Resolve project membership and attribution on the snapshot copy. Never
// display project or node labels supplied by a reporting daemon.
func (h *Handler) scopeComputeJobs(r *http.Request, workspaceID, projectID pgtype.UUID, jobs []ComputeJob) ([]ComputeJob, error) {
	seen := map[string]bool{}
	ids := make([]pgtype.UUID, 0, len(jobs))
	for _, job := range jobs {
		if job.OwnerIssueID == "" || seen[job.OwnerIssueID] {
			continue
		}
		seen[job.OwnerIssueID] = true
		// Owner ids come from daemon reports; skip any that are not UUIDs.
		id, err := util.ParseUUID(job.OwnerIssueID)
		if err != nil {
			continue
		}
		ids = append(ids, id)
	}
	byIssue := make(map[string]db.ListComputeIssueScopesRow, len(ids))
	if len(ids) > 0 {
		rows, err := h.Queries.ListComputeIssueScopes(r.Context(), db.ListComputeIssueScopesParams{WorkspaceID: workspaceID, Ids: ids})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			byIssue[row.ID.String()] = row
		}
	}
	filtered := jobs[:0]
	for _, job := range jobs {
		scope := byIssue[job.OwnerIssueID]
		if projectID.Valid && scope.ProjectID != projectID {
			continue
		}
		job.ProjectID, job.ProjectTitle = optionalUUIDString(scope.ProjectID), scope.ProjectTitle.String
		job.NodeID, job.NodeTitle = optionalUUIDString(scope.NodeID), scope.NodeTitle.String
		job.IssueTitle = scope.Title
		job.IssueAssigneeAgentID = optionalUUIDString(scope.IssueAssigneeAgentID)
		job.IssueAssigneeAgentName = scope.IssueAssigneeAgentName.String
		filtered = append(filtered, job)
	}
	return filtered, nil
}

// collectDescendantIssueIDs walks the sub-issue tree breadth-first, bounded so
// a pathological tree cannot turn one read into thousands of queries.
func (h *Handler) collectDescendantIssueIDs(r *http.Request, root pgtype.UUID, into map[string]bool) error {
	frontier := []pgtype.UUID{root}
	for len(frontier) > 0 && len(into) < computeMaxDescendants {
		var next []pgtype.UUID
		for _, parent := range frontier {
			children, err := h.Queries.ListChildIssues(r.Context(), parent)
			if err != nil {
				return err
			}
			for _, child := range children {
				id := uuidToString(child.ID)
				if into[id] {
					continue
				}
				into[id] = true
				next = append(next, child.ID)
			}
		}
		frontier = next
	}
	return nil
}

// CancelCompute queues a cancellation for the job's daemon
// (POST /api/compute/jobs/{jobId}/cancel).
func (h *Handler) CancelCompute(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	if _, ok := requireUserID(w, r); !ok {
		return
	}
	if _, ok := h.workspaceMember(w, r, workspaceID); !ok {
		return
	}
	jobID := chi.URLParam(r, "jobId")
	if r.Header.Get("X-Actor-Source") == "task_token" {
		ws, _, task, ok := h.eventActor(w, r)
		if !ok {
			return
		}
		if !task.IssueID.Valid {
			writeError(w, http.StatusForbidden, "current issue assignee required")
			return
		}
		tx, err := h.TxStarter.Begin(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "cannot check compute control authority")
			return
		}
		defer tx.Rollback(r.Context())
		if _, err = tx.Exec(r.Context(), "SELECT id FROM issue WHERE id=$1 AND workspace_id=$2 FOR SHARE", task.IssueID, ws); err != nil {
			writeError(w, http.StatusInternalServerError, "cannot lock compute conversation")
			return
		}
		issue, err := h.Queries.WithTx(tx).GetIssueInWorkspace(r.Context(), db.GetIssueInWorkspaceParams{ID: task.IssueID, WorkspaceID: ws})
		if err != nil || issue.AssigneeType.String != "agent" || issue.AssigneeID != task.AgentID {
			writeError(w, http.StatusForbidden, "current issue assignee required")
			return
		}
		_, jobs := h.computeStore().snapshot(workspaceID)
		allowed := false
		for _, job := range jobs {
			if job.ID == jobID && job.OwnerIssueID == uuidToString(issue.ID) {
				allowed = true
				break
			}
		}
		if !allowed {
			writeError(w, http.StatusNotFound, "job not found in current issue")
			return
		}
	}
	var job ComputeJob
	var ok bool
	h.trackComputeFront(workspaceID, func() { job, ok = h.computeStore().requestCancel(workspaceID, jobID) })
	if !ok {
		if job.ID != "" {
			writeError(w, http.StatusConflict, "job is not active")
			return
		}
		writeError(w, http.StatusNotFound, "job not found")
		return
	}
	if terminalComputeEvent(job.Status) {
		if err := h.recordComputeEvents(r.Context(), computeReport{WorkspaceID: workspaceID, Jobs: []ComputeJob{job}}); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to persist compute cancellation")
			return
		}
	}
	h.publish(protocol.EventComputeUpdated, workspaceID, "member", requestUserID(r), map[string]any{"job_id": job.ID})
	writeJSON(w, http.StatusAccepted, job)
}
