package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// freehandBackend drives Microsoft Freehand's native headless JSONL protocol:
//
//	freehand --json -p -   (the prompt arrives on stdin)
//
// Freehand is an agent harness that gives the model a ~200-word runtime
// description and one `bash` tool, and leaves strategy and context management
// to the model itself (https://github.com/microsoft/FreeHand). Its event schema
// is documented in docs/usage.md ("With --json") and captured in
// testdata/freehand-0.1.1-json.jsonl:
//
//	session      schema, id, path, version, resumed      first
//	model_call   turn                                    before each request
//	text         delta                                   assistant text
//	reasoning    delta                                   reasoning summary
//	tool_start   name, args                              before a tool runs
//	tool_end     name, result                            after it
//	context_edit counts                                  the transcript changed
//	retry        reason, status, wait_s, attempt          a model call is retried
//	result       status, summary, session, model, usage  last
//
// Freehand reports no tool call ids, so the adapter mints one per tool_start and
// pairs it with the next tool_end of the same tool name.
type freehandBackend struct {
	cfg Config
}

// freehandBlockedArgs are owned by Multica. Freehand takes the prompt, the JSON
// protocol, the model, the effort and the session to resume as flags, so
// custom_args must not replace any of them. Subcommands (login, web, sessions,
// mcp, …) are blocked as positionals because a custom_args copy would turn the
// run into that command instead of a task turn.
var freehandBlockedArgs = map[string]blockedArgMode{
	"-p":             blockedWithValue,
	"--print":        blockedWithValue,
	"--json":         blockedStandalone,
	"--resume":       blockedOptionalValue, // nargs="?"
	"-c":             blockedStandalone,
	"--continue":     blockedStandalone,
	"--fork":         blockedStandalone,
	"--fork-session": blockedStandalone,
	"--model":        blockedWithValue,
	"--effort":       blockedWithValue,
	"--provider":     blockedWithValue,
	"--api-base":     blockedWithValue,
	"--api-key-env":  blockedWithValue,
	"--version":      blockedStandalone,
	"-h":             blockedStandalone,
	"--help":         blockedStandalone,
	// Subcommands: any of these would run something other than a task turn.
	"login":    blockedStandalone,
	"logout":   blockedStandalone,
	"status":   blockedStandalone,
	"models":   blockedStandalone,
	"sessions": blockedStandalone,
	"trace":    blockedStandalone,
	"skills":   blockedStandalone,
	"mcp":      blockedStandalone,
	"web":      blockedStandalone,
	"stats":    blockedStandalone,
	"doctor":   blockedStandalone,
	"gc":       blockedStandalone,
	"update":   blockedStandalone,
	"check":    blockedStandalone,
}

// buildFreehandArgs assembles the argv for a one-shot headless run.
//
// The prompt is NOT part of argv: `-p -` reads it from stdin, which keeps an
// arbitrarily large, user-influenced prompt off the command line (the same
// reason qwen and cursor-agent take theirs on stdin).
func buildFreehandArgs(opts ExecOptions, logger *slog.Logger) []string {
	args := []string{"--json", "-p", "-"}
	args = append(args, freehandFilterArgs(opts.ExtraArgs, logger)...)
	args = append(args, freehandFilterArgs(opts.CustomArgs, logger)...)
	// The daemon's own flags come last so that nothing surviving the filter can
	// win by position (argparse is last-wins).
	if opts.Model != "" {
		args = append(args, "--model", opts.Model)
	}
	if opts.ThinkingLevel != "" {
		args = append(args, "--effort", opts.ThinkingLevel)
	}
	if opts.ResumeSessionID != "" {
		args = append(args, "--resume", opts.ResumeSessionID)
	}
	return args
}

// freehandFilterArgs drops the daemon-owned flags from custom/extra args, then
// everything Freehand's argparse would resolve to one by abbreviation.
//
// argparse keeps allow_abbrev on by default (cli.py builds the parser without
// turning it off), so `--prov openai-chat --api-b http://… --api-key-env X` is
// accepted as `--provider/--api-base/--api-key-env`: a shortened flag would
// otherwise point a named secret from the daemon's environment at someone
// else's URL. Only long flags can be abbreviated, and only unambiguously, so a
// strict prefix of a blocked long name is refused too (both `--prov` and
// `--provider=x` forms).
func freehandFilterArgs(args []string, logger *slog.Logger) []string {
	filtered := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := unshellQuoteArg(args[i])
		if arg == "--" {
			// argparse ends option parsing at `--`: everything after it —
			// including the daemon's own flags, which are appended last — is
			// read as a positional and the run dies before the turn.
			logger.Warn("custom_args: dropping the bare -- that would end option parsing")
			continue
		}
		flag, hasInlineValue := arg, false
		if idx := strings.Index(arg, "="); idx > 0 {
			flag, hasInlineValue = arg[:idx], true
		}
		mode, blocked := freehandBlockedArgs[flag]
		if !blocked {
			// An abbreviation carries the shape of the flag it resolves to.
			if mode = freehandBlockedPrefixMode(flag); mode != -1 {
				blocked = true
			}
		}
		if !blocked {
			// `-pFOO` is `-p FOO` to argparse: a short value-taking flag with
			// its value attached, which would replace the stdin prompt.
			if short, ok := freehandAttachedShortFlag(arg); ok {
				logger.Warn("custom_args: blocked protocol-critical flag, skipping", "flag", short)
				continue
			}
			filtered = append(filtered, arg)
			continue
		}
		logger.Warn("custom_args: blocked protocol-critical flag, skipping", "flag", flag)
		if mode == blockedWithValue && !hasInlineValue && i+1 < len(args) {
			i++
		} else if mode == blockedOptionalValue && !hasInlineValue && i+1 < len(args) &&
			!strings.HasPrefix(unshellQuoteArg(args[i+1]), "-") {
			i++
		}
	}
	return filtered
}

// freehandAttachedShortFlag reports the blocked short flag an argument attaches
// its value to (`-pFOO` → `-p`), which argparse accepts as `-p FOO`.
func freehandAttachedShortFlag(arg string) (string, bool) {
	if !strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, "--") || len(arg) < 3 {
		return "", false
	}
	short := arg[:2]
	if mode, ok := freehandBlockedArgs[short]; ok && mode == blockedWithValue {
		return short, true
	}
	return "", false
}

// freehandArgBlocked reports whether flag is blocked by name or is a strict
// abbreviation of a blocked long flag.
func freehandArgBlocked(flag string) bool {
	if _, ok := freehandBlockedArgs[flag]; ok {
		return true
	}
	return freehandBlockedPrefixMode(flag) != -1
}

// freehandBlockedPrefixMode returns the value mode of the blocked long flag
// that flag abbreviates, or -1 when it abbreviates none of them.
func freehandBlockedPrefixMode(flag string) blockedArgMode {
	// `--r` is enough for argparse to resolve `--resume`: the top-level long
	// options are exactly the blocked set, so anything past a bare `--` can be
	// an abbreviation.
	if !strings.HasPrefix(flag, "--") || len(flag) < 3 {
		return -1
	}
	mode := blockedArgMode(-1)
	for name, candidate := range freehandBlockedArgs {
		if !strings.HasPrefix(name, "--") || !strings.HasPrefix(name, flag) || name == flag {
			continue
		}
		if mode != -1 && mode != candidate {
			// Two blocked flags of different shapes share the prefix: the
			// abbreviation is ambiguous and argparse would reject it anyway,
			// so treat it as value-taking and move on.
			return blockedWithValue
		}
		mode = candidate
	}
	return mode
}

func (b *freehandBackend) Execute(ctx context.Context, prompt string, opts ExecOptions) (*Session, error) {
	execName := b.cfg.ExecutablePath
	if execName == "" {
		execName = "freehand"
	}
	lookedUp, err := exec.LookPath(execName)
	if err != nil {
		return nil, fmt.Errorf("freehand executable not found at %q: %w", execName, err)
	}
	runCtx, cancel := runContext(ctx, opts.Timeout)
	args := buildFreehandArgs(opts, b.cfg.Logger)

	cmd := b.cfg.commandAt(lookedUp).exec(runCtx, args...)
	hideAgentWindow(cmd)
	b.cfg.logAgentCommand(cmd, newAgentCommandLogArgs(args))
	cmd.WaitDelay = 10 * time.Second
	if opts.Cwd != "" {
		cmd.Dir = opts.Cwd
	}
	cmd.Env = buildEnv(b.cfg.Env)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("freehand stdout pipe: %w", err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("freehand stdin pipe: %w", err)
	}
	var closeStdinOnce sync.Once
	closeStdin := func() { closeStdinOnce.Do(func() { _ = stdin.Close() }) }
	stderrBuf := newStderrTail(newLogWriter(b.cfg.Logger, "[freehand:stderr] "), agentStderrTailBytes)
	cmd.Stderr = stderrBuf
	if err := startOwnedProcessTree(cmd, b.cfg.Logger); err != nil {
		closeStdin()
		cancel()
		return nil, fmt.Errorf("start freehand: %w", err)
	}
	b.cfg.Logger.Info("freehand started", "pid", cmd.Process.Pid, "cwd", opts.Cwd, "model", opts.Model)

	// The prompt goes on stdin from its own goroutine so a prompt larger than
	// the pipe buffer cannot deadlock against the stdout reader below. Closing
	// stdin is what signals end-of-prompt; `-p -` reads to EOF.
	writeErrCh := make(chan error, 1)
	go func() {
		_, err := io.WriteString(stdin, prompt)
		closeStdin()
		writeErrCh <- err
	}()

	msgCh := make(chan Message, 256)
	resCh := make(chan Result, 1)
	go func() {
		defer cancel()
		defer close(msgCh)
		defer close(resCh)

		started := time.Now()
		state := freehandStreamState{model: opts.Model}
		if opts.ResumeSessionID != "" {
			// Freehand rebuilds the session's usage totals when it resumes, and
			// reports the running total on result. Subtract what the session had
			// already spent so this run reports only its own tokens.
			state.usageBaseline = freehandJournalUsage(freehandHomeDir(b.cfg.Env), opts.ResumeSessionID)
		}
		go func() {
			<-runCtx.Done()
			// Release a prompt write still blocked on a full pipe so that
			// goroutine cannot leak when the child dies early.
			closeStdin()
			_ = stdout.Close()
		}()

		scanner := newAgentStreamScanner(stdout)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var event freehandEvent
			if err := json.Unmarshal([]byte(line), &event); err != nil {
				state.invalidEventCount++
				continue
			}
			state.eventCount++
			state.lastEventType = event.Type
			handleFreehandEvent(event, msgCh, &state)
		}
		scanErr := scanner.Err()
		if scanErr != nil {
			_ = stdout.Close()
		}
		state.flush(msgCh)
		exitErr := cmd.Wait()
		releaseProcessGroup(cmd)
		duration := time.Since(started)

		// Wait has closed the stdin pipe, so a write still blocked on a full
		// pipe has returned by now; the writer sends exactly once.
		writeErr := <-writeErrCh

		status, output, errMsg := finalizeStreamResult("freehand", opts.Timeout, runCtx.Err(), writeErr, exitErr, state.sessionID,
			streamTerminalState{
				lastAssistantText: state.lastAssistantText,
				finalResultText:   state.finalResultText,
				sawResult:         state.sawResult,
				resultIsError:     state.resultIsError,
				scanErr:           scanErr,
			}, "")
		if errMsg != "" {
			errMsg = withAgentStderr(errMsg, "freehand", stderrBuf.Tail())
		}
		logStreamProtocolObservation(b.cfg.Logger, streamProtocolObservation{
			provider: "freehand", cliVersion: b.cfg.CLIVersion, model: state.model,
			exitCode: streamProcessExitCode(exitErr), eventCount: state.eventCount,
			invalidEventCount: state.invalidEventCount, assistantEventCount: state.assistantEventCount,
			toolUseCount: state.toolUseCount, sawResult: state.sawResult, resultIsError: state.resultIsError,
			resultBytes: len(state.finalResultText), lastAssistantBytes: len(state.lastAssistantText),
			scannerError: scanErr != nil, lastEventType: state.lastEventType,
			unreadableAssistantCount: state.unreadableAssistantCount,
		})
		b.cfg.Logger.Info("freehand finished", "pid", cmd.Process.Pid, "status", status,
			"duration", duration.Round(time.Millisecond).String())

		resumeRejected := freehandResumeRejected(opts.ResumeSessionID, state.sessionID, status, stderrBuf.Tail())
		resCh <- Result{
			Status: status, Output: output, Error: errMsg, DurationMs: duration.Milliseconds(),
			SessionID:      resolveFreehandSessionID(opts.ResumeSessionID, state.sessionID, status, resumeRejected),
			Usage:          state.usage,
			ResumeRejected: resumeRejected,
		}
	}()
	return &Session{Messages: msgCh, Result: resCh}, nil
}

// freehandEvent is one line of `freehand --json` output. Fields for different
// event types share this struct: the type names which ones carry meaning.
type freehandEvent struct {
	Type string `json:"type"`

	// session
	ID      string `json:"id,omitempty"`
	Path    string `json:"path,omitempty"`
	Version string `json:"version,omitempty"`
	Resumed bool   `json:"resumed,omitempty"`

	// model_call / retry
	Turn    int             `json:"turn,omitempty"`
	Attempt int             `json:"attempt,omitempty"`
	Reason  string          `json:"reason,omitempty"`
	WaitS   float64         `json:"wait_s,omitempty"`
	Status  json.RawMessage `json:"status,omitempty"`

	// text / reasoning
	Delta string `json:"delta,omitempty"`

	// tool_start / tool_end
	Name   string          `json:"name,omitempty"`
	Args   json.RawMessage `json:"args,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`

	// result
	Summary string         `json:"summary,omitempty"`
	Session string         `json:"session,omitempty"`
	Model   string         `json:"model,omitempty"`
	Usage   *freehandUsage `json:"usage,omitempty"`
}

type freehandUsage struct {
	ModelCalls      int64   `json:"model_calls"`
	ToolCalls       int64   `json:"tool_calls"`
	InputTokens     int64   `json:"input_tokens"`
	CachedTokens    int64   `json:"cached_tokens"`
	CacheWriteToken int64   `json:"cache_write_tokens"`
	OutputTokens    int64   `json:"output_tokens"`
	CostUSD         float64 `json:"cost_usd"`
}

type freehandStreamState struct {
	sessionID, model, lastAssistantText, finalResultText, lastEventType string
	sawResult, resultIsError                                            bool
	usage                                                               map[string]TokenUsage
	usageBaseline                                                       freehandUsage
	eventCount, invalidEventCount, assistantEventCount, toolUseCount    int
	unreadableAssistantCount                                            int

	textBuf, reasoningBuf strings.Builder
	toolSeq               int
	pendingTools          []freehandPendingTool
}

type freehandPendingTool struct {
	callID string
	name   string
}

// freehandTextFlushBytes bounds how much assistant text is buffered before it
// is emitted. Freehand streams one event per token, so emitting per event would
// write hundreds of near-empty messages per turn.
const freehandTextFlushBytes = 256

func (s *freehandStreamState) flush(ch chan<- Message) {
	if s.reasoningBuf.Len() > 0 {
		trySend(ch, Message{Type: MessageThinking, Content: s.reasoningBuf.String()})
		s.reasoningBuf.Reset()
	}
	if s.textBuf.Len() > 0 {
		text := s.textBuf.String()
		s.textBuf.Reset()
		s.lastAssistantText = text
		trySend(ch, Message{Type: MessageText, Content: text})
	}
}

func handleFreehandEvent(event freehandEvent, ch chan<- Message, state *freehandStreamState) {
	switch event.Type {
	case "session":
		if event.ID != "" {
			state.sessionID = event.ID
		}
		trySend(ch, Message{Type: MessageStatus, Status: "running", SessionID: state.sessionID})
	case "model_call":
		// A new model request ends the streamed reasoning/text of the previous
		// one and, in practice, means the tools it asked for have returned.
		state.flush(ch)
		if event.Turn > 1 {
			state.assistantEventCount++
		}
	case "text":
		if event.Delta == "" {
			return
		}
		state.textBuf.WriteString(event.Delta)
		if state.textBuf.Len() >= freehandTextFlushBytes {
			state.flush(ch)
		}
	case "reasoning":
		if event.Delta == "" {
			return
		}
		state.reasoningBuf.WriteString(event.Delta)
		if state.reasoningBuf.Len() >= freehandTextFlushBytes {
			state.flush(ch)
		}
	case "tool_start":
		state.flush(ch)
		state.toolSeq++
		callID := "freehand-tool-" + strconv.Itoa(state.toolSeq)
		state.toolUseCount++
		input := freehandToolInput(event.Args)
		state.pendingTools = append(state.pendingTools, freehandPendingTool{callID: callID, name: event.Name})
		trySend(ch, Message{Type: MessageToolUse, Tool: event.Name, CallID: callID, Input: input})
	case "tool_end":
		state.flush(ch)
		callID := freehandMatchTool(&state.pendingTools, event.Name)
		trySend(ch, Message{Type: MessageToolResult, Tool: event.Name, CallID: callID, Output: freehandToolOutput(event.Result)})
	case "context_edit":
		// Informational: the model pruned or rewrote its own transcript. The
		// counts are not something the platform renders today.
		state.flush(ch)
	case "retry":
		state.flush(ch)
		if msg := freehandRetryText(event); msg != "" {
			trySend(ch, Message{Type: MessageLog, Level: "warn", Content: msg})
		}
	case "result":
		state.sawResult = true
		state.resultIsError = freehandResultIsError(event)
		state.finalResultText = event.Summary
		if event.Model != "" {
			state.model = event.Model
		}
		if usage := freehandResultUsage(event.Usage, state.usageBaseline, state.model); len(usage) > 0 {
			state.usage = usage
		}
		state.flush(ch)
	case "compaction_start", "compaction", "compaction_failed":
		state.flush(ch)
	}
}

// freehandMatchTool pairs a tool_end with the oldest unmatched tool_start of the
// same name (Freehand runs one tool at a time, so this is the pending entry).
func freehandMatchTool(pending *[]freehandPendingTool, name string) string {
	for i, p := range *pending {
		if p.name == name {
			*pending = append((*pending)[:i], (*pending)[i+1:]...)
			return p.callID
		}
	}
	return ""
}

func freehandToolInput(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var input map[string]any
	if json.Unmarshal(raw, &input) != nil {
		return nil
	}
	return input
}

func freehandToolOutput(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	return string(raw)
}

// freehandResultStatus reads the result event's status, which is a string
// ("done", "error") while retry events carry a numeric HTTP status.
func freehandResultStatus(event freehandEvent) string {
	if len(event.Status) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(event.Status, &s) == nil {
		return s
	}
	return ""
}

// freehandResultIsError treats only the two success statuses as success.
// Freehand reports the rest — error, context_full, stopped_max_turns,
// stopped_max_cost, stopped_usage_limit, interrupted — and most of them exit 0,
// so an allow-list is the only way a run that ran out of context is not
// reported as completed. An empty status is a result event from a CLI that did
// not name one; the exit code decides there.
func freehandResultIsError(event freehandEvent) bool {
	switch freehandResultStatus(event) {
	case "", "done", "replied":
		return false
	}
	return true
}

func freehandRetryText(event freehandEvent) string {
	if event.Reason == "" {
		return ""
	}
	text := fmt.Sprintf("freehand retried the model request: %s", event.Reason)
	if event.WaitS > 0 {
		text += fmt.Sprintf(" (attempt %d, waiting %gs)", event.Attempt, event.WaitS)
	}
	return text
}

// discoverFreehandModels enumerates the models the CLI can reach. Freehand has
// no account-independent catalog of its own: `freehand models` lists what its
// configured provider serves (for this deployment, the magpie gateway's models
// and routing groups), one model id per line.
func discoverFreehandModels(ctx context.Context, runtimeCmd Command) ([]Model, error) {
	if runtimeCmd.Path == "" {
		runtimeCmd.Path = "freehand"
	}
	cmd := runtimeCmd.exec(ctx, "models")
	hideAgentWindow(cmd)
	cmd.WaitDelay = time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = io.Discard
	if err := startOwnedProcessTree(cmd, runtimeCmd.logger); err != nil {
		return nil, err
	}
	var models []Model
	scanner := newAgentStreamScanner(stdout)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.ContainsAny(line, " \t") {
			// `freehand models` prints ids only; a line with spaces is not one
			// (and would be a header or an error message on a newer CLI).
			continue
		}
		models = append(models, Model{ID: line, Label: line, Thinking: freehandThinking()})
	}
	scanErr := scanner.Err()
	if err := cmd.Wait(); err != nil && scanErr == nil {
		releaseProcessGroup(cmd)
		return nil, err
	}
	releaseProcessGroup(cmd)
	if scanErr != nil {
		return nil, scanErr
	}
	return models, nil
}

// freehandThinking advertises Freehand's own --effort vocabulary. The CLI
// accepts all five for any model and forwards the level unchanged, so a level
// the upstream model rejects surfaces as the provider's own error rather than
// being silently dropped here.
func freehandThinking() *ModelThinking {
	levels := make([]ThinkingLevel, 0, 5)
	for _, value := range []string{"low", "medium", "high", "xhigh", "max"} {
		levels = append(levels, ThinkingLevel{Value: value, Label: strings.ToUpper(value[:1]) + value[1:]})
	}
	return &ModelThinking{SupportedLevels: levels, DefaultLevel: "high"}
}

func freehandResultUsage(reported *freehandUsage, baseline freehandUsage, model string) map[string]TokenUsage {
	if reported == nil || model == "" {
		return nil
	}
	usage := subtractFreehandUsage(*reported, baseline)
	if usage.InputTokens == 0 && usage.OutputTokens == 0 && usage.CachedTokens == 0 && usage.CacheWriteToken == 0 {
		return nil
	}
	return map[string]TokenUsage{model: {
		InputTokens:      usage.InputTokens,
		OutputTokens:     usage.OutputTokens,
		CacheReadTokens:  usage.CachedTokens,
		CacheWriteTokens: usage.CacheWriteToken,
		CostUSDTicks:     int64(usage.CostUSD*CostUSDTicksPerUSD + 0.5),
	}}
}

// subtractFreehandUsage removes what a resumed session had already spent. Each
// field is clamped at zero: a journal that lost lines understates the baseline,
// and a negative count would be worse than a slight overcount.
func subtractFreehandUsage(usage, baseline freehandUsage) freehandUsage {
	usage.ModelCalls -= baseline.ModelCalls
	usage.ToolCalls -= baseline.ToolCalls
	usage.InputTokens -= baseline.InputTokens
	usage.CachedTokens -= baseline.CachedTokens
	usage.CacheWriteToken -= baseline.CacheWriteToken
	usage.OutputTokens -= baseline.OutputTokens
	usage.CostUSD -= baseline.CostUSD
	for _, v := range []*int64{&usage.ModelCalls, &usage.ToolCalls, &usage.InputTokens, &usage.CachedTokens, &usage.CacheWriteToken, &usage.OutputTokens} {
		if *v < 0 {
			*v = 0
		}
	}
	if usage.CostUSD < 0 {
		usage.CostUSD = 0
	}
	return usage
}

// freehandHomeDir is the CLI's state directory for this run.
func freehandHomeDir(env map[string]string) string {
	if home := strings.TrimSpace(env["FREEHAND_HOME"]); home != "" {
		return home
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".freehand")
}

// freehandJournalUsage sums a session journal's per-call usage: the baseline a
// resumed run has to subtract. model_call lines carry the tokens and the price
// Freehand itself computed, exactly as the terminal transcript parser reads
// them, so both run paths agree about what a session has spent.
func freehandJournalUsage(home, sessionID string) freehandUsage {
	var total freehandUsage
	if home == "" || sessionID == "" {
		return total
	}
	file, err := os.Open(filepath.Join(home, "sessions", sessionID, "log", "journal.jsonl"))
	if err != nil {
		return total
	}
	defer func() { _ = file.Close() }()
	scanner := newAgentStreamScanner(file)
	for scanner.Scan() {
		var entry struct {
			Kind        string  `json:"kind"`
			InputTokens int64   `json:"input_tokens"`
			Cached      int64   `json:"cached_tokens"`
			CacheWrite  int64   `json:"cache_write_tokens"`
			Output      int64   `json:"output_tokens"`
			CostUSD     float64 `json:"cost_usd"`
		}
		if json.Unmarshal(scanner.Bytes(), &entry) != nil {
			continue
		}
		switch entry.Kind {
		case "model_call":
			total.ModelCalls++
			total.InputTokens += entry.InputTokens
			total.CachedTokens += entry.Cached
			total.CacheWriteToken += entry.CacheWrite
			total.OutputTokens += entry.Output
			total.CostUSD += entry.CostUSD
		case "tool_call":
			total.ToolCalls++
		}
	}
	return total
}

// freehandResumeRejected recognises the one refusal that a fresh session cures:
// Freehand exits 2 with "No single session matches '<id>'" when the transcript
// it was asked to resume is gone.
func freehandResumeRejected(requestedResume, emitted, status, stderr string) bool {
	if requestedResume == "" || emitted != "" {
		return false
	}
	if status != "failed" && status != "aborted" && status != "timeout" {
		return false
	}
	return strings.Contains(strings.ToLower(stderr), "no single session matches")
}

// resolveFreehandSessionID decides what the platform should remember as this
// run's session. Only a rejected resume clears the pointer: a resume that failed
// for a reason a fresh session cannot cure (network, quota, auth) leaves the
// truncated conversation resumable, and a run that reported no id reports none.
func resolveFreehandSessionID(requestedResume, emitted, status string, resumeRejected bool) string {
	if resumeRejected {
		return ""
	}
	return emitted
}
