//go:build !windows

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// runCancelServer is a stub daemon API: the wakeup WebSocket, a task status
// the test flips, and slow usage / cancel-ack endpoints so a test can show the
// slot does not wait for them.
type runCancelServer struct {
	srv         *httptest.Server
	status      atomic.Value
	conns       chan *websocket.Conn
	acked       chan time.Time
	ackReceived chan struct{}
	ackWait     time.Duration
	// ackBody is the last cancel ack's JSON body.
	ackBody atomic.Value
	// completeBody is the last completion callback's JSON body.
	completeBody atomic.Value
}

func newRunCancelServer(t *testing.T, taskID string, ackWait time.Duration) *runCancelServer {
	t.Helper()
	s := &runCancelServer{conns: make(chan *websocket.Conn, 1), acked: make(chan time.Time, 1), ackReceived: make(chan struct{}, 1), ackWait: ackWait}
	s.status.Store("running")
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/daemon/ws":
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			go func() { // drain heartbeats so the daemon's writer never blocks
				for {
					if _, _, err := conn.ReadMessage(); err != nil {
						return
					}
				}
			}()
			s.conns <- conn
		case strings.HasSuffix(r.URL.Path, "/tasks/"+taskID+"/status"):
			_, _ = w.Write([]byte(`{"status":"` + s.status.Load().(string) + `"}`))
		case strings.Contains(r.URL.Path, "/tasks/"+taskID+"/cancel"), strings.HasSuffix(r.URL.Path, "/tasks/"+taskID+"/usage"):
			if strings.Contains(r.URL.Path, "/cancel") {
				select {
				case s.ackReceived <- struct{}{}:
				default:
				}
			}
			time.Sleep(s.ackWait)
			if strings.Contains(r.URL.Path, "/cancel") {
				body, _ := io.ReadAll(r.Body)
				s.ackBody.Store(string(body))
				select {
				case s.acked <- time.Now():
				default:
				}
			}
			_, _ = w.Write([]byte(`{}`))
		case strings.HasSuffix(r.URL.Path, "/tasks/"+taskID+"/complete"):
			body, _ := io.ReadAll(r.Body)
			s.completeBody.Store(string(body))
			_, _ = w.Write([]byte(`{}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(s.srv.Close)
	return s
}

// connect starts the daemon's wakeup connection and returns the server side.
func (s *runCancelServer) connect(t *testing.T, d *Daemon, runtimeID string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		_, _ = d.runTaskWakeupConnection(ctx, []string{runtimeID}, make(chan taskWakeup, 8), make(chan struct{}))
	}()
	select {
	case conn := <-s.conns:
		return conn
	case <-time.After(5 * time.Second):
		t.Fatal("daemon never opened the wakeup websocket")
		return nil
	}
}

func sendRunCancel(t *testing.T, conn *websocket.Conn, runtimeID, taskID string) time.Time {
	t.Helper()
	frame, _ := json.Marshal(protocol.Message{
		Type: protocol.EventDaemonRunCancel,
		Payload: mustJSON(t, protocol.RunCancelPayload{
			RuntimeID: runtimeID, RunIDs: []string{taskID}, Reason: protocol.RunCancelReasonPruned,
		}),
	})
	sentAt := time.Now()
	if err := conn.WriteMessage(websocket.TextMessage, frame); err != nil {
		t.Fatalf("send run cancel: %v", err)
	}
	return sentAt
}

// TestRunCancelFrameStopsSubprocessAndFreesSlot drives the daemon half of
// proposition pruning with an injected runner: a daemon.run.cancel frame
// arrives on the real wakeup WebSocket, the task's cancellation watcher
// re-reads the (already cancelled) server status, the agent subprocess is
// terminated and the concurrency slot comes back. The cancellation poll is set
// to an hour, so only the frame can stop the run.
func TestRunCancelFrameStopsSubprocessAndFreesSlot(t *testing.T) {
	const taskID = "11111111-2222-4333-8444-555555555555"
	const runtimeID = "rt-run-cancel"
	s := newRunCancelServer(t, taskID, 0)

	d := New(Config{ServerBaseURL: s.srv.URL, WorkspacesRoot: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	d.cancelPollInterval = time.Hour
	d.runtimeIndex = map[string]Runtime{runtimeID: {ID: runtimeID, Provider: "claude"}}

	started := make(chan *exec.Cmd, 1)
	exited := make(chan error, 1)
	d.runner = taskRunnerFunc(func(runCtx context.Context, _ Task, _ string, _ int, _ *slog.Logger) (TaskResult, error) {
		cmd := exec.Command("sleep", "60")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			return TaskResult{}, err
		}
		started <- cmd
		waitErr := make(chan error, 1)
		go func() { waitErr <- cmd.Wait() }()
		select {
		case err := <-waitErr:
			exited <- err
			return TaskResult{Status: "completed"}, nil
		case <-runCtx.Done():
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
			err := <-waitErr
			exited <- err
			return TaskResult{Status: "aborted"}, nil
		}
	})
	conn := s.connect(t, d, runtimeID)

	slots := newTaskSlotSemaphore(1)
	slot := <-slots
	go func() {
		defer func() { slots <- slot }()
		d.handleTask(context.Background(), Task{ID: taskID, RuntimeID: runtimeID, IssueID: "issue-1", Agent: &AgentData{Name: "pruned-agent"}}, slot)
	}()
	var cmd *exec.Cmd
	select {
	case cmd = <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("agent subprocess never started")
	}

	s.status.Store("cancelled")
	sentAt := sendRunCancel(t, conn, runtimeID, taskID)
	select {
	case <-slots:
	case <-time.After(2 * time.Second):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		t.Fatal("slot not reclaimed within 2s of daemon.run.cancel")
	}
	elapsed := time.Since(sentAt)
	select {
	case err := <-exited:
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("subprocess exit = %v, want terminated by signal", err)
		}
	default:
		t.Fatal("slot came back while the subprocess was still running")
	}
	d.cancelSettles.Wait()
	t.Logf("daemon.run.cancel → subprocess terminated and slot reclaimed in %s", elapsed)
}

// writeStubbornClaude writes a fake claude CLI that ignores SIGTERM and forks
// a child that ignores it too, recording both PIDs in pidFile. Only a group
// SIGKILL stops it.
func writeStubbornClaude(t *testing.T, pidFile string) string {
	return writeFakeClaude(t, pidFile, false)
}

// writeFakeClaude writes a fake claude whose child ignores SIGTERM. With
// earlyLeader the leader itself exits on SIGTERM and the child holds none of
// its stdio, so the backend sees the leader reaped and stdout at EOF long
// before its grace ends and the child is SIGKILLed.
func writeFakeClaude(t *testing.T, pidFile string, earlyLeader bool) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "claude")
	leaderTrap, childIO := "trap '' TERM\n", ""
	if earlyLeader {
		leaderTrap, childIO = "trap 'exit 0' TERM\n", " </dev/null >/dev/null 2>&1"
	}
	body := "#!/bin/sh\n" +
		leaderTrap +
		"( trap '' TERM; while :; do sleep 0.05; done )" + childIO + " &\n" +
		"echo $$ $! > '" + pidFile + ".tmp'\n" +
		"mv '" + pidFile + ".tmp' '" + pidFile + "'\n" +
		"while :; do sleep 0.05; done\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

func readStubbornPIDs(t *testing.T, pidFile string) (leader, child int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		data, err := os.ReadFile(pidFile)
		if err == nil {
			fields := strings.Fields(string(data))
			if len(fields) == 2 {
				leader, _ = strconv.Atoi(fields[0])
				child, _ = strconv.Atoi(fields[1])
				return leader, child
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("fake claude never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// processGone reports whether pid has exited. A killed orphan stays a zombie
// until its new parent reaps it; it runs no code, so it counts as gone.
func processGone(pid int) bool {
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return true
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return os.IsNotExist(err)
	}
	// The state follows the parenthesised command name.
	if i := strings.LastIndexByte(string(stat), ')'); i >= 0 && i+2 < len(stat) {
		return stat[i+2] == 'Z'
	}
	return false
}

// watchGone records when every pid has exited, polling every millisecond.
func watchGone(pids ...int) <-chan time.Time {
	gone := make(chan time.Time, 1)
	go func() {
		for {
			all := true
			for _, pid := range pids {
				all = all && processGone(pid)
			}
			if all {
				gone <- time.Now()
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	return gone
}

// TestPrunedRunStopsSigtermIgnoringClaudeWithin2s runs the production runner
// and claude backend against a fake CLI whose process group ignores SIGTERM,
// with a server whose cancel ack takes 3 s. A pruned daemon.run.cancel must
// still bring the whole process group down and return the slot within 2 s;
// the ack lands afterwards.
//
// In the early-leader variant the leader exits on SIGTERM at once, so the
// backend's result is ready while the child still runs until the SIGKILL at
// the end of the grace. The slot must not come back before that child is
// gone.
func TestPrunedRunStopsSigtermIgnoringClaudeWithin2s(t *testing.T) {
	for _, tc := range []struct {
		name        string
		earlyLeader bool
	}{{"stubborn leader", false}, {"early leader", true}} {
		t.Run(tc.name, func(t *testing.T) { testPrunedRunStopsClaude(t, tc.earlyLeader) })
	}
}

func testPrunedRunStopsClaude(t *testing.T, earlyLeader bool) {
	const taskID = "22222222-3333-4444-8555-666666666666"
	const runtimeID = "rt-stubborn"
	s := newRunCancelServer(t, taskID, 3*time.Second)

	pidFile := filepath.Join(t.TempDir(), "pids")
	fake := writeFakeClaude(t, pidFile, earlyLeader)
	d := New(Config{
		ServerBaseURL:  s.srv.URL,
		WorkspacesRoot: t.TempDir(),
		Agents:         map[string]AgentEntry{"claude": {Path: fake}},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	d.executionEnvironmentCommand = nil // prepare the workdir in-process
	d.cancelPollInterval = time.Hour
	d.runtimeIndex = map[string]Runtime{runtimeID: {ID: runtimeID, Provider: "claude"}}
	conn := s.connect(t, d, runtimeID)

	slots := newTaskSlotSemaphore(1)
	slot := <-slots
	type slotRelease struct {
		at             time.Time
		aliveAtRelease bool
	}
	slotFreedAt := make(chan slotRelease, 1)
	pids := func() []int {
		data, _ := os.ReadFile(pidFile)
		var out []int
		for _, f := range strings.Fields(string(data)) {
			if pid, _ := strconv.Atoi(f); pid > 0 {
				out = append(out, pid)
			}
		}
		return out
	}
	go func() {
		defer func() {
			// Checked synchronously at release: the slot must not come
			// back while any process of the CLI's group runs.
			alive := false
			for _, pid := range pids() {
				alive = alive || !processGone(pid)
			}
			slotFreedAt <- slotRelease{at: time.Now(), aliveAtRelease: alive}
			slots <- slot
		}()
		d.handleTask(context.Background(), Task{
			ID: taskID, WorkspaceID: "ws-stubborn", RuntimeID: runtimeID, IssueID: "issue-stubborn",
			AgentID: "agent-stubborn", Agent: &AgentData{ID: "agent-stubborn", Name: "stubborn"}, AuthToken: "mat_test",
		}, slot)
	}()
	leader, child := readStubbornPIDs(t, pidFile)
	t.Cleanup(func() {
		_ = syscall.Kill(-leader, syscall.SIGKILL)
		_ = syscall.Kill(child, syscall.SIGKILL)
	})

	s.status.Store("cancelled")
	sentAt := sendRunCancel(t, conn, runtimeID, taskID)
	groupGoneAt := watchGone(leader, child)

	deadline := sentAt.Add(2 * time.Second)
	var freedAt time.Time
	select {
	case release := <-slotFreedAt:
		<-slots
		freedAt = release.at
		if release.aliveAtRelease {
			t.Fatal("slot came back while a process of the CLI's group was still running")
		}
	case <-time.After(time.Until(deadline)):
		t.Fatal("slot not reclaimed within 2s of daemon.run.cancel")
	}
	// The slot means capacity: it must not come back while the CLI still
	// runs. SIGKILL is asynchronous, so allow the kernel a moment to finish
	// the delivery the backend already made.
	var goneAt time.Time
	select {
	case goneAt = <-groupGoneAt:
	case <-time.After(100 * time.Millisecond):
		t.Fatalf("process group alive 100ms after the slot came back (leader %v, child %v)", !processGone(leader), !processGone(child))
	}
	if goneAt.After(freedAt.Add(50 * time.Millisecond)) {
		t.Fatalf("slot came back %s before the process group exited", goneAt.Sub(freedAt))
	}
	slotBack := freedAt.Sub(sentAt)
	select {
	case <-s.acked:
		t.Fatal("slot waited for the slow cancel ack")
	default:
	}
	select {
	case at := <-s.acked:
		t.Logf("cancel ack landed %s after the frame, after the slot", at.Sub(sentAt))
	case <-time.After(10 * time.Second):
		t.Fatal("cancel ack never sent")
	}
	d.cancelSettles.Wait()
	t.Logf("daemon.run.cancel → process group gone in %s, slot back in %s", goneAt.Sub(sentAt), slotBack)
}
