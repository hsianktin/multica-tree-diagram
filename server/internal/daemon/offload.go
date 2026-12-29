package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/daemon/processtree"
)

const (
	offloadStateVersion  = 1
	offloadCallbackLimit = 4096
)

type offloadSubmission struct {
	Workload     string                `json:"workload"`
	Command      []string              `json:"command"`
	WorkDir      string                `json:"workdir"`
	ArtifactRoot string                `json:"artifact_root"`
	CodeRevision string                `json:"code_revision,omitempty"`
	Dirty        bool                  `json:"dirty"`
	Environment  map[string]string     `json:"environment,omitempty"`
	Inputs       json.RawMessage       `json:"inputs,omitempty"`
	Parameters   json.RawMessage       `json:"parameters,omitempty"`
	Seeds        []string              `json:"seeds,omitempty"`
	Outputs      []string              `json:"outputs,omitempty"`
	Callback     offloadCallbackPolicy `json:"callback"`
	// Class is test (default) or production.
	Class string `json:"class,omitempty"`
	// MaxWallSeconds caps a test run (at most 6 h). Nil means no cap.
	MaxWallSeconds *int `json:"max_wall_seconds,omitempty"`
	// FromTest and Scale are required for a production run.
	FromTest string        `json:"from_test,omitempty"`
	Scale    *offloadScale `json:"scale,omitempty"`
	// Gang is set by the server on the parts of a multi-host Julia gang
	// (DEMO1-1186).
	Gang *offloadGang `json:"gang,omitempty"`
}

type offloadCallbackPolicy struct {
	WakeAgent bool `json:"wake_agent"`
	MaxBytes  int  `json:"max_bytes,omitempty"`
}

type offloadArtifact struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

type offloadExit struct {
	Class   string `json:"class"`
	Code    int    `json:"code"`
	Message string `json:"message,omitempty"`
}

type offloadCallbackState struct {
	DeliveredAt *time.Time `json:"delivered_at,omitempty"`
	Attempts    int        `json:"attempts"`
	LastError   string     `json:"last_error,omitempty"`
}

// offloadNotice is a supervision notice recorded by daemons that posted one
// on each transition into slowing or stalled. Notices are no longer raised or
// delivered (DEMO1-2566); the field only keeps older manifests readable.
type offloadNotice struct {
	Trend       string     `json:"trend"`
	RaisedAt    time.Time  `json:"raised_at"`
	Content     string     `json:"content"`
	DeliveredAt *time.Time `json:"delivered_at,omitempty"`
	Attempts    int        `json:"attempts"`
	LastError   string     `json:"last_error,omitempty"`
}

type offloadJob struct {
	Version            int                   `json:"version"`
	ID                 string                `json:"id"`
	OwnerIssueID       string                `json:"owner_issue_id"`
	OwnerAgentID       string                `json:"owner_agent_id"`
	OwnerAgentName     string                `json:"owner_agent_name,omitempty"`
	OwnerTaskID        string                `json:"owner_task_id,omitempty"`
	OwnerWorkspaceID   string                `json:"owner_workspace_id"`
	Workload           string                `json:"workload"`
	Command            []string              `json:"command"`
	WorkDir            string                `json:"workdir"`
	ArtifactRoot       string                `json:"artifact_root"`
	CodeRevision       string                `json:"code_revision,omitempty"`
	Dirty              bool                  `json:"dirty"`
	Environment        map[string]string     `json:"environment,omitempty"`
	Inputs             json.RawMessage       `json:"inputs,omitempty"`
	Parameters         json.RawMessage       `json:"parameters,omitempty"`
	Seeds              []string              `json:"seeds,omitempty"`
	RequestedOutputs   []string              `json:"requested_outputs,omitempty"`
	Status             string                `json:"status"`
	Progress           string                `json:"progress"`
	QueueOrder         uint64                `json:"queue_order,omitempty"`
	CreatedAt          time.Time             `json:"created_at"`
	StartedAt          *time.Time            `json:"started_at,omitempty"`
	CompletedAt        *time.Time            `json:"completed_at,omitempty"`
	HeartbeatAt        *time.Time            `json:"heartbeat_at,omitempty"`
	Attempts           int                   `json:"attempts"`
	StdoutPath         string                `json:"stdout_path"`
	StderrPath         string                `json:"stderr_path"`
	ManifestPath       string                `json:"manifest_path"`
	Artifacts          []offloadArtifact     `json:"artifacts,omitempty"`
	Exit               *offloadExit          `json:"exit,omitempty"`
	CancellationHandle string                `json:"cancellation_handle"`
	CancelRequested    bool                  `json:"cancel_requested,omitempty"`
	CallbackPolicy     offloadCallbackPolicy `json:"callback_policy"`
	Callback           offloadCallbackState  `json:"callback"`

	// Run class and measurement (E1). Jobs persisted before classes existed
	// have an empty Class and run unconfined, as they did.
	Class          string             `json:"class,omitempty"`
	WallLimitSecs  int                `json:"wall_limit_seconds,omitempty"`
	WallLimited    bool               `json:"wall_limited,omitempty"`
	FromTest       string             `json:"from_test,omitempty"`
	Prediction     *offloadPrediction `json:"prediction,omitempty"`
	Admission      *offloadAdmission  `json:"admission,omitempty"`
	Profile        *offloadProfile    `json:"profile,omitempty"`
	Actual         *offloadActual     `json:"actual,omitempty"`
	ProgressPath   string             `json:"progress_path,omitempty"`
	ProgressReport *offloadProgress   `json:"progress_report,omitempty"`
	Notices        []offloadNotice    `json:"notices,omitempty"`
	// Fingerprint is the host environment the job last started under
	// (DEMO1-1184), recorded next to CodeRevision and Dirty.
	Fingerprint *envFingerprint `json:"fingerprint,omitempty"`
	// Placement is set on a job the server routed to this daemon
	// (DEMO1-1185): it runs in a scratch copy of a shared workdir.
	Placement *offloadPlacement `json:"placement,omitempty"`
	// Gang is this job's part in a multi-host gang (DEMO1-1186), without
	// the cluster cookie.
	Gang *offloadGang `json:"gang,omitempty"`
}

type offloadOwner struct {
	IssueID     string
	AgentID     string
	AgentName   string
	TaskID      string
	WorkspaceID string
	WorkDir     string
}

// offloadDelivery is one comment the supervisor posts: a terminal callback.
// TaskID is the submitting task; the server authors the comment as compute-supervisor with that task as its lineage and prefixes the
// owning agent's mention when WakeAgent is set.
type offloadDelivery struct {
	WorkspaceID string
	IssueID     string
	TaskID      string
	AgentID     string
	Content     string
	WakeAgent   bool
	// JobID and Grant authorise a placed job's callback on a daemon that
	// does not run the submitting task.
	JobID         string
	Grant         string
	TerminalState string
}

type offloadPoster func(context.Context, offloadDelivery) error

type hostProbe interface {
	snapshot(path string) (hostSnapshot, error)
}

// offloadRejectedError is returned when a production run can never fit this
// host. It carries the prediction and decision so the caller sees why.
type offloadRejectedError struct {
	Prediction offloadPrediction
	Admission  offloadAdmission
}

func (e *offloadRejectedError) Error() string {
	return "production run rejected: " + e.Admission.Reason
}

type offloadManager struct {
	root       string
	logger     *slog.Logger
	callback   offloadPoster
	probe      hostProbe
	progress   progressPolicy
	admission  admissionPolicy
	sampleTick time.Duration
	now        func() time.Time
	env        *fingerprintCache
	// sharedRoot is where placed jobs must live; empty disables placement.
	sharedRoot string

	schedMu       sync.Mutex
	restartPaused bool // guarded by mu, blocks new executions and callback deliveries
	mu            sync.Mutex
	jobs          map[string]*offloadJob
	cancel        map[string]context.CancelFunc
	rootPID       map[string]int
	delivering    map[string]bool
	testSeq       int
	queueOrder    uint64
	ctx           context.Context
}

func newOffloadManager(root string, logger *slog.Logger, callback offloadPoster) *offloadManager {
	return &offloadManager{
		root: root, logger: logger, callback: callback,
		probe: defaultHostProbe(), progress: defaultProgressPolicy(), admission: defaultAdmissionPolicy(),
		sampleTick: 2 * time.Second, now: func() time.Time { return time.Now().UTC() }, env: newFingerprintCache(), sharedRoot: computeSharedRoot(),
		jobs: make(map[string]*offloadJob), cancel: make(map[string]context.CancelFunc), rootPID: make(map[string]int), delivering: make(map[string]bool),
	}
}

func (m *offloadManager) start(ctx context.Context) error {
	if err := os.MkdirAll(m.root, 0o700); err != nil {
		return err
	}
	m.ctx = ctx
	entries, err := os.ReadDir(m.root)
	if err != nil {
		return err
	}
	var pending []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		job, err := m.read(entry.Name())
		if err != nil {
			m.logger.Warn("offload: skip invalid persisted job", "job", entry.Name(), "error", err)
			continue
		}
		if job.Status == "running" {
			job.Status, job.Progress = "queued", "recovered after daemon restart"
			_ = m.persist(job)
		}
		m.jobs[job.ID] = job
		m.queueOrder = max(m.queueOrder, job.QueueOrder)
		if terminalOffloadStatus(job.Status) && job.Callback.DeliveredAt == nil {
			pending = append(pending, job.ID)
		}
	}
	// Finish populating jobs before callback goroutines read the map.
	for _, id := range pending {
		go m.deliver(id)
	}
	go m.schedule()
	go m.background(ctx)
	return nil
}

// background retries undelivered callbacks/notices and re-runs admission so a
// waiting production run starts once the host frees up.
func (m *offloadManager) background(ctx context.Context) {
	retry := time.NewTicker(30 * time.Second)
	sched := time.NewTicker(10 * time.Second)
	defer retry.Stop()
	defer sched.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sched.C:
			m.schedule()
		case <-retry.C:
			m.mu.Lock()
			var pending []string
			for id, job := range m.jobs {
				if terminalOffloadStatus(job.Status) && job.Callback.DeliveredAt == nil {
					pending = append(pending, id)
				}
			}
			m.mu.Unlock()
			for _, id := range pending {
				go m.deliver(id)
			}
		}
	}
}

func terminalOffloadStatus(status string) bool {
	return status == "succeeded" || status == "failed" || status == "cancelled"
}

func (m *offloadManager) submit(owner offloadOwner, in offloadSubmission) (*offloadJob, error) {
	return m.create(owner, in, nil)
}

// Local jobs keep work and artifacts in the same namespace. A scratch
// directory must already exist, so a missing mount cannot be silently
// replaced by a new directory during submission.
func (m *offloadManager) localComputeRoot(owner offloadOwner, work string) (string, error) {
	root, err := filepath.Abs(owner.WorkDir)
	if err != nil {
		return "", err
	}
	if underPath(work, root) {
		if _, ok := insideRoot(work, root); ok {
			return root, nil
		}
	}
	if m.sharedRoot != "" {
		for _, id := range []string{owner.TaskID, owner.IssueID} {
			if !filepath.IsLocal(id) || filepath.Base(id) != id || id == "." {
				continue
			}
			scratch := filepath.Join(m.sharedRoot, ".tmp", id)
			if !underPath(work, scratch) {
				continue
			}
			// Resolve from the trusted shared root, not from a potentially
			// redirected .tmp or owner directory.
			real, err := filepath.EvalSymlinks(m.sharedRoot)
			if err != nil {
				return "", err
			}
			resolved, err := filepath.EvalSymlinks(scratch)
			if err != nil || resolved != filepath.Join(real, ".tmp", id) {
				continue
			}
			if _, ok := insideRoot(work, scratch); ok {
				if m.sharedRoot == defaultComputeSharedRoot && !offRootFilesystem(work) {
					return "", fmt.Errorf("scratch %s must be mounted separately from /", work)
				}
				return scratch, nil
			}
		}
	}
	return "", errors.New("workdir must be inside the active task workdir or its task/issue scratch directory")
}

// The artifact directory may be created when persisting the first manifest.
// Check its nearest existing ancestor, including dangling symlinks.
func localArtifactPath(path, root string) bool {
	if !underPath(path, root) {
		return false
	}
	for path != root {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			break
		}
		path = filepath.Dir(path)
	}
	_, ok := insideRoot(path, root)
	return ok
}

// create validates and persists a job. A local submission (placed == nil)
// uses the task workdir or shared scratch. A job placed by the server
// (DEMO1-1185) has been checked against the shared root already and runs in
// its scratch copy, under the id the server chose.
func (m *offloadManager) create(owner offloadOwner, in offloadSubmission, placed *offloadPlacement) (*offloadJob, error) {
	if strings.TrimSpace(owner.IssueID) == "" {
		return nil, errors.New("offload requires an issue-owned task")
	}
	if len(in.Command) == 0 || strings.TrimSpace(in.Command[0]) == "" {
		return nil, errors.New("command is required")
	}
	var workdir, artifactRoot string
	var rel string
	var err error
	if placed != nil {
		workdir, artifactRoot = placed.ScratchWorkDir, placed.ScratchArtifactRoot
	} else {
		workdir, err = filepath.Abs(in.WorkDir)
		if err != nil {
			return nil, err
		}
		ownerRoot, err := m.localComputeRoot(owner, workdir)
		if err != nil {
			return nil, err
		}
		artifactRoot = in.ArtifactRoot
		if artifactRoot == "" {
			artifactRoot = workdir
		}
		artifactRoot, err = filepath.Abs(artifactRoot)
		if err != nil {
			return nil, err
		}
		if !localArtifactPath(artifactRoot, ownerRoot) {
			return nil, errors.New("artifact_root must be under the same task or scratch root as workdir")
		}
	}
	for _, output := range in.Outputs {
		path := output
		if !filepath.IsAbs(path) {
			path = filepath.Join(artifactRoot, path)
		}
		path, err = filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("resolve output %q: %w", output, err)
		}
		rel, err = filepath.Rel(artifactRoot, path)
		if err != nil || !filepath.IsLocal(rel) {
			return nil, fmt.Errorf("output %q must be inside artifact_root", output)
		}
	}
	if in.Callback.MaxBytes <= 0 || in.Callback.MaxBytes > offloadCallbackLimit {
		in.Callback.MaxBytes = offloadCallbackLimit
	}
	class := strings.TrimSpace(in.Class)
	if class == "" {
		class = offloadClassTest
	}
	if class != offloadClassTest && class != offloadClassProduction && !(class == offloadClassWorker && placed != nil) {
		return nil, fmt.Errorf("unknown class %q (test|production)", class)
	}

	now := m.now()
	id := uuid.NewString()
	if placed != nil {
		id = placed.JobID
	}
	jobDir := filepath.Join(m.root, id)
	job := &offloadJob{Version: offloadStateVersion, ID: id, OwnerIssueID: owner.IssueID, OwnerAgentID: owner.AgentID, OwnerAgentName: owner.AgentName, OwnerTaskID: owner.TaskID, OwnerWorkspaceID: owner.WorkspaceID, Workload: strings.TrimSpace(in.Workload), Command: append([]string(nil), in.Command...), WorkDir: workdir, ArtifactRoot: artifactRoot, CodeRevision: in.CodeRevision, Dirty: in.Dirty, Environment: cloneStringMap(in.Environment), Inputs: append(json.RawMessage(nil), in.Inputs...), Parameters: append(json.RawMessage(nil), in.Parameters...), Seeds: append([]string(nil), in.Seeds...), RequestedOutputs: append([]string(nil), in.Outputs...), Status: "queued", Progress: "accepted by daemon supervisor", CreatedAt: now, StdoutPath: filepath.Join(jobDir, "stdout.log"), StderrPath: filepath.Join(jobDir, "stderr.log"), ManifestPath: filepath.Join(artifactRoot, ".multica", "offloads", id+".json"), CancellationHandle: "offload:" + id, CallbackPolicy: in.Callback, Class: class, ProgressPath: filepath.Join(jobDir, "progress.jsonl"), Placement: placed}

	switch class {
	case offloadClassTest:
		if in.MaxWallSeconds != nil {
			seconds := *in.MaxWallSeconds
			if seconds <= 0 {
				return nil, errors.New("a test run's max_wall_seconds must be positive when supplied")
			}
			if seconds > int(maxTestWallLimit/time.Second) {
				return nil, fmt.Errorf("a test run's wall-time cap cannot exceed %s", maxTestWallLimit)
			}
			job.WallLimitSecs = seconds
		}
	case offloadClassProduction:
		if in.FromTest == "" {
			return nil, errors.New("a production run requires --from-test <job-id>: submit a test run of the same workload first so its measured profile can be scaled")
		}
		if in.Scale == nil {
			return nil, errors.New("a production run requires its scale relative to the test (cores, size factor, replicas, scaling assumptions)")
		}
		scale, err := normalizeScale(*in.Scale)
		if err != nil {
			return nil, err
		}
		m.mu.Lock()
		test := m.jobs[in.FromTest]
		var testCopy offloadJob
		if test != nil {
			testCopy = *test
		}
		m.mu.Unlock()
		switch {
		case test == nil:
			return nil, fmt.Errorf("test run %s is not known to this daemon; production runs must be admitted on the host that measured the test", in.FromTest)
		case testCopy.OwnerWorkspaceID != owner.WorkspaceID:
			return nil, fmt.Errorf("test run %s belongs to another workspace", in.FromTest)
		case testCopy.Class != offloadClassTest:
			return nil, fmt.Errorf("job %s is not a test run", in.FromTest)
		case testCopy.Status != "succeeded" || testCopy.Profile == nil:
			return nil, fmt.Errorf("test run %s has not succeeded (status %s); only a successful, measured test can admit a production run", in.FromTest, testCopy.Status)
		}
		if job.Workload == "" {
			job.Workload = testCopy.Workload
		}
		if job.Workload != testCopy.Workload {
			return nil, fmt.Errorf("workload %q differs from test run workload %q", job.Workload, testCopy.Workload)
		}
		pred := predictProduction(testCopy.ID, *testCopy.Profile, scale)
		probePath := artifactRoot
		if placed != nil {
			// Scratch does not exist yet; it lives on the offload root's disk.
			probePath = m.root
		}
		host, _ := m.probe.snapshot(probePath)
		adm := admitProduction(pred, host, m.reservations(), m.admission)
		adm.DecidedAt, adm.Evaluations = now, 1
		if adm.Decision == admissionRejected {
			return nil, &offloadRejectedError{Prediction: pred, Admission: adm}
		}
		job.FromTest, job.Prediction = testCopy.ID, &pred
		// The decision that matters is the one schedule() takes; record the
		// submit-time view as waiting until then.
		adm.Decision = admissionWaiting
		job.Admission = &adm
		job.Progress = "waiting for admission"
	}
	if err := m.prepareGang(job, in, placed); err != nil {
		return nil, err
	}
	if job.Workload == "" {
		job.Workload = filepath.Base(job.Command[0])
	}
	if err := os.MkdirAll(jobDir, 0o700); err != nil {
		return nil, err
	}
	if job.Gang != nil {
		if err := m.writeGangCookie(id, in.Gang.Cookie); err != nil {
			return nil, err
		}
	}
	m.mu.Lock()
	m.queueOrder++
	job.QueueOrder = m.queueOrder
	err = m.persist(job)
	if err == nil {
		m.jobs[id] = job
	}
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	m.schedule()
	snapshot, _ := m.get(id)
	return snapshot, nil
}

func cloneStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func copyJob(job *offloadJob) *offloadJob {
	raw, _ := json.Marshal(job)
	var out offloadJob
	_ = json.Unmarshal(raw, &out)
	return &out
}

func (m *offloadManager) get(id string) (*offloadJob, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	job, ok := m.jobs[id]
	if !ok {
		return nil, false
	}
	return copyJob(job), true
}

// list returns copies of every job, newest first.
func (m *offloadManager) list() []*offloadJob {
	m.mu.Lock()
	out := make([]*offloadJob, 0, len(m.jobs))
	for _, job := range m.jobs {
		out = append(out, copyJob(job))
	}
	m.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// reservations lists what running jobs hold, for admission. Production runs
// reserve their predicted peak and cores; test and unclassified runs reserve
// one core and what they use now.
func (m *offloadManager) reservations() []runningReservation {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reservationsLocked()
}

func (m *offloadManager) reservationsLocked() []runningReservation {
	var out []runningReservation
	for _, job := range m.jobs {
		if job.Status != "running" {
			continue
		}
		r := runningReservation{Cores: 1}
		if job.Profile != nil && len(job.Profile.Samples) > 0 {
			r.ObservedRSS = job.Profile.Samples[len(job.Profile.Samples)-1].RSSBytes
		}
		if job.Prediction != nil {
			r.PredictedPeak, r.Cores = job.Prediction.PeakRSSBytes, job.Prediction.Cores
		} else {
			r.PredictedPeak = r.ObservedRSS
		}
		out = append(out, r)
	}
	return out
}

// tryPauseForRestart closes the gap between checking for live work and
// cancelling the daemon. Running includes staging and artifact copy-back.
// A queued job and a pending callback are already on disk for the successor.
func (m *offloadManager) tryPauseForRestart() bool {
	if m == nil {
		return true
	}
	// schedule holds schedMu through admission and launch. Defer the update
	// if a scheduling pass is in progress instead of waiting on its probes.
	if !m.schedMu.TryLock() {
		return false
	}
	defer m.schedMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.restartPaused || len(m.delivering) != 0 {
		return false
	}
	for _, job := range m.jobs {
		if job.Status == "running" {
			return false
		}
	}
	m.restartPaused = true
	return true
}

func (m *offloadManager) resumeAfterFailedRestart() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.restartPaused = false
	m.mu.Unlock()
	// Pending callbacks retry on the usual background tick.
	go m.schedule()
}

// schedule runs ordinary production jobs exclusively in queue order. Earlier
// tests can finish together. Once production is waiting, later tests wait
// for it so a stream of test submissions cannot prevent the host from draining.
// Gang parts keep immediate admission because peers already have a deadline.
func (m *offloadManager) schedule() {
	if m.ctx == nil || m.ctx.Err() != nil {
		return
	}
	m.schedMu.Lock()
	defer m.schedMu.Unlock()
	m.mu.Lock()
	if m.restartPaused {
		m.mu.Unlock()
		return
	}
	var queued []*offloadJob
	var running, exclusive bool
	for _, job := range m.jobs {
		switch job.Status {
		case "queued":
			queued = append(queued, job)
		case "running":
			running = true
			exclusive = exclusive || job.Class == offloadClassProduction && job.Gang == nil
		}
	}
	sort.Slice(queued, func(i, j int) bool {
		a, b := queued[i], queued[j]
		if a.QueueOrder != b.QueueOrder {
			return a.QueueOrder < b.QueueOrder
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.ID < b.ID
	})
	m.mu.Unlock()

	blocked := false
	for _, job := range queued {
		m.mu.Lock()
		id, status, class := job.ID, job.Status, job.Class
		cancelled, gang := job.CancelRequested, job.Gang != nil
		m.mu.Unlock()
		if status != "queued" {
			continue
		}
		if cancelled {
			m.finish(id, "cancelled", -1, "cancelled", context.Canceled)
			continue
		}
		production := class == offloadClassProduction && !gang
		if exclusive || !gang && (blocked || production && running) {
			if gang {
				m.finish(id, "failed", -1, "admission_rejected", errors.New("host is running an exclusive production job"))
			} else {
				blocked = blocked || production
				const waiting = "waiting for exclusive production queue"
				m.mu.Lock()
				if job.Status == "queued" && !job.CancelRequested && job.Progress != waiting {
					job.Progress = waiting
					_ = m.persist(job)
				}
				m.mu.Unlock()
			}
			continue
		}
		if class != offloadClassProduction && class != offloadClassWorker {
			running = m.launch(id) || running
			continue
		}
		m.mu.Lock()
		pred := job.Prediction
		root := job.ArtifactRoot
		if job.Placement != nil {
			root = m.root
		}
		m.mu.Unlock()
		if pred == nil {
			m.finish(id, "failed", -1, "admission_error", errors.New("production run has no prediction"))
			continue
		}
		host, _ := m.probe.snapshot(root)
		adm := admitProduction(*pred, host, m.reservations(), m.admission)
		if gang {
			adm = admitGangNow(adm)
		}
		m.mu.Lock()
		if job.Status != "queued" || job.CancelRequested {
			m.mu.Unlock()
			continue
		}
		if prev := job.Admission; prev != nil {
			adm.Evaluations = prev.Evaluations + 1
		} else {
			adm.Evaluations = 1
		}
		adm.DecidedAt = m.now()
		job.Admission = &adm
		switch adm.Decision {
		case admissionWaiting:
			job.Progress = "waiting for admission: " + adm.Reason
		case admissionAdmitted:
			job.Progress = "admitted"
		}
		_ = m.persist(job)
		m.mu.Unlock()
		switch adm.Decision {
		case admissionAdmitted:
			started := m.launch(id)
			running = running || started
			exclusive = exclusive || production && started
		case admissionRejected:
			m.finish(id, "failed", -1, "admission_rejected", errors.New(adm.Reason))
		default:
			blocked = true
		}
	}
}

// launch moves a queued job to running synchronously (so the next admission
// sees its reservation) and starts its process in the background.
func (m *offloadManager) launch(id string) bool {
	// Taken before the lock: a stale cache runs `<tool> --version` probes.
	fingerprint := m.env.get()
	m.mu.Lock()
	job := m.jobs[id]
	if job == nil || job.Status != "queued" || job.CancelRequested {
		m.mu.Unlock()
		return false
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.cancel[id] = cancel
	now := m.now()
	job.Status, job.Progress, job.StartedAt, job.HeartbeatAt, job.Attempts = "running", "process running", &now, &now, job.Attempts+1
	job.Profile, job.ProgressReport, job.WallLimited = &offloadProfile{}, nil, false
	job.Fingerprint = fingerprint
	pinned := -1
	if job.Class == offloadClassTest && offloadAffinitySupported {
		if cpu, ok := chooseTestCPU(m.testSeq); ok {
			pinned = cpu
			job.Profile.PinnedCPU = &cpu
		}
		m.testSeq++
	}
	_ = m.persist(job)
	m.mu.Unlock()
	go m.execute(ctx, cancel, id, pinned)
	return true
}

type offloadRunResult struct {
	err   error
	state *os.ProcessState
}

// Production admission predicts writes from a pilot. Also watch actual
// available blocks during every run, including unbounded tests. Monitor
// supervisor logs separately so a full queue volume only warns a job
// whose data is on a different mount.
func (m *offloadManager) checkDisk(id, work, artifacts string, warned *bool) error {
	for i, path := range []string{work, artifacts, m.root} {
		if i == 1 && work == artifacts {
			continue
		}
		host, err := m.probe.snapshot(path)
		if err != nil || host.DiskTotal <= 0 {
			continue
		}
		reserve := min(m.admission.DiskSafetyBytes, host.DiskTotal/20)
		if host.DiskFree < 2*reserve && !*warned {
			m.logger.Warn("compute disk space low", "job", id, "path", path, "available_bytes", host.DiskFree, "reserve_bytes", reserve)
			*warned = true
		}
		if host.DiskFree < reserve && (path == work || path == artifacts) {
			return fmt.Errorf("disk space at %s is %s, below the %s reserve", path, formatIEC(host.DiskFree), formatIEC(reserve))
		}
	}
	return nil
}

func (m *offloadManager) execute(ctx context.Context, cancel context.CancelFunc, id string, pinnedCPU int) {
	defer cancel()
	if err := m.stagePlaced(ctx, id); err != nil {
		if m.ctx.Err() != nil {
			m.requeueStopped(id)
			return
		}
		m.mu.Lock()
		cancelled := m.jobs[id] != nil && m.jobs[id].CancelRequested
		m.mu.Unlock()
		if cancelled {
			m.finish(id, "cancelled", -1, "cancelled", context.Canceled)
			return
		}
		m.finish(id, "failed", -1, "staging_error", err)
		return
	}
	m.mu.Lock()
	job := m.jobs[id]
	if job == nil {
		m.mu.Unlock()
		return
	}
	command := append([]string(nil), job.Command...)
	workdir, artifactRoot := job.WorkDir, job.ArtifactRoot
	env := cloneStringMap(job.Environment)
	stdoutPath, stderrPath, progressPath := job.StdoutPath, job.StderrPath, job.ProgressPath
	cores := 1
	if job.Prediction != nil {
		cores = job.Prediction.Cores
	}
	jobClass := job.Class
	gang := job.Gang.public()
	wallLimit := time.Duration(job.WallLimitSecs) * time.Second
	startedAt := *job.StartedAt
	m.mu.Unlock()

	warned := false
	if err := m.checkDisk(id, workdir, artifactRoot, &warned); err != nil {
		m.finish(id, "failed", -1, "disk_limit", err)
		return
	}
	stdout, err := os.OpenFile(stdoutPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		m.finish(id, "failed", -1, "launch_error", err)
		return
	}
	defer stdout.Close()
	stderr, err := os.OpenFile(stderrPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		m.finish(id, "failed", -1, "launch_error", err)
		return
	}
	defer stderr.Close()
	if progressPath != "" {
		// A fresh attempt starts a fresh progress series.
		_ = os.Remove(progressPath)
	}
	cmd := processtree.ComputeCommand(command)
	cmd.Dir = workdir
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.Env = os.Environ()
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		cmd.Env = append(cmd.Env, k+"="+env[k])
	}
	cmd.Env = append(cmd.Env,
		"MULTICA_COMPUTE_JOB_ID="+id,
		// A placed job runs in scratch; this is where its outputs belong.
		"MULTICA_COMPUTE_ARTIFACT_ROOT="+artifactRoot,
		"MULTICA_COMPUTE_CLASS="+jobClass,
		fmt.Sprintf("MULTICA_COMPUTE_CORES=%d", cores),
	)
	if progressPath != "" {
		cmd.Env = append(cmd.Env, "MULTICA_COMPUTE_PROGRESS="+progressPath)
	}
	if gang != nil {
		gangEnv, err := m.gangEnv(id, gang)
		if err != nil {
			m.finish(id, "failed", -1, "launch_error", err)
			return
		}
		cmd.Env = append(cmd.Env, gangEnv...)
	}

	done := make(chan offloadRunResult, 1)
	started := make(chan int, 1)
	go func() {
		// Linux parent-death signals track the launching thread. Keep it
		// alive until the supervisor exits, including for unpinned runs.
		if runtime.GOOS == "linux" && pinnedCPU < 0 {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
		}
		if pinnedCPU >= 0 {
			// The child inherits this thread's CPU mask at fork. The thread
			// stays locked until this goroutine exits, which discards it, so
			// the mask never leaks to other goroutines.
			runtime.LockOSThread()
			if err := pinCurrentThread(pinnedCPU); err != nil {
				done <- offloadRunResult{err: fmt.Errorf("pin test run to cpu %d: %w", pinnedCPU, err)}
				return
			}
		}
		err := processtree.RunStarted(ctx, cmd, 5*time.Second, func(pid int) { started <- pid })
		done <- offloadRunResult{err: err, state: cmd.ProcessState}
	}()

	tick := m.sampleTick
	if tick <= 0 || tick > time.Second {
		tick = time.Second
	}
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	var diskErr error
	lastSample := time.Time{}
	rootPID := 0
	for {
		select {
		case pid := <-started:
			rootPID = pid
			m.mu.Lock()
			m.rootPID[id] = pid
			m.mu.Unlock()
			m.sample(id, rootPID, pinnedCPU, startedAt)
			lastSample = time.Now()
		case res := <-done:
			m.mu.Lock()
			delete(m.rootPID, id)
			m.mu.Unlock()
			m.finalSample(id, startedAt, res.state)
			code := 0
			class, status := "success", "succeeded"
			if res.err != nil {
				code, class, status = exitCode(res.err), "command_error", "failed"
				if res.state == nil && rootPID == 0 {
					class = "launch_error"
				}
			}
			m.mu.Lock()
			current := m.jobs[id]
			cancelled := current != nil && current.CancelRequested
			wallLimited := current != nil && current.WallLimited
			if m.ctx.Err() != nil && !cancelled {
				if current != nil {
					delete(m.cancel, id)
					current.Status, current.Progress = "queued", "daemon stopped; awaiting recovery"
					_ = m.persist(current)
				}
				m.mu.Unlock()
				return
			}
			m.mu.Unlock()
			switch {
			case cancelled:
				class, status = "cancelled", "cancelled"
			case diskErr != nil:
				class, status, res.err = "disk_limit", "failed", diskErr
			case wallLimited:
				class, status = "wall_limit", "failed"
				res.err = fmt.Errorf("test run exceeded its wall-time cap of %s", wallLimit)
			}
			m.finish(id, status, code, class, res.err)
			return
		case <-ticker.C:
			m.heartbeat(id)
			if ctx.Err() == nil {
				if diskErr = m.checkDisk(id, workdir, artifactRoot, &warned); diskErr != nil {
					cancel()
				}
			}
			if rootPID > 0 && time.Since(lastSample) >= m.sampleTick {
				m.sample(id, rootPID, pinnedCPU, startedAt)
				lastSample = time.Now()
			}
			if jobClass == offloadClassTest && wallLimit > 0 && m.now().Sub(startedAt) > wallLimit {
				m.mu.Lock()
				if current := m.jobs[id]; current != nil && !current.WallLimited {
					current.WallLimited, current.Progress = true, "wall-time cap reached; stopping"
					_ = m.persist(current)
				}
				m.mu.Unlock()
				cancel()
			}
		}
	}
}

func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

func (m *offloadManager) heartbeat(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if job := m.jobs[id]; job != nil && job.Status == "running" {
		now := m.now()
		job.HeartbeatAt = &now
	}
}

// sample measures the process tree, re-pins escaped test processes, reads new
// progress lines, and evaluates the speed trend.
func (m *offloadManager) sample(id string, rootPID, pinnedCPU int, startedAt time.Time) {
	// A /proc scan can take longer than the first few CPU ticks. Timestamp
	// the observed counters after collection, including helper startup.
	s, pids := sampleJobTree(rootPID)
	now := m.now()
	s.At = now
	fixed := 0
	if pinnedCPU >= 0 {
		fixed = enforceAffinity(pids, pinnedCPU)
	}
	m.mu.Lock()
	job := m.jobs[id]
	if job == nil || job.Status != "running" {
		m.mu.Unlock()
		return
	}
	s.OutputBytes = outputBytes(job)
	progressPath := job.ProgressPath
	var offset int64
	if job.ProgressReport != nil {
		offset = job.ProgressReport.ReadOffset
	}
	m.mu.Unlock()

	data := readProgressTail(progressPath, offset)

	m.mu.Lock()
	defer m.mu.Unlock()
	job = m.jobs[id]
	if job == nil || job.Status != "running" {
		return
	}
	if len(data) > 0 || job.ProgressReport != nil {
		if job.ProgressReport == nil {
			job.ProgressReport = &offloadProgress{Trend: progressTrendUnknown}
		}
		p := job.ProgressReport
		p.ReadOffset += int64(ingestProgress(p, data, now))
		evaluateProgress(p, now, m.progress)
		if len(p.Points) > 0 {
			done, rate := p.Done, p.RateShort
			s.Done, s.Rate = &done, &rate
		}
	}
	if job.Profile == nil {
		job.Profile = &offloadProfile{}
	}
	job.Profile.AffinityFixes += fixed
	job.Profile.addSample(s, startedAt)
	job.HeartbeatAt = &now
	_ = m.persist(job)
}

// finalSample folds the root process's rusage into the profile: the tree has
// exited, so /proc no longer has it, but wait4 reports the CPU time and peak
// RSS of the child and every descendant it reaped.
func (m *offloadManager) finalSample(id string, startedAt time.Time, state *os.ProcessState) {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	job := m.jobs[id]
	if job == nil {
		return
	}
	if job.Profile == nil {
		job.Profile = &offloadProfile{}
	}
	p := job.Profile
	// Fold the lifetime totals in directly; the time series keeps only live
	// levels.
	p.OutputBytes = max(p.OutputBytes, outputBytes(job))
	if state != nil {
		p.CPUSeconds = math.Max(p.CPUSeconds, (state.UserTime() + state.SystemTime()).Seconds())
		if rss, read, write, ok := processRusage(state); ok {
			p.PeakRSSBytes = max(p.PeakRSSBytes, rss)
			p.ReadBytes = max(p.ReadBytes, read)
			p.WriteBytes = max(p.WriteBytes, write)
		}
	}
	p.WallSeconds = math.Max(0, now.Sub(startedAt).Seconds())
	if p.WallSeconds > 0 {
		p.AvgCPUUtil = p.CPUSeconds / p.WallSeconds
	}
	// One last read of progress written just before exit.
	if job.ProgressReport != nil || job.ProgressPath != "" {
		var offset int64
		if job.ProgressReport != nil {
			offset = job.ProgressReport.ReadOffset
		}
		if data := readProgressTail(job.ProgressPath, offset); len(data) > 0 {
			if job.ProgressReport == nil {
				job.ProgressReport = &offloadProgress{Trend: progressTrendUnknown}
			}
			job.ProgressReport.ReadOffset += int64(ingestProgress(job.ProgressReport, data, now))
			evaluateProgress(job.ProgressReport, now, m.progress)
		}
	}
}

func readProgressTail(path string, offset int64) []byte {
	if path == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil
	}
	data, _ := io.ReadAll(io.LimitReader(f, 1<<20))
	return data
}

// outputBytes is the size of the requested outputs and logs. Directories are
// walked with a bound so a huge output tree cannot stall sampling.
func outputBytes(job *offloadJob) int64 {
	var total int64
	paths := append([]string{job.StdoutPath, job.StderrPath}, job.RequestedOutputs...)
	budget := 20000
	for _, path := range paths {
		if !filepath.IsAbs(path) {
			path = filepath.Join(job.ArtifactRoot, path)
		}
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		if !info.IsDir() {
			total += info.Size()
			continue
		}
		_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			budget--
			if budget <= 0 {
				return filepath.SkipAll
			}
			if !d.IsDir() {
				if fi, err := d.Info(); err == nil {
					total += fi.Size()
				}
			}
			return nil
		})
	}
	return total
}

func (m *offloadManager) finish(id, status string, code int, class string, runErr error) {
	// A placed job copies its artifacts back to the shared root before it
	// is reported terminal, so the callback points at files that exist.
	m.copyBackPlaced(id)
	m.mu.Lock()
	job := m.jobs[id]
	if job == nil || terminalOffloadStatus(job.Status) {
		m.mu.Unlock()
		return
	}
	if job.Status == "queued" && job.CancelRequested {
		status, code, class, runErr = "cancelled", -1, "cancelled", context.Canceled
	}
	delete(m.cancel, id)
	now := m.now()
	msg := ""
	if runErr != nil {
		msg = runErr.Error()
	}
	job.Status, job.Progress, job.CompletedAt, job.HeartbeatAt, job.Exit = status, "terminal", &now, &now, &offloadExit{Class: class, Code: code, Message: msg}
	job.Artifacts = collectOffloadArtifacts(job)
	if job.Profile != nil && (job.Class == offloadClassProduction || job.Class == offloadClassWorker) {
		actual := compareActual(*job.Profile, job.Prediction)
		job.Actual = &actual
	}
	scratch := job.publishPlacedPaths()
	// Remove placement scratch before persisting terminal state. Consumers may
	// observe completion immediately and must never see a terminal job whose
	// scratch tree is still present.
	if scratch != "" {
		if err := os.RemoveAll(scratch); err != nil {
			m.logger.Warn("offload: remove scratch", "job", id, "error", err)
		}
	}
	_ = m.persist(job)
	m.mu.Unlock()
	// Queue progress is independent of callback latency or availability.
	go m.schedule()
	m.deliver(id)
}

func collectOffloadArtifacts(job *offloadJob) []offloadArtifact {
	paths := append([]string{job.StdoutPath, job.StderrPath}, job.RequestedOutputs...)
	out := make([]offloadArtifact, 0, len(paths))
	seen := map[string]bool{}
	for _, path := range paths {
		if !filepath.IsAbs(path) {
			path = filepath.Join(job.ArtifactRoot, path)
		}
		path = filepath.Clean(path)
		if seen[path] {
			continue
		}
		seen[path] = true
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		hash := sha256.New()
		n, err := io.Copy(hash, file)
		file.Close()
		if err == nil {
			out = append(out, offloadArtifact{Path: path, SHA256: hex.EncodeToString(hash.Sum(nil)), Bytes: n})
		}
	}
	return out
}

func (m *offloadManager) deliver(id string) {
	m.mu.Lock()
	job := m.jobs[id]
	if m.restartPaused || job == nil || !terminalOffloadStatus(job.Status) || job.Callback.DeliveredAt != nil || m.delivering[id] {
		m.mu.Unlock()
		return
	}
	if job.Class == offloadClassWorker && !gangWorkerCallbackWanted(job) {
		// The master's callback reports the gang; a worker group only
		// speaks up when it could not start.
		now := m.now()
		job.Callback.DeliveredAt, job.Callback.LastError = &now, ""
		_ = m.persist(job)
		m.mu.Unlock()
		return
	}
	m.delivering[id] = true
	job.Callback.Attempts++
	delivery := offloadDelivery{WorkspaceID: job.OwnerWorkspaceID, IssueID: job.OwnerIssueID, TaskID: job.OwnerTaskID, AgentID: job.OwnerAgentID, Content: offloadCallbackBody(job), WakeAgent: job.CallbackPolicy.WakeAgent && job.OwnerAgentID != ""}
	_, delivery.Grant = job.placementGrant()
	delivery.JobID, delivery.TerminalState = job.ID, job.Status
	_ = m.persist(job)
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	err := m.callback(ctx, delivery)
	cancel()
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.delivering, id)
	job = m.jobs[id]
	if job == nil {
		return
	}
	if err != nil {
		job.Callback.LastError = err.Error()
	} else {
		now := m.now()
		job.Callback.DeliveredAt, job.Callback.LastError = &now, ""
	}
	_ = m.persist(job)
}

func offloadCallbackBody(job *offloadJob) string {
	exitClass, exitCode := "", 0
	if job.Exit != nil {
		exitClass, exitCode = job.Exit.Class, job.Exit.Code
	}
	class := job.Class
	if class == "" {
		class = "unclassified"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Durable computation `%s` (`%s`, %s run) %s. Exit: `%s` (%d). Attempts: %d. Artifacts: %d. Manifest: `%s`. Logs: `%s`, `%s`.", job.Workload, job.ID, class, job.Status, exitClass, exitCode, job.Attempts, len(job.Artifacts), job.ManifestPath, job.StdoutPath, job.StderrPath)
	if exitClass == "disk_limit" {
		fmt.Fprintf(&b, " Stopped because %s. Preserve partial traces and check the mount before retrying.", job.Exit.Message)
	}
	if p := job.Profile; p != nil && (p.WallSeconds > 0 || p.PeakRSSBytes > 0) {
		fmt.Fprintf(&b, " Measured: wall %.1f s, CPU %.1f s, peak RSS %s, disk write %s.", p.WallSeconds, p.CPUSeconds, formatIEC(p.PeakRSSBytes), formatIEC(max(p.WriteBytes, p.OutputBytes)))
		if p.PinnedCPU != nil {
			fmt.Fprintf(&b, " Pinned to CPU %d.", *p.PinnedCPU)
		}
	}
	if a, pred := job.Actual, job.Prediction; a != nil && pred != nil {
		fmt.Fprintf(&b, " Predicted vs actual: peak RSS %s vs %s (×%.2f), wall %.0f s vs %.0f s (×%.2f).", formatIEC(pred.PeakRSSBytes), formatIEC(a.PeakRSSBytes), a.RSSRatio, pred.WallSeconds, a.WallSeconds, a.WallRatio)
	}
	b.WriteString(gangCallbackLine(job))
	if job.Class == offloadClassTest && job.Status == "succeeded" {
		fmt.Fprintf(&b, " Production runs can now be admitted with `--from-test %s`.", job.ID)
	}
	body := b.String()
	limit := job.CallbackPolicy.MaxBytes
	if limit <= 0 || limit > offloadCallbackLimit {
		limit = offloadCallbackLimit
	}
	if len(body) > limit {
		body = body[:limit-3] + "..."
	}
	return body
}

func (m *offloadManager) persist(job *offloadJob) error {
	raw, err := json.MarshalIndent(job, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Join(m.root, job.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := filepath.Join(dir, "job.json.tmp")
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, "job.json")); err != nil {
		return err
	}
	if job.ManifestPath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(job.ManifestPath), 0o700); err != nil {
		return err
	}
	publicTmp := job.ManifestPath + ".tmp"
	if err := os.WriteFile(publicTmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(publicTmp, job.ManifestPath)
}

func (m *offloadManager) read(id string) (*offloadJob, error) {
	raw, err := os.ReadFile(filepath.Join(m.root, id, "job.json"))
	if err != nil {
		return nil, err
	}
	var job offloadJob
	if err := json.Unmarshal(raw, &job); err != nil {
		return nil, err
	}
	if job.Version != offloadStateVersion || job.ID != id {
		return nil, errors.New("unsupported or mismatched offload manifest")
	}
	return &job, nil
}

func (d *Daemon) offloadHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		active, auth := d.activeRepoCheckoutTask(r)
		if auth != repoCheckoutAuthOK {
			http.Error(w, "active task credential required", http.StatusUnauthorized)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/offload/")
		parts := strings.Split(strings.Trim(path, "/"), "/")
		write := func(status int, value any) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(value)
		}
		if len(parts) == 1 && parts[0] == "submit" && r.Method == http.MethodPost {
			var in offloadSubmission
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			job, err := d.offloads.submit(offloadOwner{IssueID: active.IssueID, AgentID: active.AgentID, AgentName: active.AgentName, TaskID: active.TaskID, WorkspaceID: active.WorkspaceID, WorkDir: active.WorkDir}, in)
			if err != nil {
				var rejected *offloadRejectedError
				if errors.As(err, &rejected) {
					write(http.StatusUnprocessableEntity, map[string]any{"error": rejected.Error(), "prediction": rejected.Prediction, "admission": rejected.Admission})
					return
				}
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			write(http.StatusAccepted, job)
			return
		}
		if len(parts) >= 1 && parts[0] != "" {
			job, ok := d.offloads.get(parts[0])
			if !ok || active.IssueID == "" || job.OwnerIssueID != active.IssueID ||
				(job.OwnerWorkspaceID != "" && job.OwnerWorkspaceID != active.WorkspaceID) {
				http.NotFound(w, r)
				return
			}
			// The local active-task credential proves conversation identity.
			// Check the live assignment with that credential before revealing
			// the full manifest or acting on the supervisor's cancellation handle.
			var issue struct {
				ID           string `json:"id"`
				AssigneeID   string `json:"assignee_id"`
				AssigneeType string `json:"assignee_type"`
			}
			token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if d.client == nil || d.client.getJSONWithToken(r.Context(), "/api/issues/"+url.PathEscape(active.IssueID), token, &issue) != nil ||
				issue.ID != active.IssueID || issue.AssigneeType != "agent" || issue.AssigneeID != active.AgentID {
				http.Error(w, "current issue assignee required", http.StatusForbidden)
				return
			}
			if len(parts) == 1 && r.Method == http.MethodGet {
				write(http.StatusOK, job)
				return
			}
			if len(parts) == 2 && parts[1] == "cancel" && r.Method == http.MethodPost {
				job, err := d.offloads.requestCancel(parts[0])
				if err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				write(http.StatusOK, job)
				return
			}
		}
		http.Error(w, "not found", http.StatusNotFound)
	}
}

func (m *offloadManager) requestCancel(id string) (*offloadJob, error) {
	m.mu.Lock()
	job, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return nil, os.ErrNotExist
	}
	if terminalOffloadStatus(job.Status) {
		copy := copyJob(job)
		m.mu.Unlock()
		return copy, nil
	}
	job.CancelRequested, job.Progress = true, "cancellation requested"
	cancel := m.cancel[id]
	queued := job.Status == "queued"
	err := m.persist(job)
	copy := copyJob(job)
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	} else if queued {
		// A waiting production run has no process to stop.
		m.finish(id, "cancelled", -1, "cancelled", context.Canceled)
		copy, _ = m.get(id)
	}
	return copy, err
}

// PostIssueComment posts as the daemon's own credential. It remains only for
// jobs persisted before compute callbacks carried their submitting task.
func (c *Client) PostIssueComment(ctx context.Context, workspaceID, issueID, content string) error {
	path := "/api/issues/" + url.PathEscape(issueID) + "/comments?workspace_id=" + url.QueryEscape(workspaceID)
	return c.postJSON(ctx, path, map[string]any{"content": content}, nil)
}

// PostComputeCallback posts a compute callback or notice authored by the
// workspace's compute-supervisor agent, with the submitting task as lineage.
func (c *Client) PostComputeCallback(ctx context.Context, taskID, daemonID, content string, wakeAgent bool, jobID, grant, terminalState string) error {
	path := "/api/daemon/tasks/" + url.PathEscape(taskID) + "/compute-callback"
	body := map[string]any{"daemon_id": daemonID, "content": content, "wake_agent": wakeAgent}
	if jobID != "" {
		body["job_id"] = jobID
	}
	if grant != "" {
		body["placement_grant"] = grant
	}
	if terminalState != "" {
		body["terminal_state"] = terminalState
	}
	return c.postJSON(ctx, path, body, nil)
}

// postComputeDelivery routes one supervisor comment. Jobs that know their
// submitting task go through the compute-supervisor endpoint; jobs persisted
// before that field existed fall back to the daemon credential and an id
// mention, which is the only identity they can still prove.
func (d *Daemon) postComputeDelivery(ctx context.Context, del offloadDelivery) error {
	if del.TaskID != "" {
		return d.client.PostComputeCallback(ctx, del.TaskID, d.cfg.DaemonID, del.Content, del.WakeAgent, del.JobID, del.Grant, del.TerminalState)
	}
	content := del.Content
	if del.WakeAgent && del.AgentID != "" {
		content = fmt.Sprintf("[@%s](mention://agent/%s) %s", del.AgentID, del.AgentID, content)
	}
	return d.client.PostIssueComment(ctx, del.WorkspaceID, del.IssueID, content)
}

func offloadRoot(workspacesRoot string) string {
	return filepath.Join(workspacesRoot, ".offload", "v1")
}
