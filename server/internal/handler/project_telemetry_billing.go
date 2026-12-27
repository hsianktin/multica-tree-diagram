package handler

import (
	"math"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type billingTokenCounts struct {
	Input     int64 `json:"input_tokens"`
	Output    int64 `json:"output_tokens"`
	Cached    int64 `json:"cached_input_tokens"`
	Inference int64 `json:"inference_tokens"`
}

func (t *billingTokenCounts) add(other billingTokenCounts) {
	t.Input += other.Input
	t.Output += other.Output
	t.Cached += other.Cached
	t.Inference += other.Inference
}

func (t billingTokenCounts) total() int64 { return t.Input + t.Cached + t.Output }

type billingUsage struct {
	Tokens      billingTokenCounts            `json:"tokens"`
	BySource    map[string]billingTokenCounts `json:"by_source,omitempty"`
	WallMs      int64                         `json:"wall_ms"`
	QueueKeyMs  int64                         `json:"queue_key_ms"`
	EffectiveMs int64                         `json:"effective_ms"`
}

func (u *billingUsage) add(other billingUsage) {
	u.Tokens.add(other.Tokens)
	u.WallMs += other.WallMs
	u.QueueKeyMs += other.QueueKeyMs
	u.EffectiveMs += other.EffectiveMs
	if len(other.BySource) > 0 && u.BySource == nil {
		u.BySource = make(map[string]billingTokenCounts)
	}
	for source, counts := range other.BySource {
		sum := u.BySource[source]
		sum.add(counts)
		u.BySource[source] = sum
	}
}

type billingPruning struct {
	ReleasedSlots        int64  `json:"released_slots"`
	EstimatedSavedTokens *int64 `json:"estimated_saved_tokens"`
}

func (p *billingPruning) add(other billingPruning) {
	p.ReleasedSlots += other.ReleasedSlots
	if other.EstimatedSavedTokens != nil {
		sum := *other.EstimatedSavedTokens
		if p.EstimatedSavedTokens != nil {
			sum += *p.EstimatedSavedTokens
		}
		p.EstimatedSavedTokens = &sum
	}
}

type billingBranch struct {
	NodeID              string         `json:"node_id"`
	ParentID            *string        `json:"parent_id"`
	Title               string         `json:"title"`
	Status              string         `json:"status"`
	Depth               int            `json:"depth"`
	Descendants         int            `json:"descendant_count"`
	Direct              billingUsage   `json:"direct"`
	Subtree             billingUsage   `json:"subtree"`
	Pruning             billingPruning `json:"pruning"`
	HighSpendNoProgress bool           `json:"high_spend_no_progress"`
	AbnormalKeyWait     bool           `json:"abnormal_key_wait"`
}

type billingHealth struct {
	OccupiedSlots   int64    `json:"occupied_slots"`
	Tokens24h       int64    `json:"tokens_24h"`
	QueueKeyShare   *float64 `json:"queue_key_share"`
	PrefixCacheRate *float64 `json:"prefix_cache_hit_rate"`
}

type projectTelemetryBillingResponse struct {
	WorkspaceID string          `json:"workspace_id"`
	ProjectID   string          `json:"project_id"`
	Since       time.Time       `json:"since"`
	Until       time.Time       `json:"until"`
	Health      billingHealth   `json:"health"`
	Total       billingUsage    `json:"total"`
	Unlinked    billingUsage    `json:"unlinked"`
	Branches    []billingBranch `json:"branches"`
}

func billingRate(numerator, denominator int64) *float64 {
	if denominator == 0 {
		return nil
	}
	rate := float64(numerator) / float64(denominator)
	return &rate
}

func (h *Handler) GetProjectTelemetryBilling(w http.ResponseWriter, r *http.Request) {
	scope, _, ok := h.loadProjectScope(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writePropositionError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	q := h.Queries.WithTx(tx)
	// Serialize with mode updates before deciding whether to include branch details.
	mode, err := q.LockProjectForTreeRead(ctx, db.LockProjectForTreeReadParams{
		WorkspaceID: scope.workspaceID, ID: scope.projectID,
	})
	if err != nil {
		writePropositionLookupError(w, err, "project not found")
		return
	}

	until := time.Now().UTC()
	since := until.Add(-24 * time.Hour)
	start := pgtype.Timestamptz{Time: since, Valid: true}
	end := pgtype.Timestamptz{Time: until, Valid: true}
	nodes, err := q.ListPropositionNodes(ctx, db.ListPropositionNodesParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID,
	})
	if err != nil {
		writePropositionError(w, err)
		return
	}
	rows, err := q.AggregateProjectTelemetryBilling(ctx, db.AggregateProjectTelemetryBillingParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, Since: start, Until: end,
	})
	if err != nil {
		writePropositionError(w, err)
		return
	}
	slots, err := q.CountProjectTelemetryOccupiedSlots(ctx, db.CountProjectTelemetryOccupiedSlotsParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID,
	})
	if err != nil {
		writePropositionError(w, err)
		return
	}
	pruned := make(map[pgtype.UUID]int64)
	if mode == "research" {
		released, err := q.CountProjectTelemetryPruneReleasedSlots(ctx, db.CountProjectTelemetryPruneReleasedSlotsParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, Since: start, Until: end,
			FailureReason: pgtype.Text{String: propositionPruneFailureReason, Valid: true},
		})
		if err != nil {
			writePropositionError(w, err)
			return
		}
		for _, row := range released {
			pruned[row.NodeID] = row.ReleasedSlots
		}
	}
	if !commitPropositionTx(w, r, tx) {
		return
	}

	resp := projectTelemetryBillingResponse{
		WorkspaceID: uuidToString(scope.workspaceID), ProjectID: uuidToString(scope.projectID),
		Since: since, Until: until, Branches: []billingBranch{},
	}
	direct := make(map[pgtype.UUID]billingUsage, len(nodes))
	knownNodes := make(map[pgtype.UUID]bool, len(nodes))
	for _, node := range nodes {
		knownNodes[node.ID] = true
	}
	for _, row := range rows {
		tokens := billingTokenCounts{row.InputTokens, row.OutputTokens, row.CachedInputTokens, row.InferenceTokens}
		part := billingUsage{Tokens: tokens, WallMs: row.WallMs, QueueKeyMs: row.QueueKeyMs, EffectiveMs: row.EffectiveMs}
		if tokens != (billingTokenCounts{}) {
			source := row.TokenSource
			if source == "" {
				source = "unattributed"
			}
			part.BySource = map[string]billingTokenCounts{source: tokens}
		}
		resp.Total.add(part)
		if !knownNodes[row.NodeID] {
			resp.Unlinked.add(part)
			continue
		}
		if mode == "research" {
			sum := direct[row.NodeID]
			sum.add(part)
			direct[row.NodeID] = sum
		}
	}
	resp.Health = billingHealth{
		OccupiedSlots:   slots,
		Tokens24h:       resp.Total.Tokens.total(),
		QueueKeyShare:   billingRate(resp.Total.QueueKeyMs, resp.Total.WallMs),
		PrefixCacheRate: billingRate(resp.Total.Tokens.Cached, resp.Total.Tokens.Inference),
	}

	if mode == "research" {
		resp.Branches = rollupBillingBranches(nodes, direct, pruned, knownNodes, since)
	}
	writeJSON(w, http.StatusOK, resp)
}

func rollupBillingBranches(nodes []db.PropositionNode, direct map[pgtype.UUID]billingUsage, released map[pgtype.UUID]int64, known map[pgtype.UUID]bool, since time.Time) []billingBranch {
	children := make(map[pgtype.UUID][]db.PropositionNode)
	var roots []db.PropositionNode
	for _, node := range nodes {
		if !known[node.ParentNodeID] {
			roots = append(roots, node)
		} else {
			children[node.ParentNodeID] = append(children[node.ParentNodeID], node)
		}
	}
	rows := make([]billingBranch, 0, len(nodes))
	seen := make(map[pgtype.UUID]bool, len(nodes))
	var visit func(db.PropositionNode, *string, int) (int, bool)
	visit = func(node db.PropositionNode, parent *string, depth int) (int, bool) {
		seen[node.ID] = true
		id := uuidToString(node.ID)
		own := direct[node.ID]
		index := len(rows)
		rows = append(rows, billingBranch{
			NodeID: id, ParentID: parent, Title: node.Title, Status: node.Status, Depth: depth,
			Direct: own,
		})
		subtree := billingUsage{}
		subtree.add(own)
		pruning := billingPruning{ReleasedSlots: released[node.ID]}
		// A linear projection from completed steps needs observable work and
		// progress, and the node's lifetime must fit inside the billing window.
		// With no baseline the estimate is unavailable.
		if node.Status == "pruned" && pruning.ReleasedSlots > 0 && node.CreatedAt.Valid &&
			!node.CreatedAt.Time.Before(since) && node.ProgressDone > 0 &&
			node.ProgressDone < node.ProgressTotal && own.Tokens.total() > 0 {
			remaining := float64(node.ProgressTotal-node.ProgressDone) / float64(node.ProgressDone)
			estimate := math.Round(float64(own.Tokens.total()) * remaining)
			if estimate < math.Exp2(63) {
				value := int64(estimate)
				pruning.EstimatedSavedTokens = &value
			}
		}
		progress := node.ProgressDone > 0 || node.Status == "proved" || node.Status == "refuted"
		descendants := 0
		for _, child := range children[node.ID] {
			if seen[child.ID] {
				continue
			}
			childIndex, childProgress := visit(child, &id, depth+1)
			childRow := rows[childIndex]
			descendants += childRow.Descendants + 1
			subtree.add(childRow.Subtree)
			pruning.add(childRow.Pruning)
			progress = progress || childProgress
		}
		row := &rows[index]
		row.Descendants = descendants
		row.Subtree = subtree
		row.Pruning = pruning
		// Require an absolute signal before flagging a branch. Wall time is
		// accumulated per run so concurrent runs each contribute their own
		// time. A duplicate parallel tool lifetime contributes none.
		row.HighSpendNoProgress = subtree.Tokens.total() >= 100_000 && !progress
		row.AbnormalKeyWait = subtree.QueueKeyMs >= time.Minute.Milliseconds() &&
			subtree.QueueKeyMs >= subtree.WallMs-subtree.QueueKeyMs
		return index, progress
	}
	for _, root := range roots {
		visit(root, nil, 0)
	}
	// A broken historical parent cycle still has attributable usage. Display
	// each affected node once without following a cycle in the billing view.
	for _, node := range nodes {
		if !seen[node.ID] {
			visit(node, nil, 0)
		}
	}
	return rows
}
