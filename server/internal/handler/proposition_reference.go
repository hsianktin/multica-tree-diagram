package handler

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// EditPropositionReference changes an editorial edge under the same project
// lock used by node reorganization. It never recomputes or advances the Front.
func (h *Handler) EditPropositionReference(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	source, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "nodeId"), "node id")
	if !ok {
		return
	}
	target, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "targetId"), "reference target id")
	if !ok {
		return
	}
	if source == target {
		writeError(w, http.StatusBadRequest, "a node cannot reference itself")
		return
	}
	tx, q, ok := h.beginPropositionTx(w, r, scope, true)
	if !ok {
		return
	}
	ctx := r.Context()
	defer tx.Rollback(ctx)
	if r.Method == http.MethodPost {
		for _, id := range []pgtype.UUID{source, target} {
			if _, err := q.GetPropositionNode(ctx, db.GetPropositionNodeParams{
				WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: id,
			}); err != nil {
				writePropositionLookupError(w, err, "reference endpoint not found")
				return
			}
		}
		count, err := q.CreatePropositionReference(ctx, db.CreatePropositionReferenceParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, SourceNodeID: source, TargetNodeID: target,
		})
		if err != nil {
			writePropositionError(w, err)
			return
		}
		if count == 0 {
			writeError(w, http.StatusConflict, "reference already exists")
			return
		}
	} else if err := q.DeletePropositionReference(ctx, db.DeletePropositionReferenceParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, SourceNodeID: source, TargetNodeID: target,
	}); err != nil {
		writePropositionError(w, err)
		return
	}
	if commitPropositionTx(w, r, tx) {
		w.WriteHeader(http.StatusNoContent)
	}
}
