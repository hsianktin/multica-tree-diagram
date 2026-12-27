package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Issue deliveries reach the recipient the project mode chooses: the project
// manager in Development, the node manager in Research. Status changes into
// review, blocked or done deliver; a run that ends without one delivers too.
func registerProjectManagerListeners(bus interface{ Subscribe(string, events.Handler) }, h *handler.Handler) {
	runEnd := func(e events.Event, outcome string) {
		payload, _ := e.Payload.(map[string]any)
		taskID, _ := payload["task_id"].(string)
		issueID, _ := payload["issue_id"].(string)
		if taskID == "" || issueID == "" {
			return
		}
		if outcome == "failed" {
			if retryPending, _ := payload["retry_pending"].(bool); retryPending {
				return
			}
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := h.RedeliverUnreadNotices(ctx, taskID); err != nil {
				slog.Warn("unread notice redelivery failed", "task_id", taskID, "error", err)
			}
			result, err := h.NotifyManagerOfRunEnd(ctx, taskID, outcome)
			if err != nil {
				slog.Warn("run end delivery failed", "task_id", taskID, "error", err)
			} else if result != handler.ProjectManagerWakeSkipped {
				slog.Info("run end delivery", "task_id", taskID, "outcome", outcome, "result", string(result))
			}
		}()
	}
	bus.Subscribe(protocol.EventTaskCompleted, func(e events.Event) { runEnd(e, "completed") })
	bus.Subscribe(protocol.EventTaskFailed, func(e events.Event) { runEnd(e, "failed") })

	bus.Subscribe(protocol.EventIssueUpdated, func(e events.Event) {
		payload, _ := e.Payload.(map[string]any)
		issue, ok := payload["issue"].(handler.IssueResponse)
		changed, _ := payload["status_changed"].(bool)
		previous, _ := payload["prev_status"].(string)
		if !ok || !changed || previous == "" || issue.ProjectID == nil ||
			issue.WorkspaceID != e.WorkspaceID || (issue.StatusCategory != "" && issue.StatusCategory != issuestatus.Done &&
			issue.StatusCategory != issuestatus.InReview && issue.StatusCategory != issuestatus.Blocked) {
			return
		}
		// Keep the synchronous bus independent of the manager dispatch.
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			result, err := h.NotifyManagerOfIssueDelivery(ctx, issue, previous, e.ActorType, e.ActorID)
			if err != nil {
				slog.Warn("issue delivery review wake failed", "issue_id", issue.ID, "error", err)
			} else if result != handler.ProjectManagerWakeSkipped {
				slog.Info("issue delivery review wake", "issue_id", issue.ID, "result", string(result))
			}
		}()
	})

	bus.Subscribe(protocol.EventAgentArchived, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		agent, ok := payload["agent"].(handler.AgentResponse)
		if !ok {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			h.ClearProjectManagerForArchivedAgent(ctx, parseUUID(agent.WorkspaceID), parseUUID(agent.ID))
		}()
	})
}
