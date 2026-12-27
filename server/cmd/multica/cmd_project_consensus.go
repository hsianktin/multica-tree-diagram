package main

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

func newProjectConsensusCommand() *cobra.Command {
	pool := &cobra.Command{Use: "consensus", Short: "Read and contribute to a Research project's consensus pool"}
	pool.PersistentFlags().String("output", "json", "Output format: json")
	list := &cobra.Command{Use: "list <project>", Short: "List entries, node references and edges", Args: exactArgs(1)}
	get := &cobra.Command{Use: "get <project> <entity-id>", Short: "Read a consensus entry", Args: exactArgs(2)}
	search := &cobra.Command{Use: "search <project> <query>", Short: "Search by meaning (requires embeddings, otherwise use list)", Args: exactArgs(2)}
	create := &cobra.Command{Use: "create <project>", Short: "Record a finding with its source node", Args: exactArgs(1)}
	for _, cmd := range []*cobra.Command{search, create} {
		cmd.Flags().String("type", "", "ASSUMPTION, LEMMA, DEAD_END or ARTIFACT")
	}
	search.Flags().String("status", "", "Filter by valid, stale, refuted or dead_end")
	search.Flags().Int("limit", 20, "Maximum matches (1–100)")
	create.Flags().String("title", "", "Entry title")
	create.Flags().String("summary", "", "Markdown evidence and limitations")
	create.Flags().String("source-node", "", "Source node ID")
	create.Flags().StringSlice("cite", nil, "Additional cited node ID (repeatable)")
	for _, flag := range []string{"type", "title", "source-node"} {
		_ = create.MarkFlagRequired(flag)
	}
	for _, cmd := range []*cobra.Command{list, get, search, create} {
		cmd.RunE = func(cmd *cobra.Command, args []string) error {
			return projectJSONRequest(cmd, args[0], func(ctx context.Context, client *cli.APIClient, path string, result *json.RawMessage) error {
				path += "/consensus"
				switch cmd {
				case list:
					return client.GetJSON(ctx, path, result)
				case get:
					return client.GetJSON(ctx, path+"/"+url.PathEscape(args[1]), result)
				case search:
					limit, _ := cmd.Flags().GetInt("limit")
					return client.PostJSON(ctx, path+"/search", map[string]any{"query": args[1], "entity_type": strings.ToUpper(mustString(cmd, "type")), "status": mustString(cmd, "status"), "limit": limit}, result)
				default:
					cited, _ := cmd.Flags().GetStringSlice("cite")
					return client.PostJSON(ctx, path, map[string]any{"entity_type": strings.ToUpper(mustString(cmd, "type")), "title": mustString(cmd, "title"), "summary": mustString(cmd, "summary"), "source_node_id": mustString(cmd, "source-node"), "cited_node_ids": cited}, result)
				}
			})
		}
		pool.AddCommand(cmd)
	}
	return pool
}
