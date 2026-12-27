package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/multica-ai/multica/server/internal/proptree"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type propositionProof struct {
	proptree.ProofResult
	Revision int32 `json:"revision"`
}

func loadPropositionProofs(ctx context.Context, q *db.Queries, scope propositionScope) (map[string]proptree.ProofInput, map[string]int32, error) {
	rows, err := q.ListPropositionProofs(ctx, db.ListPropositionProofsParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID})
	if err != nil {
		return nil, nil, err
	}
	inputs := make(map[string]proptree.ProofInput, len(rows))
	revisions := make(map[string]int32, len(rows))
	for _, row := range rows {
		var input proptree.ProofInput
		if err := json.Unmarshal(row.Review, &input); err != nil {
			return nil, nil, err
		}
		id := row.NodeID.String()
		inputs[id], revisions[id] = input, row.Revision
	}
	return inputs, revisions, nil
}

func (h *Handler) SavePropositionProof(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	nodeID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "nodeId"), "node id")
	if !ok {
		return
	}
	var body struct {
		BaseRevision int32 `json:"base_revision"`
		proptree.ProofInput
	}
	if !decodePropositionBody(w, r, &body) {
		return
	}
	input := body.ProofInput
	input.Refutation = strings.TrimSpace(input.Refutation)
	if !validateProofInput(w, &input) {
		return
	}

	tx, q, ok := h.beginPropositionTx(w, r, scope, true)
	if !ok {
		return
	}
	ctx := r.Context()
	defer tx.Rollback(ctx)
	nodes, err := q.ListPropositionNodes(ctx, db.ListPropositionNodesParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID})
	if err != nil {
		writePropositionError(w, err)
		return
	}
	byID := make(map[string]db.PropositionNode, len(nodes))
	for _, node := range nodes {
		byID[node.ID.String()] = node
	}
	id := nodeID.String()
	node, found := byID[id]
	if !found {
		writeError(w, http.StatusNotFound, "node not found")
		return
	}
	inputs, revisions, err := loadPropositionProofs(ctx, q, scope)
	if err != nil {
		writePropositionError(w, err)
		return
	}
	prior := inputs[id]
	retained := make(map[string]bool)
	for _, argument := range prior.Arguments {
		for _, premise := range argument.PremiseIDs {
			retained[premise] = true
		}
	}
	for i := range input.Arguments {
		argument := &input.Arguments[i]
		seen := make(map[string]bool, len(argument.PremiseIDs))
		for j, raw := range argument.PremiseIDs {
			premise, ok := parseUUIDOrBadRequest(w, raw, "premise id")
			if !ok {
				return
			}
			key := premise.String()
			if key == id || seen[key] {
				writeError(w, http.StatusBadRequest, "premises must be distinct and cannot include the result")
				return
			}
			if _, found := byID[key]; !found && !retained[key] {
				writeError(w, http.StatusNotFound, "premise not found in project")
				return
			}
			seen[key] = true
			argument.PremiseIDs[j] = key
		}
	}
	if reflect.DeepEqual(prior, input) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if body.BaseRevision != revisions[id] {
		writeError(w, http.StatusConflict, "proof review changed; reload before saving")
		return
	}
	inputs[id] = input
	if proptree.ProofHasCycle(inputs) {
		writeError(w, http.StatusConflict, "proof premises would form a cycle")
		return
	}
	raw, err := json.Marshal(input)
	if err != nil {
		writePropositionError(w, err)
		return
	}
	if err := q.SavePropositionProof(ctx, db.SavePropositionProofParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, NodeID: nodeID, Review: raw,
	}); err != nil {
		writePropositionError(w, err)
		return
	}
	if commitPropositionTx(w, r, tx) {
		h.publishPropositionNode(r, scope, node)
		w.WriteHeader(http.StatusNoContent)
	}
}

func validateProofInput(w http.ResponseWriter, input *proptree.ProofInput) bool {
	switch input.Kind {
	case "claim", "assumption":
		if input.Delivery != "" || (input.Kind != "assumption" && input.IsAssumed) {
			writeError(w, http.StatusBadRequest, "invalid claim or assumption fields")
			return false
		}
	case "manuscript", "audit":
		if len(input.Arguments) != 0 || input.IsAssumed || input.Refutation != "" ||
			(input.Delivery != "todo" && input.Delivery != "running" && input.Delivery != "done") {
			writeError(w, http.StatusBadRequest, "invalid delivery fields")
			return false
		}
	default:
		writeError(w, http.StatusBadRequest, "invalid proof node kind")
		return false
	}
	if len(input.Arguments) > 32 || len(input.Refutation) > 8192 || strings.ContainsRune(input.Refutation, 0) {
		writeError(w, http.StatusBadRequest, "proof review is too large")
		return false
	}
	if input.Arguments == nil {
		input.Arguments = []proptree.Argument{}
	}
	for i := range input.Arguments {
		argument := &input.Arguments[i]
		argument.Title = strings.TrimSpace(argument.Title)
		if len(argument.Title) > 512 || strings.ContainsRune(argument.Title, 0) || len(argument.PremiseIDs) > 128 ||
			(argument.Review != "unchecked" && argument.Review != "gap" && argument.Review != "checked") {
			writeError(w, http.StatusBadRequest, "invalid argument")
			return false
		}
		if argument.PremiseIDs == nil {
			argument.PremiseIDs = []string{}
		}
	}
	return true
}
