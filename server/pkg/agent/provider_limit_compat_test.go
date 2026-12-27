package agent

import (
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

func TestCodexUsageLimitCompatibility(t *testing.T) {
	c, _, _ := newTestCodexClient(t)
	c.notificationProtocol = "raw"
	c.onTurnDone = func(bool) {}
	c.handleLine(`{"jsonrpc":"2.0","method":"turn/completed","params":{"turn":{"id":"limited","status":"failed","error":{"message":"You've hit your usage limit. Try again in 5 hours."}}}}`)
	if got := taskfailure.Classify(c.getTurnError()); got != taskfailure.ReasonAgentProviderQuotaLimit {
		t.Fatalf("reason=%s error=%s", got, c.getTurnError())
	}
	parser := (&codexTerminalAdapter{}).NewTranscriptParser("codex")
	update := parser.Feed([]byte(`{"type":"event_msg","payload":{"type":"error","message":"You've hit your usage limit. Try again in 5 hours."}}`))
	if update.Failure == "" {
		t.Fatal("terminal quota failure lost without Stop hook")
	}
	transient := parser.Feed([]byte(`{"type":"event_msg","payload":{"type":"error","message":"Reconnecting... stream disconnected"}}`))
	if transient.Failure != "" {
		t.Fatal("transient reconnect became terminal")
	}
}

func TestClaudeUsageLimitCompatibility(t *testing.T) {
	adapter := &claudeTerminalAdapter{}
	signal, ok := adapter.ParseSignal([]byte(`{"session_id":"limited","hook_event_name":"StopFailure","error":"rate_limit","last_assistant_message":"You've hit your limit · resets 11pm (America/Los_Angeles)"}`))
	if !ok || signal.Kind != TerminalSignalTurnFailed || !strings.Contains(signal.Error, "resets 11pm") {
		t.Fatalf("lost quota reset: %+v", signal)
	}
	if got := taskfailure.Classify(signal.Error); got != taskfailure.ReasonAgentProviderQuotaLimit {
		t.Fatalf("reason=%s error=%s", got, signal.Error)
	}
	rate, ok := adapter.ParseSignal([]byte(`{"session_id":"limited","hook_event_name":"StopFailure","error":"rate_limit"}`))
	if !ok || taskfailure.Classify(rate.Error) != taskfailure.ReasonAgentProviderCapacityOrRateLimit {
		t.Fatalf("bare Claude rate_limit not classified: %+v", rate)
	}
}

func TestCodexStructuredQuotaResetCompatibility(t *testing.T) {
	c, _, _ := newTestCodexClient(t)
	c.notificationProtocol = "raw"
	c.onTurnDone = func(bool) {}
	c.handleLine(`{"jsonrpc":"2.0","method":"account/rateLimits/updated","params":{"rateLimits":{"primary":{"usedPercent":100,"windowDurationMins":300,"resetsAt":1893456000},"secondary":{"usedPercent":25,"windowDurationMins":10080,"resetsAt":1893542400}}}}`)
	c.handleLine(`{"jsonrpc":"2.0","method":"turn/completed","params":{"turn":{"id":"limited","status":"failed","error":{"message":"Please try later","codexErrorInfo":"usageLimitExceeded"}}}}`)
	got := c.getTurnError()
	if !strings.Contains(got, "resets at 2030-01-01T00:00:00Z") || taskfailure.Classify(got) != taskfailure.ReasonAgentProviderQuotaLimit {
		t.Fatalf("structured reset/reason lost: %s", got)
	}
}
