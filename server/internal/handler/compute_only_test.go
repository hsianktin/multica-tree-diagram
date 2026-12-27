package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// A daemon that reports itself compute-only (DEMO1-1184) is never offered a
// task: the batch and single-runtime claim paths return nothing even when a
// runtime row bound to that daemon id has queued work, and it cannot register
// runtimes. Once the same daemon reports in normal mode the task is claimable,
// so the empty claim is the guard's doing and not the fixture's.
func TestComputeOnlyDaemonIsNeverOfferedATask(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	const daemonID = "compute-only-lab-b"

	runtimeID := dbfx.Runtime(t, "compute-only runtime", testutil.Cols{"daemon_id": daemonID, "device_info": "compute-only fixture"})
	agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "Compute-only agent")
	taskID := seedQueuedIssueTask(t, ctx, agentID, runtimeID, issueID)

	h := *testHandler //nolint:govet // test-local copy with its own store
	h.Compute = NewComputeStore()
	report := func(computeOnly bool) {
		t.Helper()
		rep := computeReport{WorkspaceID: testWorkspaceID, DaemonID: daemonID, ComputeOnly: computeOnly, Hostname: "lab-b", MachineID: "m-lab-b",
			Host: json.RawMessage(`{"cpus":32,"compute_only":true,"fingerprint":{"os":"linux","arch":"amd64","isa_level":"x86-64-v4","tools":{"julia":"1.11.3"}}}`),
			Jobs: []ComputeJob{{ID: "job-fp", Workload: "sim", Status: "running", OwnerIssueID: issueID, CodeRevision: "abc123", Dirty: true, Fingerprint: json.RawMessage(`{"isa_level":"x86-64-v4"}`)}}}
		testutil.Call(t, h.ReportCompute, newDaemonTokenRequest(http.MethodPost, "/api/daemon/compute/report", rep, testWorkspaceID, daemonID)).Want(http.StatusOK)
	}
	batchClaim := func() []json.RawMessage {
		t.Helper()
		var out struct {
			Tasks []json.RawMessage `json:"tasks"`
		}
		req := newDaemonTokenRequest(http.MethodPost, "/api/daemon/tasks/claim", map[string]any{"daemon_id": daemonID, "runtime_ids": []string{runtimeID}, "max_tasks": 4}, testWorkspaceID, daemonID)
		testutil.Call(t, h.ClaimTasksByRuntime, req).Want(http.StatusOK).JSON(&out)
		return out.Tasks
	}

	report(true)

	if tasks := batchClaim(); len(tasks) != 0 {
		t.Fatalf("batch claim offered %d task(s) to a compute-only daemon", len(tasks))
	}
	single := newDaemonTokenRequest(http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil, testWorkspaceID, daemonID)
	single = withURLParam(single, "runtimeId", runtimeID)
	var one struct {
		Task json.RawMessage `json:"task"`
	}
	testutil.Call(t, h.ClaimTaskByRuntime, single).Want(http.StatusOK).JSON(&one)
	if string(one.Task) != "null" {
		t.Fatalf("single-runtime claim offered a task to a compute-only daemon: %s", one.Task)
	}
	var status string
	if err := testPool.QueryRow(ctx, `SELECT status FROM agent_task_queue WHERE id = $1`, taskID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "queued" {
		t.Fatalf("task status = %q after compute-only claims, want queued", status)
	}

	reg := newDaemonTokenRequest(http.MethodPost, "/api/daemon/register", map[string]any{
		"workspace_id": testWorkspaceID, "daemon_id": daemonID, "device_name": "lab-b",
		"runtimes": []map[string]string{{"name": "Codex", "type": "codex", "version": "1.0.0", "status": "online"}},
	}, testWorkspaceID, daemonID)
	testutil.Call(t, h.DaemonRegister, reg).Want(http.StatusConflict)

	// The Compute page shows the host as compute-only, with the fingerprint
	// and provenance passed through.
	var list computeListResponse
	testutil.Call(t, h.ListCompute, newRequest(http.MethodGet, "/api/compute", nil)).Want(http.StatusOK).JSON(&list)
	if len(list.Hosts) != 1 || !list.Hosts[0].ComputeOnly {
		t.Fatalf("hosts = %+v, want one compute-only host", list.Hosts)
	}
	if len(list.Jobs) != 1 || list.Jobs[0].CodeRevision != "abc123" || !list.Jobs[0].Dirty || string(list.Jobs[0].Fingerprint) != `{"isa_level":"x86-64-v4"}` {
		t.Fatalf("jobs = %+v", list.Jobs)
	}

	// Control: the same daemon back in normal mode can claim the task.
	report(false)
	if tasks := batchClaim(); len(tasks) != 1 {
		t.Fatalf("normal-mode claim got %d task(s), want 1", len(tasks))
	}
}
