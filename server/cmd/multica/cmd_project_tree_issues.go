package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

var treeWorkStates = []string{"idle", "blocked", "review", "running", "resource_waiting", "queued", "backlog"}

func newProjectTreeIssuesCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "issues <project>",
		Short: "List open issues by work state. Defaults to idle and blocked ones",
		Long: "List the open issues of a Research project by what is happening to them now. running has an executing agent run or compute job on the issue or a sub-issue, resource_waiting has a visible resource wait, queued has pending work, idle is open with no such work, " +
			"and review, blocked and backlog follow the issue status. nodes_without_open_issues lists open nodes in a selected state that have no open issue to resume. This starts no work.",
		Args: exactArgs(1),
		RunE: runProjectTreeIssues,
	}
	cmd.Flags().StringSlice("state", []string{"idle", "blocked"}, "Work states to list, comma-separated: "+strings.Join(treeWorkStates, ", ")+", or all")
	cmd.Flags().String("node", "", "Only issues of this node ID")
	return cmd
}

func runProjectTreeIssues(cmd *cobra.Command, args []string) error {
	states, err := cmd.Flags().GetStringSlice("state")
	if err != nil {
		return err
	}
	if slices.Contains(states, "all") {
		states = treeWorkStates
	}
	for _, state := range states {
		if !slices.Contains(treeWorkStates, state) {
			return fmt.Errorf("--state must be %s, or all", strings.Join(treeWorkStates, ", "))
		}
	}
	node := mustString(cmd, "node")
	return projectJSONRequest(cmd, args[0], func(ctx context.Context, client *cli.APIClient, path string, result *json.RawMessage) error {
		var tree json.RawMessage
		if err := client.GetJSON(ctx, path+"/tree", &tree); err != nil {
			return err
		}
		*result, err = selectTreeIssues(tree, states, node)
		return err
	})
}

type treeIssue struct {
	IssueID        string            `json:"issue_id"`
	Identifier     string            `json:"identifier"`
	Title          string            `json:"title"`
	Status         string            `json:"status"`
	WorkState      string            `json:"work_state"`
	StalledReason  string            `json:"stalled_reason,omitempty"`
	AssigneeType   *string           `json:"assignee_type"`
	AssigneeID     *string           `json:"assignee_id"`
	LastActivityAt string            `json:"last_activity_at"`
	LastTaskID     *string           `json:"last_task_id"`
	LastTaskStatus string            `json:"last_task_status"`
	ActiveTaskIDs  []string          `json:"active_task_ids"`
	ActiveJobs     []json.RawMessage `json:"active_jobs"`
	ResourceWaits  []json.RawMessage `json:"resource_waits,omitempty"`
	Binding        string            `json:"binding"`
	NodeID         string            `json:"node_id"`
	NodeTitle      string            `json:"node_title"`
	NodeState      string            `json:"node_state,omitempty"`
}

type treeIdleNode struct {
	NodeID    string  `json:"node_id"`
	Title     string  `json:"title"`
	NodeState string  `json:"node_state"`
	IssueID   *string `json:"issue_id"`
}

func selectTreeIssues(raw json.RawMessage, states []string, node string) (json.RawMessage, error) {
	var tree struct {
		IssueActivity []treeIssue       `json:"issue_activity"`
		NodeStates    map[string]string `json:"node_states"`
		Nodes         []struct {
			ID      string  `json:"id"`
			Title   string  `json:"title"`
			IssueID *string `json:"issue_id"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(raw, &tree); err != nil {
		return nil, fmt.Errorf("read project tree: %w", err)
	}
	if tree.NodeStates == nil {
		return nil, fmt.Errorf("this server does not report work states. Use `multica project tree list` and check issue_activity")
	}
	titles := make(map[string]string, len(tree.Nodes))
	for _, n := range tree.Nodes {
		titles[n.ID] = n.Title
	}
	if node != "" && titles[node] == "" {
		return nil, fmt.Errorf("node %s is not in this project tree", node)
	}
	out := struct {
		Counts map[string]int `json:"counts"`
		Issues []treeIssue    `json:"issues"`
		Nodes  []treeIdleNode `json:"nodes_without_open_issues"`
	}{Counts: map[string]int{}, Issues: []treeIssue{}, Nodes: []treeIdleNode{}}
	open := make(map[string]bool)
	for _, issue := range tree.IssueActivity {
		if issue.Binding == "manager" || issue.WorkState == "" || (node != "" && issue.NodeID != node) {
			continue
		}
		open[issue.NodeID] = true
		out.Counts[issue.WorkState]++
		if slices.Contains(states, issue.WorkState) {
			issue.NodeTitle, issue.NodeState = titles[issue.NodeID], tree.NodeStates[issue.NodeID]
			out.Issues = append(out.Issues, issue)
		}
	}
	for _, n := range tree.Nodes {
		state := tree.NodeStates[n.ID]
		if !open[n.ID] && slices.Contains(states, state) && (node == "" || n.ID == node) {
			out.Nodes = append(out.Nodes, treeIdleNode{NodeID: n.ID, Title: n.Title, NodeState: state, IssueID: n.IssueID})
		}
	}
	return json.Marshal(out)
}
