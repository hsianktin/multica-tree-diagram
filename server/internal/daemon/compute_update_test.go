package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/internal/cli"
)

func TestComputeUpdateKeepsRunningProcess(t *testing.T) {
	d, restarts := newSelfReloadTestDaemon(t, "0.3.7")
	d.cfg.ComputeOnly = true
	stubSelfVersion(t, "0.3.8", nil)
	recorder := &callbackRecorder{}
	m, cancel, root := newTestOffloadManager(t, recorder)
	defer cancel()
	d.offloads = m
	job, err := m.submit(offloadOwner{IssueID: "fixture-issue", AgentID: "fixture-agent", WorkDir: root}, offloadSubmission{WorkDir: root, Command: []string{"sh", "-c",
		"echo $$ >> started; while [ ! -f finish ]; do sleep 0.02; done; echo $$ > finished"}})
	if err != nil {
		t.Fatal(err)
	}
	waitOffload(t, m, job.ID, func(*offloadJob) bool {
		b, _ := os.ReadFile(filepath.Join(root, "started"))
		return len(b) > 0
	})
	d.trySelfReload(context.Background())
	if restarts.Load() != 0 || claimsPaused(t, d) || d.updating.Load() {
		t.Error("reload attempted or claims left paused during compute")
	}
	if err := os.WriteFile(filepath.Join(root, "finish"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	done := waitOffload(t, m, job.ID, func(j *offloadJob) bool { return j.Callback.DeliveredAt != nil })
	start, err := os.ReadFile(filepath.Join(root, "started"))
	if err != nil {
		t.Fatal(err)
	}
	end, err := os.ReadFile(filepath.Join(root, "finished"))
	if err != nil || string(start) != string(end) || done.Status != "succeeded" || done.Attempts != 1 || recorder.count() != 1 {
		t.Fatalf("start=%q end=%q err=%v status=%s attempts=%d callbacks=%d", start, end, err, done.Status, done.Attempts, recorder.count())
	}
	d.trySelfReload(context.Background())
	if restarts.Load() != 1 || !claimsPaused(t, d) {
		t.Fatal("idle reload did not proceed")
	}
}

func TestComputeUpdateDefersForExecutionAndCallback(t *testing.T) {
	for _, stage := range []string{"running", "delivering"} {
		t.Run(stage, func(t *testing.T) {
			d, restarts := newAutoUpdateTestDaemon(t, "v0.3.7")
			withStubRelease(t, &cli.GitHubRelease{TagName: "v0.3.8"}, nil)
			m := newOffloadManager(t.TempDir(), offloadTestLogger(), nil)
			d.offloads = m
			if stage == "running" {
				m.jobs["job"] = &offloadJob{Status: "running"}
			} else {
				m.delivering["job"] = true
			}
			d.tryAutoUpdate(context.Background())
			if restarts.Load() != 0 || claimsPaused(t, d) || d.updating.Load() {
				t.Fatal("automatic upgrade interrupted compute")
			}
			if d.tryBeginServerUpdate(context.Background()) != serverUpdateComputeBusy || claimsPaused(t, d) || d.updating.Load() {
				t.Fatal("server update interrupted compute")
			}
		})
	}
}

func TestComputeUpdatePausesNewWorkUntilFailedUpgradeReturns(t *testing.T) {
	d, _ := newAutoUpdateTestDaemon(t, "v0.3.7")
	withStubRelease(t, &cli.GitHubRelease{TagName: "v0.3.8"}, nil)
	recorder := &callbackRecorder{}
	m, cancel, root := newTestOffloadManager(t, recorder)
	defer cancel()
	d.offloads = m
	var id string
	d.runUpdateFn = func(string) (string, error) {
		job, err := m.submit(offloadOwner{IssueID: "fixture-issue", AgentID: "fixture-agent", WorkDir: root}, offloadSubmission{WorkDir: root, Command: []string{"sh", "-c", "true"}})
		if err != nil {
			t.Fatal(err)
		}
		id = job.ID
		if job.Status != "queued" || job.Attempts != 0 {
			t.Error("job started during upgrade")
		}
		return "", errors.New("fixture update failure")
	}
	d.tryAutoUpdate(context.Background())
	if id == "" || claimsPaused(t, d) {
		t.Fatal("upgrade did not run or release claims")
	}
	done := waitOffload(t, m, id, func(j *offloadJob) bool { return j.Callback.DeliveredAt != nil })
	if done.Status != "succeeded" || done.Attempts != 1 || recorder.count() != 1 {
		t.Fatal("queued job did not resume exactly once")
	}
}

func TestComputeUpdateSuccessorRecoversQueueAndCallback(t *testing.T) {
	recorder := &callbackRecorder{}
	root := t.TempDir()
	m := newOffloadManager(filepath.Join(root, "queue"), offloadTestLogger(), recorder.post)
	m.ctx = t.Context()
	if !m.tryPauseForRestart() {
		t.Fatal("could not prepare idle handoff")
	}
	submit := func() string {
		t.Helper()
		job, err := m.submit(offloadOwner{IssueID: "issue", AgentID: "agent", WorkDir: root},
			offloadSubmission{WorkDir: root, Command: []string{"sh", "-c", "true"}})
		if err != nil {
			t.Fatal(err)
		}
		if job.Status != "queued" || job.Attempts != 0 {
			t.Fatal("job bypassed restart barrier")
		}
		return job.ID
	}
	queued, cancelled := submit(), submit()
	if _, err := m.requestCancel(cancelled); err != nil {
		t.Fatal(err)
	}
	m.deliver(cancelled)
	if recorder.count() != 0 {
		t.Fatal("callback started during handoff")
	}
	next := newOffloadManager(m.root, offloadTestLogger(), recorder.post)
	if err := next.start(t.Context()); err != nil {
		t.Fatal(err)
	}
	delivered := func(j *offloadJob) bool { return j.Callback.DeliveredAt != nil }
	finished := waitOffload(t, next, queued, delivered)
	stopped := waitOffload(t, next, cancelled, delivered)
	if finished.Attempts != 1 || finished.Status != "succeeded" || stopped.Attempts != 0 || stopped.Status != "cancelled" || recorder.count() != 2 {
		t.Fatalf("unexpected handoff: queued=%s cancelled=%s callbacks=%d", finished.Status, stopped.Status, recorder.count())
	}
}
