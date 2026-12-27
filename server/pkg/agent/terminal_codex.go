package agent

import (
	"encoding/json"
	"fmt"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// codexTerminalAdapter targets Codex CLI 0.162.1's interactive hooks and
// rollout format. SessionStart pins the CLI-assigned id before input is sent;
// Stop closes a turn, while turn_aborted in the rollout records Escape.
type codexTerminalAdapter struct{ cfg Config }

func (a *codexTerminalAdapter) NewSessionID() string      { return "" }
func (a *codexTerminalAdapter) InterruptKeys() [][]string { return [][]string{{"Escape"}} }

var codexTerminalOwnedConfig = regexp.MustCompile(`^\s*(?:hooks|notify|check_for_update_on_startup|approval_policy|sandbox_mode|features\.(?:hooks|codex_hooks|codex_hooks_v2))(?:\s*\.|\s*=|\s*$)`)
var codexTerminalBlockedArgs = map[string]blockedArgMode{
	"--listen": blockedWithValue, "--remote": blockedWithValue,
	"--remote-auth-token-env": blockedWithValue, "--worktree": blockedStandalone,
	"--profile": blockedWithValue, "-p": blockedWithValue,
	"--model": blockedWithValue, "-m": blockedWithValue,
	"--sandbox": blockedWithValue, "-s": blockedWithValue,
	"--ask-for-approval": blockedWithValue, "-a": blockedWithValue,
	"--no-daemon": blockedStandalone,
	"--dangerously-bypass-approvals-and-sandbox": blockedStandalone,
	"--dangerously-bypass-hook-trust":            blockedStandalone,
	"--cd":                                       blockedWithValue, "-C": blockedWithValue,
	"--no-alt-screen": blockedStandalone,
}

// Codex's inline composer replaces "? for shortcuts" with its status line when
// it shares the footer with notices, so readiness also accepts that line.
// 0.165 leads with "Context N% left"; 0.167 can show only the plan quota,
// "<model> · [branch ·] weekly N% left · ← for agents", so any "· [word] N%
// left" segment counts.
var codexInlineStatusLine = regexp.MustCompile(`(?m)^\s*\S.*·\s*(?:[\pL\d]+\s+)?\d+% left`)

func (a *codexTerminalAdapter) Launch(opts TerminalLaunchOptions) (TerminalLaunch, error) {
	// The daemon prepares this home, including credentials, skills, and the
	// shared session store. Never write hooks or managed MCP into ~/.codex.
	home := strings.TrimSpace(a.cfg.Env["CODEX_HOME"])
	if home == "" {
		return TerminalLaunch{}, fmt.Errorf("codex terminal mode requires a task CODEX_HOME")
	}
	if err := ensureCodexMcpConfig(filepath.Join(home, "config.toml"), opts.Exec.McpConfig, a.cfg.Logger); err != nil {
		return TerminalLaunch{}, fmt.Errorf("apply codex mcp_config: %w", err)
	}
	hook := filepath.Join(opts.StateDir, "codex-turn-hook.sh")
	if err := WriteTerminalHookScript(hook, opts.SignalFile, TerminalHookStdin); err != nil {
		return TerminalLaunch{}, err
	}
	custom := NormalizeCodexLaunchArgs(opts.Exec.ExtraArgs, opts.Exec.CustomArgs, opts.Exec.McpConfig, opts.Logger)
	custom = filterCustomArgs(custom, codexTerminalBlockedArgs, opts.Logger)
	custom = filterCodexConfigOverrides(custom, codexTerminalOwnedConfig, "terminal lifecycle", opts.Logger)
	// Only options belong here: a subcommand or positional prompt could create
	// another session or launch a headless process instead of this task's TUI.
	for i := 0; i < len(custom); i++ {
		arg := custom[i]
		flag, value, inline := strings.Cut(arg, "=")
		if !strings.HasPrefix(arg, "-") || arg == "--" {
			return TerminalLaunch{}, fmt.Errorf("codex terminal custom args must contain options only")
		}
		switch flag {
		case "-c", "--config", "--enable", "--disable", "--add-dir", "--local-provider", "-i", "--image":
			if !inline {
				if i+1 >= len(custom) {
					return TerminalLaunch{}, fmt.Errorf("codex terminal option %s requires a value", flag)
				}
				i++
				value = custom[i]
			}
			if flag == "--disable" && value == "hooks" {
				return TerminalLaunch{}, fmt.Errorf("codex terminal mode requires the hooks feature")
			}
		}
	}
	args := []string{}
	if opts.Exec.ResumeSessionID != "" {
		args = append(args, "resume", opts.Exec.ResumeSessionID)
	}
	args = append(args, custom...)
	// Inline mode keeps the transcript in tmux history, which is what browser
	// viewers scroll through; the alternate screen leaves that history empty.
	args = append(args, "--no-alt-screen", "--no-daemon", "--dangerously-bypass-approvals-and-sandbox", "--dangerously-bypass-hook-trust", "-C", opts.Exec.Cwd,
		"-c", "check_for_update_on_startup=false", "--enable", "hooks")
	if opts.Exec.Model != "" {
		args = append(args, "-m", opts.Exec.Model)
	}
	if opts.Exec.ThinkingLevel != "" {
		args = append(args, "-c", "model_reasoning_effort="+strconv.Quote(opts.Exec.ThinkingLevel))
	}
	if opts.Exec.ServiceTier == codexFastServiceTier {
		args = enforceCodexFastMode(args, opts.Logger)
	}
	for _, event := range []string{"SessionStart", "UserPromptSubmit", "Stop"} {
		args = append(args, "-c", "hooks."+event+"=[{hooks=[{type=\"command\",command="+strconv.Quote(shellQuote(hook))+"}]}]")
	}
	return TerminalLaunch{Args: args, UnsetEnv: []string{"CODEX_THREAD_ID", "CODEX_INTERNAL_ORIGINATOR_OVERRIDE"}}, nil
}

func (a *codexTerminalAdapter) Startup(screen string) TerminalStartupStep {
	lower := strings.ToLower(screen)
	switch {
	case strings.Contains(lower, "no saved session found"), strings.Contains(lower, "no session found"):
		return TerminalStartupStep{Fail: "codex could not resume the session: " + strings.TrimSpace(screen)}
	case strings.Contains(screen, "Sign in with ChatGPT") && strings.Contains(screen, "Provide your own API key"):
		return TerminalStartupStep{Fail: "codex is not logged in on the daemon host"}
	case strings.Contains(screen, "Trust this folder?"):
		if strings.Contains(screen, "› 1. Trust and continue") {
			return TerminalStartupStep{Keys: []string{"Enter"}, Dialog: "workspace trust"}
		}
		return TerminalStartupStep{Keys: []string{"Up"}, Dialog: "workspace trust"}
	case strings.Contains(screen, "Update available") && strings.Contains(screen, "esc skip"):
		return TerminalStartupStep{Keys: []string{"Escape"}, Dialog: "update notice"}
	case strings.Contains(screen, "Resuming session"):
		return TerminalStartupStep{}
	case strings.Contains(screen, "› ") && (strings.Contains(screen, "? for shortcuts") || codexInlineStatusLine.MatchString(screen)):
		return TerminalStartupStep{Ready: true}
	}
	return TerminalStartupStep{}
}

func (a *codexTerminalAdapter) ParseSignal(line []byte) (TerminalSignal, bool) {
	var p claudeHookPayload
	if json.Unmarshal(line, &p) != nil {
		return TerminalSignal{}, false
	}
	sig := TerminalSignal{SessionID: p.SessionID, TranscriptPath: p.TranscriptPath, LastMessage: p.LastAssistantMessage}
	switch p.HookEventName {
	case "SessionStart":
		sig.Kind = TerminalSignalSessionStarted
	case "UserPromptSubmit":
		sig.Kind = TerminalSignalPromptSubmitted
	case "Stop":
		sig.Kind = TerminalSignalTurnDone
	default:
		return TerminalSignal{}, false
	}
	return sig, true
}
func (a *codexTerminalAdapter) TranscriptPath(opts TerminalLaunchOptions, sid string) string {
	if sid == "" {
		return ""
	}
	paths := findCodexSessionRollouts(filepath.Join(a.cfg.Env["CODEX_HOME"], "sessions"), sid)
	if len(paths) > 0 {
		return paths[len(paths)-1]
	}
	return ""
}
func (a *codexTerminalAdapter) NewTranscriptParser(model string) TranscriptParser {
	return &codexTranscriptParser{model: model, tools: map[string]string{}}
}

type codexTranscriptParser struct {
	model, last string
	tools       map[string]string
	previous    *codexRawTokenUsage
	usage       TokenUsage
}

func (p *codexTranscriptParser) Feed(line []byte) TranscriptUpdate {
	var e struct {
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}
	if json.Unmarshal(line, &e) != nil {
		return TranscriptUpdate{}
	}
	var v struct {
		Type      string          `json:"type"`
		Message   string          `json:"message"`
		ID        string          `json:"id"`
		Role      string          `json:"role"`
		Model     string          `json:"model"`
		Name      string          `json:"name"`
		CallID    string          `json:"call_id"`
		Arguments string          `json:"arguments"`
		Input     string          `json:"input"`
		Output    json.RawMessage `json:"output"`
		Content   []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(e.Payload, &v) != nil {
		return TranscriptUpdate{}
	}
	up := TranscriptUpdate{}
	switch e.Type {
	case "session_meta":
		up.SessionID = v.ID
	case "turn_context":
		if v.Model != "" {
			p.model = v.Model
		}
	case "event_msg":
		// Quota failures can end a turn without a Stop hook. Never turn a
		// transient reconnect warning or an assistant quotation into a failure.
		if v.Type == "error" && taskfailure.Classify(v.Message) == taskfailure.ReasonAgentProviderQuotaLimit {
			up.Failure = v.Message
			up.Messages = append(up.Messages, Message{Type: MessageError, Content: v.Message})
		}
		if v.Type == "turn_aborted" {
			up.Interrupted = true
		}
		if v.Type == "token_count" {
			var evt codexSessionTokenCount
			if json.Unmarshal(line, &evt) == nil && evt.Payload != nil && evt.Payload.Info != nil {
				info := evt.Payload.Info
				var delta codexRawTokenUsage
				if info.TotalTokenUsage != nil {
					total := normalizeCodexRawTokenUsage(*info.TotalTokenUsage)
					if p.previous != nil {
						delta = subtractCodexRawTokenUsage(total, *p.previous)
					} else if info.LastTokenUsage != nil {
						delta = normalizeCodexRawTokenUsage(*info.LastTokenUsage)
					} else {
						delta = total
					}
					p.previous = &total
					p.usage.InputTokens += codexUncachedInputTokens(delta.InputTokens, delta.CachedInputTokens)
					p.usage.CacheReadTokens += delta.CachedInputTokens
					// Codex includes reasoning in output_tokens.
					p.usage.OutputTokens += delta.OutputTokens
				}
			}
		}
	case "response_item":
		switch v.Type {
		case "message":
			var texts []string
			for _, c := range v.Content {
				if c.Text != "" {
					texts = append(texts, c.Text)
				}
			}
			text := strings.Join(texts, "\n")
			if v.Role == "assistant" && text != "" {
				p.last = text
				up.Messages = append(up.Messages, Message{Type: MessageText, Content: text})
			}
		case "function_call", "custom_tool_call":
			p.tools[v.CallID] = v.Name
			var input map[string]any
			if v.Type == "function_call" {
				_ = json.Unmarshal([]byte(v.Arguments), &input)
			} else {
				input = map[string]any{"input": v.Input}
			}
			up.Messages = append(up.Messages, Message{Type: MessageToolUse, CallID: v.CallID, Tool: v.Name, Input: input})
		case "function_call_output", "custom_tool_call_output":
			var out string
			if json.Unmarshal(v.Output, &out) != nil {
				out = string(v.Output)
			}
			up.Messages = append(up.Messages, Message{Type: MessageToolResult, CallID: v.CallID, Tool: p.tools[v.CallID], Output: out})
			delete(p.tools, v.CallID)
		}
	}
	return up
}
func (p *codexTranscriptParser) LastAssistantText() string { return p.last }
func (p *codexTranscriptParser) Usage() map[string]TokenUsage {
	if p.usage == (TokenUsage{}) {
		return nil
	}
	return map[string]TokenUsage{p.model: p.usage}
}
