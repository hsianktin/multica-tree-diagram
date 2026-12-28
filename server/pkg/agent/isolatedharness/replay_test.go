package isolatedharness

import (
	"encoding/json"
	"os"
	"testing"
)

// demo13594FailureEvents replays the failure sequence recorded on DEMO1-3594:
// multiple top-level root threads, duplicate root runs, a run overlapping a
// blocked child, duplicate accept, and a handoff missing required fields.
func demo13594FailureEvents() []Event {
	return []Event{
		{ID: "root-82f9", IssueID: "DEMO1-3595", AgentID: "simulator", Role: RoleMainAgent, Kind: "dispatch"},
		{ID: "root-07d8", IssueID: "DEMO1-3595", AgentID: "simulator", Role: RoleMainAgent, Kind: "notification", ThreadID: "example-thread"},
		{ID: "childA-result", IssueID: "DEMO1-3596", AgentID: "simulator", Role: RoleWorker, Kind: "result", Packet: validPacket("accept_result")},
		{ID: "childB-run", IssueID: "DEMO1-3597", AgentID: "simulator", Role: RoleWorker, Kind: "dispatch"},
		{ID: "childB-blocked", IssueID: "DEMO1-3597", AgentID: "simulator", Role: RoleWorker, Kind: "blocked", Packet: validPacket("request_recovery")},
		{ID: "childB-dup-dispatch", IssueID: "DEMO1-3597", AgentID: "simulator", Role: RoleWorker, Kind: "dispatch"},
		{ID: "childA-accept", IssueID: "DEMO1-3596", AgentID: "simulator", Role: RoleWorker, Kind: "accept", Packet: validPacket("accept_result")},
		{ID: "childA-dup-accept", IssueID: "DEMO1-3596", AgentID: "simulator", Role: RoleWorker, Kind: "accept", Packet: validPacket("accept_result")},
		{ID: "childA-missing-fields", IssueID: "DEMO1-3596", AgentID: "simulator", Role: RoleWorker, Kind: "result"},
		{ID: "childB-recovery", IssueID: "DEMO1-3597", AgentID: "simulator", Role: RoleNodeManager, Kind: "recovery", Packet: packetTo("resume", "node-manager:DEMO1-3595")},
		{ID: "childB-resumed-dispatch", IssueID: "DEMO1-3597", AgentID: "simulator", Role: RoleWorker, Kind: "dispatch"},
		{ID: "root-82f9", IssueID: "DEMO1-3595", AgentID: "simulator", Role: RoleMainAgent, Kind: "dispatch"},
		{ID: "root-other-role", IssueID: "DEMO1-3595", AgentID: "simulator", Role: RoleNodeManager, Kind: "dispatch"},
	}
}

func newDEMO13594Harness(t *testing.T) *Harness {
	t.Helper()
	h, err := New(SimulatorConfig())
	if err != nil {
		t.Fatal(err)
	}
	if err := h.RegisterNode("DEMO1-3595", "", spec("root: demonstrate single canonical progression")); err != nil {
		t.Fatal(err)
	}
	if err := h.RegisterNode("DEMO1-3596", "DEMO1-3595", spec("child-A: produce first artifact")); err != nil {
		t.Fatal(err)
	}
	if err := h.RegisterNode("DEMO1-3597", "DEMO1-3595", spec("child-B: consume child-A artifact")); err != nil {
		t.Fatal(err)
	}
	for node, issue := range map[string]string{"DEMO1-3595": "DEMO1-3595", "DEMO1-3596": "DEMO1-3596", "DEMO1-3597": "DEMO1-3597"} {
		if err := h.BindIssueToNode(node, issue); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.SetSuccessor("DEMO1-3596", "DEMO1-3597"); err != nil {
		t.Fatal(err)
	}
	if err := h.ValidateTree(); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestReplayDEMO13594FailureEventsOutputsViolations(t *testing.T) {
	h := newDEMO13594Harness(t)
	report, err := h.Replay(demo13594FailureEvents())
	if err != nil {
		t.Fatal(err)
	}

	if report.Events != 13 {
		t.Fatalf("events=%d, want 13", report.Events)
	}
	if report.Threads != report.Bindings {
		t.Fatalf("threads=%d bindings=%d: canonical bindings must each own exactly one thread", report.Threads, report.Bindings)
	}
	if report.Runs != 4 {
		t.Fatalf("runs=%d, want 4 (root, child-A, child-B, child-B after resume)", report.Runs)
	}
	if report.Duplicates != 1 || report.Accepted != 1 {
		t.Fatalf("duplicates=%d accepted=%d, want 1 and 1", report.Duplicates, report.Accepted)
	}
	if report.Rejected != 4 {
		t.Fatalf("rejected=%d, want 4", report.Rejected)
	}

	wantCodes := map[string]bool{
		"duplicate_thread":       false,
		"dispatch_while_blocked": false,
		"duplicate_accept":       false,
		"invalid_handoff":        false,
		"duplicate_event":        false,
		"concurrent_run":         false,
	}
	for _, v := range report.Violations {
		if _, ok := wantCodes[v.Code]; ok {
			wantCodes[v.Code] = true
		}
	}
	for code, seen := range wantCodes {
		if !seen {
			t.Fatalf("missing violation code %q in %+v", code, report.Violations)
		}
	}

	rootRun, ok := h.ActiveRun("DEMO1-3595", "simulator")
	if !ok || rootRun.ID != "run-1" {
		t.Fatalf("root active run=%+v ok=%v, want original run-1", rootRun, ok)
	}
	childBRun, ok := h.ActiveRun("DEMO1-3597", "simulator")
	if !ok || childBRun.ID != "run-4" {
		t.Fatalf("child-B active run=%+v ok=%v, want resumed run-4", childBRun, ok)
	}
}

// AuditReport is the machine-readable DEMO1-3594 rerun record for DEMO1-3600.
type AuditReport struct {
	Issue         string            `json:"issue"`
	SourceDemo    string            `json:"source_demo"`
	Config        Config            `json:"config"`
	Nodes         []Node            `json:"nodes"`
	IssueBindings map[string]string `json:"issue_bindings"`
	Replay        ReplayReport      `json:"replay"`
	Gates         []AuditGate       `json:"gates"`
	AllGatesPass  bool              `json:"all_gates_pass"`
}

type AuditGate struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail"`
}

// auditNodeManyIssuesProbe verifies the confirmed design: a node represents a
// macro objective and owns many concrete issues, each issue belongs to exactly
// one node, and each issue retains its own canonical (issue, agent, role)
// context even when sharing a node.
func auditNodeManyIssuesProbe() (bool, string) {
	h, err := New(SimulatorConfig())
	if err != nil {
		return false, err.Error()
	}
	if err := h.RegisterNode("macro-node", "", spec("shared macro objective")); err != nil {
		return false, err.Error()
	}
	if err := h.RegisterNode("other-node", "macro-node", spec("other objective")); err != nil {
		return false, err.Error()
	}
	for _, issue := range []string{"issue-1", "issue-2"} {
		if err := h.BindIssueToNode("macro-node", issue); err != nil {
			return false, "node rejected second issue: " + err.Error()
		}
	}
	if err := h.BindIssueToNode("other-node", "issue-1"); err == nil {
		return false, "issue accepted across two nodes"
	}
	a := h.Handle(Event{ID: "p1", IssueID: "issue-1", AgentID: "agent", Role: RoleWorker, Kind: "notification"})
	b := h.Handle(Event{ID: "p2", IssueID: "issue-2", AgentID: "agent", Role: RoleWorker, Kind: "notification"})
	if a.Error != nil || b.Error != nil {
		return false, "probe events rejected"
	}
	if a.Binding.ThreadID == b.Binding.ThreadID || a.Binding.ContextID == b.Binding.ContextID || a.Run.ID == b.Run.ID {
		return false, "two issues on one node shared thread/context/run"
	}
	if err := h.ValidateTree(); err != nil {
		return false, err.Error()
	}
	return true, "one node owns issue-1 and issue-2; issue-1 rejected on another node; issues keep independent canonical thread/context/run"
}

func AuditDEMO13594(t *testing.T) (AuditReport, *Harness) {
	t.Helper()
	h := newDEMO13594Harness(t)
	report, err := h.Replay(demo13594FailureEvents())
	if err != nil {
		t.Fatal(err)
	}
	nodes := make([]Node, 0)
	for _, id := range []string{"DEMO1-3595", "DEMO1-3596", "DEMO1-3597"} {
		nodes = append(nodes, h.nodes[id])
	}
	bindings := map[string]string{}
	for issue, node := range h.issueNodes {
		bindings[issue] = node
	}
	treeErr := h.ValidateTree()

	codes := map[string]int{}
	for _, v := range report.Violations {
		codes[v.Code]++
	}
	allNodesComplete := len(h.missingNodeFieldsLocked()) == 0
	multiIssueOK, multiIssueDetail := auditNodeManyIssuesProbe()
	rootRun, rootActive := h.ActiveRun("DEMO1-3595", "simulator")
	childRun, childActive := h.ActiveRun("DEMO1-3597", "simulator")
	singleActive := rootActive && childActive && rootRun.ID == "run-1" && childRun.ID == "run-4"
	canonicalThreads := report.Threads == report.Bindings && report.Bindings == 5
	gates := []AuditGate{
		{"node_contract_complete", allNodesComplete, "all root/child nodes define goal, deliverable, acceptance, dependency, stop_condition"},
		{"node_many_issues_issue_single_node", multiIssueOK, multiIssueDetail},
		{"no_orphans", treeErr == nil, "single root, every child has a registered parent, every event issue is bound to a node"},
		{"unique_successor", treeErr == nil && h.nodes["DEMO1-3596"].SuccessorID == "DEMO1-3597", "exactly one successor edge child-A -> child-B, no duplicate target or cycle"},
		{"canonical_thread_and_context", canonicalThreads, "threads == bindings == 5; no duplicate top-level thread"},
		{"single_active_run", singleActive, "root run-1 and resumed child-B run-4 remain the only active runs; concurrent bindings rejected"},
		{"duplicate_delivery_and_accept", codes["duplicate_event"] == 1 && codes["duplicate_accept"] == 1, "duplicate event coalesced; second accept rejected"},
		{"blocked_dispatch_freeze", codes["dispatch_while_blocked"] == 1, "dispatch during blocked rejected until explicit recovery"},
		{"mandatory_handoff_schema", codes["invalid_handoff"] == 1, "result without required packet fields rejected"},
		{"canonical_node_manager_handoff", codes["noncanonical_handoff"] == 0, "node-manager recovery targeted canonical parent node-manager:DEMO1-3595"},
		{"concurrent_binding_rejected", codes["concurrent_run"] == 1, "second role/binding on an issue with active run rejected"},
	}
	allPass := true
	for _, g := range gates {
		if !g.Passed {
			allPass = false
		}
	}
	return AuditReport{
		Issue: "DEMO1-3600", SourceDemo: "DEMO1-3594", Config: h.config,
		Nodes: nodes, IssueBindings: bindings, Replay: report, Gates: gates, AllGatesPass: allPass,
	}, h
}

func TestDEMO13594AuditReport(t *testing.T) {
	audit, _ := AuditDEMO13594(t)
	for _, g := range audit.Gates {
		if !g.Passed {
			t.Errorf("gate %s failed: %s", g.Name, g.Detail)
		}
	}
	if !audit.AllGatesPass {
		t.Fatal("audit gates did not all pass")
	}
	if out := os.Getenv("HARNESS_AUDIT_REPORT"); out != "" {
		data, err := json.MarshalIndent(audit, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(out, append(data, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
