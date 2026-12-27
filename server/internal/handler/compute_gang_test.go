package handler

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func gangHostJSON(cpus, jobsCores int, memAvail int64, fp *computeFingerprint) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{"cpus": cpus, "load1": 9.5, "jobs_cores": jobsCores, "mem_available_bytes": memAvail, "fingerprint": fp})
	return raw
}

func gangStore(nucCores, msCores int) (*ComputeStore, computeReport, computeReport) {
	s := NewComputeStore()
	nuc := computeReport{WorkspaceID: "ws", DaemonID: "d-demo1", Hostname: "demo1", Host: gangHostJSON(12, nucCores, 40<<30, fpDEMO1), AcceptsPlacement: true, SharedRoot: "/mnt/storage"}
	ms := computeReport{WorkspaceID: "ws", DaemonID: "d-msa2", ComputeOnly: true, Hostname: "LAB-B", Host: gangHostJSON(32, msCores, 50<<30, fpMSA2), AcceptsPlacement: true, SharedRoot: "/mnt/storage"}
	s.apply(nuc)
	s.apply(ms)
	return s, nuc, ms
}

var gangOwner = computeGangOwner{workspaceID: "ws", issueID: "issue-1", agentID: "agent-1", agentName: "claude-demo1", taskID: "task-1"}

func gangJob() (computePlacementJob, map[string]any) {
	job := computePlacementJob{Workload: "fit", Command: []string{"julia", "main.jl"}, WorkDir: "/mnt/storage/proj", ArtifactRoot: "/mnt/storage/proj", Class: "test"}
	body := map[string]any{"workload": "fit", "command": job.Command, "workdir": job.WorkDir, "artifact_root": job.ArtifactRoot, "class": "test", "outputs": []string{"out.json"}, "callback": map[string]any{"wake_agent": true}}
	return job, body
}

func gangMaster(s *ComputeStore, host string) computePlacementCandidate {
	c, _, _ := selectComputeHost(s.candidates("ws"), computePlacementQuery{Host: host, WorkDir: "/mnt/storage/proj", ArtifactRoot: "/mnt/storage/proj"})
	return c
}

// A gang is checked on every host before anything is queued; the master
// and every worker group share one gang id, dir and cookie, and the worker
// bodies are worker jobs without the master's outputs or test linkage.
func TestPlanComputeGangPlacesEveryPartOrNothing(t *testing.T) {
	// demo1 reports load 9.5 of 12 from outside compute; reservations, not
	// load, decide a gang.
	s, _, _ := gangStore(0, 4)
	job, body := gangJob()
	req := computeSubmitRequest{Workers: []computeGangWorkersRequest{{Host: "lab-b", Workers: 8}, {Host: "demo1", Workers: 4}}, WorkerExeFlags: []string{"--project=."}}
	plan, err := s.planComputeGang(gangOwner, gangMaster(s, "demo1"), "requested host demo1", req, job, body, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.workers) != 2 || plan.master.daemonID != "d-demo1" || plan.workers[0].daemonID != "d-msa2" || plan.workers[1].daemonID != "d-demo1" {
		t.Fatalf("plan = master %+v workers %+v", plan.master, plan.workers)
	}
	if !strings.HasPrefix(plan.gang.Dir, "/mnt/storage/proj/.multica/offloads/gangs/") || plan.gang.MasterJobID != plan.master.placement.JobID {
		t.Fatalf("gang = %+v", plan.gang)
	}
	var master map[string]any
	_ = json.Unmarshal(plan.master.placement.Job, &master)
	mg := master["gang"].(map[string]any)
	cookie, _ := mg["cookie"].(string)
	if len(cookie) != computeGangCookieLen || mg["role"] != "master" || len(mg["members"].([]any)) != 2 || master["outputs"] == nil {
		t.Fatalf("master body = %s", plan.master.placement.Job)
	}
	for i, w := range plan.workers {
		var wb map[string]any
		_ = json.Unmarshal(w.placement.Job, &wb)
		g := wb["gang"].(map[string]any)
		if wb["class"] != "worker" || wb["workload"] != "fit/workers" || wb["outputs"] != nil || g["role"] != "worker" || g["cookie"] != cookie || g["id"] != plan.gang.ID || int(g["workers"].(float64)) != req.Workers[i].Workers {
			t.Fatalf("worker %d body = %s", i, w.placement.Job)
		}
		if w.placement.Selection.Require["julia"] != "1.11.3" || w.placement.Grant == "" || w.cores != req.Workers[i].Workers {
			t.Fatalf("worker %d placement = %+v", i, w)
		}
	}
	// The listed gang id never carries the cookie.
	s.enqueueGang(plan)
	_, jobs := s.snapshot("ws")
	if len(jobs) != 3 {
		t.Fatalf("pending jobs = %+v", jobs)
	}
	raw, _ := json.Marshal(jobs)
	if strings.Contains(string(raw), cookie) {
		t.Fatalf("listing leaks the cookie: %s", raw)
	}

	// The queued gang now holds lab-b's cores: a second one that needs 21 of
	// the remaining 20 is rejected, and nothing of it is queued.
	req2 := computeSubmitRequest{Workers: []computeGangWorkersRequest{{Host: "lab-b", Workers: 21}}}
	if _, err := s.planComputeGang(gangOwner, gangMaster(s, "demo1"), "r", req2, job, body, 1); err == nil || !strings.Contains(err.Error(), "LAB-B: gang needs 21 cores here; 20 unreserved") {
		t.Fatalf("over-reserved err = %v", err)
	}
	// demo1 has 12 − 1 (first master) − 4 (first group) = 7 unreserved: the
	// master plus 7 workers there is one too many.
	req3 := computeSubmitRequest{Workers: []computeGangWorkersRequest{{Host: "lab-b", Workers: 2}, {Host: "demo1", Workers: 7}}}
	if _, err := s.planComputeGang(gangOwner, gangMaster(s, "demo1"), "r", req3, job, body, 1); err == nil || !strings.Contains(err.Error(), "demo1: gang needs 8 cores here; 7 unreserved") || !strings.Contains(err.Error(), "nothing was placed") {
		t.Fatalf("demo1 err = %v", err)
	}
	if n := len(s.placements["ws"]); n != 3 {
		t.Fatalf("rejected gangs queued parts: %d placements", n)
	}
}

func TestPlanComputeGangRejectsMismatchedHosts(t *testing.T) {
	s, _, ms := gangStore(0, 0)
	job, body := gangJob()
	// lab-b on another Julia: Distributed needs one version everywhere.
	other := *fpMSA2
	other.Tools = map[string]string{"julia": "1.10.4"}
	ms.Host = gangHostJSON(32, 0, 50<<30, &other)
	s.apply(ms)
	req := computeSubmitRequest{Workers: []computeGangWorkersRequest{{Host: "lab-b", Workers: 4}}}
	if _, err := s.planComputeGang(gangOwner, gangMaster(s, "demo1"), "r", req, job, body, 1); err == nil || !strings.Contains(err.Error(), "julia 1.10.4, need 1.11.3") {
		t.Fatalf("julia mismatch err = %v", err)
	}
	for _, bad := range []computeGangWorkersRequest{{Host: "auto", Workers: 2}, {Host: "lab-b", Workers: 0}, {Host: "nowhere", Workers: 1}} {
		if _, err := s.planComputeGang(gangOwner, gangMaster(s, "demo1"), "r", computeSubmitRequest{Workers: []computeGangWorkersRequest{bad}}, job, body, 1); err == nil {
			t.Fatalf("%+v accepted", bad)
		}
	}
	// A production gang sizes worker memory from its test's peak RSS.
	s2, nuc, _ := gangStore(0, 0)
	res, _ := json.Marshal(map[string]any{"peak_rss_bytes": 4 << 30})
	nuc.Jobs = []ComputeJob{{ID: "test-1", Status: "succeeded", Class: "test", Resources: res}}
	s2.apply(nuc)
	job.Class, job.FromTest = "production", "test-1"
	// 10 workers × 4 GiB × 1.25 = 50 GiB > 50 GiB available is fine; 11 is not.
	if _, err := s2.planComputeGang(gangOwner, gangMaster(s2, "demo1"), "r", computeSubmitRequest{Workers: []computeGangWorkersRequest{{Host: "lab-b", Workers: 11}}}, job, body, 1); err == nil || !strings.Contains(err.Error(), "RAM") {
		t.Fatalf("memory err = %v", err)
	}
	plan, err := s2.planComputeGang(gangOwner, gangMaster(s2, "demo1"), "r", computeSubmitRequest{Workers: []computeGangWorkersRequest{{Host: "lab-b", Workers: 10}}}, job, body, 1)
	if err != nil || plan.workers[0].gang.WorkerRSSBytes != 4<<30 {
		t.Fatalf("plan = %+v err = %v", plan, err)
	}
}

func gangJobReport(id, gangID, role, status string) ComputeJob {
	return ComputeJob{ID: id, Status: status, CreatedAt: "x", Gang: &computeJobGang{ID: gangID, Role: role, MasterJobID: "m"}}
}

func hasCancel(ids []string, id string) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

// No part outlives the gang: the master ending (in any state) or a worker
// group failing cancels every live part, on whichever daemon runs it.
func TestComputeStoreGangCascade(t *testing.T) {
	s, nuc, ms := gangStore(0, 0)
	// Master on demo1, worker groups on lab-b and demo1, all running.
	nuc.Jobs = []ComputeJob{gangJobReport("m1", "g1", "master", "running"), gangJobReport("w1b", "g1", "worker", "running")}
	ms.Jobs = []ComputeJob{gangJobReport("w1a", "g1", "worker", "running")}
	if c, _ := s.apply(nuc); len(c) != 0 {
		t.Fatalf("running gang cancelled: %v", c)
	}
	if c, _ := s.apply(ms); len(c) != 0 {
		t.Fatalf("running gang cancelled: %v", c)
	}
	// A worker group that succeeded early ends nothing.
	nuc.Jobs[1].Status = "succeeded"
	if c, _ := s.apply(nuc); len(c) != 0 {
		t.Fatalf("early worker success cancelled %v", c)
	}
	// The master finishes: lab-b's worker group is cancelled on its next report.
	nuc.Jobs[0].Status = "succeeded"
	s.apply(nuc)
	if c, _ := s.apply(ms); !hasCancel(c, "w1a") {
		t.Fatalf("worker group not cancelled after master ended: %v", c)
	}

	// A failed worker group cancels its master and the other group.
	nuc.Jobs = []ComputeJob{gangJobReport("m2", "g2", "master", "running"), gangJobReport("w2b", "g2", "worker", "running")}
	ms.Jobs = []ComputeJob{gangJobReport("w2a", "g2", "worker", "failed")}
	s.apply(ms)
	if c, _ := s.apply(nuc); !hasCancel(c, "m2") || !hasCancel(c, "w2b") {
		t.Fatalf("failed worker did not end the gang: %v", c)
	}

	// Cancelling the master cancels every part at once.
	nuc.Jobs = []ComputeJob{gangJobReport("m3", "g3", "master", "running")}
	ms.Jobs = []ComputeJob{gangJobReport("w3a", "g3", "worker", "running")}
	s.apply(nuc)
	s.apply(ms)
	if _, ok := s.requestCancel("ws", "m3"); !ok {
		t.Fatal("cancel refused")
	}
	if c, _ := s.apply(ms); !hasCancel(c, "w3a") {
		t.Fatalf("worker not cancelled with its master: %v", c)
	}

	// A part not picked up yet is withdrawn when its gang ends.
	now := time.Now()
	g4 := &computeJobGang{ID: "g4", Role: "worker"}
	s.enqueuePlacement(&pendingPlacement{placement: ComputePlacement{JobID: "w4a", WorkspaceID: "ws"}, daemonID: "d-msa2", hostname: "LAB-B", createdAt: now, cores: 4, gang: g4})
	nuc.Jobs = []ComputeJob{gangJobReport("m4", "g4", "master", "failed")}
	s.apply(nuc)
	if _, places := s.apply(ms); len(places) != 0 {
		t.Fatalf("part of an ended gang delivered: %+v", places)
	}
}

// Through the handlers: --workers places a master on the submitting host and
// a worker group on lab-b; each daemon receives only its part.
func TestSubmitComputeGangThroughHandlers(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	s := newComputeCallbackScene(t)
	h := *testHandler //nolint:govet // test-local copy with its own store
	h.Compute = NewComputeStore()
	nuc := computeReport{WorkspaceID: testWorkspaceID, DaemonID: "daemon-compute-cc", Hostname: "demo1", Host: gangHostJSON(12, 0, 40<<30, fpDEMO1), AcceptsPlacement: true, SharedRoot: "/mnt/storage"}
	ms := computeReport{WorkspaceID: testWorkspaceID, DaemonID: "daemon-msa2", ComputeOnly: true, Hostname: "LAB-B", Host: gangHostJSON(32, 0, 50<<30, fpMSA2), AcceptsPlacement: true, SharedRoot: "/mnt/storage"}
	testutil.Call(t, h.ReportCompute, reportComputeReq(nuc)).Want(http.StatusOK)
	testutil.Call(t, h.ReportCompute, reportComputeReq(ms)).Want(http.StatusOK)

	job := map[string]any{"workload": "fit", "command": []string{"julia", "main.jl"}, "workdir": "/mnt/storage/proj", "class": "test", "callback": map[string]any{"wake_agent": true}}
	// Too many workers for lab-b: nothing is placed.
	testutil.Call(t, h.SubmitCompute, submitComputeReq(s.submitTaskID, map[string]any{"workers": []map[string]any{{"host": "lab-b", "workers": 33}}, "job": job})).Want(http.StatusUnprocessableEntity)

	var placed computeGangSubmitResponse
	testutil.Call(t, h.SubmitCompute, submitComputeReq(s.submitTaskID, map[string]any{"workers": []map[string]any{{"host": "lab-b", "workers": 8}}, "worker_exeflags": []string{"--project=."}, "job": job})).Want(http.StatusAccepted).JSON(&placed)
	if placed.Host.DaemonID != "daemon-compute-cc" || placed.Job.ID == "" || len(placed.Workers) != 1 || placed.Workers[0].Hostname != "LAB-B" || placed.Gang.ID == "" || placed.Job.Gang == nil || placed.Job.Gang.Role != "master" {
		t.Fatalf("placed = %+v", placed)
	}
	var resp computeReportResponse
	testutil.Call(t, h.ReportCompute, reportComputeReq(nuc)).Want(http.StatusOK).JSON(&resp)
	if len(resp.Place) != 1 || resp.Place[0].JobID != placed.Job.ID {
		t.Fatalf("demo1 places = %+v", resp.Place)
	}
	testutil.Call(t, h.ReportCompute, reportComputeReq(ms)).Want(http.StatusOK).JSON(&resp)
	if len(resp.Place) != 1 || resp.Place[0].JobID != placed.Workers[0].ID {
		t.Fatalf("lab-b places = %+v", resp.Place)
	}
	var wb struct {
		Class string `json:"class"`
		Gang  struct {
			Workers  int      `json:"workers"`
			ExeFlags []string `json:"exeflags"`
			Cookie   string   `json:"cookie"`
		} `json:"gang"`
	}
	if err := json.Unmarshal(resp.Place[0].Job, &wb); err != nil || wb.Class != "worker" || wb.Gang.Workers != 8 || len(wb.Gang.ExeFlags) != 1 || len(wb.Gang.Cookie) != computeGangCookieLen {
		t.Fatalf("worker body = %s", resp.Place[0].Job)
	}
}
