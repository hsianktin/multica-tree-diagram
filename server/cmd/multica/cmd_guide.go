package main

import (
	"fmt"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/spf13/cobra"
)

var guideCmd = &cobra.Command{
	Use:     "guide [issue|project|research|compute|event] [project-id]",
	GroupID: groupAdditional,
	Short:   "Read an optional agent workflow offline",
	Long:    "Choose a workflow. Use issue for metadata, project for files, coordination, Home and resources, research for nodes, consensus and reports, compute for staging, or event for durable waits. Pass a project ID for tailored examples. Use multica <command> --help for flags.",
	Args:    cobra.MaximumNArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return cmd.Help()
		}
		id := "PROJECT_ID"
		if len(args) > 1 {
			if args[0] != "project" && args[0] != "research" {
				return fmt.Errorf("this guide takes no project ID")
			}
			id = args[1]
		}
		text := execenv.AgentGuide(args[0], id)
		if text == "" {
			return fmt.Errorf("unknown workflow or invalid project ID. Run multica guide for topics")
		}
		_, err := fmt.Fprint(cmd.OutOrStdout(), text)
		return err
	},
}
