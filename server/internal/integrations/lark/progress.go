package lark

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Live progress card (DEMO1-1104).
//
// While a Feishu-originated chat run works, one interactive card shows what it
// is doing: the recent tool steps, the latest text it wrote, elapsed time and
// the /steer, /redirect, /stop controls. The card is created only once a run
// has been busy for progressFirstCardDelay (quick answers never get one), is
// patched at most every progressPatchInterval, and is finalised as done,
// failed or stopped when the run ends. The agent's answer itself is still sent
// as its own message by the Patcher, so the card is the "process" view and the
// reply stays a normal chat bubble.
//
// State is per task and in-process; the inbound WS lease already guarantees a
// single replica serves an installation.

// Timing knobs are variables so tests can shrink them.
var (
	progressFirstCardDelay = 3 * time.Second
	progressPatchInterval  = 2 * time.Second
)

const (
	progressMaxSteps   = 8
	progressTextTail   = 600
	progressStepWidth  = 90
	progressStaleAfter = 6 * time.Hour
)

type progressStatus string

const (
	progressRunning progressStatus = "running"
	progressDone    progressStatus = "done"
	progressFailed  progressStatus = "failed"
	progressStopped progressStatus = "stopped"
)

type progressStep struct {
	tool    string
	summary string
}

type progressState struct {
	mu sync.Mutex

	skip bool // not a Feishu chat run; ignore further messages

	creds     InstallationCredentials
	binding   ChatSessionBinding
	agentName string

	started   time.Time
	touched   time.Time
	messageID string
	steps     []progressStep
	stepCount int
	text      string
	errText   string
	status    progressStatus

	dirty     bool
	scheduled bool
	sending   bool
	lastFlush time.Time
}

type progressTracker struct {
	mu    sync.Mutex
	tasks map[string]*progressState
	sweep time.Time
}

func newProgressTracker() *progressTracker {
	return &progressTracker{tasks: map[string]*progressState{}}
}

func (p *Patcher) registerProgress(bus *events.Bus) {
	bus.Subscribe(protocol.EventTaskMessage, p.handleProgressMessage)
	bus.Subscribe(protocol.EventTaskCompleted, p.handleProgressEnd)
	// EventChatDone / EventTaskFailed / EventTaskCancelled are already
	// delivered to handleEvent, which forwards them to finishProgress.
}

// handleProgressMessage folds one transcript frame into the task's card.
func (p *Patcher) handleProgressMessage(e events.Event) {
	payload, ok := e.Payload.(protocol.TaskMessagePayload)
	if !ok {
		return
	}
	taskKey := payload.TaskID
	if taskKey == "" {
		taskKey = e.TaskID
	}
	if taskKey == "" {
		return
	}
	st := p.progressState(taskKey)
	if st == nil {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.skip || st.status != progressRunning {
		return
	}
	now := p.cfg.Now()
	st.touched = now
	switch payload.Type {
	case "tool_use":
		st.stepCount++
		st.steps = append(st.steps, progressStep{tool: payload.Tool, summary: summarizeToolInput(payload.Input)})
		if len(st.steps) > progressMaxSteps {
			st.steps = st.steps[len(st.steps)-progressMaxSteps:]
		}
	case "text":
		st.text = tailRunes(st.text+payload.Content, progressTextTail)
	case "error":
		st.errText = tailRunes(payload.Content, 300)
	default:
		return // tool_result and others do not change the card
	}
	st.dirty = true
	p.scheduleProgressFlushLocked(taskKey, st, now)
}

// progressState returns the task's state, resolving whether it belongs on
// Feishu the first time the task is seen. Returns nil on lookup failure.
func (p *Patcher) progressState(taskKey string) *progressState {
	t := p.progress
	t.mu.Lock()
	if st, ok := t.tasks[taskKey]; ok {
		t.mu.Unlock()
		return st
	}
	now := p.cfg.Now()
	if now.Sub(t.sweep) > time.Hour {
		t.sweep = now
		for k, s := range t.tasks {
			// TryLock: the drop path takes st.mu then t.mu, so blocking on
			// st.mu here (under t.mu) could deadlock. A busy entry is not stale.
			if !s.mu.TryLock() {
				continue
			}
			stale := now.Sub(s.touched) > progressStaleAfter
			s.mu.Unlock()
			if stale {
				delete(t.tasks, k)
			}
		}
	}
	st := &progressState{started: now, touched: now, status: progressRunning, skip: true}
	t.tasks[taskKey] = st
	st.mu.Lock() // hold while resolving so concurrent frames wait for the verdict
	t.mu.Unlock()
	defer st.mu.Unlock()

	var taskID pgtype.UUID
	if err := taskID.Scan(taskKey); err != nil {
		return st
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	creds, binding, agentName, ok, err := p.resolveFeishuRun(ctx, taskID)
	if err != nil {
		p.cfg.Logger.Warn("lark progress: resolve run failed", "task_id", taskKey, "error", err)
		return st
	}
	if ok {
		st.skip = false
		st.creds, st.binding, st.agentName = creds, binding, agentName
	}
	return st
}

// resolveFeishuRun applies the Patcher's delivery rules to a task: only
// channel-ingested chat runs of an active Feishu installation get a card.
func (p *Patcher) resolveFeishuRun(ctx context.Context, taskID pgtype.UUID) (InstallationCredentials, ChatSessionBinding, string, bool, error) {
	delivery, err := p.queries.GetChannelTaskDelivery(ctx, taskID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return InstallationCredentials{}, ChatSessionBinding{}, "", false, nil
		}
		return InstallationCredentials{}, ChatSessionBinding{}, "", false, fmt.Errorf("lookup task delivery: %w", err)
	}
	if delivery.ChannelType != channelTypeFeishu {
		return InstallationCredentials{}, ChatSessionBinding{}, "", false, nil
	}
	task, err := p.queries.GetAgentTask(ctx, taskID)
	if err != nil {
		return InstallationCredentials{}, ChatSessionBinding{}, "", false, fmt.Errorf("load agent task: %w", err)
	}
	if !task.ChatSessionID.Valid {
		return InstallationCredentials{}, ChatSessionBinding{}, "", false, nil
	}
	deliver, err := engine.TaskInputIsChannelIngested(ctx, p.queries, task)
	if err != nil || !deliver {
		return InstallationCredentials{}, ChatSessionBinding{}, "", false, err
	}
	inst, err := p.queries.GetLarkInstallation(ctx, delivery.InstallationID)
	if err != nil {
		return InstallationCredentials{}, ChatSessionBinding{}, "", false, fmt.Errorf("load installation: %w", err)
	}
	if InstallationStatus(inst.Status) != InstallationActive {
		return InstallationCredentials{}, ChatSessionBinding{}, "", false, nil
	}
	creds, err := p.installationCredentials(inst)
	if err != nil {
		return InstallationCredentials{}, ChatSessionBinding{}, "", false, err
	}
	agentName := ""
	if agent, aerr := p.queries.GetAgent(ctx, inst.AgentID); aerr == nil {
		agentName = agent.Name
	}
	binding := ChatSessionBinding{
		ID: delivery.BindingID, InstallationID: delivery.InstallationID,
		ChannelChatID: delivery.ChannelChatID, ChatType: delivery.ChatType, Config: delivery.Config,
		LastMessageID: delivery.ChannelMessageID, LastThreadID: delivery.ChannelThreadID,
	}
	return creds, binding, agentName, true, nil
}

// finishProgress finalises the card when the run ends. Runs that never got a
// card (quick answers) just drop their state.
func (p *Patcher) finishProgress(taskKey string, status progressStatus, errText string) {
	if taskKey == "" {
		return
	}
	t := p.progress
	t.mu.Lock()
	st, ok := t.tasks[taskKey]
	t.mu.Unlock()
	if !ok {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.skip {
		p.dropProgressLocked(taskKey, st)
		return
	}
	if st.status != progressRunning {
		// Already finishing (chat:done then task:completed); the pending
		// final flush owns the state.
		return
	}
	st.status = status
	if errText != "" {
		st.errText = tailRunes(errText, 300)
	}
	st.touched = p.cfg.Now()
	if st.messageID == "" && !st.sending {
		// No card on screen: nothing to finalise.
		p.dropProgressLocked(taskKey, st)
		return
	}
	st.dirty = true
	p.scheduleProgressFlushLocked(taskKey, st, time.Time{})
}

func (p *Patcher) handleProgressEnd(e events.Event) {
	taskID, _, ok := taskAndSessionFromEvent(e)
	if !ok {
		return
	}
	p.finishProgress(uuidString(taskID), progressDone, "")
}

func (p *Patcher) dropProgressLocked(taskKey string, st *progressState) {
	st.skip = true
	t := p.progress
	t.mu.Lock()
	if cur, ok := t.tasks[taskKey]; ok && cur == st {
		delete(t.tasks, taskKey)
	}
	t.mu.Unlock()
}

// scheduleProgressFlushLocked arms one flush. A zero `now` means "as soon as
// possible" (terminal state). Caller holds st.mu.
func (p *Patcher) scheduleProgressFlushLocked(taskKey string, st *progressState, now time.Time) {
	if st.scheduled || st.sending {
		return // the in-flight send re-arms when it sees dirty
	}
	var delay time.Duration
	if !now.IsZero() {
		if st.messageID == "" {
			delay = progressFirstCardDelay - now.Sub(st.started)
		} else {
			delay = progressPatchInterval - now.Sub(st.lastFlush)
		}
		if delay < 0 {
			delay = 0
		}
	}
	st.scheduled = true
	time.AfterFunc(delay, func() { p.flushProgress(taskKey, st) })
}

func (p *Patcher) flushProgress(taskKey string, st *progressState) {
	st.mu.Lock()
	st.scheduled = false
	if st.skip || !st.dirty || st.sending {
		st.mu.Unlock()
		return
	}
	cardJSON, err := renderProgressCard(st, p.cfg.Now())
	if err != nil {
		st.mu.Unlock()
		p.cfg.Logger.Warn("lark progress: render failed", "task_id", taskKey, "error", err)
		return
	}
	st.dirty = false
	st.sending = true
	messageID, creds, binding := st.messageID, st.creds, st.binding
	final := st.status != progressRunning
	st.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	newID, sendErr := p.sendOrPatchProgress(ctx, creds, binding, messageID, cardJSON)
	cancel()

	st.mu.Lock()
	defer st.mu.Unlock()
	st.sending = false
	st.lastFlush = p.cfg.Now()
	if sendErr != nil {
		p.cfg.Logger.Warn("lark progress: card update failed", "task_id", taskKey, "final", final, "error", sendErr)
	}
	if newID != "" {
		st.messageID = newID
	}
	if st.dirty {
		// More happened while sending, or the run ended mid-send.
		next := st.lastFlush
		if st.status != progressRunning {
			next = time.Time{}
		}
		p.scheduleProgressFlushLocked(taskKey, st, next)
		return
	}
	if final {
		p.dropProgressLocked(taskKey, st)
	}
}

func (p *Patcher) sendOrPatchProgress(ctx context.Context, creds InstallationCredentials, binding ChatSessionBinding, messageID, cardJSON string) (string, error) {
	if messageID != "" {
		return "", p.client.PatchInteractiveCard(ctx, PatchCardParams{
			InstallationID:    creds,
			LarkCardMessageID: messageID,
			CardJSON:          cardJSON,
		})
	}
	var id string
	err := sendWithThreadFallback(p.cfg.Logger, "send progress card", threadReplyTarget(binding), func(t ReplyTarget) error {
		var err error
		id, err = p.client.SendInteractiveCard(ctx, SendCardParams{
			InstallationID: creds,
			ChatID:         outboundChatID(binding),
			CardJSON:       cardJSON,
			ReplyTarget:    t,
		})
		return err
	})
	return id, err
}

// renderProgressCard builds the schema-2.0 card for the current state.
// Caller holds st.mu.
func renderProgressCard(st *progressState, now time.Time) (string, error) {
	name := st.agentName
	if name == "" {
		name = "Multica"
	}
	elapsed := formatElapsed(now.Sub(st.started))
	steps := fmt.Sprintf("%d step", st.stepCount)
	if st.stepCount != 1 {
		steps += "s"
	}

	var template, title, subtitle string
	switch st.status {
	case progressDone:
		template, title, subtitle = "green", name+" · Done", "Finished in "+elapsed+" · "+steps
	case progressFailed:
		template, title, subtitle = "red", name+" · Failed", "After "+elapsed+" · "+steps
	case progressStopped:
		template, title, subtitle = "grey", name+" · Stopped", "After "+elapsed+" · "+steps
	default:
		template, title, subtitle = "blue", name+" · Working", elapsed+" · "+steps+" · updated "+now.Format("15:04:05")
	}

	var elements []any
	if len(st.steps) > 0 {
		var b strings.Builder
		if hidden := st.stepCount - len(st.steps); hidden > 0 {
			fmt.Fprintf(&b, "<font color='grey'>… %d earlier</font>\n", hidden)
		}
		for i, s := range st.steps {
			marker := "✓"
			if st.status == progressRunning && i == len(st.steps)-1 {
				marker = "▶"
			}
			line := marker + " **" + escapeMarkdown(s.tool) + "**"
			if s.summary != "" {
				line += " " + inlineCode(s.summary)
			}
			b.WriteString(line + "\n")
		}
		elements = append(elements, map[string]any{"tag": "markdown", "content": strings.TrimRight(b.String(), "\n")})
	} else if st.status == progressRunning {
		elements = append(elements, map[string]any{"tag": "markdown", "content": "Thinking…"})
	}
	if st.status == progressRunning && strings.TrimSpace(st.text) != "" {
		elements = append(elements,
			map[string]any{"tag": "hr"},
			map[string]any{"tag": "markdown", "content": "<font color='grey'>Latest output</font>\n" + quoteBlock(st.text)},
		)
	}
	if st.errText != "" && st.status != progressDone {
		elements = append(elements, map[string]any{"tag": "markdown", "content": "<font color='red'>" + escapeMarkdown(st.errText) + "</font>"})
	}
	if st.status == progressRunning {
		elements = append(elements,
			map[string]any{"tag": "hr"},
			map[string]any{"tag": "markdown", "text_size": "notation",
				"content": "<font color='grey'>Reply `/steer <note>` to guide it · `/redirect <instruction>` to change course · `/stop` to interrupt</font>"},
		)
	}

	card := map[string]any{
		"schema": "2.0",
		"config": map[string]any{
			"update_multi": true,
			"summary":      map[string]any{"content": title},
		},
		"header": map[string]any{
			"template": template,
			"title":    map[string]any{"tag": "plain_text", "content": title},
			"subtitle": map[string]any{"tag": "plain_text", "content": subtitle},
		},
		"body": map[string]any{"elements": elements},
	}
	raw, err := json.Marshal(card)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// summarizeToolInput picks the most telling field of a tool call.
func summarizeToolInput(in map[string]any) string {
	if len(in) == 0 {
		return ""
	}
	for _, k := range []string{"command", "description", "file_path", "path", "pattern", "query", "url", "prompt", "skill", "subject"} {
		if v, ok := in[k].(string); ok && strings.TrimSpace(v) != "" {
			return clipLine(v, progressStepWidth)
		}
	}
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if v, ok := in[k].(string); ok && strings.TrimSpace(v) != "" {
			return clipLine(v, progressStepWidth)
		}
	}
	return ""
}

func clipLine(s string, width int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= width {
		return s
	}
	r := []rune(s)
	return string(r[:width-1]) + "…"
}

func tailRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return "…" + string(r[len(r)-n+1:])
}

func inlineCode(s string) string {
	return "`" + strings.ReplaceAll(s, "`", "'") + "`"
}

func escapeMarkdown(s string) string {
	r := strings.NewReplacer("*", "\\*", "_", "\\_", "`", "'", "<", "&lt;", ">", "&gt;", "[", "\\[", "]", "\\]")
	return r.Replace(s)
}

func quoteBlock(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > 8 {
		lines = append([]string{"…"}, lines[len(lines)-8:]...)
	}
	for i, l := range lines {
		lines[i] = "> " + escapeMarkdown(l)
	}
	return strings.Join(lines, "\n")
}

func formatElapsed(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	d = d.Round(time.Second)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm %02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh %02dm", int(d.Hours()), int(d.Minutes())%60)
}
