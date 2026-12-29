package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// Fingerprints as demo1 and lab-b report them.
var (
	fpDEMO1 = &computeFingerprint{OS: "linux", Arch: "amd64", CPUModel: "i7-9750H", ISALevel: "x86-64-v3", Glibc: "2.35", Tools: map[string]string{"julia": "1.11.3", "python3": "3.10.12", "node": "22.23.4"}}
	fpMSA2  = &computeFingerprint{OS: "linux", Arch: "amd64", CPUModel: "Ryzen 9 7945HX", ISALevel: "x86-64-v4", Glibc: "2.39", Tools: map[string]string{"julia": "1.11.3", "python3": "3.12.3", "node": "22.23.4"}}
)

func placementCandidates() []computePlacementCandidate {
	return []computePlacementCandidate{
		{DaemonID: "d-demo1", MachineID: "aaaa1111bbbb2222", Hostname: "demo1", SharedRoot: "/mnt/storage", FreeCores: 2, MemAvailable: 30 << 30, online: true, accepts: true, fingerprint: fpDEMO1, jobIDs: map[string]bool{"test-on-demo1": true}},
		{DaemonID: "d-msa2", MachineID: "492fb05c00001111", Hostname: "LAB-B", SharedRoot: "/mnt/storage", FreeCores: 30, MemAvailable: 55 << 30, online: true, accepts: true, fingerprint: fpMSA2, jobIDs: map[string]bool{"test-on-msa2": true}},
	}
}

func TestSelectComputeHostRouting(t *testing.T) {
	cands := placementCandidates()
	q := computePlacementQuery{WorkDir: "/mnt/storage/proj", ArtifactRoot: "/mnt/storage/proj/out"}

	for _, name := range []string{"lab-b", "LAB-B", "d-msa2", "492fb05c"} {
		q.Host = name
		got, reason, err := selectComputeHost(cands, q)
		if err != nil || got.DaemonID != "d-msa2" || !strings.Contains(reason, "requested host") {
			t.Fatalf("host %q → %+v %q %v", name, got, reason, err)
		}
	}
	q.Host = "demo1"
	if got, _, err := selectComputeHost(cands, q); err != nil || got.DaemonID != "d-demo1" {
		t.Fatalf("demo1 → %+v %v", got, err)
	}
	q.Host = "nowhere"
	if _, _, err := selectComputeHost(cands, q); err == nil || !strings.Contains(err.Error(), `no compute host named "nowhere"`) {
		t.Fatalf("unknown host err = %v", err)
	}

	// auto takes the most free cores.
	q.Host = "auto"
	got, reason, err := selectComputeHost(cands, q)
	if err != nil || got.DaemonID != "d-msa2" || !strings.HasPrefix(reason, "auto:") {
		t.Fatalf("auto → %+v %q %v", got, reason, err)
	}
	busy := placementCandidates()
	busy[1].FreeCores = 1
	if got, _, _ := selectComputeHost(busy, q); got.DaemonID != "d-demo1" {
		t.Fatalf("auto with busy lab-b → %s", got.DaemonID)
	}
	// Equal cores: more free memory wins.
	tie := placementCandidates()
	tie[1].FreeCores = 2
	tie[0].MemAvailable = 60 << 30
	if got, _, _ := selectComputeHost(tie, q); got.DaemonID != "d-demo1" {
		t.Fatalf("auto tie → %s", got.DaemonID)
	}

	// A production run goes to the host of its test, even under auto.
	q.FromTest = "test-on-demo1"
	if got, reason, err := selectComputeHost(cands, q); err != nil || got.DaemonID != "d-demo1" || !strings.Contains(reason, "test-on-demo1") {
		t.Fatalf("from-test → %+v %q %v", got, reason, err)
	}
	q.Host = "lab-b"
	if _, _, err := selectComputeHost(cands, q); err == nil || !strings.Contains(err.Error(), "ran elsewhere") {
		t.Fatalf("from-test on the wrong host err = %v", err)
	}
}

func TestSelectComputeHostSkipsUnusableHosts(t *testing.T) {
	q := computePlacementQuery{Host: "auto", WorkDir: "/mnt/storage/p", ArtifactRoot: "/mnt/storage/p"}
	cands := placementCandidates()
	cands[1].online = false
	cands[0].accepts = false
	_, _, err := selectComputeHost(cands, q)
	if err == nil || !strings.Contains(err.Error(), "LAB-B: offline") || !strings.Contains(err.Error(), "demo1: daemon does not accept placed jobs") {
		t.Fatalf("err = %v", err)
	}
	cands = placementCandidates()
	cands[1].SharedRoot = ""
	if got, _, err := selectComputeHost(cands, q); err != nil || got.DaemonID != "d-demo1" {
		t.Fatalf("host without shared root still chosen: %+v %v", got, err)
	}
}

func TestSelectComputeHostWaitsForOfflinePilotHost(t *testing.T) {
	cands := placementCandidates()
	cands[0].online = false
	q := computePlacementQuery{
		Host: "auto", WorkDir: "/mnt/storage/p", ArtifactRoot: "/mnt/storage/p",
		FromTest: "test-on-demo1", WaitForPilotHost: true,
	}
	if got, reason, err := selectComputeHost(cands, q); err != nil || got.DaemonID != "d-demo1" || !strings.Contains(reason, "reconnect") {
		t.Fatalf("offline pilot host = %+v, reason %q, err %v", got, reason, err)
	}
	q.WaitForPilotHost = false
	if _, _, err := selectComputeHost(cands, q); err == nil {
		t.Fatal("placement requiring an online host accepted the offline pilot host")
	}
}

// Workdirs and artifact roots outside the shared root are rejected, `..`
// included.
func TestSelectComputeHostRejectsNonSharedPaths(t *testing.T) {
	cands := placementCandidates()
	for _, tc := range []struct{ workdir, artifacts string }{
		{"/home/example/work/multica/terminal-workspaces/x/worktree", "/home/example/work/multica/terminal-workspaces/x/worktree"},
		{"/mnt/storage/p", "/tmp/out"},
		{"/mnt/storage/../etc", "/mnt/storage/p"},
		{"/mnt/storagex/p", "/mnt/storagex/p"},
		{"relative/p", "relative/p"},
	} {
		_, _, err := selectComputeHost(cands, computePlacementQuery{Host: "lab-b", WorkDir: tc.workdir, ArtifactRoot: tc.artifacts})
		if err == nil || !strings.Contains(err.Error(), "not under shared root /mnt/storage") {
			t.Fatalf("%+v: err = %v", tc, err)
		}
	}
	for _, ok := range []string{"/mnt/storage", "/mnt/storage/a/b/../c"} {
		if !underSharedRoot(ok, "/mnt/storage") {
			t.Fatalf("%s should be under the shared root", ok)
		}
	}
}

func TestSelectComputeHostFingerprintFilter(t *testing.T) {
	cands := placementCandidates()
	base := computePlacementQuery{Host: "auto", WorkDir: "/mnt/storage/p", ArtifactRoot: "/mnt/storage/p"}

	q := base
	q.Require = map[string]string{"julia": "1.11.3"}
	if got, _, err := selectComputeHost(cands, q); err != nil || got.DaemonID != "d-msa2" {
		t.Fatalf("julia=1.11.3 → %+v %v", got, err)
	}
	q.Require = map[string]string{"julia": "1.11"}
	if _, _, err := selectComputeHost(cands, q); err != nil {
		t.Fatalf("julia=1.11 prefix: %v", err)
	}
	q.Require = map[string]string{"julia": "1.1"}
	if _, _, err := selectComputeHost(cands, q); err == nil {
		t.Fatal("julia=1.1 must not match 1.11.3")
	}
	q.Require = map[string]string{"python3": "3.10"}
	if got, _, err := selectComputeHost(cands, q); err != nil || got.DaemonID != "d-demo1" {
		t.Fatalf("python3=3.10 → %+v %v", got, err)
	}
	q.Require = map[string]string{"isa": "x86-64-v4"}
	if got, _, err := selectComputeHost(cands, q); err != nil || got.DaemonID != "d-msa2" {
		t.Fatalf("isa v4 → %+v %v", got, err)
	}
	q.Require = map[string]string{"isa": "x86-64-v3"}
	if _, _, err := selectComputeHost(cands, q); err != nil {
		t.Fatalf("isa v3 is a minimum both meet: %v", err)
	}
	q.Require = map[string]string{"pypy3": "3.9"}
	if _, _, err := selectComputeHost(cands, q); err == nil || !strings.Contains(err.Error(), "pypy3 -, need 3.9") {
		t.Fatalf("missing tool err = %v", err)
	}
	// A named host that fails the requirement is refused, not swapped.
	q = base
	q.Host, q.Require = "lab-b", map[string]string{"julia": "1.10"}
	if _, _, err := selectComputeHost(cands, q); err == nil || !strings.Contains(err.Error(), "LAB-B: julia 1.11.3, need 1.10") {
		t.Fatalf("named host err = %v", err)
	}

	// same-env from demo1: lab-b differs in glibc, python and ISA level.
	q = base
	q.SameEnv = fpDEMO1
	if got, _, err := selectComputeHost(cands, q); err != nil || got.DaemonID != "d-demo1" {
		t.Fatalf("same-env → %+v %v", got, err)
	}
	q.Host = "lab-b"
	if _, _, err := selectComputeHost(cands, q); err == nil || !strings.Contains(err.Error(), "LAB-B") {
		t.Fatalf("same-env on lab-b err = %v", err)
	}
	// A host identical but for a higher ISA level is still not the same env.
	twin := *fpDEMO1
	twin.ISALevel = "x86-64-v4"
	cands[1].fingerprint = &twin
	if _, _, err := selectComputeHost(cands, q); err == nil || !strings.Contains(err.Error(), "isa x86-64-v4, need x86-64-v3") {
		t.Fatalf("same-env isa err = %v", err)
	}
	// No fingerprint at all fails any requirement.
	cands[1].fingerprint = nil
	q = base
	q.Host, q.Require = "lab-b", map[string]string{"julia": "1.11.3"}
	if _, _, err := selectComputeHost(cands, q); err == nil || !strings.Contains(err.Error(), "no environment fingerprint") {
		t.Fatalf("no fingerprint err = %v", err)
	}
}

func TestComputePlacementGrant(t *testing.T) {
	g := computePlacementGrant("job", "task", "daemon", "ws")
	if !verifyComputePlacementGrant(g, "job", "task", "daemon", "ws") {
		t.Fatal("grant does not verify")
	}
	for _, bad := range [][4]string{{"job2", "task", "daemon", "ws"}, {"job", "task2", "daemon", "ws"}, {"job", "task", "daemon2", "ws"}, {"job", "task", "daemon", "ws2"}} {
		if verifyComputePlacementGrant(g, bad[0], bad[1], bad[2], bad[3]) {
			t.Fatalf("grant verified for %v", bad)
		}
	}
	if verifyComputePlacementGrant("", "job", "task", "daemon", "ws") {
		t.Fatal("empty grant verified")
	}
}

func placementHostJSON(cpus int, load float64, fp *computeFingerprint) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{"cpus": cpus, "load1": load, "mem_available_bytes": 50 << 30, "fingerprint": fp})
	return raw
}

// The store hands a placement only to its target daemon, keeps re-sending it
// until that daemon reports the job, shows it as pending meanwhile, and
// withdraws it on cancel.
func TestComputeStorePlacementDelivery(t *testing.T) {
	s := NewComputeStore()
	nuc := computeReport{WorkspaceID: "ws", DaemonID: "d-demo1", Hostname: "demo1", Host: placementHostJSON(12, 10, fpDEMO1), AcceptsPlacement: true, SharedRoot: "/mnt/storage"}
	ms := computeReport{WorkspaceID: "ws", DaemonID: "d-msa2", Hostname: "LAB-B", Host: placementHostJSON(32, 1, fpMSA2), AcceptsPlacement: true, SharedRoot: "/mnt/storage"}
	s.apply(nuc)
	s.apply(ms)
	cands := s.candidates("ws")
	if len(cands) != 2 {
		t.Fatalf("candidates = %+v", cands)
	}
	chosen, _, err := selectComputeHost(cands, computePlacementQuery{Host: "auto", WorkDir: "/mnt/storage/p", ArtifactRoot: "/mnt/storage/p"})
	if err != nil || chosen.DaemonID != "d-msa2" {
		t.Fatalf("auto → %+v %v", chosen, err)
	}
	now := time.Now()
	s.enqueuePlacement(&pendingPlacement{placement: ComputePlacement{JobID: "job-1", WorkspaceID: "ws", OwnerIssueID: "issue", CreatedAt: now.Format(time.RFC3339Nano)}, daemonID: "d-msa2", hostname: "LAB-B", workload: "sim", class: "test", createdAt: now})

	_, jobs := s.snapshot("ws")
	if len(jobs) != 1 || jobs[0].ID != "job-1" || jobs[0].Hostname != "LAB-B" || jobs[0].Status != "queued" || jobs[0].Placement == nil || !jobs[0].Placement.Pending {
		t.Fatalf("pending jobs = %+v", jobs)
	}
	if _, places := s.apply(nuc); len(places) != 0 {
		t.Fatalf("placement went to the wrong daemon: %+v", places)
	}
	if _, places := s.apply(ms); len(places) != 1 || places[0].JobID != "job-1" {
		t.Fatalf("places = %+v", places)
	}
	// Lost response: sent again.
	if _, places := s.apply(ms); len(places) != 1 {
		t.Fatalf("re-send places = %+v", places)
	}
	// An older daemon that does not accept placements never receives it.
	old := ms
	old.AcceptsPlacement = false
	if _, places := s.apply(old); len(places) != 0 {
		t.Fatalf("non-accepting daemon got %+v", places)
	}
	// Picked up: the daemon reports the job and the placement is done.
	picked := ms
	picked.Jobs = []ComputeJob{{ID: "job-1", Status: "running", CreatedAt: "x"}}
	if _, places := s.apply(picked); len(places) != 0 {
		t.Fatalf("places after pickup = %+v", places)
	}
	_, jobs = s.snapshot("ws")
	if len(jobs) != 1 || jobs[0].Placement != nil || jobs[0].Status != "running" {
		t.Fatalf("jobs after pickup = %+v", jobs)
	}

	// Cancel before pickup withdraws the placement.
	s.enqueuePlacement(&pendingPlacement{placement: ComputePlacement{JobID: "job-2", WorkspaceID: "ws"}, daemonID: "d-msa2", hostname: "LAB-B", createdAt: now})
	job, ok := s.requestCancel("ws", "job-2")
	if !ok || job.Status != "cancelled" {
		t.Fatalf("cancel pending = %+v %v", job, ok)
	}
	if _, places := s.apply(picked); len(places) != 0 {
		t.Fatalf("withdrawn placement delivered: %+v", places)
	}
	// Expired placements are dropped.
	s.enqueuePlacement(&pendingPlacement{placement: ComputePlacement{JobID: "job-3", WorkspaceID: "ws"}, daemonID: "d-msa2", hostname: "LAB-B", createdAt: now.Add(-computePlacementExpireAfter - time.Minute)})
	if _, places := s.apply(picked); len(places) != 0 {
		t.Fatalf("expired placement delivered: %+v", places)
	}
}

func submitComputeReq(taskID string, body any) *http.Request {
	req := newRequest(http.MethodPost, "/api/compute/jobs", body)
	req.Header.Set("X-Actor-Source", "task_token")
	req.Header.Set("X-Task-ID", taskID)
	return req
}

// End to end through the handlers: an agent task places a job on lab-b, the
// lab-b daemon receives it in its report response with a grant, and that
// grant lets it post the callback on the submitting task's issue although it
// does not run that task.
func TestSubmitComputePlacesJobAndGrantAuthorisesCallback(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	s := newComputeCallbackScene(t)
	dbfx.Agent(t, ComputeSupervisorAgentName, s.runtimeID)
	h := *testHandler //nolint:govet // test-local copy with its own store
	h.Compute = NewComputeStore()
	// The submitting task runs on daemon-compute-cc (demo1); lab-b is
	// compute-only.
	nuc := computeReport{WorkspaceID: testWorkspaceID, DaemonID: "daemon-compute-cc", Hostname: "demo1", Host: placementHostJSON(12, 9, fpDEMO1), AcceptsPlacement: true, SharedRoot: "/mnt/storage"}
	ms := computeReport{WorkspaceID: testWorkspaceID, DaemonID: "daemon-msa2", ComputeOnly: true, Hostname: "LAB-B", Host: placementHostJSON(32, 0.5, fpMSA2), AcceptsPlacement: true, SharedRoot: "/mnt/storage"}
	testutil.Call(t, h.ReportCompute, reportComputeReq(nuc)).Want(http.StatusOK)
	testutil.Call(t, h.ReportCompute, reportComputeReq(ms)).Want(http.StatusOK)

	job := map[string]any{"workload": "sim", "command": []string{"julia", "run.jl"}, "workdir": "/mnt/storage/proj/", "class": "test", "callback": map[string]any{"wake_agent": true}}

	// Not from an agent task: refused.
	testutil.Call(t, h.SubmitCompute, newRequest(http.MethodPost, "/api/compute/jobs", map[string]any{"host": "lab-b", "job": job})).Want(http.StatusForbidden)
	// Workdir in the task worktree: refused.
	local := map[string]any{"command": []string{"true"}, "workdir": "/home/example/work/multica/terminal-workspaces/x/worktree"}
	testutil.Call(t, h.SubmitCompute, submitComputeReq(s.submitTaskID, map[string]any{"host": "lab-b", "job": local})).Want(http.StatusUnprocessableEntity)
	// same-env from demo1 excludes lab-b.
	testutil.Call(t, h.SubmitCompute, submitComputeReq(s.submitTaskID, map[string]any{"host": "lab-b", "same_env": true, "job": job})).Want(http.StatusUnprocessableEntity)

	var placed computeSubmitResponse
	testutil.Call(t, h.SubmitCompute, submitComputeReq(s.submitTaskID, map[string]any{"host": "auto", "require": map[string]string{"julia": "1.11.3"}, "job": job})).Want(http.StatusAccepted).JSON(&placed)
	if placed.Host.DaemonID != "daemon-msa2" || placed.Job.ID == "" || placed.Job.OwnerIssueID != s.childIssueID || placed.Job.OwnerAgentName != s.workerName || placed.Job.Placement == nil || !placed.Job.Placement.Pending {
		t.Fatalf("placed = %+v job=%+v", placed, placed.Job)
	}

	// Listed on the issue under lab-b before pickup.
	var list computeListResponse
	testutil.Call(t, h.ListCompute, newRequest(http.MethodGet, "/api/compute?issue_id="+s.childIssueID, nil)).Want(http.StatusOK).JSON(&list)
	if len(list.Jobs) != 1 || list.Jobs[0].ID != placed.Job.ID || list.Jobs[0].Hostname != "LAB-B" {
		t.Fatalf("list = %+v", list.Jobs)
	}

	// demo1's report does not carry it; lab-b's does, with a grant.
	var resp computeReportResponse
	testutil.Call(t, h.ReportCompute, reportComputeReq(nuc)).Want(http.StatusOK).JSON(&resp)
	if len(resp.Place) != 0 {
		t.Fatalf("demo1 got %+v", resp.Place)
	}
	testutil.Call(t, h.ReportCompute, reportComputeReq(ms)).Want(http.StatusOK).JSON(&resp)
	if len(resp.Place) != 1 {
		t.Fatalf("lab-b places = %+v", resp.Place)
	}
	p := resp.Place[0]
	var sent map[string]any
	if err := json.Unmarshal(p.Job, &sent); err != nil || sent["workdir"] != "/mnt/storage/proj" || sent["artifact_root"] != "/mnt/storage/proj" {
		t.Fatalf("placed job body = %s", p.Job)
	}
	if p.OwnerTaskID != s.submitTaskID || p.Grant == "" || !strings.HasPrefix(p.Selection.Reason, "auto:") {
		t.Fatalf("placement = %+v", p)
	}
	if _, ok := sent["max_wall_seconds"]; ok {
		t.Fatalf("placement added a wall-time cap: %s", p.Job)
	}

	// An explicit cap must survive the same server relay unmodified.
	job["max_wall_seconds"] = 2
	var capped computeSubmitResponse
	testutil.Call(t, h.SubmitCompute, submitComputeReq(s.submitTaskID, map[string]any{"host": "lab-b", "job": job})).Want(http.StatusAccepted).JSON(&capped)
	var withCap computeReportResponse
	testutil.Call(t, h.ReportCompute, reportComputeReq(ms)).Want(http.StatusOK).JSON(&withCap)
	var cappedBody json.RawMessage
	for _, placement := range withCap.Place {
		if placement.JobID == capped.Job.ID {
			cappedBody = placement.Job
		}
	}
	var sentCap struct {
		Seconds int `json:"max_wall_seconds"`
	}
	if err := json.Unmarshal(cappedBody, &sentCap); err != nil || sentCap.Seconds != 2 {
		t.Fatalf("explicit cap not relayed: body=%s error=%v", cappedBody, err)
	}

	// The lab-b daemon does not own the task's runtime: without the grant
	// it is refused, with a forged one too, with the real one it posts.
	cb := map[string]any{"daemon_id": "daemon-msa2", "content": "Durable computation `sim` succeeded.", "wake_agent": true, "terminal_state": "succeeded"}
	testutil.Call(t, h.PostComputeCallback, computeCallbackReq(s.submitTaskID, cb)).Want(http.StatusForbidden)
	cb["job_id"], cb["placement_grant"] = p.JobID, strings.Repeat("0", 64)
	testutil.Call(t, h.PostComputeCallback, computeCallbackReq(s.submitTaskID, cb)).Want(http.StatusForbidden)
	cb["placement_grant"], cb["daemon_id"] = p.Grant, "daemon-compute-cc"
	testutil.Call(t, h.PostComputeCallback, computeCallbackReq(s.submitTaskID, cb)).Want(http.StatusForbidden)
	cb["daemon_id"] = "daemon-msa2"
	next := dbfx.Agent(t, "remote compute recipient", s.runtimeID)
	dbfx.Cleanup(t, "DELETE FROM event_subscription WHERE issue_id=$1", s.childIssueID)
	dbfx.Cleanup(t, "DELETE FROM compute_event WHERE owner_task_id=$1", s.submitTaskID)
	setIssueAssigneeDirect(t, s.childIssueID, "agent", next)
	eventTestSQL(t, "UPDATE agent_runtime SET last_seen_at=now() WHERE id=$1", s.runtimeID)
	var out computeCallbackResponse
	testutil.Call(t, h.PostComputeCallback, computeCallbackReq(s.submitTaskID, cb)).Want(http.StatusCreated).JSON(&out)
	if out.OwnerAgentName != s.workerName {
		t.Fatalf("callback = %+v", out)
	}
	var sourceTask string
	dbfx.QueryRow(t, `SELECT source_task_id::text FROM comment WHERE id = $1`, out.CommentID).Scan(&sourceTask)
	if sourceTask != s.submitTaskID {
		t.Fatalf("callback source task = %s", sourceTask)
	}
	h.SweepEventSubscriptions(context.Background())
	var recipient string
	dbfx.QueryRow(t, "SELECT t.agent_id::text FROM compute_event e JOIN agent_task_queue t ON t.id=e.wake_task_id WHERE e.job_id=$1 AND e.workspace_id=$2", p.JobID, testWorkspaceID).Scan(&recipient)
	if recipient != next {
		t.Fatalf("remote callback woke %s, want current assignee %s", recipient, next)
	}
}
