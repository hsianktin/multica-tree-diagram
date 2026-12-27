package handler

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/pgvector/pgvector-go"
)

const consensusEmbeddingDimensions = 1536

func writeConsensusError(w http.ResponseWriter, err error) {
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "consensus entity not found")
		return
	}
	slog.Error("consensus operation failed", "error", err)
	writeError(w, http.StatusInternalServerError, "consensus operation failed")
}

func validConsensusType(value string) bool {
	switch value {
	case "ASSUMPTION", "LEMMA", "DEAD_END", "ARTIFACT":
		return true
	}
	return false
}

func validConsensusStatus(value string) bool {
	switch value {
	case "valid", "stale", "refuted", "dead_end":
		return true
	}
	return false
}

func validConsensusEdgeType(value string) bool {
	switch value {
	case "DEPENDS_ON", "DERIVES", "CONTRADICTS":
		return true
	}
	return false
}

// Normalize before storing to keep the cosine calculation in float32 range.
func consensusEmbeddingText(vector []float64) (pgtype.Text, bool) {
	if len(vector) != consensusEmbeddingDimensions {
		return pgtype.Text{}, false
	}
	var squaredNorm float64
	for _, v := range vector {
		if math.IsNaN(v) || math.Abs(v) > math.MaxFloat32 {
			return pgtype.Text{}, false
		}
		squaredNorm += v * v
	}
	if squaredNorm == 0 {
		return pgtype.Text{}, false
	}
	norm := math.Sqrt(squaredNorm)
	unit := make([]float32, len(vector))
	for i, v := range vector {
		unit[i] = float32(v / norm)
	}
	return pgtype.Text{String: pgvector.NewVector(unit).String(), Valid: true}, true
}

func (h *Handler) consensusEmbeddingEnabled() bool {
	return h.cfg.LLMEmbeddingModel != "" && h.LLM != nil && h.LLM.Enabled()
}

func (h *Handler) embedConsensusText(w http.ResponseWriter, r *http.Request, scope propositionScope, input string) (pgtype.Text, bool) {
	if !h.consensusEmbeddingEnabled() {
		writeError(w, http.StatusServiceUnavailable, "text embeddings are not configured")
		return pgtype.Text{}, false
	}
	// Check project visibility before passing any input to the provider. The
	// caller takes the project row lock later, so model latency holds no DB lock.
	project, err := h.Queries.GetProjectInWorkspace(r.Context(), db.GetProjectInWorkspaceParams{
		WorkspaceID: scope.workspaceID, ID: scope.projectID,
	})
	if err != nil {
		writePropositionLookupError(w, err, "project not found")
		return pgtype.Text{}, false
	}
	if !requireResearchMode(w, project.Mode) {
		return pgtype.Text{}, false
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	vector, err := h.LLM.Embed(ctx, h.cfg.LLMEmbeddingModel, input, consensusEmbeddingDimensions)
	if err == nil {
		if encoded, ok := consensusEmbeddingText(vector); ok {
			return encoded, true
		}
	}
	// Upstream errors can contain request bodies and deployment credentials.
	writeError(w, http.StatusBadGateway, "embedding provider did not return a usable vector")
	return pgtype.Text{}, false
}

type consensusNodeLinks struct {
	SourceNodeID *string  `json:"source_node_id"`
	CitedNodeIDs []string `json:"cited_node_ids"`
}

func (input consensusNodeLinks) resolve(w http.ResponseWriter, r *http.Request, q *db.Queries, scope propositionScope) (pgtype.UUID, []pgtype.UUID, bool) {
	var source pgtype.UUID
	if input.SourceNodeID != nil {
		parsed, ok := parseUUIDOrBadRequest(w, *input.SourceNodeID, "source_node_id")
		if !ok {
			return pgtype.UUID{}, nil, false
		}
		source = parsed
	}
	if len(input.CitedNodeIDs) > 256 {
		writeError(w, http.StatusBadRequest, "cited_node_ids may contain at most 256 nodes")
		return pgtype.UUID{}, nil, false
	}

	cited := make([]pgtype.UUID, 0, len(input.CitedNodeIDs))
	seen := make(map[pgtype.UUID]bool, len(input.CitedNodeIDs))
	for _, raw := range input.CitedNodeIDs {
		id, ok := parseUUIDOrBadRequest(w, raw, "cited_node_ids")
		if !ok {
			return pgtype.UUID{}, nil, false
		}
		if seen[id] {
			continue
		}
		cited = append(cited, id)
		seen[id] = true
	}
	nodeIDs := cited
	if source.Valid && !seen[source] {
		nodeIDs = append(nodeIDs, source)
	}
	if len(nodeIDs) > 0 {
		count, err := q.CountConsensusLinkNodes(r.Context(), db.CountConsensusLinkNodesParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, NodeIds: nodeIDs,
		})
		if err != nil {
			writeConsensusError(w, err)
			return pgtype.UUID{}, nil, false
		}
		if count != int64(len(nodeIDs)) {
			writeError(w, http.StatusNotFound, "node not found")
			return pgtype.UUID{}, nil, false
		}
	}
	return source, cited, true
}

func (h *Handler) ListProjectConsensus(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	tx, q, ok := h.beginPropositionTx(w, r, scope, false)
	if !ok {
		return
	}
	ctx := r.Context()
	defer tx.Rollback(ctx)

	entities, err := q.ListConsensusEntities(ctx, db.ListConsensusEntitiesParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID})
	if err != nil {
		writeConsensusError(w, err)
		return
	}
	edges, err := q.ListConsensusEdges(ctx, db.ListConsensusEdgesParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID})
	if err != nil {
		writeConsensusError(w, err)
		return
	}
	if commitPropositionTx(w, r, tx) {
		writeJSON(w, http.StatusOK, struct {
			Entities []db.ListConsensusEntitiesRow `json:"entities"`
			Edges    []db.ConsensusEdge            `json:"edges"`
		}{entities, edges})
	}
}

func (h *Handler) GetProjectConsensusEntity(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "consensusId"), "consensus id")
	if !ok {
		return
	}
	entity, err := h.Queries.GetConsensusEntity(r.Context(), db.GetConsensusEntityParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: id,
	})
	if err != nil {
		writeConsensusError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, entity)
}

func (h *Handler) SaveProjectConsensusEntity(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	id := pgtype.UUID{}
	if r.Method == http.MethodPut {
		id, ok = parseUUIDOrBadRequest(w, chi.URLParam(r, "consensusId"), "consensus id")
		if !ok {
			return
		}
	}
	var input struct {
		consensusNodeLinks
		EntityType string    `json:"entity_type"`
		Title      string    `json:"title"`
		Summary    string    `json:"summary"`
		Embedding  []float64 `json:"embedding"`
	}
	if !decodePropositionBody(w, r, &input) {
		return
	}
	input.Title = strings.TrimSpace(input.Title)
	if !validConsensusType(input.EntityType) {
		writeError(w, http.StatusBadRequest, "invalid entity_type")
		return
	}
	if input.Title == "" || len(input.Title) > 512 || len(input.Summary) > 32<<10 ||
		strings.ContainsRune(input.Title, 0) || strings.ContainsRune(input.Summary, 0) {
		writeError(w, http.StatusBadRequest, "title must be 1–512 bytes and summary at most 32 KiB, without null characters")
		return
	}
	var embedding pgtype.Text
	switch {
	case input.Embedding != nil:
		embedding, ok = consensusEmbeddingText(input.Embedding)
		if !ok {
			writeError(w, http.StatusBadRequest, "embedding must contain 1536 finite numbers and have nonzero norm")
			return
		}
	case h.consensusEmbeddingEnabled():
		embedding, ok = h.embedConsensusText(w, r, scope, input.Title+"\n\n"+input.Summary)
		if !ok {
			return
		}
	}

	tx, q, ok := h.beginPropositionTx(w, r, scope, true)
	if !ok {
		return
	}
	ctx := r.Context()
	defer tx.Rollback(ctx)
	source, cited, ok := input.resolve(w, r, q, scope)
	if !ok {
		return
	}
	status := http.StatusCreated
	if id.Valid {
		count, err := q.UpdateConsensusEntity(ctx, db.UpdateConsensusEntityParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: id,
			EntityType: input.EntityType, Title: input.Title, Summary: input.Summary,
			SourceNodeID: source, CitedNodeIds: cited, Embedding: embedding,
		})
		if !consensusMutationFound(w, err, count, "consensus entity not found") {
			return
		}
		status = http.StatusOK
	} else {
		var err error
		id, err = q.CreateConsensusEntity(ctx, db.CreateConsensusEntityParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID,
			EntityType: input.EntityType, Title: input.Title, Summary: input.Summary,
			SourceNodeID: source, CitedNodeIds: cited, Embedding: embedding,
		})
		if err != nil {
			writeConsensusError(w, err)
			return
		}
	}
	entity, err := q.GetConsensusEntity(ctx, db.GetConsensusEntityParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: id,
	})
	if err != nil {
		writeConsensusError(w, err)
		return
	}
	if commitPropositionTx(w, r, tx) {
		writeJSON(w, status, entity)
	}
}

func (h *Handler) ReplaceProjectConsensusNodeLinks(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "consensusId"), "consensus id")
	if !ok {
		return
	}
	var input consensusNodeLinks
	if !decodePropositionBody(w, r, &input) {
		return
	}
	tx, q, ok := h.beginPropositionTx(w, r, scope, true)
	if !ok {
		return
	}
	ctx := r.Context()
	defer tx.Rollback(ctx)
	source, cited, ok := input.resolve(w, r, q, scope)
	if !ok {
		return
	}
	count, err := q.UpdateConsensusNodeLinks(ctx, db.UpdateConsensusNodeLinksParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: id,
		SourceNodeID: source, CitedNodeIds: cited,
	})
	if consensusMutationFound(w, err, count, "consensus entity not found") && commitPropositionTx(w, r, tx) {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h *Handler) SearchProjectConsensus(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	var input struct {
		Query      string    `json:"query"`
		Embedding  []float64 `json:"embedding"`
		EntityType string    `json:"entity_type"`
		Status     string    `json:"status"`
		Limit      *int32    `json:"limit"`
	}
	if !decodePropositionBody(w, r, &input) {
		return
	}
	limit := int32(20)
	if input.Limit != nil {
		limit = *input.Limit
	}
	if limit < 1 || limit > 100 ||
		(input.EntityType != "" && !validConsensusType(input.EntityType)) ||
		(input.Status != "" && !validConsensusStatus(input.Status)) {
		writeError(w, http.StatusBadRequest, "invalid entity_type, status, or limit (1–100)")
		return
	}
	input.Query = strings.TrimSpace(input.Query)
	if (input.Embedding == nil) == (input.Query == "") ||
		len(input.Query) > 8192 || strings.ContainsRune(input.Query, 0) {
		writeError(w, http.StatusBadRequest, "supply exactly one of embedding or query (at most 8192 bytes)")
		return
	}

	var embedding pgtype.Text
	if input.Embedding != nil {
		embedding, ok = consensusEmbeddingText(input.Embedding)
		if !ok {
			writeError(w, http.StatusBadRequest, "embedding must contain 1536 finite numbers and have nonzero norm")
			return
		}
	} else {
		embedding, ok = h.embedConsensusText(w, r, scope, input.Query)
		if !ok {
			return
		}
	}

	tx, q, ok := h.beginPropositionTx(w, r, scope, false)
	if !ok {
		return
	}
	ctx := r.Context()
	defer tx.Rollback(ctx)
	results, err := q.SearchConsensusEntities(ctx, db.SearchConsensusEntitiesParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, Embedding: embedding.String,
		EntityType: pgtype.Text{String: input.EntityType, Valid: input.EntityType != ""},
		Status:     pgtype.Text{String: input.Status, Valid: input.Status != ""}, ResultLimit: limit,
	})
	if err != nil {
		writeConsensusError(w, err)
		return
	}
	if commitPropositionTx(w, r, tx) {
		writeJSON(w, http.StatusOK, results)
	}
}

func (h *Handler) CreateProjectConsensusEdge(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	var input struct {
		FromEntityID string `json:"from_entity_id"`
		ToEntityID   string `json:"to_entity_id"`
		EdgeType     string `json:"edge_type"`
	}
	if !decodePropositionBody(w, r, &input) {
		return
	}
	from, ok := parseUUIDOrBadRequest(w, input.FromEntityID, "from_entity_id")
	if !ok {
		return
	}
	to, ok := parseUUIDOrBadRequest(w, input.ToEntityID, "to_entity_id")
	if !ok {
		return
	}
	if from == to || !validConsensusEdgeType(input.EdgeType) {
		writeError(w, http.StatusBadRequest, "edge requires distinct entities and a valid edge_type")
		return
	}

	tx, q, ok := h.beginPropositionTx(w, r, scope, true)
	if !ok {
		return
	}
	ctx := r.Context()
	defer tx.Rollback(ctx)
	for _, id := range []pgtype.UUID{from, to} {
		_, err := q.GetConsensusEntity(ctx, db.GetConsensusEntityParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: id,
		})
		if err != nil {
			writeConsensusError(w, err)
			return
		}
	}
	edge, err := q.CreateConsensusEdge(ctx, db.CreateConsensusEdgeParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID,
		FromEntityID: from, ToEntityID: to, EdgeType: input.EdgeType,
	})
	if err != nil {
		writeConsensusError(w, err)
		return
	}
	if commitPropositionTx(w, r, tx) {
		writeJSON(w, http.StatusCreated, edge)
	}
}

func (h *Handler) RefuteProjectConsensusAssumption(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "consensusId"), "consensus id")
	if !ok {
		return
	}
	tx, q, ok := h.beginPropositionTx(w, r, scope, true)
	if !ok {
		return
	}
	ctx := r.Context()
	defer tx.Rollback(ctx)
	entity, err := q.GetConsensusEntity(ctx, db.GetConsensusEntityParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: id,
	})
	if err != nil {
		writeConsensusError(w, err)
		return
	}
	if entity.EntityType != "ASSUMPTION" {
		writeError(w, http.StatusConflict, "only an assumption can be refuted")
		return
	}
	if _, err := q.RefuteConsensusAssumption(ctx, db.RefuteConsensusAssumptionParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: id,
	}); err != nil {
		writeConsensusError(w, err)
		return
	}
	cascade, err := q.CascadeConsensusStale(ctx, db.CascadeConsensusStaleParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ToEntityID: id,
	})
	if err != nil {
		writeConsensusError(w, err)
		return
	}
	if !commitPropositionTx(w, r, tx) {
		return
	}

	workspaceID := uuidToString(scope.workspaceID)
	actorType, actorID := h.resolveActor(r, scope.userID, workspaceID)
	staleEntityIDs := make([]string, 0, len(cascade.StaleEntityIds))
	for _, entityID := range cascade.StaleEntityIds {
		staleEntityIDs = append(staleEntityIDs, uuidToString(entityID))
	}
	staleNodeIDs := make([]string, 0, len(cascade.StaleNodeIds))
	for _, nodeID := range cascade.StaleNodeIds {
		staleNodeID := uuidToString(nodeID)
		staleNodeIDs = append(staleNodeIDs, staleNodeID)
		h.publish(protocol.EventTreeNodeUpdated, workspaceID, actorType, actorID, map[string]any{
			"project_id": scope.projectID, "node_id": nodeID, "status": "stale",
		})
	}
	h.publish(protocol.EventConsensusStaleCascaded, workspaceID, actorType, actorID, map[string]any{
		"project_id": scope.projectID, "root_assumption_id": id,
		"stale_entity_ids": staleEntityIDs, "stale_node_ids": staleNodeIDs,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"root_assumption_id": uuidToString(id),
		"stale_entity_ids":   staleEntityIDs, "stale_node_ids": staleNodeIDs,
	})
}

func (h *Handler) DeleteProjectConsensusEntity(w http.ResponseWriter, r *http.Request) {
	h.deleteProjectConsensusRecord(w, r, false)
}

func (h *Handler) DeleteProjectConsensusEdge(w http.ResponseWriter, r *http.Request) {
	h.deleteProjectConsensusRecord(w, r, true)
}

func (h *Handler) deleteProjectConsensusRecord(w http.ResponseWriter, r *http.Request, edge bool) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "consensusId"), "consensus record id")
	if !ok {
		return
	}
	tx, q, ok := h.beginPropositionTx(w, r, scope, true)
	if !ok {
		return
	}
	ctx := r.Context()
	defer tx.Rollback(ctx)
	var count int64
	var err error
	missing := "consensus entity not found"
	if edge {
		missing = "consensus edge not found"
		count, err = q.DeleteConsensusEdge(ctx, db.DeleteConsensusEdgeParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: id})
	} else {
		count, err = q.DeleteConsensusEntity(ctx, db.DeleteConsensusEntityParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: id})
	}
	if consensusMutationFound(w, err, count, missing) && commitPropositionTx(w, r, tx) {
		w.WriteHeader(http.StatusNoContent)
	}
}

func consensusMutationFound(w http.ResponseWriter, err error, count int64, missing string) bool {
	if err != nil {
		writeConsensusError(w, err)
		return false
	}
	if count == 0 {
		writeError(w, http.StatusNotFound, missing)
		return false
	}
	return true
}
