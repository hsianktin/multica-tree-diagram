package daemon

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/multica-ai/multica/server/internal/cachemeter"
	"github.com/multica-ai/multica/server/pkg/agent"
)

// Observe the settled provider transcript before the environment can be cleaned.
// The separate, bounded callback cannot change the task disposition.
func (d *Daemon) reportCacheObservation(ctx context.Context, taskID string, source cachemeter.Source, result agent.Result, fresh bool, start, end time.Time, log *slog.Logger) {
	if !cachemeter.Supported(source.Provider) {
		return
	}
	// A cancelled resume may never return a session ID. Keep the attempted
	// session as an adjacency barrier when it was not replaced by a retry.
	if result.SessionID != "" || fresh {
		source.SessionID = result.SessionID
	}
	for model, usage := range result.Usage {
		if usage.InputTokens == 0 && usage.OutputTokens == 0 && usage.CacheReadTokens == 0 && usage.CacheWriteTokens == 0 {
			continue
		}
		if source.Model != "" {
			source.Model = ""
			break
		}
		source.Model = model
	}
	if source.ClaudeConfigDir == "" {
		source.ClaudeConfigDir = os.Getenv("CLAUDE_CONFIG_DIR")
	}
	if source.PiAgentDir == "" {
		source.PiAgentDir = os.Getenv("PI_CODING_AGENT_DIR")
	}
	observation := cachemeter.Observation{
		Provider: source.Provider, Model: source.Model, SessionID: source.SessionID,
		WorkDir: source.WorkDir, FreshSession: fresh, ObservedAt: end,
	}
	readCtx, cancelRead := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	observation = cachemeter.Read(readCtx, source).Measure(observation, start, end)
	cancelRead()
	sendCtx, cancelSend := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancelSend()
	if err := d.client.postJSON(sendCtx, fmt.Sprintf("/api/daemon/tasks/%s/cache-observation", taskID), observation, nil); err != nil {
		log.Warn("cache observation not recorded", "error", err)
	}
}
