package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/proptree"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// ResearchIdleSweepInterval also delays the first sweep after a restart, until
// the compute hosts have reported their jobs again.
const ResearchIdleSweepInterval = 5 * time.Minute

const maxListedIdleNodes = 20

// SweepIdleResearchNodes reminds each Research project's manager, in the main
// conversation, of open nodes nobody is working on. A stalled issue first wakes
// the manager of its own node (SweepResearchStalls), once. This sweep covers
// what that leaves idle, and nodes with no open issue, until each one is
// resumed, concluded or blocked on something named.
func (h *Handler) SweepIdleResearchNodes(ctx context.Context) {
	projects, err := h.Queries.ListResearchRecoveryProjects(ctx)
	if err != nil {
		slog.WarnContext(ctx, "idle node sweep: list projects", "error", err)
		return
	}
	for _, project := range projects {
		if ctx.Err() != nil {
			return
		}
		if err := h.remindOfIdleNodes(ctx, project); err != nil {
			slog.WarnContext(ctx, "idle node sweep: check project", "project_id", project.ID, "error", err)
		}
	}
}

func (h *Handler) remindOfIdleNodes(ctx context.Context, p db.ListResearchRecoveryProjectsRow) error {
	if !p.ManagerIssueID.Valid || !p.ManagerAgentID.Valid || !p.ManagerAssignedBy.Valid {
		return nil
	}
	project, err := h.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{ID: p.ID, WorkspaceID: p.WorkspaceID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if project.Status != "planned" && project.Status != "in_progress" {
		return nil
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := h.Queries.WithTx(tx)
	// The lock keeps a second server from sending the same reminder.
	target, err := q.LockResearchWakeIssue(ctx, db.LockResearchWakeIssueParams{ID: p.ManagerIssueID, WorkspaceID: p.WorkspaceID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if target.ProjectID != p.ID || target.AssigneeID != p.ManagerAgentID {
		return nil
	}
	turn, err := q.GetResearchManagerTurn(ctx, db.GetResearchManagerTurnParams{IssueID: target.ID, WorkspaceID: target.WorkspaceID, AgentID: p.ManagerAgentID})
	if err != nil {
		return err
	}
	now := h.computeStore().now()
	// A manager at work may be about to dispatch these nodes.
	if turn.Active || now.Sub(turn.LastTurnAt.Time) < proptree.IdleGrace {
		return nil
	}

	nodes, err := q.ListPropositionNodes(ctx, db.ListPropositionNodesParams{WorkspaceID: p.WorkspaceID, ProjectID: p.ID})
	if err != nil {
		return err
	}
	activity, err := h.researchActivity(ctx, q, tx, propositionScope{workspaceID: p.WorkspaceID, projectID: p.ID}, pgtype.UUID{}, nil)
	if err != nil {
		return err
	}
	for _, a := range activity {
		if a.Binding == "manager" && len(a.ResourceWaits) > 0 {
			return nil
		}
	}
	front, err := h.PropositionFront.SnapshotWithJobs(ctx, q, p.WorkspaceID, p.ID, h.computeStore().frontJobs(p.WorkspaceID.String()))
	if err != nil {
		return err
	}
	active := make(map[string]time.Time, len(nodes))
	touch := func(node string, at time.Time) {
		if at.After(active[node]) {
			active[node] = at
		}
	}
	for _, n := range nodes {
		touch(uuidToString(n.ID), n.UpdatedAt.Time)
		touch(uuidToString(n.ID), n.LastActiveAt.Time)
	}
	jobs := h.researchJobs(p.WorkspaceID)
	for _, a := range activity {
		if a.Binding == "manager" {
			continue
		}
		touch(uuidToString(a.NodeID), a.LastActivityAt.Time)
		for _, job := range jobs[a.IssueID.String()] {
			touch(uuidToString(a.NodeID), researchJobTime(job.CompletedAt))
		}
	}
	tree, issues := researchNodeWork(nodes, activity)
	states := researchNodeStates(nodes, activity, front)
	// Imported open issues with no post-conversion activity have pending nodes.
	// Include them in the bounded digest even before their first research run.
	for _, a := range activity {
		node := uuidToString(a.NodeID)
		if a.Binding != "manager" && a.WorkState == proptree.WorkIdle && states[node] == proptree.WorkPending &&
			!a.modeChangedAt.IsZero() && a.LastActivityAt.Time.Before(a.modeChangedAt) {
			states[node] = proptree.WorkIdle
		}
	}
	idle := proptree.IdleNodes(tree, states, issues, active)
	if !proptree.IdleReminderDue(now, turn.LastReminderAt.Time, idle) {
		return nil
	}
	content := idleNodeReminder(now, p.ID, idle, nodes, activity)
	key := "idle-nodes:" + now.UTC().Format(time.RFC3339)
	return h.recordResearchWake(ctx, tx, target, target, "", key, content, p.ManagerAssignedBy, pgtype.UUID{})
}

func idleNodeReminder(now time.Time, projectID pgtype.UUID, idle []proptree.IdleNode, nodes []db.PropositionNode, activity []researchActivity) string {
	titles := make(map[string]string, len(nodes))
	for _, n := range nodes {
		titles[uuidToString(n.ID)] = n.Title
	}
	open := make(map[string][]string)
	for _, a := range activity {
		if a.Binding != "manager" && a.WorkState != "" {
			node := uuidToString(a.NodeID)
			open[node] = append(open[node], fmt.Sprintf("[%s](mention://issue/%s) `%s`", a.Identifier, a.IssueID, a.Status))
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n**Idle nodes: %d.** These nodes are open, but no agent run or compute job is active on them or below them.\n", ProjectManagerEventMarker, len(idle))
	for i, n := range idle {
		if i == maxListedIdleNodes {
			fmt.Fprintf(&b, "\n- and %d more", len(idle)-i)
			break
		}
		work := "no open issue"
		if refs := open[n.ID]; len(refs) > 0 {
			work = strings.Join(refs[:min(len(refs), 3)], ", ")
			if len(refs) > 3 {
				work += fmt.Sprintf(" and %d more", len(refs)-3)
			}
		}
		title := sanitizeChildTitleForSystemComment(strings.ReplaceAll(titles[n.ID], "\n", " "))
		fmt.Fprintf(&b, "\n- [%s](mention://node/%s), idle for %s: %s", title, n.ID, idleFor(now.Sub(n.Since)), work)
	}
	fmt.Fprintf(&b, "\n\nSettle each one this turn: resume or dispatch its next step, conclude or prune it, or set its issue to `blocked` and name what it waits for. "+
		"List the details with `multica project tree issues %s`. A node left idle is reported again.", projectID)
	return b.String()
}

func idleFor(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}
