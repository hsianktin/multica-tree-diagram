package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/agentquota"
	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

var issueScheduleCmd = &cobra.Command{
	Use: "schedule <issue-id>", Short: "Schedule a one-shot issue run on an agent", Args: cobra.ExactArgs(1), RunE: runIssueSchedule,
}

func init() {
	issueCmd.AddCommand(issueScheduleCmd)
	issueScheduleCmd.Flags().String("agent", "", "Agent name or ID (required)")
	issueScheduleCmd.Flags().String("at", "", "Start time in RFC3339, including timezone")
	issueScheduleCmd.Flags().String("after-quota", "", "Use the server quota snapshot and wait for exhausted provider windows to reset")
	issueScheduleCmd.Flags().String("output", "json", "Output format: json or table")
}

// Wait for every blocking text window on the earliest usable account.
// Unknown or stale readings cannot establish a safe start time.
func quotaStartTime(snapshot agentquota.Response, provider string, now time.Time) (time.Time, error) {
	status := snapshot.Providers[snapshot.Source]
	if !snapshot.Configured || snapshot.Error != "" || status.Stale || status.Error != "" {
		return time.Time{}, fmt.Errorf("quota unavailable or stale; use --at with an explicit time")
	}
	var earliest time.Time
	for _, account := range snapshot.Accounts {
		if account.Provider != provider || account.Error != "" {
			continue
		}
		ready := now
		if account.Resets != nil && account.Resets.Until != "" {
			until, err := time.Parse(time.RFC3339, account.Resets.Until)
			if err != nil {
				continue
			}
			if until.After(ready) {
				ready = until
			}
		}
		known := false
		for _, w := range account.Windows {
			if w.Aside || w.Unlimited || (w.Text != nil && !*w.Text) || (w.Lane != "" && w.Lane != "text") {
				continue
			}
			if w.RemainingMissing || (w.Display != nil && strings.EqualFold(strings.TrimSpace(*w.Display), "unknown")) || w.Remaining < 0 || w.Remaining > 100 {
				known = false
				break
			}
			known = true
			if w.Remaining > 0 {
				continue
			}
			if w.ResetsAt == nil {
				known = false
				break
			}
			reset, err := time.Parse(time.RFC3339, *w.ResetsAt)
			if err != nil || !reset.After(now) {
				known = false
				break
			}
			if reset.After(ready) {
				ready = reset
			}
		}
		if known && (earliest.IsZero() || ready.Before(earliest)) {
			earliest = ready
		}
	}
	if earliest.IsZero() {
		return time.Time{}, fmt.Errorf("no reliable quota/reset data for %s; use --at with an explicit time", provider)
	}
	return earliest.Add(time.Minute), nil
}

func runIssueSchedule(cmd *cobra.Command, args []string) error {
	agent, _ := cmd.Flags().GetString("agent")
	atRaw, _ := cmd.Flags().GetString("at")
	provider, _ := cmd.Flags().GetString("after-quota")
	if agent == "" {
		return fmt.Errorf("--agent is required")
	}
	if (atRaw == "") == (provider == "") {
		return fmt.Errorf("provide exactly one of --at or --after-quota")
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(cmd.Context())
	defer cancel()
	var at time.Time
	if atRaw != "" {
		at, err = time.Parse(time.RFC3339, atRaw)
		if err != nil {
			return fmt.Errorf("--at must be RFC3339 with timezone: %w", err)
		}
	} else {
		var snapshot agentquota.Response
		if err := client.GetJSON(ctx, "/api/agent-quota", &snapshot); err != nil {
			return fmt.Errorf("read server quota: %w", err)
		}
		at, err = quotaStartTime(snapshot, strings.ToLower(strings.TrimSpace(provider)), time.Now())
		if err != nil {
			return err
		}
	}
	if !at.After(time.Now()) {
		return fmt.Errorf("start time must be in the future")
	}
	issue, err := resolveIssueRef(ctx, client, args[0])
	if err != nil {
		return err
	}
	agentID, err := resolveAgent(ctx, client, agent)
	if err != nil {
		return err
	}
	var task map[string]any
	if err := client.PostJSON(ctx, "/api/issues/"+issue.ID+"/schedule", map[string]any{"agent_id": agentID, "run_at": at.UTC().Format(time.RFC3339)}, &task); err != nil {
		return fmt.Errorf("schedule issue: %w", err)
	}
	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, task)
	}
	fmt.Fprintf(os.Stdout, "Scheduled task %s on agent %s for %s\n", strVal(task, "id"), agentID, at.Format(time.RFC3339))
	return nil
}
