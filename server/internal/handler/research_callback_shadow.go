package handler

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const ResearchCallbackShadowInterval = 5 * time.Minute

// SweepResearchCallbackShadow observes child wakes and received decision notices.
// Until compute submissions and callbacks share a structured logical ID, an
// in-flight compute job makes the session forecast unavailable.
func (h *Handler) SweepResearchCallbackShadow(ctx context.Context, replay bool) {
	projects, err := h.Queries.ListResearchRecoveryProjects(ctx)
	if err != nil {
		slog.WarnContext(ctx, "research callback shadow: list projects", "error", err)
		return
	}
	now := time.Now().UTC()
	for _, project := range projects {
		if ctx.Err() != nil {
			return
		}
		if err := h.observeResearchCallbacks(ctx, now, project, replay); err != nil {
			slog.WarnContext(ctx, "research callback shadow: sample project", "project_id", project.ID, "error", err)
		}
	}
}

func (h *Handler) observeResearchCallbacks(ctx context.Context, now time.Time, project db.ListResearchRecoveryProjectsRow, replay bool) error {
	targets, err := h.Queries.ListResearchCallbackTargets(ctx, db.ListResearchCallbackTargetsParams{
		WorkspaceID: project.WorkspaceID, ProjectID: project.ID, ManagerIssueID: project.ManagerIssueID,
	})
	if err != nil || len(targets) == 0 {
		return err
	}
	ids := make([]pgtype.UUID, 0, len(targets))
	for _, session := range targets {
		ids = append(ids, session.ID)
	}
	since := now.Add(-researchCallbackHistory)
	rows, err := h.Queries.ListResearchCallbackRuns(ctx, db.ListResearchCallbackRunsParams{
		WorkspaceID: project.WorkspaceID, ProjectID: project.ID, TargetIds: ids,
		Since: pgtype.Timestamptz{Time: since, Valid: true},
	})
	if err != nil {
		return err
	}
	journeys := make(map[pgtype.UUID][]callbackJourney)
	for _, row := range rows {
		journeys[row.TargetID] = append(journeys[row.TargetID], callbackJourney{
			id: row.RunID.String(), queue: row.RuntimeID.String(), created: row.CreatedAt.Time,
			dispatched: row.DispatchedAt.Time, started: row.StartedAt.Time, ended: row.CompletedAt.Time, available: row.AvailableAt.Time,
		})
	}
	subtrees, err := loadResearchSubtreeWork(ctx, h.Queries, project.WorkspaceID, ids)
	if err != nil {
		return err
	}
	jobs := h.researchJobs(project.WorkspaceID)
	for _, session := range targets {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		prior, err := h.Queries.GetLastTaskSession(ctx, db.GetLastTaskSessionParams{
			AgentID: session.AssigneeID, IssueID: session.ID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if !prior.SessionID.Valid || prior.RuntimeID != session.RuntimeID {
			continue
		}
		untracked := false
		for _, issue := range subtrees[session.ID] {
			for _, job := range jobs[issue.IssueID.String()] {
				if computeJobActive(job.Status) || (computeJobTerminal(job.Status) && now.Sub(researchJobTime(job.CompletedAt)) <= researchCallbackHorizon) {
					untracked = true
					break
				}
			}
			if untracked {
				break
			}
		}
		log := slog.With("project_id", project.ID.String(), "issue_id", session.ID.String(),
			"agent_id", session.AssigneeID.String(), "session_id", prior.SessionID.String, "as_of", now, "scope", "child_and_delegated_runs")
		if replay {
			log.InfoContext(ctx, "research callback replay", "scores_5_15_30", replayCallbacks(now, since, journeys[session.ID]))
		} else if untracked {
			log.InfoContext(ctx, "research callback shadow", "unknown", "in_flight_compute")
		} else {
			log.InfoContext(ctx, "research callback shadow", "estimate", forecastCallbacks(now, since, journeys[session.ID]))
		}
	}
	return nil
}
