package lark

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/events"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func shrinkProgressTiming(t *testing.T) {
	t.Helper()
	first, patch := progressFirstCardDelay, progressPatchInterval
	progressFirstCardDelay, progressPatchInterval = 30*time.Millisecond, 30*time.Millisecond
	t.Cleanup(func() { progressFirstCardDelay, progressPatchInterval = first, patch })
}

func feishuChatTask(t *testing.T, q *fakePatcherQueries, id string) string {
	t.Helper()
	taskID := uuidFromString(t, id)
	q.task = db.AgentTaskQueue{ID: taskID, ChatSessionID: q.binding.ChatSessionID}
	return uuidString(taskID)
}

func taskMsg(taskID, typ, tool, content string, input map[string]any) events.Event {
	return events.Event{
		Type:   protocol.EventTaskMessage,
		TaskID: taskID,
		Payload: protocol.TaskMessagePayload{
			TaskID: taskID, Type: typ, Tool: tool, Content: content, Input: input,
		},
	}
}

func chatDone(taskID, session, content string) events.Event {
	return events.Event{
		Type: protocol.EventChatDone, TaskID: taskID, ChatSessionID: session,
		Payload: protocol.ChatDonePayload{TaskID: taskID, ChatSessionID: session, Content: content},
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func (f *fakeAPIClient) counts() (sent, patched int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent), len(f.patched)
}

// A run that answers before the first-card delay never gets a progress card:
// the reply alone is the right UX for quick answers.
func TestProgressQuickRunGetsNoCard(t *testing.T) {
	progressFirstCardDelay = time.Hour
	t.Cleanup(func() { progressFirstCardDelay = 3 * time.Second })
	p, q, api := newTestPatcher(t)
	taskID := feishuChatTask(t, q, "ee777777-ee77-ee77-ee77-eeeeeeeeeeee")

	p.handleProgressMessage(taskMsg(taskID, "text", "", "Hi", nil))
	p.handleEvent(chatDone(taskID, uuidString(q.binding.ChatSessionID), "Hi there"))

	if sent, patched := api.counts(); sent != 0 || patched != 0 {
		t.Fatalf("quick run must not create a progress card; sent=%d patched=%d", sent, patched)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 1 {
		t.Fatalf("the reply itself must still be sent; textSent=%d", len(api.textSent))
	}
	p.progress.mu.Lock()
	defer p.progress.mu.Unlock()
	if len(p.progress.tasks) != 0 {
		t.Fatalf("finished run must release its state; have %d", len(p.progress.tasks))
	}
}

// A longer run gets one card, patched as steps arrive and finalised as Done.
func TestProgressCardLifecycle(t *testing.T) {
	shrinkProgressTiming(t)
	p, q, api := newTestPatcher(t)
	taskID := feishuChatTask(t, q, "ee888888-ee88-ee88-ee88-eeeeeeeeeeee")

	p.handleProgressMessage(taskMsg(taskID, "tool_use", "Bash", "", map[string]any{"command": "go test ./..."}))
	waitFor(t, "first card", func() bool { s, _ := api.counts(); return s == 1 })

	api.mu.Lock()
	first := api.sent[0]
	api.mu.Unlock()
	if !strings.Contains(first.CardJSON, "Working") || !strings.Contains(first.CardJSON, "go test ./...") {
		t.Fatalf("running card should show status and step; got %s", first.CardJSON)
	}
	if !strings.Contains(first.CardJSON, "/stop") {
		t.Fatalf("running card should advertise the controls; got %s", first.CardJSON)
	}
	var card map[string]any
	if err := json.Unmarshal([]byte(first.CardJSON), &card); err != nil {
		t.Fatalf("card JSON must be valid: %v", err)
	}
	if cfg, _ := card["config"].(map[string]any); cfg["update_multi"] != true {
		t.Fatalf("card must be patchable (update_multi); got %v", card["config"])
	}

	p.handleProgressMessage(taskMsg(taskID, "tool_use", "Read", "", map[string]any{"file_path": "server/main.go"}))
	waitFor(t, "progress patch", func() bool { _, n := api.counts(); return n >= 1 })

	p.handleEvent(chatDone(taskID, uuidString(q.binding.ChatSessionID), "All tests pass."))
	waitFor(t, "final patch", func() bool {
		api.mu.Lock()
		defer api.mu.Unlock()
		n := len(api.patched)
		return n >= 2 && strings.Contains(api.patched[n-1].CardJSON, "Done")
	})
	api.mu.Lock()
	last := api.patched[len(api.patched)-1]
	api.mu.Unlock()
	if last.LarkCardMessageID != "lark_card_msg_1" {
		t.Fatalf("patches must target the card that was sent; got %q", last.LarkCardMessageID)
	}
	if strings.Contains(last.CardJSON, "/stop") {
		t.Fatalf("finished card must not advertise controls; got %s", last.CardJSON)
	}
	waitFor(t, "state released", func() bool {
		p.progress.mu.Lock()
		defer p.progress.mu.Unlock()
		return len(p.progress.tasks) == 0
	})
}

// A cancelled run (e.g. after /stop) ends its card as Stopped.
func TestProgressCardStopped(t *testing.T) {
	shrinkProgressTiming(t)
	p, q, api := newTestPatcher(t)
	taskID := feishuChatTask(t, q, "ee999999-ee99-ee99-ee99-eeeeeeeeeeee")

	p.handleProgressMessage(taskMsg(taskID, "tool_use", "Bash", "", map[string]any{"command": "sleep 100"}))
	waitFor(t, "first card", func() bool { s, _ := api.counts(); return s == 1 })

	p.handleEvent(events.Event{
		Type: protocol.EventTaskCancelled, TaskID: taskID, ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload: map[string]any{"task_id": taskID},
	})
	waitFor(t, "stopped patch", func() bool {
		api.mu.Lock()
		defer api.mu.Unlock()
		n := len(api.patched)
		return n >= 1 && strings.Contains(api.patched[n-1].CardJSON, "Stopped")
	})
}

// Tasks that did not come from Feishu are ignored after one lookup.
func TestProgressIgnoresNonFeishuTasks(t *testing.T) {
	shrinkProgressTiming(t)
	p, q, api := newTestPatcher(t)
	q.bindingErr = pgx.ErrNoRows
	taskID := feishuChatTask(t, q, "eeaaaaaa-eeaa-eeaa-eeaa-eeeeeeeeeeee")

	p.handleProgressMessage(taskMsg(taskID, "tool_use", "Bash", "", map[string]any{"command": "ls"}))
	time.Sleep(100 * time.Millisecond)
	if sent, patched := api.counts(); sent != 0 || patched != 0 {
		t.Fatalf("non-Feishu task must not produce cards; sent=%d patched=%d", sent, patched)
	}
	p.handleProgressEnd(events.Event{Type: protocol.EventTaskCompleted, TaskID: taskID, Payload: map[string]any{"task_id": taskID}})
	p.progress.mu.Lock()
	defer p.progress.mu.Unlock()
	if len(p.progress.tasks) != 0 {
		t.Fatalf("completed task state must be released; have %d", len(p.progress.tasks))
	}
}

func TestRenderProgressCardTruncatesSteps(t *testing.T) {
	st := &progressState{started: time.Now().Add(-75 * time.Second), status: progressRunning, agentName: "claude"}
	for i := 0; i < 12; i++ {
		st.stepCount++
		st.steps = append(st.steps, progressStep{tool: "Bash", summary: "echo `x` *y*"})
	}
	st.steps = st.steps[len(st.steps)-progressMaxSteps:]
	out, err := renderProgressCard(st, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "4 earlier") {
		t.Fatalf("hidden step count missing: %s", out)
	}
	if !strings.Contains(out, "1m 15s") {
		t.Fatalf("elapsed time missing: %s", out)
	}
	if strings.Contains(out, "`x`") {
		t.Fatalf("backticks inside a step must be neutralised: %s", out)
	}
}

func TestSummarizeToolInput(t *testing.T) {
	if got := summarizeToolInput(map[string]any{"command": "ls   -la\n/tmp"}); got != "ls -la /tmp" {
		t.Fatalf("command summary: %q", got)
	}
	long := strings.Repeat("a", 200)
	if got := summarizeToolInput(map[string]any{"zzz": long}); len([]rune(got)) != progressStepWidth {
		t.Fatalf("fallback summary should clip to width; got %d runes", len([]rune(got)))
	}
	if got := summarizeToolInput(nil); got != "" {
		t.Fatalf("empty input: %q", got)
	}
}
