package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

var agentDispatchCmd = &cobra.Command{
	Use:   "dispatch",
	Short: "Show each agent's active work, recent outcomes and allowance for choosing a worker",
	Long: `Read-only view for choosing which agent takes an issue.

For every agent you can see: its capability description, active runs, runs that completed, failed or were
cancelled in the window, the distinct issues those runs touched, and the
subscription allowance its runtime provider draws on. Repeated runs on one
issue add runs, not issues. finished_issues counts issues whose status is now
done or in_review. An allowance status other than "available" means the
reading is unknown, neither full nor exhausted ("unknown" is an account read
without any metered remaining value); an available reading at 0% is
exhausted. Agents on one account share one allowance.

Choose by capability and task domain before workload or allowance.
This command changes nothing. Assign through "multica issue assign" or
"multica issue update" as usual.`,
	RunE: runAgentDispatch,
}

func init() {
	agentCmd.AddCommand(agentDispatchCmd)
	agentDispatchCmd.Flags().Int("days", 7, "Outcome window in days (1-30)")
	agentDispatchCmd.Flags().Int("recent", 5, "Recent terminal runs listed per agent in JSON (0-20)")
	agentDispatchCmd.Flags().String("output", "table", "Output format: table or json")
}

type dispatchCLIWindow struct {
	Name      string   `json:"name"`
	Remaining *float64 `json:"remaining"`
	ResetsAt  *string  `json:"resets_at"`
}

type dispatchCLISource struct {
	Source     string             `json:"source"`
	Account    string             `json:"account"`
	Group      string             `json:"group"`
	Status     string             `json:"status"`
	Error      string             `json:"error"`
	ReadAt     *string            `json:"read_at"`
	Incomplete bool               `json:"incomplete"`
	Tightest   *dispatchCLIWindow `json:"tightest"`
}

type dispatchCLIAgent struct {
	AgentID         string  `json:"agent_id"`
	Name            string  `json:"name"`
	Description     string  `json:"description"`
	RuntimeProvider *string `json:"runtime_provider"`
	RuntimeStatus   *string `json:"runtime_status"`
	Active          struct {
		QueuedRuns  int `json:"queued_runs"`
		RunningRuns int `json:"running_runs"`
		Issues      int `json:"issues"`
	} `json:"active"`
	Outcomes struct {
		CompletedRuns   int `json:"completed_runs"`
		FailedRuns      int `json:"failed_runs"`
		CancelledRuns   int `json:"cancelled_runs"`
		CompletedIssues int `json:"completed_issues"`
		FailedIssues    int `json:"failed_issues"`
		FinishedIssues  int `json:"finished_issues"`
	} `json:"outcomes"`
	Allowance struct {
		Sources []dispatchCLISource `json:"sources"`
	} `json:"allowance"`
}

type dispatchCLIView struct {
	Window struct {
		Days int `json:"days"`
	} `json:"window"`
	Agents []dispatchCLIAgent `json:"agents"`
	Shared []struct {
		Key        string   `json:"key"`
		Status     string   `json:"status"`
		Incomplete bool     `json:"incomplete"`
		AgentIDs   []string `json:"agent_ids"`
	} `json:"shared_allowance"`
}

func runAgentDispatch(cmd *cobra.Command, _ []string) error {
	days, _ := cmd.Flags().GetInt("days")
	recent, _ := cmd.Flags().GetInt("recent")
	if days < 1 || days > 30 {
		return fmt.Errorf("--days must be from 1 to 30")
	}
	if recent < 0 || recent > 20 {
		return fmt.Errorf("--recent must be from 0 to 20")
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	if client.WorkspaceID == "" {
		if _, err := requireWorkspaceID(cmd); err != nil {
			return err
		}
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	params := url.Values{}
	params.Set("days", strconv.Itoa(days))
	params.Set("recent", strconv.Itoa(recent))
	var raw json.RawMessage
	if err := client.GetJSON(ctx, "/api/agent-dispatch?"+params.Encode(), &raw); err != nil {
		return fmt.Errorf("agent dispatch view: %w", err)
	}
	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, raw)
	}
	var view dispatchCLIView
	if err := json.Unmarshal(raw, &view); err != nil {
		return fmt.Errorf("agent dispatch view: unreadable response: %w", err)
	}
	printDispatchTable(os.Stdout, view)
	return nil
}

func printDispatchTable(w io.Writer, view dispatchCLIView) {
	headers := []string{"AGENT", "PROVIDER", "RUNTIME", "RUNNING", "QUEUED",
		fmt.Sprintf("DONE %dd (RUNS/ISSUES)", view.Window.Days), "FINISHED", "FAILED (RUNS/ISSUES)", "CANCELLED", "ALLOWANCE"}
	rows := make([][]string, 0, len(view.Agents))
	for _, a := range view.Agents {
		o := a.Outcomes
		rows = append(rows, []string{
			a.Name,
			derefOr(a.RuntimeProvider, "-"),
			derefOr(a.RuntimeStatus, "-"),
			strconv.Itoa(a.Active.RunningRuns),
			strconv.Itoa(a.Active.QueuedRuns),
			fmt.Sprintf("%d/%d", o.CompletedRuns, o.CompletedIssues),
			strconv.Itoa(o.FinishedIssues),
			fmt.Sprintf("%d/%d", o.FailedRuns, o.FailedIssues),
			strconv.Itoa(o.CancelledRuns),
			formatDispatchAllowance(a.Allowance.Sources),
		})
	}
	cli.PrintTable(w, headers, rows)

	for _, a := range view.Agents {
		if description := strings.TrimSpace(a.Description); description != "" {
			fmt.Fprintf(w, "%s: %s\n", a.Name, strings.Join(strings.Fields(description), " "))
		}
	}

	var shared []string
	for _, s := range view.Shared {
		if len(s.AgentIDs) > 1 {
			status := s.Status
			if s.Incomplete {
				status += ", incomplete"
			}
			shared = append(shared, fmt.Sprintf("%s (%s) shared by %d agents", s.Key, status, len(s.AgentIDs)))
		}
	}
	if len(shared) > 0 {
		fmt.Fprintf(w, "\nShared allowance: %s\n", strings.Join(shared, "; "))
	}
	fmt.Fprintln(w, "Choose by capability and task domain first. Read-only: assign with `multica issue assign`. Unknown or stale allowance is neither full nor exhausted.")
}

func formatDispatchAllowance(sources []dispatchCLISource) string {
	if len(sources) == 0 {
		return "unknown"
	}
	parts := make([]string, 0, len(sources))
	for _, s := range sources {
		label := s.Source
		if s.Account != "" {
			label = s.Account
		} else if s.Group != "" {
			label = s.Source + " " + s.Group
		}
		if label == "" {
			label = "no quota source"
		}
		switch {
		case s.Tightest != nil && s.Tightest.Remaining != nil && (s.Status == "available" || s.Status == "stale"):
			percent := fmt.Sprintf("%.0f%%", *s.Tightest.Remaining)
			if left := *s.Tightest.Remaining; left > 0 && left < 1 {
				percent = "<1%"
			}
			text := fmt.Sprintf("%s %s %s", label, percent, s.Tightest.Name)
			if s.Tightest.ResetsAt != nil && *s.Tightest.ResetsAt != "" {
				text += " resets " + *s.Tightest.ResetsAt
			} else {
				text += " reset unknown"
			}
			switch {
			case s.Status == "stale":
				// A stale value says what was left when it was read; only a
				// current zero establishes exhaustion.
				if s.ReadAt != nil && *s.ReadAt != "" {
					text += " (stale, read " + *s.ReadAt + "; current allowance unknown)"
				} else {
					text += " (stale; current allowance unknown)"
				}
			case *s.Tightest.Remaining <= 0:
				text += " (exhausted)"
			}
			if s.Incomplete {
				text += " (incomplete)"
			}
			parts = append(parts, text)
		case s.Status == "unknown" || s.Status == "available":
			parts = append(parts, label+" unknown (no metered reading)")
		default:
			parts = append(parts, label+" "+s.Status)
		}
	}
	return strings.Join(parts, "; ")
}

func derefOr(s *string, def string) string {
	if s == nil || *s == "" {
		return def
	}
	return *s
}
