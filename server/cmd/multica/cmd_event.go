package main

import (
	"net/url"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

var eventCmd = &cobra.Command{Use: "event", Short: "Register, inspect and cancel durable one-shot resource waits", Long: "Use event subscribe from an active issue or direct chat when work depends on a quota, runtime or Compute condition. Record the subscription ID and finish the turn; Multica queues a continuation in the destination conversation when eligible. Capacity observations are advisory, not reservations. See multica guide event for exact conditions and examples."}

func init() {
	eventCmd.GroupID = groupCore
	rootCmd.AddCommand(eventCmd)
	subscribe := &cobra.Command{Use: "subscribe <quota.available|runtime.online|compute.finished|compute.capacity>", Short: "Register a condition that can queue one continuation in the destination conversation", Args: cobra.ExactArgs(1), RunE: runEventSubscribe}
	f := subscribe.Flags()
	f.String("provider", "", "Quota provider of destination agent")
	f.Float64("min-remaining", 0, "Minimum remaining usable quota percentage")
	f.String("runtime-id", "", "Runtime UUID to watch")
	f.String("job-id", "", "Compute job ID in the destination conversation")
	f.String("terminal-state", "", "Compute outcome: succeeded, failed or cancelled (default any)")
	f.String("host", "", "Compute daemon ID or unambiguous hostname")
	f.Float64("min-cores", 0, "Minimum advisory free CPU cores")
	f.Int64("min-memory-bytes", 0, "Minimum advisory available memory bytes")
	f.String("issue", "", "Destination issue ID/key (defaults to the task issue; authorized delegation supported)")
	f.String("chat-session", "", "Destination chat session UUID (human credential)")
	f.String("agent", "", "Destination agent UUID (issue only; delegated target must be assigned)")
	f.String("priority", "", "Priority: urgent, high, medium, low or none")
	f.String("expires-at", "", "Expiry in RFC3339")
	f.String("idempotency-key", "", "Key for safe registration retry")
	eventCmd.AddCommand(subscribe,
		&cobra.Command{Use: "list", Short: "List visible waiting events", Args: cobra.NoArgs, RunE: runEventRead},
		&cobra.Command{Use: "waiting", Short: "List visible current resource waits and retry reasons", Args: cobra.NoArgs, RunE: runEventRead},
		&cobra.Command{Use: "status <subscription-id>", Short: "Show condition, evidence, outcome and continuation task ID", Args: cobra.ExactArgs(1), RunE: runEventRead},
		&cobra.Command{Use: "cancel <subscription-id>", Short: "Cancel a still-waiting event or retry", Args: cobra.ExactArgs(1), RunE: runEventRead},
		&cobra.Command{Use: "priority <event-id> <priority>", Short: "Change waiting event priority", Args: cobra.ExactArgs(2), RunE: runEventRead})
}

func runEventSubscribe(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(cmd.Context())
	defer cancel()
	condition := map[string]any{"kind": args[0]}
	for _, flag := range []struct{ cli, wire string }{
		{"provider", "provider"}, {"runtime-id", "runtime_id"}, {"job-id", "job_id"}, {"terminal-state", "terminal_state"}, {"host", "host"},
	} {
		if value, _ := cmd.Flags().GetString(flag.cli); value != "" {
			condition[flag.wire] = value
		}
	}
	for _, flag := range []struct{ cli, wire string }{{"min-remaining", "min_remaining"}, {"min-cores", "min_cores"}} {
		if cmd.Flags().Changed(flag.cli) {
			value, _ := cmd.Flags().GetFloat64(flag.cli)
			condition[flag.wire] = value
		}
	}
	if cmd.Flags().Changed("min-memory-bytes") {
		value, _ := cmd.Flags().GetInt64("min-memory-bytes")
		condition["min_memory_bytes"] = value
	}
	body := map[string]any{"condition": condition}
	for _, flag := range []struct{ cli, wire string }{
		{"issue", "issue_id"}, {"chat-session", "chat_session_id"}, {"agent", "agent_id"}, {"expires-at", "expires_at"}, {"idempotency-key", "idempotency_key"}, {"priority", "priority"},
	} {
		if value, _ := cmd.Flags().GetString(flag.cli); value != "" {
			body[flag.wire] = value
		}
	}
	var result any
	if err = client.PostJSON(ctx, "/api/events", body, &result); err != nil {
		return err
	}
	return cli.PrintJSON(cmd.OutOrStdout(), result)
}

func runEventRead(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(cmd.Context())
	defer cancel()
	path := "/api/events"
	if cmd.Name() == "waiting" || cmd.Name() == "list" {
		path += "/waiting"
	} else if cmd.Name() == "cancel" || cmd.Name() == "priority" {
		path += "/waiting/" + url.PathEscape(args[0])
	} else if len(args) > 0 {
		path += "/" + url.PathEscape(args[0])
	}
	var result any
	if cmd.Name() == "cancel" {
		err = client.DeleteJSONResponse(ctx, path, &result)
	} else if cmd.Name() == "priority" {
		err = client.PatchJSON(ctx, path, map[string]string{"priority": args[1]}, &result)
	} else {
		err = client.GetJSON(ctx, path, &result)
	}
	if err != nil {
		return err
	}
	return cli.PrintJSON(cmd.OutOrStdout(), result)
}
