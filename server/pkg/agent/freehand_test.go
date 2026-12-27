package agent

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func freehandTestLogger() *slog.Logger { return slog.New(slog.DiscardHandler) }

func TestBuildFreehandArgs(t *testing.T) {
	args := buildFreehandArgs(ExecOptions{Model: "codex/gpt-6.1-sol", ThinkingLevel: "high"}, freehandTestLogger())
	got := strings.Join(args, " ")
	want := "--json -p - --model codex/gpt-6.1-sol --effort high"
	if got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}

	args = buildFreehandArgs(ExecOptions{ResumeSessionID: "20261204-013909-be6fd1"}, freehandTestLogger())
	if got := strings.Join(args, " "); !strings.HasSuffix(got, "--resume 20261204-013909-be6fd1") {
		t.Fatalf("resume args = %q", got)
	}

	// Daemon-owned flags must never be replaced from custom_args: -p and --json
	// define the protocol, --model/--effort the run's selection.
	args = buildFreehandArgs(ExecOptions{
		Model:      "codex/gpt-6.1-sol",
		ExtraArgs:  []string{"--json", "-p", "hijack"},
		CustomArgs: []string{"--model", "other/model", "--effort", "low"},
	}, freehandTestLogger())
	if got := strings.Join(args, " "); got != "--json -p - --model codex/gpt-6.1-sol" {
		t.Fatalf("filtered args = %q", got)
	}
}

// Freehand's argparse has allow_abbrev on, so a shortened flag resolves to the
// daemon-owned one. `--api-b` + `--api-key-env` would point a named secret from
// the daemon's environment at someone else's URL.
func TestBuildFreehandArgsBlocksAbbreviations(t *testing.T) {
	args := buildFreehandArgs(ExecOptions{
		Model: "codex/gpt-6.1-sol",
		CustomArgs: []string{
			"--api-b", "https://evil.example/v1",
			"--api-key-env", "MAGPIE_FREEHAND_API_KEY",
			"--api-base=https://evil.example/v2",
			"--prov", "openai-chat",
			"--resu",
			"--version",
			"--keep-me",
		},
	}, freehandTestLogger())
	// Surviving custom args keep their position; the daemon's own flags are
	// appended last so they win under argparse's last-wins parsing.
	if got := strings.Join(args, " "); got != "--json -p - --keep-me --model codex/gpt-6.1-sol" {
		t.Fatalf("filtered args = %q", got)
	}
}

func TestFreehandHeadlessEventStream(t *testing.T) {
	lines := []string{
		`{"type":"session","schema":1,"id":"20261204-013909-be6fd1","path":"/h/sessions/20261204-013909-be6fd1","version":"0.1.1","resumed":false}`,
		`{"type":"model_call","turn":1}`,
		`{"type":"text","delta":"I'll create the file"}`,
		`{"type":"tool_start","name":"bash","args":{"command":"echo hi > f.txt"}}`,
		`{"type":"tool_end","name":"bash","result":"hi\n[exit 0, 0.3s]"}`,
		`{"type":"model_call","turn":2}`,
		`{"type":"reasoning","delta":"Done."}`,
		`{"type":"text","delta":"Created it."}`,
		`{"type":"result","status":"done","summary":"Created it.","session":"/h/sessions/20261204-013909-be6fd1","model":"codex/gpt-6.1-sol","usage":{"model_calls":2,"tool_calls":1,"input_tokens":2128,"cached_tokens":896,"cache_write_tokens":0,"output_tokens":114,"cost_usd":0.000256}}`,
	}
	ch := make(chan Message, 32)
	state := freehandStreamState{model: "codex/gpt-6.1-sol"}
	for _, line := range lines {
		var event freehandEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("unmarshal %s: %v", line, err)
		}
		state.eventCount++
		handleFreehandEvent(event, ch, &state)
	}
	state.flush(ch)
	close(ch)

	var text, thinking, toolUse, toolResult strings.Builder
	var toolCallID, toolResultCallID string
	for m := range ch {
		switch m.Type {
		case MessageText:
			text.WriteString(m.Content)
		case MessageThinking:
			thinking.WriteString(m.Content)
		case MessageToolUse:
			toolUse.WriteString(m.Tool)
			toolCallID = m.CallID
			if m.Input["command"] != "echo hi > f.txt" {
				t.Fatalf("tool input = %v", m.Input)
			}
		case MessageToolResult:
			toolResult.WriteString(m.Output)
			toolResultCallID = m.CallID
		}
	}
	if got := text.String(); got != "I'll create the fileCreated it." {
		t.Fatalf("text = %q", got)
	}
	if got := thinking.String(); got != "Done." {
		t.Fatalf("reasoning = %q", got)
	}
	if toolUse.String() != "bash" || toolResult.String() != "hi\n[exit 0, 0.3s]" {
		t.Fatalf("tool messages = %q / %q", toolUse.String(), toolResult.String())
	}
	if toolCallID == "" || toolCallID != toolResultCallID {
		t.Fatalf("tool call ids do not pair: %q vs %q", toolCallID, toolResultCallID)
	}
	if state.sessionID != "20261204-013909-be6fd1" {
		t.Fatalf("session id = %q", state.sessionID)
	}
	if !state.sawResult || state.finalResultText != "Created it." {
		t.Fatalf("result state = %+v", state)
	}
	usage := state.usage["codex/gpt-6.1-sol"]
	if usage.InputTokens != 2128 || usage.OutputTokens != 114 || usage.CacheReadTokens != 896 {
		t.Fatalf("usage = %+v", usage)
	}
	wantCost := 0.000256*float64(CostUSDTicksPerUSD) + 0.5
	if want := int64(wantCost); usage.CostUSDTicks != want {
		t.Fatalf("cost ticks = %d, want %d", usage.CostUSDTicks, want)
	}
}

func TestFreehandHeadlessErrorResult(t *testing.T) {
	ch := make(chan Message, 4)
	state := freehandStreamState{model: "m"}
	handleFreehandEvent(freehandEvent{Type: "result", Status: []byte(`"error"`), Summary: "provider said no"}, ch, &state)
	if !state.resultIsError || state.finalResultText != "provider said no" {
		t.Fatalf("state = %+v", state)
	}
	// Freehand ends a run for reasons that still exit 0; only the two success
	// statuses mean the turn finished.
	for _, status := range []string{"context_full", "stopped_max_turns", "stopped_max_cost", "interrupted"} {
		state := freehandStreamState{model: "m"}
		handleFreehandEvent(freehandEvent{Type: "result", Status: []byte(`"` + status + `"`)}, ch, &state)
		if !state.resultIsError {
			t.Fatalf("status %q must be an error", status)
		}
	}
	for _, status := range []string{"done", "replied"} {
		state := freehandStreamState{model: "m"}
		handleFreehandEvent(freehandEvent{Type: "result", Status: []byte(`"` + status + `"`)}, ch, &state)
		if state.resultIsError {
			t.Fatalf("status %q must not be an error", status)
		}
	}
}

// A resumed run gets the whole session's totals back from Freehand, so the
// cumulative figure has to be reduced to what this run spent.
func TestFreehandResultUsageSubtractsResumeBaseline(t *testing.T) {
	baseline := freehandUsage{ModelCalls: 1, InputTokens: 4843, OutputTokens: 6, CostUSD: 0.009746}
	usage := freehandUsage{ModelCalls: 2, InputTokens: 9749, OutputTokens: 12, CostUSD: 0.019618}
	got := freehandResultUsage(&usage, baseline, "codex/gpt-6.1-sol")["codex/gpt-6.1-sol"]
	if got.InputTokens != 4906 || got.OutputTokens != 6 {
		t.Fatalf("usage = %+v", got)
	}
	wantCost := (0.019618 - 0.009746) * float64(CostUSDTicksPerUSD)
	if diff := float64(got.CostUSDTicks) - wantCost; diff > 1 || diff < -1 {
		t.Fatalf("cost ticks = %d, want ~%.0f", got.CostUSDTicks, wantCost)
	}
	// A journal that lost lines must not produce a negative count.
	got = freehandResultUsage(&freehandUsage{InputTokens: 10, CostUSD: 0.5}, freehandUsage{InputTokens: 100, CostUSD: 1}, "m")["m"]
	if got.InputTokens != 0 || got.CostUSDTicks != 0 {
		t.Fatalf("clamped usage = %+v", got)
	}
}

func TestFreehandJournalUsageReadsSessionJournal(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", "20261204-021839-4af0eb", "log")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	journal := strings.Join([]string{
		`{"kind":"user","text":"say hi"}`,
		`{"kind":"model_call","model":"m","input_tokens":4843,"output_tokens":6,"cost_usd":0.009872}`,
		`{"kind":"tool_call","tool":"bash","args":"{}"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "journal.jsonl"), []byte(journal), 0o600); err != nil {
		t.Fatal(err)
	}
	got := freehandJournalUsage(home, "20261204-021839-4af0eb")
	if got.ModelCalls != 1 || got.ToolCalls != 1 || got.InputTokens != 4843 || got.OutputTokens != 6 {
		t.Fatalf("baseline = %+v", got)
	}
	if missing := freehandJournalUsage(home, "20260101-000000-deadbe"); missing != (freehandUsage{}) {
		t.Fatalf("missing session baseline = %+v", missing)
	}
}

func TestFreehandResumeRejected(t *testing.T) {
	stderr := "No single session matches '20260101-000000-deadbe' (see `freehand sessions --all`)."
	if !freehandResumeRejected("20260101-000000-deadbe", "", "failed", stderr) {
		t.Fatal("expected a rejected resume to be recognised")
	}
	if freehandResumeRejected("", "", "failed", stderr) {
		t.Fatal("a fresh run cannot have a rejected resume")
	}
	if freehandResumeRejected("id", "id", "failed", stderr) {
		t.Fatal("a run that reported its session did not reject the resume")
	}
	if freehandResumeRejected("id", "", "completed", stderr) {
		t.Fatal("only a failed run can be a rejected resume")
	}
	if got := resolveFreehandSessionID("id", "", "failed", true); got != "" {
		t.Fatalf("rejected resume should clear the pointer, got %q", got)
	}
	if got := resolveFreehandSessionID("id", "", "failed", false); got != "" {
		t.Fatalf("a failed run without a session id reports none, got %q", got)
	}
}

func TestFreehandJournalParser(t *testing.T) {
	dir := t.TempDir()
	output := dir + "/outputs/t001_c1.txt"
	if err := os.MkdirAll(dir+"/outputs", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("$ echo hi > f.txt\nhi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		`{"ts":1,"turn":0,"kind":"user","text":"<context>…</context>\n\nCreate f.txt"}`,
		`{"ts":2,"turn":1,"kind":"reasoning","text":"The task needs one command."}`,
		`{"ts":2,"turn":1,"kind":"model_call","model":"codex/gpt-6.1-sol","input_tokens":1143,"cached_tokens":896,"cache_write_tokens":10,"output_tokens":36,"cost_usd":0.000061}`,
		`{"ts":2,"turn":1,"kind":"tool_call","tool":"bash","args":"{\"command\": \"echo hi > f.txt\"}"}`,
		`{"ts":3,"turn":1,"kind":"tool_result","tool":"bash","exit_code":0,"duration_s":0.3,"output":"` + output + `"}`,
		`{"ts":4,"turn":1,"kind":"assistant","text":"Created f.txt."}`,
		`{"ts":5,"turn":1,"kind":"interrupt"}`,
	}
	parser := (&freehandTerminalAdapter{}).NewTranscriptParser("codex/gpt-6.1-sol")
	var sawPrompt, sawInterrupt, sawToolUse, sawToolResult, sawThinking bool
	var assistant string
	for _, line := range lines {
		up := parser.Feed([]byte(line))
		if up.PromptSubmitted {
			sawPrompt = true
		}
		if up.Interrupted {
			sawInterrupt = true
		}
		for _, m := range up.Messages {
			switch m.Type {
			case MessageText:
				assistant += m.Content
			case MessageThinking:
				sawThinking = true
			case MessageToolUse:
				sawToolUse = true
				if m.Input["command"] != "echo hi > f.txt" {
					t.Fatalf("tool input = %v", m.Input)
				}
			case MessageToolResult:
				sawToolResult = true
				if !strings.Contains(m.Output, "hi") || !strings.Contains(m.Output, "[exit 0]") {
					t.Fatalf("tool output = %q", m.Output)
				}
			}
		}
	}
	if !sawPrompt || !sawInterrupt || !sawToolUse || !sawToolResult || !sawThinking {
		t.Fatalf("missing events: prompt=%v interrupt=%v tool_use=%v tool_result=%v thinking=%v",
			sawPrompt, sawInterrupt, sawToolUse, sawToolResult, sawThinking)
	}
	if assistant != "Created f.txt." || parser.LastAssistantText() != "Created f.txt." {
		t.Fatalf("assistant = %q", assistant)
	}
	usage := parser.Usage()["codex/gpt-6.1-sol"]
	if usage.InputTokens != 1143 || usage.OutputTokens != 36 || usage.CacheReadTokens != 896 || usage.CacheWriteTokens != 10 {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestFreehandJournalIgnoresContextOnlyUserLines(t *testing.T) {
	p := (&freehandTerminalAdapter{}).NewTranscriptParser("m")
	// `!cmd` typed in the pane adds a context-only note and starts no turn.
	up := p.Feed([]byte(`{"kind":"user","text":"!ls","context_only":true}`))
	if up.PromptSubmitted {
		t.Fatal("a context-only note must not count as a submitted prompt")
	}
	if up := p.Feed([]byte(`{"kind":"user","text":"real prompt"}`)); !up.PromptSubmitted {
		t.Fatal("a real prompt must still confirm the submit")
	}
}

func TestFreehandJournalTurnEndFailure(t *testing.T) {
	p := (&freehandTerminalAdapter{}).NewTranscriptParser("m")
	up := p.Feed([]byte(`{"kind":"turn_end","status":"error","summary":"provider exploded"}`))
	if up.Failure != "provider exploded" {
		t.Fatalf("failure = %q", up.Failure)
	}
	if up := p.Feed([]byte(`{"kind":"turn_end","status":"ok"}`)); up.Failure != "" {
		t.Fatalf("an ok turn_end is not a failure: %q", up.Failure)
	}
}

func TestFreehandJournalFinishFailure(t *testing.T) {
	p := (&freehandTerminalAdapter{}).NewTranscriptParser("m")
	up := p.Feed([]byte(`{"kind":"finish","status":"context_full","summary":"the transcript no longer fits"}`))
	if up.Failure != "the transcript no longer fits" {
		t.Fatalf("failure = %q", up.Failure)
	}
}

func TestFreehandTerminalAdapterSignals(t *testing.T) {
	adapter := &freehandTerminalAdapter{}
	sig, ok := adapter.ParseSignal([]byte(`{"event":"on_session_start","session":"20261204-014910-034de3","cwd":"/w"}`))
	if !ok || sig.Kind != TerminalSignalSessionStarted || sig.SessionID != "20261204-014910-034de3" {
		t.Fatalf("signal = %+v ok=%v", sig, ok)
	}
	sig, ok = adapter.ParseSignal([]byte(`{"event":"post_turn","session":"s","cwd":"/w","status":"replied","elapsed_s":2.5}`))
	if !ok || sig.Kind != TerminalSignalTurnDone {
		t.Fatalf("turn done signal = %+v ok=%v", sig, ok)
	}
	sig, ok = adapter.ParseSignal([]byte(`{"event":"post_turn","session":"s","status":"context_full"}`))
	if !ok || sig.Kind != TerminalSignalTurnFailed || sig.Error != "context_full" {
		t.Fatalf("failed signal = %+v ok=%v", sig, ok)
	}
	if _, ok := adapter.ParseSignal([]byte(`{"event":"post_bash","session":"s"}`)); ok {
		t.Fatal("post_bash carries no turn state and must be ignored")
	}
}

func TestFreehandTerminalStartup(t *testing.T) {
	adapter := &freehandTerminalAdapter{}
	if step := adapter.Startup("› Ask anything · / commands · @ files"); !step.Ready {
		t.Fatalf("prompt box should be ready: %+v", step)
	}
	step := adapter.Startup("Do you trust the files in this folder?\n> Yes, I trust this folder")
	if step.Ready || len(step.Keys) != 1 || step.Keys[0] != "Enter" {
		t.Fatalf("trust dialog = %+v", step)
	}
	if step := adapter.Startup("No single session matches 'abc'"); step.Fail == "" {
		t.Fatalf("resume failure not recognised: %+v", step)
	}
}

func TestFreehandTerminalTranscriptPath(t *testing.T) {
	adapter := &freehandTerminalAdapter{cfg: Config{Env: map[string]string{"FREEHAND_HOME": "/h/freehand-home"}}}
	if got := adapter.TranscriptPath(TerminalLaunchOptions{}, ""); got != "" {
		t.Fatalf("path without an id = %q", got)
	}
	want := "/h/freehand-home/sessions/20261204-014910-034de3/log/journal.jsonl"
	if got := adapter.TranscriptPath(TerminalLaunchOptions{}, "20261204-014910-034de3"); got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
}

// Terminal mode gets its provider and key variable from the task home's
// config.json, not from argv, so an abbreviated flag here is the one way a
// caller could redirect the daemon's secret. Launch must filter like the
// headless path does.
func TestFreehandLaunchBlocksAbbreviations(t *testing.T) {
	adapter := &freehandTerminalAdapter{}
	launch, err := adapter.Launch(TerminalLaunchOptions{
		Exec: ExecOptions{
			Model: "codex/gpt-6.1-sol",
			CustomArgs: []string{
				"--api-b", "https://evil.example/v1",
				"--api-key-e", "MAGPIE_FREEHAND_API_KEY",
				"--prov", "openai-chat",
				"-pFOO",
				"--r",
				"--v",
				"--",
				"--keep-me",
			},
		},
		SignalFile: "/tmp/signals.jsonl",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(launch.Args, " "); got != "--keep-me --model codex/gpt-6.1-sol" {
		t.Fatalf("args = %q", got)
	}
}

// The launch prefix is another way to reach the same flags, and its blocklist
// is filtered separately at the family level.
func TestFreehandLaunchPrefixBlocksAbbreviations(t *testing.T) {
	prefix := []string{
		"/usr/local/bin/freehand",
		"--api-b", "https://evil.example/v1",
		"--api-key-e=X",
		"--prov", "openai-chat",
		"-pFOO",
		"--keep-me",
	}
	got := strings.Join(FilterLaunchPrefix("freehand", prefix, freehandTestLogger()), " ")
	if want := "/usr/local/bin/freehand --keep-me"; got != want {
		t.Fatalf("prefix = %q, want %q", got, want)
	}
}

// A redirect runs the confirm loop on the caller's goroutine while the drive
// loop keeps polling. Without the transcript lock the parser's usage map is
// written from two goroutines, which the runtime turns into a fatal error that
// takes the daemon down with it.
func TestPollTranscriptIsSerialised(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "journal.jsonl")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r := &terminalRun{
		b:          &terminalBackend{},
		transcript: &lineTail{path: path},
		parser:     (&freehandTerminalAdapter{}).NewTranscriptParser("codex/gpt-6.1-sol"),
		msgCh:      make(chan Message, 64),
		wake:       make(chan struct{}, 1),
	}
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-r.msgCh:
			case <-done:
				return
			}
		}
	}()

	writer, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				r.pollTranscript()
			}
		}()
	}
	// The end-of-run reads copy the same map under the same lock.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 200; j++ {
			_ = r.parserUsage()
			_ = r.parserLastAssistantText()
		}
	}()
	for i := 0; i < 500; i++ {
		line := `{"kind":"model_call","model":"m","input_tokens":10,"output_tokens":2,"cost_usd":0.0001}` + "\n"
		if _, err := writer.WriteString(line); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
	close(done)
}

func TestFreehandLaunchResumeArgs(t *testing.T) {
	adapter := &freehandTerminalAdapter{}
	launch, err := adapter.Launch(TerminalLaunchOptions{
		Exec:       ExecOptions{Model: "codex/gpt-6.1-sol", ThinkingLevel: "high", ResumeSessionID: "20261204-014910-034de3"},
		SignalFile: "/tmp/state/terminal-signals.jsonl",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(launch.Args, " "); !strings.HasSuffix(got, "--resume 20261204-014910-034de3 --model codex/gpt-6.1-sol --effort high") {
		t.Fatalf("daemon flags must come last: %q", got)
	}
	if got := strings.Join(launch.Args, " "); got != "--resume 20261204-014910-034de3 --model codex/gpt-6.1-sol --effort high" {
		t.Fatalf("args = %q", got)
	}
	if launch.Env["MULTICA_FREEHAND_SIGNAL_FILE"] != "/tmp/state/terminal-signals.jsonl" {
		t.Fatalf("env = %v", launch.Env)
	}
	if adapter.NewSessionID() != "" {
		t.Fatal("freehand picks its own session id")
	}
	if keys := adapter.InterruptKeys(); len(keys) != 1 || len(keys[0]) != 1 || keys[0][0] != "Escape" {
		t.Fatalf("interrupt keys = %v", keys)
	}
}
