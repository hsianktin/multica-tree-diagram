//go:build !windows

package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// terminalBackend implements Backend by running an agent CLI's interactive
// TUI in a daemon-owned tmux session (DEMO1-383). See terminal.go.
type terminalBackend struct {
	provider string
	cfg      Config
	tcfg     TerminalConfig
	adapter  TerminalAdapter
	tmuxPath string // tmux binary; "" = look up "tmux"
}

// NewTerminalBackend returns the terminal-mode Backend for provider, or an
// error when provider has no TerminalAdapter.
func NewTerminalBackend(provider string, cfg Config, tcfg TerminalConfig) (Backend, error) {
	newAdapter, ok := terminalAdapters[provider]
	if !ok {
		return nil, fmt.Errorf("agent %q has no terminal mode", provider)
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.provider == "" {
		cfg.provider = provider
	}
	cfg.LaunchPrefix = filterLaunchPrefix(cfg.LaunchPrefix, provider, cfg.Logger)
	if tcfg.StateDir == "" {
		return nil, errors.New("terminal mode needs a state directory")
	}
	if tcfg.Socket == "" {
		tcfg.Socket = DefaultTerminalSocket
	}
	if tcfg.SessionName == "" {
		tcfg.SessionName = TerminalSessionName(cfg.TaskID)
	}
	if tcfg.Host == "" {
		tcfg.Host, _ = os.Hostname()
	}
	if tcfg.HumanGrace < 0 {
		tcfg.HumanGrace = DefaultTerminalHumanGrace
	}
	if tcfg.StartupTimeout <= 0 {
		tcfg.StartupTimeout = 90 * time.Second
	}
	if tcfg.PromptConfirmTimeout <= 0 {
		tcfg.PromptConfirmTimeout = DefaultTerminalPromptConfirmTimeout
	}
	if tcfg.Width <= 0 {
		tcfg.Width = 200
	}
	if tcfg.Height <= 0 {
		tcfg.Height = 50
	}
	return &terminalBackend{provider: provider, cfg: cfg, tcfg: tcfg, adapter: newAdapter(cfg)}, nil
}

// tmux runs tmux commands against one socket. -f /dev/null keeps the user's
// ~/.tmux.conf out of the daemon's server: on the probe host its
// extended-keys/focus-events settings left Claude Code deaf to every key.
type tmux struct {
	path   string
	socket string
	env    []string
}

// cmd builds a tmux client command through the package's process boundary
// (launch.go), so it gets the same process-group ownership as every other
// process this package starts. The tmux server daemonises out of that group;
// the agent in its pane is ended by terminalRun.kill.
func (t tmux) cmd(ctx context.Context, args ...string) *exec.Cmd {
	c := NewCommand(t.path, nil).exec(ctx, append([]string{"-L", t.socket, "-f", "/dev/null"}, args...)...)
	c.Env = t.env
	return c
}

func (t tmux) run(ctx context.Context, args ...string) (string, error) {
	var stderr bytes.Buffer
	c := t.cmd(ctx, args...)
	c.Stderr = &stderr
	out, err := outputOwned(c, nil)
	if err != nil {
		return string(out), fmt.Errorf("tmux %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

func (t tmux) runStdin(ctx context.Context, stdin string, args ...string) error {
	var stderr bytes.Buffer
	c := t.cmd(ctx, args...)
	c.Stdin = strings.NewReader(stdin)
	c.Stderr = &stderr
	if err := runOwned(c, nil); err != nil {
		return fmt.Errorf("tmux %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func (b *terminalBackend) Execute(ctx context.Context, prompt string, opts ExecOptions) (*Session, error) {
	execPath := b.cfg.ExecutablePath
	if execPath == "" {
		execPath = b.provider
		if name, ok := terminalDefaultExecutables[b.provider]; ok {
			execPath = name
		}
	}
	if _, err := exec.LookPath(execPath); err != nil {
		return nil, fmt.Errorf("%s executable not found at %q: %w", b.provider, execPath, err)
	}
	tmuxPath := b.tmuxPath
	if tmuxPath == "" {
		p, err := exec.LookPath("tmux")
		if err != nil {
			return nil, fmt.Errorf("terminal mode needs tmux on the daemon host: %w", err)
		}
		tmuxPath = p
	}
	if opts.Cwd == "" {
		return nil, errors.New("terminal mode needs a working directory")
	}

	stateDir := filepath.Join(b.tcfg.StateDir, "terminal")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("create terminal state dir: %w", err)
	}
	signalFile := filepath.Join(stateDir, "signal.jsonl")
	if err := os.WriteFile(signalFile, nil, 0o600); err != nil {
		return nil, fmt.Errorf("create terminal signal file: %w", err)
	}

	sessionID := opts.ResumeSessionID
	presetID := ""
	if sessionID == "" {
		presetID = b.adapter.NewSessionID()
		sessionID = presetID
	}
	launchOpts := TerminalLaunchOptions{
		Exec:       opts,
		Executable: execPath,
		SessionID:  presetID,
		SignalFile: signalFile,
		StateDir:   stateDir,
		Logger:     b.cfg.Logger,
	}
	var sideSignals []*lineTail
	if logs, ok := b.adapter.(TerminalSignalLogs); ok {
		for _, path := range logs.SignalLogs(launchOpts) {
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				return nil, fmt.Errorf("create terminal signal log: %w", err)
			}
			sideSignals = append(sideSignals, &lineTail{path: path})
		}
	}
	launch, err := b.adapter.Launch(launchOpts)
	if err != nil {
		return nil, err
	}
	extra := make(map[string]string, len(b.cfg.Env)+len(launch.Env))
	for k, v := range b.cfg.Env {
		extra[k] = v
	}
	for k, v := range launch.Env {
		extra[k] = v
	}
	baseEnv := withoutEnv(os.Environ(), launch.UnsetEnv)
	if shellPath := loginShellPath(); shellPath != "" {
		baseEnv = mergeEnv(baseEnv, map[string]string{"PATH": shellPath})
	}
	childEnv := mergeEnv(baseEnv, extra)
	command := b.cfg.commandAt(execPath)
	argv := append([]string{command.Path}, command.Argv(launch.Args...)...)
	if err := claudeRootSudoPreflight(argv, childEnv); b.provider == "claude" && err != nil {
		return nil, err
	}
	launchScript := filepath.Join(stateDir, "launch.sh")
	if err := os.WriteFile(launchScript, []byte(terminalLaunchScript(childEnv, argv)), 0o700); err != nil {
		return nil, fmt.Errorf("write terminal launch script: %w", err)
	}

	// The tmux server must not carry task secrets: it outlives the task and
	// hosts other tasks' panes. It gets the daemon's filtered environment;
	// the pane gets the exact child environment from the launch script.
	tm := tmux{path: tmuxPath, socket: b.tcfg.Socket, env: mergeEnv(os.Environ(), nil)}
	name := b.tcfg.SessionName
	// A session left behind by a crashed daemon would make new-session fail.
	_, _ = tm.run(ctx, "kill-session", "-t", "="+name)
	if _, err := tm.run(ctx, "new-session", "-d", "-s", name,
		"-x", strconv.Itoa(b.tcfg.Width), "-y", strconv.Itoa(b.tcfg.Height),
		"-c", opts.Cwd,
		// env -i: the pane shell inherits the tmux server's environment;
		// the launch script sets the child's from scratch.
		`exec env -i TERM="$TERM" /bin/sh `+shellQuote(launchScript)); err != nil {
		_ = os.Remove(launchScript)
		return nil, fmt.Errorf("start terminal session: %w", err)
	}
	target := "=" + name + ":"
	_, _ = tm.run(ctx, "set-option", "-w", "-t", target, "remain-on-exit", "off")
	logPath := filepath.Join(b.tcfg.StateDir, "terminal.log")
	if _, err := tm.run(ctx, "pipe-pane", "-o", "-t", target, "cat >> "+shellQuote(logPath)); err != nil {
		b.cfg.Logger.Warn("terminal: pipe-pane failed; no terminal.log for this run", "error", err)
	}
	panePID := 0
	if out, err := tm.run(ctx, "display-message", "-p", "-t", target, "#{pane_pid}"); err == nil {
		panePID, _ = strconv.Atoi(strings.TrimSpace(out))
	}
	baseActivity := tmuxSessionActivity(ctx, tm, name)
	info := TerminalInfo{Socket: b.tcfg.Socket, Session: name, Host: b.tcfg.Host}
	b.cfg.Logger.Info("terminal session started", "provider", b.provider, "socket", info.Socket, "session", name, "pane_pid", panePID, "cwd", opts.Cwd, "session_id", sessionID)
	if b.tcfg.OnStart != nil {
		b.tcfg.OnStart(info)
	}

	runCtx, cancel := runContext(ctx, opts.Timeout)
	msgCh := make(chan Message, 256)
	resCh := make(chan Result, 1)
	transcriptPath := b.adapter.TranscriptPath(launchOpts, sessionID)
	r := &terminalRun{
		b:            b,
		launchOpts:   launchOpts,
		tm:           tm,
		name:         name,
		target:       target,
		panePID:      panePID,
		opts:         opts,
		prompt:       prompt,
		msgCh:        msgCh,
		sessionID:    sessionID,
		signals:      &lineTail{path: signalFile},
		sideSignals:  sideSignals,
		transcript:   &lineTail{path: transcriptPath, offset: fileSize(transcriptPath)},
		parser:       b.adapter.NewTranscriptParser(opts.Model),
		baseActivity: baseActivity,
		wake:         make(chan struct{}, 1),
	}
	go func() {
		defer cancel()
		res := r.run(runCtx)
		close(msgCh)
		resCh <- res
		close(resCh)
	}()
	return &Session{Messages: msgCh, Result: resCh, Steer: r.steer, Interrupt: r.interrupt}, nil
}

// withoutEnv drops the named variables from an environment list.
func withoutEnv(env, names []string) []string {
	if len(names) == 0 {
		return env
	}
	drop := make(map[string]bool, len(names))
	for _, n := range names {
		drop[n] = true
	}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if !drop[k] {
			out = append(out, kv)
		}
	}
	return out
}

var shellEnvKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// terminalLaunchScript renders the script the pane runs: it deletes itself
// (it holds the task's secrets), exports exactly env, and execs argv. TERM
// comes from the pane, not from the daemon.
func terminalLaunchScript(env, argv []string) string {
	var sb strings.Builder
	sb.WriteString("#!/bin/sh\n# Multica terminal mode launch (DEMO1-383).\nrm -f \"$0\"\n")
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !shellEnvKey.MatchString(k) || k == "TERM" {
			continue
		}
		sb.WriteString("export " + k + "=" + shellQuote(v) + "\n")
	}
	sb.WriteString("exec")
	for _, a := range argv {
		sb.WriteString(" " + shellQuote(a))
	}
	sb.WriteString("\n")
	return sb.String()
}

func fileSize(path string) int64 {
	if path == "" {
		return 0
	}
	if st, err := os.Stat(path); err == nil {
		return st.Size()
	}
	return 0
}

// lineTail reads complete lines appended to a file since the last call. A
// trailing partial line is kept until its newline arrives. A missing file
// reads as empty, so it can be polled before the CLI creates it.
type lineTail struct {
	path    string
	offset  int64
	partial []byte
}

func (t *lineTail) poll() [][]byte {
	if t.path == "" {
		return nil
	}
	f, err := os.Open(t.path)
	if err != nil {
		return nil
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() < t.offset {
		// Truncated or replaced: start over.
		t.offset, t.partial = 0, nil
	}
	if _, err := f.Seek(t.offset, io.SeekStart); err != nil {
		return nil
	}
	data, err := io.ReadAll(f)
	if err != nil || len(data) == 0 {
		return nil
	}
	t.offset += int64(len(data))
	data = append(t.partial, data...)
	t.partial = nil
	var lines [][]byte
	for {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		if line := bytes.TrimSpace(data[:i]); len(line) > 0 {
			lines = append(lines, append([]byte(nil), line...))
		}
		data = data[i+1:]
	}
	if len(data) > 0 {
		t.partial = append([]byte(nil), data...)
	}
	return lines
}

// terminalRun is one Execute's state. The run goroutine owns the tails and
// the parser; Steer/Interrupt come from other goroutines and touch only the
// fields under mu, plus the pane through inputMu.
type terminalRun struct {
	b          *terminalBackend
	launchOpts TerminalLaunchOptions
	tm         tmux
	name       string
	target     string
	panePID    int
	opts       ExecOptions
	prompt     string
	msgCh      chan Message

	signals      *lineTail
	sideSignals  []*lineTail // TerminalSignalLogs files
	transcript   *lineTail
	parser       TranscriptParser
	baseActivity int64
	wake         chan struct{}

	inputMu      sync.Mutex // serialises keystrokes into the pane
	signalMu     sync.Mutex // the run loop and inject both poll the signal file
	transcriptMu sync.Mutex // the confirm loop, the drive loop and a redirect all poll the transcript

	mu             sync.Mutex
	closed         bool
	ready          bool
	sessionID      string
	busy           bool      // a turn is in flight
	pendingSubmits int       // prompts injected, not yet confirmed by a signal
	redirecting    int       // redirects between their interrupt and their follow-up
	pendingSince   time.Time // when the oldest pending submit was injected
	submits        int       // prompt-submitted signals seen
	turns          int       // turns ended
	lastText       string    // final text of the newest finished turn
	lastErr        string    // error of the newest finished turn, if it failed
	lastAborted    bool      // the newest turn was interrupted
	userStopped    bool      // an intervention asked the run to stop
	lastInputAt    time.Time // last injected input (steer/redirect)
}

func (r *terminalRun) poke() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// run drives the session to its Result. It never returns before the tmux
// session and the agent's process tree are gone.
func (r *terminalRun) run(ctx context.Context) Result {
	start := time.Now()
	res := r.drive(ctx)
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	// Flush what the transcript still holds before killing the pane.
	if res.Status == "completed" {
		r.settleTranscript()
	} else {
		r.pollTranscript()
	}
	r.kill()
	res.DurationMs = time.Since(start).Milliseconds()
	if res.Usage == nil {
		res.Usage = r.parserUsage()
	}
	r.b.cfg.Logger.Info("terminal run finished", "provider", r.b.provider, "session", r.name, "status", res.Status, "duration", time.Since(start).Round(time.Millisecond).String())
	return res
}

func (r *terminalRun) drive(ctx context.Context) Result {
	if res, ok := r.startup(ctx); !ok {
		return res
	}
	// Learn the CLI-assigned session and resume offset before injecting input.
	r.pollSignals()
	r.mu.Lock()
	r.ready = true
	sid := r.sessionID
	r.mu.Unlock()
	trySend(r.msgCh, Message{Type: MessageStatus, Status: "running", SessionID: sid})

	if err := r.inject(ctx, r.prompt, true); err != nil {
		if res, done := r.ctxResult(ctx); done {
			return res
		}
		return r.failure("deliver the prompt: "+err.Error(), r.capture())
	}

	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	var lastProbe, lastBeat time.Time
	humanActive := false
	for {
		select {
		case <-ctx.Done():
			res, _ := r.ctxResult(ctx)
			return res
		case <-ticker.C:
		case <-r.wake:
		}
		r.pollSignals()
		r.pollTranscript()

		now := time.Now()
		if now.Sub(lastProbe) >= time.Second {
			lastProbe = now
			if !r.paneAlive(ctx) {
				r.pollSignals()
				r.pollTranscript()
				return r.exited()
			}
			humanActive = r.humanActive(ctx, now)
		}

		r.mu.Lock()
		if r.pendingSubmits > 0 && now.Sub(r.pendingSince) > 15*time.Second {
			// The CLI never confirmed the input. Do not hold the run open
			// on it forever; the turn state decides from here.
			r.pendingSubmits = 0
		}
		idle := !r.busy && r.pendingSubmits == 0 && r.redirecting == 0 && r.turns > 0
		stopped := r.userStopped && !r.busy
		r.mu.Unlock()
		if ctx.Err() != nil {
			continue
		}
		if stopped || (idle && !humanActive) {
			return r.finished()
		}
		// While a member drives an idle session nothing is produced, which the
		// daemon's idle watchdog would read as a hang.
		if idle && humanActive && now.Sub(lastBeat) >= 20*time.Second {
			lastBeat = now
			trySend(r.msgCh, Message{Type: MessageStatus, Status: "running", SessionID: r.currentSessionID()})
		}
	}
}

func (r *terminalRun) currentSessionID() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sessionID
}

// startup waits for the CLI to accept a prompt, dismissing dialogs the
// adapter recognises. ok is false with the failure Result otherwise.
func (r *terminalRun) startup(ctx context.Context) (Result, bool) {
	deadline := time.Now().Add(r.b.tcfg.StartupTimeout)
	var screen string
	var lastKeys time.Time
	for {
		if res, done := r.ctxResult(ctx); done {
			return res, false
		}
		if s := r.capture(); s != "" {
			screen = s
		}
		if !r.paneAlive(ctx) {
			// The session is gone with its screen; what the CLI printed
			// on the way out is in terminal.log.
			out := tailFile(filepath.Join(r.b.tcfg.StateDir, "terminal.log"), 4096)
			return r.startupFailure(fmt.Sprintf("%s exited during startup", r.b.provider), screen+"\n"+out), false
		}
		step := r.b.adapter.Startup(screen)
		switch {
		case step.Fail != "":
			return r.startupFailure(step.Fail, screen), false
		case step.Ready:
			return Result{}, true
		case len(step.Keys) > 0 && time.Since(lastKeys) >= 700*time.Millisecond:
			// Space key presses so the next capture shows their effect;
			// the adapter picks keys from what the screen shows, so a press
			// the CLI dropped is simply sent again.
			r.b.cfg.Logger.Info("terminal: dismissing startup dialog", "session", r.name, "dialog", step.Dialog, "keys", step.Keys)
			r.sendKeys(ctx, step.Keys...)
			lastKeys = time.Now()
		}
		if time.Now().After(deadline) {
			return r.startupFailure(fmt.Sprintf("%s did not become ready within %s", r.b.provider, r.b.tcfg.StartupTimeout), screen), false
		}
		select {
		case <-ctx.Done():
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func (r *terminalRun) startupFailure(reason, screen string) Result {
	res := r.failure(reason, screen)
	if r.opts.ResumeSessionID != "" && resumeWasRejected(r.opts.ResumeSessionID, "", true, reason, screen) {
		res.ResumeRejected = true
		res.SessionID = ""
	}
	return res
}

func (r *terminalRun) failure(reason, screen string) Result {
	msg := reason
	if s := lastScreenLines(screen, 40); s != "" {
		msg += "\n--- terminal screen ---\n" + s
	}
	return Result{Status: "failed", Error: msg, SessionID: r.currentSessionID()}
}

// lastScreenLines keeps the last n non-blank lines of a capture.
func lastScreenLines(screen string, n int) string {
	var kept []string
	for _, l := range strings.Split(screen, "\n") {
		if strings.TrimSpace(l) != "" {
			kept = append(kept, strings.TrimRight(l, " "))
		}
	}
	if len(kept) > n {
		kept = kept[len(kept)-n:]
	}
	return strings.Join(kept, "\n")
}

func (r *terminalRun) ctxResult(ctx context.Context) (Result, bool) {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return Result{Status: "timeout", Error: fmt.Sprintf("%s timed out after %s", r.b.provider, r.opts.Timeout), SessionID: r.currentSessionID()}, true
	case ctx.Err() != nil:
		return Result{Status: "aborted", Error: "execution cancelled", SessionID: r.currentSessionID()}, true
	}
	return Result{}, false
}

// finished is the Result of a run whose last turn ended and nobody is
// driving it any more.
func (r *terminalRun) finished() Result {
	r.mu.Lock()
	defer r.mu.Unlock()
	res := Result{Status: "completed", Output: r.lastText, SessionID: r.sessionID}
	switch {
	case r.lastAborted && (r.userStopped || r.lastText == ""):
		// Mirrors the headless stop (DEMO1-383 phase 1): completed, so the
		// session stays resumable instead of being classified as a failure.
		res.Output = UserStoppedOutput
	case r.lastErr != "":
		res.Status, res.Error = "failed", r.lastErr
	}
	if res.Output == "" && res.Status == "completed" {
		res.Output = r.parserLastAssistantText()
	}
	return res
}

// exited is the Result when the agent process left on its own.
func (r *terminalRun) exited() Result {
	r.mu.Lock()
	done := r.turns > 0 && !r.busy
	r.mu.Unlock()
	if done {
		return r.finished()
	}
	return r.failure(fmt.Sprintf("%s exited before finishing the turn", r.b.provider), tailFile(filepath.Join(r.b.tcfg.StateDir, "terminal.log"), 4096))
}

func tailFile(path string, n int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > n {
		_, _ = f.Seek(st.Size()-n, io.SeekStart)
	}
	data, _ := io.ReadAll(f)
	return stripANSI(string(data))
}

var ansiEscape = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)|\x1b[@-Z\\-_]`)

func stripANSI(s string) string { return ansiEscape.ReplaceAllString(s, "") }

func (r *terminalRun) pollSignals() {
	r.signalMu.Lock()
	defer r.signalMu.Unlock()
	lines := r.signals.poll()
	for _, tail := range r.sideSignals {
		lines = append(lines, tail.poll()...)
	}
	for _, line := range lines {
		sig, ok := r.b.adapter.ParseSignal(line)
		if !ok {
			continue
		}
		r.mu.Lock()
		if sig.SessionID != "" && r.sessionID != "" && sig.SessionID != r.sessionID {
			// Another session's notification (codex's title-generation
			// pseudo-turn runs under its own thread id).
			r.mu.Unlock()
			continue
		}
		r.learnSessionLocked(sig.SessionID)
		if sig.TranscriptPath != "" && sig.TranscriptPath != r.transcript.path {
			// The CLI said where it writes; trust it over the guess.
			r.switchTranscriptLocked(sig.TranscriptPath)
		}
		switch sig.Kind {
		case TerminalSignalPromptSubmitted:
			r.promptSubmittedLocked()
		case TerminalSignalTurnDone, TerminalSignalTurnFailed:
			r.busy = false
			r.turns++
			r.lastAborted = false
			r.lastErr = sig.Error
			r.lastText = sig.LastMessage
		case TerminalSignalTurnInterrupted:
			r.turnInterruptedLocked()
		}
		r.mu.Unlock()
		if sig.Kind == TerminalSignalTurnFailed {
			trySend(r.msgCh, Message{Type: MessageError, Content: sig.Error})
		}
	}
}

// learnSessionLocked adopts a session id the CLI reported when none was
// pinned, and locates the transcript for it if nothing has yet.
func (r *terminalRun) learnSessionLocked(id string) {
	if id == "" || r.sessionID != "" {
		return
	}
	r.sessionID = id
	trySend(r.msgCh, Message{Type: MessageStatus, Status: "running", SessionID: id})
	if r.transcript.path == "" {
		if p := r.b.adapter.TranscriptPath(r.launchOpts, id); p != "" {
			r.switchTranscriptLocked(p)
		}
	}
}

// switchTranscriptLocked starts tailing the session log at path. A log that
// predates this run (a resume) is read from its current end while no prompt
// has gone in yet; otherwise from the top, since the run's own lines may
// already be there.
func (r *terminalRun) switchTranscriptLocked(path string) {
	// Codex hooks report the resolved rollout path even when the adapter found
	// it through the task's symlink. Keep the cursor when both name the same
	// file, including when the first hook arrives after input is pending.
	if current, err := os.Stat(r.transcript.path); err == nil {
		if reported, err := os.Stat(path); err == nil && os.SameFile(current, reported) {
			return
		}
	}
	r.b.cfg.Logger.Info("terminal: transcript path changed", "session", r.name, "path", path, "previous", r.transcript.path)
	offset := int64(0)
	if r.opts.ResumeSessionID != "" && r.submits == 0 && r.pendingSubmits == 0 {
		offset = fileSize(path)
	}
	r.transcript = &lineTail{path: path, offset: offset}
}

func (r *terminalRun) promptSubmittedLocked() {
	r.submits++
	r.busy = true
	if r.pendingSubmits > 0 {
		r.pendingSubmits--
		r.pendingSince = time.Now()
	}
}

func (r *terminalRun) turnInterruptedLocked() {
	r.busy = false
	r.turns++
	r.lastAborted = true
	r.lastErr = ""
	r.lastText = ""
}

// settleTranscript keeps reading the session log until it has been quiet
// for half a second (at most 3s). A CLI can fire its turn-done hook before it
// has flushed the turn's last entries; killing it right away would lose the
// final messages and usage.
func (r *terminalRun) settleTranscript() {
	deadline := time.Now().Add(3 * time.Second)
	quiet := 0
	for quiet < 2 && time.Now().Before(deadline) {
		time.Sleep(250 * time.Millisecond)
		if r.pollTranscript() == 0 {
			quiet++
		} else {
			quiet = 0
		}
	}
}

// parserUsage and parserLastAssistantText read the parser under transcriptMu
// and copy what they return. The run can end while a /redirect's confirm loop
// is still polling (pane death, cancel, a failure line), and the parser's map
// is the same one that poll writes into: an unlocked read here is the same
// fatal concurrent-map race the poll lock exists to prevent.
func (r *terminalRun) parserUsage() map[string]TokenUsage {
	r.transcriptMu.Lock()
	defer r.transcriptMu.Unlock()
	usage := r.parser.Usage()
	if len(usage) == 0 {
		return nil
	}
	out := make(map[string]TokenUsage, len(usage))
	for model, u := range usage {
		out[model] = u
	}
	return out
}

func (r *terminalRun) parserLastAssistantText() string {
	r.transcriptMu.Lock()
	defer r.transcriptMu.Unlock()
	return r.parser.LastAssistantText()
}

// pollTranscriptIfReady polls the transcript when the run has one. Before the
// session id (and with it the path) is known there is nothing to read.
func (r *terminalRun) pollTranscriptIfReady() {
	r.mu.Lock()
	ready := r.transcript != nil
	r.mu.Unlock()
	if ready {
		r.pollTranscript()
	}
}

// pollTranscript reads what the CLI wrote to its transcript since the last call
// and feeds it to the adapter's parser.
//
// The lock is not incidental: the tail's offset and the parser's maps are plain
// fields, and a /redirect runs inject(confirm) — and with it the confirm loop —
// on the caller's goroutine while the drive loop keeps polling every 250 ms. Two
// concurrent polls corrupt the parser's usage map, which the Go runtime reports
// as a fatal "concurrent map read and map write" and cannot be recovered from.
func (r *terminalRun) pollTranscript() int {
	r.transcriptMu.Lock()
	defer r.transcriptMu.Unlock()
	r.mu.Lock()
	tail := r.transcript
	r.mu.Unlock()
	lines := tail.poll()
	for _, line := range lines {
		up := r.parser.Feed(line)
		for _, m := range up.Messages {
			trySend(r.msgCh, m)
		}
		r.mu.Lock()
		r.learnSessionLocked(up.SessionID)
		if up.PromptSubmitted {
			r.promptSubmittedLocked()
		}
		if up.Interrupted {
			r.turnInterruptedLocked()
		}
		if up.Failure != "" {
			r.busy = false
			r.pendingSubmits = 0
			r.turns++
			r.lastAborted = false
			r.lastErr = up.Failure
		}
		r.mu.Unlock()
	}
	if r.parser.LastAssistantText() != "" {
		r.mu.Lock()
		if r.lastText == "" && !r.lastAborted && r.turns > 0 {
			r.lastText = r.parser.LastAssistantText()
		}
		r.mu.Unlock()
	}
	return len(lines)
}

func (r *terminalRun) capture() string {
	out, err := r.tm.run(context.Background(), "capture-pane", "-p", "-t", r.target)
	if err != nil {
		return ""
	}
	return out
}

func (r *terminalRun) paneAlive(ctx context.Context) bool {
	out, err := r.tm.run(context.WithoutCancel(ctx), "display-message", "-p", "-t", r.target, "#{pane_dead}")
	return err == nil && strings.TrimSpace(out) != "1"
}

// humanActive reports a member driving the pane: a client attached, or keys
// typed by a client within the grace window. The baseline excludes the
// session's creation, which tmux also stamps as activity; keys sent by the
// daemon via send-keys never count.
func (r *terminalRun) humanActive(ctx context.Context, now time.Time) bool {
	if out, err := r.tm.run(ctx, "list-clients", "-t", "="+r.name, "-F", "#{client_name}"); err == nil && strings.TrimSpace(out) != "" {
		return true
	}
	grace := r.b.tcfg.HumanGrace
	if grace <= 0 {
		return false
	}
	act := tmuxSessionActivity(ctx, r.tm, r.name)
	return act > r.baseActivity && now.Sub(time.Unix(act, 0)) < grace
}

func tmuxSessionActivity(ctx context.Context, tm tmux, name string) int64 {
	out, err := tm.run(ctx, "display-message", "-p", "-t", "="+name+":", "#{session_activity}")
	if err != nil {
		return 0
	}
	v, _ := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	return v
}

func (r *terminalRun) sendKeys(ctx context.Context, keys ...string) error {
	_, err := r.tm.run(context.WithoutCancel(ctx), append([]string{"send-keys", "-t", r.target}, keys...)...)
	return err
}

// inject types text into the CLI's prompt and submits it: load-buffer +
// bracketed paste-buffer, then Enter. A CLI can drop keys right after it
// draws its prompt, so with confirm the Enter is repeated until the adapter's
// prompt-submitted signal arrives (Enter on an empty prompt is a no-op).
func (r *terminalRun) inject(ctx context.Context, text string, confirm bool) error {
	r.inputMu.Lock()
	defer r.inputMu.Unlock()
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return ErrSteerClosed
	}
	before, turnsBefore := r.submits, r.turns
	transcriptBefore := ""
	if r.transcript != nil {
		transcriptBefore = r.transcript.path
	}
	sizeBefore := fileSize(transcriptBefore)
	if r.pendingSubmits == 0 {
		r.pendingSince = time.Now()
	}
	r.pendingSubmits++
	r.busy = true
	r.lastInputAt = time.Now()
	r.mu.Unlock()

	fail := func(err error) error {
		r.mu.Lock()
		if r.pendingSubmits > 0 {
			r.pendingSubmits--
		}
		r.mu.Unlock()
		return err
	}
	buf := "multica-input-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if err := r.tm.runStdin(context.WithoutCancel(ctx), text, "load-buffer", "-b", buf, "-"); err != nil {
		return fail(err)
	}
	// -p: bracketed paste, so a multi-line text is not submitted line by
	// line; -r: keep LF as LF (tmux would turn it into CR, which pi reads as
	// Enter).
	if _, err := r.tm.run(context.WithoutCancel(ctx), "paste-buffer", "-p", "-r", "-d", "-b", buf, "-t", r.target); err != nil {
		return fail(err)
	}
	// Give the TUI a moment to take the paste in before the submit key.
	time.Sleep(300 * time.Millisecond)
	attempts := 1
	if confirm {
		attempts = 4
	}
	for i := 0; i < attempts; i++ {
		if err := r.sendKeys(ctx, "Enter"); err != nil {
			return fail(err)
		}
		if !confirm {
			return nil
		}
		wait := time.After(2500 * time.Millisecond)
	waitLoop:
		for {
			r.pollSignals()
			// Not every CLI confirms a submit through a hook: Freehand has no
			// pre-turn hook at all and records the accepted prompt in its
			// session journal, which is the transcript. Without this poll the
			// loop can never succeed for such an adapter, so every prompt
			// burned the retries and landed as "confirmed late".
			r.pollTranscriptIfReady()
			r.mu.Lock()
			got := r.submits > before
			closed := r.closed
			r.mu.Unlock()
			if got {
				return nil
			}
			if closed {
				// The run ended underneath a /redirect's follow-up; there is
				// nothing left to confirm and the pane is going away.
				return fail(errors.New("terminal run ended before the prompt was confirmed"))
			}
			select {
			case <-ctx.Done():
				return fail(ctx.Err())
			case <-wait:
				break waitLoop
			case <-time.After(150 * time.Millisecond):
			}
		}
		r.b.cfg.Logger.Info("terminal: prompt not confirmed yet, pressing Enter again", "session", r.name, "attempt", i+1)
	}
	// The submit hook can lag behind the turn, so a missing signal is not
	// yet a lost prompt. Wait for any sign the CLI took it; with none, fail
	// so the task is retried rather than idling until the watchdog (a
	// dropped prompt used to sit for 2h with nothing in the session).
	if r.awaitTurnEvidence(ctx, before, turnsBefore, transcriptBefore, sizeBefore) {
		r.b.cfg.Logger.Info("terminal: prompt confirmed late", "session", r.name)
		return nil
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	return fail(fmt.Errorf("%s showed no sign of taking the prompt within %s (no submit hook, turn end, transcript growth or working indicator)", r.b.provider, r.b.tcfg.PromptConfirmTimeout))
}

// DefaultTerminalPromptConfirmTimeout is how long a prompt may go unconfirmed
// before the run fails. Codex's first message takes 18s at the median and
// about 130s at p99 (resume replay included), so 3m leaves headroom.
const DefaultTerminalPromptConfirmTimeout = 3 * time.Minute

// terminalWorkingIndicator is what Claude Code and Codex draw while a turn
// runs ("esc to interrupt").
const terminalWorkingIndicator = "esc to interrupt"

// awaitTurnEvidence waits up to PromptConfirmTimeout for a sign that the
// prompt went in: the submit hook, a finished turn, the session transcript
// growing, or the CLI's working indicator. It presses Enter again now and
// then while the pane looks idle (Enter on an empty prompt is a no-op).
func (r *terminalRun) awaitTurnEvidence(ctx context.Context, submitsBefore, turnsBefore int, transcriptBefore string, sizeBefore int64) bool {
	deadline := time.Now().Add(r.b.tcfg.PromptConfirmTimeout)
	var lastScreen, lastEnter time.Time
	lastEnter = time.Now()
	for time.Now().Before(deadline) {
		r.pollSignals()
		r.mu.Lock()
		got := r.submits > submitsBefore || r.turns > turnsBefore
		path := ""
		if r.transcript != nil {
			path = r.transcript.path
		}
		r.mu.Unlock()
		if got {
			return true
		}
		if path != "" {
			if size := fileSize(path); (path == transcriptBefore && size > sizeBefore) || (path != transcriptBefore && size > 0) {
				return true
			}
		}
		if time.Since(lastScreen) >= 2*time.Second {
			lastScreen = time.Now()
			if strings.Contains(r.capture(), terminalWorkingIndicator) {
				return true
			}
			if time.Since(lastEnter) >= 30*time.Second {
				r.b.cfg.Logger.Info("terminal: prompt still unconfirmed, pressing Enter again", "session", r.name)
				_ = r.sendKeys(ctx, "Enter")
				lastEnter = time.Now()
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(500 * time.Millisecond):
		}
	}
	return false
}

// steer is Session.Steer: the text is pasted into the pane as if typed. A
// CLI that is busy queues it into the running turn (Claude does).
func (r *terminalRun) steer(ctx context.Context, text string) error {
	r.mu.Lock()
	ready := r.ready
	r.mu.Unlock()
	if !ready {
		return ErrSteerClosed
	}
	err := r.inject(ctx, text, false)
	r.poke()
	return err
}

// interrupt is Session.Interrupt: the adapter's interrupt keys stop the
// turn in flight. Without followUp the run then ends as completed (stop);
// with it, followUp is submitted as the next prompt (redirect).
func (r *terminalRun) interrupt(ctx context.Context, followUp string) error {
	r.mu.Lock()
	closed, ready, wasBusy, turns := r.closed, r.ready, r.busy, r.turns
	if !closed && ready {
		if followUp == "" {
			r.userStopped = true
		} else {
			// Hold the run open: the interrupted turn ends before the
			// follow-up is in, and that gap must not read as "idle".
			r.redirecting++
			defer func() {
				r.mu.Lock()
				r.redirecting--
				r.mu.Unlock()
			}()
		}
	}
	r.mu.Unlock()
	if closed || !ready {
		return ErrSteerClosed
	}
	r.inputMu.Lock()
	var err error
	for i, keys := range r.b.adapter.InterruptKeys() {
		if i > 0 {
			time.Sleep(300 * time.Millisecond)
		}
		if err = r.sendKeys(ctx, keys...); err != nil {
			break
		}
	}
	r.inputMu.Unlock()
	if err != nil {
		return err
	}
	r.poke()
	if followUp == "" {
		return nil
	}
	if wasBusy {
		// Let the interrupted turn land first, or the follow-up is queued
		// into the turn being cancelled.
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			r.mu.Lock()
			ended := r.turns > turns || !r.busy
			r.mu.Unlock()
			if ended {
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(150 * time.Millisecond):
			}
		}
	}
	err = r.inject(ctx, followUp, true)
	r.poke()
	return err
}

// kill ends the pane's process tree the way the headless path does — group
// SIGTERM, grace, group SIGKILL — then removes the tmux session.
func (r *terminalRun) kill() {
	ctx := context.Background()
	if r.panePID > 0 {
		// The pane process is a session leader (tmux setsid()s it), so its
		// pid is also its process group id.
		if err := syscall.Kill(-r.panePID, syscall.SIGTERM); err == nil {
			deadline := time.Now().Add(claudeTerminateGrace())
			for time.Now().Before(deadline) {
				if errors.Is(syscall.Kill(-r.panePID, 0), syscall.ESRCH) {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			if !errors.Is(syscall.Kill(-r.panePID, 0), syscall.ESRCH) {
				_ = syscall.Kill(-r.panePID, syscall.SIGKILL)
			}
		}
	}
	_, _ = r.tm.run(ctx, "kill-session", "-t", "="+r.name)
}
