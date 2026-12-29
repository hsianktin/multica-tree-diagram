package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/proptree"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/workspacefeatures"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type propositionScope struct {
	workspaceID                    pgtype.UUID
	projectID                      pgtype.UUID
	userID                         string
	managerAgentID, managerIssueID pgtype.UUID
	defaultNodeManagerAgentID      pgtype.UUID
}

func (h *Handler) propositionScope(w http.ResponseWriter, r *http.Request) (propositionScope, bool) {
	scope, mode, ok := h.loadProjectScope(w, r)
	return scope, ok && requireResearchMode(w, mode)
}

func (h *Handler) loadProjectScope(w http.ResponseWriter, r *http.Request) (propositionScope, string, bool) {
	projectID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "project id")
	if !ok {
		return propositionScope{}, "", false
	}
	workspaceID := h.resolveWorkspaceID(r)
	member, ok := h.requireWorkspaceMember(w, r, workspaceID, "project not found")
	if !ok {
		return propositionScope{}, "", false
	}
	project, err := h.Queries.GetProjectInWorkspace(r.Context(), db.GetProjectInWorkspaceParams{
		WorkspaceID: member.WorkspaceID, ID: projectID,
	})
	if err != nil {
		writePropositionLookupError(w, err, "project not found")
		return propositionScope{}, "", false
	}
	return propositionScope{
		projectID: projectID, workspaceID: member.WorkspaceID, userID: uuidToString(member.UserID),
		managerAgentID: project.ManagerAgentID, managerIssueID: project.ManagerIssueID,
		defaultNodeManagerAgentID: project.DefaultNodeManagerAgentID,
	}, project.Mode, true
}

func (h *Handler) beginPropositionTx(w http.ResponseWriter, r *http.Request, scope propositionScope, write bool) (pgx.Tx, *db.Queries, bool) {
	return h.beginProjectModeTx(w, r, scope, write, "research")
}

func (h *Handler) beginProjectModeTx(w http.ResponseWriter, r *http.Request, scope propositionScope, write bool, expectedMode string) (pgx.Tx, *db.Queries, bool) {
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writePropositionError(w, err)
		return nil, nil, false
	}
	q := h.Queries.WithTx(tx)
	var mode string
	if write {
		// Task ownership and intervention rows take a workspace lock on insert.
		// Follow workspace teardown's workspace-before-project lock order.
		if _, err = q.LockWorkspaceForChatSessionCreate(ctx, scope.workspaceID); err != nil {
			_ = tx.Rollback(ctx)
			writePropositionLookupError(w, err, "workspace not found")
			return nil, nil, false
		}
		mode, err = q.LockProjectForTreeWrite(ctx, db.LockProjectForTreeWriteParams{WorkspaceID: scope.workspaceID, ID: scope.projectID})
	} else {
		mode, err = q.LockProjectForTreeRead(ctx, db.LockProjectForTreeReadParams{WorkspaceID: scope.workspaceID, ID: scope.projectID})
	}
	if err != nil {
		_ = tx.Rollback(ctx)
		writePropositionLookupError(w, err, "project not found")
		return nil, nil, false
	}
	if mode != expectedMode {
		_ = tx.Rollback(ctx)
		if expectedMode == "research" {
			requireResearchMode(w, mode)
		} else {
			writeError(w, http.StatusConflict, "project must be in Development mode")
		}
		return nil, nil, false
	}
	return tx, q, true
}

func requireResearchMode(w http.ResponseWriter, mode string) bool {
	if mode == "research" {
		return true
	}
	writeError(w, http.StatusConflict, "project must be in Research mode")
	return false
}

func writePropositionError(w http.ResponseWriter, err error) {
	slog.Error("proposition tree operation failed", "error", err)
	writeError(w, http.StatusInternalServerError, "proposition tree operation failed")
}

func writePropositionLookupError(w http.ResponseWriter, err error, message string) {
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, message)
		return
	}
	writePropositionError(w, err)
}

func commitPropositionTx(w http.ResponseWriter, r *http.Request, tx pgx.Tx) bool {
	if err := tx.Commit(r.Context()); err != nil {
		writePropositionError(w, err)
		return false
	}
	return true
}

func decodePropositionBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
}

// propositionTreeResponse is the tree with its live Active Front, critical
// path and step totals: the initial snapshot tree.front.updated then updates.
type propositionTreeResponse struct {
	Proofs        map[string]propositionProof       `json:"proofs"`
	References    []db.ListPropositionReferencesRow `json:"references"`
	IssueActivity []researchActivity                `json:"issue_activity"`
	// NodeStates is the current work state of each open node by node id. The
	// node's own status stays "running" until its verdict, working or not.
	NodeStates map[string]string    `json:"node_states"`
	Nodes      []db.PropositionNode `json:"nodes"`
	Gates      []db.LogicGate       `json:"gates"`
	// Redirects lists node ids retired by a merge or demotion. resolved_id is
	// the live node an old link should open (null when none remains).
	Redirects []db.ListPropositionNodeRedirectsRow `json:"redirects"`
	proptree.FrontSnapshot
}

func (h *Handler) GetPropositionTree(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	member, err := h.getWorkspaceMember(ctx, scope.userID, scope.workspaceID.String())
	if err != nil {
		writePropositionError(w, err)
		return
	}
	allowed, ok := h.accessibleAgentIDs(ctx, scope.workspaceID.String(), "member", scope.userID, member.Role)
	if !ok {
		writeError(w, http.StatusInternalServerError, "cannot resolve resource wait access")
		return
	}
	var taskScope db.AgentTaskQueue
	if r.Header.Get("X-Actor-Source") == "task_token" {
		_, _, taskScope, ok = h.eventActor(w, r)
		if !ok {
			return
		}
	}
	tx, q, ok := h.beginPropositionTx(w, r, scope, false)
	if !ok {
		return
	}
	defer tx.Rollback(ctx)
	nodes, err := q.ListPropositionNodes(ctx, db.ListPropositionNodesParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID})
	if err != nil {
		writePropositionError(w, err)
		return
	}
	gates, err := q.ListLogicGates(ctx, db.ListLogicGatesParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID})
	if err != nil {
		writePropositionError(w, err)
		return
	}
	// Computed from the same locked read as nodes and gates, so the Front is
	// always consistent with the tree it is returned with. The stored
	// is_active_front/is_critical flags can trail it by one recompute.
	front, err := h.PropositionFront.SnapshotWithJobs(ctx, q, scope.workspaceID, scope.projectID, h.computeStore().frontJobs(scope.workspaceID.String()))
	if err != nil {
		writePropositionError(w, err)
		return
	}
	activity, err := h.researchActivity(ctx, q, tx, scope, pgtype.UUID{}, allowed)
	if err != nil {
		writePropositionError(w, err)
		return
	}
	redirects, err := q.ListPropositionNodeRedirects(ctx, db.ListPropositionNodeRedirectsParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID})
	if err != nil {
		writePropositionError(w, err)
		return
	}
	references, err := q.ListPropositionReferences(ctx, db.ListPropositionReferencesParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID})
	if err != nil {
		writePropositionError(w, err)
		return
	}
	inputs, revisions, err := loadPropositionProofs(ctx, q, scope)
	if err != nil {
		writePropositionError(w, err)
		return
	}
	proofs := make(map[string]propositionProof, len(inputs))
	for id, result := range proptree.EvaluateProofs(inputs) {
		proofs[id] = propositionProof{ProofResult: result, Revision: revisions[id]}
	}
	if !commitPropositionTx(w, r, tx) {
		return
	}
	states := researchNodeStates(nodes, activity, front)
	if taskScope.ID.Valid {
		// Project managers still need the aggregate work state. A task token
		// cannot use the tree to read another conversation's subscription IDs.
		for i := range activity {
			visible := activity[i].ResourceWaits[:0]
			for _, wait := range activity[i].ResourceWaits {
				if wait.AgentID == uuidToString(taskScope.AgentID) && wait.IssueID == uuidToString(taskScope.IssueID) &&
					wait.ChatSessionID == uuidToString(taskScope.ChatSessionID) {
					visible = append(visible, wait)
				}
			}
			activity[i].ResourceWaits = visible
		}
	}
	writeJSON(w, http.StatusOK, propositionTreeResponse{Proofs: proofs, IssueActivity: activity, NodeStates: states, Nodes: nodes, Gates: gates, Redirects: redirects, References: references, FrontSnapshot: front})
}

type propositionNodeInput struct {
	Title        string `json:"title"`
	Summary      string `json:"summary"`
	RelationType string `json:"relation_type"`
	IssueID      string `json:"issue_id"`
}

func lockPropositionIssue(w http.ResponseWriter, ctx context.Context, q *db.Queries, scope propositionScope, id pgtype.UUID) (db.Issue, bool) {
	// Serialize direct binding changes with issue moves and deletion.
	issue, err := q.LockIssueForDescriptionUpdate(ctx, db.LockIssueForDescriptionUpdateParams{ID: id, WorkspaceID: scope.workspaceID})
	if err != nil {
		writePropositionLookupError(w, err, "issue not found in project")
		return db.Issue{}, false
	}
	if issue.ProjectID != scope.projectID {
		writeError(w, http.StatusNotFound, "issue not found in project")
		return db.Issue{}, false
	}
	_, err = q.GetProjectByManagerIssue(ctx, db.GetProjectByManagerIssueParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ManagerIssueID: issue.ID,
	})
	if err == nil {
		writeError(w, http.StatusConflict, "the main agent issue cannot be linked to a node")
		return db.Issue{}, false
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		writePropositionError(w, err)
		return db.Issue{}, false
	}
	return issue, true
}

func (h *Handler) CreatePropositionNode(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	var input propositionNodeInput
	if !decodePropositionBody(w, r, &input) {
		return
	}
	input.Title = strings.TrimSpace(input.Title)
	if input.Title == "" || len(input.Title) > 512 || len(input.Summary) > 32<<10 ||
		strings.ContainsRune(input.Title, 0) || strings.ContainsRune(input.Summary, 0) {
		writeError(w, http.StatusBadRequest, "title must be 1–512 bytes and summary at most 32 KiB, without null characters")
		return
	}

	parentParam := chi.URLParam(r, "nodeId")
	var parentID pgtype.UUID
	if parentParam == "" {
		if input.RelationType != "" && input.RelationType != "ROOT" {
			writeError(w, http.StatusBadRequest, "root node relation must be ROOT")
			return
		}
	} else {
		parentID, ok = parseUUIDOrBadRequest(w, parentParam, "parent node id")
		if !ok {
			return
		}
		if input.RelationType == "" {
			input.RelationType = proptree.GateSubset
		}
		switch input.RelationType {
		case proptree.GateAnd, proptree.GateOr, proptree.GateSubset, proptree.GateRefutation:
		default:
			writeError(w, http.StatusBadRequest, "branch relation must be AND, OR, SUBSET, or REFUTATION")
			return
		}
	}

	tx, q, ok := h.beginPropositionTx(w, r, scope, true)
	if !ok {
		return
	}
	ctx := r.Context()
	defer tx.Rollback(ctx)
	var issueID pgtype.UUID
	if input.IssueID != "" {
		id, valid := parseUUIDOrBadRequest(w, input.IssueID, "issue id")
		if !valid {
			return
		}
		issue, valid := lockPropositionIssue(w, ctx, q, scope, id)
		if !valid {
			return
		}
		issueID = issue.ID
	}
	var node db.PropositionNode
	var gate *db.LogicGate
	var gateChanged bool
	var err error
	if parentID.Valid {
		var parent db.PropositionNode
		parent, err = q.GetPropositionNode(ctx, db.GetPropositionNodeParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: parentID})
		if err != nil {
			writePropositionLookupError(w, err, "parent node not found")
			return
		}
		if !h.requireNodeCreator(w, r, q, scope, &parent) {
			return
		}
		// A settled root accepts new independent follow-ups.
		if !parent.ParentNodeID.Valid && proptree.IsConclusion(parent.Status) {
			if input.RelationType != proptree.GateSubset {
				writeError(w, http.StatusConflict, "root already concluded; use SUBSET for an independent follow-up")
				return
			}
		} else if !proptree.IsOpen(parent.Status) {
			writeError(w, http.StatusConflict, "parent node is no longer open; branch from an open node or add a SUBSET to the root")
			return
		}
		row, gateErr := q.GetLogicGateForBranch(ctx, db.GetLogicGateForBranchParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ParentNodeID: parentID, GateType: input.RelationType,
		})
		if errors.Is(gateErr, pgx.ErrNoRows) {
			row, gateErr = q.CreateLogicGate(ctx, db.CreateLogicGateParams{
				WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ParentNodeID: parentID, GateType: input.RelationType,
			})
		}
		if gateErr != nil {
			writePropositionError(w, gateErr)
			return
		}
		// Read the gate's current members under the tree write lock: the new
		// branch is judged against them, and the gate's stored status is
		// re-derived with the branch included before the lock is released.
		siblings, listErr := q.ListPropositionNodes(ctx, db.ListPropositionNodesParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID})
		if listErr != nil {
			writePropositionError(w, listErr)
			return
		}
		var members []string
		for _, n := range siblings {
			if n.GateID == row.ID {
				members = append(members, n.Status)
			}
		}
		if !proptree.AcceptsBranch(row.GateType, members) {
			writeError(w, http.StatusConflict, "this AND route has already failed; a new branch cannot revive it")
			return
		}
		node, err = q.CreatePropositionBranch(ctx, db.CreatePropositionBranchParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ParentNodeID: parentID, GateID: row.ID,
			Title: input.Title, Summary: input.Summary, RelationType: input.RelationType, IssueID: issueID,
		})
		if err == nil {
			// A fresh alternative reopens a refuted OR or REFUTATION gate.
			if status := proptree.GateStatus(row.GateType, append(members, node.Status)); status != row.Status {
				row, err = q.UpdateLogicGateStatus(ctx, db.UpdateLogicGateStatusParams{
					WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: row.ID, Status: status,
				})
				gateChanged = err == nil
			}
		}
		gate = &row
	} else {
		if !h.requireNodeCreator(w, r, q, scope, nil) {
			return
		}
		node, err = q.ConfigureDefaultPropositionRoot(ctx, db.ConfigureDefaultPropositionRootParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, Title: input.Title, Summary: input.Summary, IssueID: issueID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			node, err = q.CreatePropositionRoot(ctx, db.CreatePropositionRootParams{
				WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, Title: input.Title, Summary: input.Summary, IssueID: issueID,
			})
		}
	}
	if err != nil {
		var constraint *pgconn.PgError
		if errors.As(err, &constraint) && constraint.ConstraintName == "idx_proposition_nodes_issue" {
			writeError(w, http.StatusConflict, "issue is already linked to a proposition node")
			return
		}
		writePropositionError(w, err)
		return
	}
	if !commitPropositionTx(w, r, tx) {
		return
	}
	h.publishPropositionNode(r, scope, node)
	if gateChanged {
		workspaceID := uuidToString(scope.workspaceID)
		actorType, actorID := h.resolveActor(r, scope.userID, workspaceID)
		h.publish(protocol.EventTreeGateEvaluated, workspaceID, actorType, actorID, map[string]any{
			"project_id":       uuidToString(scope.projectID),
			"gate_id":          uuidToString(gate.ID),
			"gate_status":      gate.Status,
			"propagated_nodes": []string{},
			"pruned_node_ids":  []string{},
		})
	}
	writeJSON(w, http.StatusCreated, struct {
		Node db.PropositionNode `json:"node"`
		Gate *db.LogicGate      `json:"gate"`
	}{Node: node, Gate: gate})
}

// UpdatePropositionSummary edits the node independently of its backing issue.
// Compare the source text under the tree lock so unrelated progress updates
// do not invalidate a draft, and retrying a committed save is harmless.
func (h *Handler) UpdatePropositionSummary(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "nodeId"), "node id")
	if !ok {
		return
	}
	var input struct {
		Summary *string `json:"summary"`
		Base    *string `json:"summary_base"`
	}
	if !decodePropositionBody(w, r, &input) {
		return
	}
	if input.Base == nil || input.Summary == nil || len(*input.Summary) > 32<<10 || strings.ContainsRune(*input.Summary, 0) {
		writeError(w, http.StatusBadRequest, "summary_base and summary required, summary must be at most 32 KiB without null characters")
		return
	}
	tx, q, ok := h.beginPropositionTx(w, r, scope, true)
	if !ok {
		return
	}
	ctx := r.Context()
	defer tx.Rollback(ctx)
	node, err := q.GetPropositionNode(ctx, db.GetPropositionNodeParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: id})
	if err != nil {
		writePropositionLookupError(w, err, "node not found")
		return
	}
	if node.Summary != *input.Summary {
		if node.Summary != *input.Base {
			writeError(w, http.StatusConflict, "node summary changed")
			return
		}
		node, err = q.UpdatePropositionSummary(ctx, db.UpdatePropositionSummaryParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: node.ID, Summary: *input.Summary})
		if err != nil {
			writePropositionError(w, err)
			return
		}
	}
	if !commitPropositionTx(w, r, tx) {
		return
	}
	h.publishPropositionNode(r, scope, node)
	writeJSON(w, http.StatusOK, node)
}

func (h *Handler) publishPropositionNode(r *http.Request, scope propositionScope, node db.PropositionNode) {
	workspaceID := uuidToString(scope.workspaceID)
	actorType, actorID := h.resolveActor(r, scope.userID, workspaceID)
	h.publish(protocol.EventTreeNodeUpdated, workspaceID, actorType, actorID, map[string]any{
		"project_id": node.ProjectID, "node_id": node.ID, "status": node.Status,
		"progress_done": node.ProgressDone, "progress_total": node.ProgressTotal,
		"wait_tag": node.WaitTag, "last_active_at": node.LastActiveAt,
	})
}

type propositionMessageResponse struct {
	db.NodeMessage
	Attachments     []AttachmentResponse `json:"attachments,omitempty"`
	ManagerDelivery string               `json:"manager_delivery,omitempty"`
}

func (h *Handler) propositionMessageResponses(r *http.Request, q *db.Queries, scope propositionScope, messages []db.NodeMessage) ([]propositionMessageResponse, error) {
	rows := make([]propositionMessageResponse, len(messages))
	if len(messages) == 0 {
		return rows, nil
	}
	ids := make([]pgtype.UUID, len(messages))
	index := make(map[pgtype.UUID]int, len(messages))
	for i, message := range messages {
		rows[i].NodeMessage = message
		ids[i] = message.ID
		index[message.ID] = i
	}
	attachments, err := q.ListResearchMessageAttachments(r.Context(), db.ListResearchMessageAttachmentsParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, MessageIds: ids,
	})
	if err != nil {
		return nil, err
	}
	for _, att := range attachments {
		i := index[att.NodeMessageID]
		rows[i].Attachments = append(rows[i].Attachments, h.attachmentToResponse(att, attachmentURLModeFromRequest(r)))
	}
	return rows, nil
}

type propositionMessagesPage struct {
	Messages   []propositionMessageResponse `json:"messages"`
	NextCursor string                       `json:"next_cursor,omitempty"`
	Floor      *historyPosition             `json:"history_floor,omitempty"`
}

func (h *Handler) ListPropositionMessages(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	nodeID, ok := parsePropositionMessageNode(w, r.URL.Query().Get("node_id"))
	if !ok {
		return
	}
	tx, q, ok := h.beginPropositionTx(w, r, scope, false)
	if !ok {
		return
	}
	ctx := r.Context()
	defer tx.Rollback(ctx)
	if !checkPropositionMessageNode(w, r, q, scope, nodeID) {
		return
	}
	params := r.URL.Query()
	if params.Has("limit") || params.Has("before") || params.Has("from") {
		h.listPropositionMessagesPage(w, r, tx, q, scope, nodeID)
		return
	}
	messages, err := q.ListNodeMessages(ctx, db.ListNodeMessagesParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, NodeID: nodeID})
	if err != nil {
		writePropositionError(w, err)
		return
	}
	rows, err := h.propositionMessageResponses(r, q, scope, messages)
	if err != nil {
		writePropositionError(w, err)
		return
	}
	if commitPropositionTx(w, r, tx) {
		writeJSON(w, http.StatusOK, rows)
	}
}

func (h *Handler) listPropositionMessagesPage(w http.ResponseWriter, r *http.Request, tx pgx.Tx, q *db.Queries, scope propositionScope, nodeID pgtype.UUID) {
	params := r.URL.Query()
	limit := 60
	if params.Has("limit") {
		n, err := strconv.Atoi(params.Get("limit"))
		if err != nil || n < 1 || n > 200 {
			writeError(w, http.StatusBadRequest, "limit must be between 1 and 200")
			return
		}
		limit = n
	}
	prefix := uuidToString(scope.workspaceID) + "/" + uuidToString(scope.projectID) + "/" + nodeID.String() + "/"
	parseBound := func(name string, infinity pgtype.InfinityModifier) (pgtype.Timestamptz, pgtype.UUID, bool) {
		if !params.Has(name) {
			return pgtype.Timestamptz{Valid: true, InfinityModifier: infinity}, pgtype.UUID{Valid: true}, true
		}
		payload, scoped := strings.CutPrefix(params.Get(name), prefix)
		at, id := parseTranscriptCursor(payload)
		if !scoped || !at.Valid || !id.Valid {
			writeError(w, http.StatusBadRequest, "invalid "+name+" cursor")
			return at, id, false
		}
		return at, id, true
	}
	before, beforeID, ok := parseBound("before", pgtype.Infinity)
	if !ok {
		return
	}
	from, fromID, ok := parseBound("from", pgtype.NegativeInfinity)
	if !ok {
		return
	}
	messages, err := q.ListNodeMessagesPage(r.Context(), db.ListNodeMessagesPageParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, NodeID: nodeID,
		BeforeCreatedAt: before, BeforeID: beforeID, FromCreatedAt: from, FromID: fromID,
		RowLimit: int32(limit + 1),
	})
	if err != nil {
		writePropositionError(w, err)
		return
	}
	page := propositionMessagesPage{}
	if len(messages) > limit {
		messages = messages[:limit]
		oldest := messages[limit-1]
		page.NextCursor = prefix + transcriptCursor(oldest.CreatedAt.Time, oldest.ID)
		page.Floor = &historyPosition{CreatedAt: oldest.CreatedAt.Time, ID: oldest.ID.String()}
	} else if from.InfinityModifier == pgtype.Finite {
		// The whole refresh range was read. Keep the original older cursor.
		page.NextCursor = params.Get("from")
		page.Floor = &historyPosition{CreatedAt: from.Time, ID: fromID.String()}
	}
	page.Messages, err = h.propositionMessageResponses(r, q, scope, messages)
	if err != nil {
		writePropositionError(w, err)
		return
	}
	if commitPropositionTx(w, r, tx) {
		writeJSON(w, http.StatusOK, page)
	}
}

// Prepare outside the project lock because provider setup may require network
// access. Only direct member messages can wake the assigned agent.
type propositionChat struct {
	db.CreateAgentTaskParams
	ownerID pgtype.UUID
	node    db.PropositionNode
}

func (h *Handler) preparePropositionChat(w http.ResponseWriter, r *http.Request, scope propositionScope, nodeID pgtype.UUID) (propositionChat, bool) {
	ctx := r.Context()
	var empty propositionChat
	var node db.PropositionNode
	issueID, agentID := scope.managerIssueID, scope.managerAgentID
	if nodeID.Valid {
		var err error
		node, err = h.Queries.GetPropositionNode(ctx, db.GetPropositionNodeParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: nodeID,
		})
		if err != nil {
			writePropositionLookupError(w, err, "node not found")
			return empty, false
		}
		issueID = node.IssueID
		if !issueID.Valid {
			return empty, true
		}
	}
	issue, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: issueID, WorkspaceID: scope.workspaceID})
	if err != nil {
		writePropositionLookupError(w, err, "manager issue not found")
		return empty, false
	}
	if nodeID.Valid {
		agentID = issue.AssigneeID
		// Chat follows the direct issue assignment. Only branches get
		// management authority, checked separately when the task is claimed.
		if issue.AssigneeType.String != "agent" || !agentID.Valid {
			return empty, true
		}
	}
	if issue.AssigneeID != agentID || issue.AssigneeType.String != "agent" || issue.ProjectID != scope.projectID {
		writeError(w, http.StatusConflict, "manager assignment changed")
		return empty, false
	}
	agent, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{WorkspaceID: scope.workspaceID, ID: agentID})
	if err != nil {
		writePropositionLookupError(w, err, "manager not found")
		return empty, false
	}
	if agent.ArchivedAt.Valid || !h.canInvokeAgent(ctx, agent, "member", scope.userID, scope.userID, uuidToString(scope.workspaceID)) {
		writeError(w, http.StatusForbidden, "cannot invoke the manager")
		return empty, false
	}
	if !agent.RuntimeID.Valid {
		writeError(w, http.StatusConflict, "manager has no runtime")
		return empty, false
	}
	params, err := h.TaskService.PreparePropositionTask(ctx, issue, agent, parseUUID(scope.userID), db.AgentTaskQueue{}, false)
	if err != nil {
		writePropositionError(w, err)
		return empty, false
	}
	// A direct question stays a conversation even if the branch closes
	// before the agent answers. Research launches use a separate path.
	if !nodeID.Valid {
		params.PropositionMainQuestion = pgtype.Bool{Valid: true, Bool: true}
	} else {
		params.PropositionNodeQuestion = pgtype.Bool{Valid: true, Bool: true}
	}
	return propositionChat{CreateAgentTaskParams: params, ownerID: agent.OwnerID, node: node}, true
}

// A direct node message reaches at most one active node run. Main Agent
// messages can also reach Front workers, so check for the manager separately.
func (m propositionChat) startIfIdle(ctx context.Context, tasks *service.TaskService, q *db.Queries, scope propositionScope, message db.NodeMessage, recipients []db.QueuePropositionSteerRow) (db.AgentTaskQueue, error) {
	_, err := q.LockPropositionLaunchTarget(ctx, db.LockPropositionLaunchTargetParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, IssueID: m.IssueID,
		AgentID: m.AgentID, RuntimeID: m.RuntimeID, OwnerID: m.ownerID, InvokerID: message.ActorUserID,
	})
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	for _, recipient := range recipients {
		if recipient.IssueID == m.IssueID && recipient.AgentID == m.AgentID {
			return db.AgentTaskQueue{}, nil
		}
	}
	var task db.AgentTaskQueue
	if m.node.ID.Valid {
		// Recheck the binding under the tree lock. Discussing the node
		// does not require an open research path.
		current, err := q.GetPropositionNode(ctx, db.GetPropositionNodeParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: m.node.ID,
		})
		if err != nil {
			return task, err
		}
		if current.IssueID != m.IssueID {
			return task, pgx.ErrNoRows
		}
		return tasks.CreatePropositionNodeTask(ctx, q, current, m.CreateAgentTaskParams)
	}
	return q.CreateAgentTask(ctx, m.CreateAgentTaskParams)
}

func (h *Handler) CreatePropositionMessage(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	var input struct {
		MessageID       string   `json:"message_id"`
		NodeID          string   `json:"node_id"`
		Content         string   `json:"content"`
		SyncToMain      bool     `json:"sync_to_main"`
		SourceMessageID string   `json:"source_message_id"`
		AttachmentIDs   []string `json:"attachment_ids"`
	}
	if !decodePropositionBody(w, r, &input) {
		return
	}
	if input.SourceMessageID != "" {
		if !input.SyncToMain || input.NodeID == "" || input.Content != "" || input.MessageID != "" || len(input.AttachmentIDs) > 0 {
			writeError(w, http.StatusBadRequest, "syncing a saved result requires node_id and sync_to_main")
			return
		}
		h.syncPropositionResult(w, r, scope, input.NodeID, input.SourceMessageID)
		return
	}
	if (strings.TrimSpace(input.Content) == "" && len(input.AttachmentIDs) == 0) || len(input.Content) > 64<<10 || strings.ContainsRune(input.Content, 0) {
		writeError(w, http.StatusBadRequest, "content must be nonblank and at most 64 KiB, without null characters")
		return
	}
	nodeID, ok := parsePropositionMessageNode(w, input.NodeID)
	if !ok {
		return
	}
	var messageID pgtype.UUID
	if input.MessageID != "" {
		messageID, ok = parseUUIDOrBadRequest(w, input.MessageID, "message id")
		if !ok {
			return
		}
	}
	if input.SyncToMain && !nodeID.Valid {
		writeError(w, http.StatusBadRequest, "sync_to_main requires a node_id")
		return
	}
	workspaceID := uuidToString(scope.workspaceID)
	actorType, actorID := h.resolveActor(r, scope.userID, workspaceID)
	role := "user"
	if actorType == "agent" {
		role = "agent"
	}
	var memberID pgtype.UUID
	if role == "user" && !isMachineCredentialActor(r) {
		memberID = parseUUID(scope.userID)
	}
	attachmentIDs, ok := parseUUIDSliceOrBadRequest(w, input.AttachmentIDs, "attachment_ids")
	if !ok {
		return
	}
	if len(attachmentIDs) > 0 && (!memberID.Valid || input.SyncToMain) {
		writeError(w, http.StatusBadRequest, "attachments require a direct member message")
		return
	}
	directMain := memberID.Valid && !nodeID.Valid
	var prepared propositionChat
	if memberID.Valid && (nodeID.Valid || scope.managerAgentID.Valid) {
		prepared, ok = h.preparePropositionChat(w, r, scope, nodeID)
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
	if !checkPropositionMessageNode(w, r, q, scope, nodeID) {
		return
	}
	// Validate under the same lock that protects direct issue bindings.
	if len(attachmentIDs) > 0 {
		linkedIssue := scope.managerIssueID
		if nodeID.Valid {
			node, err := q.GetPropositionNode(ctx, db.GetPropositionNodeParams{
				WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: nodeID,
			})
			if err != nil {
				writePropositionError(w, err)
				return
			}
			linkedIssue = node.IssueID
		} else {
			project, err := q.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{WorkspaceID: scope.workspaceID, ID: scope.projectID})
			if err != nil {
				writePropositionError(w, err)
				return
			}
			linkedIssue = project.ManagerIssueID
		}
		if linkedIssue.Valid {
			writeError(w, http.StatusConflict, "post attachments as a comment on the linked issue")
			return
		}
	}
	params := db.CreateNodeMessageParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, NodeID: nodeID,
		Role: role, Content: input.Content, SyncedToMain: input.SyncToMain, ID: messageID,
	}
	params.ActorUserID = memberID
	message, err := q.CreateNodeMessage(ctx, params)
	if messageID.Valid && errors.Is(err, pgx.ErrNoRows) {
		existing, lookupErr := q.GetNodeMessage(ctx, db.GetNodeMessageParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: messageID,
		})
		if lookupErr != nil {
			writePropositionError(w, lookupErr)
			return
		}
		if existing.NodeID != nodeID || existing.Content != input.Content || existing.Role != role ||
			existing.SourceNodeID.Valid ||
			(existing.ActorUserID.Valid && existing.ActorUserID != params.ActorUserID) {
			writeError(w, http.StatusConflict, "message id already in use")
			return
		}
		syncedOnSave := existing.SyncedToMain
		if syncedOnSave && role == "agent" && nodeID.Valid {
			// Explicit sync can change the visible flag after the original save.
			lookup := propositionResultSyncLookup(scope, nodeID, messageID)
			mirror, err := q.GetSyncedPropositionResult(ctx, lookup)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				writePropositionError(w, err)
				return
			}
			syncedOnSave = errors.Is(err, pgx.ErrNoRows) || mirror.Tag == lookup.AlreadySyncedTag
		}
		if syncedOnSave != input.SyncToMain {
			writeError(w, http.StatusConflict, "message id already in use")
			return
		}
		rows, err := h.propositionMessageResponses(r, q, scope, []db.NodeMessage{existing})
		if err != nil {
			writePropositionError(w, err)
			return
		}
		savedIDs := make([]string, 0, len(rows[0].Attachments))
		for _, attachment := range rows[0].Attachments {
			savedIDs = append(savedIDs, attachment.ID)
		}
		slices.Sort(savedIDs)
		requestedIDs := make([]string, len(attachmentIDs))
		for i, id := range attachmentIDs {
			requestedIDs[i] = uuidToString(id)
		}
		slices.Sort(requestedIDs)
		if !slices.Equal(savedIDs, requestedIDs) {
			writeError(w, http.StatusConflict, "message id already in use")
			return
		}
		writeJSON(w, http.StatusCreated, rows[0])
		return
	}
	if err != nil {
		writePropositionError(w, err)
		return
	}
	if len(attachmentIDs) > 0 {
		bound, err := q.BindResearchMessageAttachments(ctx, db.BindResearchMessageAttachmentsParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, NodeMessageID: message.ID,
			UploaderID: memberID, AttachmentIds: attachmentIDs,
		})
		if err != nil {
			writePropositionError(w, err)
			return
		}
		if bound != int64(len(attachmentIDs)) {
			writeError(w, http.StatusBadRequest, "one or more attachments are unavailable")
			return
		}
	}
	messages := []db.NodeMessage{message}
	if input.SyncToMain {
		params.NodeID = pgtype.UUID{}
		params.ID = pgtype.UUID{}
		params.SourceNodeID = message.NodeID
		if role == "agent" {
			params.Tag = propositionResultSyncLookup(scope, message.NodeID, message.ID).AlreadySyncedTag
		}
		mirror, err := q.CreateNodeMessage(ctx, params)
		if err != nil {
			writePropositionError(w, err)
			return
		}
		messages = append(messages, mirror)
	}
	var queued db.AgentTaskQueue
	var steered bool
	if params.ActorUserID.Valid {
		if directMain {
			project, err := q.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{ID: scope.projectID, WorkspaceID: scope.workspaceID})
			if err != nil {
				writePropositionError(w, err)
				return
			}
			if project.ManagerAgentID != scope.managerAgentID || project.ManagerIssueID != scope.managerIssueID {
				writeError(w, http.StatusConflict, "manager assignment changed")
				return
			}
		}
		// A retry finds the existing message above. Committing the message and
		// all of its interventions together gives the send one durable effect.
		recipients, err := q.QueuePropositionSteer(ctx, db.QueuePropositionSteerParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, NodeID: nodeID,
			ActorID: params.ActorUserID, Content: message.Content, MessageID: message.ID,
		})
		if err != nil {
			writePropositionError(w, err)
			return
		}
		steered = nodeID.Valid && len(recipients) > 0
		if prepared.ID.Valid {
			queued, err = prepared.startIfIdle(ctx, h.TaskService, q, scope, message, recipients)
			if err == nil && queued.ID.Valid {
				err = q.QueuePropositionManagerOpening(ctx, db.QueuePropositionManagerOpeningParams{
					WorkspaceID: scope.workspaceID, IssueID: queued.IssueID, AgentID: queued.AgentID, TaskID: queued.ID,
					ActorID: message.ActorUserID, Content: message.Content, MessageID: message.ID,
				})
			}
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusConflict, "manager or access changed")
				return
			}
			if err != nil {
				writePropositionError(w, err)
				return
			}
		}
	}
	rows, err := h.propositionMessageResponses(r, q, scope, messages)
	if err != nil {
		writePropositionError(w, err)
		return
	}
	if !commitPropositionTx(w, r, tx) {
		return
	}
	if queued.ID.Valid {
		h.TaskService.NotifyIssueTaskQueued(ctx, queued)
	}
	for _, row := range rows {
		// The Manager inbox consumes db.NodeMessage. Only member messages
		// can carry attachments that need the enriched response on the wire.
		var payload any = row
		if row.Role == "agent" {
			payload = row.NodeMessage
		}
		h.publishTask(protocol.EventNodeMessageCreated, workspaceID, actorType, actorID, r.Header.Get("X-Task-ID"), map[string]any{
			"project_id": row.ProjectID, "node_id": row.NodeID, "message": payload,
		})
	}
	if memberID.Valid {
		// A receipt describes this send only. A saved message is not evidence
		// that the agent is currently running, particularly after a retry.
		delivery := "unassigned"
		if queued.ID.Valid {
			delivery = "queued"
		} else if prepared.ID.Valid || steered {
			delivery = "steered"
		}
		rows[0].ManagerDelivery = delivery
	}
	writeJSON(w, http.StatusCreated, rows[0])
}

func propositionResultSyncLookup(scope propositionScope, nodeID, messageID pgtype.UUID) db.GetSyncedPropositionResultParams {
	tag := "synced_result:" + uuidToString(messageID)
	return db.GetSyncedPropositionResultParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, SourceNodeID: nodeID,
		Tag: tag, AlreadySyncedTag: tag + ":already_synced",
	}
}

func (h *Handler) syncPropositionResult(w http.ResponseWriter, r *http.Request, scope propositionScope, rawNodeID, rawMessageID string) {
	nodeID, ok := parseUUIDOrBadRequest(w, rawNodeID, "node id")
	if !ok {
		return
	}
	messageID, ok := parseUUIDOrBadRequest(w, rawMessageID, "source message id")
	if !ok {
		return
	}
	tx, q, ok := h.beginPropositionTx(w, r, scope, true)
	if !ok {
		return
	}
	ctx := r.Context()
	defer tx.Rollback(ctx)
	if !checkPropositionMessageNode(w, r, q, scope, nodeID) {
		return
	}
	source, err := q.GetNodeMessage(ctx, db.GetNodeMessageParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: messageID,
	})
	if err == nil && source.NodeID != nodeID {
		err = pgx.ErrNoRows
	}
	if err != nil {
		writePropositionLookupError(w, err, "source message not found in node")
		return
	}
	if source.Role != "agent" || strings.TrimSpace(source.Content) == "" {
		writeError(w, http.StatusBadRequest, "source message must be a saved agent reply")
		return
	}

	// Both sync paths hold the project write lock and identify mirrors by source message.
	lookup := propositionResultSyncLookup(scope, nodeID, source.ID)
	var syncingMember pgtype.UUID
	if !isMachineCredentialActor(r) {
		syncingMember = parseUUID(scope.userID)
	}
	mirror, err := q.GetSyncedPropositionResult(ctx, lookup)
	if errors.Is(err, pgx.ErrNoRows) && source.SyncedToMain {
		mirror, err = q.GetLegacyPropositionResultMirror(ctx, db.GetLegacyPropositionResultMirrorParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, SourceMessageID: source.ID,
		})
	}
	if err == nil {
		tag := mirror.Tag
		if tag == "" {
			tag = lookup.AlreadySyncedTag
		}
		confirmed, err := q.ConfirmPropositionResultShare(ctx, db.ConfirmPropositionResultShareParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: mirror.ID, Tag: tag, SyncingMember: syncingMember,
		})
		if err != nil {
			writePropositionError(w, err)
			return
		}
		if !commitPropositionTx(w, r, tx) {
			return
		}
		if confirmed.Tag != mirror.Tag || confirmed.ActorUserID != mirror.ActorUserID {
			h.publishPropositionMessages(r, scope, confirmed)
		}
		writeJSON(w, http.StatusCreated, confirmed)
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		writePropositionError(w, err)
		return
	}
	if source.SyncedToMain {
		writeError(w, http.StatusConflict, "could not identify the existing Main Agent result")
		return
	}
	params := db.CreateNodeMessageParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, SourceNodeID: nodeID,
		Role: source.Role, Content: source.Content, Tag: lookup.Tag, SyncedToMain: true, ActorUserID: syncingMember,
	}
	mirror, err = q.CreateNodeMessage(ctx, params)
	if err != nil {
		writePropositionError(w, err)
		return
	}
	source, err = q.MarkPropositionResultSynced(ctx, db.MarkPropositionResultSyncedParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, NodeID: nodeID, ID: messageID,
	})
	if err != nil {
		writePropositionError(w, err)
		return
	}
	if !commitPropositionTx(w, r, tx) {
		return
	}
	h.publishPropositionMessages(r, scope, source, mirror)
	writeJSON(w, http.StatusCreated, mirror)
}

func (h *Handler) publishPropositionMessages(r *http.Request, scope propositionScope, messages ...db.NodeMessage) {
	workspaceID := uuidToString(scope.workspaceID)
	actorType, actorID := h.resolveActor(r, scope.userID, workspaceID)
	for _, row := range messages {
		h.publish(protocol.EventNodeMessageCreated, workspaceID, actorType, actorID, map[string]any{
			"project_id": row.ProjectID, "node_id": row.NodeID, "message": row,
		})
	}
}

func parsePropositionMessageNode(w http.ResponseWriter, raw string) (pgtype.UUID, bool) {
	if raw == "" {
		return pgtype.UUID{}, true
	}
	return parseUUIDOrBadRequest(w, raw, "node id")
}

func checkPropositionMessageNode(w http.ResponseWriter, r *http.Request, q *db.Queries, scope propositionScope, nodeID pgtype.UUID) bool {
	if nodeID.Valid {
		_, err := q.GetPropositionNode(r.Context(), db.GetPropositionNodeParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: nodeID})
		if err != nil {
			writePropositionLookupError(w, err, "node not found")
			return false
		}
	}
	return true
}

// Explicit node launches and automatic parent continuations use the same
// caller identity. The task owner never replaces the human originator.
type propositionAuthority struct {
	actorType                       string
	actorID, memberID, originatorID pgtype.UUID
	parent                          db.AgentTaskQueue
	personalDaemon                  string
}

func (h *Handler) propositionRunAuthority(r *http.Request, scope propositionScope) (propositionAuthority, bool) {
	actorType, actor := h.resolveActor(r, scope.userID, uuidToString(scope.workspaceID))
	id := parseUUID(actor)
	auth := propositionAuthority{actorType: actorType, actorID: id, memberID: id, originatorID: id}
	if actorType == "agent" {
		parent, ok := h.taskFromRequestHeader(r)
		if r.Header.Get("X-Actor-Source") != "task_token" || !ok || parent.AgentID != id || parent.Status != "running" {
			return propositionAuthority{}, false
		}
		auth.parent = parent
		auth.memberID = pgtype.UUID{}
		auth.originatorID = parent.OriginatorUserID
	}
	return auth, true
}

func (a *propositionAuthority) allow(ctx context.Context, h *Handler, scope propositionScope, agent db.Agent) bool {
	if agent.ArchivedAt.Valid {
		return false
	}
	if h.invokeAgentDecision(ctx, agent, a.actorType, uuidToString(a.actorID), uuidToString(a.originatorID), uuidToString(scope.workspaceID)) {
		return true
	}
	if a.parent.ID.Valid && !a.originatorID.Valid && agent.OwnerID == parseUUID(scope.userID) {
		daemon := strings.TrimSpace(os.Getenv("MULTICA_RESEARCH_DAEMON_ID"))
		if ws, err := h.Queries.GetWorkspace(ctx, scope.workspaceID); err == nil {
			if configured := workspacefeatures.Read(ws.Settings).ResearchPersonalDaemonID(); configured != "" {
				daemon = configured
			}
		}
		a.personalDaemon = daemon
		return a.personalDaemon != ""
	}
	return false
}

// The grant affects invocation only. Keep the actual parent and human
// attribution on the prepared task, including a missing originator.
func (a propositionAuthority) lockInvoker(ctx context.Context, q *db.Queries, scope propositionScope, agent db.Agent) (pgtype.UUID, error) {
	if a.personalDaemon == "" {
		return a.originatorID, nil
	}
	return q.LockPersonalResearchOwner(ctx, db.LockPersonalResearchOwnerParams{
		WorkspaceID: scope.workspaceID, OwnerID: agent.OwnerID, CallerID: a.parent.AgentID,
		TaskID: a.parent.ID, DaemonID: a.personalDaemon, RuntimeID: agent.RuntimeID,
	})
}

// CreatePropositionNodeRun schedules a fresh run and binds it to the node before
// it is visible to a daemon.
func (h *Handler) CreatePropositionNodeRun(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	nodeID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "nodeId"), "node id")
	if !ok {
		return
	}
	var input struct {
		AgentID string `json:"agent_id"`
		IssueID string `json:"issue_id"`
	}
	if r.ContentLength != 0 && !decodePropositionBody(w, r, &input) {
		return
	}
	if input.AgentID != "" && input.IssueID != "" {
		writeError(w, http.StatusBadRequest, "choose agent_id or issue_id")
		return
	}
	authority, ok := h.propositionRunAuthority(r, scope)
	if !ok {
		writeError(w, http.StatusForbidden, "an authenticated agent task is required")
		return
	}
	actorType, actorID := authority.actorType, authority.actorID
	ctx := r.Context()
	lookup := db.GetPropositionNodeParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: nodeID,
	}
	node, err := h.Queries.GetPropositionNode(ctx, lookup)
	if err != nil {
		writePropositionLookupError(w, err, "node not found")
		return
	}
	previousIssueID := node.IssueID
	issueID := previousIssueID
	if input.IssueID != "" {
		issueID, ok = parseUUIDOrBadRequest(w, input.IssueID, "issue id")
		if !ok {
			return
		}
		if previousIssueID.Valid && previousIssueID != issueID {
			writeError(w, http.StatusConflict, "node already has a different backing issue")
			return
		}
	}
	var requestedAgentID pgtype.UUID
	if input.AgentID != "" {
		requestedAgentID, ok = parseUUIDOrBadRequest(w, input.AgentID, "agent id")
		if !ok {
			return
		}
	}
	useDefault := !issueID.Valid && !requestedAgentID.Valid
	if useDefault {
		requestedAgentID = scope.defaultNodeManagerAgentID
	}
	var issue db.Issue
	if issueID.Valid {
		issue, err = h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: issueID, WorkspaceID: scope.workspaceID})
		if err != nil {
			writePropositionLookupError(w, err, "backing issue not found")
			return
		}
		if issue.ProjectID != scope.projectID || issue.AssigneeType.String != "agent" || !issue.AssigneeID.Valid {
			writeError(w, http.StatusConflict, "backing issue must belong to this project and be assigned to an agent")
			return
		}
		if requestedAgentID.Valid && requestedAgentID != issue.AssigneeID {
			writeError(w, http.StatusConflict, "the backing issue is assigned to a different agent")
			return
		}
		if !previousIssueID.Valid {
			_, err = h.getProjectForManagerIssue(ctx, issue)
			if err == nil {
				writeError(w, http.StatusConflict, "the main agent issue cannot be linked to a node")
				return
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				writePropositionError(w, err)
				return
			}
		}
	} else {
		if !requestedAgentID.Valid {
			writeError(w, http.StatusConflict, "provide an agent or an existing issue to start an unlinked node")
			return
		}
		issue = db.Issue{
			ID: dbid.NewV7(), WorkspaceID: scope.workspaceID, ProjectID: scope.projectID,
			Title: node.Title, Description: pgtype.Text{String: node.Summary, Valid: node.Summary != ""},
			Status: "in_progress", Priority: "none",
			AssigneeType: pgtype.Text{String: "agent", Valid: true}, AssigneeID: requestedAgentID,
			CreatorType: actorType, CreatorID: actorID,
		}
	}
	agent, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: issue.AssigneeID, WorkspaceID: scope.workspaceID})
	if err != nil {
		writePropositionLookupError(w, err, "assigned agent not found")
		return
	}
	if !authority.allow(r.Context(), h, scope, agent) {
		writeError(w, http.StatusForbidden, "assigned agent cannot be invoked")
		return
	}
	if !agent.RuntimeID.Valid {
		writeError(w, http.StatusConflict, "assigned agent has no runtime")
		return
	}
	params, err := h.TaskService.PreparePropositionTask(ctx, issue, agent, authority.memberID, authority.parent, true)
	if err != nil {
		if errors.Is(err, service.ErrAttributionFailClosed) {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
		writePropositionError(w, err)
		return
	}
	var issuePolicy service.IssueCountPolicy
	if !issueID.Valid {
		issuePolicy = service.ResolveIssueCountPolicy(ctx, h.Entitlements, scope.workspaceID)
	}

	// Prepare the task's provider overlay before holding the tree lock. The
	// locked checks below ensure the prepared task still targets this node.
	tx, q, ok := h.beginPropositionTx(w, r, scope, true)
	if !ok {
		return
	}
	defer tx.Rollback(ctx)
	node, err = q.GetPropositionNode(ctx, lookup)
	if err != nil {
		writePropositionLookupError(w, err, "node not found")
		return
	}
	open, err := q.PropositionNodeRunIsOpen(ctx, db.PropositionNodeRunIsOpenParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, NodeID: node.ID,
	})
	if err != nil {
		writePropositionError(w, err)
		return
	}
	if node.IssueID != previousIssueID {
		writeError(w, http.StatusConflict, "node backing issue changed; refresh and reuse its current issue")
		return
	}
	if !open {
		writeError(w, http.StatusConflict, "node is closed; use its existing conversation for follow-up, or reopen the same node and reuse its backing issue if its verdict needs reconsideration")
		return
	}
	if useDefault {
		project, err := q.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{ID: scope.projectID, WorkspaceID: scope.workspaceID})
		if err != nil {
			writePropositionError(w, err)
			return
		}
		if project.DefaultNodeManagerAgentID != requestedAgentID {
			writeError(w, http.StatusConflict, "the default node manager changed")
			return
		}
	}
	invokerID, err := authority.lockInvoker(ctx, q, scope, agent)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusForbidden, "assigned agent cannot be invoked")
		return
	}
	if err != nil {
		writePropositionError(w, err)
		return
	}
	if !issueID.Valid {
		// The execution issue is allocated in the same transaction as the node
		// link and task so a failed launch cannot leave unattached work behind.
		number, err := service.AllocateIssueNumber(ctx, q, scope.workspaceID, issuePolicy)
		if err == nil {
			_, err = q.CreateIssue(ctx, db.CreateIssueParams{
				ID: issue.ID, WorkspaceID: issue.WorkspaceID, ProjectID: issue.ProjectID,
				Title: issue.Title, Description: issue.Description, Status: issue.Status, Priority: issue.Priority,
				AssigneeType: issue.AssigneeType, AssigneeID: issue.AssigneeID,
				CreatorType: issue.CreatorType, CreatorID: issue.CreatorID, Number: number,
			})
		}
		if err != nil {
			if writeIssueLimitReached(w, err) {
				return
			}
			writePropositionError(w, err)
			return
		}
	}
	if _, err := q.LockPropositionLaunchTarget(ctx, db.LockPropositionLaunchTargetParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, IssueID: issue.ID,
		AgentID: agent.ID, RuntimeID: agent.RuntimeID, OwnerID: agent.OwnerID, InvokerID: invokerID, IsAgent: authority.parent.ID.Valid,
	}); errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusConflict, "backing issue or assigned agent access changed")
		return
	} else if err != nil {
		writePropositionError(w, err)
		return
	}
	// Multiple parent/manager turns can decide to advance the same branch.
	// Recheck under the project write lock, including ordinary issue launches.
	if authority.parent.ID.Valid && issueID.Valid {
		active, err := q.ActiveResearchIssueTask(ctx, db.ActiveResearchIssueTaskParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, IssueID: issue.ID,
		})
		if err == nil {
			writeError(w, http.StatusConflict, "issue already has active task "+active.String())
			return
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			writePropositionError(w, err)
			return
		}
		_, jobs := h.computeStore().snapshot(scope.workspaceID.String())
		for _, job := range jobs {
			if job.OwnerIssueID == issue.ID.String() && computeJobActive(job.Status) {
				writeError(w, http.StatusConflict, "issue already has active compute job "+job.ID)
				return
			}
		}
	}
	linked := !node.IssueID.Valid
	if linked {
		node, err = q.LinkPropositionIssue(ctx, db.LinkPropositionIssueParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: node.ID, IssueID: issue.ID,
		})
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.ConstraintName == "idx_proposition_nodes_issue" {
				writeError(w, http.StatusConflict, "issue is already linked to another node")
			} else {
				writePropositionError(w, err)
			}
			return
		}
	}
	task, err := h.TaskService.CreatePropositionNodeTask(ctx, q, node, params)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && (pgErr.ConstraintName == "idx_one_pending_task_per_issue_agent_v2" || pgErr.ConstraintName == "idx_one_pending_task_per_issue_agent_v3") {
			writeError(w, http.StatusConflict, "a run is already queued for the assigned agent and issue")
			return
		}
		writePropositionError(w, err)
		return
	}
	started := node.Status == "pending"
	if started {
		node, err = q.UpdatePropositionStatus(ctx, db.UpdatePropositionStatusParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: node.ID, Status: "running",
		})
		if err != nil {
			writePropositionError(w, err)
			return
		}
	}
	if !commitPropositionTx(w, r, tx) {
		return
	}
	if started || linked {
		h.publishPropositionNode(r, scope, node)
	}
	h.TaskService.NotifyIssueTaskQueued(ctx, task)
	writeJSON(w, http.StatusCreated, struct {
		Node   db.PropositionNode `json:"node"`
		TaskID pgtype.UUID        `json:"task_id"`
	}{node, task.ID})
}
