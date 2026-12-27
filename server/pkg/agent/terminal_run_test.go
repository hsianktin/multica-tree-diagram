//go:build !windows

package agent

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLineTail(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "signal.jsonl")
	tail := &lineTail{path: path}
	if got := tail.poll(); len(got) != 0 {
		t.Fatalf("missing file: %q", got)
	}
	appendFile(t, path, "one\ntw")
	if got := tail.poll(); len(got) != 1 || string(got[0]) != "one" {
		t.Fatalf("first poll: %q", got)
	}
	appendFile(t, path, "o\n\n  three  \n")
	got := tail.poll()
	if len(got) != 2 || string(got[0]) != "two" || string(got[1]) != "three" {
		t.Fatalf("second poll: %q", got)
	}
	if got := tail.poll(); len(got) != 0 {
		t.Fatalf("nothing new: %q", got)
	}
	// Truncation restarts from the top.
	if err := os.WriteFile(path, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := tail.poll(); len(got) != 1 || string(got[0]) != "x" {
		t.Fatalf("after truncate: %q", got)
	}
	// An offset taken at start skips history (a resumed transcript).
	appendFile(t, path, "new\n")
	resumed := &lineTail{path: path, offset: 2}
	if got := resumed.poll(); len(got) != 1 || string(got[0]) != "new" {
		t.Fatalf("resumed tail: %q", got)
	}
}

func appendFile(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

func TestTerminalLaunchScript(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	script := filepath.Join(dir, "launch.sh")
	out := filepath.Join(dir, "out")
	env := []string{"A=plain", "B=it's \"quoted\" $HOME", "TERM=daemon-term", "bad-key=x", "MULTI=line1\nline2"}
	argv := []string{"/bin/sh", "-c", `printf '%s|%s|%s|%s|%s' "$A" "$B" "$TERM" "$MULTI" "$1" > "$0"`, out, "arg with 'quote'"}
	if err := os.WriteFile(script, []byte(terminalLaunchScript(env, argv)), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("env", "-i", "TERM=pane-term", "/bin/sh", script)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("launch script: %v: %s", err, b)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	want := `plain|it's "quoted" $HOME|pane-term|line1` + "\n" + `line2|arg with 'quote'`
	if string(data) != want {
		t.Fatalf("got %q\nwant %q", data, want)
	}
	if _, err := os.Stat(script); !os.IsNotExist(err) {
		t.Fatal("launch script must delete itself: it holds the task's secrets")
	}
}

// fakeTerminalAdapter drives a tiny shell "CLI" so the runner can be tested
// in real tmux without an agent: it draws a prompt, reads lines, and reports
// each through a signal file and a transcript the way a real adapter's hooks
// would.
//
// With discover set it behaves like a CLI that picks its own session id
// (codex, kimi): nothing is pinned, the id arrives in a session-start signal,
// and every turn also emits a foreign session's turn-done (codex's
// title-generation pseudo-turn) that the runner must ignore.
//
// With sideLog set it reports an interrupted turn only through a
// TerminalSignalLogs file, the way agy logs a cancel without a hook.
type fakeTerminalAdapter struct {
	script   string
	discover bool
	sideLog  bool
}

func (f *fakeTerminalAdapter) SignalLogs(opts TerminalLaunchOptions) []string {
	if !f.sideLog {
		return nil
	}
	return []string{filepath.Join(opts.StateDir, "side.log")}
}

func (f *fakeTerminalAdapter) NewSessionID() string {
	if f.discover {
		return ""
	}
	return "fake-session"
}
func (f *fakeTerminalAdapter) InterruptKeys() [][]string {
	return [][]string{{"C-c"}}
}
func (f *fakeTerminalAdapter) Launch(opts TerminalLaunchOptions) (TerminalLaunch, error) {
	sid := opts.SessionID
	if sid == "" {
		sid = opts.Exec.ResumeSessionID
	}
	if sid == "" {
		sid = "picked-by-cli"
	}
	env := map[string]string{"FAKE_SIGNAL": opts.SignalFile}
	if logs := f.SignalLogs(opts); len(logs) > 0 {
		env["FAKE_SIDE_LOG"] = logs[0]
	}
	return TerminalLaunch{Args: []string{f.script, sid}, Env: env}, nil
}
func (f *fakeTerminalAdapter) Startup(screen string) TerminalStartupStep {
	if claudePromptReady(screen) {
		return TerminalStartupStep{Ready: true}
	}
	if strings.Contains(screen, "Trust? [y]") {
		return TerminalStartupStep{Keys: []string{"y", "Enter"}, Dialog: "trust"}
	}
	return TerminalStartupStep{}
}
func (f *fakeTerminalAdapter) ParseSignal(line []byte) (TerminalSignal, bool) {
	var p struct{ Ev, Last, Sid string }
	if json.Unmarshal(line, &p) != nil {
		return TerminalSignal{}, false
	}
	switch p.Ev {
	case "start":
		return TerminalSignal{Kind: TerminalSignalSessionStarted, SessionID: p.Sid}, true
	case "submit":
		return TerminalSignal{Kind: TerminalSignalPromptSubmitted, SessionID: p.Sid}, true
	case "done":
		return TerminalSignal{Kind: TerminalSignalTurnDone, LastMessage: p.Last, SessionID: p.Sid}, true
	case "intr":
		return TerminalSignal{Kind: TerminalSignalTurnInterrupted, SessionID: p.Sid}, true
	}
	return TerminalSignal{}, false
}
func (f *fakeTerminalAdapter) TranscriptPath(opts TerminalLaunchOptions, sid string) string {
	if sid == "" {
		return ""
	}
	return filepath.Join(opts.Exec.Cwd, sid+".jsonl")
}
func (f *fakeTerminalAdapter) NewTranscriptParser(string) TranscriptParser {
	return &fakeTranscriptParser{}
}

type fakeTranscriptParser struct{ last string }

func (p *fakeTranscriptParser) Feed(line []byte) TranscriptUpdate {
	var e struct {
		Text        string
		Interrupted bool
	}
	if json.Unmarshal(line, &e) != nil {
		return TranscriptUpdate{}
	}
	if e.Interrupted {
		return TranscriptUpdate{Interrupted: true}
	}
	if e.Text == "" {
		return TranscriptUpdate{}
	}
	p.last = e.Text
	return TranscriptUpdate{Messages: []Message{{Type: MessageText, Content: e.Text}}}
}
func (p *fakeTranscriptParser) LastAssistantText() string    { return p.last }
func (p *fakeTranscriptParser) Usage() map[string]TokenUsage { return nil }

const fakeTerminalCLI = `#!/bin/sh
sid=$1
if [ ! -f .trusted ]; then
  printf 'Trust? [y] '
  read ans
  [ "$ans" = y ] || exit 3
  touch .trusted
fi
trap 'intr=1' INT
printf '{"ev":"start","sid":"%s"}\n' "$sid" >> "$FAKE_SIGNAL"
echo '──────────'
printf '❯ '
while IFS= read -r line; do
  intr=
  # Enter on an empty prompt is a no-op, as in the real CLIs.
  [ -z "$line" ] && continue
  case "$line" in
    # A CLI that never takes the prompt: no hook, no transcript, no turn.
    *deaf*) continue ;;
    # A submit hook that lags behind the confirm retries.
    *latesubmit*) sleep 12 ;;
  esac
  printf '{"ev":"submit","sid":"%s"}\n' "$sid" >> "$FAKE_SIGNAL"
  case "$line" in
    *exit*) exit 0 ;;
    *slow*) sleep 3 ;;
  esac
  if [ -n "$intr" ]; then
    if [ -n "$FAKE_SIDE_LOG" ]; then
      printf '{"ev":"intr","sid":"%s"}\n' "$sid" >> "$FAKE_SIDE_LOG"
    else
      printf '{"interrupted":true}\n' >> "$sid.jsonl"
    fi
    echo '──────────'
    printf '❯ '
    continue
  fi
  printf '{"ev":"done","sid":"title-gen","last":"{title}"}\n' >> "$FAKE_SIGNAL"
  printf '{"text":"echo: %s"}\n' "$line" >> "$sid.jsonl"
  printf '{"ev":"done","sid":"%s","last":"echo: %s"}\n' "$sid" "$line" >> "$FAKE_SIGNAL"
  echo '──────────'
  printf '❯ '
done
`

func requireTestTmux(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux not installed")
	}
	return path
}

// newFakeTerminalBackend builds a runner on the test tmux socket. Every
// session it creates is killed on cleanup.
func newFakeTerminalBackend(t *testing.T, name string, grace time.Duration) (*terminalBackend, string) {
	t.Helper()
	tmuxPath := requireTestTmux(t)
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-cli.sh")
	if err := os.WriteFile(script, []byte(fakeTerminalCLI), 0o700); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(dir, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	session := "multica-unit-" + name + "-" + strings.ReplaceAll(time.Now().Format("150405.000"), ".", "")
	t.Cleanup(func() {
		_ = exec.Command(tmuxPath, "-L", terminalTestSocket, "kill-session", "-t", "="+session).Run()
	})
	b := &terminalBackend{
		provider: "fake",
		cfg:      Config{Logger: terminalTestLogger(), ExecutablePath: "/bin/sh"},
		tcfg: TerminalConfig{
			Socket: terminalTestSocket, SessionName: session, StateDir: dir,
			HumanGrace: grace, StartupTimeout: 20 * time.Second, Width: 120, Height: 30,
		},
		adapter:  &fakeTerminalAdapter{script: script},
		tmuxPath: tmuxPath,
	}
	return b, work
}

// terminalTestSocket is the only tmux socket tests may use.
const terminalTestSocket = "multica-test"

func collectTerminal(t *testing.T, s *Session, timeout time.Duration) ([]Message, Result) {
	t.Helper()
	var msgs []Message
	deadline := time.After(timeout)
	for {
		select {
		case m, ok := <-s.Messages:
			if !ok {
				select {
				case res := <-s.Result:
					return msgs, res
				case <-deadline:
					t.Fatal("no result")
				}
			}
			msgs = append(msgs, m)
		case <-deadline:
			t.Fatal("run did not finish")
		}
	}
}

func tmuxHasSession(tmuxPath, session string) bool {
	return exec.Command(tmuxPath, "-L", terminalTestSocket, "has-session", "-t", "="+session).Run() == nil
}

func TestTerminalRunnerFreshRunWithStartupDialog(t *testing.T) {
	b, work := newFakeTerminalBackend(t, "fresh", 0)
	var info TerminalInfo
	b.tcfg.OnStart = func(i TerminalInfo) { info = i }
	s, err := b.Execute(context.Background(), "hello there", ExecOptions{Cwd: work})
	if err != nil {
		t.Fatal(err)
	}
	msgs, res := collectTerminal(t, s, 30*time.Second)
	if res.Status != "completed" || res.Output != "echo: hello there" || res.SessionID != "fake-session" {
		t.Fatalf("result = %+v", res)
	}
	if info.Socket != terminalTestSocket || info.Session != b.tcfg.SessionName {
		t.Fatalf("OnStart info = %+v", info)
	}
	sawText := false
	for _, m := range msgs {
		if m.Type == MessageText && m.Content == "echo: hello there" {
			sawText = true
		}
	}
	if !sawText {
		t.Fatalf("transcript text not streamed: %+v", msgs)
	}
	if tmuxHasSession(b.tmuxPath, b.tcfg.SessionName) {
		t.Fatal("tmux session must be gone after the run")
	}
	if _, err := os.Stat(filepath.Join(b.tcfg.StateDir, "terminal.log")); err != nil {
		t.Fatalf("terminal.log: %v", err)
	}
}

func TestTerminalRunnerSteerQueuedBehindBusyTurn(t *testing.T) {
	b, work := newFakeTerminalBackend(t, "steer", 0)
	s, err := b.Execute(context.Background(), "slow first", ExecOptions{Cwd: work})
	if err != nil {
		t.Fatal(err)
	}
	// Wait for the first prompt to be in, then steer while the turn runs.
	time.Sleep(1200 * time.Millisecond)
	if err := s.Steer(context.Background(), "second"); err != nil {
		t.Fatal(err)
	}
	_, res := collectTerminal(t, s, 30*time.Second)
	// The fake CLI reads the steer after its slow turn: it becomes the next
	// turn, and the run must wait for it instead of ending between the two.
	if res.Status != "completed" || res.Output != "echo: second" {
		t.Fatalf("result = %+v", res)
	}
	if err := s.Steer(context.Background(), "late"); err != ErrSteerClosed {
		t.Fatalf("steer after the run = %v, want ErrSteerClosed", err)
	}
}

func TestTerminalRunnerCancelKillsSession(t *testing.T) {
	b, work := newFakeTerminalBackend(t, "cancel", 0)
	ctx, cancel := context.WithCancel(context.Background())
	s, err := b.Execute(ctx, "slow forever slow", ExecOptions{Cwd: work})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond)
	cancel()
	_, res := collectTerminal(t, s, 30*time.Second)
	if res.Status != "aborted" {
		t.Fatalf("result = %+v", res)
	}
	if tmuxHasSession(b.tmuxPath, b.tcfg.SessionName) {
		t.Fatal("cancel must kill the tmux session")
	}
}

func TestTerminalRunnerAgentExitBeforeTurnEnds(t *testing.T) {
	b, work := newFakeTerminalBackend(t, "exit", 0)
	s, err := b.Execute(context.Background(), "please exit", ExecOptions{Cwd: work})
	if err != nil {
		t.Fatal(err)
	}
	_, res := collectTerminal(t, s, 30*time.Second)
	if res.Status != "failed" || !strings.Contains(res.Error, "exited before finishing the turn") {
		t.Fatalf("result = %+v", res)
	}
}

func TestTerminalRunnerStopIntervention(t *testing.T) {
	b, work := newFakeTerminalBackend(t, "stop", time.Minute)
	s, err := b.Execute(context.Background(), "slow work", ExecOptions{Cwd: work})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond)
	if err := s.Interrupt(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	// A stop ends the run as completed even inside the human grace window.
	_, res := collectTerminal(t, s, 30*time.Second)
	if res.Status != "completed" || res.Output != UserStoppedOutput {
		t.Fatalf("result = %+v", res)
	}
}

// A CLI that records an interrupted turn only in its own log (agy) still
// ends the turn through the adapter's TerminalSignalLogs file, so a stop
// does not wait for a hook that never fires.
func TestTerminalRunnerStopThroughSignalLog(t *testing.T) {
	b, work := newFakeTerminalBackend(t, "stoplog", time.Minute)
	b.adapter.(*fakeTerminalAdapter).sideLog = true
	s, err := b.Execute(context.Background(), "slow work", ExecOptions{Cwd: work})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond)
	if err := s.Interrupt(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	_, res := collectTerminal(t, s, 30*time.Second)
	if res.Status != "completed" || res.Output != UserStoppedOutput {
		t.Fatalf("result = %+v", res)
	}
	if data, _ := os.ReadFile(filepath.Join(b.tcfg.StateDir, "terminal", "side.log")); !strings.Contains(string(data), `"ev":"intr"`) {
		t.Fatalf("interrupt did not go through the signal log: %q", data)
	}
}

func TestTerminalRunnerRedirectIntervention(t *testing.T) {
	b, work := newFakeTerminalBackend(t, "redirect", 0)
	s, err := b.Execute(context.Background(), "slow work", ExecOptions{Cwd: work})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond)
	if err := s.Interrupt(context.Background(), "new plan"); err != nil {
		t.Fatal(err)
	}
	_, res := collectTerminal(t, s, 30*time.Second)
	if res.Status != "completed" || res.Output != "echo: new plan" {
		t.Fatalf("result = %+v", res)
	}
}

func TestTerminalRunnerDiscoveredSessionID(t *testing.T) {
	b, work := newFakeTerminalBackend(t, "discover", 0)
	b.adapter.(*fakeTerminalAdapter).discover = true
	s, err := b.Execute(context.Background(), "hi", ExecOptions{Cwd: work})
	if err != nil {
		t.Fatal(err)
	}
	msgs, res := collectTerminal(t, s, 30*time.Second)
	// The foreign session's turn-done fires first; adopting it would end the
	// run with "{title}" and the wrong id.
	if res.Status != "completed" || res.Output != "echo: hi" || res.SessionID != "picked-by-cli" {
		t.Fatalf("result = %+v", res)
	}
	sawText := false
	for _, m := range msgs {
		if m.Type == MessageText && m.Content == "echo: hi" {
			sawText = true
		}
	}
	if !sawText {
		t.Fatalf("transcript located from the discovered id was not streamed: %+v", msgs)
	}
}

func TestWriteTerminalHookScript(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	signal := filepath.Join(dir, "signal.jsonl")
	stdinHook := filepath.Join(dir, "stdin.sh")
	argHook := filepath.Join(dir, "arg.sh")
	if err := WriteTerminalHookScript(stdinHook, signal, TerminalHookStdin); err != nil {
		t.Fatal(err)
	}
	if err := WriteTerminalHookScript(argHook, signal, TerminalHookLastArg); err != nil {
		t.Fatal(err)
	}
	c := exec.Command(stdinHook)
	c.Stdin = strings.NewReader("{\"a\":\n1}\n")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("stdin hook: %v: %s", err, out)
	}
	if out, err := exec.Command(argHook, "--flag", `{"type":"agent-turn-complete","x":"it's"}`).CombinedOutput(); err != nil {
		t.Fatalf("argv hook: %v: %s", err, out)
	}
	data, err := os.ReadFile(signal)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) != 2 || strings.TrimSpace(lines[0]) != `{"a": 1}` || lines[1] != `{"type":"agent-turn-complete","x":"it's"}` {
		t.Fatalf("signal file = %q", data)
	}
}

func TestTerminalRunnerFailsWhenPromptNeverTaken(t *testing.T) {
	b, work := newFakeTerminalBackend(t, "deaf", 0)
	b.tcfg.PromptConfirmTimeout = 3 * time.Second
	start := time.Now()
	s, err := b.Execute(context.Background(), "deaf prompt", ExecOptions{Cwd: work})
	if err != nil {
		t.Fatal(err)
	}
	_, res := collectTerminal(t, s, 60*time.Second)
	if res.Status != "failed" || !strings.Contains(res.Error, "no sign of taking the prompt") {
		t.Fatalf("result = %+v", res)
	}
	// Four confirm retries (~10s) plus the 3s grace, not the idle watchdog.
	if d := time.Since(start); d > 40*time.Second {
		t.Fatalf("run took %s", d)
	}
}

func TestTerminalRunnerAcceptsLateSubmitSignal(t *testing.T) {
	b, work := newFakeTerminalBackend(t, "late", 0)
	b.tcfg.PromptConfirmTimeout = 20 * time.Second
	s, err := b.Execute(context.Background(), "latesubmit please", ExecOptions{Cwd: work})
	if err != nil {
		t.Fatal(err)
	}
	_, res := collectTerminal(t, s, 60*time.Second)
	if res.Status != "completed" || res.Output != "echo: latesubmit please" {
		t.Fatalf("result = %+v", res)
	}
}
