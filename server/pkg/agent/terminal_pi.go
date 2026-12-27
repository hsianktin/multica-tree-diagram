package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

// piTerminalAdapter runs Pi's interactive TUI in the shared tmux lifecycle.
// Pi has no shell-hook configuration, so a small explicitly loaded extension
// translates its lifecycle events into the runner's signal file. The session
// JSONL remains the source of transcript messages and usage.
type piTerminalAdapter struct {
	cfg        Config
	signalFile string
}

func (a *piTerminalAdapter) NewSessionID() string      { return uuid.NewString() }
func (a *piTerminalAdapter) InterruptKeys() [][]string { return [][]string{{"Escape"}} }

var piTerminalBlockedArgs = func() map[string]blockedArgMode {
	m := make(map[string]blockedArgMode, len(piBlockedArgs)+14)
	for k, v := range piBlockedArgs {
		m[k] = v
	}
	for k, v := range map[string]blockedArgMode{
		"--continue": blockedStandalone, "-c": blockedStandalone,
		"--resume": blockedStandalone, "-r": blockedStandalone,
		"--session-id": blockedWithValue, "--session-dir": blockedWithValue,
		"--fork": blockedWithValue, "--no-session": blockedStandalone,
		"--model": blockedWithValue, "--provider": blockedWithValue,
		"--tui-mode": blockedWithValue, "--approve": blockedStandalone,
		"-a": blockedStandalone, "--no-approve": blockedStandalone,
		"-na": blockedStandalone,
	} {
		m[k] = v
	}
	return m
}()

func (a *piTerminalAdapter) Launch(opts TerminalLaunchOptions) (TerminalLaunch, error) {
	a.signalFile = opts.SignalFile
	extension := filepath.Join(opts.StateDir, "pi-terminal-hook.ts")
	if err := os.WriteFile(extension, []byte(piTerminalHookExtension), 0o600); err != nil {
		return TerminalLaunch{}, fmt.Errorf("write pi terminal hook: %w", err)
	}
	logger := opts.Logger
	if logger == nil {
		logger = a.cfg.Logger
	}
	args := appendPiActivationSystemPrompt(nil, opts.Exec)
	args = append(args, filterCustomArgs(opts.Exec.ExtraArgs, piTerminalBlockedArgs, logger)...)
	args = append(args, filterCustomArgs(opts.Exec.CustomArgs, piTerminalBlockedArgs, logger)...)
	if opts.Exec.ResumeSessionID != "" {
		args = append(args, "--session", opts.Exec.ResumeSessionID)
	} else {
		args = append(args, "--session-id", opts.SessionID)
	}
	if opts.Exec.Model != "" {
		args = append(args, "--model", opts.Exec.Model)
	}
	if opts.Exec.ThinkingLevel != "" {
		args = append(args, "--thinking", opts.Exec.ThinkingLevel)
	}
	// regular mode keeps the pane in tmux history. --approve is daemon-owned:
	// Multica wrote the project-local AGENTS.md, skills, and optional MCP file.
	args = append(args, "--tui-mode", "regular", "--approve", "--extension", extension)
	binding := opts.SessionID
	if opts.Exec.ResumeSessionID != "" {
		binding = opts.Exec.ResumeSessionID
	}
	return TerminalLaunch{Args: args, Env: map[string]string{
		"MULTICA_PI_SIGNAL_FILE":     opts.SignalFile,
		"MULTICA_PI_SESSION_BINDING": binding,
	}}, nil
}

func (a *piTerminalAdapter) Startup(screen string) TerminalStartupStep {
	lower := strings.ToLower(screen)
	switch {
	case strings.Contains(lower, "session not found"), strings.Contains(lower, "could not find session"):
		return TerminalStartupStep{Fail: "pi could not resume the session: " + strings.TrimSpace(screen)}
	case strings.Contains(screen, "Trust project folder?"):
		// Pi 1.5 selects "Trust" by default. Repeated Enter is harmless: the
		// dialog disappears after the first accepted key.
		return TerminalStartupStep{Keys: []string{"Enter"}, Dialog: "project trust"}
	case a.sessionStarted():
		// Resumed sessions can restore directly into a working turn without
		// redrawing the fresh-start key-hint banner. The task-local lifecycle
		// signal is the stable readiness boundary for both paths.
		return TerminalStartupStep{Ready: true}
	case strings.Contains(screen, "escape interrupt") && strings.Contains(screen, "ctrl+c/ctrl+d clear/exit"):
		return TerminalStartupStep{Ready: true}
	}
	return TerminalStartupStep{}
}

func (a *piTerminalAdapter) sessionStarted() bool {
	if a.signalFile == "" {
		return false
	}
	data, err := os.ReadFile(a.signalFile)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		var event piTerminalSignal
		if json.Unmarshal([]byte(line), &event) == nil && event.Kind == TerminalSignalSessionStarted {
			return true
		}
	}
	return false
}

type piTerminalSignal struct {
	Kind           TerminalSignalKind `json:"kind"`
	SessionID      string             `json:"session_id"`
	TranscriptPath string             `json:"transcript_path"`
	Error          string             `json:"error"`
}

func (a *piTerminalAdapter) ParseSignal(line []byte) (TerminalSignal, bool) {
	var p piTerminalSignal
	if json.Unmarshal(line, &p) != nil {
		return TerminalSignal{}, false
	}
	switch p.Kind {
	case TerminalSignalSessionStarted, TerminalSignalPromptSubmitted,
		TerminalSignalTurnDone, TerminalSignalTurnFailed, TerminalSignalTurnInterrupted:
		return TerminalSignal{Kind: p.Kind, SessionID: p.SessionID, TranscriptPath: p.TranscriptPath, Error: p.Error}, true
	default:
		return TerminalSignal{}, false
	}
}

func (a *piTerminalAdapter) TranscriptPath(_ TerminalLaunchOptions, sessionID string) string {
	if filepath.IsAbs(sessionID) {
		return sessionID
	}
	return ""
}

func (a *piTerminalAdapter) NewTranscriptParser(model string) TranscriptParser {
	return &piTranscriptParser{model: model, tools: make(map[string]string)}
}

type piTranscriptParser struct {
	model string
	last  string
	tools map[string]string
	usage map[string]TokenUsage
}

type piTranscriptEntry struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	Message struct {
		Role         string `json:"role"`
		Model        string `json:"model"`
		StopReason   string `json:"stopReason"`
		ErrorMessage string `json:"errorMessage"`
		ToolCallID   string `json:"toolCallId"`
		ToolName     string `json:"toolName"`
		Content      []struct {
			Type      string         `json:"type"`
			Text      string         `json:"text"`
			Thinking  string         `json:"thinking"`
			ID        string         `json:"id"`
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
			Content   any            `json:"content"`
		} `json:"content"`
		Usage *piUsage `json:"usage"`
	} `json:"message"`
}

func (p *piTranscriptParser) Feed(line []byte) TranscriptUpdate {
	var e piTranscriptEntry
	if json.Unmarshal(line, &e) != nil {
		return TranscriptUpdate{}
	}
	if e.Type == "session" {
		return TranscriptUpdate{SessionID: e.ID}
	}
	if e.Type != "message" {
		return TranscriptUpdate{}
	}
	up := TranscriptUpdate{}
	switch e.Message.Role {
	case "user":
		up.PromptSubmitted = true
	case "assistant":
		model := e.Message.Model
		if model == "" {
			model = p.model
		}
		if model == "" {
			model = "unknown"
		}
		p.model = model
		if e.Message.Usage != nil {
			if p.usage == nil {
				p.usage = make(map[string]TokenUsage)
			}
			u := p.usage[model]
			u.InputTokens += e.Message.Usage.Input
			u.OutputTokens += e.Message.Usage.Output
			u.CacheReadTokens += e.Message.Usage.CacheRead
			u.CacheWriteTokens += e.Message.Usage.CacheWrite
			p.usage[model] = u
		}
		var text strings.Builder
		for _, c := range e.Message.Content {
			switch c.Type {
			case "text":
				text.WriteString(c.Text)
			case "thinking":
				if c.Thinking != "" {
					up.Messages = append(up.Messages, Message{Type: MessageThinking, Content: c.Thinking})
				}
			case "toolCall":
				p.tools[c.ID] = c.Name
				up.Messages = append(up.Messages, Message{Type: MessageToolUse, CallID: c.ID, Tool: c.Name, Input: c.Arguments})
			}
		}
		if s := stripPiToolCallMarkup(text.String()); s != "" {
			p.last = s
			up.Messages = append(up.Messages, Message{Type: MessageText, Content: s})
		}
		if e.Message.StopReason == "error" {
			up.Failure = e.Message.ErrorMessage
			if up.Failure == "" {
				up.Failure = "pi ended the turn with an error"
			}
			up.Messages = append(up.Messages, Message{Type: MessageError, Content: up.Failure})
		}
	case "toolResult":
		var out strings.Builder
		for _, c := range e.Message.Content {
			if c.Text != "" {
				out.WriteString(c.Text)
			} else if c.Content != nil {
				data, _ := json.Marshal(c.Content)
				out.Write(data)
			}
		}
		callID := e.Message.ToolCallID
		up.Messages = append(up.Messages, Message{Type: MessageToolResult, CallID: callID, Tool: p.tools[callID], Output: out.String()})
		delete(p.tools, callID)
	}
	return up
}

func (p *piTranscriptParser) LastAssistantText() string    { return p.last }
func (p *piTranscriptParser) Usage() map[string]TokenUsage { return p.usage }

// piTerminalHookExtension is loaded explicitly even when the agent disables
// extension discovery. It contains no policy or prompt text; it only exports
// Pi lifecycle facts to the generic runner.
const piTerminalHookExtension = `import { appendFileSync } from "node:fs";

const signalFile = process.env.MULTICA_PI_SIGNAL_FILE;
const binding = process.env.MULTICA_PI_SESSION_BINDING || "";

export default function (pi) {
  // Pi can reuse this module factory across session replacement generations.
  // Keep mutable lifecycle state inside the registration closure so a newer
  // runner cannot change the transcript attributed to an older runner's
  // remaining settle handlers.
  let transcriptPath = "";
  function refreshTranscript(ctx) {
    transcriptPath = ctx.sessionManager.getSessionFile() || transcriptPath;
  }
  function emit(kind, extra = {}) {
    if (!signalFile) return;
    appendFileSync(signalFile, JSON.stringify({
      kind,
      session_id: binding,
      transcript_path: transcriptPath,
      ...extra,
    }) + "\n", { encoding: "utf8", mode: 0o600 });
  }

  let outcome = "completed";
  pi.on("session_start", (_event, ctx) => { refreshTranscript(ctx); emit("session_started"); });
  pi.on("before_agent_start", (_event, ctx) => { refreshTranscript(ctx); emit("prompt_submitted"); });
  pi.on("agent_before_settle", (event) => { outcome = event.outcome; });
  pi.on("agent_settled", (event) => {
    if (event.aborted) emit("turn_interrupted");
    else if (outcome === "error") emit("turn_failed", { error: "pi ended the turn with an error" });
    else emit("turn_done");
    outcome = "completed";
  });
}
`
