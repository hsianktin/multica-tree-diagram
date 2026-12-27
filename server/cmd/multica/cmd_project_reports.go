package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

func newProjectReportsCommand() *cobra.Command {
	reports := &cobra.Command{Use: "reports", Short: "Read and schedule Research project snapshots"}
	reports.PersistentFlags().String("output", "json", "Output format: json")
	list := &cobra.Command{Use: "list <project>", Short: "Show report history, root status and schedule", Args: exactArgs(1)}
	get := &cobra.Command{Use: "get <project> <status|final> <version>", Short: "Read a saved snapshot", Args: exactArgs(3)}
	create := &cobra.Command{Use: "create <project> <status|final>", Short: "Save a snapshot (final requires a root verdict)", Args: exactArgs(2)}
	create.Flags().Int("base-version", 0, "Latest version of this kind, or 0 for the first")
	_ = create.MarkFlagRequired("base-version")
	schedule := &cobra.Command{Use: "schedule <project> <off|hourly|daily|weekly>", Short: "Set the status report schedule", Args: exactArgs(2)}
	for _, cmd := range []*cobra.Command{list, get, create, schedule} {
		cmd.RunE = func(cmd *cobra.Command, args []string) error {
			return projectJSONRequest(cmd, args[0], func(ctx context.Context, client *cli.APIClient, path string, result *json.RawMessage) error {
				path += "/reports"
				if cmd == list {
					return client.GetJSON(ctx, path, result)
				}
				if cmd == schedule {
					hours, ok := map[string]int{"off": 0, "hourly": 1, "daily": 24, "weekly": 168}[args[1]]
					if !ok {
						return fmt.Errorf("schedule must be off, hourly, daily or weekly")
					}
					return client.PutJSON(ctx, path+"/schedule", map[string]int{"hours": hours}, result)
				}
				kind := args[1]
				if kind != "status" && kind != "final" {
					return fmt.Errorf("report kind must be status or final")
				}
				if cmd == get {
					version, err := strconv.ParseInt(args[2], 10, 32)
					if err != nil || version < 1 {
						return fmt.Errorf("version must be a positive integer")
					}
					return client.GetJSON(ctx, fmt.Sprintf("%s/%s/%d", path, kind, version), result)
				}
				base, _ := cmd.Flags().GetInt("base-version")
				if base < 0 {
					return fmt.Errorf("base version cannot be negative")
				}
				return client.PostJSON(ctx, path, map[string]any{"kind": kind, "base_version": base}, result)
			})
		}
		reports.AddCommand(cmd)
	}
	return reports
}
