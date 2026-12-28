package main

import (
	"encoding/json"
	"net/url"
	"os"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

func init() {
	cache := &cobra.Command{Use: "cache", Short: "Inspect cache reuse predictions"}
	status := &cobra.Command{Use: "status", Short: "Read workspace cache predictions", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		c, err := newAPIClient(cmd)
		if err != nil {
			return err
		}
		params := url.Values{"format": []string{"summary"}}
		for _, name := range []string{"session", "issue"} {
			v, _ := cmd.Flags().GetString(name)
			if v != "" {
				params.Set(name, v)
			}
		}
		var result json.RawMessage
		if err = c.GetJSON(cmd.Context(), "/api/cache/status?"+params.Encode(), &result); err != nil {
			return err
		}
		return cli.PrintJSON(os.Stdout, result)
	}}
	status.Flags().String("session", "", "Session key or chat ID")
	status.Flags().String("issue", "", "Issue UUID or identifier")
	status.MarkFlagsMutuallyExclusive("session", "issue")
	cache.AddCommand(status)
	rootCmd.AddCommand(cache)
}
