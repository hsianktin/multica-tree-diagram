package handler

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/proptree"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Tree reorganization actions.
const (
	reorganizeMove   = "move"
	reorganizeMerge  = "merge"
	reorganizeDemote = "demote"
)

type reorganizeResult struct {
	Action   string      `json:"action"`
	NodeID   pgtype.UUID `json:"node_id"`
	TargetID pgtype.UUID `json:"target_id"`
	// IssueID is the ordinary issue that now carries a merged or demoted
	// node's work: its retained backing issue, or the issue a demotion
	// created. Null for a move and for a merged node that had no issue.
	IssueID pgtype.UUID `json:"issue_id"`
}

type reorganizeGateKey struct {
	parent pgtype.UUID
	kind   string
}

// ReorganizePropositionTree moves a subtree, merges a node into another, or
// demotes a node to an ordinary issue under another node, in one tree-locked
// transaction.
//
//   - move keeps the node's identity, subtree, history and runs; only its
//     parent and relation change.
//   - merge moves the source's children into the target's gates, moves its
//     chat, run bindings, telemetry and consensus references to the target,
//     and retires the source id into proposition_node_redirects.
//   - demote does the same, and keeps (or creates, in backlog) the source's
//     issue as a child of the target's issue.
//
// A retired id resolves through the redirect: GET /tree lists every retired
// id with the live node it resolves to, and a repeated merge or demote is
// answered from the redirect. No evidence is deleted and no work is started.
// The change is refused when it would alter a recorded verdict, decide an
// open node (for instance by emptying its last unfailed proof route), revive a
// failed AND route, place open work under a closed node, create a cycle,
// strand a pending review, or (for merge and demote) orphan unfinished runs.
func (h *Handler) ReorganizePropositionTree(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	var input struct {
		Action       string  `json:"action"`
		NodeID       string  `json:"node_id"`
		TargetID     string  `json:"target_id"`
		RelationType *string `json:"relation_type"`
	}
	if !decodePropositionBody(w, r, &input) {
		return
	}
	switch input.Action {
	case reorganizeMove, reorganizeMerge, reorganizeDemote:
	default:
		writeError(w, http.StatusBadRequest, "action must be move, merge or demote")
		return
	}
	nodeID, ok := parseUUIDOrBadRequest(w, input.NodeID, "node_id")
	if !ok {
		return
	}
	targetID, ok := parseUUIDOrBadRequest(w, input.TargetID, "target_id")
	if !ok {
		return
	}
	relation := proptree.GateSubset
	if input.RelationType != nil {
		if input.Action != reorganizeMove {
			writeError(w, http.StatusBadRequest, "relation_type applies only to move; merged and demoted children keep their relations")
			return
		}
		switch *input.RelationType {
		case proptree.GateAnd, proptree.GateOr, proptree.GateSubset, proptree.GateRefutation:
			relation = *input.RelationType
		default:
			writeError(w, http.StatusBadRequest, "relation_type must be AND, OR, SUBSET or REFUTATION")
			return
		}
	}
	if nodeID == targetID {
		writeError(w, http.StatusBadRequest, "a node cannot be moved, merged or demoted into itself")
		return
	}
	ctx := r.Context()
	ws, project := scope.workspaceID, scope.projectID
	actorType, actorID := h.resolveActor(r, scope.userID, ws.String())
	var issuePolicy service.IssueCountPolicy
	if input.Action == reorganizeDemote {
		issuePolicy = service.ResolveIssueCountPolicy(ctx, h.Entitlements, ws)
	}
	result := reorganizeResult{Action: input.Action, NodeID: nodeID, TargetID: targetID}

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
	gates, err := q.ListLogicGates(ctx, db.ListLogicGatesParams{WorkspaceID: ws, ProjectID: project})
	if err != nil {
		writePropositionError(w, err)
		return
	}
	byID := make(map[pgtype.UUID]db.PropositionNode, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}
	source, found := byID[nodeID]
	if !found {
		redirect, err := q.GetPropositionNodeRedirect(ctx, db.GetPropositionNodeRedirectParams{WorkspaceID: ws, ProjectID: project, NodeID: nodeID})
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "node not found in project")
			return
		}
		if err != nil {
			writePropositionError(w, err)
			return
		}
		// A retry of a committed merge or demotion: answer from the redirect.
		if redirect.Action == input.Action && redirect.TargetID == targetID {
			if !commitPropositionTx(w, r, tx) {
				return
			}
			result.IssueID = redirect.IssueID
			writeJSON(w, http.StatusOK, result)
			return
		}
		writeError(w, http.StatusConflict, fmt.Sprintf("node %s was already %s into %s; reorganize that node instead", nodeID, pastTense(redirect.Action), redirect.TargetID))
		return
	}
	target, found := byID[targetID]
	if !found {
		redirect, err := q.GetPropositionNodeRedirect(ctx, db.GetPropositionNodeRedirectParams{WorkspaceID: ws, ProjectID: project, NodeID: targetID})
		if err == nil {
			writeError(w, http.StatusConflict, fmt.Sprintf("target %s was %s into %s; use that node as the target", targetID, pastTense(redirect.Action), redirect.TargetID))
			return
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			writePropositionError(w, err)
			return
		}
		writeError(w, http.StatusNotFound, "target node not found in project")
		return
	}
	if !source.ParentNodeID.Valid {
		writeError(w, http.StatusConflict, "the root node cannot be moved, merged or demoted")
		return
	}
	if input.Action == reorganizeMove && source.ParentNodeID == targetID && source.RelationType == relation {
		// Already in place: a retried move changes nothing.
		if !commitPropositionTx(w, r, tx) {
			return
		}
		writeJSON(w, http.StatusOK, result)
		return
	}
	// The target may not lie inside the source's subtree: re-parenting the
	// source (or its children) there would detach a cycle from the root.
	for p, hops := target, 0; ; hops++ {
		if p.ID == source.ID {
			writeError(w, http.StatusConflict, "target is inside the node's own subtree; choose a node outside it")
			return
		}
		parent, ok := byID[p.ParentNodeID]
		if !p.ParentNodeID.Valid || !ok || hops > len(nodes) {
			break
		}
		p = parent
	}

	// The nodes whose parent changes, with the relation they take under target.
	moved := map[pgtype.UUID]string{}
	movedIDs := []pgtype.UUID{source.ID}
	if input.Action == reorganizeMove {
		moved[source.ID] = relation
	} else {
		for _, n := range nodes {
			if n.ParentNodeID == source.ID {
				moved[n.ID] = n.RelationType
				movedIDs = append(movedIDs, n.ID)
			}
		}
	}
	reviews, err := q.CountPropositionPendingReviews(ctx, db.CountPropositionPendingReviewsParams{WorkspaceID: ws, ProjectID: project, NodeIds: movedIDs})
	if err != nil {
		writePropositionError(w, err)
		return
	}
	if reviews > 0 {
		writeError(w, http.StatusConflict, "a research review is still pending for this node or a child; let it be delivered before reorganizing")
		return
	}
	if input.Action != reorganizeMove {
		active, err := q.CountPropositionNodeActiveWork(ctx, db.CountPropositionNodeActiveWorkParams{WorkspaceID: ws, ProjectID: project, NodeID: source.ID})
		if err != nil {
			writePropositionError(w, err)
			return
		}
		if active > 0 {
			writeError(w, http.StatusConflict, fmt.Sprintf("node has %d unfinished run(s); let them finish or cancel them before it is %s", active, pastTense(input.Action)))
			return
		}
	}
	targetIsSettledRoot := !target.ParentNodeID.Valid && proptree.IsConclusion(target.Status)
	for id, rel := range moved {
		n := byID[id]
		if proptree.IsOpen(n.Status) && !proptree.IsOpen(target.Status) && !(targetIsSettledRoot && rel == proptree.GateSubset) {
			writeError(w, http.StatusConflict, fmt.Sprintf("target is %s; open node %q can only go under an open node, or as SUBSET under a concluded root", target.Status, n.Title))
			return
		}
	}

	// Simulate gate membership after the change. A gate may only move to a
	// status that implies no verdict: the same status, any SUBSET status, or,
	// under an open parent, pending (or a failed REFUTATION route, which has
	// no effect on its parent). Anything else would conclude, refute or
	// unsupport a node without anyone deciding it.
	gateByKey := map[reorganizeGateKey]db.LogicGate{}
	for _, g := range gates {
		gateByKey[reorganizeGateKey{g.ParentNodeID, g.GateType}] = g
	}
	before := map[reorganizeGateKey][]string{}
	after := map[reorganizeGateKey][]string{}
	for _, n := range nodes {
		if !n.ParentNodeID.Valid {
			continue
		}
		before[reorganizeGateKey{n.ParentNodeID, n.RelationType}] = append(before[reorganizeGateKey{n.ParentNodeID, n.RelationType}], n.Status)
		if input.Action != reorganizeMove && n.ID == source.ID {
			continue
		}
		key := reorganizeGateKey{n.ParentNodeID, n.RelationType}
		if rel, ok := moved[n.ID]; ok {
			key = reorganizeGateKey{targetID, rel}
		}
		after[key] = append(after[key], n.Status)
	}
	touched := map[reorganizeGateKey]bool{{source.ParentNodeID, source.RelationType}: true}
	for id, rel := range moved {
		n := byID[id]
		if n.ParentNodeID != source.ID {
			touched[reorganizeGateKey{n.ParentNodeID, n.RelationType}] = true
		}
		key := reorganizeGateKey{targetID, rel}
		touched[key] = true
		if proptree.IsOpen(n.Status) && !proptree.AcceptsBranch(rel, before[key]) {
			writeError(w, http.StatusConflict, fmt.Sprintf("the AND route of %q has already failed; open work cannot revive it", target.Title))
			return
		}
	}
	planned := map[reorganizeGateKey]string{}
	for key := range touched {
		if key.parent == source.ID && input.Action != reorganizeMove {
			continue
		}
		oldStatus := proptree.GatePending
		if g, ok := gateByKey[key]; ok {
			oldStatus = g.Status
		}
		newStatus := proptree.GateStatus(key.kind, after[key])
		parent := byID[key.parent]
		safe := newStatus == oldStatus || key.kind == proptree.GateSubset ||
			(proptree.IsOpen(parent.Status) && (newStatus == proptree.GatePending ||
				(key.kind == proptree.GateRefutation && newStatus == proptree.GateRefuted)))
		if !safe {
			writeError(w, http.StatusConflict, fmt.Sprintf(
				"this would change the %s gate of %q (%s) from %s to %s without a recorded decision; use a SUBSET relation, or conclude or reopen the nodes explicitly",
				key.kind, parent.Title, parent.Status, oldStatus, newStatus))
			return
		}
		planned[key] = newStatus
	}

	// A gate keeping its status can still decide its parent: once a route's
	// last child leaves, it stops counting as a proof route, and a parent
	// whose only other route already failed would be refuted by the edit.
	// Compare each touched open parent's verdict before and after.
	for parentID := range touchedParents(touched) {
		if parentID == source.ID && input.Action != reorganizeMove {
			continue
		}
		parent := byID[parentID]
		if !proptree.IsOpen(parent.Status) {
			continue // a gate change under a closed parent was refused above
		}
		was, now := reorganizeVerdict(parentID, before), reorganizeVerdict(parentID, after)
		if now != "" && now != was {
			writeError(w, http.StatusConflict, fmt.Sprintf(
				"this would leave %q %s without a recorded decision: its remaining proof routes have failed or decided it; conclude it explicitly, or keep a route open",
				parent.Title, now))
			return
		}
	}

	// Issues. Merge keeps the source's issue: it becomes the target's direct
	// issue when the target has none, otherwise a child of the target's
	// issue. Demote keeps or creates the issue as a child of the target's.
	type issueEvent struct {
		issue   db.Issue
		created bool
	}
	var issueEvents []issueEvent
	var sourceIssue, targetIssue db.Issue
	if input.Action != reorganizeMove {
		if input.Action == reorganizeDemote && !target.IssueID.Valid {
			writeError(w, http.StatusConflict, "target has no backing issue to hold the demoted work; link an issue to the target first")
			return
		}
		if source.IssueID.Valid {
			if sourceIssue, ok = lockPropositionIssue(w, ctx, q, scope, source.IssueID); !ok {
				return
			}
		}
		if target.IssueID.Valid {
			if targetIssue, ok = lockPropositionIssue(w, ctx, q, scope, target.IssueID); !ok {
				return
			}
		}
		if source.IssueID.Valid && target.IssueID.Valid {
			cycle, err := q.IsIssueAncestorOrSelf(ctx, db.IsIssueAncestorOrSelfParams{WorkspaceID: ws, IssueID: targetIssue.ID, AncestorID: sourceIssue.ID})
			if err != nil {
				writePropositionError(w, err)
				return
			}
			if cycle {
				writeError(w, http.StatusConflict, "the target's issue is a sub-issue of this node's issue; it cannot become its parent")
				return
			}
		}
	}

	// Writes.
	gateIDs := map[reorganizeGateKey]pgtype.UUID{}
	for key, g := range gateByKey {
		gateIDs[key] = g.ID
	}
	var gateChanges []proptree.GateChange
	gateFor := func(key reorganizeGateKey) (pgtype.UUID, error) {
		if id, ok := gateIDs[key]; ok {
			return id, nil
		}
		g, err := q.CreateLogicGate(ctx, db.CreateLogicGateParams{WorkspaceID: ws, ProjectID: project, ParentNodeID: key.parent, GateType: key.kind})
		if err != nil {
			return pgtype.UUID{}, err
		}
		gateIDs[key] = g.ID
		gateByKey[key] = g
		return g.ID, nil
	}
	var changedNodes []db.PropositionNode
	for _, id := range movedIDs {
		rel, ok := moved[id]
		if !ok {
			continue
		}
		key := reorganizeGateKey{targetID, rel}
		gateID, err := gateFor(key)
		if err != nil {
			writePropositionError(w, err)
			return
		}
		row, err := q.ReparentPropositionNode(ctx, db.ReparentPropositionNodeParams{
			WorkspaceID: ws, ProjectID: project, ID: id, ParentNodeID: targetID, GateID: gateID, RelationType: rel,
		})
		if err != nil {
			writePropositionError(w, err)
			return
		}
		changedNodes = append(changedNodes, row)
	}
	var messages []db.NodeMessage
	actor := fmt.Sprintf("%s %s", actorType, actorID)
	if input.Action == reorganizeMove {
		oldParent := byID[source.ParentNodeID]
		msg, err := q.CreateNodeMessage(ctx, db.CreateNodeMessageParams{
			WorkspaceID: ws, ProjectID: project, NodeID: source.ID, Role: "system", Tag: "moved",
			Content: fmt.Sprintf("Moved by %s from %q (%s, node %s) to %q (%s, node %s).",
				actor, oldParent.Title, source.RelationType, oldParent.ID, target.Title, relation, target.ID),
		})
		if err != nil {
			writePropositionError(w, err)
			return
		}
		messages = append(messages, msg)
	} else {
		if err := q.DeleteEmptyLogicGates(ctx, db.DeleteEmptyLogicGatesParams{WorkspaceID: ws, ProjectID: project, ParentNodeID: source.ID}); err != nil {
			writePropositionError(w, err)
			return
		}
		if err := q.TransferPropositionNodeHistory(ctx, db.TransferPropositionNodeHistoryParams{
			WorkspaceID: ws, ProjectID: project, NodeID: source.ID, TargetID: targetID,
		}); err != nil {
			writePropositionError(w, err)
			return
		}
		issueID := source.IssueID
		if input.Action == reorganizeDemote && !issueID.Valid {
			issue, err := createDemotedIssue(r, q, scope, source, targetIssue, issuePolicy, actorType, actorID)
			if err != nil {
				if writeIssueLimitReached(w, err) {
					return
				}
				writePropositionError(w, err)
				return
			}
			issueID = issue.ID
			issueEvents = append(issueEvents, issueEvent{issue, true})
		}
		if input.Action == reorganizeMerge {
			if err := q.CopyMergedPropositionReferences(ctx, db.CopyMergedPropositionReferencesParams{
				WorkspaceID: ws, ProjectID: project, RetiredID: source.ID, SurvivorID: targetID,
			}); err != nil {
				writePropositionError(w, err)
				return
			}
		}
		if err := q.DeleteReferencesForPropositionNode(ctx, db.DeleteReferencesForPropositionNodeParams{
			WorkspaceID: ws, ProjectID: project, NodeID: source.ID,
		}); err != nil {
			writePropositionError(w, err)
			return
		}
		redirectActor, _ := util.ParseUUID(actorID)
		if _, err := q.RetirePropositionNode(ctx, db.RetirePropositionNodeParams{
			WorkspaceID: ws, ProjectID: project, NodeID: source.ID, TargetID: targetID, Action: input.Action,
			IssueID: issueID, ActorType: actorType, ActorID: redirectActor,
		}); err != nil {
			writePropositionError(w, err)
			return
		}
		result.IssueID = issueID
		if source.IssueID.Valid {
			if input.Action == reorganizeMerge && !target.IssueID.Valid {
				row, err := q.LinkPropositionIssueOnMerge(ctx, db.LinkPropositionIssueOnMergeParams{
					WorkspaceID: ws, ProjectID: project, ID: targetID, IssueID: source.IssueID,
				})
				if err != nil {
					var pgErr *pgconn.PgError
					if errors.As(err, &pgErr) && pgErr.ConstraintName == "idx_proposition_nodes_issue" {
						writeError(w, http.StatusConflict, "issue is already linked to another node")
						return
					}
					writePropositionError(w, err)
					return
				}
				target = row
			} else {
				issue, err := q.SetResearchIssueParent(ctx, db.SetResearchIssueParentParams{WorkspaceID: ws, ID: sourceIssue.ID, ParentIssueID: targetIssue.ID})
				if err == nil {
					issueEvents = append(issueEvents, issueEvent{issue, false})
				} else if !errors.Is(err, pgx.ErrNoRows) {
					writePropositionError(w, err)
					return
				}
			}
		}
		content := fmt.Sprintf("Merged node %s %q into this node (by %s). Its verdict was %s; its children, chat, runs and consensus references now belong here.",
			source.ID, source.Title, actor, source.Status)
		if input.Action == reorganizeDemote {
			content = fmt.Sprintf("Converted node %s %q to ordinary issue %s under this node (by %s). Its status was %s; its children, chat, runs and consensus references now belong here.",
				source.ID, source.Title, issueID, actor, source.Status)
		}
		if source.Summary != "" {
			content += "\n\nSummary:\n" + source.Summary
		}
		msg, err := q.CreateNodeMessage(ctx, db.CreateNodeMessageParams{
			WorkspaceID: ws, ProjectID: project, NodeID: targetID, SourceNodeID: source.ID, Role: "system",
			Tag: input.Action + "d", Content: content,
		})
		if err != nil {
			writePropositionError(w, err)
			return
		}
		messages = append(messages, msg)
	}
	for key, status := range planned {
		g, ok := gateByKey[key]
		if !ok || g.Status == status {
			continue
		}
		if _, err := q.UpdateLogicGateStatus(ctx, db.UpdateLogicGateStatusParams{WorkspaceID: ws, ProjectID: project, ID: g.ID, Status: status}); err != nil {
			writePropositionError(w, err)
			return
		}
		gateChanges = append(gateChanges, proptree.GateChange{GateID: g.ID.String(), Status: status})
	}
	target, err = q.GetPropositionNode(ctx, db.GetPropositionNodeParams{WorkspaceID: ws, ProjectID: project, ID: targetID})
	if err != nil {
		writePropositionError(w, err)
		return
	}
	if !commitPropositionTx(w, r, tx) {
		return
	}
	// tree.node.updated refreshes open Trees and recomputes the Active Front.
	h.publishPropositionNode(r, scope, target)
	for _, n := range changedNodes {
		h.publishPropositionNode(r, scope, n)
	}
	h.publishPropositionGates(r, scope, gateChanges)
	h.publishPropositionMessages(r, scope, messages...)
	if len(issueEvents) > 0 {
		prefix := h.getIssuePrefix(ctx, ws)
		fill := h.newStatusCategoryFiller(ctx, ws)
		for _, e := range issueEvents {
			resp := issueToResponse(e.issue, prefix)
			fill(&resp)
			if e.created {
				h.publish(protocol.EventIssueCreated, ws.String(), actorType, actorID, map[string]any{"issue": resp})
				continue
			}
			h.publish(protocol.EventIssueUpdated, ws.String(), actorType, actorID, map[string]any{
				"issue": resp, "status_changed": false,
				"creator_type": e.issue.CreatorType, "creator_id": e.issue.CreatorID.String(),
			})
		}
	}
	writeJSON(w, http.StatusOK, result)
}

// createDemotedIssue keeps a node without an issue as an unassigned backlog
// issue under the target's issue, so demotion never starts work.
func createDemotedIssue(r *http.Request, q *db.Queries, scope propositionScope, node db.PropositionNode, parent db.Issue, policy service.IssueCountPolicy, actorType, actorID string) (db.Issue, error) {
	ctx := r.Context()
	creator, err := util.ParseUUID(actorID)
	if err != nil {
		return db.Issue{}, err
	}
	number, err := service.AllocateIssueNumber(ctx, q, scope.workspaceID, policy)
	if err != nil {
		return db.Issue{}, err
	}
	return q.CreateIssue(ctx, db.CreateIssueParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, Title: node.Title, Description: pgtype.Text{String: node.Summary, Valid: true},
		Status: "backlog", Priority: "none", CreatorType: actorType, CreatorID: creator, Number: number,
		ParentIssueID: parent.ID,
	})
}

func touchedParents(touched map[reorganizeGateKey]bool) map[pgtype.UUID]bool {
	parents := map[pgtype.UUID]bool{}
	for key := range touched {
		parents[key.parent] = true
	}
	return parents
}

// reorganizeVerdict is the verdict a parent's gates imply when their members
// have the given statuses, by the rules of proptree.Verdict.
func reorganizeVerdict(parent pgtype.UUID, members map[reorganizeGateKey][]string) string {
	var routes []proptree.Route
	for _, kind := range []string{proptree.GateAnd, proptree.GateOr, proptree.GateRefutation} {
		statuses := members[reorganizeGateKey{parent, kind}]
		routes = append(routes, proptree.Route{Type: kind, Status: proptree.GateStatus(kind, statuses), Members: len(statuses)})
	}
	return proptree.Verdict(routes)
}

func pastTense(action string) string {
	switch action {
	case reorganizeMerge:
		return "merged"
	case reorganizeDemote:
		return "demoted"
	}
	return action + "d"
}
