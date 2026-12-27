package main

import (
	"os"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
)

func TestWireIsolatedHarnessRequiresExplicitFlag(t *testing.T) {
	t.Setenv("MULTICA_ISOLATED_HARNESS", "")
	svc := &service.AutopilotService{}
	h, err := wireIsolatedHarness(svc)
	if err != nil || h != nil || svc.DispatchAdmission != nil {
		t.Fatalf("harness unexpectedly enabled without isolated flag: harness=%v err=%v", h, err)
	}
}

func TestWireIsolatedHarnessAttachesToLiveService(t *testing.T) {
	t.Setenv("MULTICA_ISOLATED_HARNESS", "true")
	svc := &service.AutopilotService{}
	h, err := wireIsolatedHarness(svc)
	if err != nil {
		t.Fatal(err)
	}
	if h == nil || svc.DispatchAdmission == nil {
		t.Fatal("isolated harness was not attached to the live service")
	}
	if err := svc.DispatchAdmission(t.Context(), "DEMO1-3594", "issue-3594", "agent-3594", "dispatch"); err == nil {
		t.Fatal("unbound production replay event was admitted")
	}
}

func TestWireIsolatedHarnessLoadsControlledRegistrations(t *testing.T) {
	t.Setenv("MULTICA_ISOLATED_HARNESS", "true")
	file := t.TempDir() + "/registrations.json"
	if err := os.WriteFile(file, []byte(`[{"NodeID":"node-1","Node":{"Goal":"g","Deliverable":"d","Acceptance":"a","Dependency":"dep","StopCondition":"stop"},"IssueID":"issue-1","AgentID":"agent-1","Role":"worker"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MULTICA_ISOLATED_HARNESS_REGISTRATIONS", file)
	svc := &service.AutopilotService{}
	h, err := wireIsolatedHarness(svc)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.DispatchAdmission(t.Context(), "event-1", "issue-1", "agent-1", "dispatch"); err != nil {
		t.Fatalf("registered dispatch rejected: %v", err)
	}
	if _, ok := h.Binding("issue-1", "agent-1"); !ok {
		t.Fatal("registration did not bind issue")
	}
}

func TestWireIsolatedHarnessLoadsDevelopmentWorkflowGroup(t *testing.T) {
	t.Setenv("MULTICA_ISOLATED_HARNESS", "true")
	file := t.TempDir() + "/registrations.json"
	registrations := []byte(`[
  {"NodeID":"workflow-group-root","Node":{"Goal":"development replay","Deliverable":"root and child issue workflow","Acceptance":"all gates pass","Dependency":"parent issue","StopCondition":"explicit stop"},"IssueID":"root-issue","AgentID":"agent-1","Role":"worker"},
  {"NodeID":"workflow-group-root","Node":{"Goal":"development replay","Deliverable":"root and child issue workflow","Acceptance":"all gates pass","Dependency":"parent issue","StopCondition":"explicit stop"},"IssueID":"child-a","AgentID":"agent-1","Role":"worker"},
  {"NodeID":"workflow-group-root","Node":{"Goal":"development replay","Deliverable":"root and child issue workflow","Acceptance":"all gates pass","Dependency":"parent issue","StopCondition":"explicit stop"},"IssueID":"child-b","AgentID":"agent-1","Role":"worker"}
]`)
	if err := os.WriteFile(file, registrations, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MULTICA_ISOLATED_HARNESS_REGISTRATIONS", file)
	svc := &service.AutopilotService{}
	h, err := wireIsolatedHarness(svc)
	if err != nil {
		t.Fatal(err)
	}
	for _, issue := range []string{"root-issue", "child-a", "child-b"} {
		if err := svc.DispatchAdmission(t.Context(), "event-"+issue, issue, "agent-1", "dispatch"); err != nil {
			t.Fatalf("development workflow issue %s rejected: %v", issue, err)
		}
	}
	if _, ok := h.Binding("child-a", "agent-1"); !ok {
		t.Fatal("child issue did not retain its own canonical binding")
	}
}
