package handler

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const descriptionSchedulePrefix = "Scheduled issue input: "

// Only changed directives create work. Ordinary description autosaves keep the
// existing deadline; changing/removing a directive cancels its pending task.
func (h *Handler) dispatchDescriptionSchedules(ctx context.Context, issue db.Issue, previous string, actorType, actorID, originator string) {
	now := time.Now()
	before, _ := util.ParseInputSchedules(previous, now)
	after, err := util.ParseInputSchedules(issue.Description.String, now)
	if err != nil {
		return
	}
	rows, err := h.Queries.ListTasksByIssue(ctx, issue.ID)
	if err != nil {
		return
	}
	for _, row := range rows {
		if row.TriggerCommentID.Valid || row.Status != "deferred" || !strings.HasPrefix(row.TriggerSummary.String, descriptionSchedulePrefix) {
			continue
		}
		old, oldOK := before[uuidToString(row.AgentID)]
		next, nextOK := after[uuidToString(row.AgentID)]
		if oldOK && (!nextOK || old.Token != next.Token) {
			_, _ = h.TaskService.CancelTaskByUser(ctx, row.ID)
		}
	}
	triggers, _ := h.computeCommentAgentTriggers(ctx, issue, issue.Description.String, nil, actorType, actorID, commentTriggerComputeOptions{OriginatorUserID: originator})
	for _, trigger := range triggers {
		id := uuidToString(trigger.Agent.ID)
		schedule, ok := after[id]
		if !ok {
			continue
		}
		if old, exists := before[id]; exists && old.Token == schedule.Token {
			continue
		}
		if _, err := h.TaskService.ScheduleDescriptionInput(ctx, issue, trigger.Agent.ID, memberActorUserID(actorType, actorID), schedule.RunAt, descriptionSchedulePrefix+schedule.Token); err != nil {
			slog.Error("schedule description input failed", "issue_id", uuidToString(issue.ID), "agent_id", id, "error", err)
		}
	}
}

func descriptionHasSchedule(content string) bool {
	parsed, err := util.ParseInputSchedules(content, time.Now())
	return err == nil && len(parsed) > 0
}

// Validate only newly requested targets. Existing directives may stay in the
// issue text after their task finished or its owner changed access settings.
func (h *Handler) validateDescriptionScheduleTargets(r *http.Request, workspaceID, actorType, actorID string, schedules, previous map[string]util.InputSchedule) error {
	for id, next := range schedules {
		if old, ok := previous[id]; ok && old.Token == next.Token {
			continue
		}
		parsed, err := util.ParseUUID(id)
		if err != nil {
			return err
		}
		agent, err := h.Queries.GetAgentInWorkspace(r.Context(), db.GetAgentInWorkspaceParams{ID: parsed, WorkspaceID: parseUUID(workspaceID)})
		if err != nil || agent.ArchivedAt.Valid || !agent.RuntimeID.Valid || !h.canInvokeAgent(r.Context(), agent, actorType, actorID, h.invokeOriginatorFromRequest(r, actorType, actorID), workspaceID) {
			return fmt.Errorf("scheduled agent is unavailable or invocation is not allowed")
		}
	}
	return nil
}
