package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

func init() {
	projectCmd.AddCommand(newProjectTreeCommand(), newProjectConsensusCommand(), newProjectReportsCommand(), newProjectFilesCommand(), newProjectPinCommand(), newProjectCoordinationCommand())
}

func newProjectTreeCommand() *cobra.Command {
	tree := &cobra.Command{Use: "tree", Short: "Work with a Research project's proposition tree"}
	tree.PersistentFlags().String("output", "json", "Output format: json")
	list := &cobra.Command{Use: "list <project>", Short: "List nodes, gates, issue activity, runs and active compute jobs as JSON", Args: exactArgs(1), RunE: runProjectTreeList}
	create := &cobra.Command{Use: "create <project>", Short: "Name the default root or create a root node", Long: "Name the default root or create a root node. Agents need the project manager role.", Args: exactArgs(1), RunE: runProjectTreeCreate}
	branch := &cobra.Command{Use: "branch <project> <parent-node-id>", Short: "Create a branch below a node", Long: "Create a branch below a node. Agents need the project manager role or must be assigned to the issue linked to the parent node or one of its ancestors (node manager). Other agents ask that node manager to create it.", Args: exactArgs(2), RunE: runProjectTreeCreate}
	for _, cmd := range []*cobra.Command{create, branch} {
		cmd.Flags().String("title", "", "Node title")
		cmd.Flags().String("summary", "", "Node summary")
		cmd.Flags().String("issue", "", "Existing issue in this project to link by identifier or UUID")
		_ = cmd.MarkFlagRequired("title")
	}
	branch.Flags().String("relation", "SUBSET", "Branch relation. SUBSET is independent exploration. AND, OR and REFUTATION are logical gates")
	for _, action := range []struct{ name, effect string }{
		{"move", "Move the source subtree under the target, keeping node IDs and children"},
		{"merge", "Absorb the source into the target, preserving its history and children"},
		{"demote", "Keep or create an issue for the source and move its children to the target. The target must have a linked issue"},
	} {
		cmd := &cobra.Command{
			Use:   action.name + " <project> <source-node-id> <target-node-id>",
			Short: action.effect,
			Long:  action.effect + ". Use full node UUIDs from tree list in the same project. The source cannot be the root and the target must be outside the source subtree. This preserves evidence and starts no work.",
			Args:  exactArgs(3),
			RunE:  runProjectTreeReorganize,
		}
		if action.name == "move" {
			cmd.Flags().String("relation", "SUBSET", "Relation to the new parent (SUBSET, AND, OR, or REFUTATION)")
		}
		tree.AddCommand(cmd)
	}
	run := &cobra.Command{Use: "run <project> <node-id>", Short: "Queue an agent run in a node", Args: exactArgs(2), RunE: runProjectTreeRun}
	run.Flags().String("agent", "", "Agent name or ID for an unlinked node")
	run.Flags().String("issue", "", "Existing issue in this project to link and run by identifier or UUID")
	run.MarkFlagsMutuallyExclusive("agent", "issue")
	messages := &cobra.Command{Use: "messages <project> <node-id|main>", Short: "Read a node or the shared Main Agent conversation as JSON", Args: exactArgs(2), RunE: runProjectTreeMessages}
	conclude := &cobra.Command{Use: "conclude <project> <node-id> <proved|refuted>", Short: "Record an evidence-backed verdict on a scientific proposition",
		Long: "Record an evidence-backed verdict on a scientific proposition. Track execution work in a child issue created with --parent and mark that issue done when delivered. Review any open nodes named in a pruning conflict before confirming with --prune-open.", Args: exactArgs(3), RunE: runProjectTreeConclude}
	conclude.Flags().String("evidence", "", "Supporting result to save in the node conversation before notifying its parent")
	conclude.Flags().Bool("prune-open", false, "Confirm pruning of open logical branches and cancellation of their agent runs")
	reopen := &cobra.Command{
		Use:   "reopen <project> <node-id> [node-id...]",
		Short: "Reopen proved, refuted, or pruned nodes without starting runs",
		Long:  "Reopen selected nodes in one transaction. Include closed ancestors unless the branch is a SUBSET of a concluded root. Restoring a pruned node in a refuted AND route requires reopening the refuted members of that route in the same request. Directly linked issues move to in_progress. Evidence, saved reports, and progress on pruned nodes are retained. Use tree run separately to start work.",
		Args:  cobra.MinimumNArgs(2),
		RunE:  runProjectTreeReopen,
	}
	reopen.Flags().String("reason", "", "Reason to record in each reopened node's conversation")
	share := &cobra.Command{Use: "sync <project> <node-id> <message-id>", Short: "Share one saved agent reply with Main Agent without starting a run", Args: exactArgs(3), RunE: func(cmd *cobra.Command, args []string) error {
		return projectJSONRequest(cmd, args[0], func(ctx context.Context, client *cli.APIClient, path string, result *json.RawMessage) error {
			return client.PostJSON(ctx, path+"/steer", map[string]any{"node_id": args[1], "source_message_id": args[2], "sync_to_main": true}, result)
		})
	}}
	summary := &cobra.Command{Use: "summary <project> <node-id>", Short: "Save Markdown if the original summary still matches", Args: exactArgs(2)}
	summary.Flags().String("base-file", "", "Original summary, including exact whitespace")
	summary.Flags().String("file", "", "New Markdown summary")
	_ = summary.MarkFlagRequired("base-file")
	_ = summary.MarkFlagRequired("file")
	summary.RunE = func(cmd *cobra.Command, args []string) error {
		base, err := os.ReadFile(mustString(cmd, "base-file"))
		if err != nil {
			return err
		}
		next, err := os.ReadFile(mustString(cmd, "file"))
		if err != nil {
			return err
		}
		return projectJSONRequest(cmd, args[0], func(ctx context.Context, client *cli.APIClient, path string, result *json.RawMessage) error {
			return client.PatchJSON(ctx, path+"/nodes/"+url.PathEscape(args[1])+"/summary", map[string]string{"summary_base": string(base), "summary": string(next)}, result)
		})
	}
	for _, action := range []struct{ name, args, method, short string }{
		{"progress", "", http.MethodGet, "Read progress from followed sibling nodes"},
		{"follow", " <source-node-id>", http.MethodPut, "Follow a sibling node's progress from the receiving node"},
		{"unfollow", " <source-node-id>", http.MethodDelete, "Stop following a sibling node's progress"},
		{"milestone", " <comment-id>", http.MethodPost, "Publish an existing comment as a milestone for followers"},
	} {
		argCount := 2
		if action.args != "" {
			argCount = 3
		}
		tree.AddCommand(&cobra.Command{
			Use: action.name + " <project> <node-id>" + action.args, Short: action.short, Args: exactArgs(argCount),
			RunE: func(cmd *cobra.Command, args []string) error {
				return projectJSONRequest(cmd, args[0], func(ctx context.Context, client *cli.APIClient, path string, result *json.RawMessage) error {
					path += "/nodes/" + url.PathEscape(args[1]) + "/progress"
					if action.method != http.MethodGet {
						*result = json.RawMessage(`{"ok":true}`)
					}
					switch action.method {
					case http.MethodGet:
						return client.GetJSON(ctx, path, result)
					case http.MethodPut:
						return client.PutJSON(ctx, path+"/follows/"+url.PathEscape(args[2]), nil, nil)
					case http.MethodDelete:
						return client.DeleteJSON(ctx, path+"/follows/"+url.PathEscape(args[2]))
					default:
						return client.PostJSON(ctx, path+"/milestones/"+url.PathEscape(args[2]), nil, nil)
					}
				})
			},
		})
	}
	tree.AddCommand(list, newProjectTreeIssuesCommand(), create, branch, run, messages, share, conclude, reopen, summary)
	return tree
}

func projectJSONRequest(cmd *cobra.Command, projectRef string, request func(context.Context, *cli.APIClient, string, *json.RawMessage) error) error {
	if mustString(cmd, "output") != "json" {
		return fmt.Errorf("This command supports only --output json")
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(cmd.Context())
	defer cancel()
	project, err := resolveProjectID(ctx, client, projectRef)
	if err != nil {
		return fmt.Errorf("resolve project: %w", err)
	}
	var result json.RawMessage
	if err := request(ctx, client, "/api/projects/"+project.ID, &result); err != nil {
		return err
	}
	return cli.PrintJSON(cmd.OutOrStdout(), result)
}

func runProjectTreeList(cmd *cobra.Command, args []string) error {
	return projectJSONRequest(cmd, args[0], func(ctx context.Context, client *cli.APIClient, path string, result *json.RawMessage) error {
		if err := client.GetJSON(ctx, path+"/tree", result); err != nil {
			return err
		}
		taskID := os.Getenv("MULTICA_TASK_ID")
		if taskID == "" {
			return nil
		}
		return annotateTreeCurrentRun(result, taskID)
	})
}

// Keep active_task_ids as raw IDs for callers that consume the JSON contract.
func annotateTreeCurrentRun(result *json.RawMessage, taskID string) error {
	var tree map[string]json.RawMessage
	if err := json.Unmarshal(*result, &tree); err != nil {
		return err
	}
	for _, key := range []string{"issue_activity", "live_runs"} {
		raw, present := tree[key]
		if !present {
			continue
		}
		var entries []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &entries); err != nil {
			return err
		}
		for _, entry := range entries {
			var active []string
			if key == "issue_activity" {
				if raw := entry["active_task_ids"]; raw != nil {
					if err := json.Unmarshal(raw, &active); err != nil {
						return err
					}
				}
			} else if raw := entry["task_id"]; raw != nil && entry["job_id"] == nil {
				var id string
				if err := json.Unmarshal(raw, &id); err != nil {
					return err
				}
				active = []string{id}
			}
			if slices.Contains(active, taskID) {
				entry["this_run_task_id"], _ = json.Marshal(taskID)
			}
		}
		tree[key], _ = json.Marshal(entries)
	}
	out, err := json.Marshal(tree)
	*result = out
	return err
}

func runProjectTreeMessages(cmd *cobra.Command, args []string) error {
	return projectJSONRequest(cmd, args[0], func(ctx context.Context, client *cli.APIClient, path string, result *json.RawMessage) error {
		path += "/messages"
		if args[1] != "main" {
			path += "?node_id=" + url.QueryEscape(args[1])
		}
		return client.GetJSON(ctx, path, result)
	})
}

func runProjectTreeCreate(cmd *cobra.Command, args []string) error {
	return projectJSONRequest(cmd, args[0], func(ctx context.Context, client *cli.APIClient, path string, result *json.RawMessage) error {
		path += "/nodes"
		if len(args) == 2 {
			path += "/" + url.PathEscape(args[1]) + "/branches"
		}
		body := map[string]string{"title": mustString(cmd, "title"), "summary": mustString(cmd, "summary")}
		if len(args) == 2 {
			body["relation_type"] = strings.ToUpper(strings.TrimSpace(mustString(cmd, "relation")))
		}
		if ref := mustString(cmd, "issue"); ref != "" {
			issue, err := resolveIssueRef(ctx, client, ref)
			if err != nil {
				return fmt.Errorf("resolve issue: %w", err)
			}
			body["issue_id"] = issue.ID
		}
		return client.PostJSON(ctx, path, body, result)
	})
}

func runProjectTreeRun(cmd *cobra.Command, args []string) error {
	return projectJSONRequest(cmd, args[0], func(ctx context.Context, client *cli.APIClient, path string, result *json.RawMessage) error {
		body := map[string]string{}
		if ref := mustString(cmd, "agent"); ref != "" {
			agent, err := resolveAgent(ctx, client, ref)
			if err != nil {
				return fmt.Errorf("resolve agent: %w", err)
			}
			body["agent_id"] = agent
		}
		if ref := mustString(cmd, "issue"); ref != "" {
			issue, err := resolveIssueRef(ctx, client, ref)
			if err != nil {
				return fmt.Errorf("resolve issue: %w", err)
			}
			body["issue_id"] = issue.ID
		}
		return client.PostJSON(ctx, path+"/nodes/"+url.PathEscape(args[1])+"/runs", body, result)
	})
}

func runProjectTreeConclude(cmd *cobra.Command, args []string) error {
	if args[2] != "proved" && args[2] != "refuted" {
		return fmt.Errorf("conclusion must be proved or refuted")
	}
	return projectJSONRequest(cmd, args[0], func(ctx context.Context, client *cli.APIClient, path string, result *json.RawMessage) error {
		body := map[string]any{"status": args[2]}
		if pruneOpen, _ := cmd.Flags().GetBool("prune-open"); pruneOpen {
			body["prune_open"] = true
		}
		if cmd.Flags().Changed("evidence") {
			body["evidence"] = mustString(cmd, "evidence")
		}
		return client.PatchJSON(ctx, path+"/nodes/"+url.PathEscape(args[1])+"/status", body, result)
	})
}

func runProjectTreeReopen(cmd *cobra.Command, args []string) error {
	body := map[string]any{"node_ids": args[1:]}
	if cmd.Flags().Changed("reason") {
		body["reason"] = mustString(cmd, "reason")
	}
	return projectJSONRequest(cmd, args[0], func(ctx context.Context, client *cli.APIClient, path string, result *json.RawMessage) error {
		if err := client.PostJSON(ctx, path+"/tree/reopen", body, result); err != nil {
			return err
		}
		return verifyReopenedNodes(*result, args[1:])
	})
}

func runProjectTreeReorganize(cmd *cobra.Command, args []string) error {
	action, source, target := cmd.Name(), args[1], args[2]
	if !uuidRegexp.MatchString(source) || !uuidRegexp.MatchString(target) {
		return fmt.Errorf("source and target must be full node UUIDs from project tree list")
	}
	if strings.EqualFold(source, target) {
		return fmt.Errorf("source and target must be different nodes")
	}
	body := map[string]string{"action": action, "node_id": source, "target_id": target}
	if action == "move" && cmd.Flags().Changed("relation") {
		switch relation := strings.ToUpper(strings.TrimSpace(mustString(cmd, "relation"))); relation {
		case "SUBSET", "AND", "OR", "REFUTATION":
			body["relation_type"] = relation
		default:
			return fmt.Errorf("--relation must be SUBSET, AND, OR, or REFUTATION")
		}
	}
	return projectJSONRequest(cmd, args[0], func(ctx context.Context, client *cli.APIClient, path string, result *json.RawMessage) error {
		if err := client.PostJSON(ctx, path+"/tree/reorganize", body, result); err != nil {
			return err
		}
		return verifyTreeReorganization(*result, action, source, target)
	})
}

func verifyTreeReorganization(raw json.RawMessage, action, source, target string) error {
	var receipt struct {
		Action   string          `json:"action"`
		NodeID   string          `json:"node_id"`
		TargetID string          `json:"target_id"`
		IssueID  json.RawMessage `json:"issue_id"`
	}
	invalid := fmt.Errorf("could not confirm tree %s. Check project tree list before retrying", action)
	if json.Unmarshal(raw, &receipt) != nil || receipt.Action != action ||
		!strings.EqualFold(receipt.NodeID, source) || !strings.EqualFold(receipt.TargetID, target) {
		return invalid
	}
	if action == "demote" || string(receipt.IssueID) != "null" {
		var id string
		if json.Unmarshal(receipt.IssueID, &id) != nil || !uuidRegexp.MatchString(id) {
			return invalid
		}
	}
	return nil
}

// Keep the full JSON for callers, but never report a partial or unrelated
// batch as a successful correction.
func verifyReopenedNodes(raw json.RawMessage, requested []string) error {
	var response struct {
		Nodes []struct{ ID, Status string } `json:"nodes"`
	}
	invalid := fmt.Errorf("could not confirm the reopened nodes. Check project tree list before retrying")
	if json.Unmarshal(raw, &response) != nil {
		return invalid
	}
	pending := make(map[string]bool, len(requested))
	for _, id := range requested {
		pending[compactUUID(id)] = true
	}
	for _, node := range response.Nodes {
		id := compactUUID(node.ID)
		if !pending[id] || node.Status != "running" {
			return invalid
		}
		delete(pending, id)
	}
	if len(pending) != 0 {
		return invalid
	}
	return nil
}
