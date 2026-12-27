package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexTerminalLaunch(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(home, 0700); err != nil {
		t.Fatal(err)
	}
	a := &codexTerminalAdapter{cfg: Config{Env: map[string]string{"CODEX_HOME": home}, Logger: terminalTestLogger()}}
	opts := TerminalLaunchOptions{StateDir: dir, SignalFile: filepath.Join(dir, "signals"), Logger: terminalTestLogger(), Exec: ExecOptions{Cwd: "/work", ResumeSessionID: "bound-session", Model: "model", ThinkingLevel: "high", CustomArgs: []string{"-c", "hooks.Stop=[]", "-c", "notify=['evil']", "--worktree", "-C", "/other", "--no-alt-screen"}}}
	launch, err := a.Launch(opts)
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(launch.Args, " ")
	for _, want := range []string{"resume bound-session", "--no-daemon", "--dangerously-bypass-hook-trust", "-C /work", "-m model", "hooks.SessionStart=", "hooks.UserPromptSubmit=", "hooks.Stop=", "--enable hooks", "model_reasoning_effort=\"high\"", "--no-alt-screen"} {
		if !strings.Contains(args, want) {
			t.Errorf("missing %q in %s", want, args)
		}
	}
	if n := strings.Count(args, "--no-alt-screen"); n != 1 {
		t.Errorf("--no-alt-screen appears %d times; Codex rejects a repeated flag: %s", n, args)
	}
	for _, bad := range []string{"evil", "--worktree", "/other", "hooks.Stop=[]"} {
		if strings.Contains(args, bad) {
			t.Errorf("unmanaged override survived: %s", args)
		}
	}
	opts.Exec.CustomArgs = []string{"--disable", "hooks"}
	if _, err := a.Launch(opts); err == nil {
		t.Fatal("disabling lifecycle hooks must fail before launch")
	}
	for _, args := range [][]string{{"resume", "another"}, {"hello"}, {"--", "prompt"}, {"--config"}} {
		opts.Exec.CustomArgs = args
		if _, err := a.Launch(opts); err == nil {
			t.Errorf("unbound input accepted: %q", args)
		}
	}
	if a.NewSessionID() != "" {
		t.Fatal("Codex assigns its session id")
	}
	if _, err := (&codexTerminalAdapter{}).Launch(opts); err == nil {
		t.Fatal("missing task home must fail closed")
	}
}

func TestCodexTerminalScreens(t *testing.T) {
	a := &codexTerminalAdapter{}
	cases := []struct {
		screen      string
		ready, fail bool
		key         string
	}{
		{"› Ask Codex to do anything\n? for shortcuts", true, false, ""},
		{"Resuming session…\n› Ask Codex to do anything\n? for shortcuts", false, false, ""},
		// Inline mode (--no-alt-screen) as Codex 0.165 draws it beside notices.
		{"› Ask Codex to do anything\n\n  GPT-6.1-Sol low · Context 100% left · 0 in · 0 out · weekly 65% left        ⚠ 2 warnings · f2 to view", true, false, ""},
		{"› Reply with exactly the word: pong\n• pong\n› Ask Codex to do anything\n  GPT-6.1-Sol low · Context 97% left · 26.3K in · 5 out · weekly 65% left", true, false, ""},
		// Codex 0.167 on resume: the footer carries only the plan quota and
		// the agents hint (real screens from DEMO1-1106 startup failures).
		{"  Worked for 9m 13s • 6:08 PM\n› Ask Codex to do anything\n  GPT-6-Astra high · weekly 43% left · ← for agents                    ⚠ 2 warnings · f2 t", true, false, ""},
		{"⚠ Heads up, you have less than 10% of your weekly limit left. Run /status for a breakdown.\n› Ask Codex to do anything\n  GPT-5.6-Sol medium · master · weekly 8% left · ← for agents          ⚠ 3 warnings · f2 ", true, false, ""},
		{"Resuming session…\n› Ask Codex to do anything\n  GPT-5.6-Sol medium · weekly 8% left · ← for agents", false, false, ""},
		{"  >_ OpenAI Codex (v0.165.0)\n  permissions: YOLO mode", false, false, ""},
		{"Trust this folder?\n› 1. Trust and continue", false, false, "Enter"},
		{"Update available\nenter continue · esc skip", false, false, "Escape"},
		{"Sign in with ChatGPT\nProvide your own API key", false, true, ""},
		{"No saved session found with ID wrong", false, true, ""},
	}
	for _, tc := range cases {
		got := a.Startup(tc.screen)
		if got.Ready != tc.ready || (got.Fail != "") != tc.fail || (tc.key != "" && (len(got.Keys) != 1 || got.Keys[0] != tc.key)) {
			t.Errorf("%q: %+v", tc.screen, got)
		}
	}
}
func TestCodexTerminalSignals(t *testing.T) {
	a := &codexTerminalAdapter{}
	for event, kind := range map[string]TerminalSignalKind{"SessionStart": TerminalSignalSessionStarted, "UserPromptSubmit": TerminalSignalPromptSubmitted, "Stop": TerminalSignalTurnDone} {
		data, _ := json.Marshal(map[string]string{"hook_event_name": event, "session_id": "bound", "transcript_path": "/log", "last_assistant_message": "done"})
		sig, ok := a.ParseSignal(data)
		if !ok || sig.Kind != kind || sig.SessionID != "bound" || sig.TranscriptPath != "/log" {
			t.Fatalf("%s: %+v %v", event, sig, ok)
		}
	}
	if _, ok := a.ParseSignal([]byte(`{"type":"agent-turn-complete","thread-id":"foreign"}`)); ok {
		t.Fatal("foreign notify must not bind a session")
	}
}
func TestCodexTerminalTranscript(t *testing.T) {
	p := (&codexTerminalAdapter{}).NewTranscriptParser("model")
	lines := []string{
		`{"type":"session_meta","payload":{"id":"bound"}}`,
		`{"type":"response_item","payload":{"type":"message","role":"developer","content":[{"text":"hidden"}]}}`,
		`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","content":[{"text":"hello"}]}}}`,
		`{"type":"response_item","payload":{"type":"function_call","call_id":"call","name":"shell","arguments":"{\"command\":\"ls\"}"}}`,
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"call","output":"result"}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call","call_id":"custom","name":"exec","input":"text(1)"}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"custom","output":"1"}}`,
		`{"type":"event_msg","payload":{"type":"turn_aborted"}}`,
	}
	count := 0
	for i, line := range lines {
		up := p.Feed([]byte(line))
		count += len(up.Messages)
		if i == 0 && up.SessionID != "bound" {
			t.Fatal("session binding lost")
		}
		if i == 5 && (up.Messages[0].Tool != "shell" || up.Messages[0].CallID != "call") {
			t.Fatalf("tool correlation: %+v", up)
		}
		if i == 8 && !up.Interrupted {
			t.Fatal("Escape must end the turn")
		}
	}
	if count != 5 || p.LastAssistantText() != "hello" {
		t.Fatalf("count=%d last=%q", count, p.LastAssistantText())
	}
	// Resumed totals include old turns. Only the first event's last usage is
	// new; repeated totals must not bill it again.
	token := `{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":800,"output_tokens":100,"reasoning_output_tokens":45},"last_token_usage":{"input_tokens":100,"cached_input_tokens":80,"output_tokens":10,"reasoning_output_tokens":4}}}}`
	p.Feed([]byte(token))
	p.Feed([]byte(token))
	u := p.Usage()["model"]
	if u.InputTokens != 20 || u.CacheReadTokens != 80 || u.OutputTokens != 10 {
		t.Fatalf("usage = %+v", u)
	}
}

// Captured from Codex 0.162.1 in tmux during the previous implementation's
// probe. Only parser-relevant fields remain; prompts, instructions, encrypted
// reasoning, account information, and rate limits have been removed.
func TestCodexTerminalCapturedTranscript(t *testing.T) {
	data, err := os.ReadFile("testdata/codex-0.162.1-interactive-transcript.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	p := (&codexTerminalAdapter{}).NewTranscriptParser("")
	interrupted, toolResults, texts := false, 0, 0
	for _, line := range strings.Split(string(data), "\n") {
		up := p.Feed([]byte(line))
		interrupted = interrupted || up.Interrupted
		for _, m := range up.Messages {
			if m.Type == MessageToolResult {
				toolResults++
			}
			if m.Type == MessageText {
				texts++
			}
		}
	}
	if !interrupted || toolResults == 0 || texts == 0 || len(p.Usage()) == 0 {
		t.Fatalf("interrupted=%v results=%d texts=%d usage=%+v", interrupted, toolResults, texts, p.Usage())
	}
}
