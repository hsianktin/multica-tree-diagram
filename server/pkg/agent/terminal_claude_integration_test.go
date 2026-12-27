//go:build !windows && agentintegration

package agent

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestClaudeTerminalIntegration runs the real interactive Claude Code CLI in
// tmux (socket multica-test) with haiku (DEMO1-383 phase 2). Gated because it
// spends tokens and needs a logged-in claude:
//
//	MULTICA_RUN_REAL_AGENT_SMOKE=1 go test -tags=agentintegration ./pkg/agent -run TestClaudeTerminalIntegration -count=1 -v
//
// MULTICA_TERMINAL_IT_DIR picks the parent of the scratch workdir; point it
// outside every trusted folder to exercise the workspace trust dialog.
func TestClaudeTerminalIntegration(t *testing.T) {
	if os.Getenv("MULTICA_RUN_REAL_AGENT_SMOKE") != "1" {
		t.Skip("set MULTICA_RUN_REAL_AGENT_SMOKE=1 to run the real claude CLI in tmux")
	}
	tmuxPath := requireTestTmux(t)
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skip("claude not installed")
	}
	parent := os.Getenv("MULTICA_TERMINAL_IT_DIR")
	work, err := os.MkdirTemp(parent, "multica-terminal-it-")
	if err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	t.Cleanup(func() {
		_ = os.RemoveAll(work)
		// The CLI keeps the session log under ~/.claude/projects/<slug>.
		if home, err := os.UserHomeDir(); err == nil {
			_ = os.RemoveAll(filepath.Join(home, ".claude", "projects", claudeProjectSlug(work)))
		}
	})
	var logger *slog.Logger
	if testing.Verbose() {
		logger = slog.New(slog.NewTextHandler(os.Stderr, nil))
	} else {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	run := func(name, prompt, resume string, during func(*Session, <-chan Message)) ([]Message, Result) {
		t.Helper()
		session := "multica-it-" + name + "-" + time.Now().Format("150405")
		t.Cleanup(func() { _ = exec.Command(tmuxPath, "-L", terminalTestSocket, "kill-session", "-t", "="+session).Run() })
		b, err := NewTerminalBackend("claude", Config{Logger: logger, TaskID: "it"}, TerminalConfig{
			Socket: terminalTestSocket, SessionName: session, StateDir: filepath.Join(state, name), HumanGrace: 0,
		})
		if err != nil {
			t.Fatal(err)
		}
		_ = os.MkdirAll(filepath.Join(state, name), 0o700)
		s, err := b.Execute(context.Background(), prompt, ExecOptions{
			Cwd: work, Model: "haiku", ResumeSessionID: resume, Timeout: 4 * time.Minute,
		})
		if err != nil {
			t.Fatal(err)
		}
		// Fan messages out so `during` can watch them while we collect.
		watch := make(chan Message, 256)
		var msgs []Message
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer close(watch)
			for m := range s.Messages {
				msgs = append(msgs, m)
				select {
				case watch <- m:
				default:
				}
			}
		}()
		if during != nil {
			during(s, watch)
		}
		<-done
		res := <-s.Result
		if exec.Command(tmuxPath, "-L", terminalTestSocket, "has-session", "-t", "="+session).Run() == nil {
			t.Errorf("%s: tmux session still alive after the run", name)
		}
		t.Logf("%s: status=%s session=%s output=%q error=%q usage=%+v", name, res.Status, res.SessionID, res.Output, res.Error, res.Usage)
		return msgs, res
	}

	// 1. Fresh run pinned to a pre-chosen session id.
	_, first := run("fresh", "Reply with exactly the text ALPHA-7 and nothing else.", "", nil)
	if first.Status != "completed" || !strings.Contains(first.Output, "ALPHA-7") || first.SessionID == "" {
		t.Fatalf("fresh run: %+v", first)
	}
	if _, err := os.Stat((&claudeTerminalAdapter{}).transcriptPathIn(work, first.SessionID)); err != nil {
		t.Fatalf("transcript not where the slug rule says: %v", err)
	}

	// 2. Follow-up resumes the same session; steer text pasted mid-run (while
	// a tool runs) is seen by the agent in the same turn.
	steered := false
	msgs, second := run("steer",
		"Use the Bash tool to run exactly this command: sleep 10; echo step-done . After it finishes, reply with one short sentence.",
		first.SessionID,
		func(s *Session, watch <-chan Message) {
			for m := range watch {
				if m.Type == MessageToolUse {
					time.Sleep(time.Second)
					if err := s.Steer(context.Background(), "Additional instruction: end your final reply with the word BANANA."); err != nil {
						t.Errorf("steer: %v", err)
					}
					steered = true
					return
				}
			}
		})
	if !steered {
		t.Fatalf("no tool use seen to steer into; messages=%+v result=%+v", msgs, second)
	}
	if second.Status != "completed" || second.SessionID != first.SessionID || !strings.Contains(strings.ToUpper(second.Output), "BANANA") {
		t.Fatalf("steered follow-up: %+v (want same session %s and BANANA)", second, first.SessionID)
	}
	sawResult := false
	for _, m := range msgs {
		if m.Type == MessageToolResult && strings.Contains(m.Output, "step-done") {
			sawResult = true
		}
	}
	if !sawResult {
		t.Errorf("tool result with step-done not streamed: %+v", msgs)
	}

	// 3. Another follow-up still remembers the first turn.
	_, third := run("resume", "What exact text did you reply with in your very first answer of this conversation? Answer with just that text.", first.SessionID, nil)
	if third.Status != "completed" || third.SessionID != first.SessionID || !strings.Contains(third.Output, "ALPHA-7") {
		t.Fatalf("resume: %+v", third)
	}

	// 4. Redirect: Escape stops the running tool (no Stop hook fires for it;
	// the transcript's interrupt marker ends the turn) and the follow-up is
	// submitted as the next prompt in the same session.
	redirected := false
	_, fourth := run("redirect",
		"Use the Bash tool to run exactly this command: sleep 30; echo too-late . Then summarise the output.",
		first.SessionID,
		func(s *Session, watch <-chan Message) {
			for m := range watch {
				if m.Type == MessageToolUse {
					time.Sleep(2 * time.Second)
					if err := s.Interrupt(context.Background(), "Stop that. Reply with exactly the word REDIRECTED and nothing else."); err != nil {
						t.Errorf("interrupt: %v", err)
					}
					redirected = true
					return
				}
			}
		})
	if !redirected || fourth.Status != "completed" || fourth.SessionID != first.SessionID || !strings.Contains(fourth.Output, "REDIRECTED") {
		t.Fatalf("redirect: %+v", fourth)
	}
}
