package isolatedharness

import "testing"

func validPacket(decision string) DecisionPacket {
	return DecisionPacket{
		Decision:          decision,
		Rationale:         "observed evidence supports the decision",
		Evidence:          "artifact and run record",
		GoalReview:        "node and issue goals were reviewed",
		IssueGoal:         "the issue goal was evaluated",
		OutcomeAssessment: "the claimed purpose was assessed",
		OverallImpact:     "the result advances the overall goal",
		NextAction:        "advance the single canonical path",
		Recipient:         "main-agent",
		BlockerOwner:      "none",
		CanResolve:        "yes",
		UserNotification:  "not required",
	}
}

func packetTo(decision, recipient string) DecisionPacket {
	p := validPacket(decision)
	p.Recipient = recipient
	return p
}

func spec(goal string) NodeSpec {
	return NodeSpec{
		Goal:          goal,
		Deliverable:   "one auditable artifact",
		Acceptance:    "check passes",
		Dependency:    "parent evidence",
		StopCondition: "stop on acceptance or blocker",
	}
}

func newTreeHarness(t *testing.T) *Harness {
	t.Helper()
	h, err := New(SimulatorConfig())
	if err != nil {
		t.Fatal(err)
	}
	if err := h.RegisterNode("root", "", spec("root objective")); err != nil {
		t.Fatal(err)
	}
	if err := h.RegisterNode("node", "root", spec("work objective")); err != nil {
		t.Fatal(err)
	}
	if err := h.BindIssueToNode("node", "i"); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestTenEventsKeepCanonicalBindingAndSingleActiveRun(t *testing.T) {
	h, err := New(SimulatorConfig())
	if err != nil {
		t.Fatal(err)
	}
	if err := h.RegisterNode("root", "", spec("root")); err != nil {
		t.Fatal(err)
	}
	if err := h.BindIssueToNode("root", "issue"); err != nil {
		t.Fatal(err)
	}
	var first Result
	for i := 0; i < 10; i++ {
		r := h.Handle(Event{
			ID:      string(rune('a' + i)),
			IssueID: "issue",
			AgentID: "agent",
			Role:    RoleWorker,
			Kind:    "notification",
		})
		if r.Error != nil {
			t.Fatal(r.Error)
		}
		if i == 0 {
			first = r
			continue
		}
		if r.Binding.ThreadID != first.Binding.ThreadID || r.Binding.ContextID != first.Binding.ContextID {
			t.Fatalf("event %d created a new binding", i)
		}
		if r.Run.ID != first.Run.ID {
			t.Fatalf("event %d created run %s instead of reusing %s", i, r.Run.ID, first.Run.ID)
		}
	}
	if _, ok := h.ActiveRun("issue", "agent"); !ok {
		t.Fatal("run is not active")
	}
}

func TestBlockedRequiresExplicitResolutionAndHandoffSchema(t *testing.T) {
	h := newTreeHarness(t)
	start := h.Handle(Event{ID: "start", IssueID: "i", AgentID: "a", Role: RoleWorker, Kind: "notification"})
	if start.Error != nil {
		t.Fatal(start.Error)
	}
	if r := h.Handle(Event{ID: "block-no-packet", IssueID: "i", AgentID: "a", Role: RoleWorker, Kind: "blocked"}); r.Error == nil {
		t.Fatal("blocked event without structured handoff was accepted")
	}
	blocked := h.Handle(Event{ID: "b", IssueID: "i", AgentID: "a", Role: RoleWorker, Kind: "blocked", Packet: validPacket("request_recovery")})
	if blocked.Error != nil {
		t.Fatal(blocked.Error)
	}
	if _, ok := h.ActiveRun("i", "a"); ok {
		t.Fatal("blocked issue still has an active run")
	}
	if r := h.Handle(Event{ID: "x", IssueID: "i", AgentID: "a", Role: RoleWorker, Kind: "notification"}); r.Error == nil || !r.Rejected {
		t.Fatal("blocked issue dispatched without an explicit decision")
	}
	if r := h.Handle(Event{ID: "resume-no-packet", IssueID: "i", AgentID: "a", Role: RoleWorker, Kind: "resume"}); r.Error == nil {
		t.Fatal("resume without structured handoff was accepted")
	}
	// Recovery is a node-manager decision and must target the canonical parent
	// (main-agent for a root-owned issue, packet recipient is root's child here).
	resume := h.Handle(Event{ID: "r", IssueID: "i", AgentID: "a", Role: RoleWorker, Kind: "resume", Packet: validPacket("resume")})
	if resume.Error != nil {
		t.Fatal(resume.Error)
	}
	if err := h.ValidateHandoff(DecisionPacket{}); err == nil {
		t.Fatal("invalid packet accepted")
	}
}

func TestDuplicateEventIsIdempotent(t *testing.T) {
	h := newTreeHarness(t)
	e := Event{ID: "same", IssueID: "i", AgentID: "a", Role: RoleWorker, Kind: "notification"}
	h.Handle(e)
	r := h.Handle(e)
	if !r.Duplicate || !r.Coalesced {
		t.Fatal("duplicate was not coalesced")
	}
	if r.Run.ID == "" {
		t.Fatal("duplicate lost the original run")
	}
}

func TestAdmissionFuncUsesHarnessGates(t *testing.T) {
	h := newTreeHarness(t)
	admit := h.AdmissionFunc()
	if err := admit(t.Context(), "dispatch-1", "i", "a", "dispatch"); err != nil {
		t.Fatalf("first dispatch admission: %v", err)
	}
	if err := admit(t.Context(), "dispatch-1", "i", "a", "dispatch"); err != nil {
		t.Fatalf("duplicate admission should coalesce: %v", err)
	}
}

func TestRoleNamespacesDoNotShareThreadsAndConcurrentBindingIsRejected(t *testing.T) {
	h := newTreeHarness(t)
	worker := h.Handle(Event{ID: "w", IssueID: "i", AgentID: "a", Role: RoleWorker, Kind: "notification"})
	if worker.Error != nil {
		t.Fatal(worker.Error)
	}
	manager := h.Handle(Event{ID: "m", IssueID: "i", AgentID: "a", Role: RoleNodeManager, Kind: "notification"})
	if manager.Error == nil || !manager.Rejected {
		t.Fatal("second active binding on the same issue was not rejected")
	}
	if manager.Binding.ThreadID == worker.Binding.ThreadID || manager.Binding.ContextID == worker.Binding.ContextID {
		t.Fatal("worker and node-manager shared a canonical thread/context namespace")
	}
}

func TestNodeMayOwnManyIssuesWhileIssueHasExactlyOneNodeAndOrphansAreRejected(t *testing.T) {
	h, _ := New(SimulatorConfig())
	if err := h.RegisterNode("node-1", "", spec("objective 1")); err != nil {
		t.Fatal(err)
	}
	if err := h.RegisterNode("node-2", "", spec("objective 2")); err == nil {
		t.Fatal("second root was accepted")
	}
	if err := h.RegisterNode("node-2", "node-1", spec("objective 2")); err != nil {
		t.Fatal(err)
	}
	if err := h.BindIssueToNode("node-1", "issue-a"); err != nil {
		t.Fatal(err)
	}
	if err := h.BindIssueToNode("node-1", "issue-b"); err != nil {
		t.Fatalf("node rejected a second concrete issue: %v", err)
	}
	if err := h.BindIssueToNode("node-1", "issue-a"); err != nil {
		t.Fatalf("idempotent binding failed: %v", err)
	}
	if err := h.BindIssueToNode("node-2", "issue-a"); err == nil {
		t.Fatal("issue was bound to two nodes")
	}
	if err := h.BindIssueToNode("node-2", "issue-c"); err != nil {
		t.Fatal(err)
	}
	if err := h.ValidateTree(); err != nil {
		t.Fatal(err)
	}
	if !h.nodes["node-1"].IssueIDs["issue-a"] || !h.nodes["node-1"].IssueIDs["issue-b"] {
		t.Fatal("node-1 did not retain both bound issues")
	}
	if h.nodes["node-2"].IssueIDs["issue-c"] != true || h.nodes["node-2"].IssueIDs["issue-a"] {
		t.Fatal("node-2 issue bindings are inconsistent")
	}
	if r := h.Handle(Event{ID: "orphan", IssueID: "orphan-issue", AgentID: "a", Role: RoleWorker, Kind: "notification"}); r.Error == nil || r.Violations[0].Code != "orphan_issue" {
		t.Fatalf("orphan event not rejected: %+v", r)
	}
}

func TestTwoIssuesOnOneNodeHaveIndependentCanonicalContexts(t *testing.T) {
	h, _ := New(SimulatorConfig())
	if err := h.RegisterNode("node-1", "", spec("shared macro objective")); err != nil {
		t.Fatal(err)
	}
	for _, issue := range []string{"issue-a", "issue-b"} {
		if err := h.BindIssueToNode("node-1", issue); err != nil {
			t.Fatal(err)
		}
	}
	a := h.Handle(Event{ID: "a", IssueID: "issue-a", AgentID: "same-agent", Role: RoleWorker, Kind: "notification"})
	b := h.Handle(Event{ID: "b", IssueID: "issue-b", AgentID: "same-agent", Role: RoleWorker, Kind: "notification"})
	if a.Error != nil || b.Error != nil {
		t.Fatalf("events rejected: a=%v b=%v", a.Error, b.Error)
	}
	if a.Binding.ThreadID == b.Binding.ThreadID || a.Binding.ContextID == b.Binding.ContextID {
		t.Fatal("two issues on one node shared a canonical thread/context")
	}
	if a.Run.ID == b.Run.ID {
		t.Fatal("two issues on one node shared a run")
	}
	if a.Binding.NodeID != "node-1" || b.Binding.NodeID != "node-1" {
		t.Fatal("issue bindings did not retain their shared node")
	}
	if _, ok := h.ActiveRun("issue-a", "same-agent"); !ok {
		t.Fatal("issue-a run is not active")
	}
	if _, ok := h.ActiveRun("issue-b", "same-agent"); !ok {
		t.Fatal("issue-b run is not active")
	}
}

func TestNodeContractRequiresAllFieldsAndExistingParent(t *testing.T) {
	h, _ := New(SimulatorConfig())
	if err := h.RegisterNode("root", "", spec("root")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"goal", "deliverable", "acceptance", "dependency", "stop_condition"} {
		bad := spec("child")
		switch name {
		case "goal":
			bad.Goal = " "
		case "deliverable":
			bad.Deliverable = ""
		case "acceptance":
			bad.Acceptance = ""
		case "dependency":
			bad.Dependency = ""
		case "stop_condition":
			bad.StopCondition = ""
		}
		if err := h.RegisterNode("child-"+name, "root", bad); err == nil {
			t.Fatalf("node missing %s was accepted", name)
		}
	}
	if err := h.RegisterNode("orphan", "missing-parent", spec("orphan")); err == nil {
		t.Fatal("child with missing parent was accepted")
	}
}

func TestDuplicateSuccessorAndCycleAreRejected(t *testing.T) {
	h, _ := New(SimulatorConfig())
	for _, id := range []string{"root", "a", "b", "c"} {
		parent := ""
		if id != "root" {
			parent = "root"
		}
		if err := h.RegisterNode(id, parent, spec(id)); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.SetSuccessor("a", "b"); err != nil {
		t.Fatal(err)
	}
	if err := h.SetSuccessor("a", "b"); err != nil {
		t.Fatal("idempotent successor failed")
	}
	if err := h.SetSuccessor("a", "c"); err == nil {
		t.Fatal("alternate successor was accepted")
	}
	if err := h.SetSuccessor("c", "b"); err == nil {
		t.Fatal("duplicate successor target was accepted")
	}
	if err := h.SetSuccessor("b", "a"); err == nil {
		t.Fatal("successor cycle was accepted")
	}
}

func TestNodeManagerOnlyHandsOffToCanonicalParentOrMainAgent(t *testing.T) {
	h, _ := New(SimulatorConfig())
	if err := h.RegisterNode("root", "", spec("root")); err != nil {
		t.Fatal(err)
	}
	if err := h.RegisterNode("child", "root", spec("child")); err != nil {
		t.Fatal(err)
	}
	if err := h.BindIssueToNode("root", "root-issue"); err != nil {
		t.Fatal(err)
	}
	if err := h.BindIssueToNode("child", "child-issue"); err != nil {
		t.Fatal(err)
	}
	rootBad := h.Handle(Event{ID: "root-bad", IssueID: "root-issue", AgentID: "m", Role: RoleNodeManager, Kind: "review", Packet: packetTo("accept", "node-manager:child")})
	if rootBad.Error == nil || rootBad.Violations[0].Code != "noncanonical_handoff" {
		t.Fatalf("root manager handoff to non-main-agent accepted: %+v", rootBad)
	}
	rootOK := h.Handle(Event{ID: "root-ok", IssueID: "root-issue", AgentID: "m", Role: RoleNodeManager, Kind: "review", Packet: packetTo("accept", "main-agent")})
	if rootOK.Error != nil {
		t.Fatal(rootOK.Error)
	}
	childBad := h.Handle(Event{ID: "child-bad", IssueID: "child-issue", AgentID: "m2", Role: RoleNodeManager, Kind: "review", Packet: packetTo("accept", "main-agent")})
	if childBad.Error == nil || childBad.Violations[0].Code != "noncanonical_handoff" {
		t.Fatalf("child manager handoff directly to main-agent accepted: %+v", childBad)
	}
	childOK := h.Handle(Event{ID: "child-ok", IssueID: "child-issue", AgentID: "m2", Role: RoleNodeManager, Kind: "review", Packet: packetTo("accept", "node-manager:root")})
	if childOK.Error != nil {
		t.Fatal(childOK.Error)
	}
}

func TestRegistrationResolvesProductionRoleAndKeepsNodeManyIssues(t *testing.T) {
	h, err := New(SimulatorConfig())
	if err != nil {
		t.Fatal(err)
	}
	s := NodeSpec{Goal: "goal", Deliverable: "deliverable", Acceptance: "acceptance", Dependency: "dependency", StopCondition: "stop"}
	for _, issue := range []string{"issue-a", "issue-b"} {
		if err := h.Register(Registration{NodeID: "node", Node: s, IssueID: issue, AgentID: "manager", Role: RoleNodeManager}); err != nil {
			t.Fatal(err)
		}
	}
	admit := h.AdmissionFunc()
	if err := admit(t.Context(), "event-a", "issue-a", "manager", "notification"); err != nil {
		t.Fatal(err)
	}
	if err := admit(t.Context(), "event-b", "issue-b", "manager", "notification"); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.BindingForRole("issue-a", "manager", RoleNodeManager); !ok {
		t.Fatal("registered role did not create canonical binding")
	}
	if err := admit(t.Context(), "event-c", "issue-a", "unknown", "dispatch"); err == nil {
		t.Fatal("unregistered agent was admitted")
	}
}
