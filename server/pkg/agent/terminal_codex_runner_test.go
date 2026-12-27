//go:build !windows

package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Exercise the actual Codex adapter and shared tmux runner with a local CLI
// double. No installed agent executable, credentials, or model is used.
func TestCodexTerminalRunnerResume(t *testing.T) {
	t.Run("unchanged_path", func(t *testing.T) {
		testCodexTerminalRunnerResume(t, false)
	})
	t.Run("previously_replayed_on_path_alias", func(t *testing.T) {
		testCodexTerminalRunnerResume(t, true)
	})
}

func testCodexTerminalRunnerResume(t *testing.T, reportCanonicalPath bool) {
	t.Helper()
	tmuxPath := requireTestTmux(t)
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(home, 0700); err != nil {
		t.Fatal(err)
	}
	rollouts := filepath.Join(dir, "rollouts")
	if err := os.Mkdir(rollouts, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(rollouts, filepath.Join(home, "sessions")); err != nil {
		t.Fatal(err)
	}
	history := `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"text":"old-history"}]}}
{"type":"response_item","payload":{"type":"function_call","name":"shell","call_id":"old","arguments":"{\"command\":\"echo repeat\"}"}}
{"type":"response_item","payload":{"type":"function_call_output","call_id":"old","output":"repeat"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":800,"output_tokens":100},"last_token_usage":{"input_tokens":500,"cached_input_tokens":400,"output_tokens":50}}}}
`
	if err := os.WriteFile(filepath.Join(rollouts, "rollout-test-bound-session.jsonl"), []byte(history), 0600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "codex-fake")
	cli := `#!/bin/sh
sid=bound-session
while [ "$#" -gt 0 ]; do
 case "$1" in
  resume) sid=$2; shift ;;
 esac
 shift
done
sessions="$CODEX_HOME/sessions"
if [ "$REPORT_CANONICAL_PATH" = true ]; then
 sessions="$(cd "$sessions" && pwd -P)"
fi
log="$sessions/rollout-test-$sid.jsonl"
printf '› Ask Codex to do anything\n? for shortcuts\n'
while IFS= read -r prompt; do
 printf '{"session_id":"%s","transcript_path":"%s","hook_event_name":"UserPromptSubmit"}\n' "$sid" "$log" >> "$SIGNAL_FILE"
 for call_id in new-1 new-2; do
  printf '{"type":"response_item","payload":{"type":"function_call","name":"shell","call_id":"%s","arguments":"%s"}}\n' "$call_id" '{\"command\":\"echo repeat\"}' >> "$log"
  printf '{"type":"response_item","payload":{"type":"function_call_output","call_id":"%s","output":"repeat"}}\n' "$call_id" >> "$log"
 done
 printf '{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1100,"cached_input_tokens":880,"output_tokens":110},"last_token_usage":{"input_tokens":100,"cached_input_tokens":80,"output_tokens":10,"reasoning_output_tokens":4}}}}\n' >> "$log"
 printf '{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"text":"new-reply"}]}}\n' >> "$log"
 printf '{"session_id":"%s","transcript_path":"%s","hook_event_name":"Stop","last_assistant_message":"new-reply"}\n' "$sid" "$log" >> "$SIGNAL_FILE"
 printf '› Ask Codex to do anything\n? for shortcuts\n'
done
`
	if err := os.WriteFile(script, []byte(cli), 0700); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"CODEX_HOME":  home,
		"SIGNAL_FILE": filepath.Join(dir, "terminal", "signal.jsonl"),
	}
	if reportCanonicalPath {
		env["REPORT_CANONICAL_PATH"] = "true"
	}
	b, err := NewTerminalBackend("codex", Config{TaskID: "codex-runner", ExecutablePath: script, Logger: terminalTestLogger(), Env: env}, TerminalConfig{Socket: terminalTestSocket, SessionName: "multica-codex-" + strings.ReplaceAll(time.Now().Format("150405.000"), ".", ""), StateDir: dir, HumanGrace: 0})
	if err != nil {
		t.Fatal(err)
	}
	backend := b.(*terminalBackend)
	t.Cleanup(func() {
		_, _ = (tmux{path: tmuxPath, socket: terminalTestSocket}).run(context.Background(), "kill-session", "-t", "="+backend.tcfg.SessionName)
	})
	s, err := b.Execute(context.Background(), "hello", ExecOptions{Cwd: dir, ResumeSessionID: "bound-session", Timeout: 20 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	msgs, result := collectTerminal(t, s, 25*time.Second)
	if result.Status != "completed" || result.SessionID != "bound-session" || result.Output != "new-reply" {
		t.Fatalf("result=%+v", result)
	}
	bound := false
	texts := []string{}
	toolEvents := []string{}
	for _, m := range msgs {
		if m.Type == MessageStatus && m.SessionID == "bound-session" {
			bound = true
		}
		if m.Type == MessageText {
			texts = append(texts, m.Content)
		}
		switch m.Type {
		case MessageToolUse:
			toolEvents = append(toolEvents, "call:"+m.CallID)
		case MessageToolResult:
			toolEvents = append(toolEvents, "result:"+m.CallID)
		}
	}
	if !bound {
		t.Fatal("live session id was never reported")
	}
	if got, want := strings.Join(toolEvents, ","), "call:new-1,result:new-1,call:new-2,result:new-2"; got != want {
		t.Fatalf("tool events = %q, want %q", got, want)
	}
	if strings.Join(texts, ",") != "new-reply" {
		t.Fatalf("history replayed or live reply lost: %q", texts)
	}
	if got := result.Usage[""]; got != (TokenUsage{InputTokens: 20, CacheReadTokens: 80, OutputTokens: 10}) {
		t.Fatalf("usage includes history or double-counted reasoning: %+v", got)
	}
	if tmuxHasSession(tmuxPath, backend.tcfg.SessionName) {
		t.Fatal("terminal survived task completion")
	}
}

// A quota failure can leave the interactive CLI at its prompt without a Stop
// hook. The persisted error must still terminate the task so it can be deferred.
func TestCodexTerminalRunnerUsageLimit(t *testing.T) {
	tmuxPath := requireTestTmux(t)
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(home, 0700); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "codex-fake")
	body := `#!/bin/sh
sid=quota-session
log="$CODEX_HOME/sessions/rollout-test-$sid.jsonl"
mkdir -p "$CODEX_HOME/sessions"
printf '{"session_id":"%s","transcript_path":"%s","hook_event_name":"SessionStart"}\n' "$sid" "$log" >> "$SIGNAL_FILE"
printf '› Ask Codex to do anything\n? for shortcuts\n'
while IFS= read -r prompt; do
 printf '{"session_id":"%s","transcript_path":"%s","hook_event_name":"UserPromptSubmit"}\n' "$sid" "$log" >> "$SIGNAL_FILE"
 printf '{"type":"event_msg","payload":{"type":"error","message":"usage limit reached; try again in 5 hours"}}\n' >> "$log"
done
`
	if err := os.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	name := "multica-quota-" + strings.ReplaceAll(time.Now().Format("150405.000"), ".", "")
	b, err := NewTerminalBackend("codex", Config{TaskID: "codex-quota", ExecutablePath: script, Logger: terminalTestLogger(), Env: map[string]string{"CODEX_HOME": home, "SIGNAL_FILE": filepath.Join(dir, "terminal", "signal.jsonl")}}, TerminalConfig{Socket: terminalTestSocket, SessionName: name, StateDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = (tmux{path: tmuxPath, socket: terminalTestSocket}).run(context.Background(), "kill-session", "-t", "="+name)
	})
	session, err := b.Execute(context.Background(), "hello", ExecOptions{Cwd: dir, Timeout: 15 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	_, result := collectTerminal(t, session, 20*time.Second)
	if result.Status != "failed" || !strings.Contains(result.Error, "usage limit") || result.SessionID != "quota-session" {
		t.Fatalf("quota result=%+v", result)
	}
}
