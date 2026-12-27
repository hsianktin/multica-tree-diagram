package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/contextpack"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// contextPackEmbedTimeout bounds the embedding call made for the node's
// statement. A slow provider degrades the pack to link-only selection rather
// than delaying the run that is waiting for it.
const contextPackEmbedTimeout = 10 * time.Second

// buildContextPack selects the LEMMA and DEAD_END entries a run on nodeID
// starts with. The node must belong to the project.
func (h *Handler) buildContextPack(ctx context.Context, workspaceID, projectID, nodeID pgtype.UUID, opts contextpack.Options) (protocol.ContextPack, error) {
	rows, err := h.Queries.ListPropositionNodes(ctx, db.ListPropositionNodesParams{WorkspaceID: workspaceID, ProjectID: projectID})
	if err != nil {
		return protocol.ContextPack{}, err
	}
	var node *db.PropositionNode
	nodes := make([]contextpack.Node, 0, len(rows))
	for i := range rows {
		if rows[i].ID == nodeID {
			node = &rows[i]
		}
		nodes = append(nodes, contextpack.Node{ID: uuidToString(rows[i].ID), ParentID: optionalUUIDString(rows[i].ParentNodeID)})
	}
	if node == nil {
		return protocol.ContextPack{}, pgx.ErrNoRows
	}

	embedding := h.contextPackEmbedding(ctx, *node)
	candidates, err := h.Queries.ListConsensusContextCandidates(ctx, db.ListConsensusContextCandidatesParams{
		WorkspaceID: workspaceID, ProjectID: projectID, Embedding: embedding,
	})
	if err != nil {
		return protocol.ContextPack{}, err
	}
	byID := make(map[string]db.ListConsensusContextCandidatesRow, len(candidates))
	entries := make([]contextpack.Entry, 0, len(candidates))
	for _, c := range candidates {
		id := uuidToString(c.ID)
		byID[id] = c
		e := contextpack.Entry{
			ID: id, Type: c.EntityType, Status: c.Status,
			SourceNodeID: optionalUUIDString(c.SourceNodeID), CreatedAtUnixNano: c.CreatedAt.Time.UnixNano(),
		}
		for _, cited := range c.CitedNodeIds {
			e.CitedNodeIDs = append(e.CitedNodeIDs, uuidToString(cited))
		}
		// The query reports -2 when it has no similarity to give.
		if c.Similarity >= -1 {
			s := c.Similarity
			e.Similarity = &s
		}
		entries = append(entries, e)
	}
	lemmas, deadEnds := contextpack.Select(nodes, entries, uuidToString(nodeID), opts)

	pack := protocol.ContextPack{
		ProjectID: uuidToString(projectID), NodeID: uuidToString(nodeID), NodeTitle: node.Title,
		Semantic: embedding.Valid, Lemmas: []protocol.ContextPackEntry{}, DeadEnds: []protocol.ContextPackEntry{},
		EntityIDs: []string{},
	}
	convert := func(s contextpack.Selected) protocol.ContextPackEntry {
		row := byID[s.ID]
		pack.EntityIDs = append(pack.EntityIDs, s.ID)
		return protocol.ContextPackEntry{
			ID: s.ID, Type: s.Type, Title: row.Title, Summary: row.Summary, Status: s.Status,
			SourceNodeID: s.SourceNodeID, Relation: string(s.Relation), Similarity: s.Similarity,
		}
	}
	for _, s := range deadEnds {
		pack.DeadEnds = append(pack.DeadEnds, convert(s))
	}
	for _, s := range lemmas {
		pack.Lemmas = append(pack.Lemmas, convert(s))
	}
	return pack, nil
}

// contextPackEmbedding embeds the node's statement for similarity ranking. It
// fails open: without embeddings the pack still carries every explicitly
// linked and project-wide entry.
func (h *Handler) contextPackEmbedding(ctx context.Context, node db.PropositionNode) pgtype.Text {
	if !h.consensusEmbeddingEnabled() {
		return pgtype.Text{}
	}
	text := strings.TrimSpace(node.Title + "\n\n" + node.Summary)
	if len(text) > 8192 {
		text = text[:8192]
	}
	ctx, cancel := context.WithTimeout(ctx, contextPackEmbedTimeout)
	defer cancel()
	vector, err := h.LLM.Embed(ctx, h.cfg.LLMEmbeddingModel, text, consensusEmbeddingDimensions)
	if err != nil {
		// Provider errors can echo request bodies; log only the fact.
		slog.Warn("context pack: node embedding unavailable; using linked consensus only", "node_id", uuidToString(node.ID))
		return pgtype.Text{}
	}
	encoded, ok := consensusEmbeddingText(vector)
	if !ok {
		return pgtype.Text{}
	}
	return encoded
}

// contextPackOptions reads the optional per-type caps from the query string.
func contextPackOptions(w http.ResponseWriter, r *http.Request) (contextpack.Options, bool) {
	var opts contextpack.Options
	for _, p := range []struct {
		name string
		dst  *int
	}{{"lemma_limit", &opts.LemmaLimit}, {"dead_end_limit", &opts.DeadEndLimit}} {
		raw := r.URL.Query().Get(p.name)
		if raw == "" {
			continue
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > contextpack.MaxLimit {
			writeError(w, http.StatusBadRequest, p.name+" must be an integer from 1 to 20")
			return opts, false
		}
		*p.dst = n
	}
	return opts, true
}

// GetProjectContextPack previews the pack a run on ?node_id= would start with.
func (h *Handler) GetProjectContextPack(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	nodeID, ok := parseUUIDOrBadRequest(w, r.URL.Query().Get("node_id"), "node_id")
	if !ok {
		return
	}
	opts, ok := contextPackOptions(w, r)
	if !ok {
		return
	}
	pack, err := h.buildContextPack(r.Context(), scope.workspaceID, scope.projectID, nodeID, opts)
	if err != nil {
		writePropositionLookupError(w, err, "node not found")
		return
	}
	writeJSON(w, http.StatusOK, pack)
}

// GetTaskContextPack serves the daemon the pack for a node run before it
// launches the agent. The node comes from the task's proposition_node_runs
// link, never from the daemon, so a run cannot ask for another branch's
// context. A task with no node link gets an empty pack.
func (h *Handler) GetTaskContextPack(w http.ResponseWriter, r *http.Request) {
	task, workspaceID, ok := h.requireDaemonTaskAccessWithWorkspace(w, r, chi.URLParam(r, "taskId"))
	if !ok {
		return
	}
	opts, ok := contextPackOptions(w, r)
	if !ok {
		return
	}
	taskID := uuidToString(task.ID)
	empty := protocol.ContextPack{
		TaskID: taskID, Lemmas: []protocol.ContextPackEntry{}, DeadEnds: []protocol.ContextPackEntry{}, EntityIDs: []string{},
	}
	link, err := h.Queries.GetPropositionNodeRunByTask(r.Context(), task.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	if err != nil {
		writePropositionError(w, err)
		return
	}
	if uuidToString(link.WorkspaceID) != workspaceID {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	pack, err := h.buildContextPack(r.Context(), link.WorkspaceID, link.ProjectID, link.NodeID, opts)
	if errors.Is(err, pgx.ErrNoRows) {
		// The node was deleted after the link was made.
		writeJSON(w, http.StatusOK, empty)
		return
	}
	if err != nil {
		writePropositionError(w, err)
		return
	}
	pack.TaskID = taskID
	slog.Info("context pack served", "task_id", taskID, "node_id", pack.NodeID,
		"lemma_count", len(pack.Lemmas), "dead_end_count", len(pack.DeadEnds), "entity_ids", pack.EntityIDs)
	writeJSON(w, http.StatusOK, pack)
}
