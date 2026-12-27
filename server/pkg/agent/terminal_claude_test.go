package agent

import (
	"bufio"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Fixtures in testdata/claude-2.1.310-* were captured from Claude Code
// 2.1.310 running interactively in tmux (DEMO1-383 phase 2).

func terminalTestLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func readScreen(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "claude-2.1.310-screens", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestClaudeTerminalStartupScreens(t *testing.T) {
	t.Parallel()
	a := &claudeTerminalAdapter{}
	cases := []struct {
		screen string
		want   TerminalStartupStep
		fail   bool
	}{
		{"booting.txt", TerminalStartupStep{}, false},
		{"trust-default.txt", TerminalStartupStep{Keys: []string{"Down"}, Dialog: "workspace trust"}, false},
		{"trust-selected.txt", TerminalStartupStep{Keys: []string{"Enter"}, Dialog: "workspace trust"}, false},
		{"ready.txt", TerminalStartupStep{Ready: true}, false},
		{"ready-titled.txt", TerminalStartupStep{Ready: true}, false},
		{"resume-not-found.txt", TerminalStartupStep{}, true},
	}
	for _, tc := range cases {
		got := a.Startup(readScreen(t, tc.screen))
		if tc.fail {
			if got.Fail == "" || !strings.Contains(got.Fail, "No conversation found") {
				t.Errorf("%s: want a resume failure, got %+v", tc.screen, got)
			}
			continue
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %+v, want %+v", tc.screen, got, tc.want)
		}
	}
}

func TestClaudeTerminalStartupResumeRejection(t *testing.T) {
	t.Parallel()
	screen := readScreen(t, "resume-not-found.txt")
	if !resumeWasRejected("11111111-2222-4333-8444-555555555555", "", true, screen) {
		t.Fatal("resume-not-found screen should count as a rejected resume")
	}
}

func TestClaudeTerminalParseSignal(t *testing.T) {
	t.Parallel()
	a := &claudeTerminalAdapter{}
	// Payloads as Claude Code 2.1.310 hands them to the hooks.
	submit := `{"session_id":"4b1c38d5-4cbc-43d2-a1ac-ea27c5e55ac1","transcript_path":"/home/u/.claude/projects/-tmp-w/4b1c38d5-4cbc-43d2-a1ac-ea27c5e55ac1.jsonl","cwd":"/tmp/w","prompt_id":"6716a996","permission_mode":"bypassPermissions","hook_event_name":"UserPromptSubmit","prompt":"Reply with exactly the word PONG."}`
	stop := `{"session_id":"4b1c38d5-4cbc-43d2-a1ac-ea27c5e55ac1","transcript_path":"/home/u/.claude/projects/-tmp-w/4b1c38d5-4cbc-43d2-a1ac-ea27c5e55ac1.jsonl","cwd":"/tmp/w","permission_mode":"bypassPermissions","effort":{"level":"medium"},"hook_event_name":"Stop","stop_hook_active":false,"last_assistant_message":"PONG","background_tasks":[],"session_crons":[]}`
	failed := `{"session_id":"s","hook_event_name":"StopFailure","error":"rate_limit"}`

	sig, ok := a.ParseSignal([]byte(submit))
	if !ok || sig.Kind != TerminalSignalPromptSubmitted || sig.SessionID != "4b1c38d5-4cbc-43d2-a1ac-ea27c5e55ac1" ||
		!strings.HasSuffix(sig.TranscriptPath, "/-tmp-w/4b1c38d5-4cbc-43d2-a1ac-ea27c5e55ac1.jsonl") {
		t.Fatalf("submit: %+v ok=%v", sig, ok)
	}
	sig, ok = a.ParseSignal([]byte(stop))
	if !ok || sig.Kind != TerminalSignalTurnDone || sig.LastMessage != "PONG" {
		t.Fatalf("stop: %+v ok=%v", sig, ok)
	}
	sig, ok = a.ParseSignal([]byte(failed))
	if !ok || sig.Kind != TerminalSignalTurnFailed || sig.Error != "rate_limit" {
		t.Fatalf("stop failure: %+v ok=%v", sig, ok)
	}
	for _, bad := range []string{`not json`, `{"hook_event_name":"PreToolUse"}`, `{}`} {
		if _, ok := a.ParseSignal([]byte(bad)); ok {
			t.Errorf("%q parsed as a signal", bad)
		}
	}
}

func TestClaudeProjectSlug(t *testing.T) {
	t.Parallel()
	// Observed directory names under ~/.claude/projects on 2.1.310.
	cases := map[string]string{
		"/tmp/demo1-383-probe/work1":                    "-tmp-demo1-383-probe-work1",
		"/home/example/.cache/demo1-383-trust-probe3": "-home-example--cache-demo1-383-trust-probe3",
		"/mnt/sda5/agent_ws/x.y":                        "-mnt-sda5-agent-ws-x-y",
	}
	for in, want := range cases {
		if got := claudeProjectSlug(in); got != want {
			t.Errorf("slug(%q) = %q, want %q", in, got, want)
		}
	}
	a := &claudeTerminalAdapter{cfg: Config{Env: map[string]string{"CLAUDE_CONFIG_DIR": "/cfg"}}}
	if got := a.TranscriptPath(TerminalLaunchOptions{Exec: ExecOptions{Cwd: "/tmp/w"}}, "sid"); got != "/cfg/projects/-tmp-w/sid.jsonl" {
		t.Errorf("TranscriptPath with CLAUDE_CONFIG_DIR = %q", got)
	}
}

func TestClaudeTranscriptParser(t *testing.T) {
	t.Parallel()
	f, err := os.Open(filepath.Join("testdata", "claude-2.1.310-interactive-transcript.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p := (&claudeTerminalAdapter{}).NewTranscriptParser("")
	var msgs []Message
	interrupts := 0
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1<<20), 1<<20)
	for scanner.Scan() {
		up := p.Feed(scanner.Bytes())
		msgs = append(msgs, up.Messages...)
		if up.Interrupted {
			interrupts++
		}
		if up.SessionID != "" && up.SessionID != "9c4e365f-4605-40b6-9433-798e6c7bcf41" {
			t.Fatalf("unexpected session id %q", up.SessionID)
		}
	}
	if interrupts != 1 {
		t.Fatalf("interrupts = %d, want 1 (the Escape mid-tool)", interrupts)
	}
	var kinds []string
	for _, m := range msgs {
		switch m.Type {
		case MessageToolUse:
			kinds = append(kinds, "tool_use:"+m.Tool+":"+m.CallID)
			if m.Input["command"] == nil {
				t.Errorf("tool_use without command input: %+v", m)
			}
		case MessageToolResult:
			kinds = append(kinds, "tool_result:"+m.CallID)
		case MessageText:
			kinds = append(kinds, "text:"+m.Content)
		default:
			kinds = append(kinds, string(m.Type))
		}
	}
	want := []string{
		"tool_use:Bash:toolu_01GHeiH2n16tjdeP4euooeQc",
		"tool_result:toolu_01GHeiH2n16tjdeP4euooeQc",
		"text:Hi!\n\nBye!",
		"tool_use:Bash:toolu_01KedR4xgZwbHazRR3Jsxb4V",
		"tool_result:toolu_01KedR4xgZwbHazRR3Jsxb4V",
		"text:The last number printed was 6.\n\nBANANA",
		"text:BANANA",
	}
	if !reflect.DeepEqual(kinds, want) {
		t.Fatalf("messages:\n got %q\nwant %q", kinds, want)
	}
	for _, m := range msgs {
		if m.Type == MessageToolResult && m.CallID == "toolu_01KedR4xgZwbHazRR3Jsxb4V" && m.Output != "1\n2\n3\n4\n5\n6" {
			t.Errorf("tool result output = %q, want the unquoted string", m.Output)
		}
	}
	if got := p.LastAssistantText(); got != "BANANA" {
		t.Errorf("LastAssistantText = %q", got)
	}
	// Usage repeats on every content-block entry of a message; it must be
	// counted once per message id.
	wantUsage := map[string]TokenUsage{"claude-haiku-5-5": {
		InputTokens: 10, OutputTokens: 323, CacheReadTokens: 235015, CacheWriteTokens: 28339,
	}}
	if got := p.Usage(); !reflect.DeepEqual(got, wantUsage) {
		t.Errorf("usage = %+v, want %+v", got, wantUsage)
	}
}

func TestClaudeTranscriptParserSkipsSidechainAndMeta(t *testing.T) {
	t.Parallel()
	p := (&claudeTerminalAdapter{}).NewTranscriptParser("")
	for _, line := range []string{
		`{"type":"assistant","isSidechain":true,"message":{"id":"m1","content":[{"type":"text","text":"sub"}]}}`,
		`{"type":"user","isMeta":true,"message":{"content":[{"type":"text","text":"[Request interrupted by user]"}]}}`,
		`garbage`,
	} {
		if up := p.Feed([]byte(line)); len(up.Messages) != 0 || up.Interrupted {
			t.Errorf("%s: got %+v", line, up)
		}
	}
	// Multi-block text of one message accumulates into the final text.
	p.Feed([]byte(`{"type":"assistant","message":{"id":"m2","content":[{"type":"text","text":"a"}]}}`))
	p.Feed([]byte(`{"type":"assistant","message":{"id":"m2","content":[{"type":"text","text":"b"}]}}`))
	if got := p.LastAssistantText(); got != "ab" {
		t.Errorf("LastAssistantText = %q", got)
	}
}

func TestClaudeTerminalLaunchArgs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	base := filepath.Join(dir, "managed.json")
	if err := os.WriteFile(base, []byte(`{"skillOverrides":{"x":"off"},"hooks":{"Stop":[{"hooks":[{"type":"command","command":"keep-me"}]}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a := &claudeTerminalAdapter{cfg: Config{Logger: terminalTestLogger()}}
	signal := filepath.Join(dir, "signal.jsonl")
	fresh, err := a.Launch(TerminalLaunchOptions{
		Exec: ExecOptions{
			Model:              "haiku",
			ThinkingLevel:      "low",
			McpConfig:          json.RawMessage(`{"mcpServers":{}}`),
			ClaudeSettingsPath: base,
			CustomArgs:         []string{"-p", "--output-format", "json", "--session-id", "x", "--add-dir", "/data", "--resume"},
		},
		SessionID:  "11111111-2222-4333-8444-555555555555",
		SignalFile: signal,
		StateDir:   dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"--session-id", "11111111-2222-4333-8444-555555555555",
		"--dangerously-skip-permissions",
		"--disallowedTools", "AskUserQuestion",
		"--strict-mcp-config", "--mcp-config", filepath.Join(dir, "claude-mcp.json"),
		"--model", "haiku",
		"--effort", "low",
		"--add-dir", "/data",
		"--settings", filepath.Join(dir, "claude-terminal-settings.json"),
	}
	if !reflect.DeepEqual(fresh.Args, want) {
		t.Fatalf("fresh args:\n got %q\nwant %q", fresh.Args, want)
	}
	for _, a := range fresh.Args {
		if a == "-p" || a == "--print" || a == "--output-format" {
			t.Fatalf("print-mode flag leaked into the interactive launch: %q", fresh.Args)
		}
	}

	// The merged settings keep the managed policy and its hooks, and add
	// the turn hook for every event the runner watches.
	data, err := os.ReadFile(filepath.Join(dir, "claude-terminal-settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		SkillOverrides map[string]string `json:"skillOverrides"`
		Hooks          map[string][]struct {
			Hooks []struct{ Type, Command string } `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	if settings.SkillOverrides["x"] != "off" {
		t.Errorf("managed settings lost: %s", data)
	}
	if got := settings.Hooks["Stop"]; len(got) != 2 || got[0].Hooks[0].Command != "keep-me" {
		t.Errorf("Stop hooks = %+v, want the managed hook kept plus the turn hook", got)
	}
	for _, ev := range claudeTurnHookEvents {
		hs := settings.Hooks[ev]
		if len(hs) == 0 || !strings.Contains(hs[len(hs)-1].Hooks[0].Command, "claude-turn-hook.sh") {
			t.Errorf("%s hook missing: %+v", ev, hs)
		}
	}
	script, err := os.ReadFile(filepath.Join(dir, "claude-turn-hook.sh"))
	if err != nil || !strings.Contains(string(script), signal) {
		t.Errorf("turn hook script does not append to the signal file: %s (%v)", script, err)
	}

	resumed, err := a.Launch(TerminalLaunchOptions{Exec: ExecOptions{ResumeSessionID: "abc"}, SignalFile: signal, StateDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Args[0] != "--resume" || resumed.Args[1] != "abc" {
		t.Errorf("resume args = %q", resumed.Args)
	}
	for _, a := range resumed.Args {
		if a == "--session-id" || a == "--mcp-config" || a == "--model" {
			t.Errorf("unexpected %s in resume launch %q", a, resumed.Args)
		}
	}
}
