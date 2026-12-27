package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

func init() {
	projectCmd.AddCommand(newProjectManagerCommand())
}

func newProjectManagerCommand() *cobra.Command {
	manager := &cobra.Command{Use: "manager", Short: "Manage the project's agent coordinator"}
	manager.AddCommand(&cobra.Command{
		Use: "set <project> <agent>", Short: "Assign or replace the project manager (owner/admin)",
		Args: exactArgs(2), RunE: runProjectManagerSet,
	}, &cobra.Command{
		Use: "clear <project>", Short: "Remove the project manager without deleting memory (owner/admin)",
		Args: exactArgs(1), RunE: runProjectManagerSet,
	})
	memory := &cobra.Command{Use: "memory", Short: "Read or append project manager memory revisions (owner/admin, or the manager agent in its manager run)"}
	get := &cobra.Command{
		Use: "get <project>", Short: "Read the current memory or a historical revision as JSON",
		Args: exactArgs(1), RunE: runProjectManagerMemoryGet,
	}
	get.Flags().Int64("revision", 0, "Historical revision (positive integer); omit for latest")
	put := &cobra.Command{
		Use: "put <project>", Short: "Append a revision without overwriting another editor's changes",
		Args: exactArgs(1), RunE: runProjectManagerMemoryPut,
	}
	put.Flags().String("body-file", "", "UTF-8 text file to save as manager memory (up to 64 KiB)")
	put.Flags().Int64("expected-revision", 0, "Current revision from memory get (0 for new memory)")
	put.Flags().String("note", "", "Why this revision was made (up to 500 characters), kept in the history")
	_ = put.MarkFlagRequired("body-file")
	_ = put.MarkFlagRequired("expected-revision")
	history := &cobra.Command{
		Use: "history <project>", Short: "List memory revisions newest first: revision, editor, note, size, time",
		Args: exactArgs(1), RunE: runProjectManagerMemoryHistory,
	}
	history.Flags().Int64("limit", 50, "Maximum revisions to list (1-200)")
	history.Flags().Int64("before", 0, "List revisions older than this one (paging)")
	memory.AddCommand(get, put, history)
	manager.AddCommand(memory)
	return manager
}

func projectManagerPath(ctx context.Context, client *cli.APIClient, input string) (string, error) {
	project, err := resolveProjectID(ctx, client, input)
	if err != nil {
		return "", fmt.Errorf("resolve project: %w", err)
	}
	return "/api/projects/" + project.ID + "/manager", nil
}

func runProjectManagerSet(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(cmd.Context())
	defer cancel()
	path, err := projectManagerPath(ctx, client, args[0])
	if err != nil {
		return err
	}
	var id *string
	if len(args) == 2 {
		if strings.TrimSpace(args[1]) == "" {
			return fmt.Errorf("agent name or ID is required")
		}
		resolved, err := resolveAgent(ctx, client, args[1])
		if err != nil {
			return err
		}
		id = &resolved
	}
	var result map[string]any
	if err := client.PutJSON(ctx, path, map[string]any{"manager_agent_id": id}, &result); err != nil {
		return fmt.Errorf("update project manager: %w", err)
	}
	return cli.PrintJSON(cmd.OutOrStdout(), result)
}

func runProjectManagerMemoryGet(cmd *cobra.Command, args []string) error {
	revision, _ := cmd.Flags().GetInt64("revision")
	if cmd.Flags().Changed("revision") && revision <= 0 {
		return fmt.Errorf("--revision must be a positive integer")
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(cmd.Context())
	defer cancel()
	path, err := projectManagerPath(ctx, client, args[0])
	if err != nil {
		return err
	}
	path += "/memory"
	if revision > 0 {
		path += "?revision=" + strconv.FormatInt(revision, 10)
	}
	var result map[string]any
	if err := client.GetJSON(ctx, path, &result); err != nil {
		return fmt.Errorf("get project manager memory: %w", err)
	}
	return cli.PrintJSON(cmd.OutOrStdout(), result)
}

func runProjectManagerMemoryPut(cmd *cobra.Command, args []string) error {
	revision, _ := cmd.Flags().GetInt64("expected-revision")
	if revision < 0 {
		return fmt.Errorf("--expected-revision must be a non-negative integer")
	}
	bodyFile, _ := cmd.Flags().GetString("body-file")
	file, err := os.Open(bodyFile)
	if err != nil {
		return fmt.Errorf("open memory file: %w", err)
	}
	defer file.Close()
	const maxBody = 64 << 10
	body, err := io.ReadAll(io.LimitReader(file, maxBody+1))
	if err != nil {
		return fmt.Errorf("read memory file: %w", err)
	}
	if len(body) > maxBody || !utf8.Valid(body) {
		return fmt.Errorf("memory file must be UTF-8 text up to 64 KiB")
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(cmd.Context())
	defer cancel()
	path, err := projectManagerPath(ctx, client, args[0])
	if err != nil {
		return err
	}
	note, _ := cmd.Flags().GetString("note")
	payload := map[string]any{"expected_revision": revision, "body": string(body)}
	if strings.TrimSpace(note) != "" {
		payload["note"] = note
	}
	var result map[string]any
	if err := client.PutJSON(ctx, path+"/memory", payload, &result); err != nil {
		return fmt.Errorf("update project manager memory: %w", err)
	}
	return cli.PrintJSON(cmd.OutOrStdout(), result)
}

func runProjectManagerMemoryHistory(cmd *cobra.Command, args []string) error {
	limit, _ := cmd.Flags().GetInt64("limit")
	before, _ := cmd.Flags().GetInt64("before")
	if limit <= 0 || limit > 200 {
		return fmt.Errorf("--limit must be between 1 and 200")
	}
	if cmd.Flags().Changed("before") && before <= 0 {
		return fmt.Errorf("--before must be a positive integer")
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(cmd.Context())
	defer cancel()
	path, err := projectManagerPath(ctx, client, args[0])
	if err != nil {
		return err
	}
	path += "/memory/revisions?limit=" + strconv.FormatInt(limit, 10)
	if before > 0 {
		path += "&before=" + strconv.FormatInt(before, 10)
	}
	var result map[string]any
	if err := client.GetJSON(ctx, path, &result); err != nil {
		return fmt.Errorf("list project manager memory revisions: %w", err)
	}
	return cli.PrintJSON(cmd.OutOrStdout(), result)
}
