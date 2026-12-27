//go:build propositionreplay && !windows

package main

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
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// TestPropositionPruneDuringCompleteKeepsBranch runs a node task in a
// local_directory worktree through the real server and the production daemon
// runner. The fake CLI writes partial.txt and exits normally, so the daemon
// finalizes the worktree into a branch and posts /complete. That callback is
// held at a proxy while the proof prunes the run. The slot must still come
// back within 2 s, usage must be sent once, and once everything settles the
// cancelled row must name the branch, which must hold partial.txt.
//
//	go test -race -tags propositionreplay ./cmd/server -run '^TestPropositionPruneDuringCompleteKeepsBranch$' -v -count=1
func TestPropositionPruneDuringCompleteKeepsBranch(t *testing.T) {
	gates := []struct {
		name  string
		build func(g *gateTree)
	}{
		{name: "OR", build: func(g *gateTree) {
			g.branch("win", "root", "OR")
			g.branchFor("lose", "root", "OR", g.backingIssue("Late complete OR loser"))
		}},
		{name: "REFUTATION", build: func(g *gateTree) {
			g.branchFor("lose", "root", "AND", g.backingIssue("Late complete REFUTATION loser"))
			g.branch("win", "root", "REFUTATION")
		}},
	}
	// released: the held /complete reaches the server after the prune.
	// past_deadline: it never does; the detached settle's deadline stops it,
	// and the cancel ack must still carry the branch.
	for _, hold := range []string{"released", "past_deadline"} {
		for _, tc := range gates {
			t.Run(hold+"/"+tc.name, func(t *testing.T) {
				if hold == "past_deadline" {
					t.Cleanup(daemon.SetDetachedSettleTimeout(300 * time.Millisecond))
				}
				g := newGateTree(t, "Late complete "+tc.name)
				tc.build(g)

				repo := t.TempDir()
				for _, args := range [][]string{
					{"init", "-q", "-b", "main"},
					{"-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "init"},
				} {
					if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
						t.Fatalf("git %v: %v\n%s", args, err, out)
					}
				}
				daemonID := "replay-late-complete-" + strings.ToLower(tc.name)
				ref, _ := json.Marshal(map[string]string{"local_path": repo, "daemon_id": daemonID, "execution_mode": "worktree"})
				g.f.Insert(t, "project_resource", testutil.Cols{
					"project_id": g.project, "workspace_id": testWorkspaceID,
					"resource_type": "local_directory", "resource_ref": string(ref),
				})
				task := g.launch("lose")

				var completes, usagePosts, acks atomic.Int32
				completeHeld := make(chan struct{})
				release := make(chan struct{})
				proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/usage") {
						usagePosts.Add(1)
					}
					if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/cancel-ack") {
						acks.Add(1)
					}
					if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/complete") && completes.Add(1) == 1 {
						close(completeHeld)
						select {
						case <-release:
						case <-r.Context().Done():
							return
						}
					}
					testServer.Config.Handler.ServeHTTP(w, r)
				}))
				t.Cleanup(proxy.Close)

				script := filepath.Join(t.TempDir(), "claude")
				body := "#!/bin/sh\n" +
					// Take the prompt before exiting: a script that exits first
					// fails the daemon's stdin write, and the run then fails
					// before it reaches the terminal callback under test.
					"IFS= read -r _ || true\n" +
					"echo partial > partial.txt\n" +
					"echo '" + `{"type":"assistant","message":{"role":"assistant","model":"claude-replay","content":[{"type":"text","text":"partial response"}],"usage":{"input_tokens":3,"output_tokens":2}}}` + "'\n" +
					"echo '" + `{"type":"result","subtype":"success","result":"done","usage":{"input_tokens":3,"output_tokens":2}}` + "'\n"
				if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
				harness := daemon.NewReplayHarness(proxy.URL, testToken, t.TempDir(), g.runtime, "claude",
					map[string]daemon.AgentEntry{"claude": {Path: script}},
					daemon.ReplayOptions{SocketOnly: true, DaemonID: daemonID},
					slog.New(slog.NewTextHandler(io.Discard, nil)))
				ctx, cancel := context.WithCancel(context.Background())
				t.Cleanup(cancel)
				harness.ConnectWakeup(ctx)
				claimed, err := harness.Claim(ctx)
				if err != nil {
					t.Fatalf("claim: %v", err)
				}
				if claimed.ID != task {
					t.Fatalf("claimed %s, want %s", claimed.ID, task)
				}
				slotFree := make(chan time.Time, 1)
				go func() { slotFree <- harness.Run(ctx, claimed) }()
				select {
				case <-completeHeld:
				case <-time.After(30 * time.Second):
					t.Fatal("daemon never posted /complete")
				}
				// The wakeup socket registers asynchronously.
				time.Sleep(300 * time.Millisecond)

				start := time.Now()
				g.concludeWithPruning("win", "proved", 200)
				select {
				case at := <-slotFree:
					t.Logf("%s: slot free %s after the proof with /complete held", tc.name, at.Sub(start))
					if at.Sub(start) > 2*time.Second {
						t.Fatalf("slot free %s after the proof", at.Sub(start))
					}
				case <-time.After(2 * time.Second):
					t.Fatal("slot not free 2s after the proof while /complete was held")
				}
				if status, reason := taskState(t, task); status != "cancelled" || reason != "proposition_pruned" {
					t.Fatalf("run = %s/%s before the held /complete lands, want cancelled/proposition_pruned", status, reason)
				}
				if hold == "released" {
					close(release)
				}
				settledAt := time.Now()
				harness.WaitSettled()
				t.Logf("%s/%s: settled %s after the slot came back; %d cancel ack(s)", hold, tc.name, time.Since(settledAt), acks.Load())
				if hold == "past_deadline" {
					close(release)
					if acks.Load() == 0 {
						t.Fatal("settle ended with /complete held past its deadline and no cancel ack")
					}
				}

				if n := completes.Load(); n != 1 {
					t.Fatalf("/complete posted %d times, want once", n)
				}
				if n := usagePosts.Load(); n != 1 {
					t.Fatalf("usage posted %d times, want once", n)
				}
				var branch, durable *string
				var status string
				if err := testPool.QueryRow(context.Background(),
					`SELECT status, branch_name, durable_work_dir FROM agent_task_queue WHERE id = $1`, task).Scan(&status, &branch, &durable); err != nil {
					t.Fatal(err)
				}
				if status != "cancelled" || branch == nil || *branch == "" {
					t.Fatalf("persisted row: status %s, branch %v, durable %v; want the cancelled row to name the finalized branch", status, branch, durable)
				}
				out, err := exec.Command("git", "-C", repo, "show", *branch+":partial.txt").CombinedOutput()
				if err != nil || strings.TrimSpace(string(out)) != "partial" {
					t.Fatalf("branch %s does not hold partial.txt: %v\n%s", *branch, err, out)
				}
				durableNote := "none"
				if durable != nil {
					durableNote = *durable
				}
				t.Logf("%s/%s: persisted branch %s holds partial.txt; durable_work_dir %s", hold, tc.name, *branch, durableNote)
			})
		}
	}
}
