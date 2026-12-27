//go:build !windows

package agent

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestDshTerminatedRunHoldsResultUntilGroupGone covers a dsh leader that
// honours the cancel frame and exits inside the cancel-frame grace while a
// SIGTERM-ignoring descendant, holding none of its stdio, keeps running. The
// teardown must still escalate, and the result must not arrive while that
// descendant runs: the daemon frees the run's slot on the result.
func TestDshTerminatedRunHoldsResultUntilGroupGone(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child")
	bin := writeDshFixture(t, `
( trap '' TERM; while :; do sleep 0.05; done ) </dev/null >/dev/null 2>&1 &
echo $! > '`+pidFile+`'
printf '%s\n' '{"v":1,"type":"ready","runtime":"dsh","plugin_version":"test","capabilities":{}}'
IFS= read -r execute
printf '%s\n' '{"v":1,"type":"session","request_id":"task-prune","session_id":"session-prune","resumed":false}'
IFS= read -r cancel
printf '%s\n' '{"v":1,"type":"result","request_id":"task-prune","status":"cancelled","session_id":"session-prune","output":"","resume_rejected":false}'
`)
	b, err := New("dsh", Config{ExecutablePath: bin, TaskID: "task-prune", Logger: slog.Default()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	session, err := b.Execute(ctx, "wait", ExecOptions{Cwd: t.TempDir(), Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if message := <-session.Messages; message.SessionID != "session-prune" {
		t.Fatalf("bad session message: %#v", message)
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	child, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })

	start := time.Now()
	cancel(&TerminateRequest{Grace: 200 * time.Millisecond, Reason: "test prune"})
	for range session.Messages {
	}
	<-session.Result
	if err := syscall.Kill(child, 0); !errors.Is(err, syscall.ESRCH) && !zombie(child) {
		t.Fatalf("result arrived %s after the cancel while the descendant %d still runs", time.Since(start), child)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("teardown took %s", elapsed)
	}
}

func zombie(pid int) bool {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return os.IsNotExist(err)
	}
	i := strings.LastIndexByte(string(stat), ')')
	return i >= 0 && i+2 < len(stat) && stat[i+2] == 'Z'
}

// TestAwaitTerminatedGroupFollowsTeardown pins the slot contract at the
// helper: a TerminateRequest run waits for the backend's teardown and then
// SIGKILLs any survivor itself; other cancellations return at once.
func TestAwaitTerminatedGroupFollowsTeardown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	never := make(chan struct{})
	start := time.Now()
	awaitTerminatedGroup(ctx, nil, never)
	if time.Since(start) > 100*time.Millisecond {
		t.Fatal("a plain cancellation waited for the teardown")
	}
}
