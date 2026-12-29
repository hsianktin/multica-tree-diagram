package handler

import (
	"encoding/json"
	"fmt"
	"github.com/multica-ai/multica/server/internal/agentquota"
	"net/http"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func computeJobFixture(id, issueID, status string) ComputeJob {
	return ComputeJob{ID: id, Workload: "sim", Class: "test", Status: status, OwnerIssueID: issueID, OwnerAgentID: "agent-x", OwnerAgentName: "pi-research", CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
		Progress: json.RawMessage(`{"done":5,"total":10,"percent":50,"trend":"steady"}`), Resources: json.RawMessage(`{"cpu_util":0.98,"rss_bytes":1048576}`)}
}

func reportComputeReq(body any) *http.Request {
	return newRequest(http.MethodPost, "/api/daemon/compute/report", body)
}

func TestComputeListCoversIssueDescendants(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	parent := dbfx.Issue(t, "compute list parent")
	childA := dbfx.Issue(t, "compute list child a", testutil.Cols{"parent_issue_id": parent})
	childB := dbfx.Issue(t, "compute list child b", testutil.Cols{"parent_issue_id": parent})
	grandchild := dbfx.Issue(t, "compute list grandchild", testutil.Cols{"parent_issue_id": childA})
	unrelated := dbfx.Issue(t, "compute list unrelated")

	h := *testHandler //nolint:govet // test-local copy with its own store
	h.Compute = NewComputeStore()
	report := computeReport{WorkspaceID: testWorkspaceID, DaemonID: "daemon-list", Hostname: "demo1", Host: json.RawMessage(`{"cpus":12}`), Jobs: []ComputeJob{
		computeJobFixture("job-a", childA, "running"),
		computeJobFixture("job-b", childB, "queued"),
		computeJobFixture("job-g", grandchild, "succeeded"),
		computeJobFixture("job-u", unrelated, "running"),
	}}
	var rep computeReportResponse
	testutil.Call(t, h.ReportCompute, reportComputeReq(report)).Want(http.StatusOK).JSON(&rep)
	if len(rep.Cancel) != 0 {
		t.Fatalf("cancel = %v", rep.Cancel)
	}
	// A second host reports a job on the parent itself.
	other := computeReport{WorkspaceID: testWorkspaceID, DaemonID: "daemon-list-2", Hostname: "lab-b", Host: json.RawMessage(`{"cpus":32}`), Jobs: []ComputeJob{computeJobFixture("job-p", parent, "running")}}
	testutil.Call(t, h.ReportCompute, reportComputeReq(other)).Want(http.StatusOK)

	var list computeListResponse
	testutil.Call(t, h.ListCompute, newRequest(http.MethodGet, "/api/compute?issue_id="+parent, nil)).Want(http.StatusOK).JSON(&list)
	got := map[string]string{}
	for _, j := range list.Jobs {
		got[j.ID] = j.Hostname
	}
	want := map[string]string{"job-a": "demo1", "job-b": "demo1", "job-g": "demo1", "job-p": "lab-b"}
	if len(got) != len(want) {
		t.Fatalf("jobs = %v, want %v", got, want)
	}
	for id, host := range want {
		if got[id] != host {
			t.Fatalf("jobs = %v, want %v", got, want)
		}
	}
	if len(list.Hosts) != 2 || !list.Hosts[0].Online {
		t.Fatalf("hosts = %+v", list.Hosts)
	}
	// Active jobs sort first.
	if list.Jobs[len(list.Jobs)-1].ID != "job-g" {
		t.Fatalf("order = %+v", list.Jobs)
	}

	var only computeListResponse
	testutil.Call(t, h.ListCompute, newRequest(http.MethodGet, "/api/compute?issue_id="+childA+"&descendants=false", nil)).Want(http.StatusOK).JSON(&only)
	if len(only.Jobs) != 1 || only.Jobs[0].ID != "job-a" {
		t.Fatalf("no-descendants = %+v", only.Jobs)
	}
	var all computeListResponse
	testutil.Call(t, h.ListCompute, newRequest(http.MethodGet, "/api/compute", nil)).Want(http.StatusOK).JSON(&all)
	if len(all.Jobs) != 5 {
		t.Fatalf("workspace list = %d jobs, want 5", len(all.Jobs))
	}
}

func TestComputeListScopesToProject(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	project := dbfx.Project(t, "compute list project", testutil.Cols{"mode": "research"})
	root := dbfx.Insert(t, "proposition_nodes", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": project, "title": "Run experiments", "relation_type": "ROOT"})
	otherProject := dbfx.Project(t, "compute list other project")
	recipient := dbfx.Agent(t, "compute current assignee", testRuntimeID)
	inProject := dbfx.Issue(t, "compute project issue", testutil.Cols{"project_id": project, "assignee_type": "agent", "assignee_id": recipient})
	inOther := dbfx.Issue(t, "compute other project issue", testutil.Cols{"project_id": otherProject})
	noProject := dbfx.Issue(t, "compute no project issue")

	h := *testHandler //nolint:govet // test-local copy with its own store
	h.Compute = NewComputeStore()
	report := computeReport{WorkspaceID: testWorkspaceID, DaemonID: "daemon-project", Hostname: "demo1", Host: json.RawMessage(`{"cpus":12}`), Jobs: []ComputeJob{
		computeJobFixture("job-in", inProject, "running"),
		computeJobFixture("job-other", inOther, "running"),
		computeJobFixture("job-none", noProject, "running"),
		computeJobFixture("job-bad-owner", "not-a-uuid", "running"),
	}}
	report.Jobs[0].Progress = json.RawMessage(`{"done":5,"rate_series":[{"rate":1}]}`)
	report.Jobs[0].Resources = json.RawMessage(`{"series":[{"cpu_util":0.7}]}`)
	report.Jobs[1].Status = "succeeded"
	report.Jobs[2].Status = "queued"
	report.Jobs[3].NodeTitle = "untrusted"
	report.Jobs[3].NodeID = root
	testutil.Call(t, h.ReportCompute, reportComputeReq(report)).Want(http.StatusOK)

	var list computeListResponse
	testutil.Call(t, h.ListCompute, newRequest(http.MethodGet, "/api/compute?project_id="+project, nil)).Want(http.StatusOK).JSON(&list)
	if len(list.Jobs) != 1 || list.Jobs[0].ID != "job-in" {
		t.Fatalf("project jobs = %+v, want only job-in", list.Jobs)
	}
	job := list.Jobs[0]
	if job.OwnerAgentID != "agent-x" || job.IssueAssigneeAgentID != recipient || job.IssueAssigneeAgentName != "compute current assignee" {
		t.Fatalf("submitter and issue assignee were not preserved separately: %+v", job)
	}
	if job.NodeID != root || job.NodeTitle != "Run experiments" || job.ProjectID != project || job.IssueTitle != "compute project issue" {
		t.Fatalf("missing job scope: %+v", job)
	}
	var workspace computeListResponse
	testutil.Call(t, h.ListCompute, newRequest(http.MethodGet, "/api/compute", nil)).Want(200).JSON(&workspace)
	for _, job := range workspace.Jobs {
		if (job.ID == "job-in") != (job.NodeID == root) || job.NodeTitle == "untrusted" {
			t.Fatalf("wrong workspace job scope: %+v", job)
		}
	}
	var active computeListResponse
	testutil.Call(t, h.ListCompute, newRequest(http.MethodGet, "/api/compute?active_only=true", nil)).Want(200).JSON(&active)
	if len(active.Hosts) != 0 || len(active.Jobs) != 3 {
		t.Fatalf("active snapshot: %+v", active)
	}
	for _, job := range active.Jobs {
		if job.ID == "job-other" || len(job.Resources) > 0 || (job.ID == "job-in" && (job.NodeID != root || string(job.Progress) != `{"done":5}`)) {
			t.Fatalf("unexpected status bar job: %+v", job)
		}
	}
	var empty computeListResponse
	emptyProject := dbfx.Project(t, "compute list empty project")
	testutil.Call(t, h.ListCompute, newRequest(http.MethodGet, "/api/compute?project_id="+emptyProject, nil)).Want(http.StatusOK).JSON(&empty)
	if len(empty.Jobs) != 0 {
		t.Fatalf("empty project jobs = %+v", empty.Jobs)
	}
	testutil.Call(t, h.ListCompute, newRequest(http.MethodGet, "/api/compute?project_id=00000000-0000-0000-0000-000000000000", nil)).Want(http.StatusNotFound)
	testutil.Call(t, h.ListCompute, newRequest(http.MethodGet, "/api/compute?project_id=nope", nil)).Want(http.StatusBadRequest)
}

func TestComputeCancelRoundTripsThroughReport(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	issue := dbfx.Issue(t, "compute cancel issue")
	h := *testHandler //nolint:govet // test-local copy with its own store
	h.Compute = NewComputeStore()
	report := computeReport{WorkspaceID: testWorkspaceID, DaemonID: "daemon-cancel", Hostname: "demo1", Host: json.RawMessage(`{}`), Jobs: []ComputeJob{computeJobFixture("job-run", issue, "running"), computeJobFixture("job-done", issue, "succeeded")}}
	testutil.Call(t, h.ReportCompute, reportComputeReq(report)).Want(http.StatusOK)

	cancel := func(id string) *testutil.Response {
		return testutil.Call(t, h.CancelCompute, testutil.WithURLParams(newRequest(http.MethodPost, "/api/compute/jobs/"+id+"/cancel", nil), "jobId", id))
	}
	cancel("job-done").Want(http.StatusConflict)
	cancel("job-missing").Want(http.StatusNotFound)
	var job ComputeJob
	cancel("job-run").Want(http.StatusAccepted).JSON(&job)
	if !job.CancelPending {
		t.Fatalf("job = %+v", job)
	}

	var rep computeReportResponse
	testutil.Call(t, h.ReportCompute, reportComputeReq(report)).Want(http.StatusOK).JSON(&rep)
	if len(rep.Cancel) != 1 || rep.Cancel[0] != "job-run" {
		t.Fatalf("cancel handed to daemon = %v", rep.Cancel)
	}
	// Until the daemon reports the job terminal the request stays pending.
	testutil.Call(t, h.ReportCompute, reportComputeReq(report)).Want(http.StatusOK).JSON(&rep)
	if len(rep.Cancel) != 1 {
		t.Fatalf("pending cancel dropped early: %v", rep.Cancel)
	}
	report.Jobs[0].Status = "cancelled"
	testutil.Call(t, h.ReportCompute, reportComputeReq(report)).Want(http.StatusOK)
	testutil.Call(t, h.ReportCompute, reportComputeReq(report)).Want(http.StatusOK).JSON(&rep)
	if len(rep.Cancel) != 0 {
		t.Fatalf("cancel after terminal = %v", rep.Cancel)
	}
}

func TestComputeReportRejectsForeignWorkspaceAndMalformed(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	h := *testHandler //nolint:govet // test-local copy with its own store
	h.Compute = NewComputeStore()
	testutil.Call(t, h.ReportCompute, reportComputeReq(map[string]any{"workspace_id": testWorkspaceID})).Want(http.StatusBadRequest)
	foreign := computeReport{WorkspaceID: "00000000-0000-4000-8000-00000000abcd", DaemonID: "d", Jobs: []ComputeJob{}}
	testutil.Call(t, h.ReportCompute, reportComputeReq(foreign)).WantOneOf(http.StatusNotFound, http.StatusForbidden)
}

func TestComputeStoreMarksStaleHostsOffline(t *testing.T) {
	s := NewComputeStore()
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	s.apply(computeReport{WorkspaceID: "ws", DaemonID: "d1", Hostname: "demo1", Jobs: []ComputeJob{{ID: "j", Status: "running", CreatedAt: "x"}}})
	now = now.Add(3 * time.Minute)
	hosts, jobs := s.snapshot("ws")
	if len(hosts) != 1 || hosts[0].Online || len(jobs) != 1 {
		t.Fatalf("hosts=%+v jobs=%d", hosts, len(jobs))
	}
	if h, _ := s.snapshot("other"); len(h) != 0 {
		t.Fatalf("workspace leak: %+v", h)
	}
	now = now.Add(25 * time.Hour)
	s.apply(computeReport{WorkspaceID: "ws2", DaemonID: "d2"})
	if h, _ := s.snapshot("ws"); len(h) != 0 {
		t.Fatalf("day-old host not forgotten: %+v", h)
	}
}

func TestComputeStoreGroupsDaemonsByMachine(t *testing.T) {
	s := NewComputeStore()
	now := time.Date(2026, 11, 16, 7, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	hostJSON := func(memAvail, running, rss int) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"hostname":"demo1","cpus":12,"mem_total_bytes":64000000000,"mem_available_bytes":%d,"load1":1.5,"jobs_running":%d,"jobs_queued":0,"jobs_rss_bytes":%d,"reserved_bytes":%d,"jobs_cores":%d,"future_field":"x"}`, memAvail, running, rss, rss, running))
	}
	s.apply(computeReport{WorkspaceID: "ws", DaemonID: "main", MachineID: "m-demo1", Hostname: "demo1", Host: hostJSON(40000000000, 1, 100), Jobs: []ComputeJob{{ID: "j1", Status: "running", CreatedAt: "1"}}})
	now = now.Add(30 * time.Second)
	s.apply(computeReport{WorkspaceID: "ws", DaemonID: "web", MachineID: "m-demo1", Hostname: "demo1", Host: hostJSON(39000000000, 2, 300), Jobs: []ComputeJob{{ID: "j2", Status: "running", CreatedAt: "2"}, {ID: "j3", Status: "queued", CreatedAt: "3"}}})
	s.apply(computeReport{WorkspaceID: "ws", DaemonID: "ms", MachineID: "m-msa2", Hostname: "lab-b", Host: json.RawMessage(`{"cpus":32}`)})
	// A daemon too old to send a machine id stays a host of its own.
	s.apply(computeReport{WorkspaceID: "ws", DaemonID: "legacy", Hostname: "demo1", Host: json.RawMessage(`{"cpus":12}`)})

	hosts, jobs := s.snapshot("ws")
	if len(hosts) != 3 || len(jobs) != 3 {
		t.Fatalf("want 3 hosts (demo1 merged, lab-b, legacy) and 3 jobs, got hosts=%+v jobs=%d", hosts, len(jobs))
	}
	var nuc ComputeHost
	for _, h := range hosts {
		if h.MachineID == "m-demo1" {
			nuc = h
		}
	}
	if nuc.DaemonID != "web" || len(nuc.DaemonIDs) != 2 || nuc.DaemonIDs[0] != "main" || nuc.DaemonIDs[1] != "web" || !nuc.Online {
		t.Fatalf("merged demo1 host identity wrong: %+v", nuc)
	}
	var merged map[string]any
	if err := json.Unmarshal(nuc.Host, &merged); err != nil {
		t.Fatal(err)
	}
	// Machine-wide values come from the freshest report, counted once.
	if merged["mem_total_bytes"].(float64) != 64000000000 || merged["mem_available_bytes"].(float64) != 39000000000 || merged["cpus"].(float64) != 12 || merged["future_field"] != "x" {
		t.Fatalf("machine-wide fields not taken from the freshest report: %v", merged)
	}
	// Per-daemon job counters are summed.
	if merged["jobs_running"].(float64) != 3 || merged["jobs_rss_bytes"].(float64) != 400 || merged["reserved_bytes"].(float64) != 400 || merged["jobs_cores"].(float64) != 3 {
		t.Fatalf("per-daemon counters not summed: %v", merged)
	}
	for _, j := range jobs {
		if j.ID == "j1" && j.DaemonID != "main" {
			t.Fatalf("job keeps its own daemon for cancel routing: %+v", j)
		}
	}

	// One daemon going stale leaves the machine online while the other reports.
	now = now.Add(100 * time.Second)
	hosts, _ = s.snapshot("ws")
	for _, h := range hosts {
		if h.MachineID == "m-demo1" && !h.Online {
			t.Fatalf("machine with a live daemon shown offline: %+v", h)
		}
	}
}

func TestComputeListHostsCarryDaemonIDsOnWire(t *testing.T) {
	s := NewComputeStore()
	s.apply(computeReport{WorkspaceID: "ws", DaemonID: "solo", Hostname: "h", Host: json.RawMessage(`{"cpus":4}`)})
	hosts, _ := s.snapshot("ws")
	raw, err := json.Marshal(hosts)
	if err != nil {
		t.Fatal(err)
	}
	var wire []map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if ids, ok := wire[0]["daemon_ids"].([]any); !ok || len(ids) != 1 || ids[0] != "solo" {
		t.Fatalf("daemon_ids missing on the wire: %s", raw)
	}
	if _, ok := wire[0]["machine_id"]; ok {
		t.Fatalf("empty machine_id should be omitted: %s", raw)
	}
}

func TestComputeStoreKeepsLatestAntigravityReading(t *testing.T) {
	s := NewComputeStore()
	now := time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	if r, _ := s.antigravity("ws"); r != nil {
		t.Fatalf("no reading before any report: %+v", r)
	}
	first := &agentquota.AntigravityReading{ReadAt: "2026-12-15T01:00:00Z", Groups: []agentquota.AntigravityGroup{{Name: "Gemini Models"}}}
	s.apply(computeReport{WorkspaceID: "ws", DaemonID: "demo1", Antigravity: first})
	// A compute-only daemon without agy reports no reading and must not hide it.
	now = now.Add(10 * time.Second)
	s.apply(computeReport{WorkspaceID: "ws", DaemonID: "lab-b", ComputeOnly: true})
	r, at := s.antigravity("ws")
	if r != first || !at.Equal(now.Add(-10*time.Second)) {
		t.Fatalf("reading=%+v at=%v", r, at)
	}
	if r, _ := s.antigravity("other"); r != nil {
		t.Fatalf("workspace leak: %+v", r)
	}
	// The daemon that drops agy stops providing a reading.
	s.apply(computeReport{WorkspaceID: "ws", DaemonID: "demo1"})
	if r, _ := s.antigravity("ws"); r != nil {
		t.Fatalf("reading kept after the daemon stopped sending it: %+v", r)
	}
}

func TestComputeCancelFollowsIssueAssignment(t *testing.T) {
	s := newEventTestScene(t, "compute cancel handoff")
	next := dbfx.Agent(t, "compute cancel recipient", s.runtime)
	nextTask := dbfx.Task(t, next, testutil.Cols{"issue_id": s.issue, "runtime_id": s.runtime, "status": "running", "originator_user_id": testUserID, "accountable_user_id": testUserID, "originator_source": "direct_human"})
	eventTestSQL(t, "UPDATE issue SET assignee_id=$2 WHERE id=$1", s.issue, next)
	h := *testHandler
	h.Compute = NewComputeStore()
	job := computeJobFixture("compute-cancel-handoff", s.issue, "running")
	job.OwnerAgentID, job.OwnerTaskID = s.agent, s.task
	h.Compute.apply(computeReport{WorkspaceID: testWorkspaceID, DaemonID: "remote-compute", Jobs: []ComputeJob{job}})
	cancel := func(scene eventTestScene, jobID string) *testutil.Response {
		return testutil.Call(t, h.CancelCompute, testutil.WithURLParams(scene.request(http.MethodPost, "/api/compute/jobs/"+jobID+"/cancel", nil), "jobId", jobID))
	}
	cancel(s, job.ID).Want(http.StatusForbidden)
	current := eventTestScene{agent: next, task: nextTask, issue: s.issue, runtime: s.runtime}
	cancel(current, "another-project-job").Want(http.StatusNotFound)
	var result ComputeJob
	cancel(current, job.ID).Want(http.StatusAccepted).JSON(&result)
	if !result.CancelPending || result.OwnerAgentID != s.agent || result.OwnerTaskID != s.task {
		t.Fatalf("cancel changed original job provenance: %+v", result)
	}
}
