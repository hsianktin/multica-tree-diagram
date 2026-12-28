package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type modeMappingEntry struct {
	Action string `json:"action"`
	Issue  string `json:"issue,omitempty"`
	Node   string `json:"node,omitempty"`
	Target string `json:"target,omitempty"`
	Reason string `json:"reason,omitempty"`
	Title  string `json:"title,omitempty"`
}

type mappingIssue struct {
	ID       pgtype.UUID
	Parent   pgtype.UUID
	Title    string
	Number   int32
	Status   string
	Metadata []byte
}

// mapProjectMode runs under the project tree write lock for a conversion or
// under a read-only snapshot for a preview. It does not dispatch issue work or
// evaluate scientific gates.
func mapProjectMode(ctx context.Context, tx pgx.Tx, q *db.Queries, p db.Project, req UpdateProjectRequest, actorType, actorID string, policy service.IssueCountPolicy) ([]modeMappingEntry, error) {
	entries := []modeMappingEntry{}
	query := `SELECT id, parent_issue_id, title, number,
		issue_effective_status(workspace_id, status), metadata FROM issue
		WHERE workspace_id=$1 AND project_id=$2 ORDER BY number`
	if !req.DryRun {
		query += " FOR UPDATE"
	}
	rows, err := tx.Query(ctx, query, p.WorkspaceID, p.ID)
	if err != nil {
		return nil, err
	}
	issues, err := pgx.CollectRows(rows, pgx.RowToStructByPos[mappingIssue])
	if err != nil {
		return nil, err
	}
	nodes, err := q.ListPropositionNodes(ctx, db.ListPropositionNodesParams{WorkspaceID: p.WorkspaceID, ProjectID: p.ID})
	if err != nil {
		return nil, err
	}
	byIssue := map[pgtype.UUID]db.PropositionNode{}
	byNode := map[pgtype.UUID]db.PropositionNode{}
	byID := map[pgtype.UUID]mappingIssue{}
	var root db.PropositionNode
	for _, n := range nodes {
		byNode[n.ID] = n
		if n.IssueID.Valid {
			byIssue[n.IssueID] = n
		}
		if !root.ID.Valid && !n.ParentNodeID.Valid {
			root = n
		}
	}
	for _, i := range issues {
		byID[i.ID] = i
	}
	if p.Mode == "research" {
		if !root.ID.Valid {
			if !req.DryRun {
				return nil, fmt.Errorf("research root missing")
			}
			root.ID = pgtype.UUID{Bytes: uuid.New(), Valid: true}
			entries = append(entries, modeMappingEntry{Action: "create_root"})
		}
		var gate db.LogicGate
		for _, i := range issues {
			entry := modeMappingEntry{Issue: i.ID.String(), Title: i.Title}
			switch {
			case i.ID == p.ManagerIssueID:
				entry.Action, entry.Reason = "skip", "manager issue"
			case byIssue[i.ID].ID.Valid:
				entry.Action, entry.Node = "keep", byIssue[i.ID].ID.String()
			case i.Parent.Valid && !byID[i.Parent].ID.Valid:
				entry.Action, entry.Reason = "skip", "parent outside project"
			case i.Parent.Valid:
				entry.Action, entry.Reason = "inherit", "nearest linked ancestor or root"
			case !req.IncludeClosed && (i.Status == "done" || i.Status == "cancelled"):
				entry.Action, entry.Reason = "skip", "closed issue"
			default:
				if !req.DryRun && !gate.ID.Valid {
					gate, err = q.GetLogicGateForBranch(ctx, db.GetLogicGateForBranchParams{WorkspaceID: p.WorkspaceID, ProjectID: p.ID, ParentNodeID: root.ID, GateType: "SUBSET"})
					if err == pgx.ErrNoRows {
						gate, err = q.CreateLogicGate(ctx, db.CreateLogicGateParams{WorkspaceID: p.WorkspaceID, ProjectID: p.ID, ParentNodeID: root.ID, GateType: "SUBSET"})
					}
					if err != nil {
						return nil, err
					}
				}
				n := db.PropositionNode{ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, IssueID: i.ID, ParentNodeID: root.ID}
				if !req.DryRun {
					n, err = q.CreatePropositionBranch(ctx, db.CreatePropositionBranchParams{WorkspaceID: p.WorkspaceID, ProjectID: p.ID, ParentNodeID: root.ID, GateID: gate.ID, RelationType: "SUBSET", Title: i.Title, IssueID: i.ID})
					if err != nil {
						return nil, err
					}
				}
				byIssue[i.ID] = n
				entry.Action = "create_node"
				if !req.DryRun {
					entry.Node = n.ID.String()
				}
			}
			entries = append(entries, entry)
		}
		// Metadata dependencies are references, independent of scientific gates.
		refs, err := q.ListPropositionReferences(ctx, db.ListPropositionReferencesParams{WorkspaceID: p.WorkspaceID, ProjectID: p.ID})
		if err != nil {
			return nil, err
		}
		graph := map[pgtype.UUID][]pgtype.UUID{}
		for _, ref := range refs {
			graph[ref.SourceNodeID] = append(graph[ref.SourceNodeID], ref.TargetNodeID)
		}
		var prefix string
		if err := tx.QueryRow(ctx, "SELECT issue_prefix FROM workspace WHERE id=$1", p.WorkspaceID).Scan(&prefix); err != nil {
			return nil, err
		}
		lookup := map[string]pgtype.UUID{}
		for _, i := range issues {
			lookup[strings.ToUpper(i.ID.String())] = i.ID
			lookup[fmt.Sprintf("%s-%d", strings.ToUpper(prefix), i.Number)] = i.ID
		}
		for _, i := range issues {
			source := byIssue[i.ID]
			if i.Parent.Valid || !source.ID.Valid || i.ID == p.ManagerIssueID {
				continue
			}
			var metadata map[string]json.RawMessage
			if err := json.Unmarshal(i.Metadata, &metadata); err != nil {
				return nil, err
			}
			raw := metadata["depends_on"]
			if len(raw) == 0 || string(raw) == "null" {
				raw = metadata["td.depends_on"]
			}
			var value string
			_ = json.Unmarshal(raw, &value)
			for _, target := range coordinationReference.FindAllString(value, -1) {
				dest := byIssue[lookup[strings.ToUpper(target)]]
				entry := modeMappingEntry{Issue: i.ID.String(), Title: i.Title, Target: target}
				if !req.DryRun || byNode[source.ID].ID.Valid {
					entry.Node = source.ID.String()
				}
				switch {
				case !dest.ID.Valid || dest.IssueID == p.ManagerIssueID || byID[dest.IssueID].Parent.Valid:
					entry.Action, entry.Reason = "skip_dependency", "target outside mapped nodes"
				case containsNode(graph[source.ID], dest.ID):
					entry.Action = "keep_dependency"
				case reachesNode(graph, dest.ID, source.ID):
					entry.Action, entry.Reason = "skip_dependency", "cycle"
				default:
					if !req.DryRun {
						_, err := q.CreatePropositionReference(ctx, db.CreatePropositionReferenceParams{WorkspaceID: p.WorkspaceID, ProjectID: p.ID, SourceNodeID: source.ID, TargetNodeID: dest.ID})
						if err != nil {
							return nil, err
						}
					}
					graph[source.ID] = append(graph[source.ID], dest.ID)
					entry.Action = "create_dependency"
				}
				entries = append(entries, entry)
			}
		}
		return entries, nil
	}

	// Link all requested backing issues before resolving parent relationships.
	plannedIssueNodes := map[pgtype.UUID]pgtype.UUID{}
	for _, n := range nodes {
		if n.IssueID.Valid {
			continue
		}
		entry := modeMappingEntry{Node: n.ID.String(), Title: n.Title, Action: "skip", Reason: "node has no backing issue"}
		if n.IsDefaultRoot {
			entry.Reason = "automatic default root"
		} else if req.CreateMissingIssues {
			if req.DryRun {
				n.IssueID = pgtype.UUID{Bytes: uuid.New(), Valid: true}
				byNode[n.ID] = n
				byID[n.IssueID] = mappingIssue{ID: n.IssueID}
				plannedIssueNodes[n.IssueID] = n.ID
				entry.Action, entry.Reason = "create_issue", ""
				entries = append(entries, entry)
				continue
			}
			number, err := service.AllocateIssueNumber(ctx, q, p.WorkspaceID, policy)
			if err != nil {
				return nil, err
			}
			i, err := q.CreateIssue(ctx, db.CreateIssueParams{WorkspaceID: p.WorkspaceID, ProjectID: p.ID, Title: n.Title, Description: pgtype.Text{String: n.Summary, Valid: true}, Status: "backlog", Priority: "none", CreatorType: actorType, CreatorID: parseUUID(actorID), Number: number})
			if err != nil {
				return nil, err
			}
			n, err = q.LinkPropositionIssue(ctx, db.LinkPropositionIssueParams{WorkspaceID: p.WorkspaceID, ProjectID: p.ID, ID: n.ID, IssueID: i.ID})
			if err != nil {
				return nil, err
			}
			byID[i.ID] = mappingIssue{ID: i.ID}
			byNode[n.ID] = n
			entry.Action, entry.Issue, entry.Reason = "create_issue", i.ID.String(), ""
		}
		entries = append(entries, entry)
	}
	for _, original := range nodes {
		n := byNode[original.ID]
		i := byID[n.IssueID]
		if !i.ID.Valid || i.ID == p.ManagerIssueID {
			continue
		}
		if i.Parent.Valid {
			entries = append(entries, modeMappingEntry{Issue: i.ID.String(), Node: n.ID.String(), Title: n.Title, Target: i.Parent.String(), Action: "keep_parent", Reason: "existing issue parent"})
			continue
		}
		seen := map[pgtype.UUID]bool{}
		for parent := n.ParentNodeID; parent.Valid && !seen[parent]; parent = byNode[parent].ParentNodeID {
			seen[parent] = true
			target := byNode[parent].IssueID
			if !byID[target].ID.Valid || target == p.ManagerIssueID {
				continue
			}
			entry := modeMappingEntry{Issue: i.ID.String(), Node: n.ID.String(), Title: n.Title, Target: target.String()}
			if plannedIssueNodes[i.ID].Valid {
				entry.Issue = ""
			}
			if plannedIssueNodes[target].Valid {
				entry.Target = plannedIssueNodes[target].String()
			}
			chain := map[pgtype.UUID]bool{}
			reason := ""
			for id := target; id.Valid; id = byID[id].Parent {
				if id == i.ID || chain[id] {
					reason = "cycle"
					break
				}
				if !byID[id].ID.Valid {
					reason = "parent chain outside project"
					break
				}
				chain[id] = true
			}
			if reason != "" {
				entry.Action, entry.Reason = "skip_parent", reason
			} else {
				if !req.DryRun {
					_, err := tx.Exec(ctx, `UPDATE issue SET parent_issue_id=$1, revision=revision+1, updated_at=now()
					WHERE id=$2 AND workspace_id=$3 AND project_id=$4 AND parent_issue_id IS NULL`, target, i.ID, p.WorkspaceID, p.ID)
					if err != nil {
						return nil, err
					}
				}
				i.Parent = target
				byID[i.ID] = i
				entry.Action = "restore_parent"
			}
			entries = append(entries, entry)
			break
		}
	}
	return entries, nil
}

func containsNode(nodes []pgtype.UUID, target pgtype.UUID) bool {
	for _, n := range nodes {
		if n == target {
			return true
		}
	}
	return false
}

func reachesNode(graph map[pgtype.UUID][]pgtype.UUID, start, target pgtype.UUID) bool {
	stack := []pgtype.UUID{start}
	seen := map[pgtype.UUID]bool{}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if n == target {
			return true
		}
		if seen[n] {
			continue
		}
		seen[n] = true
		stack = append(stack, graph[n]...)
	}
	return false
}
