package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

var coordinationWindows = []string{"24h", "3d", "7d"}

func newProjectCoordinationCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "coordination <project>",
		Short: "Show where requests between a project's conversations stopped or wait",
		Long: "Read the recorded requests, decisions and messages between the conversations of a project, and where each one stands. This starts no work and changes nothing.\n\n" +
			"By default only unresolved exchanges are listed, however old (up to 30 days), with the conversations they connect. --all adds settled exchanges and runs in the window.\n\n" +
			"basis says how far to trust a state. recorded means a stored record proves it. inferred means no response was found 15 minutes after the run that read the request ended, so read the conversation before acting. " +
			"incomplete means nothing can be concluded. When truncated or restricted is true, or summary.unknown is above 0, an empty list does not mean that nothing is stuck. " +
			"Plain @mentions are listed as messages at most and are never judged as unanswered.",
		Args: exactArgs(1),
		RunE: runProjectCoordination,
	}
	cmd.Flags().String("window", "24h", "Period for settled exchanges and runs: 24h, 3d or 7d")
	cmd.Flags().Bool("all", false, "Include settled exchanges and runs")
	cmd.Flags().String("output", "json", "Output format: json")
	return cmd
}

func runProjectCoordination(cmd *cobra.Command, args []string) error {
	window := mustString(cmd, "window")
	if !slices.Contains(coordinationWindows, window) {
		return fmt.Errorf("--window must be 24h, 3d or 7d")
	}
	all, err := cmd.Flags().GetBool("all")
	if err != nil {
		return err
	}
	return projectJSONRequest(cmd, args[0], func(ctx context.Context, client *cli.APIClient, path string, result *json.RawMessage) error {
		if err := client.GetJSON(ctx, path+"/coordination?window="+window, result); err != nil || all {
			return err
		}
		*result, err = openCoordination(*result)
		return err
	})
}

// openCoordination keeps what still needs something to happen, or cannot be
// judged, and the conversations at its ends. Everything else passes through, so
// the completeness flags always reach the reader.
func openCoordination(raw json.RawMessage) (json.RawMessage, error) {
	var view map[string]json.RawMessage
	var rows struct {
		Conversations []json.RawMessage `json:"conversations"`
		Exchanges     []json.RawMessage `json:"exchanges"`
		Waits         []struct {
			IssueID string `json:"issue_id"`
		} `json:"waits"`
	}
	if err := json.Unmarshal(raw, &view); err != nil {
		return nil, fmt.Errorf("read project coordination: %w", err)
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("read project coordination: %w", err)
	}
	named := make(map[string]bool)
	for _, wait := range rows.Waits {
		named[wait.IssueID] = true
	}
	exchanges := []json.RawMessage{}
	for _, row := range rows.Exchanges {
		var exchange struct{ State, From, To string }
		if err := json.Unmarshal(row, &exchange); err != nil {
			return nil, fmt.Errorf("read exchange: %w", err)
		}
		// Only states known to be settled are dropped. A new one stays visible.
		if slices.Contains([]string{"answered", "note", "settling"}, exchange.State) {
			continue
		}
		exchanges = append(exchanges, row)
		named[exchange.From], named[exchange.To] = true, true
	}
	conversations := []json.RawMessage{}
	for _, row := range rows.Conversations {
		var conversation struct{ ID string }
		if err := json.Unmarshal(row, &conversation); err != nil {
			return nil, fmt.Errorf("read conversation: %w", err)
		}
		if named[conversation.ID] {
			conversations = append(conversations, row)
		}
	}
	delete(view, "runs")
	var err error
	if view["exchanges"], err = json.Marshal(exchanges); err != nil {
		return nil, err
	}
	if view["conversations"], err = json.Marshal(conversations); err != nil {
		return nil, err
	}
	return json.Marshal(view)
}
