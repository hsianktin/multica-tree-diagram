package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

func TestManagerCacheBaselineSeparatesSessionGapFromProviderTTL(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	probe := &managerCacheProbe{start: now}
	ctx := context.WithValue(t.Context(), managerCacheProbeKey{}, probe)
	observeManagerReply(ctx, agent.Message{Type: agent.MessageThinking, Content: "thinking"}, now.Add(time.Second))
	observeManagerReply(ctx, agent.Message{Type: agent.MessageText, Content: "reply"}, now.Add(2*time.Second))
	observeManagerReply(ctx, agent.Message{Type: agent.MessageText, Content: "tail"}, now.Add(3*time.Second))
	var output bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&output, nil))
	collect := func(result agent.Result) map[string]any {
		t.Helper()
		output.Reset()
		probe.log(logger, "codex", "node_manager", "model", "prior", now.Add(-20*time.Minute), result)
		var entry map[string]any
		if err := json.Unmarshal(output.Bytes(), &entry); err != nil {
			t.Fatal(err)
		}
		return entry
	}
	same := collect(agent.Result{Status: "completed", SessionID: "prior", Usage: map[string]agent.TokenUsage{
		"model": {InputTokens: 5, CacheReadTokens: 100},
	}})
	if same["cache_ttl_source"] != "unknown" || same["inter_turn_idle_ms"] != float64(20*time.Minute/time.Millisecond) ||
		same["first_agent_text_ms"] != float64(2000) || same["provider_reported_usage_by_model"] == nil {
		t.Fatalf("unexpected baseline %+v", same)
	}
	fresh := collect(agent.Result{Status: "completed", SessionID: "fresh"})
	if fresh["same_session"] != false || fresh["inter_turn_idle_ms"] != nil || fresh["provider_reported_usage_by_model"] != nil {
		t.Fatalf("fallback should have neither an idle gap nor fabricated usage %+v", fresh)
	}
}
