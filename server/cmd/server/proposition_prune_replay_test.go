//go:build propositionreplay && !windows

package main

// The proposition prune replay: one proof request against the real server
// prunes a branch whose run is a SIGTERM-ignoring fake claude CLI, claimed
// through the production claim endpoint and driven by the production daemon
// runner. It measures, from that request, when the CLI's process group is
// gone and when the daemon's slot is free, and requires both within 2 s.
//
// The run is launched through the production node-run launcher
// (POST /api/projects/{id}/nodes/{nodeId}/runs), and the claim must carry the
// node_id the launcher bound it to.
//
// Two modes run for each of OR and REFUTATION, each with three faults:
//
//   - none: the fake CLI and its child ignore SIGTERM.
//   - early leader: the CLI exits on SIGTERM at once and its SIGTERM-ignoring
//     child holds none of its stdio, so the backend's result is ready long
//     before the child is SIGKILLed. The slot must wait for the child.
//   - slow status: the first status read the daemon issues after the proof
//     answers only after 2.5 s, longer than the whole budget.
//
// The modes:
//
//   - connected: the daemon's wakeup socket is open and every status poll is
//     an hour, so only daemon.run.cancel can stop the run. The canvas socket
//     must carry the pruned node, and with MULTICA_REPLAY_WEB_URL set an open
//     browser must grey the pruned card.
//   - wakeup lost: no wakeup socket and the production poll intervals, so
//     only the daemon's own status poll of the bound run can recover the
//     prune and apply the bounded teardown.
//
//	go test -tags propositionreplay ./cmd/server -run TestPropositionPruneReplay -v -count=1
//
// One case: -run '^TestPropositionPruneReplay$/^connected$/^OR$/^slow_status$'.
//
// The browser check needs this server on a fixed address and a web dev server
// proxying to it:
//
//	MULTICA_TEST_SERVER_ADDR=127.0.0.1:18080 CORS_ALLOWED_ORIGINS=http://localhost:13000 \
//	MULTICA_REPLAY_WEB_URL=http://localhost:13000 go test -tags propositionreplay ...
//
// with the web app started as REMOTE_API_URL=http://127.0.0.1:18080
// NEXT_PUBLIC_WS_URL=ws://127.0.0.1:18080/ws pnpm --filter @multica/web exec next dev -p 13000.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func replayStubbornClaude(t *testing.T, pidFile string, earlyLeader, emitText, finishes bool) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "claude")
	leaderTrap, childIO := "trap '' TERM\n", ""
	if earlyLeader {
		leaderTrap, childIO = "trap 'exit 0' TERM\n", " </dev/null >/dev/null 2>&1"
	}
	var output string
	if emitText {
		output = "echo '" + `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"partial response"}]}}` + "'\n"
	}
	body := "#!/bin/sh\n" +
		leaderTrap + output +
		"( trap '' TERM; while :; do sleep 0.05; done )" + childIO + " &\n" +
		"echo $$ $! > '" + pidFile + ".tmp'\n" +
		"mv '" + pidFile + ".tmp' '" + pidFile + "'\n" +
		"while :; do sleep 0.05; done\n"
	if finishes {
		// Emits and exits only once the test creates pidFile.go, so the
		// transcript is in flight when the proof lands, however long the
		// sockets and browser take to open.
		body = "#!/bin/sh\n" +
			"echo $$ $$ > '" + pidFile + ".tmp'\n" +
			"mv '" + pidFile + ".tmp' '" + pidFile + "'\n" +
			"while [ ! -e '" + pidFile + ".go' ]; do sleep 0.02; done\n" +
			output
	}
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

func replayPIDs(t *testing.T, pidFile string) (int, int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		if data, err := os.ReadFile(pidFile); err == nil {
			if f := strings.Fields(string(data)); len(f) == 2 {
				a, _ := strconv.Atoi(f[0])
				b, _ := strconv.Atoi(f[1])
				return a, b
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("fake claude never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// replayGone treats a zombie as exited: it runs no code.
func replayGone(pid int) bool {
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return true
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return os.IsNotExist(err)
	}
	if i := strings.LastIndexByte(string(stat), ')'); i >= 0 && i+2 < len(stat) {
		return stat[i+2] == 'Z'
	}
	return false
}

// replayBrowser is the browser probe for one replay: a headless Chromium on
// the project's Tree tab, reporting when the pruned card greys.
type replayBrowser struct {
	lines chan string
}

func openReplayBrowser(t *testing.T, webURL, project, node string) *replayBrowser {
	t.Helper()
	probe, err := filepath.Abs(filepath.Join("testdata", "prune_browser_probe.mjs"))
	if err != nil {
		t.Fatal(err)
	}
	// The web app routes a user who has not finished onboarding away from
	// the project page; the fixture user is temporary, so mark it as e2e does.
	if _, err := testPool.Exec(context.Background(), `
		UPDATE "user" SET onboarded_at = COALESCE(onboarded_at, now()),
			onboarding_questionnaire = COALESCE(onboarding_questionnaire, '{}'::jsonb)
				|| '{"source":["friends_colleagues"],"source_other":null,"source_skipped":false}'::jsonb
		WHERE id = $1`, testUserID); err != nil {
		t.Fatalf("mark fixture user onboarded: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, "node", probe,
		strings.TrimRight(webURL, "/")+"/"+integrationTestWorkspaceSlug+"/projects/"+project, testToken, node)
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start browser probe: %v", err)
	}
	t.Cleanup(func() { cancel(); _ = cmd.Wait() })
	b := &replayBrowser{lines: make(chan string, 4)}
	go func() {
		defer close(b.lines)
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			b.lines <- scanner.Text()
		}
	}()
	return b
}

func (b *replayBrowser) await(t *testing.T, prefix string, timeout time.Duration) []string {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case line, ok := <-b.lines:
			if !ok {
				t.Fatalf("browser probe exited before %s", prefix)
			}
			if f := strings.Fields(line); len(f) > 0 && f[0] == prefix {
				return f[1:]
			}
		case <-timer.C:
			t.Fatalf("browser probe: no %s within %s", prefix, timeout)
		}
	}
}

// epochMillis converts a browser performance.timeOrigin+now() reading.
func epochMillis(t *testing.T, s string) time.Time {
	t.Helper()
	ms, err := strconv.ParseFloat(s, 64)
	if err != nil {
		t.Fatalf("browser timestamp %q: %v", s, err)
	}
	whole, frac := math.Modf(ms)
	return time.UnixMilli(int64(whole)).Add(time.Duration(frac * float64(time.Millisecond)))
}

func TestPropositionPruneReplay(t *testing.T) {
	gates := []struct {
		name     string
		build    func(g *gateTree)
		winner   string
		loser    string
		wantRoot string
	}{
		{
			name: "OR",
			build: func(g *gateTree) {
				g.branch("win", "root", "OR")
				g.branchFor("lose", "root", "OR", g.backingIssue("Prune replay OR loser"))
			},
			winner: "win", loser: "lose", wantRoot: "proved",
		},
		{
			name: "REFUTATION",
			build: func(g *gateTree) {
				g.branchFor("lose", "root", "AND", g.backingIssue("Prune replay REFUTATION loser"))
				g.branch("win", "root", "REFUTATION")
			},
			winner: "win", loser: "lose", wantRoot: "refuted",
		},
	}
	webURL := os.Getenv("MULTICA_REPLAY_WEB_URL")
	for _, mode := range []string{"connected", "wakeup lost"} {
		for _, tc := range gates {
			for _, fault := range []string{"none", "early leader", "slow status", "slow transcript", "late prune during transcript"} {
				t.Run(mode+"/"+tc.name+"/"+fault, func(t *testing.T) {
					connected := mode == "connected"
					latePrune := fault == "late prune during transcript"
					slowTranscript := fault == "slow transcript" || latePrune
					g := newGateTree(t, "Prune replay "+mode+" "+tc.name+" "+fault)
					tc.build(g)
					task := g.launch(tc.loser)

					// slow status: once armed at the proof, the daemon's next
					// status read stalls for longer than the whole budget.
					serverURL := testServer.URL
					var stallArmed, stalled atomic.Bool
					// slow transcript: the daemon's cancel ack must still
					// follow the transcript, so record the order they land.
					var transcriptPosted, ackBeforeTranscript atomic.Bool
					transcriptStarted := make(chan struct{})
					if fault == "slow status" || slowTranscript {
						proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
							providerTranscript := false
							if slowTranscript && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages") {
								// Startup consensus audit messages precede the fake provider.
								// Only stall and order against the provider transcript.
								body, err := io.ReadAll(r.Body)
								if err != nil {
									http.Error(w, "read transcript body", http.StatusBadRequest)
									return
								}
								r.Body = io.NopCloser(bytes.NewReader(body))
								var payload struct {
									Messages []daemon.TaskMessageData `json:"messages"`
								}
								if err := json.Unmarshal(body, &payload); err != nil {
									http.Error(w, "decode transcript body", http.StatusBadRequest)
									return
								}
								providerTranscript = slices.ContainsFunc(payload.Messages, func(message daemon.TaskMessageData) bool {
									return message.Type == "text" && strings.Contains(message.Content, "partial response")
								})
							}
							if providerTranscript && stalled.CompareAndSwap(false, true) {
								close(transcriptStarted)
								select {
								case <-time.After(2500 * time.Millisecond):
								case <-r.Context().Done():
									return
								}
							}
							if fault == "slow status" && strings.HasPrefix(r.URL.Path, "/api/daemon/tasks/") && strings.HasSuffix(r.URL.Path, "/status") &&
								stallArmed.Load() && stalled.CompareAndSwap(false, true) {
								select {
								case <-time.After(2500 * time.Millisecond):
								case <-r.Context().Done():
									return
								}
							}
							if strings.HasSuffix(r.URL.Path, "/cancel-ack") && !transcriptPosted.Load() {
								ackBeforeTranscript.Store(true)
							}
							testServer.Config.Handler.ServeHTTP(w, r)
							if providerTranscript {
								transcriptPosted.Store(true)
							}
						}))
						t.Cleanup(proxy.Close)
						serverURL = proxy.URL
					}

					pidFile := filepath.Join(t.TempDir(), "pids")
					harness := daemon.NewReplayHarness(serverURL, testToken, t.TempDir(), g.runtime, "claude",
						map[string]daemon.AgentEntry{"claude": {Path: replayStubbornClaude(t, pidFile, fault == "early leader", slowTranscript, latePrune)}},
						daemon.ReplayOptions{SocketOnly: connected},
						slog.New(slog.NewTextHandler(io.Discard, nil)))
					if !connected {
						// Production cancellation settings: nothing overridden.
						unbound, bound := harness.CancelPollIntervals()
						if unbound != 5*time.Second || bound != 400*time.Millisecond {
							t.Fatalf("poll intervals = %s unbound / %s bound, want the production 5s / 400ms", unbound, bound)
						}
					}
					ctx, cancel := context.WithCancel(context.Background())
					t.Cleanup(cancel)
					if connected {
						harness.ConnectWakeup(ctx)
					}

					claimed, err := harness.Claim(ctx)
					if err != nil {
						t.Fatalf("claim: %v", err)
					}
					if claimed.ID != task || claimed.NodeID != g.ids[tc.loser] {
						t.Fatalf("claimed task %s bound to %q, want %s bound to %s", claimed.ID, claimed.NodeID, task, g.ids[tc.loser])
					}

					type slotRelease struct {
						at             time.Time
						aliveAtRelease bool
					}
					slotFree := make(chan slotRelease, 1)
					go func() {
						at := harness.Run(ctx, claimed)
						// Checked synchronously at release: the slot must not
						// come back while any process of the CLI's group runs.
						alive := false
						if data, err := os.ReadFile(pidFile); err == nil {
							for _, f := range strings.Fields(string(data)) {
								if pid, _ := strconv.Atoi(f); pid > 0 && !replayGone(pid) {
									alive = true
								}
							}
						}
						slotFree <- slotRelease{at: at, aliveAtRelease: alive}
					}()
					leader, child := replayPIDs(t, pidFile)
					t.Cleanup(func() {
						_ = syscall.Kill(-leader, syscall.SIGKILL)
						_ = syscall.Kill(child, syscall.SIGKILL)
					})
					if status, _ := taskState(t, task); status != "running" {
						t.Fatalf("run = %s before the proof, want running", status)
					}
					web := connectPropositionWS(t, testWorkspaceID)
					var browser *replayBrowser
					if connected && webURL != "" {
						browser = openReplayBrowser(t, webURL, g.project, g.ids[tc.loser])
						browser.await(t, "READY", 3*time.Minute)
					}
					// The sockets register asynchronously; give them a moment so
					// the replay measures delivery, not connection setup.
					time.Sleep(300 * time.Millisecond)
					if latePrune {
						if err := os.WriteFile(pidFile+".go", nil, 0o644); err != nil {
							t.Fatal(err)
						}
					}
					if slowTranscript {
						select {
						case <-transcriptStarted:
						case <-time.After(5 * time.Second):
							t.Fatal("daemon did not start sending the transcript")
						}
					}

					if latePrune {
						exitDeadline := time.Now().Add(time.Second)
						for !replayGone(leader) {
							if time.Now().After(exitDeadline) {
								t.Fatal("fake CLI did not exit while its transcript was held")
							}
							time.Sleep(10 * time.Millisecond)
						}
						// Let executeAndDrain receive the successful result while
						// the transcript POST is blocked, before requesting prune.
						time.Sleep(100 * time.Millisecond)
					}

					start := time.Now()
					budget := start.Add(2 * time.Second)
					gone := make(chan time.Time, 1)
					go func() {
						for !(replayGone(leader) && replayGone(child)) {
							time.Sleep(time.Millisecond)
						}
						gone <- time.Now()
					}()
					stallArmed.Store(true)
					g.concludeWithPruning(tc.winner, "proved", 200)
					proofReturned := time.Since(start)

					var greyed time.Duration
					awaitFrame(t, web, budget, "pruned canvas node", func(f wsFrame) bool {
						if f.Type != protocol.EventTreeNodeUpdated {
							return false
						}
						var p struct {
							NodeID string `json:"node_id"`
							Status string `json:"status"`
						}
						_ = json.Unmarshal(f.Payload, &p)
						if p.NodeID == g.ids[tc.loser] && p.Status == "pruned" {
							greyed = time.Since(start)
							return true
						}
						return false
					})
					var goneAt time.Time
					select {
					case goneAt = <-gone:
					case <-time.After(time.Until(budget)):
						t.Fatalf("process group alive 2s after the proof (leader %v, child %v)", !replayGone(leader), !replayGone(child))
					}
					var free slotRelease
					select {
					case free = <-slotFree:
					case <-time.After(time.Until(budget)):
						t.Fatalf("slot not free 2s after proof (CLI group gone in %s)", goneAt.Sub(start))
					}
					if free.aliveAtRelease {
						t.Fatal("slot came back while a process of the CLI's group was still running")
					}
					browserNote := ""
					if browser != nil {
						f := browser.await(t, "GREYED", 2*time.Second)
						if len(f) < 3 || f[2] != "pruned" {
							t.Fatalf("browser GREYED line %v, want the card data-status pruned", f)
						}
						dom, paint := epochMillis(t, f[0]).Sub(start), epochMillis(t, f[1]).Sub(start)
						if paint > 2*time.Second {
							t.Fatalf("browser greyed the card %s after the proof, want within 2s", paint)
						}
						browserNote = ", browser card greyed " + dom.Round(100*time.Microsecond).String() +
							" (painted " + paint.Round(100*time.Microsecond).String() + ")"
					}
					harness.WaitSettled()
					g.expect(map[string]string{tc.winner: "proved", tc.loser: "pruned", "root": tc.wantRoot})
					if status, reason := taskState(t, task); status != "cancelled" || reason != "proposition_pruned" {
						t.Fatalf("run = %s/%s, want cancelled/proposition_pruned", status, reason)
					}
					if slowTranscript {
						var text int
						if err := testPool.QueryRow(context.Background(),
							`SELECT count(*) FROM task_message WHERE task_id = $1 AND type = 'text' AND content LIKE '%partial response%'`,
							task).Scan(&text); err != nil {
							t.Fatal(err)
						}
						if text == 0 {
							t.Fatal("the pruned run's transcript was not persisted")
						}
						if ackBeforeTranscript.Load() {
							t.Fatal("cancel ack reached the server before the transcript")
						}
					}
					stallNote := ""
					if fault == "slow status" {
						stallNote = fmt.Sprintf(", status read stalled: %v", stalled.Load())
					}
					t.Logf("%s %s fault=%s: proof returned %s, canvas event %s%s, process group gone %s, slot free %s (group already gone at release)%s",
						mode, tc.name, fault, proofReturned, greyed, browserNote, goneAt.Sub(start), free.at.Sub(start), stallNote)
				})
			}
		}
	}
}
