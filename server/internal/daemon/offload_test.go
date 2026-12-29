package daemon

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type callbackRecorder struct {
	mu         sync.Mutex
	calls      int
	workspace  string
	issue      string
	body       string
	last       offloadDelivery
	deliveries []offloadDelivery
	err        error
}

func (r *callbackRecorder) post(_ context.Context, d offloadDelivery) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	r.workspace, r.issue, r.body, r.last = d.WorkspaceID, d.IssueID, d.Content, d
	r.deliveries = append(r.deliveries, d)
	return r.err
}

func (r *callbackRecorder) snapshot() []offloadDelivery {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]offloadDelivery(nil), r.deliveries...)
}

func (r *callbackRecorder) count() int { r.mu.Lock(); defer r.mu.Unlock(); return r.calls }

func waitOffload(t *testing.T, manager *offloadManager, id string, predicate func(*offloadJob) bool) *offloadJob {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		job, ok := manager.get(id)
		if ok && predicate(job) {
			return job
		}
		time.Sleep(20 * time.Millisecond)
	}
	job, _ := manager.get(id)
	t.Fatalf("job %s did not reach expected state: %+v", id, job)
	return nil
}

func newTestOffloadManager(t *testing.T, recorder *callbackRecorder) (*offloadManager, context.CancelFunc, string) {
	t.Helper()
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	manager := newOffloadManager(filepath.Join(root, "queue"), offloadTestLogger(), recorder.post)
	if err := manager.start(ctx); err != nil {
		cancel()
		t.Fatal(err)
	}
	return manager, cancel, root
}

func offloadTestLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestOffloadSubmitProgressSuccessAndCallback(t *testing.T) {
	recorder := &callbackRecorder{}
	manager, cancel, root := newTestOffloadManager(t, recorder)
	defer cancel()
	output := filepath.Join(root, "result.txt")
	job, err := manager.submit(offloadOwner{IssueID: "issue-1", AgentID: "agent-1", AgentName: "pi-research", TaskID: "task-1", WorkspaceID: "ws-1", WorkDir: root}, offloadSubmission{
		Workload: "short fixture", Command: []string{"sh", "-c", "sleep 0.1; printf fixture > result.txt"}, WorkDir: root, ArtifactRoot: root,
		CodeRevision: "abc123", Dirty: true, Environment: map[string]string{"FIXTURE": "1"}, Inputs: json.RawMessage(`{"dataset":"tiny"}`), Parameters: json.RawMessage(`{"n":1}`), Seeds: []string{"42"}, Outputs: []string{output}, Callback: offloadCallbackPolicy{WakeAgent: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	// A test run starts as soon as it is accepted.
	if (job.Status != "queued" && job.Status != "running") || job.CancellationHandle != "offload:"+job.ID {
		t.Fatalf("submission = %+v", job)
	}
	waitOffload(t, manager, job.ID, func(j *offloadJob) bool { return j.Status == "running" || terminalOffloadStatus(j.Status) })
	completed := waitOffload(t, manager, job.ID, func(j *offloadJob) bool { return j.Status == "succeeded" && j.Callback.DeliveredAt != nil })
	if completed.HeartbeatAt == nil || completed.Exit == nil || completed.Exit.Class != "success" {
		t.Fatalf("completed = %+v", completed)
	}
	if len(completed.Artifacts) != 3 {
		t.Fatalf("artifacts = %+v, want stdout/stderr/output", completed.Artifacts)
	}
	if recorder.count() != 1 || recorder.workspace != "ws-1" || recorder.issue != "issue-1" || recorder.last.TaskID != "task-1" || recorder.last.AgentID != "agent-1" || !recorder.last.WakeAgent {
		t.Fatalf("callback = calls:%d delivery:%+v", recorder.count(), recorder.last)
	}
	// E4: the server renders the owning agent's mention by name; the daemon
	// body must not carry the old placeholder label.
	if strings.Contains(recorder.body, "Owning agent") || strings.Contains(recorder.body, "mention://") {
		t.Fatalf("callback body carries a mention: %q", recorder.body)
	}
	if completed.Class != offloadClassTest || completed.ProgressReport != nil {
		t.Fatalf("class=%q progress=%+v; a job without a progress file must still finish cleanly", completed.Class, completed.ProgressReport)
	}
	if _, err := os.Stat(filepath.Join(manager.root, job.ID, "job.json")); err != nil {
		t.Fatalf("manifest: %v", err)
	}
	if _, err := os.Stat(completed.ManifestPath); err != nil {
		t.Fatalf("inspectable manifest: %v", err)
	}
}

func TestOffloadFailureClassification(t *testing.T) {
	recorder := &callbackRecorder{}
	manager, cancel, root := newTestOffloadManager(t, recorder)
	defer cancel()
	job, err := manager.submit(offloadOwner{IssueID: "issue-f", AgentID: "agent-f", WorkDir: root}, offloadSubmission{Command: []string{"sh", "-c", "printf failed >&2; exit 7"}, WorkDir: root})
	if err != nil {
		t.Fatal(err)
	}
	failed := waitOffload(t, manager, job.ID, func(j *offloadJob) bool { return j.Status == "failed" && j.Callback.DeliveredAt != nil })
	if failed.Exit == nil || failed.Exit.Class != "command_error" || failed.Exit.Code != 7 {
		t.Fatalf("exit = %+v", failed.Exit)
	}
	if recorder.count() != 1 {
		t.Fatalf("callbacks = %d, want 1", recorder.count())
	}
}

func TestOffloadCancellation(t *testing.T) {
	recorder := &callbackRecorder{}
	manager, cancel, root := newTestOffloadManager(t, recorder)
	defer cancel()
	job, err := manager.submit(offloadOwner{IssueID: "issue-c", AgentID: "agent-c", WorkDir: root}, offloadSubmission{Command: []string{"sh", "-c", "sleep 30"}, WorkDir: root})
	if err != nil {
		t.Fatal(err)
	}
	waitOffload(t, manager, job.ID, func(j *offloadJob) bool { return j.Status == "running" })
	if _, err := manager.requestCancel(job.ID); err != nil {
		t.Fatal(err)
	}
	cancelled := waitOffload(t, manager, job.ID, func(j *offloadJob) bool { return j.Status == "cancelled" && j.Callback.DeliveredAt != nil })
	if cancelled.Exit == nil || cancelled.Exit.Class != "cancelled" {
		t.Fatalf("exit = %+v", cancelled.Exit)
	}
}

func TestOffloadDuplicateDeliveryIsIdempotent(t *testing.T) {
	recorder := &callbackRecorder{}
	manager, cancel, root := newTestOffloadManager(t, recorder)
	defer cancel()
	job, err := manager.submit(offloadOwner{IssueID: "issue-d", AgentID: "agent-d", WorkDir: root}, offloadSubmission{Command: []string{"sh", "-c", "true"}, WorkDir: root})
	if err != nil {
		t.Fatal(err)
	}
	waitOffload(t, manager, job.ID, func(j *offloadJob) bool { return j.Callback.DeliveredAt != nil })
	manager.deliver(job.ID)
	manager.deliver(job.ID)
	if recorder.count() != 1 {
		t.Fatalf("callbacks = %d, want 1", recorder.count())
	}
}

func TestOffloadDaemonRestartRecoversRunningJob(t *testing.T) {
	root := t.TempDir()
	recorder := &callbackRecorder{}
	first := newOffloadManager(filepath.Join(root, "queue"), offloadTestLogger(), recorder.post)
	jobID := "00000000-0000-4000-8000-000000000001"
	job := &offloadJob{Version: offloadStateVersion, ID: jobID, OwnerIssueID: "issue-r", OwnerAgentID: "agent-r", Workload: "recover", Command: []string{"sh", "-c", "printf recovered > recovered.txt"}, WorkDir: root, ArtifactRoot: root, RequestedOutputs: []string{"recovered.txt"}, Status: "running", Progress: "old daemon", CreatedAt: time.Now().UTC(), StdoutPath: filepath.Join(root, "queue", jobID, "stdout.log"), StderrPath: filepath.Join(root, "queue", jobID, "stderr.log"), ManifestPath: filepath.Join(root, ".multica", "offloads", jobID+".json"), CancellationHandle: "offload:" + jobID, CallbackPolicy: offloadCallbackPolicy{WakeAgent: true}}
	if err := first.persist(job); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	restarted := newOffloadManager(filepath.Join(root, "queue"), offloadTestLogger(), recorder.post)
	if err := restarted.start(ctx); err != nil {
		t.Fatal(err)
	}
	recovered := waitOffload(t, restarted, jobID, func(j *offloadJob) bool { return j.Status == "succeeded" && j.Callback.DeliveredAt != nil })
	if recovered.Attempts != 1 || len(recovered.Artifacts) != 3 {
		t.Fatalf("recovered = %+v", recovered)
	}
	if recorder.count() != 1 {
		t.Fatalf("callbacks = %d, want 1", recorder.count())
	}
}

func TestOffloadIssueHTTPFixture(t *testing.T) {
	root := t.TempDir()
	recorder := &callbackRecorder{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := &Daemon{offloads: newOffloadManager(filepath.Join(root, "queue"), offloadTestLogger(), recorder.post)}
	if err := d.offloads.start(ctx); err != nil {
		t.Fatal(err)
	}
	d.registerActiveRepoCheckoutTask("task-token", activeRepoCheckoutTask{IssueID: "issue-http", AgentID: "agent-http", WorkspaceID: "ws-http", WorkDir: root})
	body := strings.NewReader(`{"workload":"http fixture","command":["sh","-c","printf e2e > e2e.txt"],"workdir":"` + root + `","artifact_root":"` + root + `","outputs":["e2e.txt"],"callback":{"wake_agent":true}}`)
	req := httptest.NewRequest(http.MethodPost, "/offload/submit", body)
	req.Header.Set("Authorization", "Bearer task-token")
	rec := httptest.NewRecorder()
	d.offloadHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("submit status = %d: %s", rec.Code, rec.Body.String())
	}
	var submitted offloadJob
	if err := json.Unmarshal(rec.Body.Bytes(), &submitted); err != nil {
		t.Fatal(err)
	}
	// The originating agent turn can end immediately after acceptance. The
	// daemon-owned queue retains everything needed to finish and call back.
	d.clearActiveRepoCheckoutTask("task-token")
	completed := waitOffload(t, d.offloads, submitted.ID, func(j *offloadJob) bool { return j.Status == "succeeded" && j.Callback.DeliveredAt != nil })
	if completed.OwnerIssueID != "issue-http" || recorder.issue != "issue-http" {
		t.Fatalf("owner/callback mismatch: job=%q callback=%q", completed.OwnerIssueID, recorder.issue)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/issues/issue-http" || r.Header.Get("Authorization") == "" {
			t.Errorf("assignment check did not use the task credential: %s", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"id":"issue-http","assignee_type":"agent","assignee_id":"agent-next"}`)
	}))
	defer server.Close()
	d.client = NewClient(server.URL)
	for _, tc := range []struct {
		token, agent string
		want         int
	}{
		{"old-task", "agent-http", http.StatusForbidden},
		{"new-task", "agent-next", http.StatusOK},
	} {
		d.registerActiveRepoCheckoutTask(tc.token, activeRepoCheckoutTask{IssueID: "issue-http", AgentID: tc.agent, WorkspaceID: "ws-http", WorkDir: root})
		req := httptest.NewRequest(http.MethodGet, "/offload/"+submitted.ID, nil)
		req.Header.Set("Authorization", "Bearer "+tc.token)
		rec := httptest.NewRecorder()
		d.offloadHandler().ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("manifest access for %s: %d, want %d", tc.agent, rec.Code, tc.want)
		}
		if tc.want == http.StatusOK {
			var manifest offloadJob
			if err := json.Unmarshal(rec.Body.Bytes(), &manifest); err != nil || manifest.OwnerAgentID != "agent-http" || len(manifest.Artifacts) == 0 || !slices.Equal(manifest.Artifacts, completed.Artifacts) {
				t.Fatalf("handoff changed manifest provenance: %+v, %v", manifest, err)
			}
		}
	}
}

func TestPostIssueCommentIncludesWorkspaceScope(t *testing.T) {
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.RequestURI()
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()

	client := NewClient(server.URL)
	if err := client.PostIssueComment(context.Background(), "ws-callback", "issue-callback", "done"); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/api/issues/issue-callback/comments?workspace_id=ws-callback" {
		t.Fatalf("callback path = %q", gotPath)
	}
}

func TestPostComputeDeliveryUsesSupervisorEndpoint(t *testing.T) {
	type hit struct {
		path string
		body map[string]any
	}
	var mu sync.Mutex
	var hits []hit
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		hits = append(hits, hit{r.URL.RequestURI(), body})
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	d := &Daemon{client: NewClient(server.URL), cfg: Config{DaemonID: "daemon-1"}}

	if err := d.postComputeDelivery(context.Background(), offloadDelivery{WorkspaceID: "ws", IssueID: "issue", TaskID: "task-9", AgentID: "agent-9", Content: "done", WakeAgent: true, JobID: "job-9", TerminalState: "succeeded"}); err != nil {
		t.Fatal(err)
	}
	// A job persisted before jobs recorded their task can only be posted
	// with the daemon credential.
	if err := d.postComputeDelivery(context.Background(), offloadDelivery{WorkspaceID: "ws", IssueID: "issue", AgentID: "agent-9", Content: "old", WakeAgent: true}); err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Fatalf("hits = %+v", hits)
	}
	if hits[0].path != "/api/daemon/tasks/task-9/compute-callback" || hits[0].body["daemon_id"] != "daemon-1" || hits[0].body["wake_agent"] != true || hits[0].body["content"] != "done" || hits[0].body["job_id"] != "job-9" || hits[0].body["terminal_state"] != "succeeded" {
		t.Fatalf("supervisor post = %+v", hits[0])
	}
	if hits[1].path != "/api/issues/issue/comments?workspace_id=ws" || !strings.Contains(hits[1].body["content"].(string), "mention://agent/agent-9") {
		t.Fatalf("legacy post = %+v", hits[1])
	}
}

func TestBuildComputeReportsGroupsByWorkspaceAndAppliesRemoteCancel(t *testing.T) {
	recorder := &callbackRecorder{}
	manager, cancel, root := newTestOffloadManager(t, recorder)
	defer cancel()
	running, err := manager.submit(offloadOwner{IssueID: "issue-r", AgentID: "agent-r", AgentName: "pi-research", TaskID: "task-r", WorkspaceID: "ws-a", WorkDir: root}, offloadSubmission{Workload: "long", Command: []string{"sleep", "30"}, WorkDir: root})
	if err != nil {
		t.Fatal(err)
	}
	waitOffload(t, manager, running.ID, func(j *offloadJob) bool { return j.Status == "running" })
	reports := manager.buildComputeReports([]string{"ws-a", "ws-idle"}, "daemon-x", false, time.Now())
	byWS := map[string]computeReportRequest{}
	for _, r := range reports {
		byWS[r.WorkspaceID] = r
	}
	if len(byWS) != 2 || len(byWS["ws-a"].Jobs) != 1 || len(byWS["ws-idle"].Jobs) != 0 {
		t.Fatalf("reports = %+v", reports)
	}
	job := byWS["ws-a"].Jobs[0]
	if job.CallbackWakeAgent == nil || *job.CallbackWakeAgent || job.OwnerAgentName != "pi-research" || job.Class != offloadClassTest || job.Status != "running" || job.Resources == nil || byWS["ws-a"].Host.JobsRunning != 1 || byWS["ws-a"].DaemonID != "daemon-x" {
		t.Fatalf("job report = %+v host = %+v", job, byWS["ws-a"].Host)
	}
	// A cancellation addressed to another workspace is ignored.
	manager.applyRemoteCancels("ws-idle", []string{running.ID})
	if j, _ := manager.get(running.ID); j.CancelRequested {
		t.Fatal("cross-workspace cancel applied")
	}
	manager.applyRemoteCancels("ws-a", []string{running.ID})
	waitOffload(t, manager, running.ID, func(j *offloadJob) bool { return j.Status == "cancelled" })
}

func TestBuildComputeReportsKeepsActiveJobsAheadOfHistory(t *testing.T) {
	manager := newOffloadManager(t.TempDir(), slog.Default(), nil)
	now := time.Now()
	manager.jobs["active"] = &offloadJob{ID: "active", OwnerWorkspaceID: "ws-active", Status: "queued", CreatedAt: now.Add(-time.Hour)}
	for i := range computeReportMaxJobs {
		id := strconv.Itoa(i)
		manager.jobs[id] = &offloadJob{ID: id, OwnerWorkspaceID: "ws-active", Status: "succeeded", CreatedAt: now, CompletedAt: &now}
	}
	manager.jobs["history-only"] = &offloadJob{ID: "history-only", OwnerWorkspaceID: "ws-history", Status: "failed", CreatedAt: now, CompletedAt: &now}
	byWorkspace := map[string][]computeReportJob{}
	for _, report := range manager.buildComputeReports(nil, "daemon-x", false, now) {
		byWorkspace[report.WorkspaceID] = report.Jobs
	}
	active := byWorkspace["ws-active"]
	if len(active) != computeReportMaxJobs || active[0].ID != "active" {
		t.Fatalf("report omitted an old active job or failed to bound history: %d jobs", len(active))
	}
	if got := byWorkspace["ws-history"]; len(got) != 1 || got[0].ID != "history-only" {
		t.Fatalf("report for workspace with only completed jobs = %+v", got)
	}
}

func TestOffloadLocalScratch(t *testing.T) {
	m, cancel, root := newTestOffloadManager(t, &callbackRecorder{})
	defer cancel()
	m.sharedRoot = t.TempDir()
	owner := offloadOwner{IssueID: "issue", TaskID: "task", WorkDir: root}
	scratch := filepath.Join(m.sharedRoot, ".tmp")
	for _, id := range []string{"task", "issue", "other"} {
		if err := os.MkdirAll(filepath.Join(scratch, id, "run"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	work := filepath.Join(scratch, "task", "run")
	other := filepath.Join(scratch, "other")
	link := filepath.Join(work, "escape")
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	for _, paths := range [][2]string{{other, other}, {work, other}, {work, filepath.Join(link, "new")}, {link, work}, {root, work}, {work, root}, {scratch, scratch}} {
		if _, err := m.submit(owner, offloadSubmission{WorkDir: paths[0], ArtifactRoot: paths[1], Command: []string{"true"}}); err == nil {
			t.Fatalf("accepted %v", paths)
		}
	}
	if err := os.Symlink(other, filepath.Join(scratch, "alias")); err != nil {
		t.Fatal(err)
	}
	if _, err := m.localComputeRoot(offloadOwner{IssueID: "alias", WorkDir: root}, filepath.Join(scratch, "alias")); err == nil {
		t.Fatal("accepted symlinked owner directory")
	}
	for _, id := range []string{"task", "issue"} {
		work := filepath.Join(scratch, id, "run")
		job, err := m.submit(owner, offloadSubmission{WorkDir: work, Command: []string{"sh", "-c", "printf CLOCK > peer.log"}, Outputs: []string{"peer.log"}})
		if err != nil {
			t.Fatal(err)
		}
		done := waitOffload(t, m, job.ID, func(j *offloadJob) bool { return terminalOffloadStatus(j.Status) && j.Callback.DeliveredAt != nil })
		raw, err := os.ReadFile(filepath.Join(work, "peer.log"))
		if err != nil || string(raw) != "CLOCK" || done.ArtifactRoot != work || len(done.Artifacts) != 3 || done.Status != "succeeded" {
			t.Fatalf("scratch result %q %v %+v", raw, err, done)
		}
	}
}
