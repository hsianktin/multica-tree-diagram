package agent

import (
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// freehandTerminalAdapter runs Freehand's interactive TUI in the shared tmux
// lifecycle (DEMO1-383). Freehand assigns its own session id (`20261204-013909-
// be6fd1`), so the runner learns it from the CLI's own lifecycle hooks, which
// the daemon writes into the task-local Freehand home (freehand_home.go):
//
//	on_session_start → {"event":"on_session_start","session":"…"}
//	post_turn        → {"event":"post_turn","session":"…","status":"replied"}
//
// Freehand fires no hook for a prompt it accepted, so the journal line it
// writes for the accepted prompt (`{"kind":"user"}`) is what confirms the
// submit; an interrupted turn writes `{"kind":"interrupt"}` and fires no
// post_turn at all, which is why the journal is the authority for that state.
//
// The pane is a real prompt-toolkit TUI: while a turn runs, typed text is
// queued for the model's next step ("enter queues a message"), and Escape
// interrupts the turn. Both are what Session.Steer/Interrupt do here.
type freehandTerminalAdapter struct {
	cfg Config
}

func (a *freehandTerminalAdapter) NewSessionID() string { return "" }

func (a *freehandTerminalAdapter) InterruptKeys() [][]string { return [][]string{{"Escape"}} }

func (a *freehandTerminalAdapter) Launch(opts TerminalLaunchOptions) (TerminalLaunch, error) {
	logger := opts.Logger
	if logger == nil {
		logger = a.cfg.Logger
	}
	if logger == nil {
		logger = slog.Default()
	}
	// freehandFilterArgs, not filterCustomArgs: argparse's abbreviations resolve
	// to the daemon-owned flags too, and in terminal mode the provider, base URL
	// and key variable are not on argv at all — they come from the task home's
	// config.json — so an abbreviated --api-base/--api-key-env here would
	// redirect a named daemon secret at a URL of the caller's choosing.
	args := freehandFilterArgs(opts.Exec.ExtraArgs, logger)
	args = append(args, freehandFilterArgs(opts.Exec.CustomArgs, logger)...)
	if opts.Exec.ResumeSessionID != "" {
		args = append(args, "--resume", opts.Exec.ResumeSessionID)
	}
	if opts.Exec.Model != "" {
		args = append(args, "--model", opts.Exec.Model)
	}
	if opts.Exec.ThinkingLevel != "" {
		args = append(args, "--effort", opts.Exec.ThinkingLevel)
	}
	// The hook script the daemon wrote into the task home appends its payload to
	// the run's signal file; the variable is per run, so two runs of one agent
	// never mix signals even though the home is shared.
	return TerminalLaunch{
		Args: args,
		Env:  map[string]string{"MULTICA_FREEHAND_SIGNAL_FILE": opts.SignalFile},
	}, nil
}

func (a *freehandTerminalAdapter) Startup(screen string) TerminalStartupStep {
	lower := strings.ToLower(screen)
	switch {
	case strings.Contains(lower, "no single session matches"):
		return TerminalStartupStep{Fail: "freehand could not resume the session: " + strings.TrimSpace(screen)}
	case strings.Contains(screen, "Do you trust the files in this folder?"):
		// The daemon pre-answers this for the task workdir, so it only appears
		// when that write did not land (or the home is not the daemon's). "Yes"
		// is the default row; repeated Enter is harmless.
		return TerminalStartupStep{Keys: []string{"Enter"}, Dialog: "project trust"}
	case strings.Contains(screen, "Ask anything"):
		// The prompt box's placeholder. Ready for the prompt.
		return TerminalStartupStep{Ready: true}
	case strings.Contains(screen, "esc to interrupt"):
		// A resumed session can restore straight into a running turn without
		// drawing the prompt box.
		return TerminalStartupStep{Ready: true}
	case strings.Contains(screen, "for shortcuts"):
		// The footer keeps the same text in every non-busy state; it is the
		// fallback for a build whose placeholder wording changes.
		return TerminalStartupStep{Ready: true}
	}
	return TerminalStartupStep{}
}

// freehandSignal is one lifecycle-hook payload (hooks.py: {"event": …} plus the
// event's own fields, one JSON object per line on stdin).
type freehandSignal struct {
	Event   string  `json:"event"`
	Session string  `json:"session"`
	Cwd     string  `json:"cwd"`
	Status  string  `json:"status"`
	Elapsed float64 `json:"elapsed_s"`
}

func (a *freehandTerminalAdapter) ParseSignal(line []byte) (TerminalSignal, bool) {
	var sig freehandSignal
	if json.Unmarshal(line, &sig) != nil {
		return TerminalSignal{}, false
	}
	switch sig.Event {
	case "on_session_start":
		return TerminalSignal{Kind: TerminalSignalSessionStarted, SessionID: sig.Session}, true
	case "post_turn":
		switch sig.Status {
		case "replied", "done":
			return TerminalSignal{Kind: TerminalSignalTurnDone, SessionID: sig.Session}, true
		default:
			// context_full and every error status name themselves; nothing else
			// in the payload explains the failure.
			errText := sig.Status
			if errText == "" {
				errText = "turn failed"
			}
			return TerminalSignal{Kind: TerminalSignalTurnFailed, SessionID: sig.Session, Error: errText}, true
		}
	}
	return TerminalSignal{}, false
}

// TranscriptPath locates the session journal Freehand appends to. It needs the
// id: Freehand names the directory after it, so there is nothing to guess
// before the on_session_start hook reports one.
func (a *freehandTerminalAdapter) TranscriptPath(opts TerminalLaunchOptions, sessionID string) string {
	if sessionID == "" {
		return ""
	}
	home := strings.TrimSpace(a.cfg.Env["FREEHAND_HOME"])
	if home == "" {
		return ""
	}
	return filepath.Join(home, "sessions", sessionID, "log", "journal.jsonl")
}

func (a *freehandTerminalAdapter) NewTranscriptParser(model string) TranscriptParser {
	return &freehandJournalParser{model: model}
}

// freehandJournalEntry is one line of a session's log/journal.jsonl.
type freehandJournalEntry struct {
	Kind             string  `json:"kind"`
	Turn             int     `json:"turn"`
	Text             string  `json:"text"`
	Tool             string  `json:"tool"`
	Args             string  `json:"args"`
	Output           string  `json:"output"`
	ExitCode         *int    `json:"exit_code"`
	Killed           bool    `json:"killed"`
	Status           string  `json:"status"`
	Summary          string  `json:"summary"`
	Model            string  `json:"model"`
	InputTokens      int64   `json:"input_tokens"`
	CachedTokens     int64   `json:"cached_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	OutputTokens     int64   `json:"output_tokens"`
	CostUSD          float64 `json:"cost_usd"`
	ContextOnly      bool    `json:"context_only"`
}

type freehandJournalParser struct {
	model         string
	lastAssistant string
	usage         map[string]TokenUsage
	toolSeq       int
	pendingTools  []freehandPendingTool
}

// freehandToolOutputBytes bounds how much of a tool's captured output is
// reported per call. The full text stays in the session's log/outputs file.
const freehandToolOutputBytes = 16 << 10

func (p *freehandJournalParser) Feed(line []byte) TranscriptUpdate {
	var e freehandJournalEntry
	if json.Unmarshal(line, &e) != nil {
		return TranscriptUpdate{}
	}
	up := TranscriptUpdate{}
	switch e.Kind {
	case "user":
		// The prompt Freehand accepted. A steered message is another one, but
		// a context-only note (`add_user_context`, e.g. from `!cmd` typed in
		// the pane) starts no turn: counting it as a submitted prompt would
		// leave the run waiting for a turn that never comes.
		if e.ContextOnly {
			return up
		}
		up.PromptSubmitted = true
	case "assistant":
		if e.Text == "" {
			return up
		}
		p.lastAssistant = e.Text
		up.Messages = append(up.Messages, Message{Type: MessageText, Content: e.Text})
	case "reasoning":
		if e.Text != "" {
			up.Messages = append(up.Messages, Message{Type: MessageThinking, Content: e.Text})
		}
	case "tool_call":
		p.toolSeq++
		callID := "freehand-journal-" + strconv.Itoa(p.toolSeq)
		p.pendingTools = append(p.pendingTools, freehandPendingTool{callID: callID, name: e.Tool})
		up.Messages = append(up.Messages, Message{
			Type:   MessageToolUse,
			Tool:   e.Tool,
			CallID: callID,
			Input:  freehandToolCallInput(e.Args),
		})
	case "tool_result":
		callID := freehandMatchTool(&p.pendingTools, e.Tool)
		up.Messages = append(up.Messages, Message{
			Type:   MessageToolResult,
			Tool:   e.Tool,
			CallID: callID,
			Output: freehandToolResultText(e),
		})
	case "model_call":
		model := e.Model
		if model == "" {
			model = p.model
		}
		if model != "" && (e.InputTokens > 0 || e.OutputTokens > 0 || e.CachedTokens > 0 || e.CacheWriteTokens > 0) {
			if p.usage == nil {
				p.usage = make(map[string]TokenUsage)
			}
			u := p.usage[model]
			u.InputTokens += e.InputTokens
			u.OutputTokens += e.OutputTokens
			u.CacheReadTokens += e.CachedTokens
			u.CacheWriteTokens += e.CacheWriteTokens
			// Freehand prices each call itself, which is the only figure that
			// respects per-request rules (long-context multipliers, cache
			// writes). Sum it rather than re-deriving from token counts.
			u.CostUSDTicks += int64(e.CostUSD*CostUSDTicksPerUSD + 0.5)
			p.usage[model] = u
		}
	case "interrupt":
		// Freehand fires no post_turn hook for an interrupted turn; this line
		// is the only signal that the turn is over.
		up.Interrupted = true
	case "turn_end":
		// Freehand journals turn_end only when the turn itself ended in error.
		// post_turn normally carries that, but its hook has a 15 s limit, so
		// this line is the fallback that keeps a failed turn from looking idle.
		if e.Status != "" && e.Status != "ok" && e.Status != "done" && e.Status != "replied" {
			up.Failure = e.Summary
			if up.Failure == "" {
				up.Failure = "freehand turn ended with status " + e.Status
			}
		}
	case "finish":
		switch e.Status {
		case "done", "replied", "":
			// Clean end of the run.
		default:
			up.Failure = e.Summary
			if up.Failure == "" {
				up.Failure = "freehand ended with status " + e.Status
			}
		}
	}
	return up
}

func (p *freehandJournalParser) LastAssistantText() string { return p.lastAssistant }

func (p *freehandJournalParser) Usage() map[string]TokenUsage { return p.usage }

// freehandToolCallInput turns the journal's args string (Freehand records the
// tool arguments as a JSON string) back into the map the transcript renders.
func freehandToolCallInput(raw string) map[string]any {
	if raw == "" {
		return nil
	}
	var input map[string]any
	if json.Unmarshal([]byte(raw), &input) != nil {
		return map[string]any{"args": raw}
	}
	return input
}

// freehandToolResultText reads the captured output file and appends the exit
// status Freehand recorded, so a failed command is not mistaken for a quiet one.
func freehandToolResultText(e freehandJournalEntry) string {
	var out string
	if e.Output != "" {
		if data, err := readFileHead(e.Output, freehandToolOutputBytes); err == nil {
			out = data
		}
	}
	var status string
	if e.Killed {
		status = "killed"
	} else if e.ExitCode != nil {
		status = "exit " + strconv.Itoa(*e.ExitCode)
	}
	switch {
	case status != "" && strings.TrimSpace(out) == "":
		return "[" + status + "]"
	case status != "":
		return strings.TrimRight(out, "\n") + "\n[" + status + "]"
	default:
		return out
	}
}

// readFileHead reads at most limit bytes from path.
func readFileHead(path string, limit int) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, limit)
	// io.ReadFull is the whole point: a short read would mark a file of exactly
	// limit bytes as truncated and could cut a UTF-8 rune in half.
	n, err := io.ReadFull(f, buf)
	if n == 0 && err != nil {
		return "", err
	}
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return "", err
	}
	text := string(buf[:n])
	if n == limit {
		// Cut at a rune boundary: the last byte may be the start of a
		// multi-byte character.
		text = strings.ToValidUTF8(text, "")
		text += "\n…"
	}
	return text, nil
}
