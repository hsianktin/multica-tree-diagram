package handler

import (
	"net/http"
	"os"
	"time"

	"github.com/multica-ai/multica/server/internal/agentquota"
)

// GetAgentQuota serves subscription and cost allowances for the agent status bar.
func (h *Handler) GetAgentQuota(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, h.loadAgentQuota(r, h.resolveWorkspaceID(r)))
}

// The status bar and dispatch view share server-wide subscription readings
// and add the latest workspace-scoped daemon report independently.
func (h *Handler) loadAgentQuota(r *http.Request, workspaceID string) agentquota.Response {
	now := time.Now()
	resp := agentquota.Load(r.Context(), now, agentquota.Config{
		BridgeURL:   os.Getenv("MULTICA_QUOTA_BRIDGE_URL"),
		BridgeToken: os.Getenv("MULTICA_QUOTA_BRIDGE_TOKEN"),
		GatewayURL:  os.Getenv("MAGPIE_GATEWAY_URL"),
		GatewayKey:  os.Getenv("MAGPIE_GATEWAY_KEY"),
		StepFunKey:  os.Getenv("STEPFUN_API_KEY"),
	})
	reading, reportedAt := h.computeStore().antigravity(workspaceID)
	agentquota.SetAntigravity(&resp, reading, reportedAt, now)
	return resp
}
