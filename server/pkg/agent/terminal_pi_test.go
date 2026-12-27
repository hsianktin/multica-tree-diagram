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
)

func TestPiTerminalAdapterRegistered(t *testing.T) {
	if !HasTerminalAdapter("pi") {
		t.Fatal("Pi has no terminal adapter")
	}
}

func TestPiTerminalLaunchOwnsInteractiveLifecycle(t *testing.T) {
	dir := t.TempDir()
	a := &piTerminalAdapter{cfg: Config{Logger: slog.Default()}}
	launch, err := a.Launch(TerminalLaunchOptions{
		Exec: ExecOptions{
			ResumeSessionID:        "/sessions/prior.jsonl",
			Model:                  "openai/gpt-5",
			ThinkingLevel:          "high",
			CustomArgs:             []string{"--no-extensions", "--no-approve", "--session-id", "wrong", "--exclude-tools", "ask_question"},
			ActivationSystemPrompt: "manager policy canary",
		},
		SignalFile: filepath.Join(dir, "signals.jsonl"),
		StateDir:   dir,
		Logger:     slog.Default(),
	})
	if err != nil {
		t.Fatal(err)
	}
	wantPairs := [][]string{
		{"--session", "/sessions/prior.jsonl"},
		{"--append-system-prompt", "manager policy canary"},
		{"--model", "openai/gpt-5"},
		{"--thinking", "high"},
		{"--tui-mode", "regular"},
		{"--exclude-tools", "ask_question"},
	}
	for _, pair := range wantPairs {
		if !piContainsAdjacent(launch.Args, pair[0], pair[1]) {
			t.Errorf("args missing %q: %q", pair, launch.Args)
		}
	}
	if !slices.Contains(launch.Args, "--approve") || !slices.Contains(launch.Args, "--extension") {
		t.Fatalf("args do not enable managed trust/hook: %q", launch.Args)
	}
	if slices.Contains(launch.Args, "--no-approve") || slices.Contains(launch.Args, "wrong") {
		t.Fatalf("custom args overrode terminal ownership: %q", launch.Args)
	}
	if launch.Env["MULTICA_PI_SESSION_BINDING"] != "/sessions/prior.jsonl" {
		t.Fatalf("binding = %q", launch.Env["MULTICA_PI_SESSION_BINDING"])
	}
	extension := launch.Args[len(launch.Args)-1]
	data, err := os.ReadFile(extension)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `pi.on("agent_settled"`) {
		t.Fatal("hook extension does not report settled turns")
	}
}

func TestPiTerminalStartup(t *testing.T) {
	a := &piTerminalAdapter{}
	if step := a.Startup("Trust project folder?\n → Trust\n Trust parent folder"); step.Dialog != "project trust" || !slices.Equal(step.Keys, []string{"Enter"}) {
		t.Fatalf("trust step = %#v", step)
	}
	if step := a.Startup("▀▀█ v1.5.0\nescape interrupt · ctrl+c/ctrl+d clear/exit"); !step.Ready {
		t.Fatalf("ready step = %#v", step)
	}
	if step := a.Startup("Error: session not found"); step.Fail == "" {
		t.Fatalf("resume failure step = %#v", step)
	}
}

func TestPiTerminalStartupUsesSessionSignalOnResume(t *testing.T) {
	dir := t.TempDir()
	signal := filepath.Join(dir, "signal.jsonl")
	a := &piTerminalAdapter{signalFile: signal}
	resumeScreen := "previous conversation\n~/task/workdir\ngpt-5.6-sol • high"
	if got := a.Startup(resumeScreen); got.Ready || got.Fail != "" {
		t.Fatalf("resume screen without lifecycle signal: %+v", got)
	}
	if err := os.WriteFile(signal, []byte("{\"kind\":\"session_started\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := a.Startup(resumeScreen); !got.Ready || got.Fail != "" {
		t.Fatalf("resume screen with lifecycle signal: %+v", got)
	}
	if got := a.Startup("Trust project folder?"); got.Ready || len(got.Keys) == 0 {
		t.Fatalf("trust dialog with lifecycle signal: %+v", got)
	}
	if got := a.Startup("Error: session not found"); got.Ready || got.Fail == "" {
		t.Fatalf("resume failure with lifecycle signal: %+v", got)
	}
}

func TestPiTerminalHookCachesTranscriptBeforeSettle(t *testing.T) {
	if strings.Contains(piTerminalHookExtension, `pi.on("agent_settled", (event, ctx)`) {
		t.Fatal("settle hook still reads the callback context after session replacement")
	}
	for _, want := range []string{
		`let transcriptPath = ""`,
		`refreshTranscript(ctx); emit("session_started")`,
		`refreshTranscript(ctx); emit("prompt_submitted")`,
		`pi.on("agent_settled", (event)`,
		`emit("turn_done")`,
	} {
		if !strings.Contains(piTerminalHookExtension, want) {
			t.Fatalf("hook missing %q", want)
		}
	}
}

func TestPiTerminalHookIsolatesTranscriptAcrossExtensionGenerations(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal("node is required to exercise the generated Pi extension")
	}
	dir := t.TempDir()
	hookPath := filepath.Join(dir, "pi-terminal-hook.mjs")
	signalPath := filepath.Join(dir, "signals.jsonl")
	if err := os.WriteFile(hookPath, []byte(piTerminalHookExtension), 0o600); err != nil {
		t.Fatal(err)
	}
	harness := `import hook from "./pi-terminal-hook.mjs";

class MockPi {
  constructor() { this.handlers = new Map(); }
  on(name, handler) { this.handlers.set(name, handler); }
  async fire(name, event, ctx) { await this.handlers.get(name)(event, ctx); }
}
const context = (path) => ({ sessionManager: { getSessionFile: () => path } });
const first = new MockPi();
hook(first);
await first.fire("session_start", {}, context("/sessions/old.jsonl"));
const second = new MockPi();
hook(second);
await second.fire("session_start", {}, context("/sessions/new.jsonl"));
await first.fire("agent_before_settle", { outcome: "completed" });
await first.fire("agent_settled", { aborted: false });
`
	harnessPath := filepath.Join(dir, "harness.mjs")
	if err := os.WriteFile(harnessPath, []byte(harness), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, harnessPath)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"MULTICA_PI_SIGNAL_FILE="+signalPath,
		"MULTICA_PI_SESSION_BINDING=test-binding",
	)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("run Pi extension harness: %v\n%s", err, output)
	}
	data, err := os.ReadFile(signalPath)
	if err != nil {
		t.Fatal(err)
	}
	var signals []struct {
		Kind           string `json:"kind"`
		TranscriptPath string `json:"transcript_path"`
	}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var signal struct {
			Kind           string `json:"kind"`
			TranscriptPath string `json:"transcript_path"`
		}
		if err := json.Unmarshal([]byte(line), &signal); err != nil {
			t.Fatalf("decode signal %q: %v", line, err)
		}
		signals = append(signals, signal)
	}
	last := signals[len(signals)-1]
	if last.Kind != "turn_done" || last.TranscriptPath != "/sessions/old.jsonl" {
		t.Fatalf("old generation settled with wrong signal: %+v (all: %+v)", last, signals)
	}
}

func TestPiTerminalSignals(t *testing.T) {
	a := &piTerminalAdapter{}
	line := []byte(`{"kind":"turn_done","session_id":"binding","transcript_path":"/sessions/run.jsonl"}`)
	sig, ok := a.ParseSignal(line)
	if !ok || sig.Kind != TerminalSignalTurnDone || sig.SessionID != "binding" || sig.TranscriptPath != "/sessions/run.jsonl" {
		t.Fatalf("signal = %#v, %v", sig, ok)
	}
	if _, ok := a.ParseSignal([]byte(`{"kind":"unknown"}`)); ok {
		t.Fatal("unknown signal accepted")
	}
}

func TestPiTranscriptParser(t *testing.T) {
	p := &piTranscriptParser{tools: make(map[string]string)}
	lines := []string{
		`{"type":"session","id":"session-1"}`,
		`{"type":"message","message":{"role":"user","content":[{"type":"text","text":"hello"}]}}`,
		`{"type":"message","message":{"role":"assistant","model":"openai/gpt-5","content":[{"type":"thinking","thinking":"check"},{"type":"text","text":"answer"},{"type":"toolCall","id":"call-1","name":"read","arguments":{"path":"x"}}],"usage":{"input":12,"output":3,"cacheRead":8,"cacheWrite":2}}}`,
		`{"type":"message","message":{"role":"toolResult","toolCallId":"call-1","content":[{"type":"text","text":"contents"}]}}`,
	}
	var updates []TranscriptUpdate
	for _, line := range lines {
		updates = append(updates, p.Feed([]byte(line)))
	}
	if updates[0].SessionID != "session-1" || !updates[1].PromptSubmitted {
		t.Fatalf("session/prompt updates = %#v %#v", updates[0], updates[1])
	}
	if p.LastAssistantText() != "answer" {
		t.Fatalf("last text = %q", p.LastAssistantText())
	}
	usage := p.Usage()["openai/gpt-5"]
	if usage.InputTokens != 12 || usage.OutputTokens != 3 || usage.CacheReadTokens != 8 || usage.CacheWriteTokens != 2 {
		t.Fatalf("usage = %#v", usage)
	}
	encoded, _ := json.Marshal(updates[2].Messages)
	for _, want := range []string{"thinking", "answer", "call-1", "read"} {
		if !strings.Contains(string(encoded), want) {
			t.Errorf("assistant update missing %q: %s", want, encoded)
		}
	}
	if got := updates[3].Messages[0]; got.Type != MessageToolResult || got.CallID != "call-1" || got.Tool != "read" || got.Output != "contents" {
		t.Fatalf("tool result = %#v", got)
	}
}

func piContainsAdjacent(args []string, first, second string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == first && args[i+1] == second {
			return true
		}
	}
	return false
}
