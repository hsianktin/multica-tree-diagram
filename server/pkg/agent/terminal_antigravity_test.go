package agent

import (
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAntigravityTerminalAdapterRegistered(t *testing.T) {
	if !HasTerminalAdapter("antigravity") {
		t.Fatal("antigravity has no terminal adapter")
	}
	if _, ok := terminalAdapters["antigravity"](Config{}).(TerminalSignalLogs); !ok {
		t.Fatal("antigravity adapter must expose its log as a signal source")
	}
}

func TestAntigravityTerminalLaunch(t *testing.T) {
	dir := t.TempDir()
	work := filepath.Join(dir, "work")
	if err := os.MkdirAll(filepath.Join(work, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A hooks file the workspace already had keeps its other named hooks.
	if err := os.WriteFile(filepath.Join(work, ".agents", "hooks.json"), []byte(`{"lint":{"Stop":[{"command":"true"}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &antigravityTerminalAdapter{cfg: Config{Logger: slog.Default()}}
	opts := TerminalLaunchOptions{
		Exec: ExecOptions{
			Cwd:             work,
			ResumeSessionID: "4f20e3ca-85cf-49c8-a846-30014ce9d8ad",
			Model:           "gemini-4-neon-high",
			CustomArgs:      []string{"-p", "x", "--conversation", "other", "--effort", "high", "--output-format", "json"},
		},
		SignalFile: filepath.Join(dir, "signal.jsonl"),
		StateDir:   dir,
		Logger:     slog.Default(),
	}
	launch, err := a.Launch(opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][]string{
		{"--log-file", filepath.Join(dir, "agy.log")},
		{"--model", "gemini-4-neon-high"},
		{"--conversation", "4f20e3ca-85cf-49c8-a846-30014ce9d8ad"},
		{"--add-dir", work},
		{"--effort", "high"},
	} {
		if !piContainsAdjacent(launch.Args, pair[0], pair[1]) {
			t.Errorf("args missing %q: %q", pair, launch.Args)
		}
	}
	if !slices.Contains(launch.Args, "--dangerously-skip-permissions") {
		t.Errorf("permissions are not bypassed: %q", launch.Args)
	}
	for _, banned := range []string{"-p", "other", "--output-format"} {
		if slices.Contains(launch.Args, banned) {
			t.Errorf("custom args overrode terminal ownership (%q): %q", banned, launch.Args)
		}
	}
	if logs := a.SignalLogs(opts); !slices.Equal(logs, []string{filepath.Join(dir, "agy.log")}) {
		t.Errorf("signal logs = %q", logs)
	}

	data, err := os.ReadFile(filepath.Join(work, ".agents", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var hooks map[string]map[string][]map[string]any
	if err := json.Unmarshal(data, &hooks); err != nil {
		t.Fatal(err)
	}
	if _, ok := hooks["lint"]; !ok {
		t.Error("existing named hook was dropped")
	}
	ours := hooks[antigravityTerminalHookName]
	for _, event := range []string{"SessionStart", "PreInvocation", "Stop"} {
		if len(ours[event]) != 1 {
			t.Fatalf("%s handler missing: %s", event, data)
		}
	}

	// The hook appends its payload as one line and answers with a JSON
	// object, as agy requires.
	cmd := exec.Command("sh", "-c", ours["Stop"][0]["command"].(string))
	cmd.Stdin = strings.NewReader("{\"hookEventName\":\"Stop\",\n\"terminationReason\":\"NO_TOOL_CALL\"}")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(out)) != "{}" {
		t.Errorf("hook stdout = %q", out)
	}
	signal, _ := os.ReadFile(opts.SignalFile)
	if sig, ok := a.ParseSignal([]byte(strings.TrimSpace(string(signal)))); !ok || sig.Kind != TerminalSignalTurnDone {
		t.Errorf("hook line %q parsed as %+v, %v", signal, sig, ok)
	}
}

func TestAntigravityTerminalStartup(t *testing.T) {
	a := &antigravityTerminalAdapter{}
	trust := "Accessing workspace:\n/work\nDo you trust the contents of this project?\n> Yes, I trust this folder\n  No, exit"
	if step := a.Startup(trust); step.Dialog != "project trust" || !slices.Equal(step.Keys, []string{"Enter"}) {
		t.Fatalf("trust step = %+v", step)
	}
	ready := "  Antigravity CLI 1.5.20\n> Auto mode: edits & safe commands auto-approved\n? for shortcuts      auto · Gemini 4 Neon · high"
	if step := a.Startup(ready); !step.Ready {
		t.Fatalf("ready step = %+v", step)
	}
	if step := a.Startup("  Antigravity CLI 1.5.20\n"); step.Ready || len(step.Keys) > 0 || step.Fail != "" {
		t.Fatalf("booting step = %+v", step)
	}
}

// TestAntigravityTerminalStartupWaitsForExperiments: agy draws its prompt
// before its experiment flags load, and a prompt submitted then runs without
// hooks (DEMO1-2566), so Startup holds Ready until the log shows the refresh.
func TestAntigravityTerminalStartupWaitsForExperiments(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "agy.log")
	boot := "I1208 02:48:49.474396 194 server.go:5752] Auth succeeded, refreshing features and managers\n"
	if err := os.WriteFile(logFile, []byte(boot), 0o600); err != nil {
		t.Fatal(err)
	}
	ready := "> Auto mode: edits & safe commands auto-approved\n? for shortcuts"
	a := &antigravityTerminalAdapter{logFile: logFile}
	if step := a.Startup(ready); step.Ready || len(step.Keys) > 0 || step.Fail != "" {
		t.Fatalf("prompt drawn before the experiments refresh: step = %+v, want wait", step)
	}
	refreshed := boot + "I1208 02:48:56.479608 248 experiment_manager.go:70] Experiments refreshed after login\n"
	if err := os.WriteFile(logFile, []byte(refreshed), 0o600); err != nil {
		t.Fatal(err)
	}
	if step := a.Startup(ready); !step.Ready {
		t.Fatalf("after the refresh: step = %+v, want ready", step)
	}

	// A log that never shows the line (a reworded agy) must not block
	// startup past the cap.
	stale := &antigravityTerminalAdapter{logFile: filepath.Join(t.TempDir(), "agy.log")}
	if step := stale.Startup(ready); step.Ready {
		t.Fatalf("missing log: step = %+v, want wait", step)
	}
	stale.promptShownAt = time.Now().Add(-antigravityExperimentsWait)
	if step := stale.Startup(ready); !step.Ready {
		t.Fatalf("after the cap: step = %+v, want ready", step)
	}
}

func TestAntigravityTerminalStartupRejectsUnknownConversation(t *testing.T) {
	dir := t.TempDir()
	appData := filepath.Join(dir, "antigravity-cli")
	if err := os.MkdirAll(filepath.Join(appData, "brain", "known"), 0o755); err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(dir, "agy.log")
	if err := os.WriteFile(logFile, []byte("I0630 14:19:40.582492 88197 common.go:156] CLI app data directory: "+appData+"\n"+
		"I0630 14:19:46.582492 88197 experiment_manager.go:70] Experiments refreshed after login\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ready := "? for shortcuts"
	a := &antigravityTerminalAdapter{logFile: logFile, resume: "missing"}
	step := a.Startup(ready)
	if step.Fail == "" || !resumeWasRejected("missing", "", true, step.Fail) {
		t.Fatalf("unknown conversation step = %+v; must read as a rejected resume", step)
	}
	a.resume = "known"
	if step := a.Startup(ready); !step.Ready {
		t.Fatalf("known conversation step = %+v", step)
	}
	if got := a.TranscriptPath(TerminalLaunchOptions{StateDir: dir}, "known"); got != filepath.Join(appData, "brain", "known", ".system_generated", "logs", "transcript_full.jsonl") {
		t.Fatalf("transcript path = %q", got)
	}
}

// Payloads captured from agy 1.5.20 (paths shortened).
func TestAntigravityTerminalSignals(t *testing.T) {
	a := &antigravityTerminalAdapter{}
	const conv = "4f20e3ca-85cf-49c8-a846-30014ce9d8ad"
	const transcript = "/home/u/.gemini/antigravity-cli/brain/" + conv + "/.system_generated/logs/transcript_full.jsonl"
	common := `"conversationId":"` + conv + `","transcriptPath":"` + transcript + `","cwd":"/work","modelName":"gemini-4-neon-high"`
	cases := []struct {
		line string
		kind TerminalSignalKind
		err  string
		ok   bool
	}{
		{`{"hookEventName":"SessionStart",` + common + `}`, TerminalSignalSessionStarted, "", true},
		{`{"hookEventName":"PreInvocation","initialNumSteps":1,"invocationNum":0,` + common + `}`, TerminalSignalPromptSubmitted, "", true},
		{`{"hookEventName":"PreInvocation","initialNumSteps":3,"invocationNum":1,` + common + `}`, "", "", false},
		{`{"hookEventName":"PostInvocation","invocationNum":0,` + common + `}`, "", "", false},
		{`{"hookEventName":"Stop","continuationActive":false,"error":"","executionNum":0,"fullyIdle":true,"terminationReason":"NO_TOOL_CALL",` + common + `}`, TerminalSignalTurnDone, "", true},
		{`{"hookEventName":"Stop","fullyIdle":false,"terminationReason":"NO_TOOL_CALL",` + common + `}`, "", "", false},
		{`{"hookEventName":"Stop","fullyIdle":true,"terminationReason":"USER_CANCELED",` + common + `}`, TerminalSignalTurnInterrupted, "", true},
		{`{"hookEventName":"Stop","fullyIdle":true,"terminationReason":"ERROR","error":"quota exhausted",` + common + `}`, TerminalSignalTurnFailed, "quota exhausted", true},
		{`{"hookEventName":"Stop","fullyIdle":true,"terminationReason":"MAX_TOKEN_BUDGET_EXCEEDED",` + common + `}`, TerminalSignalTurnFailed, "agy ended the turn: max_token_budget_exceeded", true},
		{`I1130 05:05:38.891471    2199 conversation_manager.go:2194] Cancelling in-progress response for conversation ` + conv, TerminalSignalTurnInterrupted, "", true},
		{`I1130 05:05:38.891529    2199 rpcs_backend.go:593] CancelCascadeInvocation requested: cascade_id="` + conv + `"`, "", "", false},
		{`not json`, "", "", false},
	}
	for _, c := range cases {
		sig, ok := a.ParseSignal([]byte(c.line))
		if ok != c.ok || sig.Kind != c.kind || sig.Error != c.err {
			t.Errorf("%s\n got %+v ok=%v; want kind=%q err=%q ok=%v", c.line, sig, ok, c.kind, c.err, c.ok)
			continue
		}
		if ok && sig.SessionID != conv {
			t.Errorf("%s\n session = %q", c.line, sig.SessionID)
		}
		if ok && strings.HasPrefix(c.line, "{") && sig.TranscriptPath != transcript {
			t.Errorf("%s\n transcript = %q", c.line, sig.TranscriptPath)
		}
	}
}

// Lines captured from agy 1.5.20's transcript_full.jsonl.
func TestAntigravityTranscriptParser(t *testing.T) {
	lines := []string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>\nRun echo\n</USER_REQUEST>"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4-neon-high","input_tokens":9951,"cache_read_tokens":0,"output_tokens":106,"thinking":"Plan it.","tool_calls":[{"name":"run_command","args":{"CommandLine":"echo hello > out.txt"}},{"name":"read_file","args":{"Path":"out.txt"}}]}`,
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","content":"Command exited with code 0.\n\nNo output from the command."}`,
		`{"step_index":3,"source":"MODEL","type":"GENERIC","status":"DONE","content":"hello"}`,
		`{"step_index":4,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4-neon-high","input_tokens":2257,"cache_read_tokens":7894,"output_tokens":24,"content":"DONE-OK"}`,
	}
	p := (&antigravityTerminalAdapter{}).NewTranscriptParser("")
	var msgs []Message
	submitted := 0
	for _, l := range lines {
		up := p.Feed([]byte(l))
		if up.PromptSubmitted {
			submitted++
		}
		msgs = append(msgs, up.Messages...)
	}
	if submitted != 1 {
		t.Fatalf("prompt submits = %d", submitted)
	}
	want := []struct {
		typ          MessageType
		tool, callID string
		content      string
	}{
		{MessageThinking, "", "", "Plan it."},
		{MessageToolUse, "run_command", "agy-1-0", ""},
		{MessageToolUse, "read_file", "agy-1-1", ""},
		{MessageToolResult, "run_command", "agy-1-0", "Command exited with code 0.\n\nNo output from the command."},
		{MessageToolResult, "read_file", "agy-1-1", "hello"},
		{MessageText, "", "", "DONE-OK"},
	}
	if len(msgs) != len(want) {
		t.Fatalf("messages = %+v", msgs)
	}
	for i, w := range want {
		m := msgs[i]
		got := m.Content
		if m.Type == MessageToolResult {
			got = m.Output
		}
		if m.Type != w.typ || m.Tool != w.tool || m.CallID != w.callID || got != w.content {
			t.Errorf("message %d = %+v; want %+v", i, m, w)
		}
	}
	if msgs[1].Input["CommandLine"] != "echo hello > out.txt" {
		t.Errorf("tool input = %+v", msgs[1].Input)
	}
	if p.LastAssistantText() != "DONE-OK" {
		t.Errorf("last = %q", p.LastAssistantText())
	}
	u := p.Usage()["gemini-4-neon-high"]
	if u.InputTokens != 12208 || u.OutputTokens != 130 || u.CacheReadTokens != 7894 {
		t.Errorf("usage = %+v", p.Usage())
	}
}
