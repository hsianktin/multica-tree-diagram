package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSelectTreeIssues(t *testing.T) {
	tree := json.RawMessage(`{
		"node_states": {"a": "blocked", "b": "idle", "c": "running"},
		"nodes": [{"id": "a", "title": "A"}, {"id": "b", "title": "B", "issue_id": "done"}, {"id": "c", "title": "C"}, {"id": "d", "title": "Proved"}],
		"issue_activity": [
			{"issue_id": "main", "node_id": "a", "binding": "manager", "work_state": "idle"},
			{"issue_id": "stuck", "node_id": "a", "binding": "direct", "work_state": "blocked", "status": "blocked"},
			{"issue_id": "done", "node_id": "b", "binding": "direct", "work_state": "", "status": "done"},
			{"issue_id": "quiet", "node_id": "c", "binding": "inherited", "work_state": "idle", "status": "in_progress"},
			{"issue_id": "busy", "node_id": "c", "binding": "direct", "work_state": "running", "status": "in_progress"}]}`)
	pick := func(states []string, node string) (issues, nodes string, counts map[string]int) {
		t.Helper()
		raw, err := selectTreeIssues(tree, states, node)
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			Counts map[string]int
			Issues []struct {
				IssueID   string `json:"issue_id"`
				NodeTitle string `json:"node_title"`
			}
			Nodes []struct {
				NodeID string `json:"node_id"`
			} `json:"nodes_without_open_issues"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		for _, i := range out.Issues {
			issues += i.IssueID + "@" + i.NodeTitle + " "
		}
		for _, n := range out.Nodes {
			nodes += n.NodeID + " "
		}
		return issues, nodes, out.Counts
	}
	issues, nodes, counts := pick([]string{"idle", "blocked"}, "")
	if issues != "stuck@A quiet@C " || nodes != "b " || counts["idle"] != 1 || counts["blocked"] != 1 || counts["running"] != 1 {
		t.Fatalf("issues %q, nodes %q, counts %v", issues, nodes, counts)
	}
	if issues, nodes, _ := pick([]string{"running"}, "c"); issues != "busy@C " || nodes != "" {
		t.Fatalf("node filter: issues %q, nodes %q", issues, nodes)
	}
	if _, err := selectTreeIssues(tree, treeWorkStates, "missing"); err == nil {
		t.Fatal("an unknown node looked like an empty result")
	}
	if _, err := selectTreeIssues(json.RawMessage(`{"nodes": []}`), treeWorkStates, ""); err == nil || !strings.Contains(err.Error(), "work states") {
		t.Fatalf("older server: %v", err)
	}
}
