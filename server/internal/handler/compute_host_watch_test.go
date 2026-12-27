package handler

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// watchClock is a ComputeStore whose clock the test moves.
func watchStore(t *testing.T) (*ComputeStore, *time.Time) {
	t.Helper()
	s := NewComputeStore()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	return s, &now
}

func watchReport(daemon, host string, jobs ...ComputeJob) computeReport {
	return computeReport{WorkspaceID: "ws-watch", DaemonID: daemon, Hostname: host, Host: json.RawMessage(`{}`), Jobs: jobs}
}

func TestComputeHostWatchReportsOfflineOnceAndReconnect(t *testing.T) {
	s, now := watchStore(t)
	running := computeJobFixture("job-run", "issue-1", "running")
	done := computeJobFixture("job-done", "issue-1", "succeeded")
	s.apply(watchReport("d-ms", "lab-b", running, done))

	*now = now.Add(2 * time.Minute)
	if got := s.sweepOffline(); len(got) != 0 {
		t.Fatalf("a host silent for 2 min must not be reported yet, got %+v", got)
	}
	*now = now.Add(DefaultComputeHostNoticeDelay)
	got := s.sweepOffline()
	if len(got) != 1 || got[0].Online || got[0].Hostname != "lab-b" {
		t.Fatalf("offline notice = %+v", got)
	}
	if len(got[0].Jobs) != 1 || got[0].Jobs[0].ID != "job-run" {
		t.Fatalf("only active jobs belong in the notice, got %+v", got[0].Jobs)
	}
	*now = now.Add(10 * time.Minute)
	if again := s.sweepOffline(); len(again) != 0 {
		t.Fatalf("an offline host is reported once, got %+v", again)
	}

	// It comes back: the job finished meanwhile.
	s.apply(watchReport("d-ms", "lab-b", computeJobFixture("job-run", "issue-1", "succeeded")))
	back := s.sweepOffline()
	if len(back) != 1 || !back[0].Online || back[0].Jobs[0].Status != "succeeded" || len(back[0].Missing) != 0 {
		t.Fatalf("reconnect notice = %+v", back)
	}
	if more := s.sweepOffline(); len(more) != 0 {
		t.Fatalf("reconnect notice is queued once, got %+v", more)
	}
}

func TestComputeHostWatchSuppressesFlapsAndIdleHosts(t *testing.T) {
	s, now := watchStore(t)
	s.apply(watchReport("d-idle", "idle", computeJobFixture("job-old", "issue-2", "failed")))
	s.apply(watchReport("d-ms", "lab-b", computeJobFixture("job-a", "issue-1", "running")))
	*now = now.Add(DefaultComputeHostNoticeDelay + time.Minute)
	got := s.sweepOffline()
	if len(got) != 1 || got[0].DaemonID != "d-ms" {
		t.Fatalf("a host without active jobs concerns nobody, got %+v", got)
	}
	s.apply(watchReport("d-ms", "lab-b", computeJobFixture("job-a", "issue-1", "running")))
	s.sweepOffline() // drains the reconnect note

	// Silent again after the outage grace: within the re-notice window.
	*now = now.Add(DefaultComputeHostNoticeDelay + time.Minute)
	if flap := s.sweepOffline(); len(flap) != 0 {
		t.Fatalf("a flapping host is not reported again within %s, got %+v", DefaultComputeHostRenoticeDelay, flap)
	}
	s.apply(watchReport("d-ms", "lab-b", computeJobFixture("job-a", "issue-1", "running")))
	if quiet := s.sweepOffline(); len(quiet) != 0 {
		t.Fatalf("a suppressed outage gets no reconnect note either, got %+v", quiet)
	}
}

func TestComputeHostWatchSkipsJobsAFreshDaemonReports(t *testing.T) {
	s, now := watchStore(t)
	s.apply(watchReport("d-old", "demo1", computeJobFixture("job-a", "issue-1", "running"), computeJobFixture("job-b", "issue-1", "running")))
	*now = now.Add(DefaultComputeHostNoticeDelay + time.Minute)
	// The restarted daemon recovered job-a under a new id; job-b is lost.
	s.apply(watchReport("d-new", "demo1", computeJobFixture("job-a", "issue-1", "running")))
	got := s.sweepOffline()
	if len(got) != 1 || len(got[0].Jobs) != 1 || got[0].Jobs[0].ID != "job-b" {
		t.Fatalf("notice = %+v, want only job-b", got)
	}
}

func TestComputeHostWatchMarksJobsTheHostForgot(t *testing.T) {
	s, now := watchStore(t)
	s.apply(watchReport("d-ms", "lab-b", computeJobFixture("job-a", "issue-1", "running")))
	*now = now.Add(DefaultComputeHostNoticeDelay + time.Minute)
	s.sweepOffline()
	s.apply(watchReport("d-ms", "lab-b"))
	back := s.sweepOffline()
	if len(back) != 1 || !back[0].Missing["job-a"] {
		t.Fatalf("reconnect notice = %+v, want job-a missing", back)
	}
	body := computeHostNoticeContent(back[0], back[0].Jobs, nil)
	if !strings.Contains(body, "no longer reported by the host (last known: running)") {
		t.Fatalf("body = %s", body)
	}
}

func TestComputeHostNoticePostsToOwnerIssueAndMentionsSubmitter(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	scene := newComputeCallbackScene(t)
	supervisorID := dbfx.Agent(t, ComputeSupervisorAgentName, scene.runtimeID)

	h := *testHandler //nolint:govet // test-local copy with its own store
	s, now := watchStore(t)
	h.Compute = s
	job := computeJobFixture("job-host-watch", scene.childIssueID, "running")
	job.OwnerAgentID, job.OwnerTaskID, job.OwnerAgentName = scene.workerID, scene.submitTaskID, "stale name"
	s.apply(computeReport{WorkspaceID: testWorkspaceID, DaemonID: "d-watch", Hostname: "lab-b", Host: json.RawMessage(`{}`), Jobs: []ComputeJob{job}})
	*now = now.Add(DefaultComputeHostNoticeDelay + time.Minute)
	h.SweepComputeHosts(context.Background())

	var author, content string
	var source *string
	if err := testPool.QueryRow(context.Background(), `SELECT author_id::text, content, source_task_id::text FROM comment WHERE issue_id = $1 ORDER BY created_at DESC LIMIT 1`, scene.childIssueID).Scan(&author, &content, &source); err != nil {
		t.Fatalf("offline notice not posted: %v", err)
	}
	if author != supervisorID {
		t.Fatalf("author = %s, want compute-supervisor %s", author, supervisorID)
	}
	if !strings.Contains(content, "[@"+scene.workerName+"](mention://agent/"+scene.workerID+")") || !strings.Contains(content, "**lab-b** has stopped reporting") || !strings.Contains(content, "`job-host-watch`") {
		t.Fatalf("content = %s", content)
	}
	if source == nil || *source != scene.submitTaskID {
		t.Fatalf("source_task_id = %v, want the submitting task", source)
	}

	s.apply(computeReport{WorkspaceID: testWorkspaceID, DaemonID: "d-watch", Hostname: "lab-b", Host: json.RawMessage(`{}`), Jobs: []ComputeJob{job}})
	h.SweepComputeHosts(context.Background())
	if err := testPool.QueryRow(context.Background(), `SELECT content FROM comment WHERE issue_id = $1 ORDER BY created_at DESC LIMIT 1`, scene.childIssueID).Scan(&content); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(content, "is reporting again") || strings.Contains(content, "mention://agent/") {
		t.Fatalf("reconnect note = %s", content)
	}
}
