package daemon

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

type managerCacheProbeKey struct{}

type managerCacheProbe struct {
	start time.Time
	first atomic.Pointer[time.Time]
}

func observeManagerReply(ctx context.Context, msg agent.Message, at time.Time) {
	probe, _ := ctx.Value(managerCacheProbeKey{}).(*managerCacheProbe)
	if probe != nil && msg.Type == agent.MessageText && msg.Content != "" {
		probe.first.CompareAndSwap(nil, &at)
	}
}

func (p *managerCacheProbe) log(log *slog.Logger, runtime, role, configuredModel, priorSessionID string, priorTurnEnd time.Time, result agent.Result) {
	resumed := priorSessionID != "" && result.SessionID == priorSessionID && !result.ResumeRejected
	attrs := []any{"runtime", runtime, "configured_model", configuredModel, "role", role, "status", result.Status,
		"same_session", resumed, "cache_ttl_source", "unknown"}
	if resumed && !priorTurnEnd.IsZero() && !priorTurnEnd.After(p.start) {
		// This is the gap between turns, not time since the last cache read.
		attrs = append(attrs, "inter_turn_idle_ms", p.start.Sub(priorTurnEnd).Milliseconds())
	}
	if first := p.first.Load(); first != nil {
		attrs = append(attrs, "first_agent_text_ms", first.Sub(p.start).Milliseconds())
	}
	if len(result.Usage) != 0 {
		attrs = append(attrs, "provider_reported_usage_by_model", result.Usage)
	}
	log.Info("manager session cache baseline", attrs...)
}
