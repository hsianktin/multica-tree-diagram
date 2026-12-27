package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

// claudeTerminalAdapter runs interactive Claude Code (no -p) for terminal
// mode (DEMO1-383). Behaviour below was probed against Claude Code 2.1.310
// in a tmux pane:
//
//   - --session-id <uuid> pins a fresh session; --resume <id> continues one
//     under the same id. Both are honoured interactively.
//   - Turn done comes from a Stop hook injected through --settings; its
//     payload carries session_id, transcript_path and last_assistant_message.
//     UserPromptSubmit fires for every accepted prompt, including one typed
//     while the agent is busy (it is queued and merged into the running turn,
//     which then ends with ONE Stop). StopFailure fires for a turn that ended
//     on an API error.
//   - Escape stops the turn in flight and leaves the CLI at its prompt. No
//     Stop hook fires for an interrupted turn; the transcript records a user
//     entry "[Request interrupted by user…]" instead, which is what ends the
//     turn here.
//   - The transcript is ~/.claude/projects/<slug>/<session>.jsonl, where the
//     slug is the cwd with every non-alphanumeric byte replaced by '-'
//     (/home/u/.cache/x → -home-u--cache-x). CLAUDE_CONFIG_DIR moves ~/.claude.
//   - A cwd outside every trusted folder shows the workspace trust dialog,
//     with "No, exit" selected by default; Down then Enter accepts it.
type claudeTerminalAdapter struct {
	cfg Config
}

// claudeTerminalBlockedArgs extends the headless blocklist with the flags the
// interactive launch owns: the session pin, the merged settings file, and
// every print-mode flag that would turn the TUI back into a pipe.
var claudeTerminalBlockedArgs = func() map[string]blockedArgMode {
	m := make(map[string]blockedArgMode, len(claudeBlockedArgs)+8)
	for k, v := range claudeBlockedArgs {
		m[k] = v
	}
	m["--print"] = blockedStandalone
	m["--settings"] = blockedWithValue
	m["--session-id"] = blockedWithValue
	m["--resume"] = blockedOptionalValue
	m["-r"] = blockedOptionalValue
	m["--continue"] = blockedStandalone
	m["-c"] = blockedStandalone
	m["--bg"] = blockedStandalone
	m["--background"] = blockedStandalone
	return m
}()

func (a *claudeTerminalAdapter) NewSessionID() string { return uuid.NewString() }

func (a *claudeTerminalAdapter) InterruptKeys() [][]string { return [][]string{{"Escape"}} }

func (a *claudeTerminalAdapter) Launch(opts TerminalLaunchOptions) (TerminalLaunch, error) {
	exec := opts.Exec
	args := []string{}
	switch {
	case exec.ResumeSessionID != "":
		args = append(args, "--resume", exec.ResumeSessionID)
	case opts.SessionID != "":
		args = append(args, "--session-id", opts.SessionID)
	}
	args = append(args,
		"--dangerously-skip-permissions",
		// Same reason as the headless backend (GitHub #2588): with nobody
		// attached the question would block the turn forever. A member who
		// wants to steer types into the pane instead.
		"--disallowedTools", "AskUserQuestion",
	)
	if hasManagedMcpConfig(exec.McpConfig) {
		path := filepath.Join(opts.StateDir, "claude-mcp.json")
		if err := os.WriteFile(path, exec.McpConfig, 0o600); err != nil {
			return TerminalLaunch{}, fmt.Errorf("write claude mcp config: %w", err)
		}
		args = append(args, "--strict-mcp-config", "--mcp-config", path)
	}
	if exec.Model != "" {
		args = append(args, "--model", exec.Model)
	}
	if exec.ThinkingLevel != "" {
		args = append(args, "--effort", exec.ThinkingLevel)
	}
	settingsPath, err := writeClaudeTerminalSettings(opts.StateDir, exec.ClaudeSettingsPath, opts.SignalFile)
	if err != nil {
		return TerminalLaunch{}, err
	}
	logger := opts.Logger
	if logger == nil {
		logger = a.cfg.Logger
	}
	args = append(args, filterCustomArgs(exec.ExtraArgs, claudeTerminalBlockedArgs, logger)...)
	args = append(args, filterCustomArgs(exec.CustomArgs, claudeTerminalBlockedArgs, logger)...)
	// --settings last: it is the only way the turn hook gets in, and the
	// daemon's restrictive skill policy (ClaudeSettingsPath) is merged into it.
	args = append(args, "--settings", settingsPath)
	return TerminalLaunch{Args: args, UnsetEnv: claudeTerminalParentMarkers}, nil
}

// claudeTerminalParentMarkers are variables a parent Claude Code session
// exports to its children. Inherited by the interactive CLI they change how
// it runs: with CLAUDE_CODE_CHILD_SESSION=1 (probed on 2.1.310) the session
// log is not written under ~/.claude/projects, so the run has no transcript
// and cannot be resumed. They only appear when the daemon itself was started
// from inside a Claude Code session, but that is exactly how it gets tested.
var claudeTerminalParentMarkers = []string{
	"CLAUDE_CODE_CHILD_SESSION",
	"CLAUDE_CODE_SESSION_ATTENDED",
	"CLAUDE_CODE_MESSAGING_SOCKET",
	"CLAUDE_CODE_MESSAGING_TOKEN",
	"CLAUDE_CODE_AGENT",
	"CLAUDE_JOB_DIR",
	"CLAUDE_PID",
}

// claudeTurnHookEvents are the hook events wired to the signal file.
var claudeTurnHookEvents = []string{"UserPromptSubmit", "Stop", "StopFailure"}

// writeClaudeTerminalSettings writes the settings file passed via --settings:
// the daemon's managed settings (if any) plus hooks that append each hook
// payload as one line to signalFile. Claude Code takes a single --settings,
// so the two are merged rather than passed separately.
func writeClaudeTerminalSettings(stateDir, basePath, signalFile string) (string, error) {
	settings := map[string]any{}
	if basePath != "" {
		data, err := os.ReadFile(basePath)
		if err != nil {
			return "", fmt.Errorf("read claude settings: %w", err)
		}
		if err := json.Unmarshal(data, &settings); err != nil {
			return "", fmt.Errorf("parse claude settings %s: %w", basePath, err)
		}
	}
	hookScript := filepath.Join(stateDir, "claude-turn-hook.sh")
	if err := WriteTerminalHookScript(hookScript, signalFile, TerminalHookStdin); err != nil {
		return "", err
	}
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	for _, event := range claudeTurnHookEvents {
		existing, _ := hooks[event].([]any)
		hooks[event] = append(existing, map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": shellQuote(hookScript)}},
		})
	}
	settings["hooks"] = hooks
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return "", fmt.Errorf("marshal claude terminal settings: %w", err)
	}
	path := filepath.Join(stateDir, "claude-terminal-settings.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", fmt.Errorf("write claude terminal settings: %w", err)
	}
	return path, nil
}

// Startup recognises the screens Claude Code 2.1.310 can show before its
// prompt. Keys are chosen from what is selected on screen, so sending them
// again on the next poll (the CLI drops keys in its first moments) never
// overshoots.
func (a *claudeTerminalAdapter) Startup(screen string) TerminalStartupStep {
	lower := strings.ToLower(screen)
	switch {
	case strings.Contains(lower, "no conversation found"):
		return TerminalStartupStep{Fail: "claude could not resume the session: " + firstLineContaining(screen, "o conversation found")}
	case strings.Contains(screen, "Yes, I trust this folder"):
		if claudeMenuSelected(screen, "Yes, I trust this folder") {
			return TerminalStartupStep{Keys: []string{"Enter"}, Dialog: "workspace trust"}
		}
		return TerminalStartupStep{Keys: []string{"Down"}, Dialog: "workspace trust"}
	case strings.Contains(screen, "Yes, I accept"):
		// First use of --dangerously-skip-permissions on this account.
		if claudeMenuSelected(screen, "Yes, I accept") {
			return TerminalStartupStep{Keys: []string{"Enter"}, Dialog: "bypass permissions"}
		}
		return TerminalStartupStep{Keys: []string{"Down"}, Dialog: "bypass permissions"}
	case strings.Contains(lower, "select login method") || strings.Contains(lower, "please run /login"):
		return TerminalStartupStep{Fail: "claude is not logged in on the daemon host"}
	case strings.Contains(lower, "press enter to continue"):
		return TerminalStartupStep{Keys: []string{"Enter"}, Dialog: "notice"}
	case claudePromptReady(screen):
		return TerminalStartupStep{Ready: true}
	}
	return TerminalStartupStep{}
}

// claudeMenuSelected reports whether the menu option is the highlighted one
// ("❯ Yes, …").
func claudeMenuSelected(screen, option string) bool {
	for _, line := range strings.Split(screen, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "❯") && strings.Contains(t, option) {
			return true
		}
	}
	return false
}

// claudePromptReady reports the input box: a prompt line "❯ …" directly
// under a horizontal rule. Dialog menus also use "❯", but never under a rule.
func claudePromptReady(screen string) bool {
	lines := strings.Split(screen, "\n")
	for i := 1; i < len(lines); i++ {
		if !strings.HasPrefix(strings.TrimSpace(lines[i]), "❯") {
			continue
		}
		prev := strings.TrimSpace(lines[i-1])
		if prev != "" && strings.Trim(prev, "─") == "" {
			return true
		}
		// The rule may carry the session title on its right ("──── title ─").
		if strings.HasPrefix(prev, "────") {
			return true
		}
	}
	return false
}

func firstLineContaining(screen, needle string) string {
	for _, line := range strings.Split(screen, "\n") {
		if strings.Contains(line, needle) {
			return strings.TrimSpace(line)
		}
	}
	return ""
}

type claudeHookPayload struct {
	HookEventName        string `json:"hook_event_name"`
	SessionID            string `json:"session_id"`
	TranscriptPath       string `json:"transcript_path"`
	LastAssistantMessage string `json:"last_assistant_message"`
	Error                any    `json:"error"`
}

func (a *claudeTerminalAdapter) ParseSignal(line []byte) (TerminalSignal, bool) {
	var p claudeHookPayload
	if err := json.Unmarshal(line, &p); err != nil || p.HookEventName == "" {
		return TerminalSignal{}, false
	}
	sig := TerminalSignal{SessionID: p.SessionID, TranscriptPath: p.TranscriptPath, LastMessage: p.LastAssistantMessage}
	switch p.HookEventName {
	case "UserPromptSubmit":
		sig.Kind = TerminalSignalPromptSubmitted
	case "Stop":
		sig.Kind = TerminalSignalTurnDone
	case "StopFailure":
		sig.Kind = TerminalSignalTurnFailed
		switch e := p.Error.(type) {
		case string:
			sig.Error = e
		case nil:
		default:
			data, _ := json.Marshal(e)
			sig.Error = string(data)
		}
		if p.LastAssistantMessage != "" {
			sig.Error += ": " + p.LastAssistantMessage
		}
		if sig.Error == "" {
			sig.Error = "claude ended the turn on an error"
		}
	default:
		return TerminalSignal{}, false
	}
	return sig, true
}

var claudeSlugUnsafe = regexp.MustCompile(`[^A-Za-z0-9]`)

// claudeProjectSlug is the directory name Claude Code keeps a cwd's sessions
// under (verified on 2.1.310; see the adapter comment).
func claudeProjectSlug(cwd string) string {
	return claudeSlugUnsafe.ReplaceAllString(cwd, "-")
}

func (a *claudeTerminalAdapter) TranscriptPath(opts TerminalLaunchOptions, sessionID string) string {
	return a.transcriptPathIn(opts.Exec.Cwd, sessionID)
}

func (a *claudeTerminalAdapter) transcriptPathIn(cwd, sessionID string) string {
	if sessionID == "" {
		return ""
	}
	root := strings.TrimSpace(a.cfg.Env["CLAUDE_CONFIG_DIR"])
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		root = filepath.Join(home, ".claude")
	}
	if abs, err := filepath.Abs(cwd); err == nil {
		cwd = abs
	}
	return filepath.Join(root, "projects", claudeProjectSlug(cwd), sessionID+".jsonl")
}

func (a *claudeTerminalAdapter) NewTranscriptParser(model string) TranscriptParser {
	return &claudeTranscriptParser{
		model:        model,
		usageByMsg:   map[string]claudeTranscriptUsage{},
		usageEmitted: map[string]struct{}{},
	}
}

// claudeTranscriptParser maps Claude Code session-log entries to Messages,
// mirroring what handleAssistant/handleUser emit for stream-json.
type claudeTranscriptParser struct {
	model string
	// The log writes one entry per content block, each repeating the whole
	// message's usage, so usage is kept per message id and summed once.
	usageByMsg map[string]claudeTranscriptUsage
	usageOrder []string
	lastMsgID  string
	lastText   string
	// usageEmitted marks message ids whose per-request usage has already been
	// attached to a Message. The log writes one entry per content block, each
	// repeating the whole message's usage, so attaching it unconditionally would
	// multiply one request's tokens by its block count.
	usageEmitted map[string]struct{}
}

type claudeTranscriptUsage struct {
	model string
	usage claudeUsage
}

type claudeTranscriptEntry struct {
	Type        string          `json:"type"`
	IsSidechain bool            `json:"isSidechain"`
	IsMeta      bool            `json:"isMeta"`
	SessionID   string          `json:"sessionId"`
	Message     json.RawMessage `json:"message"`
}

type claudeTranscriptMessage struct {
	ID      string          `json:"id"`
	Role    string          `json:"role"`
	Model   string          `json:"model"`
	Content json.RawMessage `json:"content"`
	Usage   *claudeUsage    `json:"usage"`
}

type claudeTranscriptBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
}

func (p *claudeTranscriptParser) Feed(line []byte) TranscriptUpdate {
	var e claudeTranscriptEntry
	if err := json.Unmarshal(line, &e); err != nil {
		return TranscriptUpdate{}
	}
	up := TranscriptUpdate{SessionID: e.SessionID}
	// Sidechain entries belong to subagents; the headless stream does not
	// surface them either.
	if e.IsSidechain || e.IsMeta || len(e.Message) == 0 {
		return up
	}
	var m claudeTranscriptMessage
	if err := json.Unmarshal(e.Message, &m); err != nil {
		return up
	}
	var blocks []claudeTranscriptBlock
	if len(m.Content) > 0 && m.Content[0] == '[' {
		_ = json.Unmarshal(m.Content, &blocks)
	}
	switch e.Type {
	case "assistant":
		if m.ID != "" && m.Usage != nil {
			if _, seen := p.usageByMsg[m.ID]; !seen {
				p.usageOrder = append(p.usageOrder, m.ID)
			}
			p.usageByMsg[m.ID] = claudeTranscriptUsage{model: m.Model, usage: *m.Usage}
		}
		for _, b := range blocks {
			// The message's usage is this one model request's, so it is attached
			// to the first message produced from it — whatever its type — and
			// not repeated for the other blocks of the same message.
			var usage *TokenUsage
			if msgUsage, ok := p.takeRequestUsage(m); ok {
				usage = &msgUsage
			}
			switch b.Type {
			case "text":
				if b.Text == "" {
					continue
				}
				up.Messages = append(up.Messages, Message{Type: MessageText, Content: b.Text, Usage: usage})
				if m.ID != "" && m.ID == p.lastMsgID {
					p.lastText += b.Text
				} else {
					p.lastText = b.Text
				}
				p.lastMsgID = m.ID
			case "thinking":
				if text := firstNonEmpty(b.Thinking, b.Text); text != "" {
					up.Messages = append(up.Messages, Message{Type: MessageThinking, Content: text, Usage: usage})
				}
			case "tool_use":
				var input map[string]any
				if len(b.Input) > 0 {
					_ = json.Unmarshal(b.Input, &input)
				}
				up.Messages = append(up.Messages, Message{Type: MessageToolUse, Tool: b.Name, CallID: b.ID, Input: input, Usage: usage})
			}
		}
	case "user":
		for _, b := range blocks {
			switch b.Type {
			case "tool_result":
				up.Messages = append(up.Messages, Message{Type: MessageToolResult, CallID: b.ToolUseID, Output: claudeToolResultText(b.Content)})
			case "text":
				if strings.HasPrefix(b.Text, "[Request interrupted by user") {
					up.Interrupted = true
				}
			}
		}
	}
	return up
}

// claudeToolResultText renders a tool_result's content: a plain string as
// itself, anything structured as its JSON.
func claudeToolResultText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	if raw[0] == '"' {
		if s, err := strconv.Unquote(string(raw)); err == nil {
			return s
		}
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
	}
	return string(raw)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// takeRequestUsage returns this message's per-request usage the first time it is
// asked for, and nothing afterwards, so the repeating transcript entries do not
// multiply the figure.
func (p *claudeTranscriptParser) takeRequestUsage(m claudeTranscriptMessage) (TokenUsage, bool) {
	if m.Usage == nil {
		return TokenUsage{}, false
	}
	if m.ID != "" {
		if _, done := p.usageEmitted[m.ID]; done {
			return TokenUsage{}, false
		}
		p.usageEmitted[m.ID] = struct{}{}
	}
	u := TokenUsage{
		InputTokens:      m.Usage.InputTokens,
		OutputTokens:     m.Usage.OutputTokens,
		CacheReadTokens:  m.Usage.CacheReadInputTokens,
		CacheWriteTokens: m.Usage.CacheCreationInputTokens,
	}
	if u.InputTokens == 0 && u.OutputTokens == 0 && u.CacheReadTokens == 0 && u.CacheWriteTokens == 0 {
		return TokenUsage{}, false
	}
	return u, true
}

func (p *claudeTranscriptParser) LastAssistantText() string { return p.lastText }

func (p *claudeTranscriptParser) Usage() map[string]TokenUsage {
	out := map[string]TokenUsage{}
	for _, id := range p.usageOrder {
		u := p.usageByMsg[id]
		model := firstNonEmpty(u.model, p.model)
		if model == "" {
			continue
		}
		t := out[model]
		t.InputTokens += u.usage.InputTokens
		t.OutputTokens += u.usage.OutputTokens
		t.CacheReadTokens += u.usage.CacheReadInputTokens
		t.CacheWriteTokens += u.usage.CacheCreationInputTokens
		out[model] = t
	}
	return out
}
