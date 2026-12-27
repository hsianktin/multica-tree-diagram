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

// TestAntigravityTerminalRealSmoke runs the installed agy TUI through the
// production tmux runner: trust dialog, hook-driven turns, transcript
// parsing, a redirect that interrupts a running command (the cancel only
// reaches the runner through agy's log), and a resume of the conversation.
func TestAntigravityTerminalRealSmoke(t *testing.T) {
	if os.Getenv("MULTICA_RUN_REAL_AGENT_SMOKE") != "1" {
		t.Skip("set MULTICA_RUN_REAL_AGENT_SMOKE=1 to run the real agy CLI in tmux")
	}
	agyPath, err := exec.LookPath("agy")
	if err != nil {
		t.Skip("agy is not installed")
	}
	tmuxPath := requireTestTmux(t)
	work := t.TempDir()

	var stateDir string
	run := func(name, prompt string, opts ExecOptions, during func(*Session)) ([]Message, Result) {
		t.Helper()
		stateDir = t.TempDir()
		session := "multica-agy-real-" + name + "-" + strings.ReplaceAll(time.Now().Format("150405.000"), ".", "")
		b, err := NewTerminalBackend("antigravity", Config{TaskID: "agy-real-" + name, ExecutablePath: agyPath, Logger: terminalTestLogger()}, TerminalConfig{
			Socket: terminalTestSocket, SessionName: session, StateDir: stateDir, HumanGrace: 0,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = (tmux{path: tmuxPath, socket: terminalTestSocket}).run(context.Background(), "kill-session", "-t", "="+session)
		})
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		defer cancel()
		opts.Cwd = work
		opts.Timeout = 3 * time.Minute
		s, err := b.Execute(ctx, prompt, opts)
		if err != nil {
			t.Fatal(err)
		}
		if during != nil {
			during(s)
		}
		return collectTerminal(t, s, 4*time.Minute)
	}

	msgs, res := run("fresh", "Use the run_command tool to run `echo agy-terminal-ok > marker.txt`. Then reply with exactly: FIRST-DONE", ExecOptions{}, nil)
	if res.Status != "completed" || !strings.Contains(res.Output, "FIRST-DONE") || res.SessionID == "" {
		t.Fatalf("fresh result = %+v", res)
	}
	if data, _ := os.ReadFile(work + "/marker.txt"); !strings.Contains(string(data), "agy-terminal-ok") {
		t.Fatalf("command did not run; marker = %q", data)
	}
	sawTool := false
	for _, m := range msgs {
		if m.Type == MessageToolUse && m.Tool == "run_command" {
			sawTool = true
		}
	}
	if !sawTool || len(res.Usage) == 0 {
		t.Fatalf("transcript not parsed: usage=%+v messages=%+v", res.Usage, msgs)
	}

	// Interrupt model generation, not a command: agy moves a long command to
	// the background, where Escape does not stop it and agy reports back
	// when it finishes.
	_, res2 := run("redirect", "Without using any tools, write a 3000-word essay on the history of terminal multiplexers.", ExecOptions{ResumeSessionID: res.SessionID}, func(s *Session) {
		time.Sleep(12 * time.Second)
		if err := s.Interrupt(context.Background(), "Do not run anything. Reply with exactly: REDIRECTED"); err != nil {
			t.Errorf("redirect: %v", err)
		}
	})
	if res2.Status != "completed" || !strings.Contains(res2.Output, "REDIRECTED") || res2.SessionID != res.SessionID {
		t.Fatalf("redirect/resume result = %+v (want session %s)", res2, res.SessionID)
	}
	if log, _ := os.ReadFile(stateDir + "/terminal/agy.log"); !antigravityCancelLogRe.Match(log) {
		t.Fatal("the redirect did not cancel a running turn (no cancel line in agy.log)")
	}
}
