package agent

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The fake CLIs below replay the interrupt protocol probed against the real
// Claude Code CLI (DEMO1-383): an interrupt control_request ends the turn with
// an error_during_execution result, and a user frame queued behind it starts a
// new turn that ends with its own result.

const claudeInterruptedResult = `{"type":"result","subtype":"error_during_execution","is_error":true,"terminal_reason":"aborted_tools","session_id":"sess-int"}`

func startFakeClaude(t *testing.T, script string) *Session {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}
	fakePath := filepath.Join(t.TempDir(), "claude")
	writeTestExecutable(t, fakePath, []byte(script))
	backend, err := New("claude", Config{
		ExecutablePath: fakePath,
		Env:            map[string]string{"IS_SANDBOX": "1"},
		Logger:         slog.Default(),
	})
	if err != nil {
		t.Fatalf("new claude backend: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	session, err := backend.Execute(ctx, "prompt", ExecOptions{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if session.Interrupt == nil {
		t.Fatal("claude session has no Interrupt")
	}
	// The prompt is written asynchronously; wait until the fake has read it
	// and announced the session so the interrupt lands mid-turn.
	for msg := range session.Messages {
		if msg.Type == MessageStatus && msg.Status == "running" {
			break
		}
	}
	return session
}

func waitClaudeResult(t *testing.T, session *Session) Result {
	t.Helper()
	select {
	case result, ok := <-session.Result:
		if !ok {
			t.Fatal("result channel closed without a value")
		}
		return result
	case <-time.After(12 * time.Second):
		t.Fatal("timeout waiting for result")
		return Result{}
	}
}

func TestClaudeInterruptStopCompletesRun(t *testing.T) {
	t.Parallel()
	script := "#!/bin/sh\n" +
		"IFS= read -r _\n" +
		`echo '{"type":"system","subtype":"init","session_id":"sess-int"}'` + "\n" +
		"IFS= read -r l1\n" +
		`case "$l1" in *'"subtype":"interrupt"'*) ;; *) exit 3;; esac` + "\n" +
		`echo '{"type":"control_response","response":{"subtype":"success"}}'` + "\n" +
		"echo '" + claudeInterruptedResult + "'\n" +
		"cat >/dev/null\n"
	session := startFakeClaude(t, script)
	go func() {
		for range session.Messages {
		}
	}()
	if err := session.Interrupt(context.Background(), ""); err != nil {
		t.Fatalf("interrupt: %v", err)
	}
	result := waitClaudeResult(t, session)
	if result.Status != "completed" || result.Output != UserStoppedOutput || result.Error != "" {
		t.Fatalf("result = %+v, want completed with %q", result, UserStoppedOutput)
	}
	if result.SessionID != "sess-int" {
		t.Fatalf("session id = %q, want sess-int (the session must stay resumable)", result.SessionID)
	}
	if err := session.Interrupt(context.Background(), ""); !errors.Is(err, ErrSteerClosed) {
		t.Fatalf("interrupt after the run ended: err = %v, want ErrSteerClosed", err)
	}
}

func TestClaudeInterruptRedirectContinuesSameSession(t *testing.T) {
	t.Parallel()
	// After the interrupted result the fake reads the follow-up, says
	// "waiting", and needs one more stdin frame (a Steer from the test) before
	// its final result. If the interrupted result had closed stdin, that Steer
	// would fail.
	script := "#!/bin/sh\n" +
		"IFS= read -r _\n" +
		`echo '{"type":"system","subtype":"init","session_id":"sess-int"}'` + "\n" +
		"IFS= read -r l1\n" +
		`case "$l1" in *'"subtype":"interrupt"'*) ;; *) exit 3;; esac` + "\n" +
		"echo '" + claudeInterruptedResult + "'\n" +
		"IFS= read -r l2\n" +
		`case "$l2" in *'do Y instead'*) ;; *) exit 4;; esac` + "\n" +
		`echo '{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"waiting"}]}}'` + "\n" +
		"IFS= read -r l3\n" +
		`case "$l3" in *'one more thing'*) ;; *) exit 5;; esac` + "\n" +
		`echo '{"type":"result","subtype":"success","is_error":false,"terminal_reason":"completed","session_id":"sess-int","result":"REDIRECTED"}'` + "\n" +
		"cat >/dev/null\n"
	session := startFakeClaude(t, script)
	steerErr := make(chan error, 1)
	go func() {
		for msg := range session.Messages {
			if msg.Type == MessageText && msg.Content == "waiting" {
				steerErr <- session.Steer(context.Background(), "one more thing")
			}
		}
	}()
	if err := session.Interrupt(context.Background(), "do Y instead"); err != nil {
		t.Fatalf("interrupt: %v", err)
	}
	result := waitClaudeResult(t, session)
	select {
	case err := <-steerErr:
		if err != nil {
			t.Fatalf("steer after the interrupted turn: %v", err)
		}
	default:
		t.Fatal("fake never asked for the steer")
	}
	if result.Status != "completed" || result.Output != "REDIRECTED" {
		t.Fatalf("result = %+v, want completed REDIRECTED", result)
	}
}

func TestClaudeInterruptedResultWithoutUserStopStillFails(t *testing.T) {
	t.Parallel()
	// The same frame without a user stop (say the CLI aborted on its own) keeps
	// the existing failure contract.
	script := "#!/bin/sh\n" +
		"IFS= read -r _\n" +
		`echo '{"type":"system","subtype":"init","session_id":"sess-int"}'` + "\n" +
		"echo '" + claudeInterruptedResult + "'\n"
	session := startFakeClaude(t, script)
	go func() {
		for range session.Messages {
		}
	}()
	if result := waitClaudeResult(t, session); result.Status != "failed" {
		t.Fatalf("status = %q, want failed", result.Status)
	}
}

func TestBuildClaudeInterrupt(t *testing.T) {
	data, err := buildClaudeInterrupt("multica-int-1")
	if err != nil {
		t.Fatal(err)
	}
	want := `{"request":{"subtype":"interrupt"},"request_id":"multica-int-1","type":"control_request"}` + "\n"
	if string(data) != want {
		t.Fatalf("frame = %q, want %q", data, want)
	}
	if !strings.HasSuffix(string(data), "\n") {
		t.Fatal("frame must be newline-terminated")
	}
}

// A repeat stop that arrives after the turn already ended fails, and must not
// undo the first stop: the run still reports completed.
func TestClaudeInterruptFailedRepeatStopKeepsFirst(t *testing.T) {
	t.Parallel()
	script := "#!/bin/sh\n" +
		"IFS= read -r _\n" +
		`echo '{"type":"system","subtype":"init","session_id":"sess-int"}'` + "\n" +
		"IFS= read -r l1\n" +
		"echo '" + claudeInterruptedResult + "'\n" +
		"sleep 1\n"
	session := startFakeClaude(t, script)
	go func() {
		for range session.Messages {
		}
	}()
	if err := session.Interrupt(context.Background(), ""); err != nil {
		t.Fatalf("interrupt: %v", err)
	}
	// The interrupted result closes stdin; the repeat stop then fails while
	// the fake is still alive, before the run is finalized.
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := session.Interrupt(context.Background(), "")
		if errors.Is(err, ErrSteerClosed) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("repeat stop never refused: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if result := waitClaudeResult(t, session); result.Status != "completed" || result.Output != UserStoppedOutput {
		t.Fatalf("result = %+v, want completed %q", result, UserStoppedOutput)
	}
}
