package handler

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Remote job placement (DEMO1-1185).
//
// An agent submits a job for another host with `multica compute submit
// --host <name>|auto`. The CLI posts it here with its task token; the server
// picks the target daemon from the latest compute snapshots, queues the
// placement in memory and hands it to that daemon in its next report
// response, the same channel UI cancellations use. The target daemon stages
// the workdir into local scratch, runs the job there and copies the artifact
// root back.
//
// The workdir and artifact root must lie under the target's shared root
// (/mnt/storage), the NFS namespace both hosts see at the same path. A
// placement stays queued until the target reports a job with its id, and is
// re-sent with every report until then, so a lost response is harmless: the
// daemon ignores an id it already has. Like the rest of the compute state it
// is lost on a server restart; the CLI waits for the pickup and says so when
// it does not happen.
//
// The target daemon does not own the submitting task's runtime, so it cannot
// post the callback on that ground. The placement carries a grant, an HMAC
// over (job, task, daemon, workspace) keyed by the server secret, which the
// callback endpoint accepts instead. It needs no server-side state, so it
// survives restarts.

const (
	// A placement nobody picked up within this long is dropped.
	computePlacementExpireAfter = 30 * time.Minute
	computePlacementMaxBytes    = 1 << 20
	computePlacementGrantDomain = "multica-compute-placement-v1"
	computeHostAuto             = "auto"
)

// ComputePlacement is a job the server routes to a daemon. Job is the
// submission body the CLI built, passed through unchanged.
type ComputePlacement struct {
	JobID          string          `json:"job_id"`
	WorkspaceID    string          `json:"workspace_id"`
	OwnerIssueID   string          `json:"owner_issue_id"`
	OwnerAgentID   string          `json:"owner_agent_id"`
	OwnerAgentName string          `json:"owner_agent_name,omitempty"`
	OwnerTaskID    string          `json:"owner_task_id"`
	Grant          string          `json:"grant"`
	Job            json.RawMessage `json:"job"`
	// Selection records why this host was chosen, for the manifest.
	Selection computePlacementSelection `json:"selection"`
	CreatedAt string                    `json:"created_at"`
}

type computePlacementSelection struct {
	Requested string            `json:"requested"`
	Require   map[string]string `json:"require,omitempty"`
	SameEnv   bool              `json:"same_env,omitempty"`
	Reason    string            `json:"reason"`
}

type pendingPlacement struct {
	placement ComputePlacement
	daemonID  string
	hostname  string
	workload  string
	class     string
	createdAt time.Time
	// cores is what the part reserves once picked up; gang is set on the
	// parts of a gang (DEMO1-1186).
	cores int
	gang  *computeJobGang
}

// computePlacementJob is the part of the submission the server checks.
type computePlacementJob struct {
	Workload     string   `json:"workload"`
	Command      []string `json:"command"`
	WorkDir      string   `json:"workdir"`
	ArtifactRoot string   `json:"artifact_root"`
	Class        string   `json:"class"`
	FromTest     string   `json:"from_test"`
	Scale        *struct {
		Cores    int `json:"cores"`
		Replicas int `json:"replicas"`
	} `json:"scale"`
}

// cores is what the job reserves: one for a test run, the scale's cores (or
// replicas) for a production run.
func (j computePlacementJob) cores() int {
	if j.Class == "production" && j.Scale != nil {
		if j.Scale.Cores > 0 {
			return j.Scale.Cores
		}
		if j.Scale.Replicas > 0 {
			return j.Scale.Replicas
		}
	}
	return 1
}

type computeSubmitRequest struct {
	Host    string            `json:"host"`
	Require map[string]string `json:"require"`
	SameEnv bool              `json:"same_env"`
	Job     json.RawMessage   `json:"job"`
	// Workers makes the job a gang master with one worker group per entry
	// (DEMO1-1186); Julia and WorkerExeFlags shape the worker command.
	Workers        []computeGangWorkersRequest `json:"workers,omitempty"`
	Julia          string                      `json:"julia,omitempty"`
	WorkerExeFlags []string                    `json:"worker_exeflags,omitempty"`
}

// computeGangSubmitResponse is the reply to a gang submission: the master
// job, its worker groups, and the gang.
type computeGangSubmitResponse struct {
	Job     ComputeJob                `json:"job"`
	Workers []ComputeJob              `json:"workers"`
	Host    computePlacementCandidate `json:"host"`
	Gang    computeJobGang            `json:"gang"`
}

type computeSubmitResponse struct {
	Job  ComputeJob                `json:"job"`
	Host computePlacementCandidate `json:"host"`
}

// computeFingerprint is the part of a daemon's environment fingerprint that
// placement filters on.
type computeFingerprint struct {
	OS       string            `json:"os"`
	Arch     string            `json:"arch"`
	CPUModel string            `json:"cpu_model"`
	ISALevel string            `json:"isa_level"`
	Glibc    string            `json:"glibc"`
	Tools    map[string]string `json:"tools"`
}

type computeHostLoad struct {
	CPUs         int                 `json:"cpus"`
	Load1        float64             `json:"load1"`
	MemAvailable int64               `json:"mem_available_bytes"`
	JobsCores    int                 `json:"jobs_cores"`
	Fingerprint  *computeFingerprint `json:"fingerprint"`
}

// computePlacementCandidate is one daemon that could take the job.
type computePlacementCandidate struct {
	DaemonID     string  `json:"daemon_id"`
	MachineID    string  `json:"machine_id,omitempty"`
	Hostname     string  `json:"hostname"`
	SharedRoot   string  `json:"shared_root,omitempty"`
	FreeCores    float64 `json:"free_cores"`
	MemAvailable int64   `json:"mem_available_bytes"`

	online      bool
	accepts     bool
	fingerprint *computeFingerprint
	jobIDs      map[string]bool
}

// computePlacementQuery is what the submitter asked for.
type computePlacementQuery struct {
	Host             string
	Require          map[string]string
	SameEnv          *computeFingerprint // origin fingerprint when same-env is set
	FromTest         string
	WaitForPilotHost bool // ordinary production can wait for its measured host to reconnect
	WorkDir          string
	ArtifactRoot     string
}

// computePlacementError explains why no host fits; Rejected lists each
// candidate with the reason it was passed over.
type computePlacementError struct {
	Message  string
	Rejected map[string]string
}

func (e *computePlacementError) Error() string {
	if len(e.Rejected) == 0 {
		return e.Message
	}
	names := make([]string, 0, len(e.Rejected))
	for name := range e.Rejected {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, name+": "+e.Rejected[name])
	}
	return e.Message + " (" + strings.Join(parts, "; ") + ")"
}

// underSharedRoot reports whether path is root or lies below it. Both are
// cleaned first, so `..` cannot climb out.
func underSharedRoot(path, root string) bool {
	if root == "" || !filepath.IsAbs(path) || !filepath.IsAbs(root) {
		return false
	}
	path, root = filepath.Clean(path), filepath.Clean(root)
	rel, err := filepath.Rel(root, path)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

// versionMatches reports whether have satisfies want: equal, or want is a
// whole-component prefix of have ("1.11" matches "1.11.3", not "1.1").
func versionMatches(have, want string) bool {
	have, want = strings.TrimSpace(have), strings.TrimSpace(want)
	if want == "" || want == "*" {
		return have != ""
	}
	if have == want {
		return true
	}
	return strings.HasPrefix(have, want) && len(have) > len(want) && strings.ContainsRune(".-+", rune(have[len(want)]))
}

// isaLevel turns "x86-64-v3" into 3; -1 when unknown.
func isaLevel(s string) int {
	i := strings.LastIndex(s, "-v")
	if i < 0 {
		return -1
	}
	n, err := strconv.Atoi(s[i+2:])
	if err != nil {
		return -1
	}
	return n
}

// fingerprintMismatch returns why fp fails the requirements, or "".
//
// Keys are tool names (julia, python3, pypy3, node) matched by version
// prefix, plus: isa (minimum x86-64 level), glibc (version prefix), arch and
// os (exact).
func fingerprintMismatch(fp *computeFingerprint, require map[string]string) string {
	if len(require) == 0 {
		return ""
	}
	if fp == nil {
		return "no environment fingerprint reported"
	}
	keys := make([]string, 0, len(require))
	for k := range require {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		want := require[key]
		switch key {
		case "isa", "isa_level":
			need, have := isaLevel(want), isaLevel(fp.ISALevel)
			if need < 0 {
				return fmt.Sprintf("unknown isa requirement %q", want)
			}
			if have < need {
				return fmt.Sprintf("isa %s below %s", orDash(fp.ISALevel), want)
			}
		case "glibc":
			if !versionMatches(fp.Glibc, want) {
				return fmt.Sprintf("glibc %s, need %s", orDash(fp.Glibc), want)
			}
		case "arch":
			if fp.Arch != want {
				return fmt.Sprintf("arch %s, need %s", orDash(fp.Arch), want)
			}
		case "os":
			if fp.OS != want {
				return fmt.Sprintf("os %s, need %s", orDash(fp.OS), want)
			}
		default:
			if !versionMatches(fp.Tools[key], want) {
				return fmt.Sprintf("%s %s, need %s", key, orDash(fp.Tools[key]), want)
			}
		}
	}
	return ""
}

// sameEnvRequirements turns an origin fingerprint into exact requirements:
// same OS, architecture, ISA level, glibc and every tool version the origin
// has.
func sameEnvRequirements(origin *computeFingerprint) map[string]string {
	req := map[string]string{}
	if origin == nil {
		return req
	}
	if origin.OS != "" {
		req["os"] = origin.OS
	}
	if origin.Arch != "" {
		req["arch"] = origin.Arch
	}
	if origin.Glibc != "" {
		req["glibc"] = origin.Glibc
	}
	for tool, v := range origin.Tools {
		if v != "" {
			req[tool] = v
		}
	}
	return req
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func hostNameMatches(c computePlacementCandidate, name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	host := strings.ToLower(c.Hostname)
	short, _, _ := strings.Cut(host, ".")
	return name == host || name == short || name == strings.ToLower(c.DaemonID) || (c.MachineID != "" && len(name) >= 8 && strings.HasPrefix(strings.ToLower(c.MachineID), name))
}

// selectComputeHost picks the daemon for a placement. A named host must
// match; auto takes the candidate with the most free cores (then free
// memory). Every candidate must be online, accept placements, see the
// workdir and artifact root under its shared root, and meet the fingerprint
// requirements. A production run goes where its test ran, since admission
// needs the test's measured profile.
func selectComputeHost(cands []computePlacementCandidate, q computePlacementQuery) (computePlacementCandidate, string, error) {
	host := strings.TrimSpace(q.Host)
	if host == "" {
		host = computeHostAuto
	}
	require := map[string]string{}
	if q.SameEnv != nil {
		for k, v := range sameEnvRequirements(q.SameEnv) {
			require[k] = v
		}
	}
	for k, v := range q.Require {
		require[k] = v
	}
	rejected := map[string]string{}
	var fit []computePlacementCandidate
	for _, c := range cands {
		label := c.Hostname
		if label == "" {
			label = c.DaemonID
		}
		if host != computeHostAuto && !hostNameMatches(c, host) {
			continue
		}
		switch {
		case !c.online && !q.WaitForPilotHost:
			rejected[label] = "offline"
		case !c.accepts:
			rejected[label] = "daemon does not accept placed jobs (older binary)"
		case c.SharedRoot == "":
			rejected[label] = "no shared root"
		case !underSharedRoot(q.WorkDir, c.SharedRoot):
			rejected[label] = fmt.Sprintf("workdir %s is not under shared root %s", q.WorkDir, c.SharedRoot)
		case !underSharedRoot(q.ArtifactRoot, c.SharedRoot):
			rejected[label] = fmt.Sprintf("artifact root %s is not under shared root %s", q.ArtifactRoot, c.SharedRoot)
		case q.FromTest != "" && !c.jobIDs[q.FromTest]:
			rejected[label] = "test run " + q.FromTest + " ran elsewhere"
		default:
			if why := fingerprintMismatch(c.fingerprint, require); why != "" {
				rejected[label] = why
				continue
			}
			// isa is a minimum in --require; same-env wants the same level.
			if q.SameEnv != nil && q.SameEnv.ISALevel != "" && fingerprintISA(c.fingerprint) != q.SameEnv.ISALevel {
				rejected[label] = fmt.Sprintf("isa %s, need %s", orDash(fingerprintISA(c.fingerprint)), q.SameEnv.ISALevel)
				continue
			}
			fit = append(fit, c)
		}
	}
	if len(fit) == 0 {
		if host != computeHostAuto && len(rejected) == 0 {
			return computePlacementCandidate{}, "", &computePlacementError{Message: fmt.Sprintf("no compute host named %q has reported", host)}
		}
		return computePlacementCandidate{}, "", &computePlacementError{Message: "no compute host fits this job", Rejected: rejected}
	}
	sort.SliceStable(fit, func(i, j int) bool {
		if fit[i].online != fit[j].online {
			return fit[i].online
		}
		if fit[i].FreeCores != fit[j].FreeCores {
			return fit[i].FreeCores > fit[j].FreeCores
		}
		if fit[i].MemAvailable != fit[j].MemAvailable {
			return fit[i].MemAvailable > fit[j].MemAvailable
		}
		return fit[i].DaemonID < fit[j].DaemonID
	})
	chosen := fit[0]
	var reason string
	switch {
	case q.FromTest != "":
		reason = "host of test run " + q.FromTest
		if !chosen.online {
			reason += "; waiting for host to reconnect"
		}
	case host == computeHostAuto:
		reason = fmt.Sprintf("auto: most headroom of %d fitting host(s), %.1f free cores, %s available", len(fit), chosen.FreeCores, formatBytesIEC(chosen.MemAvailable))
	default:
		reason = "requested host " + host
	}
	return chosen, reason, nil
}

func fingerprintISA(fp *computeFingerprint) string {
	if fp == nil {
		return ""
	}
	return fp.ISALevel
}

func formatBytesIEC(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 4; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTP"[exp])
}

// computePlacementGrant signs the (job, task, daemon, workspace) tuple.
func computePlacementGrant(jobID, taskID, daemonID, workspaceID string) string {
	mac := hmac.New(sha256.New, auth.JWTSecret())
	mac.Write([]byte(strings.Join([]string{computePlacementGrantDomain, jobID, taskID, daemonID, workspaceID}, "\n")))
	return hex.EncodeToString(mac.Sum(nil))
}

func verifyComputePlacementGrant(grant, jobID, taskID, daemonID, workspaceID string) bool {
	if grant == "" || jobID == "" || taskID == "" || daemonID == "" || workspaceID == "" {
		return false
	}
	want := computePlacementGrant(jobID, taskID, daemonID, workspaceID)
	return hmac.Equal([]byte(grant), []byte(want))
}

// candidates lists every daemon that reported to the workspace.
func (s *ComputeStore) candidates(workspaceID string) []computePlacementCandidate {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	var out []computePlacementCandidate
	for _, st := range s.hosts[workspaceID] {
		var load computeHostLoad
		_ = json.Unmarshal(st.host, &load)
		busy := load.Load1
		if float64(load.JobsCores) > busy {
			busy = float64(load.JobsCores)
		}
		for _, p := range s.placements[workspaceID] {
			if p.daemonID == st.daemonID {
				busy++
			}
		}
		c := computePlacementCandidate{DaemonID: st.daemonID, MachineID: st.machineID, Hostname: st.hostname, SharedRoot: st.sharedRoot, FreeCores: float64(load.CPUs) - busy, MemAvailable: load.MemAvailable,
			online: now.Sub(st.reportedAt) <= computeHostStaleAfter, accepts: st.acceptsPlacement, fingerprint: load.Fingerprint, jobIDs: map[string]bool{}}
		for _, job := range st.jobs {
			c.jobIDs[job.ID] = true
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DaemonID < out[j].DaemonID })
	return out
}

// originFingerprint is the fingerprint of the host whose daemon runs the
// given runtime daemon id, nil when that daemon has not reported one.
func (s *ComputeStore) originFingerprint(workspaceID, daemonID string) *computeFingerprint {
	s.mu.Lock()
	defer s.mu.Unlock()
	byDaemon := s.hosts[workspaceID]
	st := byDaemon[daemonID]
	if st == nil {
		return nil
	}
	var load computeHostLoad
	if json.Unmarshal(st.host, &load) == nil && load.Fingerprint != nil {
		return load.Fingerprint
	}
	// Another daemon on the same machine may carry it.
	if st.machineID != "" {
		for _, other := range byDaemon {
			if other.machineID == st.machineID && json.Unmarshal(other.host, &load) == nil && load.Fingerprint != nil {
				return load.Fingerprint
			}
		}
	}
	return nil
}

func (s *ComputeStore) enqueuePlacement(p *pendingPlacement) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.placements[p.placement.WorkspaceID] = append(s.placements[p.placement.WorkspaceID], p)
}

// placementsFor returns what the daemon still has to pick up, dropping the
// ones its report shows it already has and the expired ones. Called with
// s.mu held.
func (s *ComputeStore) placementsForLocked(rep computeReport, now time.Time) []ComputePlacement {
	list := s.placements[rep.WorkspaceID]
	if len(list) == 0 {
		return nil
	}
	have := make(map[string]bool, len(rep.Jobs))
	for _, job := range rep.Jobs {
		have[job.ID] = true
	}
	kept := list[:0]
	var out []ComputePlacement
	for _, p := range list {
		switch {
		case p.daemonID == rep.DaemonID && have[p.placement.JobID]:
			// Picked up.
		case now.Sub(p.createdAt) > computePlacementExpireAfter:
			// Nobody took it.
		default:
			kept = append(kept, p)
			if p.daemonID == rep.DaemonID && rep.AcceptsPlacement {
				out = append(out, p.placement)
			}
		}
	}
	if len(kept) == 0 {
		delete(s.placements, rep.WorkspaceID)
	} else {
		s.placements[rep.WorkspaceID] = kept
	}
	return out
}

// pendingJobsLocked renders the placements not yet picked up as queued jobs
// on their target host, so list and GUI show them at once.
func (s *ComputeStore) pendingJobsLocked(workspaceID string, now time.Time) []ComputeJob {
	var out []ComputeJob
	for _, p := range s.placements[workspaceID] {
		if now.Sub(p.createdAt) > computePlacementExpireAfter {
			continue
		}
		var submission struct {
			Callback struct {
				WakeAgent *bool `json:"wake_agent"`
			} `json:"callback"`
		}
		_ = json.Unmarshal(p.placement.Job, &submission)
		out = append(out, ComputeJob{CallbackWakeAgent: submission.Callback.WakeAgent, ID: p.placement.JobID, Workload: p.workload, Class: p.class, Status: "queued", StatusText: "placed on " + p.hostname + "; awaiting pickup", OwnerIssueID: p.placement.OwnerIssueID, OwnerAgentID: p.placement.OwnerAgentID, OwnerAgentName: p.placement.OwnerAgentName, OwnerTaskID: p.placement.OwnerTaskID, CreatedAt: p.placement.CreatedAt, DaemonID: p.daemonID, Hostname: p.hostname, Placement: &computeJobPlacement{Pending: true, Reason: p.placement.Selection.Reason}, Gang: p.gang})
	}
	return out
}

// SubmitCompute places a job on another host (POST /api/compute/jobs). Only
// an agent task may call it: the task token names the issue, agent and task
// that own the job and receive its callback.
func (h *Handler) SubmitCompute(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Actor-Source") != "task_token" {
		writeError(w, http.StatusForbidden, "remote compute placement is only available inside an agent task")
		return
	}
	workspaceID := h.resolveWorkspaceID(r)
	if _, ok := h.workspaceMember(w, r, workspaceID); !ok {
		return
	}
	taskUUID, ok := parseUUIDOrBadRequest(w, r.Header.Get("X-Task-ID"), "task_id")
	if !ok {
		return
	}
	task, err := h.Queries.GetAgentTask(r.Context(), taskUUID)
	if err != nil {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if !task.IssueID.Valid {
		writeError(w, http.StatusBadRequest, "remote compute requires an issue-owned task")
		return
	}
	if ws := h.TaskService.ResolveTaskWorkspaceID(r.Context(), task); ws != workspaceID {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}

	var req computeSubmitRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, computePlacementMaxBytes)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	var job computePlacementJob
	if len(req.Job) == 0 || json.Unmarshal(req.Job, &job) != nil {
		writeError(w, http.StatusBadRequest, "job is required")
		return
	}
	if len(job.Command) == 0 || strings.TrimSpace(job.Command[0]) == "" {
		writeError(w, http.StatusBadRequest, "command is required")
		return
	}
	if !filepath.IsAbs(job.WorkDir) {
		writeError(w, http.StatusBadRequest, "workdir must be an absolute path")
		return
	}
	job.WorkDir = filepath.Clean(job.WorkDir)
	if job.ArtifactRoot == "" {
		job.ArtifactRoot = job.WorkDir
	}
	if !filepath.IsAbs(job.ArtifactRoot) {
		writeError(w, http.StatusBadRequest, "artifact_root must be an absolute path")
		return
	}
	job.ArtifactRoot = filepath.Clean(job.ArtifactRoot)
	switch job.Class {
	case "", "test":
		job.Class = "test"
		if job.FromTest != "" {
			writeError(w, http.StatusBadRequest, "from_test applies to production runs only")
			return
		}
	case "production":
		if job.FromTest == "" {
			writeError(w, http.StatusBadRequest, "a production run requires from_test")
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "unknown class (test|production)")
		return
	}

	store := h.computeStore()
	gang := len(req.Workers) > 0
	query := computePlacementQuery{
		Host: req.Host, Require: req.Require, FromTest: job.FromTest, WorkDir: job.WorkDir,
		ArtifactRoot: job.ArtifactRoot, WaitForPilotHost: job.Class == "production" && !gang,
	}
	if gang && strings.TrimSpace(req.Host) == "" && job.FromTest == "" {
		// A gang master runs on the submitting host unless told otherwise.
		if task.RuntimeID.Valid {
			if rt, err := h.Queries.GetAgentRuntime(r.Context(), task.RuntimeID); err == nil && rt.DaemonID.Valid {
				query.Host = rt.DaemonID.String
			}
		}
	}
	if req.SameEnv {
		var origin *computeFingerprint
		if task.RuntimeID.Valid {
			if rt, err := h.Queries.GetAgentRuntime(r.Context(), task.RuntimeID); err == nil && rt.DaemonID.Valid {
				origin = store.originFingerprint(workspaceID, rt.DaemonID.String)
			}
		}
		if origin == nil {
			writeError(w, http.StatusConflict, "same-env: the submitting host has not reported an environment fingerprint")
			return
		}
		query.SameEnv = origin
	}
	chosen, reason, err := selectComputeHost(store.candidates(workspaceID), query)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	// The daemon receives the cleaned paths.
	var body map[string]any
	if err := json.Unmarshal(req.Job, &body); err != nil {
		writeError(w, http.StatusBadRequest, "job must be a JSON object")
		return
	}
	body["workdir"], body["artifact_root"], body["class"] = job.WorkDir, job.ArtifactRoot, job.Class
	raw, err := json.Marshal(body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid job")
		return
	}

	agentID := uuidToString(task.AgentID)
	agentName := ""
	if agent, err := h.Queries.GetAgent(r.Context(), task.AgentID); err == nil {
		agentName = agent.Name
	}
	if gang {
		owner := computeGangOwner{workspaceID: workspaceID, issueID: uuidToString(task.IssueID), agentID: agentID, agentName: agentName, taskID: uuidToString(task.ID)}
		plan, err := store.planComputeGang(owner, chosen, reason, req, job, body, job.cores())
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		h.trackComputeFront(workspaceID, func() { store.enqueueGang(plan) })
		h.publish(protocol.EventComputeUpdated, workspaceID, "agent", agentID, map[string]any{"job_id": plan.master.placement.JobID, "daemon_id": chosen.DaemonID})
		now := store.now()
		store.mu.Lock()
		pending := store.pendingJobsLocked(workspaceID, now)
		store.mu.Unlock()
		resp := computeGangSubmitResponse{Host: chosen, Gang: plan.gang}
		for _, j := range pending {
			if j.Gang != nil && j.Gang.ID == plan.gang.ID {
				if j.ID == plan.master.placement.JobID {
					resp.Job = j
				} else {
					resp.Workers = append(resp.Workers, j)
				}
			}
		}
		writeJSON(w, http.StatusAccepted, resp)
		return
	}
	jobID := uuid.NewString()
	taskID := uuidToString(task.ID)
	now := store.now()
	workload := strings.TrimSpace(job.Workload)
	if workload == "" {
		workload = filepath.Base(job.Command[0])
	}
	p := &pendingPlacement{
		placement: ComputePlacement{JobID: jobID, WorkspaceID: workspaceID, OwnerIssueID: uuidToString(task.IssueID), OwnerAgentID: agentID, OwnerAgentName: agentName, OwnerTaskID: taskID,
			Grant: computePlacementGrant(jobID, taskID, chosen.DaemonID, workspaceID), Job: raw,
			Selection: computePlacementSelection{Requested: strings.TrimSpace(req.Host), Require: req.Require, SameEnv: req.SameEnv, Reason: reason}, CreatedAt: now.UTC().Format(time.RFC3339Nano)},
		daemonID: chosen.DaemonID, hostname: chosen.Hostname, workload: workload, class: job.Class, cores: job.cores(), createdAt: now,
	}
	h.trackComputeFront(workspaceID, func() { store.enqueuePlacement(p) })
	h.publish(protocol.EventComputeUpdated, workspaceID, "agent", agentID, map[string]any{"job_id": jobID, "daemon_id": chosen.DaemonID})

	store.mu.Lock()
	pending := store.pendingJobsLocked(workspaceID, now)
	store.mu.Unlock()
	var placed ComputeJob
	for _, j := range pending {
		if j.ID == jobID {
			placed = j
		}
	}
	writeJSON(w, http.StatusAccepted, computeSubmitResponse{Job: placed, Host: chosen})
}
