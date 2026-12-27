package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// requireNodeCreator enforces who may add nodes to a Research tree. Members are
// not restricted. An agent may create a node only in a managing role:
//
//   - the project manager (project.manager_agent_id) anywhere, including the
//     root;
//   - a node manager below the node it manages: the agent assigned to the
//     issue directly linked to the parent node or to any of its ancestors.
//
// Every other agent (a worker on a child issue, a node's inherited issue, or
// an unrelated run) is refused with the name of the manager to ask, so the
// manager creates the node on its behalf. The parent is nil for a root.
func (h *Handler) requireNodeCreator(w http.ResponseWriter, r *http.Request, q *db.Queries, scope propositionScope, parent *db.PropositionNode) bool {
	actorType, actor := h.resolveActor(r, scope.userID, uuidToString(scope.workspaceID))
	if actorType != "agent" {
		return true
	}
	agentID := parseUUID(actor)
	if scope.managerAgentID.Valid && scope.managerAgentID == agentID {
		return true
	}
	ctx := r.Context()
	var nearest pgtype.UUID // nearest managing agent, for the refusal message
	var nearestNode string
	if parent != nil {
		nodes, err := q.ListPropositionNodes(ctx, db.ListPropositionNodesParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID})
		if err != nil {
			writePropositionError(w, err)
			return false
		}
		byID := make(map[pgtype.UUID]db.PropositionNode, len(nodes))
		for _, n := range nodes {
			byID[n.ID] = n
		}
		// Walk parent → root. The tree is acyclic; the bound guards a
		// corrupted parent chain.
		node, ok := *parent, true
		for steps := 0; ok && steps <= len(nodes); steps++ {
			if node.IssueID.Valid {
				assignee, err := nodeIssueAgent(ctx, q, scope, node.IssueID)
				if err != nil {
					writePropositionError(w, err)
					return false
				}
				if assignee.Valid {
					if assignee == agentID {
						return true
					}
					if !nearest.Valid {
						nearest, nearestNode = assignee, node.Title
					}
				}
			}
			if !node.ParentNodeID.Valid {
				break
			}
			node, ok = byID[node.ParentNodeID]
		}
	}
	writeError(w, http.StatusForbidden, h.nodeCreatorRefusal(ctx, scope, parent != nil, nearest, nearestNode))
	return false
}

// nodeIssueAgent returns the agent assigned to a node's linked issue, or an
// invalid UUID when the issue is unassigned, assigned to a member, or gone.
func nodeIssueAgent(ctx context.Context, q *db.Queries, scope propositionScope, issueID pgtype.UUID) (pgtype.UUID, error) {
	issue, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: issueID, WorkspaceID: scope.workspaceID})
	if errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, nil
	}
	if err != nil {
		return pgtype.UUID{}, err
	}
	if issue.AssigneeType.String != "agent" || !issue.AssigneeID.Valid {
		return pgtype.UUID{}, nil
	}
	return issue.AssigneeID, nil
}

func (h *Handler) nodeCreatorRefusal(ctx context.Context, scope propositionScope, branch bool, nodeManager pgtype.UUID, nodeTitle string) string {
	name := func(id pgtype.UUID) string {
		if agent, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: id, WorkspaceID: scope.workspaceID}); err == nil {
			return agent.Name
		}
		return uuidToString(id)
	}
	msg := "only the project manager or a node manager can create nodes in this project"
	if !branch {
		msg = "only the project manager can create a root node in this project"
	}
	var contacts []string
	if nodeManager.Valid {
		contacts = append(contacts, fmt.Sprintf("node manager %s (assignee of node %q)", name(nodeManager), nodeTitle))
	}
	if scope.managerAgentID.Valid {
		contacts = append(contacts, "project manager "+name(scope.managerAgentID))
	}
	switch len(contacts) {
	case 0:
		return msg + "; ask a project member to assign a manager, or ask them to create it"
	case 1:
		return msg + "; ask " + contacts[0] + " to create it for you"
	default:
		return msg + "; ask " + contacts[0] + " or " + contacts[1] + " to create it for you"
	}
}
