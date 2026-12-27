package daemon

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

func TestManagerIdleCompactWindow(t *testing.T) {
	var q idleManagerCompactions
	start := time.Now()
	one := Task{ID: "first", WorkspaceID: "workspace", IssueID: "one", AgentID: "manager"}
	two := one
	two.IssueID, two.ID = "two", "second"
	q.claim(one)
	q.claim(two)
	const window = 10 * time.Minute
	q.schedule(managerCompactCandidate{owner: one, due: start.Add(window)})
	q.schedule(managerCompactCandidate{owner: two, due: start.Add(2 * window)})
	q.schedule(managerCompactCandidate{owner: one, due: start.Add(window), opts: agent.ExecOptions{ResumeSessionID: "current"}})
	if _, ok := q.take(start.Add(window - time.Millisecond)); ok {
		t.Fatal("eligible before the configured idle window")
	}
	candidate, ok := q.take(start.Add(window))
	if !ok || candidate.opts.ResumeSessionID != "current" {
		t.Fatalf("candidate after idle window: %+v, %t", candidate, ok)
	}
	if _, ok := q.take(start.Add(window)); ok {
		t.Fatal("duplicate scheduling or another session's window expired early")
	}
	successor := two
	successor.ID = "successor"
	q.claim(successor)
	// The completion response of the previous run arrived after the claim.
	q.schedule(managerCompactCandidate{owner: two, due: start.Add(2 * window)})
	q.finish(two)
	if _, ok := q.take(start.Add(2 * window)); ok {
		t.Fatal("a candidate survived or was restored after a successor claim")
	}
	q.schedule(managerCompactCandidate{owner: successor, due: start.Add(3 * window)})
	q.finish(successor)
	if candidate, ok := q.take(start.Add(3 * window)); !ok || candidate.owner.ID != successor.ID {
		t.Fatal("the late finish cleared the successor's ownership")
	}
}

type testManagerCompactor struct {
	started  chan string
	finished chan struct{}
}

func (c testManagerCompactor) CompactSession(ctx context.Context, opts agent.ExecOptions) (agent.Result, error) {
	c.started <- opts.ResumeSessionID
	<-ctx.Done()
	close(c.finished)
	return agent.Result{}, ctx.Err()
}

func TestManagerIdleCompactYieldsToBatchClaim(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	root := t.TempDir()
	compactor := testManagerCompactor{started: make(chan string, 1), finished: make(chan struct{})}
	var queued atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/daemon/tasks/claim" {
			if queued.CompareAndSwap(true, false) {
				_, _ = io.WriteString(w, `{"tasks":[{"id":"successor","workspace_id":"ws","issue_id":"issue","agent_id":"manager","runtime_id":"rt","prior_session_id":"thread"}]}`)
			} else {
				_, _ = io.WriteString(w, `{"tasks":[]}`)
			}
			return
		}
		if r.URL.Path == "/api/daemon/tasks/earlier/complete" {
			_, _ = io.WriteString(w, `{"status":"completed"}`)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	d := New(Config{
		ServerBaseURL: srv.URL, WorkspacesRoot: root, PollInterval: time.Hour,
		MaxConcurrentTasks: 1, ManagerIdleCompactAfter: time.Minute,
	}, log)
	d.workspaces["ws"] = &workspaceState{workspaceID: "ws", runtimeIDs: []string{"rt"}}
	d.runtimeIndex["rt"] = Runtime{ID: "rt", Provider: "codex"}
	d.cancelPollInterval = time.Hour

	owner := Task{ID: "earlier", WorkspaceID: "ws", IssueID: "issue", AgentID: "manager", PriorWorkDir: filepath.Join(root, "ws", "earlier", "workdir")}
	writeLeaderManagedEnvProvenance(t, owner.PriorWorkDir, owner.WorkspaceID, owner.IssueID, owner.AgentID)
	writeLeaderTaskMarker(t, owner.PriorWorkDir, owner.AgentID, owner.IssueID)
	home := filepath.Join(filepath.Dir(owner.PriorWorkDir), "codex-home")
	if err := os.MkdirAll(filepath.Join(home, "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "sessions", "rollout-test-thread.jsonl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d.managerIdleCompaction.claim(owner)
	d.reportTaskResult(t.Context(), "earlier", TaskResult{
		Status: "completed", SessionID: "thread",
		idleCompact: &managerCompactCandidate{
			owner: owner, opts: agent.ExecOptions{Cwd: owner.PriorWorkDir, ResumeSessionID: "thread"},
			due: time.Now().Add(-time.Second), codexHome: home, compactor: compactor,
		},
	}, log)
	resumed := make(chan string, 1)
	d.runner = taskRunnerFunc(func(ctx context.Context, task Task, provider string, slot int, log *slog.Logger) (TaskResult, error) {
		select {
		case <-compactor.finished:
			resumed <- task.PriorSessionID
		default:
			resumed <- "started before compaction stopped"
		}
		return TaskResult{Status: "completed"}, nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	var taskWG sync.WaitGroup
	wakeup := make(chan struct{}, 1)
	pollerDone := make(chan struct{})
	go func() {
		defer close(pollerDone)
		d.runBatchPoller(ctx, ctx, newTaskSlotSemaphore(1), wakeup, &taskWG)
	}()
	defer func() {
		cancel()
		<-pollerDone
		taskWG.Wait()
	}()
	select {
	case id := <-compactor.started:
		if id != "thread" {
			t.Fatalf("compacted %q", id)
		}
	case <-ctx.Done():
		t.Fatal("empty claim did not allow idle compaction")
	}
	queued.Store(true)
	signalPollerWakeup(wakeup)
	select {
	case id := <-resumed:
		if id != "thread" {
			t.Fatalf("message did not resume original thread after cleanup: %q", id)
		}
	case <-ctx.Done():
		t.Fatal("queued message did not preempt compact")
	}
}

func TestManagerIdleCompactUnsupportedBackend(t *testing.T) {
	task := Task{IssueID: "issue", ProjectManager: &ProjectManagerData{ProjectID: "project"}}
	if newManagerCompact(task, nil, agent.ExecOptions{}, "codex-home", "thread", time.Now()) != nil {
		t.Fatal("scheduled compaction for backend without native compact")
	}
}

func TestManagerIdleCompactConfig(t *testing.T) {
	stageFakeAgent(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", filepath.Join(t.TempDir(), "missing-shell"))
	overrides := Overrides{ServerURL: "http://localhost:0", WorkspacesRoot: t.TempDir()}
	for _, tc := range []struct {
		value string
		want  time.Duration
	}{
		{value: "", want: 0},
		{value: "0", want: 0},
		{value: "15m", want: 15 * time.Minute},
	} {
		t.Setenv("MULTICA_MANAGER_IDLE_COMPACT_AFTER", tc.value)
		cfg, err := LoadConfig(overrides)
		if err != nil || cfg.ManagerIdleCompactAfter != tc.want {
			t.Fatalf("window %q: got %v, %v, want %v", tc.value, cfg.ManagerIdleCompactAfter, err, tc.want)
		}
	}
	t.Setenv("MULTICA_MANAGER_IDLE_COMPACT_AFTER", "-1s")
	if _, err := LoadConfig(overrides); err == nil {
		t.Fatal("negative idle window was accepted")
	}
}
