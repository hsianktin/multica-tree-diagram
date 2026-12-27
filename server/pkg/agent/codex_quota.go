package agent

import (
	"strings"
	"time"

	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// RateLimitSnapshot and TurnError shapes are from the installed Codex 0.165.0
// app-server JSON schema. Preserve the machine-readable reason and reset time
// when the human message alone does not describe the exhausted window.
func (c *codexClient) updateQuotaReset(params map[string]any) {
	limits, _ := params["rateLimits"].(map[string]any)
	var latest time.Time
	for _, name := range []string{"primary", "secondary"} {
		window, _ := limits[name].(map[string]any)
		used, _ := window["usedPercent"].(float64)
		reset, _ := window["resetsAt"].(float64)
		if used >= 100 && reset > 0 {
			if at := time.Unix(int64(reset), 0); at.After(latest) {
				latest = at
			}
		}
	}
	c.turnErrorMu.Lock()
	c.quotaResetAt = latest
	c.turnErrorMu.Unlock()
}

func (c *codexClient) providerErrorMessage(data map[string]any) string {
	message, _ := data["message"].(string)
	info, _ := data["codexErrorInfo"].(string)
	if info == "usageLimitExceeded" || info == "rateLimitExceeded" {
		message = info + ": " + message
	}
	if detail, _ := data["additionalDetails"].(string); detail != "" && (info == "usageLimitExceeded" || info == "rateLimitExceeded") {
		message += "; " + detail
	}
	if taskfailure.Classify(message) == taskfailure.ReasonAgentProviderQuotaLimit && !strings.Contains(strings.ToLower(message), "credits") {
		c.turnErrorMu.Lock()
		reset := c.quotaResetAt
		c.turnErrorMu.Unlock()
		if reset.After(time.Now()) {
			message += "; resets at " + reset.UTC().Format(time.RFC3339)
		}
	}
	return message
}
