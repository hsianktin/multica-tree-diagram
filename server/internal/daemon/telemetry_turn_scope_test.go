package daemon

import (
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// TestRunTelemetryTurnScopeCoversMultipleInvocations is the review's Codex case:
// one turn contains two model invocations separated by a tool call, and the
// provider reports a single figure for the whole turn.
//
// The turn's total must be preserved exactly, but it must not be presented as
// one request's measured usage: every row it touches is labelled provider_turn,
// and no row claims provider.
func TestRunTelemetryTurnScopeCoversMultipleInvocations(t *testing.T) {
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	run := newRunTelemetry(base)
	// Invocation 1: 0s -> 1s.
	run.observe(agent.Message{Type: agent.MessageText, Content: "thinking about it"}, at(base, 0))
	run.observe(agent.Message{Type: agent.MessageToolUse, Tool: "Bash", CallID: "c1"}, at(base, time.Second))
	run.observe(agent.Message{Type: agent.MessageToolResult, CallID: "c1"}, at(base, 3*time.Second))
	// Invocation 2: 3s -> 5s.
	run.observe(agent.Message{Type: agent.MessageText, Content: "done", Usage: &agent.TokenUsage{}}, at(base, 3*time.Second))
	// The provider's whole-turn figure, already diffed by the backend.
	turn := agent.TokenUsage{InputTokens: 3000, OutputTokens: 400, CacheReadTokens: 12000}
	run.observe(agent.Message{
		Type: agent.MessageStatus, Status: "usage", Usage: &turn, UsageScope: agent.UsageScopeTurnDelta,
	}, at(base, 5*time.Second))
	spans := run.finish(at(base, 6*time.Second))

	summary := summarizeSpans(spans)
	if summary.Input != 3000 || summary.Output != 400 || summary.CachedIn != 12000 {
		t.Fatalf("tokens = %d/%d/%d, want the provider's turn totals 3000/400/12000",
			summary.Input, summary.Output, summary.CachedIn)
	}
	if summary.TokenSource != tokenSourceProviderTurn {
		t.Errorf("run token source = %q, want provider_turn", summary.TokenSource)
	}
	var generating int
	for _, span := range spans {
		if span.StateKind != spanGenerating && span.StateKind != spanThinking {
			continue
		}
		if span.InputTokens+span.OutputTokens+span.CachedInputTokens == 0 {
			continue
		}
		generating++
		if span.TokenSource != tokenSourceProviderTurn {
			t.Errorf("model span at %s labelled %q, want provider_turn",
				span.StartedAt.Sub(base), span.TokenSource)
		}
	}
	if generating < 2 {
		t.Fatalf("turn total landed on %d model intervals, want it split across both invocations", generating)
	}
	// The split must not lose or invent a token even though it is a distribution.
	for _, span := range spans {
		if span.StateKind == spanGenerating && span.InferenceTokens != span.InputTokens+span.CachedInputTokens {
			t.Errorf("inference tokens = %d, want input+cached %d", span.InferenceTokens, span.InputTokens+span.CachedInputTokens)
		}
	}
}

// TestRunTelemetryRequestAndTurnScopeStayDistinguishable: a provider that
// reports per-request figures on one span and a turn figure around it must not
// overwrite the request measurement with the turn distribution.
func TestRunTelemetryRequestAndTurnScopeStayDistinguishable(t *testing.T) {
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	run := newRunTelemetry(base)
	request := agent.TokenUsage{InputTokens: 500, OutputTokens: 60, CacheReadTokens: 1000}
	run.observe(agent.Message{
		Type: agent.MessageText, Content: "one", Usage: &request, UsageScope: agent.UsageScopeRequest,
	}, at(base, 0))
	turn := agent.TokenUsage{InputTokens: 120, OutputTokens: 20}
	run.observe(agent.Message{
		Type: agent.MessageStatus, Status: "usage", Usage: &turn, UsageScope: agent.UsageScopeTurnDelta,
	}, at(base, 2*time.Second))
	spans := run.finish(at(base, 3*time.Second))

	// The request's own figure is the stronger evidence and must survive
	// intact: the turn window covers the same interval, and adding the turn's
	// share on top would count those tokens twice.
	var measured *telemetrySpan
	for i := range spans {
		if spans[i].TokenSource == tokenSourceProvider {
			measured = &spans[i]
		}
	}
	if measured == nil {
		t.Fatalf("no request-measured span survived the turn split: %+v", spans)
	}
	if measured.InputTokens != 500 || measured.OutputTokens != 60 {
		t.Errorf("request-measured tokens = %d/%d, want 500/60", measured.InputTokens, measured.OutputTokens)
	}
	summary := summarizeSpans(spans)
	if summary.TokenSource != tokenSourceProvider {
		t.Errorf("run token source = %q, want provider (every kept figure was per request)", summary.TokenSource)
	}
	if summary.Input != 500 || summary.Output != 60 {
		t.Errorf("totals = %d/%d, want the request measurement 500/60, not the redundant turn figure added",
			summary.Input, summary.Output)
	}
}

// TestRunTelemetryRunTotalIsLabelledEstimate: a backend reporting only a run
// total still records every token, but nothing claims it was measured per
// request.
func TestRunTelemetryRunTotalIsLabelledEstimate(t *testing.T) {
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	run := newRunTelemetry(base)
	run.observe(agent.Message{Type: agent.MessageText, Content: "a"}, at(base, 0))
	run.observe(agent.Message{Type: agent.MessageToolUse, Tool: "Bash", CallID: "c"}, at(base, time.Second))
	run.observe(agent.Message{Type: agent.MessageToolResult, CallID: "c"}, at(base, 2*time.Second))
	run.observe(agent.Message{Type: agent.MessageText, Content: "b"}, at(base, 2*time.Second))
	run.addRunUsage(agent.TokenUsage{InputTokens: 900, OutputTokens: 90, CacheReadTokens: 100}, at(base, 4*time.Second))
	spans := run.finish(at(base, 4*time.Second))

	summary := summarizeSpans(spans)
	if summary.Input != 900 || summary.Output != 90 {
		t.Fatalf("tokens = %d/%d, want 900/90", summary.Input, summary.Output)
	}
	if summary.TokenSource != tokenSourceApportioned {
		t.Errorf("run token source = %q, want apportioned", summary.TokenSource)
	}
	for _, span := range spans {
		if span.TokenSource == tokenSourceProvider {
			t.Errorf("apportioned run claimed a per-request measurement: %+v", span)
		}
	}
}
