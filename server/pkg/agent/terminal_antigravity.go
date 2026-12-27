package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// antigravityTerminalAdapter runs the Antigravity CLI's (`agy`) interactive
// TUI in the shared tmux lifecycle (DEMO1-1717).
//
// agy assigns its own conversation id when the first prompt goes in, so
// NewSessionID returns "" and the id arrives with the first hook payload.
// Turn state comes from agy's lifecycle hooks (`.agents/hooks.json` in the
// working directory, the workspace customization root agy discovers):
//
//   - SessionStart: the conversation exists (fresh runs only, fired with the
//     first prompt);
//   - PreInvocation with invocationNum 0: a user prompt started a turn;
//   - Stop: the execution loop ended, with a terminationReason.
//
// agy fires no hook and writes no transcript record when Escape cancels a
// turn. The only trace is a glog line in its --log-file, so the adapter
// routes that log into the runner as a second signal source
// (TerminalSignalLogs) and recognises the cancel line there.
//
// Messages and usage come from the per-conversation transcript_full.jsonl,
// whose path every hook payload carries.
type antigravityTerminalAdapter struct {
	cfg     Config
	logFile string
	resume  string
	// promptShownAt is when Startup first saw agy's input prompt; it bounds
	// the wait for the experiments refresh.
	promptShownAt time.Time
}

// antigravityExperimentsRefreshedLog is the glog line agy writes once its
// post-login experiment flags have loaded, about 6s after boot. agy draws its
// input prompt before that. A prompt submitted earlier starts a conversation
// without the flags: agy waits 3s for them, then runs the turn with no
// workspace hooks (and no AGENTS.md rules), so the runner sees no
// PreInvocation, no Stop and no transcript path, and fails the run as an
// unconfirmed prompt although agy answered. Across 174 terminal runs on
// demo1, all 7 hookless ones sent their prompt before this line and all 167
// hooked ones after it (DEMO1-2566).
const antigravityExperimentsRefreshedLog = "Experiments refreshed after login"

// antigravityExperimentsWait caps how long Startup holds a drawn prompt back
// waiting for antigravityExperimentsRefreshedLog, so a log wording change in
// a future agy degrades to the old race instead of a startup failure.
var antigravityExperimentsWait = 30 * time.Second

func (a *antigravityTerminalAdapter) NewSessionID() string      { return "" }
func (a *antigravityTerminalAdapter) InterruptKeys() [][]string { return [][]string{{"Escape"}} }

// antigravityTerminalBlockedArgs extends the headless deny-list: print-mode
// flags make no sense in the TUI, and the session/permission/log flags are
// owned by the adapter.
var antigravityTerminalBlockedArgs = func() map[string]blockedArgMode {
	m := make(map[string]blockedArgMode, len(antigravityBlockedArgs)+6)
	for k, v := range antigravityBlockedArgs {
		m[k] = v
	}
	for k, v := range map[string]blockedArgMode{
		"-r": blockedWithValue, "--resume": blockedWithValue,
		"--output-format": blockedWithValue, "--input-format": blockedWithValue,
		"--json-schema": blockedWithValue, "--remote-agent": blockedStandalone,
	} {
		m[k] = v
	}
	return m
}()

// antigravityTerminalHookName is the named hook the adapter owns inside
// .agents/hooks.json; other named hooks in that file are left alone.
const antigravityTerminalHookName = "multica-terminal"

func (a *antigravityTerminalAdapter) Launch(opts TerminalLaunchOptions) (TerminalLaunch, error) {
	a.logFile = antigravityTerminalLogFile(opts)
	a.resume = opts.Exec.ResumeSessionID

	hook := filepath.Join(opts.StateDir, "agy-terminal-hook.sh")
	if err := writeAntigravityTerminalHookScript(hook, opts.SignalFile); err != nil {
		return TerminalLaunch{}, err
	}
	if err := installAntigravityTerminalHooks(opts.Exec.Cwd, hook); err != nil {
		return TerminalLaunch{}, err
	}

	logger := opts.Logger
	if logger == nil {
		logger = a.cfg.Logger
	}
	// --dangerously-skip-permissions: the daemon runs agy unattended, as the
	// headless backend does; a member who attaches can still interrupt.
	args := []string{"--dangerously-skip-permissions", "--log-file", a.logFile}
	if opts.Exec.Model != "" {
		args = append(args, "--model", opts.Exec.Model)
	}
	if opts.Exec.ResumeSessionID != "" {
		args = append(args, "--conversation", opts.Exec.ResumeSessionID)
	}
	if opts.Exec.Cwd != "" {
		args = append(args, "--add-dir", filepath.Clean(opts.Exec.Cwd))
	}
	args = append(args, filterCustomArgs(opts.Exec.ExtraArgs, antigravityTerminalBlockedArgs, logger)...)
	args = append(args, filterCustomArgs(opts.Exec.CustomArgs, antigravityTerminalBlockedArgs, logger)...)
	return TerminalLaunch{Args: args}, nil
}

// SignalLogs implements TerminalSignalLogs: agy's own log is where a
// cancelled turn shows up.
func (a *antigravityTerminalAdapter) SignalLogs(opts TerminalLaunchOptions) []string {
	return []string{antigravityTerminalLogFile(opts)}
}

func antigravityTerminalLogFile(opts TerminalLaunchOptions) string {
	return filepath.Join(opts.StateDir, "agy.log")
}

// writeAntigravityTerminalHookScript writes the hook program. agy hands the
// payload on stdin and expects a JSON object on stdout; "{}" leaves every
// decision at its default.
func writeAntigravityTerminalHookScript(path, signalFile string) error {
	script := "#!/bin/sh\n# Multica terminal mode turn hook for agy (DEMO1-1717).\n" +
		"payload=$(cat | tr '\\n' ' ')\n" +
		"printf '%s\\n' \"$payload\" >> " + shellQuote(signalFile) + "\n" +
		"printf '{}\\n'\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		return fmt.Errorf("write agy terminal hook script: %w", err)
	}
	return nil
}

// installAntigravityTerminalHooks registers the hook program under
// <cwd>/.agents/hooks.json, keeping any other named hooks in the file.
func installAntigravityTerminalHooks(cwd, hook string) error {
	if cwd == "" {
		return fmt.Errorf("agy terminal mode needs a working directory for its hooks")
	}
	dir := filepath.Join(cwd, ".agents")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create agy customization dir: %w", err)
	}
	path := filepath.Join(dir, "hooks.json")
	hooks := map[string]any{}
	if data, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(data))) > 0 {
		if err := json.Unmarshal(data, &hooks); err != nil {
			return fmt.Errorf("agy hooks file %s is not valid JSON: %w", path, err)
		}
	}
	handler := []map[string]any{{"type": "command", "command": shellQuote(hook), "timeout": 10}}
	hooks[antigravityTerminalHookName] = map[string]any{
		"SessionStart":  handler,
		"PreInvocation": handler,
		"Stop":          handler,
	}
	data, err := json.MarshalIndent(hooks, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("write agy hooks file: %w", err)
	}
	return nil
}

func (a *antigravityTerminalAdapter) Startup(screen string) TerminalStartupStep {
	if a.resume != "" {
		// agy silently opens a new conversation when --conversation names
		// one it does not have, which would leave every hook under a foreign
		// id. Its log names the data dir as soon as it boots; the
		// conversation's brain directory must exist under it.
		if dir := readAntigravityAppDataDir(a.logFile); dir != "" {
			if _, err := os.Stat(filepath.Join(dir, "brain", a.resume)); os.IsNotExist(err) {
				return TerminalStartupStep{Fail: "agy: no conversation found with id " + a.resume}
			}
		}
	}
	switch {
	case strings.Contains(screen, "Do you trust the contents of this project?"):
		// "Yes, I trust this folder" is preselected.
		return TerminalStartupStep{Keys: []string{"Enter"}, Dialog: "project trust"}
	case strings.Contains(screen, "? for shortcuts"):
		if a.experimentsLoaded() {
			return TerminalStartupStep{Ready: true}
		}
	}
	return TerminalStartupStep{}
}

// experimentsLoaded reports whether a prompt submitted now gets agy's hooks:
// the experiments refresh is in the log, there is no log to read, or the
// wait has run out.
func (a *antigravityTerminalAdapter) experimentsLoaded() bool {
	if a.logFile == "" {
		return true
	}
	if a.promptShownAt.IsZero() {
		a.promptShownAt = time.Now()
	}
	if data, err := os.ReadFile(a.logFile); err == nil && strings.Contains(string(data), antigravityExperimentsRefreshedLog) {
		return true
	}
	if time.Since(a.promptShownAt) >= antigravityExperimentsWait {
		if a.cfg.Logger != nil {
			a.cfg.Logger.Warn("agy terminal: experiments refresh not seen in log; submitting anyway, hooks may not fire", "log", a.logFile, "waited", antigravityExperimentsWait)
		}
		return true
	}
	return false
}

// antigravityHookPayload is the subset of an agy hook payload the runner
// needs. Keys are camelCase (protojson).
type antigravityHookPayload struct {
	HookEventName     string `json:"hookEventName"`
	ConversationID    string `json:"conversationId"`
	TranscriptPath    string `json:"transcriptPath"`
	InvocationNum     *int   `json:"invocationNum"`
	TerminationReason string `json:"terminationReason"`
	Error             string `json:"error"`
	FullyIdle         *bool  `json:"fullyIdle"`
}

// antigravityCancelLogRe matches the glog line agy writes when Escape (or a
// remote cancel) stops the turn in flight:
//
//	I1130 05:05:38.891471 2199 conversation_manager.go:2194] Cancelling
//	in-progress response for conversation 4f20e3ca-85cf-49c8-a846-30014ce9d8ad
var antigravityCancelLogRe = regexp.MustCompile(`Cancelling in-progress response for conversation ([0-9a-fA-F-]{36})`)

func (a *antigravityTerminalAdapter) ParseSignal(line []byte) (TerminalSignal, bool) {
	if m := antigravityCancelLogRe.FindSubmatch(line); m != nil {
		return TerminalSignal{Kind: TerminalSignalTurnInterrupted, SessionID: string(m[1])}, true
	}
	var p antigravityHookPayload
	if json.Unmarshal(line, &p) != nil || p.HookEventName == "" {
		return TerminalSignal{}, false
	}
	sig := TerminalSignal{SessionID: p.ConversationID, TranscriptPath: p.TranscriptPath}
	switch p.HookEventName {
	case "SessionStart":
		sig.Kind = TerminalSignalSessionStarted
	case "PreInvocation":
		if p.InvocationNum == nil || *p.InvocationNum != 0 {
			// Later invocations are steps of the same turn.
			return TerminalSignal{}, false
		}
		sig.Kind = TerminalSignalPromptSubmitted
	case "Stop":
		if p.FullyIdle != nil && !*p.FullyIdle {
			// The loop paused while a background command still runs; agy
			// re-enters it when the command reports back.
			return TerminalSignal{}, false
		}
		switch {
		case p.TerminationReason == "USER_CANCELED":
			sig.Kind = TerminalSignalTurnInterrupted
		case p.TerminationReason == "ERROR" || p.TerminationReason == "MAX_TOKEN_BUDGET_EXCEEDED" || p.Error != "":
			sig.Kind = TerminalSignalTurnFailed
			sig.Error = p.Error
			if sig.Error == "" {
				sig.Error = "agy ended the turn: " + strings.ToLower(p.TerminationReason)
			}
		default:
			sig.Kind = TerminalSignalTurnDone
		}
	default:
		return TerminalSignal{}, false
	}
	return sig, true
}

// TranscriptPath derives transcript_full.jsonl for a known conversation (a
// resume). A fresh run learns the path from the first hook payload.
func (a *antigravityTerminalAdapter) TranscriptPath(opts TerminalLaunchOptions, sessionID string) string {
	if sessionID == "" {
		return ""
	}
	dir := readAntigravityAppDataDir(antigravityTerminalLogFile(opts))
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, ".gemini", "antigravity-cli")
	}
	return filepath.Join(dir, "brain", sessionID, ".system_generated", "logs", "transcript_full.jsonl")
}

func (a *antigravityTerminalAdapter) NewTranscriptParser(model string) TranscriptParser {
	return &antigravityTranscriptParser{model: model}
}

// antigravityTranscriptParser reads agy's transcript_full.jsonl. A turn opens
// with a USER_INPUT record; PLANNER_RESPONSE records carry the model's text,
// thinking, tool calls and token usage; the records that follow a planner
// response with tool calls are those calls' results, in order. Tool calls
// carry no id, so one is derived from the planner step index.
type antigravityTranscriptParser struct {
	model   string
	last    string
	pending []antigravityPendingCall
	usage   map[string]TokenUsage
}

type antigravityPendingCall struct{ id, name string }

type antigravityTranscriptStep struct {
	StepIndex       int             `json:"step_index"`
	Source          string          `json:"source"`
	Type            string          `json:"type"`
	Status          string          `json:"status"`
	Model           string          `json:"model"`
	Content         json.RawMessage `json:"content"`
	Thinking        string          `json:"thinking"`
	InputTokens     int64           `json:"input_tokens"`
	CacheReadTokens int64           `json:"cache_read_tokens"`
	OutputTokens    int64           `json:"output_tokens"`
	ToolCalls       []struct {
		Name string         `json:"name"`
		Args map[string]any `json:"args"`
	} `json:"tool_calls"`
}

func (p *antigravityTranscriptParser) Feed(line []byte) TranscriptUpdate {
	var s antigravityTranscriptStep
	if json.Unmarshal(line, &s) != nil || s.Type == "" {
		return TranscriptUpdate{}
	}
	var content string
	if len(s.Content) > 0 && string(s.Content) != "null" {
		if json.Unmarshal(s.Content, &content) != nil {
			content = string(s.Content)
		}
	}
	up := TranscriptUpdate{}
	switch s.Type {
	case "USER_INPUT":
		p.pending = nil
		up.PromptSubmitted = true
	case "PLANNER_RESPONSE":
		if s.Source != "MODEL" || s.Status != "DONE" {
			return up
		}
		model := s.Model
		if model == "" {
			model = p.model
		}
		if model == "" {
			model = "unknown"
		}
		p.model = model
		if s.InputTokens != 0 || s.OutputTokens != 0 || s.CacheReadTokens != 0 {
			if p.usage == nil {
				p.usage = make(map[string]TokenUsage)
			}
			u := p.usage[model]
			u.InputTokens += s.InputTokens
			u.OutputTokens += s.OutputTokens
			u.CacheReadTokens += s.CacheReadTokens
			p.usage[model] = u
		}
		if strings.TrimSpace(s.Thinking) != "" {
			up.Messages = append(up.Messages, Message{Type: MessageThinking, Content: s.Thinking})
		}
		if strings.TrimSpace(content) != "" {
			p.last = content
			up.Messages = append(up.Messages, Message{Type: MessageText, Content: content})
		}
		for i, c := range s.ToolCalls {
			id := "agy-" + strconv.Itoa(s.StepIndex) + "-" + strconv.Itoa(i)
			p.pending = append(p.pending, antigravityPendingCall{id: id, name: c.Name})
			up.Messages = append(up.Messages, Message{Type: MessageToolUse, CallID: id, Tool: c.Name, Input: c.Args})
		}
	default:
		if len(p.pending) == 0 {
			return up
		}
		call := p.pending[0]
		p.pending = p.pending[1:]
		up.Messages = append(up.Messages, Message{Type: MessageToolResult, CallID: call.id, Tool: call.name, Output: content})
	}
	return up
}

func (p *antigravityTranscriptParser) LastAssistantText() string    { return p.last }
func (p *antigravityTranscriptParser) Usage() map[string]TokenUsage { return p.usage }
