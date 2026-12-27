package main

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/pkg/agent/isolatedharness"
)

// wireIsolatedHarness attaches the gate to the router-owned service used by
// scheduled and webhook dispatch. It is opt-in for isolated runtime startup.
func wireIsolatedHarness(svc *service.AutopilotService, pools ...*pgxpool.Pool) (*isolatedharness.Harness, error) {
	if svc == nil {
		return nil, fmt.Errorf("autopilot service is required")
	}
	if !strings.EqualFold(strings.TrimSpace(os.Getenv("MULTICA_ISOLATED_HARNESS")), "true") {
		return nil, nil
	}
	h, err := isolatedharness.New(isolatedharness.SimulatorConfig())
	if err != nil {
		return nil, fmt.Errorf("create isolated dispatch harness: %w", err)
	}
	if path := strings.TrimSpace(os.Getenv("MULTICA_ISOLATED_HARNESS_REGISTRATIONS")); path != "" {
		if strings.TrimSpace(os.Getenv("MULTICA_ISOLATED_HARNESS_DB_PROJECT_ID")) != "" {
			return nil, fmt.Errorf("registration file and DB project cannot both be configured")
		}
		if err := h.LoadRegistrations(path); err != nil {
			return nil, fmt.Errorf("load isolated dispatch registrations: %w", err)
		}
	}
	if projectID := strings.TrimSpace(os.Getenv("MULTICA_ISOLATED_HARNESS_DB_PROJECT_ID")); projectID != "" {
		if len(pools) == 0 {
			return nil, fmt.Errorf("DB-backed isolated harness requires database pool")
		}
		if err := loadIsolatedHarnessFromDB(context.Background(), pools[0], h, projectID); err != nil {
			return nil, err
		}
	}
	svc.SetDispatchAdmission(h.AdmissionFunc())
	return h, nil
}

// loadIsolatedHarnessFromDB builds the owner-approved registration set from
// research_issue_binding. It deliberately requires a project ID and only reads
// rows with an assigned agent. The harness remains in-memory and side-effect
// free.
func loadIsolatedHarnessFromDB(ctx context.Context, pool *pgxpool.Pool, h *isolatedharness.Harness, projectID string) error {
	if pool == nil || h == nil || strings.TrimSpace(projectID) == "" {
		return fmt.Errorf("pool, harness, and project ID are required")
	}
	rows, err := pool.Query(ctx, `
		SELECT n.id::text, COALESCE(n.parent_node_id::text, ''), n.title, n.summary,
		       b.issue_id::text, i.assignee_id::text, p.manager_issue_id::text
		FROM research_issue_binding b
		JOIN proposition_nodes n ON n.id = b.node_id
		JOIN issue i ON i.id = b.issue_id
		JOIN project p ON p.id = b.project_id
		WHERE b.project_id = $1::uuid AND i.assignee_id IS NOT NULL
		ORDER BY n.parent_node_id NULLS FIRST, n.id, b.issue_id`, projectID)
	if err != nil {
		return fmt.Errorf("query isolated registrations: %w", err)
	}
	defer rows.Close()
	type row struct{ node, parent, title, summary, issue, agent, manager string }
	var records []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.node, &r.parent, &r.title, &r.summary, &r.issue, &r.agent, &r.manager); err != nil {
			return fmt.Errorf("scan isolated registration: %w", err)
		}
		records = append(records, r)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read isolated registrations: %w", err)
	}
	if len(records) == 0 {
		return fmt.Errorf("no assigned issues found for isolated project %s", projectID)
	}
	// The query orders parents first, while this stable sort also handles UUID
	// ordering differences across PostgreSQL versions.
	sort.SliceStable(records, func(i, j int) bool { return records[i].parent == "" && records[j].parent != "" })
	for _, r := range records {
		role := isolatedharness.RoleWorker
		if r.issue == r.manager {
			role = isolatedharness.RoleNodeManager
		}
		deliverable := r.summary
		if strings.TrimSpace(deliverable) == "" {
			deliverable = r.title
		}
		spec := isolatedharness.NodeSpec{Goal: r.title, Deliverable: deliverable, Acceptance: "DB-backed issue completes", Dependency: "registered parent", StopCondition: "explicit stop condition"}
		if err := h.Register(isolatedharness.Registration{NodeID: r.node, ParentNodeID: r.parent, Node: spec, IssueID: r.issue, AgentID: r.agent, Role: role}); err != nil {
			return fmt.Errorf("register DB issue %s: %w", r.issue, err)
		}
	}
	return h.ValidateTree()
}
