package daemon

import (
	"context"
	"encoding/json"
	"time"

	"github.com/multica-ai/multica/server/internal/agentquota"
)

// Compute reporting (E3): the daemon pushes a snapshot of its host and its
// durable-compute jobs to the server, which keeps the latest one and
// broadcasts it to clients. Cancellations requested from the UI come back in
// the report response.

const (
	computeReportActiveEvery = 5 * time.Second
	// A daemon also picks up placed jobs with its report, so an idle one
	// still reports often enough for a placement to start promptly.
	computeReportIdleEvery = 15 * time.Second
	computeReportKeepDone  = 7 * 24 * time.Hour
	computeReportMaxJobs   = 200
	computeReportSeriesLen = 60
)

type computeReportHost struct {
	hostSnapshot
	JobsRunning     int   `json:"jobs_running"`
	JobsQueued      int   `json:"jobs_queued"`
	JobsRSSBytes    int64 `json:"jobs_rss_bytes"`
	ReservedBytes   int64 `json:"reserved_bytes"`
	JobsCores       int   `json:"jobs_cores"`
	DaemonUptimeSec int64 `json:"daemon_uptime_seconds"`
	// ComputeOnly marks a daemon that hosts no agent runtimes (DEMO1-1184).
	ComputeOnly bool            `json:"compute_only,omitempty"`
	Fingerprint *envFingerprint `json:"fingerprint,omitempty"`
}

type computeReportSample struct {
	At        time.Time `json:"t"`
	CPUUtil   float64   `json:"cpu_util"`
	RSSBytes  int64     `json:"rss_bytes"`
	ReadRate  float64   `json:"read_bytes_per_s"`
	WriteRate float64   `json:"write_bytes_per_s"`
	Rate      *float64  `json:"rate,omitempty"`
}

type computeReportResources struct {
	PinnedCPU     *int                  `json:"pinned_cpu,omitempty"`
	CPUUtil       float64               `json:"cpu_util"`
	RSSBytes      int64                 `json:"rss_bytes"`
	ReadRate      float64               `json:"read_bytes_per_s"`
	WriteRate     float64               `json:"write_bytes_per_s"`
	Processes     int                   `json:"processes"`
	PeakRSSBytes  int64                 `json:"peak_rss_bytes"`
	CPUSeconds    float64               `json:"cpu_seconds"`
	WallSeconds   float64               `json:"wall_seconds"`
	ReadBytes     int64                 `json:"read_bytes"`
	WriteBytes    int64                 `json:"write_bytes"`
	OutputBytes   int64                 `json:"output_bytes"`
	Series        []computeReportSample `json:"series,omitempty"`
	AffinityFixes int                   `json:"affinity_fixes,omitempty"`
}

type computeReportProgress struct {
	Done       float64            `json:"done"`
	Total      float64            `json:"total,omitempty"`
	Unit       string             `json:"unit,omitempty"`
	Message    string             `json:"message,omitempty"`
	Percent    *float64           `json:"percent,omitempty"`
	RateShort  float64            `json:"rate_short"`
	RateLong   float64            `json:"rate_long"`
	RateEarly  float64            `json:"rate_early"`
	RateSlope  float64            `json:"rate_slope_per_hour"`
	ETASeconds *float64           `json:"eta_seconds,omitempty"`
	Trend      string             `json:"trend"`
	TrendSince *time.Time         `json:"trend_since,omitempty"`
	UpdatedAt  *time.Time         `json:"updated_at,omitempty"`
	RateSeries []offloadRatePoint `json:"rate_series,omitempty"`
}

type computeReportJob struct {
	ID                string                  `json:"id"`
	Workload          string                  `json:"workload"`
	Class             string                  `json:"class"`
	Status            string                  `json:"status"`
	StatusText        string                  `json:"status_text,omitempty"`
	OwnerIssueID      string                  `json:"owner_issue_id"`
	OwnerAgentID      string                  `json:"owner_agent_id"`
	OwnerAgentName    string                  `json:"owner_agent_name,omitempty"`
	OwnerTaskID       string                  `json:"owner_task_id,omitempty"`
	CallbackWakeAgent *bool                   `json:"callback_wake_agent,omitempty"`
	CreatedAt         time.Time               `json:"created_at"`
	StartedAt         *time.Time              `json:"started_at,omitempty"`
	CompletedAt       *time.Time              `json:"completed_at,omitempty"`
	HeartbeatAt       *time.Time              `json:"heartbeat_at,omitempty"`
	Exit              *offloadExit            `json:"exit,omitempty"`
	Progress          *computeReportProgress  `json:"progress,omitempty"`
	Resources         *computeReportResources `json:"resources,omitempty"`
	Prediction        *offloadPrediction      `json:"prediction,omitempty"`
	Admission         *offloadAdmission       `json:"admission,omitempty"`
	Actual            *offloadActual          `json:"actual,omitempty"`
	CodeRevision      string                  `json:"code_revision,omitempty"`
	Dirty             bool                    `json:"dirty,omitempty"`
	Fingerprint       *envFingerprint         `json:"fingerprint,omitempty"`
	Placement         *computeReportPlacement `json:"placement,omitempty"`
	Gang              *offloadGang            `json:"gang,omitempty"`
}

// computeReportPlacement is the shared-path side of a placed job.
type computeReportPlacement struct {
	Reason             string           `json:"reason,omitempty"`
	SharedWorkDir      string           `json:"shared_workdir,omitempty"`
	SharedArtifactRoot string           `json:"shared_artifact_root,omitempty"`
	Staging            *offloadTransfer `json:"staging,omitempty"`
	CopyBack           *offloadTransfer `json:"copy_back,omitempty"`
}

type computeReportRequest struct {
	WorkspaceID string             `json:"workspace_id"`
	DaemonID    string             `json:"daemon_id"`
	ComputeOnly bool               `json:"compute_only,omitempty"`
	MachineID   string             `json:"machine_id,omitempty"`
	Hostname    string             `json:"hostname"`
	Host        computeReportHost  `json:"host"`
	Jobs        []computeReportJob `json:"jobs"`
	// AcceptsPlacement and SharedRoot tell the server this daemon runs jobs
	// placed from another host (DEMO1-1185).
	AcceptsPlacement bool   `json:"accepts_placement"`
	SharedRoot       string `json:"shared_root,omitempty"`
	// Antigravity is this host's agy quota reading, omitted where agy is
	// not available (DEMO1-2865).
	Antigravity *agentquota.AntigravityReading `json:"antigravity,omitempty"`
}

type computeReportResponse struct {
	Cancel []string           `json:"cancel"`
	Place  []computePlacement `json:"place"`
}

func reportJob(job *offloadJob) computeReportJob {
	out := computeReportJob{ID: job.ID, Workload: job.Workload, Class: job.Class, Status: job.Status, StatusText: job.Progress, OwnerIssueID: job.OwnerIssueID, OwnerAgentID: job.OwnerAgentID, OwnerAgentName: job.OwnerAgentName, OwnerTaskID: job.OwnerTaskID, CallbackWakeAgent: &job.CallbackPolicy.WakeAgent, CreatedAt: job.CreatedAt, StartedAt: job.StartedAt, CompletedAt: job.CompletedAt, HeartbeatAt: job.HeartbeatAt, Exit: job.Exit, Prediction: job.Prediction, Admission: job.Admission, Actual: job.Actual, CodeRevision: job.CodeRevision, Dirty: job.Dirty, Fingerprint: job.Fingerprint, Gang: job.Gang.public()}
	if out.Class == "" {
		out.Class = "unclassified"
	}
	if pl := job.Placement; pl != nil {
		rp := &computeReportPlacement{SharedWorkDir: pl.SharedWorkDir, SharedArtifactRoot: pl.SharedArtifactRoot, Staging: pl.Staging, CopyBack: pl.CopyBack}
		var sel struct {
			Reason string `json:"reason"`
		}
		if json.Unmarshal(pl.Selection, &sel) == nil {
			rp.Reason = sel.Reason
		}
		out.Placement = rp
	}
	if job.Admission != nil {
		// The host snapshot inside the decision duplicates the host report.
		adm := *job.Admission
		adm.Host = hostSnapshot{}
		out.Admission = &adm
	}
	if p := job.ProgressReport; p != nil {
		rp := &computeReportProgress{Done: p.Done, Total: p.Total, Unit: p.Unit, Message: p.Message, Percent: p.Percent, RateShort: p.RateShort, RateLong: p.RateLong, RateEarly: p.RateEarly, RateSlope: p.RateSlope, ETASeconds: p.ETASeconds, Trend: p.Trend, TrendSince: p.TrendSince, UpdatedAt: p.UpdatedAt}
		series := p.RateHistory
		if len(series) > computeReportSeriesLen {
			series = series[len(series)-computeReportSeriesLen:]
		}
		rp.RateSeries = series
		out.Progress = rp
	}
	if p := job.Profile; p != nil {
		r := &computeReportResources{PinnedCPU: p.PinnedCPU, PeakRSSBytes: p.PeakRSSBytes, CPUSeconds: p.CPUSeconds, WallSeconds: p.WallSeconds, ReadBytes: p.ReadBytes, WriteBytes: p.WriteBytes, OutputBytes: p.OutputBytes, AffinityFixes: p.AffinityFixes}
		samples := p.Samples
		if len(samples) > computeReportSeriesLen {
			samples = samples[len(samples)-computeReportSeriesLen:]
		}
		for _, s := range samples {
			r.Series = append(r.Series, computeReportSample{At: s.At, CPUUtil: s.CPUUtil, RSSBytes: s.RSSBytes, ReadRate: s.ReadRate, WriteRate: s.WriteRate, Rate: s.Rate})
		}
		if n := len(p.Samples); n > 0 && job.Status == "running" {
			last := p.Samples[n-1]
			r.CPUUtil, r.RSSBytes, r.ReadRate, r.WriteRate, r.Processes = last.CPUUtil, last.RSSBytes, last.ReadRate, last.WriteRate, last.Processes
		}
		out.Resources = r
	}
	return out
}

// buildComputeReports groups the jobs by workspace and attaches the host
// snapshot. Every workspace this daemon serves gets a report, so a host with
// no jobs still shows its capacity.
func (m *offloadManager) buildComputeReports(workspaceIDs []string, daemonID string, computeOnly bool, started time.Time) []computeReportRequest {
	jobs := m.list()
	host, _ := m.probe.snapshot(m.root)
	h := computeReportHost{hostSnapshot: host, DaemonUptimeSec: int64(time.Since(started).Seconds()), ComputeOnly: computeOnly, Fingerprint: m.env.get()}
	for _, r := range m.reservations() {
		h.JobsRSSBytes += r.ObservedRSS
		h.ReservedBytes += max(0, r.PredictedPeak-r.ObservedRSS)
		h.JobsCores += max(1, r.Cores)
	}
	byWS := map[string][]computeReportJob{}
	history := map[string][]computeReportJob{}
	now := time.Now()
	for _, job := range jobs {
		switch job.Status {
		case "running":
			h.JobsRunning++
		case "queued", "starting":
			h.JobsQueued++
		}
		if job.CompletedAt != nil && now.Sub(*job.CompletedAt) > computeReportKeepDone {
			continue
		}
		workspaceID := job.OwnerWorkspaceID
		// The limit applies to history. A long-lived active job can be
		// older than hundreds of finished jobs and still owns live work.
		if terminalOffloadStatus(job.Status) {
			if len(history[workspaceID]) < computeReportMaxJobs {
				history[workspaceID] = append(history[workspaceID], reportJob(job))
			}
			continue
		}
		byWS[workspaceID] = append(byWS[workspaceID], reportJob(job))
	}
	seen := map[string]bool{}
	var out []computeReportRequest
	add := func(ws string) {
		if ws == "" || seen[ws] {
			return
		}
		seen[ws] = true
		list := byWS[ws]
		keep := min(len(history[ws]), max(0, computeReportMaxJobs-len(list)))
		list = append(list, history[ws][:keep]...)
		if list == nil {
			list = []computeReportJob{}
		}
		out = append(out, computeReportRequest{WorkspaceID: ws, DaemonID: daemonID, ComputeOnly: computeOnly, MachineID: hostMachineID(), Hostname: host.Hostname, Host: h, Jobs: list, AcceptsPlacement: m.sharedRoot != "", SharedRoot: m.sharedRoot})
	}
	for _, ws := range workspaceIDs {
		add(ws)
	}
	for ws := range byWS {
		add(ws)
	}
	for ws := range history {
		add(ws)
	}
	return out
}

// hasActiveJobs reports whether any job is queued, starting or running.
func (m *offloadManager) hasActiveJobs() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, job := range m.jobs {
		if job.Status == "running" || job.Status == "queued" || job.Status == "starting" {
			return true
		}
	}
	return false
}

// applyRemoteCancels cancels jobs a user asked to stop from the UI. Only jobs
// in the reporting workspace are touched.
func (m *offloadManager) applyRemoteCancels(workspaceID string, ids []string) {
	for _, id := range ids {
		job, ok := m.get(id)
		if !ok || job.OwnerWorkspaceID != workspaceID || terminalOffloadStatus(job.Status) || job.CancelRequested {
			continue
		}
		if _, err := m.requestCancel(id); err != nil {
			m.logger.Warn("offload: remote cancel failed", "job", id, "error", err)
		}
	}
}

func (c *Client) ReportCompute(ctx context.Context, req computeReportRequest) (*computeReportResponse, error) {
	var resp computeReportResponse
	if err := c.postJSON(ctx, "/api/daemon/compute/report", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

func (d *Daemon) watchedWorkspaceIDs() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]string, 0, len(d.workspaces))
	for id := range d.workspaces {
		out = append(out, id)
	}
	return out
}

// computeReportLoop pushes compute snapshots: every few seconds while a job is
// active, about once a minute otherwise.
func (d *Daemon) computeReportLoop(ctx context.Context) {
	started := time.Now()
	var lastIdle time.Time
	ticker := time.NewTicker(computeReportActiveEvery)
	defer ticker.Stop()
	// The first report goes out immediately, so a freshly started host shows
	// up without waiting for the first tick.
	for first := true; ; first = false {
		if !first {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
		if !d.offloads.hasActiveJobs() && time.Since(lastIdle) < computeReportIdleEvery {
			continue
		}
		if !d.offloads.hasActiveJobs() {
			lastIdle = time.Now()
		}
		antigravity := d.agyUsage.latest()
		for _, rep := range d.offloads.buildComputeReports(d.watchedWorkspaceIDs(), d.cfg.DaemonID, d.cfg.ComputeOnly, started) {
			rep.Antigravity = antigravity
			reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			resp, err := d.client.ReportCompute(reqCtx, rep)
			cancel()
			if err != nil {
				d.logger.Debug("compute report failed", "workspace", rep.WorkspaceID, "error", err)
				continue
			}
			if len(resp.Cancel) > 0 {
				d.offloads.applyRemoteCancels(rep.WorkspaceID, resp.Cancel)
			}
			if len(resp.Place) > 0 {
				d.offloads.acceptPlacements(rep.WorkspaceID, resp.Place)
			}
		}
	}
}
