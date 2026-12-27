package handler

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// notifyParentOfChildReview wakes the parent issue's agent or squad assignee
// when a sub-issue moves INTO the in_review or blocked category. A blocked child
// needs an owner just as a delivery does: the parent can clear it or reassign it.
//
// Why: the runtime brief tells every agent that delivering a sub-issue lands
// it in `in_review` and that `done` stays with a reviewer. Before this hook,
// in_review notified nobody: only done/cancelled reached the parent, and only
// when they closed a stage barrier (notifyParentOfChildDone). A parent owned
// by a coordinating agent or squad leader therefore never learned that a
// delivery was waiting for its acceptance, and the sub-issue sat in
// in_review until a human noticed.
//
// Unlike child-done, this is NOT stage-gated. Each delivery is its own
// acceptance decision, so each child entering in_review wakes the parent
// assignee once. Rapid back-to-back deliveries coalesce through the
// HasPendingTaskForIssueAndAgent dedup inside dispatchParentAssigneeTrigger,
// and the woken assignee sees every child's state when it reads the parent.
//
// Guards, mirroring notifyParentOfChildDone where they apply:
//   - transition INTO the in_review category (custom statuses resolve to the
//     category they inherit); a repeat save of an in_review child is silent.
//   - the child has a parent, and the parent is not done, cancelled or parked
//     in backlog.
//   - the parent is assigned to an agent or a squad. Human and unassigned
//     parents get nothing: no agent to wake, and a system comment there is
//     noise.
//   - self-loop: when the caller IS the agent that would be woken (the parent's
//     agent assignee, or the squad's leader) and its current task runs on the
//     PARENT issue, it moved the child from inside its own parent run and
//     already knows. Any other caller fires: a worker, a different agent
//     running on the parent, or the same agent finishing a run on the CHILD
//     (the serial sub-task handoff the child-done path also honors, MUL-2808).
func (h *Handler) notifyParentOfChildReview(r *http.Request, actorType string, prev, issue db.Issue) {
	ctx := r.Context()
	if !issue.ParentIssueID.Valid {
		return
	}
	// The project-mode router (NotifyManagerOfIssueDelivery) delivers this
	// issue to the project or node manager; a second wake is noise.
	if h.projectRoutesDelivery(ctx, issue) {
		return
	}
	previous := issuestatus.Effective(ctx, h.Queries, prev.WorkspaceID, prev.Status)
	current := issuestatus.Effective(ctx, h.Queries, issue.WorkspaceID, issue.Status)
	kind, lead := service.NoticeReview, "is ready for review (moved to `in_review`)."
	switch {
	case enteredReview(previous, current):
	case previous != issuestatus.Blocked && current == issuestatus.Blocked:
		kind, lead = service.NoticeBlocked, "is blocked and needs a recovery decision."
	default:
		return
	}
	parent, err := h.Queries.GetIssue(ctx, issue.ParentIssueID)
	if err != nil {
		slog.Warn("child review: failed to load parent",
			"error", err,
			"child_id", uuidToString(issue.ID),
			"parent_id", uuidToString(issue.ParentIssueID))
		return
	}
	if !parentAcceptsReviewWake(issuestatus.Effective(ctx, h.Queries, parent.WorkspaceID, parent.Status), parent.AssigneeType) {
		return
	}
	if h.isParentAssigneeActingOnParent(r, actorType, parent) {
		return
	}
	h.postChildReviewComment(ctx, parent, issue, kind, lead)
}

// isParentAssigneeActingOnParent reports the narrow self-loop above: the
// caller's X-Task-ID task runs on the parent issue AND belongs to the agent
// that dispatchParentAssigneeTrigger would wake.
func (h *Handler) isParentAssigneeActingOnParent(r *http.Request, actorType string, parent db.Issue) bool {
	if !h.isAgentRunningOnIssue(r, actorType, parent) {
		return false
	}
	taskUUID, err := util.ParseUUID(r.Header.Get("X-Task-ID"))
	if err != nil {
		return false
	}
	task, err := h.Queries.GetAgentTask(r.Context(), taskUUID)
	if err != nil {
		return false
	}
	wake, ok := h.parentWakeAgentID(r.Context(), parent)
	return ok && uuidToString(task.AgentID) == uuidToString(wake)
}

// parentWakeAgentID resolves the agent dispatchParentAssigneeTrigger targets:
// the agent assignee itself, or the leader of the assigned squad.
func (h *Handler) parentWakeAgentID(ctx context.Context, parent db.Issue) (pgtype.UUID, bool) {
	if !parent.AssigneeType.Valid || !parent.AssigneeID.Valid {
		return pgtype.UUID{}, false
	}
	switch parent.AssigneeType.String {
	case "agent":
		return parent.AssigneeID, true
	case "squad":
		squad, err := h.Queries.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{
			ID:          parent.AssigneeID,
			WorkspaceID: parent.WorkspaceID,
		})
		if err != nil {
			return pgtype.UUID{}, false
		}
		return squad.LeaderID, true
	}
	return pgtype.UUID{}, false
}

// enteredReview reports a transition into the in_review category. Both
// arguments are CANONICAL statuses (see issuestatus.Effective).
func enteredReview(prevStatus, nowStatus string) bool {
	return prevStatus != issuestatus.InReview && nowStatus == issuestatus.InReview
}

// parentAcceptsReviewWake holds the parent-side guards: the parent is still
// open and active, and an agent or squad owns it. parentStatus is CANONICAL.
func parentAcceptsReviewWake(parentStatus string, assigneeType pgtype.Text) bool {
	switch parentStatus {
	case issuestatus.Done, issuestatus.Cancelled, issuestatus.Backlog:
		return false
	}
	if !assigneeType.Valid {
		return false
	}
	return assigneeType.String == "agent" || assigneeType.String == "squad"
}

// postChildReviewComment records the child's decision notice on the parent,
// then wakes the parent assignee through the same dispatch the child-done path
// uses (agent mention task or squad leader task, deduped per parent + agent).
func (h *Handler) postChildReviewComment(ctx context.Context, parent, child db.Issue, kind service.NoticeKind, lead string) {
	identifier := h.getIssuePrefix(ctx, child.WorkspaceID) + "-" + strconv.Itoa(int(child.Number))
	h.postParentNotice(ctx, parent, service.DecisionNotice{
		Issue: child, Kind: kind,
		Key: fmt.Sprintf("child-%s:%s:%d:%s", kind, child.ID, child.Revision, parent.ID),
		Lead: fmt.Sprintf("%sSub-issue [%s](mention://issue/%s) — \"%s\" — %s",
			h.buildParentAssigneeMention(ctx, parent), identifier, child.ID, sanitizeChildTitleForSystemComment(child.Title), lead),
	})
}
