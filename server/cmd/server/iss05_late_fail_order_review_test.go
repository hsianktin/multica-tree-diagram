//go:build propositionreplay && !windows

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// A worktree commit error enters the runner-error /fail path. Hold that
// callback, commit a prune, and forward /fail before any prune notification.
func TestReviewFailReturnsBeforePruneNotification(t *testing.T) {
	replayFailReturnsBeforePruneNotification(t, false, false)
}

func TestReviewTruncatedFailReturnsBeforePruneNotification(t *testing.T) {
	replayFailReturnsBeforePruneNotification(t, true, false)
}

func TestReviewTruncatedFailStatusReadTransientFailure(t *testing.T) {
	replayFailReturnsBeforePruneNotification(t, true, true)
}

func replayFailReturnsBeforePruneNotification(t *testing.T, truncateAnswer, failFirstStatus bool) {
	t.Helper()
	gates := []struct {
		name  string
		build func(g *gateTree)
	}{
		{name: "OR", build: func(g *gateTree) {
			g.branch("win", "root", "OR")
			g.branchFor("lose", "root", "OR", g.backingIssue("Late fail OR loser"))
		}},
		{name: "REFUTATION", build: func(g *gateTree) {
			g.branchFor("lose", "root", "AND", g.backingIssue("Late fail REFUTATION loser"))
			g.branch("win", "root", "REFUTATION")
		}},
	}
	for _, tc := range gates {
		t.Run(tc.name, func(t *testing.T) {
			g := newGateTree(t, "Late fail "+tc.name)
			tc.build(g)

			repo := t.TempDir()
			for _, args := range [][]string{
				{"init", "-q", "-b", "main"},
				{"-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "init"},
				{"config", "commit.gpgSign", "true"},
				{"config", "gpg.program", "/bin/false"},
			} {
				if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
			}
			daemonID := "replay-late-fail-" + strings.ToLower(tc.name)
			ref, _ := json.Marshal(map[string]string{"local_path": repo, "daemon_id": daemonID, "execution_mode": "worktree"})
			g.f.Insert(t, "project_resource", testutil.Cols{
				"project_id": g.project, "workspace_id": testWorkspaceID,
				"resource_type": "local_directory", "resource_ref": string(ref),
			})
			task := g.launch("lose")

			var failPosts, usagePosts, acks, statusReads atomic.Int32
			var truncated atomic.Bool
			failHeld := make(chan struct{})
			release := make(chan struct{})
			var releaseOnce sync.Once
			releaseFail := func() { releaseOnce.Do(func() { close(release) }) }
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if failFirstStatus && truncated.Load() && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/status") {
					if statusReads.Add(1) == 1 {
						http.Error(w, "temporary status failure", http.StatusServiceUnavailable)
						return
					}
				}
				if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/usage") {
					usagePosts.Add(1)
				}
				if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/cancel-ack") {
					acks.Add(1)
				}
				if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/fail") && failPosts.Add(1) == 1 {
					close(failHeld)
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
					if truncateAnswer {
						response := httptest.NewRecorder()
						testServer.Config.Handler.ServeHTTP(response, r)
						if response.Code != http.StatusOK {
							t.Errorf("server /fail returned %d: %s", response.Code, response.Body.String())
						}
						w.Header().Set("Content-Length", fmt.Sprint(response.Body.Len()))
						w.Header().Set("Content-Type", "application/json")
						truncated.Store(true)
						w.WriteHeader(response.Code)
						_, _ = io.WriteString(w, "{")
						return
					}
				}
				testServer.Config.Handler.ServeHTTP(w, r)
			}))
			t.Cleanup(proxy.Close)
			defer releaseFail()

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
			// No WebSocket. SocketOnly defers all periodic status checks.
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
			case <-failHeld:
			case <-time.After(30 * time.Second):
				t.Fatal("daemon never posted /fail")
			}

			start := time.Now()
			g.concludeWithPruning("win", "proved", 200)
			if status, reason := taskState(t, task); status != "cancelled" || reason != "proposition_pruned" {
				t.Fatalf("run before /fail lands = %s/%s, want cancelled/proposition_pruned", status, reason)
			}
			releaseFail()
			select {
			case at := <-slotFree:
				t.Logf("%s: slot free %s after the proof and /fail release", tc.name, at.Sub(start))
				if at.Sub(start) > 2*time.Second {
					t.Fatalf("slot free %s after the proof", at.Sub(start))
				}
			case <-time.After(2 * time.Second):
				t.Fatal("slot not free 2s after the proof after /fail was released")
			}
			if status, reason := taskState(t, task); status != "cancelled" || reason != "proposition_pruned" {
				t.Fatalf("run = %s/%s before the held /fail lands, want cancelled/proposition_pruned", status, reason)
			}
			settledAt := time.Now()
			harness.WaitSettled()
			t.Logf("%s: settled %s after the slot came back; %d cancel ack(s), %d post-callback status reads", tc.name, time.Since(settledAt), acks.Load(), statusReads.Load())

			if n := failPosts.Load(); n != 1 {
				t.Fatalf("/fail posted %d times, want once", n)
			}
			if n := usagePosts.Load(); n != 1 {
				t.Fatalf("usage posted %d times, want once", n)
			}
			var status, failure string
			var storedError *string
			if err := testPool.QueryRow(context.Background(),
				`SELECT status, failure_reason, error FROM agent_task_queue WHERE id = $1`, task).Scan(&status, &failure, &storedError); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command("git", "-C", repo, "worktree", "list", "--porcelain").CombinedOutput()
			if err != nil {
				t.Fatalf("git worktree list: %v: %s", err, out)
			}
			for _, line := range strings.Split(string(out), "\n") {
				path, worktree := strings.CutPrefix(line, "worktree ")
				if !worktree || path == repo {
					continue
				}
				body, err := os.ReadFile(filepath.Join(path, "partial.txt"))
				if err != nil || strings.TrimSpace(string(body)) != "partial" {
					t.Fatalf("preserved worktree lacks partial.txt: %v: %s", err, body)
				}
				if storedError == nil || !strings.Contains(*storedError, path) {
					t.Fatalf("settle ended with %d acks and no saved recovery path for %s (row %s/%s: %v)", acks.Load(), path, status, failure, storedError)
				}
				return
			}
			t.Fatalf("no preserved worktree: %s", out)
		})
	}
}
