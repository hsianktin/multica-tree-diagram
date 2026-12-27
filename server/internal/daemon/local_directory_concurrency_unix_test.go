//go:build !windows

package daemon

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// These tests drive the production handleTask with a fake Claude CLI on a real
// repository, because the promise under test spans the path mutex, the worktree
// prepare, the session gate and Finalize. The parts are covered on their own in
// local_directory_test.go and execenv/local_worktree_test.go.

type localDirRun struct {
	Status    string `json:"-"`
	Branch    string `json:"branch_name"`
	SessionID string `json:"session_id"`
	WorkDir   string `json:"work_dir"`
}

type localDirFixture struct {
	t       *testing.T
	d       *Daemon
	repo    string
	scratch string
	ref     json.RawMessage

	mu   sync.Mutex
	runs map[string]localDirRun
	// waited holds the tasks the daemon reported as waiting_local_directory.
	waited map[string]bool
}

// newLocalDirFixture's CLI records its cwd and arguments, waits up to
// `patience` for a second CLI to be running at the same time, and records
// whether it saw one. It then writes a file named after its task.
func newLocalDirFixture(t *testing.T, mode, patience string) *localDirFixture {
	t.Helper()
	f := &localDirFixture{t: t, repo: t.TempDir(), scratch: t.TempDir(), runs: map[string]localDirRun{}, waited: map[string]bool{}}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.email", "t@example.com"},
		{"config", "user.name", "t"},
		{"commit", "-q", "--allow-empty", "-m", "init"},
	} {
		f.git(args...)
	}
	f.ref, _ = json.Marshal(localDirectoryRef{LocalPath: f.repo, DaemonID: "daemon-ld", ExecutionMode: mode})

	script := filepath.Join(t.TempDir(), "claude")
	body := `#!/bin/sh
S='` + f.scratch + `'
pwd > "$S/$RUN.cwd"
printf '%s\n' "$*" > "$S/$RUN.args"
touch "$S/active-$RUN"
end=$(( $(date +%s%N) / 1000000 + ` + patience + ` ))
while [ $(( $(date +%s%N) / 1000000 )) -lt $end ]; do
  if [ "$(ls "$S" | grep -c '^active-')" -ge 2 ]; then touch "$S/$RUN.overlapped"; break; fi
  sleep 0.05
done
echo "$RUN" > "$RUN.txt"
IFS= read -r _
[ -e "$S/$RUN.overlapped" ] && sleep 0.3
rm -f "$S/active-$RUN"
printf '%s\n' '{"type":"system","session_id":"sess-'"$RUN"'"}'
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"session_id":"sess-'"$RUN"'","result":"done"}'
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		parts := strings.Split(r.URL.Path, "/")
		action := parts[len(parts)-1]
		id := parts[max(len(parts)-2, 0)]
		f.mu.Lock()
		defer f.mu.Unlock()
		switch action {
		case "status":
			_, _ = io.WriteString(w, `{"status":"running"}`)
			return
		case "wait-local-directory":
			f.waited[id] = true
		case "complete", "fail":
			raw, _ := io.ReadAll(r.Body)
			run := localDirRun{Status: action}
			_ = json.Unmarshal(raw, &run)
			if action == "fail" {
				t.Logf("task %s failed: %s", id, raw)
			}
			f.runs[id] = run
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(srv.Close)

	f.d = New(Config{
		ServerBaseURL:  srv.URL,
		WorkspacesRoot: t.TempDir(),
		DaemonID:       "daemon-ld",
		AgentTimeout:   30 * time.Second,
		Agents:         map[string]AgentEntry{"claude": {Path: script}},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	f.d.executionEnvironmentCommand = nil
	f.d.cancelPollInterval = time.Hour
	f.d.runtimeIndex = map[string]Runtime{"rt-ld": {ID: "rt-ld", Provider: "claude"}}
	return f
}

func (f *localDirFixture) git(args ...string) string {
	f.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", f.repo}, args...)...).CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f *localDirFixture) task(id, run, issue string) Task {
	return Task{
		ID: id, WorkspaceID: "ws-ld", RuntimeID: "rt-ld", IssueID: issue,
		AgentID: "agent-ld", AuthToken: "mat_test",
		Agent:            &AgentData{ID: "agent-ld", Name: "ld", CustomEnv: map[string]string{"RUN": run}},
		ProjectResources: []ProjectResourceData{{ID: "r1", ResourceType: localDirectoryResourceType, ResourceRef: f.ref}},
	}
}

// handle runs the tasks concurrently and returns their terminal reports.
func (f *localDirFixture) handle(tasks ...Task) []localDirRun {
	f.t.Helper()
	var wg sync.WaitGroup
	for i, task := range tasks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f.d.handleTask(context.Background(), task, i)
		}()
	}
	wg.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	var runs []localDirRun
	for _, task := range tasks {
		run := f.runs[task.ID]
		if run.Status != "complete" {
			f.t.Fatalf("task %s ended as %q, want complete", task.ID, run.Status)
		}
		runs = append(runs, run)
	}
	return runs
}

func (f *localDirFixture) recorded(name string) string {
	f.t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.scratch, name))
	if err != nil {
		f.t.Fatal(err)
	}
	return strings.TrimSpace(string(raw))
}

func (f *localDirFixture) overlapped(run string) bool {
	_, err := os.Stat(filepath.Join(f.scratch, run+".overlapped"))
	return err == nil
}

const (
	localDirTaskA = "11111111-1111-4111-8111-111111111111"
	localDirTaskB = "22222222-2222-4222-8222-222222222222"
	localDirTaskC = "33333333-3333-4333-8333-333333333333"
)

func TestLocalDirectoryWorktreeRunsOverlapAndResume(t *testing.T) {
	f := newLocalDirFixture(t, localDirectoryModeWorktree, "15000")
	runs := f.handle(f.task(localDirTaskA, "a", "issue-1"), f.task(localDirTaskB, "b", "issue-2"))

	if !f.overlapped("a") || !f.overlapped("b") {
		t.Fatalf("runs did not execute at the same time (a=%v b=%v)", f.overlapped("a"), f.overlapped("b"))
	}
	if f.recorded("a.cwd") == f.recorded("b.cwd") {
		t.Fatalf("both runs used %s", f.recorded("a.cwd"))
	}
	for i, name := range []string{"a", "b"} {
		if got := f.git("diff", "--name-only", "main", runs[i].Branch); got != name+".txt" {
			t.Errorf("branch %q delivers %q, want only %s.txt", runs[i].Branch, got, name)
		}
	}
	if got := f.git("status", "--porcelain"); got != "" {
		t.Errorf("shared checkout was modified:\n%s", got)
	}

	// The follow-up on issue-1 gets what the server recorded for the first run.
	followUp := f.task(localDirTaskC, "c", "issue-1")
	followUp.PriorWorkDir, followUp.PriorSessionID = runs[0].WorkDir, runs[0].SessionID
	if followUp.PriorSessionID != "sess-a" {
		t.Fatalf("first run reported session %q", followUp.PriorSessionID)
	}
	touch := filepath.Join(f.scratch, "active-none")
	if err := os.WriteFile(touch, nil, 0o644); err != nil { // no partner: do not wait for one
		t.Fatal(err)
	}
	third := f.handle(followUp)[0]
	if got, want := f.recorded("c.cwd"), f.recorded("a.cwd"); got != want {
		t.Errorf("follow-up ran in %s, want the first run's path %s", got, want)
	}
	if args := f.recorded("c.args"); !strings.Contains(args, "--resume sess-a") {
		t.Errorf("follow-up did not resume the session: %s", args)
	}
	if third.Branch == runs[0].Branch {
		t.Errorf("follow-up reused branch %q", third.Branch)
	}
	if got := f.git("worktree", "list"); strings.Contains(got, "\n") {
		t.Errorf("worktrees left behind:\n%s", got)
	}
}

func TestLocalDirectoryInPlaceRunsSerialize(t *testing.T) {
	f := newLocalDirFixture(t, localDirectoryModeInPlace, "1000")
	f.handle(f.task(localDirTaskA, "a", "issue-1"), f.task(localDirTaskB, "b", "issue-2"))

	if f.overlapped("a") || f.overlapped("b") {
		t.Fatal("two in_place runs executed in the same directory at the same time")
	}
	for _, name := range []string{"a", "b"} {
		if _, err := os.Stat(filepath.Join(f.repo, name+".txt")); err != nil {
			t.Errorf("run %s did not write in the shared directory: %v", name, err)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.waited) != 1 {
		t.Errorf("tasks reported waiting = %v, want exactly one", f.waited)
	}
}

func TestPriorLocalWorktreePath(t *testing.T) {
	root := t.TempDir()
	envRoot := filepath.Join(root, "ws", "task")
	if err := os.MkdirAll(envRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "ws", "link")); err != nil {
		t.Fatal(err)
	}
	worktree := &localDirectoryAssignment{Ref: localDirectoryRef{ExecutionMode: localDirectoryModeWorktree}}
	for _, tt := range []struct {
		name       string
		assignment *localDirectoryAssignment
		prior      string
		want       string
	}{
		{"worktree root", worktree, filepath.Join(envRoot, "worktree"), filepath.Join(envRoot, "worktree")},
		{"subdirectory of the repository", worktree, filepath.Join(envRoot, "worktree", "services", "api"), filepath.Join(envRoot, "worktree")},
		{"in_place resource", &localDirectoryAssignment{}, filepath.Join(envRoot, "worktree"), ""},
		{"no assignment", nil, filepath.Join(envRoot, "worktree"), ""},
		{"first run", worktree, "", ""},
		{"previous run was in_place", worktree, outside, ""},
		{"managed workdir", worktree, filepath.Join(envRoot, "workdir"), ""},
		{"env root reclaimed", worktree, filepath.Join(root, "ws", "gone", "worktree"), ""},
		{"symlinked env root", worktree, filepath.Join(root, "ws", "link", "worktree"), ""},
		{"escape", worktree, filepath.Join(root, "..", "x", "y", "worktree"), ""},
	} {
		if got := priorLocalWorktreePath(Task{PriorWorkDir: tt.prior}, tt.assignment, root); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
}
