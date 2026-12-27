package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/proptree"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const propositionPruneFailureReason = protocol.TaskFailureReasonPropositionPruned

// propositionPruneMessage is the error text on those tasks.
const propositionPruneMessage = "proposition branch pruned by gate evaluation"

// propositionPruneRecoveryWindow bounds which prune cancellations a retried
// conclusion re-signals. Daemons poll a cancelled task within seconds, so a
// lost hint only matters for the latency of the first few seconds; the window
// is wide enough to cover a server restart without re-signalling history.
const propositionPruneRecoveryWindow = 15 * time.Minute

// errPropositionConflict means the in-memory evaluation disagreed with a guarded
// row update. Writers hold the project lock, so it signals a bug rather than a
// race; the transaction is rolled back.
var errPropositionConflict = errors.New("proposition node changed during gate evaluation")

type propositionPruneConfirmation struct {
	nodeIDs []string
}

func (e *propositionPruneConfirmation) Error() string {
	return "conclusion would prune open nodes " + strings.Join(e.nodeIDs, ", ") + ". Review these nodes before retrying with --prune-open."
}

// propositionEvaluation is what one conclusion changed, ready to publish.
type propositionEvaluation struct {
	Node    db.PropositionNode   // the node whose conclusion triggered it
	Changed []db.PropositionNode // nodes concluded or pruned as a consequence
	Gates   []db.LogicGate
	Outcome proptree.Outcome
	// Cancelled holds the runs of pruned nodes, cancelled in the evaluation's
	// own transaction so the prune and the cancellation commit or roll back
	// together. Their runtime_id is read back from the cancelled row.
	Cancelled   []db.AgentTaskQueue
	Notices     []db.NodeMessage
	IdleParents []db.NodeMessage
	Root        *db.PropositionNode
	FollowUp    *db.PropositionNode
}

// concludePropositionNode records status on nodeID and propagates it through
// the tree. The caller holds the project tree write lock.
func concludePropositionNode(ctx context.Context, q *db.Queries, scope propositionScope, nodeID pgtype.UUID, status string, pruneOpen bool) (propositionEvaluation, error) {
	var eval propositionEvaluation
	node, err := q.ConcludePropositionNode(ctx, db.ConcludePropositionNodeParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: nodeID, Status: status,
	})
	if err != nil {
		return eval, err
	}
	eval.Node = node

	nodes, err := q.ListPropositionNodes(ctx, db.ListPropositionNodesParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID})
	if err != nil {
		return eval, err
	}
	gates, err := q.ListLogicGates(ctx, db.ListLogicGatesParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID})
	if err != nil {
		return eval, err
	}
	treeNodes := make([]proptree.Node, len(nodes))
	for i, n := range nodes {
		treeNodes[i] = proptree.Node{
			ID: uuidToString(n.ID), ParentID: optionalUUIDString(n.ParentNodeID), GateID: optionalUUIDString(n.GateID), Status: n.Status,
		}
	}
	treeGates := make([]proptree.Gate, len(gates))
	for i, g := range gates {
		treeGates[i] = proptree.Gate{ID: uuidToString(g.ID), ParentID: uuidToString(g.ParentNodeID), Type: g.GateType, Status: g.Status}
	}
	eval.Outcome = proptree.Propagate(treeNodes, treeGates, uuidToString(node.ID))
	if len(eval.Outcome.Pruned) > 0 && !pruneOpen {
		return eval, &propositionPruneConfirmation{nodeIDs: eval.Outcome.Pruned}
	}

	for _, change := range eval.Outcome.Nodes {
		row, err := q.ConcludePropositionNode(ctx, db.ConcludePropositionNodeParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: parseUUID(change.NodeID), Status: change.Status,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return eval, fmt.Errorf("%w: %s", errPropositionConflict, change.NodeID)
		}
		if err != nil {
			return eval, err
		}
		eval.Changed = append(eval.Changed, row)
	}
	for _, change := range eval.Outcome.Gates {
		row, err := q.UpdateLogicGateStatus(ctx, db.UpdateLogicGateStatusParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: parseUUID(change.GateID), Status: change.Status,
		})
		if err != nil {
			return eval, err
		}
		eval.Gates = append(eval.Gates, row)
	}
	if len(eval.Outcome.Pruned) > 0 {
		ids := make([]pgtype.UUID, len(eval.Outcome.Pruned))
		for i, id := range eval.Outcome.Pruned {
			ids[i] = parseUUID(id)
		}
		// Under the tree write lock no run can be bound to these nodes
		// concurrently (CreatePropositionNodeRun takes the same lock and refuses
		// a node that is not open), and a claim racing this UPDATE waits on
		// the task row and then sees it cancelled.
		eval.Cancelled, err = q.CancelPrunedPropositionNodeRuns(ctx, db.CancelPrunedPropositionNodeRunsParams{
			Error:         pgtype.Text{String: propositionPruneMessage, Valid: true},
			FailureReason: pgtype.Text{String: propositionPruneFailureReason, Valid: true},
			WorkspaceID:   scope.workspaceID,
			ProjectID:     scope.projectID,
			NodeIds:       ids,
		})
		if err != nil {
			return eval, fmt.Errorf("cancel pruned runs: %w", err)
		}
	}
	// Propagation can settle more than one level. Each actual verdict
	// reports to exactly one parent. Pruned siblings carry no verdict.
	byID := make(map[pgtype.UUID]db.PropositionNode, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}
	for _, n := range eval.Changed {
		byID[n.ID] = n
	}
	for _, n := range append([]db.PropositionNode{eval.Node}, eval.Changed...) {
		if !proptree.IsConclusion(n.Status) {
			continue
		}
		if !n.ParentNodeID.Valid {
			eval.Root = &n
			continue
		}
		parent, ok := byID[n.ParentNodeID]
		if !ok {
			return eval, errPropositionConflict
		}
		content := fmt.Sprintf("Child node %s was %s. Inspect its evidence and check the current tree. If your node is still open, check issue_activity and advance the approved plan now. Report the successor task ID, the work already running, or the specific blocker here. No sync or backing issue comment is required.", n.ID.String(), n.Status)
		msg, err := q.CreateNodeMessage(ctx, db.CreateNodeMessageParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, NodeID: parent.ID, SourceNodeID: n.ID,
			Role: "system", Tag: "child_conclusion", Content: content,
		})
		if err != nil {
			return eval, err
		}
		eval.Notices = append(eval.Notices, msg)
		if !proptree.IsOpen(parent.Status) {
			// A SUBSET may still conclude after its parent closes. Send the
			// result to the manager without restarting the parent.
			if n.RelationType == proptree.GateSubset {
				eval.FollowUp = &n
			}
			continue
		}
		count, err := q.QueuePropositionChildConclusion(ctx, db.QueuePropositionChildConclusionParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, NodeID: parent.ID, Content: content, MessageID: msg.ID,
		})
		if err != nil {
			return eval, err
		}
		if count == 0 {
			eval.IdleParents = append(eval.IdleParents, msg)
		}
	}
	if eval.Root != nil {
		_, err := q.SaveProjectReport(ctx, db.SaveProjectReportParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, Kind: "final", TriggerKind: "verdict"})
		// An unfinished root keeps the project report schedule active.
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return eval, err
		default:
			if err := q.ClearProjectReportSchedule(ctx, db.ClearProjectReportScheduleParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID}); err != nil {
				return eval, err
			}
		}
	}
	return eval, nil
}

func optionalUUIDString(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return uuidToString(id)
}

// UpdatePropositionNodeStatus records a proved/refuted conclusion, evaluates
// the logic gates above it, prunes redundant branches, and cancels their runs.
func (h *Handler) UpdatePropositionNodeStatus(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	nodeID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "nodeId"), "node id")
	if !ok {
		return
	}
	var input struct {
		Status    string  `json:"status"`
		Evidence  *string `json:"evidence"`
		PruneOpen bool    `json:"prune_open"`
	}
	if !decodePropositionBody(w, r, &input) {
		return
	}
	if !proptree.IsConclusion(input.Status) {
		writeError(w, http.StatusBadRequest, "status must be proved or refuted")
		return
	}
	if input.Evidence != nil && (strings.TrimSpace(*input.Evidence) == "" || len(*input.Evidence) > 64<<10 || strings.ContainsRune(*input.Evidence, 0)) {
		writeError(w, http.StatusBadRequest, "evidence must be nonblank and at most 64 KiB, without null characters")
		return
	}
	tx, q, ok := h.beginPropositionTx(w, r, scope, true)
	if !ok {
		return
	}
	ctx := r.Context()
	defer tx.Rollback(ctx)
	node, err := q.GetPropositionNode(ctx, db.GetPropositionNodeParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: nodeID})
	if err != nil {
		writePropositionLookupError(w, err, "node not found")
		return
	}
	if node.Status == input.Status {
		// A retry of a conclusion that already committed. The prune and its
		// cancellations committed with it; what a crash or a dropped daemon
		// socket can have lost is the post-commit signalling, so repeat it.
		recovery, err := q.ListPruneCancelledPropositionRuns(ctx, db.ListPruneCancelledPropositionRunsParams{
			WorkspaceID:   scope.workspaceID,
			ProjectID:     scope.projectID,
			FailureReason: pgtype.Text{String: propositionPruneFailureReason, Valid: true},
			Within:        pgtype.Interval{Microseconds: propositionPruneRecoveryWindow.Microseconds(), Valid: true},
		})
		if err != nil {
			writePropositionError(w, err)
			return
		}
		if !commitPropositionTx(w, r, tx) {
			return
		}
		h.signalPrunedPropositionRunsAsync(recovery)
		h.publishPropositionNode(r, scope, node)
		if h.TaskService != nil && len(recovery) > 0 {
			h.TaskService.ResignalCancelledTasks(context.WithoutCancel(ctx), recovery)
		}
		writeJSON(w, http.StatusOK, node)
		return
	}
	if !proptree.IsOpen(node.Status) {
		writeError(w, http.StatusConflict, "node no longer accepts a conclusion")
		return
	}
	// The daemon delivers a worker's final answer after its turn. Persist the
	// supplied evidence with the verdict so a parent can inspect it immediately.
	var evidence db.NodeMessage
	if input.Evidence != nil {
		actorType, _ := h.resolveActor(r, scope.userID, uuidToString(scope.workspaceID))
		params := db.CreateNodeMessageParams{
			WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, NodeID: node.ID,
			Role: "user", Content: *input.Evidence, Tag: "conclusion_evidence",
		}
		if actorType == "agent" {
			params.Role = "agent"
		} else if !isMachineCredentialActor(r) {
			params.ActorUserID = parseUUID(scope.userID)
		}
		evidence, err = q.CreateNodeMessage(ctx, params)
		if err != nil {
			writePropositionError(w, err)
			return
		}
	}
	eval, err := concludePropositionNode(ctx, q, scope, node.ID, input.Status, input.PruneOpen)
	var confirmation *propositionPruneConfirmation
	if errors.As(err, &confirmation) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": confirmation.Error(), "code": "prune_confirmation_required", "pruned_node_ids": confirmation.nodeIDs,
		})
		return
	}
	if err != nil {
		writePropositionError(w, err)
		return
	}
	if !commitPropositionTx(w, r, tx) {
		return
	}
	h.applyPropositionEvaluation(r, scope, eval)
	if evidence.ID.Valid {
		h.publishPropositionMessages(r, scope, evidence)
	}
	writeJSON(w, http.StatusOK, eval.Node)
}

// applyPropositionEvaluation runs the side effects of a committed evaluation.
// The cancellations are already durable; what is left are signals. The daemon
// hint and the canvas events both sit on the 2 s budget and are independent:
// the hint is dispatched first but off this goroutine, because its Redis relay
// publish is synchronous per runtime and a stalled relay must not delay the
// canvas. Task bookkeeping comes last. Each step stands alone: a failure in
// one never skips the others, and a retried conclusion repeats the signals.
func (h *Handler) applyPropositionEvaluation(r *http.Request, scope propositionScope, eval propositionEvaluation) {
	h.signalPrunedPropositionRunsAsync(eval.Cancelled)

	h.publishPropositionNode(r, scope, eval.Node)
	for _, node := range eval.Changed {
		h.publishPropositionNode(r, scope, node)
	}
	h.publishPropositionGates(r, scope, eval.Outcome.Gates)

	for _, msg := range eval.Notices {
		h.publish(protocol.EventNodeMessageCreated, uuidToString(scope.workspaceID), "system", "", map[string]any{
			"project_id": msg.ProjectID, "node_id": msg.NodeID, "message": msg,
		})
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
	defer cancel()
	result, kind := eval.Root, "root"
	if result == nil {
		result, kind = eval.FollowUp, "follow-up"
	}
	if result != nil {
		actorType, actor := h.resolveActor(r, scope.userID, uuidToString(scope.workspaceID))
		_, err := h.wakeProjectManager(ctx, managerCompletion{
			workspaceID: scope.workspaceID, projectID: scope.projectID, issueID: result.IssueID, mode: "research",
			goal: result.Title, kind: service.NoticeReview,
			actorType: actorType, actorID: actor, heading: "Research " + kind + " " + result.Status,
			line: fmt.Sprintf("Review the %s verdict with `multica project tree messages %s %s`.", kind, result.ProjectID.String(), result.ID.String()),
			// A new verdict after reopening is a distinct manager event.
			dedupe: fmt.Sprintf("<!-- pm-%s:%s:%d -->", kind, result.ID.String(), result.UpdatedAt.Time.UnixMicro()),
		})
		if err != nil {
			slog.Warn("research verdict notification failed", "node_id", result.ID, "error", err)
		}
	}
	for _, msg := range eval.IdleParents {
		// A non-root verdict is never dropped: when the parent node's manager
		// cannot be resumed, the project manager receives it with the reason.
		reason, err := h.resumePropositionParent(r.WithContext(ctx), scope, msg)
		if err != nil {
			slog.Warn("research parent continuation failed", "node_id", msg.NodeID, "error", err)
			reason = "the parent run could not be queued"
		}
		if reason == "" {
			continue
		}
		if err := h.notifyResearchManager(r.WithContext(ctx), scope, msg, reason); err != nil {
			slog.Warn("research verdict fallback to project manager failed", "node_id", msg.NodeID, "reason", reason, "error", err)
		}
	}

	if h.TaskService != nil && len(eval.Cancelled) > 0 {
		// The request may finish first; the settle must not be abandoned.
		h.TaskService.SettleCancelledTasks(context.WithoutCancel(r.Context()), eval.Cancelled)
	}
}

func (h *Handler) publishPropositionGates(r *http.Request, scope propositionScope, changes []proptree.GateChange) {
	if len(changes) > 0 {
		workspaceID := uuidToString(scope.workspaceID)
		actorType, actorID := h.resolveActor(r, scope.userID, workspaceID)
		for _, change := range changes {
			h.publish(protocol.EventTreeGateEvaluated, workspaceID, actorType, actorID, map[string]any{
				"project_id":       uuidToString(scope.projectID),
				"gate_id":          change.GateID,
				"gate_status":      change.Status,
				"propagated_nodes": nonNilStrings(change.PropagatedNodeIDs),
				"pruned_node_ids":  nonNilStrings(change.PrunedNodeIDs),
			})
		}
	}
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// signalPrunedPropositionRunsAsync sends the daemon hints without blocking the
// caller on the relay.
func (h *Handler) signalPrunedPropositionRunsAsync(tasks []db.AgentTaskQueue) {
	if len(tasks) == 0 {
		return
	}
	go h.signalPrunedPropositionRuns(tasks)
}

// signalPrunedPropositionRuns pushes daemon.run.cancel for cancelled runs,
// grouped by the runtime recorded on each cancelled task row. A queued run
// that no daemon claimed yet has no runtime and needs no hint: the claim skips
// a cancelled task.
func (h *Handler) signalPrunedPropositionRuns(tasks []db.AgentTaskQueue) {
	byRuntime := map[string][]string{}
	var runtimes []string
	for _, task := range tasks {
		if !task.RuntimeID.Valid {
			continue
		}
		runtimeID := uuidToString(task.RuntimeID)
		if _, seen := byRuntime[runtimeID]; !seen {
			runtimes = append(runtimes, runtimeID)
		}
		byRuntime[runtimeID] = append(byRuntime[runtimeID], uuidToString(task.ID))
	}
	for _, runtimeID := range runtimes {
		h.notifyDaemonRunCancel(runtimeID, byRuntime[runtimeID], protocol.RunCancelReasonPruned)
	}
}

func (h *Handler) notifyDaemonRunCancel(runtimeID string, runIDs []string, reason string) {
	if h.DaemonRunCancel != nil {
		h.DaemonRunCancel.NotifyRunCancel(runtimeID, runIDs, reason)
		return
	}
	if h.DaemonHub != nil {
		h.DaemonHub.NotifyRunCancel(runtimeID, runIDs, reason)
	}
}

// notifyResearchManager hands a verdict notice the parent node's manager
// cannot take to the project manager, stating why.
func (h *Handler) notifyResearchManager(r *http.Request, scope propositionScope, notice db.NodeMessage, reason string) error {
	actorType, actor := h.resolveActor(r, scope.userID, scope.workspaceID.String())
	_, err := h.wakeProjectManager(r.Context(), managerCompletion{
		workspaceID: scope.workspaceID, projectID: scope.projectID, mode: "research", actorType: actorType, actorID: actor,
		goal: "review a finished branch of node " + notice.NodeID.String(), kind: service.NoticeReview,
		heading: "Research branch ready for review",
		line: fmt.Sprintf("Parent node %s could not be resumed: %s. Delivered to the project manager instead.\n\n%s",
			notice.NodeID.String(), reason, notice.Content),
		dedupe: fmt.Sprintf("<!-- pm-branch:%s -->", notice.ID.String()),
	})
	return err
}

// resumePropositionParent queues the parent node's manager for a child
// verdict. It returns a non-empty reason when that manager cannot be invoked
// and the verdict must go to the project manager instead. An empty reason
// with a nil error means the parent was resumed, is already handling the
// notice, or no longer needs it (closed, or moved out of the tree).
func (h *Handler) resumePropositionParent(r *http.Request, scope propositionScope, notice db.NodeMessage) (string, error) {
	ctx := r.Context()
	if h.TaskService == nil {
		return "", nil
	}
	auth, ok := h.propositionRunAuthority(r, scope)
	if !ok {
		return "the verdict's author cannot launch the parent run (no member or live task token)", nil
	}
	key := db.GetPropositionNodeParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: notice.NodeID}
	node, err := h.Queries.GetPropositionNode(ctx, key)
	if err != nil || !proptree.IsOpen(node.Status) {
		return "", err
	}
	if !node.IssueID.Valid {
		return "parent node has no assigned worker", nil
	}
	issue, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: scope.workspaceID, ID: node.IssueID})
	if err != nil {
		return "", err
	}
	if issue.ProjectID != scope.projectID {
		return "parent node issue is outside the project", nil
	}
	if issue.AssigneeType.String != "agent" || !issue.AssigneeID.Valid {
		if issue.AssigneeType.Valid && issue.AssigneeType.String != "" {
			return fmt.Sprintf("parent node issue is assigned to a %s, not an agent", issue.AssigneeType.String), nil
		}
		return "parent node issue is unassigned", nil
	}
	agent, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{WorkspaceID: scope.workspaceID, ID: issue.AssigneeID})
	if err != nil {
		return "", err
	}
	switch {
	case agent.ArchivedAt.Valid:
		return "parent node manager agent is archived", nil
	case !agent.RuntimeID.Valid:
		return "parent node manager agent has no runtime", nil
	case !auth.allow(ctx, h, scope, agent):
		return "the verdict's author may not invoke the parent node manager", nil
	}
	params, err := h.TaskService.PreparePropositionTask(ctx, issue, agent, auth.memberID, auth.parent, true)
	if err != nil {
		return "", err
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	q := h.Queries.WithTx(tx)
	if _, err = q.LockWorkspaceForChatSessionCreate(ctx, scope.workspaceID); err != nil {
		return "", err
	}
	mode, err := q.LockProjectForTreeWrite(ctx, db.LockProjectForTreeWriteParams{WorkspaceID: scope.workspaceID, ID: scope.projectID})
	if err != nil || mode != "research" {
		return "", err
	}
	node, err = q.GetPropositionNode(ctx, key)
	if err != nil || node.IssueID != issue.ID {
		return "", err
	}
	open, err := q.PropositionNodeRunIsOpen(ctx, db.PropositionNodeRunIsOpenParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, NodeID: node.ID})
	if err != nil || !open {
		return "", err
	}
	handled, err := q.PropositionParentHandledSince(ctx, db.PropositionParentHandledSinceParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, NodeID: node.ID, NoticeAt: notice.CreatedAt,
	})
	if err != nil || handled {
		return "", err
	}
	invoker, err := auth.lockInvoker(ctx, q, scope, agent)
	if err != nil {
		return "", err
	}
	if _, err = q.LockPropositionLaunchTarget(ctx, db.LockPropositionLaunchTargetParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, IssueID: issue.ID,
		AgentID: agent.ID, RuntimeID: agent.RuntimeID, OwnerID: agent.OwnerID, InvokerID: invoker, IsAgent: auth.parent.ID.Valid,
	}); err != nil {
		return "", err
	}
	task, err := h.TaskService.CreatePropositionNodeTask(ctx, q, node, params)
	if err != nil {
		return "", err
	}
	started := node.Status == "pending"
	if started {
		node, err = q.UpdatePropositionStatus(ctx, db.UpdatePropositionStatusParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: node.ID, Status: "running"})
		if err != nil {
			return "", err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return "", err
	}
	if started {
		h.publishPropositionNode(r, scope, node)
	}
	h.TaskService.NotifyIssueTaskQueued(ctx, task)
	return "", nil
}
