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

func TestReviewDshPruneWhileInitialPromptBlocks(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "leader")
	bin := writeDshFixture(t, `
echo $$ > '`+pidFile+`'
while :; do sleep 0.05; done
`)
	b, err := New("dsh", Config{ExecutablePath: bin, TaskID: "task-prune", Logger: slog.Default()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	cwd := t.TempDir()
	done := make(chan struct{})
	go func() {
		defer close(done)
		session, err := b.Execute(ctx, strings.Repeat("x", 1<<20), ExecOptions{Cwd: cwd, Timeout: 15 * time.Second})
		if err == nil {
			for range session.Messages {
			}
			<-session.Result
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	var pid int
	for pid == 0 {
		if data, err := os.ReadFile(pidFile); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		}
		if time.Now().After(deadline) {
			t.Fatal("DSH fixture did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Cleanup(func() {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		<-done
	})
	cancel(&TerminateRequest{Grace: 500 * time.Millisecond, Reason: "pruned"})
	select {
	case <-done:
		if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) && !zombie(pid) {
			t.Fatal("DSH fixture was still alive after returning")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("DSH Execute still blocked after 2s, leader alive=%t", syscall.Kill(pid, 0) == nil && !zombie(pid))
	}
}
