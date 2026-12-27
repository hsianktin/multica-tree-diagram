package agent

import (
	"fmt"
	"log/slog"
	"os"
	"time"
)

// Terminal mode (DEMO1-383 phase 2).
//
// In terminal mode the agent CLI runs in its real interactive TUI inside a
// daemon-owned tmux session instead of a headless stream-json pipe, so a
// member can attach to the very terminal Multica started (`multica task
// attach`), watch it, and type into it — keys, Escape, Ctrl-C, answers to
// prompts. The run still honours the Backend contract: the runner turns the
// CLI's on-disk session log into Messages and the final Result, so the
// daemon's plumbing (transcript rows, result, interventions, comment steer)
// works unchanged.
//
// The generic runner (terminal_run.go) owns tmux, the prompt injection, the
// turn-done watch and the run-end rule. Everything CLI-specific lives behind
// TerminalAdapter; adding another CLI means writing one adapter and
// registering it in terminalAdapters.

// TerminalAdapter is what a CLI must provide to run in terminal mode.
//
// The contract is shaped by the CLIs the daemon runs (claude here; codex, pi,
// omp, kimi and copilot next — see the DEMO1-383 CLI research):
//
//   - Session ids: a CLI that takes a pre-chosen id (claude --session-id,
//     copilot --session-id) returns one from NewSessionID. One that assigns
//     its own (codex, omp, kimi) returns "" and reports the id later through
//     a signal (SessionID on any TerminalSignal, e.g. a SessionStart hook) or
//     a transcript line (TranscriptUpdate.SessionID). Once known, signals
//     naming a different session are dropped (codex fires notify for its
//     title-generation pseudo-turn under another thread id).
//   - Config homes: Launch may point the CLI at a private per-run home under
//     opts.StateDir (CODEX_HOME, COPILOT_HOME, KIMI_CODE_HOME,
//     PI_CODING_AGENT_DIR) through TerminalLaunch.Env and pre-seed files
//     there (hooks, update/onboarding suppression). TranscriptPath gets the
//     same options, so it can derive that home again without adapter state.
//   - Hook payloads: WriteTerminalHookScript writes a hook program that
//     appends the payload — from stdin (claude, codex hooks, copilot, kimi)
//     or from its last argument (codex notify) — as one line to SignalFile.
//     A CLI without shell hooks (pi, omp) can have an extension write the
//     same kind of line instead.
//   - Submit: the runner pastes with `paste-buffer -p -r` (bracketed, LF kept)
//     and presses Enter, repeating Enter until a prompt-submitted signal or a
//     TranscriptUpdate.PromptSubmitted line confirms the turn started (most
//     TUIs swallow the first Enter right after startup).
//   - Interrupt: InterruptKeys is a sequence of key groups sent with a short
//     pause between groups (copilot needs Escape twice, 0.3s apart).
//   - Interrupted turns: CLIs often fire no turn-done hook for them; report
//     TerminalSignalTurnInterrupted (kimi's Interrupt hook, pi's agent_end
//     with stopReason aborted) or TranscriptUpdate.Interrupted (claude's
//     interrupt marker, codex turn_aborted, copilot abort).
type TerminalAdapter interface {
	// NewSessionID returns the session id to pin a fresh run to, or "" when
	// the CLI cannot be told which id to use (the runner then learns it from
	// a signal or the transcript).
	NewSessionID() string

	// Launch builds the interactive command. opts.SessionID is the pinned
	// fresh id (empty on resume or when the CLI picks its own),
	// opts.Exec.ResumeSessionID the id to resume. The adapter wires its
	// turn-done notification to opts.SignalFile and may write helper files
	// (settings, hook scripts, a private config home) under opts.StateDir.
	Launch(opts TerminalLaunchOptions) (TerminalLaunch, error)

	// Startup inspects a capture of the screen while the CLI boots and
	// says whether it is ready for the prompt, which keys dismiss a startup
	// dialog (trust prompt, update notice, onboarding), or that startup
	// cannot succeed.
	Startup(screen string) TerminalStartupStep

	// ParseSignal decodes one line the turn hook appended to the signal
	// file. ok is false for a line that is not a signal.
	ParseSignal(line []byte) (sig TerminalSignal, ok bool)

	// TranscriptPath locates the CLI's session log for sessionID, given the
	// same options Launch got (cwd in opts.Exec.Cwd, the private home under
	// opts.StateDir). "" when it cannot be located yet; a path reported by a
	// signal wins over this one. Called again once a discovered id is known.
	TranscriptPath(opts TerminalLaunchOptions, sessionID string) string

	// NewTranscriptParser returns a parser for the session log, fed one
	// line at a time from the point this run started.
	NewTranscriptParser(model string) TranscriptParser

	// InterruptKeys are the tmux key names that stop the turn in flight
	// without leaving the CLI, as groups sent with a short pause between
	// them (claude: {{"Escape"}}; copilot: {{"Escape"}, {"Escape"}}).
	InterruptKeys() [][]string
}

// TerminalSignalLogs is implemented by an adapter whose CLI records some
// lifecycle facts only in its own log rather than through a hook (agy logs a
// cancelled turn and fires nothing). The runner truncates each file before
// launch, tails it like the signal file, and hands every line to ParseSignal.
type TerminalSignalLogs interface {
	SignalLogs(opts TerminalLaunchOptions) []string
}

// TerminalLaunchOptions is the input to TerminalAdapter.Launch.
type TerminalLaunchOptions struct {
	Exec       ExecOptions
	Executable string // resolved CLI path
	SessionID  string // pinned fresh session id; empty on resume
	SignalFile string // file the CLI's turn hook appends one JSON line to
	StateDir   string // private per-task directory for adapter files
	Logger     *slog.Logger
}

// TerminalLaunch is the interactive command an adapter built.
type TerminalLaunch struct {
	Args []string          // argv after the executable
	Env  map[string]string // extra env on top of Config.Env
	// UnsetEnv names inherited variables to drop from the child (markers a
	// parent CLI session leaves behind). Config.Env and Env still apply.
	UnsetEnv []string
}

// TerminalStartupStep is the adapter's verdict on one startup screen.
type TerminalStartupStep struct {
	Ready  bool     // the CLI accepts a prompt now
	Keys   []string // tmux key names to send to get past a dialog
	Dialog string   // short name of the dialog being dismissed, for logs
	Fail   string   // non-empty: startup cannot succeed (e.g. resume refused)
}

// TerminalSignalKind distinguishes the notifications a turn hook emits.
type TerminalSignalKind string

const (
	// TerminalSignalPromptSubmitted: the CLI accepted a user prompt (a turn
	// started, or a message was queued into the running one).
	TerminalSignalPromptSubmitted TerminalSignalKind = "prompt_submitted"
	// TerminalSignalTurnDone: the agent finished its turn and waits for input.
	TerminalSignalTurnDone TerminalSignalKind = "turn_done"
	// TerminalSignalTurnFailed: the turn ended on an error (API failure).
	TerminalSignalTurnFailed TerminalSignalKind = "turn_failed"
	// TerminalSignalTurnInterrupted: the turn in flight was cut short
	// (Escape) and the CLI is back at its prompt.
	TerminalSignalTurnInterrupted TerminalSignalKind = "turn_interrupted"
	// TerminalSignalSessionStarted: the CLI opened its session. It changes
	// no turn state; it is how a CLI that picks its own id (codex, kimi)
	// reports SessionID and TranscriptPath before the first turn.
	TerminalSignalSessionStarted TerminalSignalKind = "session_started"
)

// TerminalSignal is one decoded hook notification.
type TerminalSignal struct {
	Kind           TerminalSignalKind
	SessionID      string
	TranscriptPath string
	// LastMessage is the agent's final text for the turn when the hook
	// carries it (Claude's Stop hook does); the runner falls back to the
	// transcript otherwise.
	LastMessage string
	Error       string
}

// TranscriptParser turns session-log lines into Messages.
type TranscriptParser interface {
	// Feed consumes one complete line of the session log.
	Feed(line []byte) TranscriptUpdate
	// LastAssistantText is the newest assistant text seen so far.
	LastAssistantText() string
	// Usage is the token usage accumulated from the lines fed.
	Usage() map[string]TokenUsage
}

// TranscriptUpdate is what one session-log line contributed.
type TranscriptUpdate struct {
	// Failure is a terminal provider error recorded in the transcript.
	Failure  string
	Messages []Message
	// Interrupted marks a turn the user cut short. CLIs typically fire no
	// turn-done hook for it (Claude does not), so the transcript is the
	// only place the runner learns the turn is over.
	Interrupted bool
	// SessionID is set when the line names the session it belongs to.
	SessionID string
	// PromptSubmitted marks the line recording a user prompt the CLI
	// accepted. It confirms a submit like TerminalSignalPromptSubmitted, for
	// CLIs whose hooks do not report prompts.
	PromptSubmitted bool
}

// TerminalInfo says where a terminal-mode run can be attached.
type TerminalInfo struct {
	Socket  string `json:"socket"`  // tmux -L socket name
	Session string `json:"session"` // tmux session name
	Host    string `json:"host"`    // host the daemon runs on
}

// TerminalConfig configures a terminal-mode backend for one task.
type TerminalConfig struct {
	// Socket is the tmux -L socket name. Default "multica".
	Socket string
	// SessionName is the tmux session name. Default "multica-<task-id>".
	SessionName string
	// StateDir holds the signal file, launch script, adapter files and
	// terminal.log. Required; the daemon passes the task env root.
	StateDir string
	// Host is reported in TerminalInfo. Default os.Hostname().
	Host string
	// HumanGrace keeps the run open after a turn ends while a member is
	// attached or typed into the pane within this window — the human is
	// driving. Zero ends the run at the first idle turn end; negative uses
	// the default of 60s.
	HumanGrace time.Duration
	// StartupTimeout bounds the boot-and-dismiss-dialogs phase. Default 90s.
	StartupTimeout time.Duration
	// PromptConfirmTimeout bounds how long a submitted prompt may go without
	// any sign that the CLI took it (submit hook, turn end, transcript
	// growth, a working indicator) before the run fails instead of idling
	// until the daemon's watchdog. Default 3m.
	PromptConfirmTimeout time.Duration
	// Width and Height of the tmux window. Default 200x50.
	Width, Height int
	// OnStart is called once the tmux session exists, so the daemon can
	// report where to attach.
	OnStart func(TerminalInfo)
}

// DefaultTerminalSocket is the tmux socket production terminal runs use.
const DefaultTerminalSocket = "multica"

// DefaultTerminalHumanGrace is how long a run stays open after a turn ends
// once a member typed into it (or while one is attached).
const DefaultTerminalHumanGrace = 60 * time.Second

// terminalAdapters maps a provider to its adapter constructor.
var terminalAdapters = map[string]func(cfg Config) TerminalAdapter{
	"codex":    func(cfg Config) TerminalAdapter { return &codexTerminalAdapter{cfg: cfg} },
	"claude":   func(cfg Config) TerminalAdapter { return &claudeTerminalAdapter{cfg: cfg} },
	"pi":       func(cfg Config) TerminalAdapter { return &piTerminalAdapter{cfg: cfg} },
	"freehand": func(cfg Config) TerminalAdapter { return &freehandTerminalAdapter{cfg: cfg} },
	"antigravity": func(cfg Config) TerminalAdapter {
		return &antigravityTerminalAdapter{cfg: cfg}
	},
}

// terminalDefaultExecutables names the CLI binary of a provider whose
// executable is not called after the provider.
var terminalDefaultExecutables = map[string]string{"antigravity": "agy"}

// HasTerminalAdapter reports whether provider can run in terminal mode.
func HasTerminalAdapter(provider string) bool {
	_, ok := terminalAdapters[provider]
	return ok
}

// TerminalSessionName is the tmux session name for a task.
func TerminalSessionName(taskID string) string {
	return "multica-" + taskID
}

// TerminalHookInput says where a CLI hands its hook program the payload.
type TerminalHookInput int

const (
	// TerminalHookStdin: the payload arrives on stdin (claude and codex
	// hooks, copilot, kimi).
	TerminalHookStdin TerminalHookInput = iota
	// TerminalHookLastArg: the payload is the last argument (codex notify).
	TerminalHookLastArg
)

// WriteTerminalHookScript writes an executable hook program at path that
// appends its payload, newlines folded to spaces, as one line to signalFile.
// The line goes out in a single write, so hooks firing together do not
// interleave inside a line.
func WriteTerminalHookScript(path, signalFile string, in TerminalHookInput) error {
	read := "payload=$(cat | tr '\\n' ' ')"
	if in == TerminalHookLastArg {
		read = "eval \"payload=\\${$#}\"\npayload=$(printf '%s' \"$payload\" | tr '\\n' ' ')"
	}
	script := "#!/bin/sh\n# Multica terminal mode turn hook (DEMO1-383).\n" + read + "\nprintf '%s\\n' \"$payload\" >> " + shellQuote(signalFile) + "\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		return fmt.Errorf("write terminal hook script: %w", err)
	}
	return nil
}
