package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/agenttemplate"
	"github.com/multica-ai/multica/server/internal/cli"
)

func newAgentTemplateCmd() *cobra.Command {
	parent := &cobra.Command{Use: "template", Short: "Read the built-in manager roles offline"}
	list := &cobra.Command{
		Use:   "list",
		Short: "List built-in roles",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if output, _ := cmd.Flags().GetString("output"); output == "json" {
				return cli.PrintJSON(os.Stdout, agenttemplate.All())
			}
			var rows [][]string
			for _, t := range agenttemplate.All() {
				rows = append(rows, []string{t.Name, t.Description})
			}
			cli.PrintTable(os.Stdout, []string{"NAME", "DESCRIPTION"}, rows)
			return nil
		},
	}
	list.Flags().String("output", "table", "Output format: table or json")
	show := &cobra.Command{
		Use:   "show <name>",
		Short: "Print a role's instructions as Markdown",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := findAgentTemplate(args[0])
			if err != nil {
				return err
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), t.Instructions)
			return err
		},
	}
	parent.AddCommand(list, show)
	return parent
}

func findAgentTemplate(name string) (agenttemplate.Template, error) {
	t, ok := agenttemplate.Get(name)
	if !ok {
		return t, fmt.Errorf("unknown template %q. Choose one of: %s", name, agenttemplate.Names())
	}
	return t, nil
}

// agentTemplateFromFlag returns the zero template when --template is not set.
func agentTemplateFromFlag(cmd *cobra.Command) (agenttemplate.Template, error) {
	if !cmd.Flags().Changed("template") {
		return agenttemplate.Template{}, nil
	}
	name, _ := cmd.Flags().GetString("template")
	return findAgentTemplate(name)
}
