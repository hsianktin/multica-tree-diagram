//go:build agentintegration && !windows

package agent

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestPiTerminalRealSmoke exercises the installed Pi CLI through the same
// tmux runner production uses. It proves startup, terminal discovery, live
// steer delivery, transcript parsing, and graceful session teardown.
func TestPiTerminalRealSmoke(t *testing.T) {
	if os.Getenv("MULTICA_RUN_REAL_AGENT_SMOKE") != "1" {
		t.Skip("set MULTICA_RUN_REAL_AGENT_SMOKE=1 to run the real Pi CLI in tmux")
	}
	piPath, err := exec.LookPath("pi")
	if err != nil {
		t.Skip("pi is not installed")
	}
	tmuxPath := requireTestTmux(t)
	dir := t.TempDir()
	name := "multica-pi-real-" + strings.ReplaceAll(time.Now().Format("150405.000"), ".", "")
	started := make(chan TerminalInfo, 1)
	b, err := NewTerminalBackend("pi", Config{TaskID: "pi-real-smoke", ExecutablePath: piPath, Logger: terminalTestLogger()}, TerminalConfig{
		Socket:      terminalTestSocket,
		SessionName: name,
		StateDir:    dir,
		HumanGrace:  0,
		OnStart:     func(info TerminalInfo) { started <- info },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = (tmux{path: tmuxPath, socket: terminalTestSocket}).run(context.Background(), "kill-session", "-t", "="+name)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	session, err := b.Execute(ctx, "A test issue comment says: run `sleep 8` with the bash tool. After it finishes, obey the newest queued user instruction exactly.", ExecOptions{
		Cwd:           t.TempDir(),
		Model:         "openai/gpt-5.6-sol",
		ThinkingLevel: "low",
		CustomArgs:    []string{"--no-prompt-templates", "--no-extensions", "--no-approve", "--exclude-tools", "ask_question"},
		Timeout:       2 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case info := <-started:
		if info.Session != name || info.Socket != terminalTestSocket {
			t.Fatalf("terminal info = %#v", info)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("terminal was not reported")
	}
	// Two independent tmux clients can resolve and capture the same session.
	// This is the attach/detach/reconnect property used by both the CLI and
	// browser terminal proxies; neither capture disturbs the running pane.
	tm := tmux{path: tmuxPath, socket: terminalTestSocket}
	if _, err := tm.run(ctx, "has-session", "-t", "="+name); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		screen, captureErr := tm.run(ctx, "capture-pane", "-p", "-t", "="+name+":")
		if captureErr == nil && strings.Contains(screen, "escape interrupt") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("initial attach capture failed: screen=%q err=%v", screen, captureErr)
		}
		time.Sleep(250 * time.Millisecond)
	}
	if screen, err := tm.run(ctx, "capture-pane", "-p", "-t", "="+name+":"); err != nil || !strings.Contains(screen, "escape interrupt") {
		t.Fatalf("reconnect capture failed: screen=%q err=%v", screen, err)
	}

	steered := false
	var transcript strings.Builder
	for {
		select {
		case msg, ok := <-session.Messages:
			if !ok {
				session.Messages = nil
				continue
			}
			transcript.WriteString(msg.Content)
			if !steered && msg.Type == MessageToolUse {
				if err := session.Steer(ctx, "Reply with exactly MULTICA_PI_STEER_OK and no other text."); err != nil {
					t.Fatal(err)
				}
				steered = true
			}
		case res := <-session.Result:
			if !steered {
				t.Fatal("Pi finished before the live steer was sent")
			}
			if res.Status != "completed" || !strings.Contains(res.Output, "MULTICA_PI_STEER_OK") {
				t.Fatalf("result = %#v; transcript = %q", res, transcript.String())
			}
			if exec.Command(tmuxPath, "-L", terminalTestSocket, "has-session", "-t", "="+name).Run() == nil {
				t.Fatal("tmux session survived terminal result")
			}
			return
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
