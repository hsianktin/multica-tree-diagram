package handler

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (h *Handler) DevelopmentIssueProgress(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !issue.ProjectID.Valid {
		writeError(w, http.StatusNotFound, "issue must belong to a Development project")
		return
	}
	scope := propositionScope{workspaceID: issue.WorkspaceID, projectID: issue.ProjectID, userID: requestUserID(r)}
	tx, q, ok := h.beginProjectModeTx(w, r, scope, r.Method != http.MethodGet, "development")
	if !ok {
		return
	}
	defer tx.Rollback(r.Context())
	h.issueProgress(w, r, scope, tx, q, issue.ID, pgtype.UUID{})
}

func (h *Handler) ResearchNodeProgress(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	nodeID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "nodeId"), "node id")
	if !ok {
		return
	}
	tx, q, ok := h.beginPropositionTx(w, r, scope, r.Method != http.MethodGet)
	if !ok {
		return
	}
	defer tx.Rollback(r.Context())
	node, err := q.GetPropositionNode(r.Context(), db.GetPropositionNodeParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: nodeID,
	})
	if err != nil {
		writePropositionLookupError(w, err, "research node not found")
		return
	}
	if !node.IssueID.Valid || !node.ParentNodeID.Valid {
		writeError(w, http.StatusNotFound, "linked sibling node required")
		return
	}
	h.issueProgress(w, r, scope, tx, q, node.IssueID, node.ParentNodeID)
}

type issueProgressUpdate struct {
	db.ListFollowedIssueProgressRow
	Title string `json:"title"`
}

// Both entry points use the same issue subscriptions and source timeline.
func (h *Handler) issueProgress(w http.ResponseWriter, r *http.Request, scope propositionScope, tx pgx.Tx, q *db.Queries, issueID, parentID pgtype.UUID) {
	ctx := r.Context()
	issue, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: scope.workspaceID, ID: issueID})
	if err != nil {
		writePropositionLookupError(w, err, "recipient issue not found")
		return
	}
	if issue.ProjectID != scope.projectID {
		writeError(w, http.StatusNotFound, "recipient issue not found in project")
		return
	}
	actorType, actorID := h.resolveActor(r, scope.userID, uuidToString(scope.workspaceID))
	allowed := func(assigneeType pgtype.Text, assigneeID pgtype.UUID) bool {
		if actorType != "agent" || (assigneeType.String == "agent" && actorID == assigneeID.String()) {
			return true
		}
		writeError(w, http.StatusForbidden, "only the issue's assigned agent can access its progress")
		return false
	}
	if !allowed(issue.AssigneeType, issue.AssigneeID) {
		return
	}
	lockParticipants := func(ids []pgtype.UUID) bool {
		rows, err := q.LockIssueProgressParticipants(ctx, db.LockIssueProgressParticipantsParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, IssueIds: ids,
		})
		if err != nil {
			writePropositionError(w, err)
			return false
		}
		if len(rows) != len(ids) {
			writeError(w, http.StatusNotFound, "progress participant not found in project")
			return false
		}
		for _, row := range rows {
			if row.ID == issue.ID {
				return allowed(row.AssigneeType, row.AssigneeID)
			}
		}
		return false
	}
	params := db.ListIssueProgressSourcesParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, RecipientIssueID: issue.ID, ParentID: parentID,
	}
	var notifications []db.InboxItem
	switch r.Method {
	case http.MethodGet:
		sources, err := q.ListIssueProgressSources(ctx, params)
		if err != nil {
			writePropositionError(w, err)
			return
		}
		titles := make(map[pgtype.UUID]string)
		allowed := make([]pgtype.UUID, 0)
		for _, source := range sources {
			if source.Following {
				allowed = append(allowed, source.IssueID)
				titles[source.IssueID] = source.Title
			}
		}
		rows, err := q.ListFollowedIssueProgress(ctx, db.ListFollowedIssueProgressParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, RecipientIssueID: issue.ID, AllowedSources: allowed,
		})
		if err != nil {
			writePropositionError(w, err)
			return
		}
		updates := make([]issueProgressUpdate, 0, len(rows))
		for _, row := range rows {
			updates = append(updates, issueProgressUpdate{ListFollowedIssueProgressRow: row, Title: titles[row.IssueID]})
		}
		if commitPropositionTx(w, r, tx) {
			writeJSON(w, http.StatusOK, map[string]any{"candidates": sources, "updates": updates})
		}
		return
	case http.MethodPost:
		commentID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "commentId"), "comment id")
		if !ok {
			return
		}
		if !lockParticipants([]pgtype.UUID{issue.ID}) {
			return
		}
		count, err := q.PublishIssueProgressMilestone(ctx, db.PublishIssueProgressMilestoneParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, SourceIssueID: issue.ID, CommentID: commentID,
		})
		if err != nil {
			writePropositionError(w, err)
			return
		}
		if count == 0 {
			writeError(w, http.StatusNotFound, "milestone comment not found on source issue")
			return
		}
		notifications, err = q.DeliverIssueProgress(ctx, db.DeliverIssueProgressParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, SourceIssueID: issue.ID, CommentID: commentID,
		})
		if err != nil {
			writePropositionError(w, err)
			return
		}
	default:
		sourceKey, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "sourceId"), "source id")
		if !ok {
			return
		}
		params.SourceKey = sourceKey
		sources, err := q.ListIssueProgressSources(ctx, params)
		if err != nil {
			writePropositionError(w, err)
			return
		}
		if len(sources) != 1 {
			writeError(w, http.StatusNotFound, "progress source not found")
			return
		}
		if !lockParticipants([]pgtype.UUID{issue.ID, sources[0].IssueID}) {
			return
		}
		follow := db.FollowIssueProgressParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, RecipientIssueID: issue.ID, SourceIssueID: sources[0].IssueID,
		}
		if r.Method == http.MethodDelete {
			err = q.UnfollowIssueProgress(ctx, db.UnfollowIssueProgressParams(follow))
		} else {
			err = q.FollowIssueProgress(ctx, follow)
		}
		if err != nil {
			writePropositionError(w, err)
			return
		}
	}
	if commitPropositionTx(w, r, tx) {
		PublishIssueProgressInbox(h.Bus, notifications)
		w.WriteHeader(http.StatusNoContent)
	}
}

// PublishIssueProgressInbox announces committed inbox inserts on the existing
// personal realtime channel. It does not emit issue or conversation events.
func PublishIssueProgressInbox(bus *events.Bus, items []db.InboxItem) {
	for _, item := range items {
		bus.Publish(events.Event{
			Type: protocol.EventInboxNew, WorkspaceID: item.WorkspaceID.String(),
			ActorType: item.ActorType.String, ActorID: uuidToString(item.ActorID),
			Payload: map[string]any{"item": inboxToResponse(item)},
		})
	}
}
