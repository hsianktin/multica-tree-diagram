package agent

import (
	"fmt"
	"log/slog"
	"testing"
)

// TestClaudeAssistantCarriesPerRequestUsage: one assistant message is one model
// request, so its usage rides the message that carries the request's output —
// exactly once, even when the request produced several blocks.
func TestClaudeAssistantCarriesPerRequestUsage(t *testing.T) {
	t.Parallel()
	b := &claudeBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 10)

	msg := claudeSDKMessage{
		Type: "assistant",
		Message: mustMarshal(t, claudeMessageContent{
			Role:  "assistant",
			Model: "claude-x",
			Usage: &claudeUsage{
				InputTokens: 120, OutputTokens: 30,
				CacheReadInputTokens: 4800, CacheCreationInputTokens: 10,
			},
			Content: []claudeContentBlock{
				{Type: "thinking", Text: "consider"},
				{Type: "text", Text: "first"},
				{Type: "text", Text: "second"},
			},
		}),
	}
	b.handleAssistant(msg, ch, make(map[string]TokenUsage))

	var withUsage, total int
	for len(ch) > 0 {
		m := <-ch
		if m.Usage != nil {
			withUsage++
			if m.Type != MessageThinking {
				t.Errorf("usage attached to %q, want the thinking block that opened the request", m.Type)
			}
			if m.Usage.InputTokens != 120 || m.Usage.OutputTokens != 30 ||
				m.Usage.CacheReadTokens != 4800 || m.Usage.CacheWriteTokens != 10 {
				t.Errorf("usage = %+v, want the provider's 120/30/4800/10", m.Usage)
			}
		}
		total++
	}
	if total != 3 {
		t.Fatalf("emitted %d messages, want 3", total)
	}
	if withUsage != 1 {
		t.Errorf("usage attached to %d messages, want exactly 1 (a request is not repeated per block)", withUsage)
	}
}

// TestClaudeAssistantAttachesUsageToToolOnlyMessage: a request that answers only
// with a tool call still spent its tokens, so the call carries the figure.
func TestClaudeAssistantAttachesUsageToToolOnlyMessage(t *testing.T) {
	t.Parallel()
	b := &claudeBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 10)

	msg := claudeSDKMessage{
		Type: "assistant",
		Message: mustMarshal(t, claudeMessageContent{
			Role:  "assistant",
			Model: "claude-x",
			Usage: &claudeUsage{InputTokens: 50, OutputTokens: 8, CacheReadInputTokens: 950},
			Content: []claudeContentBlock{
				{Type: "tool_use", ID: "t1", Name: "Bash"},
			},
		}),
	}
	b.handleAssistant(msg, ch, make(map[string]TokenUsage))

	select {
	case m := <-ch:
		if m.Type != MessageToolUse || m.Usage == nil {
			t.Fatalf("message = %+v, want a tool_use carrying usage", m)
		}
		if m.Usage.InputTokens != 50 || m.Usage.CacheReadTokens != 950 {
			t.Errorf("usage = %+v", m.Usage)
		}
	default:
		t.Fatal("no message emitted")
	}
}

// TestClaudeTranscriptParserEmitsRequestUsageOnce: the session log writes one
// entry per content block, each repeating the whole message's usage, so the
// per-request figure must be attached once rather than per entry.
func TestClaudeTranscriptParserEmitsRequestUsageOnce(t *testing.T) {
	t.Parallel()
	p := &claudeTranscriptParser{model: "claude-x", usageByMsg: map[string]claudeTranscriptUsage{}, usageEmitted: map[string]struct{}{}}

	line := func(blockType, text string) []byte {
		return mustMarshal(t, map[string]any{
			"type": "assistant",
			"message": map[string]any{
				"id":    "msg-1",
				"role":  "assistant",
				"model": "claude-x",
				"usage": map[string]any{
					"input_tokens": 200, "output_tokens": 40,
					"cache_read_input_tokens": 1800,
				},
				"content": []map[string]any{{"type": blockType, "text": text}},
			},
		})
	}

	var withUsage int
	for _, raw := range [][]byte{line("text", "a"), line("text", "b")} {
		for _, m := range p.Feed(raw).Messages {
			if m.Usage != nil {
				withUsage++
				if m.Usage.InputTokens != 200 || m.Usage.CacheReadTokens != 1800 {
					t.Errorf("usage = %+v", m.Usage)
				}
			}
		}
	}
	if withUsage != 1 {
		t.Fatalf("usage emitted %d times, want 1", withUsage)
	}
	if got := p.Usage()["claude-x"]; got.InputTokens != 200 || got.OutputTokens != 40 {
		t.Errorf("run total = %+v, want 200/40", got)
	}
}

// codexUsageProbe builds a client whose messages land on a buffered channel, so
// a test can observe them without sharing a slice with the client's closure.
func codexUsageProbe() (*codexClient, chan Message) {
	out := make(chan Message, 64)
	c := &codexClient{
		cfg:                  Config{Logger: slog.Default()},
		pending:              map[int]*pendingRPC{},
		processDone:          make(chan struct{}),
		notificationProtocol: "raw",
		onMessage:            func(m Message) { out <- m },
		onTurnDone:           func(bool) {},
	}
	return c, out
}

func drainUsage(c chan Message) []Message {
	var out []Message
	for {
		select {
		case m := <-c:
			out = append(out, m)
		default:
			return out
		}
	}
}

// TestCodexTurnUsageIsEmittedPerTurn: Codex reports a cumulative figure per turn,
// so each turn's report must be emitted as that turn's own usage — the daemon
// credits it rather than diffing it again, and a later turn does not inherit the
// earlier one's tokens.
func TestCodexTurnUsageIsEmittedPerTurn(t *testing.T) {
	c, out := codexUsageProbe()
	emit := func(turnID string, input, output, cached int64) {
		c.handleLine(fmt.Sprintf(
			`{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"thr-1","turn":{"id":%q,"status":"completed","usage":{"input_tokens":%d,"output_tokens":%d,"cached_input_tokens":%d}}}}`,
			turnID, input, output, cached))
	}
	// Codex reports input_tokens as the whole prompt and cached_input_tokens as a
	// detail of it, so cached can never exceed input.
	emit("turn-1", 500, 100, 200)
	c.turnCompleted = false // a redirect starts a second turn
	emit("turn-2", 900, 60, 800)

	var usage []Message
	for _, m := range drainUsage(out) {
		if m.Usage != nil {
			usage = append(usage, m)
		}
	}
	if len(usage) != 2 {
		t.Fatalf("emitted %d usage messages, want one per turn: %+v", len(usage), usage)
	}
	// Codex reports uncached input separately, so 500 prompt tokens with 200
	// cached is 300 fresh input plus the cache read.
	if usage[0].Usage.InputTokens != 300 || usage[0].Usage.OutputTokens != 100 || usage[0].Usage.CacheReadTokens != 200 {
		t.Errorf("turn 1 = %+v, want 300/100/200", usage[0].Usage)
	}
	if usage[1].Usage.InputTokens != 100 || usage[1].Usage.OutputTokens != 60 || usage[1].Usage.CacheReadTokens != 800 {
		t.Errorf("turn 2 = %+v, want its own 100/60/800", usage[1].Usage)
	}
	for _, m := range usage {
		// The figure covers a whole turn, not one request: an empty scope used to
		// mean exactly that, so the tracker credited a turn's tokens to a single
		// model interval. The explicit turn scope is what stops that.
		if m.UsageScope != UsageScopeTurnDelta {
			t.Errorf("usage scope = %q, want %q (a turn's own figure, already diffed)", m.UsageScope, UsageScopeTurnDelta)
		}
		if m.Type != MessageStatus || m.Status != "usage" {
			t.Errorf("usage message = %+v, want a status/usage marker", m)
		}
	}
}

// TestCodexTurnWithoutUsageEmitsNothing: absence of a usage report is not a zero
// report, so no message is invented for it.
func TestCodexTurnWithoutUsageEmitsNothing(t *testing.T) {
	c, out := codexUsageProbe()
	c.handleLine(`{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"thr-1","turn":{"id":"turn-1","status":"completed"}}}`)
	for _, m := range drainUsage(out) {
		if m.Usage != nil {
			t.Fatalf("invented usage for a turn that reported none: %+v", m)
		}
	}
}
