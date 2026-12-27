package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/proptree"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

var errReopenRefutedRoute = errors.New("cannot restore a pruned node while its AND route is refuted")

// ReopenPropositionNodes withdraws selected verdicts and restores selected
// pruned nodes. Reopening requires an open route and does not start work.
func (h *Handler) ReopenPropositionNodes(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	var input struct {
		NodeIDs []string `json:"node_ids"`
		Reason  *string  `json:"reason"`
	}
	if !decodePropositionBody(w, r, &input) {
		return
	}
	if len(input.NodeIDs) == 0 {
		writeError(w, http.StatusBadRequest, "at least one node id is required")
		return
	}
	ids, ok := parseUUIDSliceOrBadRequest(w, input.NodeIDs, "node id")
	if !ok {
		return
	}
	if input.Reason != nil && (strings.TrimSpace(*input.Reason) == "" || len(*input.Reason) > 32<<10 || strings.ContainsRune(*input.Reason, 0)) {
		writeError(w, http.StatusBadRequest, "reason must be nonblank and at most 32 KiB, without null characters")
		return
	}
	ctx := r.Context()
	ws, project := scope.workspaceID, scope.projectID
	actorType, actorID := h.resolveActor(r, scope.userID, ws.String())
	tx, q, ok := h.beginPropositionTx(w, r, scope, true)
	if !ok {
		return
	}
	defer tx.Rollback(ctx)
	nodes, err := q.ListPropositionNodes(ctx, db.ListPropositionNodesParams{WorkspaceID: ws, ProjectID: project})
	if err != nil {
		writePropositionError(w, err)
		return
	}
	byID := make(map[pgtype.UUID]db.PropositionNode, len(nodes))
	for _, node := range nodes {
		byID[node.ID] = node
	}
	selected := make(map[pgtype.UUID]bool, len(ids))
	for _, id := range ids {
		node, found := byID[id]
		if !found {
			writeError(w, http.StatusNotFound, "node not found in project")
			return
		}
		if !proptree.IsConclusion(node.Status) && node.Status != proptree.StatusRunning && node.Status != proptree.StatusPruned {
			writeError(w, http.StatusConflict, fmt.Sprintf("cannot reopen %s node %s", node.Status, id))
			return
		}
		selected[id] = true
	}
	type issueChange struct {
		prev  string
		issue db.Issue
	}
	var issues []issueChange
	var messages []db.NodeMessage
	var changed []db.PropositionNode
	var result []db.PropositionNode
	touched := map[pgtype.UUID]bool{}
	restoredGates := map[pgtype.UUID]bool{}
	// Tree order makes mixed parent/child batches independent of argument order.
	for i, node := range nodes {
		if !selected[node.ID] {
			continue
		}
		if node.Status == proptree.StatusRunning {
			// A retry must not reset progress, overwrite later issue edits or post twice.
			result = append(result, node)
			continue
		}
		if node.ParentNodeID.Valid && !selected[node.ParentNodeID] {
			parent := byID[node.ParentNodeID]
			independent := !parent.ParentNodeID.Valid && proptree.IsConclusion(parent.Status) && node.RelationType == proptree.GateSubset
			if !proptree.IsOpen(parent.Status) && !independent {
				writeError(w, http.StatusConflict, fmt.Sprintf("parent %s is closed. Include it in the same reopen request if it should also be reopened", node.ParentNodeID))
				return
			}
		}
		if node.IssueID.Valid {
			issue, ok := lockPropositionIssue(w, ctx, q, scope, node.IssueID)
			if !ok {
				return
			}
			if issuestatus.Effective(ctx, q, ws, issue.Status) != issuestatus.InProgress {
				updated, err := q.UpdateIssueStatus(ctx, db.UpdateIssueStatusParams{WorkspaceID: ws, ID: issue.ID, Status: issuestatus.InProgress})
				if err != nil {
					writePropositionError(w, err)
					return
				}
				issues = append(issues, issueChange{issue.Status, updated})
			}
		}
		reopened, err := q.ReopenPropositionNode(ctx, db.ReopenPropositionNodeParams{WorkspaceID: ws, ProjectID: project, ID: node.ID})
		if err != nil {
			writePropositionError(w, err)
			return
		}
		nodes[i] = reopened
		result = append(result, reopened)
		changed = append(changed, reopened)
		if node.GateID.Valid {
			touched[node.GateID] = true
			if node.Status == proptree.StatusPruned {
				restoredGates[node.GateID] = true
			}
		}
		content := fmt.Sprintf("Reopened by %s %s. Previous verdict was %s.", actorType, actorID, node.Status)
		if node.Status == proptree.StatusPruned {
			content = fmt.Sprintf("Reopened by %s %s. Previous status was pruned.", actorType, actorID)
		}
		if input.Reason != nil {
			content += " " + *input.Reason
		}
		msg, err := q.CreateNodeMessage(ctx, db.CreateNodeMessageParams{
			WorkspaceID: ws, ProjectID: project, NodeID: node.ID, Role: "system", Tag: "reopened", Content: content,
		})
		if err != nil {
			writePropositionError(w, err)
			return
		}
		messages = append(messages, msg)
	}
	changes, err := refreshReopenedGates(ctx, q, scope, nodes, touched, restoredGates)
	if errors.Is(err, errReopenRefutedRoute) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		writePropositionError(w, err)
		return
	}
	if !commitPropositionTx(w, r, tx) {
		return
	}
	for _, node := range changed {
		h.publishPropositionNode(r, scope, node)
	}
	h.publishPropositionGates(r, scope, changes)
	h.publishPropositionMessages(r, scope, messages...)
	if len(issues) > 0 {
		prefix := h.getIssuePrefix(ctx, ws)
		fill := h.newStatusCategoryFiller(ctx, ws)
		for _, change := range issues {
			resp := issueToResponse(change.issue, prefix)
			fill(&resp)
			h.publish(protocol.EventIssueUpdated, ws.String(), actorType, actorID, map[string]any{
				"issue": resp, "status_changed": true, "prev_status": change.prev,
				"creator_type": change.issue.CreatorType, "creator_id": change.issue.CreatorID.String(),
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": result})
}

// Recalculate only the affected gates, without propagating new verdicts or pruning siblings.
func refreshReopenedGates(ctx context.Context, q *db.Queries, scope propositionScope, nodes []db.PropositionNode, touched, restoredGates map[pgtype.UUID]bool) ([]proptree.GateChange, error) {
	var changes []proptree.GateChange
	if len(touched) == 0 {
		return nil, nil
	}
	ws, project := scope.workspaceID, scope.projectID
	gates, err := q.ListLogicGates(ctx, db.ListLogicGatesParams{WorkspaceID: ws, ProjectID: project})
	if err != nil {
		return nil, err
	}
	members := map[pgtype.UUID][]string{}
	for _, n := range nodes {
		if touched[n.GateID] {
			members[n.GateID] = append(members[n.GateID], n.Status)
		}
	}
	for _, g := range gates {
		if !touched[g.ID] {
			continue
		}
		status := proptree.GateStatus(g.GateType, members[g.ID])
		if restoredGates[g.ID] && g.GateType == proptree.GateAnd && status == proptree.GateRefuted {
			return nil, fmt.Errorf("%w: gate %s. Include the refuted members whose verdicts should be withdrawn", errReopenRefutedRoute, g.ID)
		}
		if status == g.Status {
			continue
		}
		_, err = q.UpdateLogicGateStatus(ctx, db.UpdateLogicGateStatusParams{WorkspaceID: ws, ProjectID: project, ID: g.ID, Status: status})
		if err != nil {
			return nil, err
		}
		changes = append(changes, proptree.GateChange{GateID: g.ID.String(), Status: status})
	}
	return changes, nil
}
