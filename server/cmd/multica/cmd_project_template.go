package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

// project template: read and write the Home layout that the web app renders.
// It lives in workspace.settings.project_home as
//
//	{ "version": 1, "root": { "sections": [...] }, "projects": { "<id>": { cover, accent, hide, add, patch } } }
//
// The shared root lays out every project; a project's override sits on top.
// See packages/core/projects/home-template.ts for the section vocabulary.

const projectHomeSettingsKey = "project_home"

// Mirrors DEFAULT_PROJECT_HOME_TEMPLATE in packages/core/projects/home-template.ts.
var defaultProjectHomeRoot = map[string]any{
	"sections": []any{
		map[string]any{"type": "hero"},
		map[string]any{"type": "actions", "actions": []any{
			map[string]any{"kind": "new_issue"}, map[string]any{"kind": "issues"}, map[string]any{"kind": "copy_markdown"},
		}},
		map[string]any{"type": "lanes"},
		map[string]any{"type": "shipped"},
		map[string]any{"type": "brief"},
		map[string]any{"type": "rhythm"},
		map[string]any{"type": "crew"},
		map[string]any{"type": "resources"},
	},
}

var projectTemplateCmd = &cobra.Command{
	Use:   "template",
	Short: "Read or change the project Home layout (shared template and per-project overrides)",
}

var projectTemplateGetCmd = &cobra.Command{
	Use:   "get",
	Short: "Print the shared template, or one project's override with --project",
	Args:  exactArgs(0),
	RunE:  runProjectTemplateGet,
}

var projectTemplateSetCmd = &cobra.Command{
	Use:   "set",
	Short: "Replace the shared template, or one project's override with --project (JSON from --file or stdin)",
	Long: `Replace the shared Home template, or with --project one project's override.

An override is a JSON object with any of:
  cover   image URL for the Home banner and the Projects gallery
  accent  CSS color for the hero glow
  hide    section ids to drop from the shared template
  add     sections to insert; "after" names the section id to follow
  patch   { "<section id>": { "title": ... } } field overrides

Example — a downloads shelf under the hero:
  {"add":[{"id":"downloads","type":"links","title":"Download","after":"hero",
    "items":[{"label":"Windows","url":"https://…/Setup.exe","note":"x64 installer"}]}]}

An empty object removes the project's override. Needs workspace admin.`,
	Args: exactArgs(0),
	RunE: runProjectTemplateSet,
}

func init() {
	projectCmd.AddCommand(projectTemplateCmd)
	projectTemplateCmd.AddCommand(projectTemplateGetCmd)
	projectTemplateCmd.AddCommand(projectTemplateSetCmd)
	projectTemplateGetCmd.Flags().String("project", "", "Project id or title; prints that project's override")
	projectTemplateGetCmd.Flags().Bool("all", false, "Print the whole stored object (root and every override)")
	projectTemplateSetCmd.Flags().String("project", "", "Project id or title; replaces that project's override")
	projectTemplateSetCmd.Flags().String("file", "", "JSON file to read (default: stdin)")
}

// loadProjectHomeSettings returns the workspace's settings and its
// project_home object, filling the defaults a fresh workspace lacks.
func loadProjectHomeSettings(ctx context.Context, client *cli.APIClient) (map[string]any, map[string]any, error) {
	if client.WorkspaceID == "" {
		return nil, nil, fmt.Errorf("no workspace selected; run `multica config set workspace_id <id>`")
	}
	var ws map[string]any
	if err := client.GetJSON(ctx, "/api/workspaces/"+client.WorkspaceID, &ws); err != nil {
		return nil, nil, fmt.Errorf("get workspace: %w", err)
	}
	settings, _ := ws["settings"].(map[string]any)
	if settings == nil {
		settings = map[string]any{}
	}
	home, _ := settings[projectHomeSettingsKey].(map[string]any)
	if home == nil {
		home = map[string]any{}
	}
	// A missing root means "the built-in default"; it is reported as such
	// but never written back, so a later default change still reaches the
	// workspace. Callers that save drop it again (see projectHomeForSave).
	if _, ok := home["root"].(map[string]any); !ok {
		home["root"] = defaultProjectHomeRoot
		home["root_is_default"] = true
	}
	if _, ok := home["projects"].(map[string]any); !ok {
		home["projects"] = map[string]any{}
	}
	home["version"] = 1
	return settings, home, nil
}

func runProjectTemplateGet(cmd *cobra.Command, _ []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	_, home, err := loadProjectHomeSettings(ctx, client)
	if err != nil {
		return err
	}
	delete(home, "root_is_default")
	if all, _ := cmd.Flags().GetBool("all"); all {
		return cli.PrintJSON(os.Stdout, home)
	}
	ref, _ := cmd.Flags().GetString("project")
	if ref == "" {
		return cli.PrintJSON(os.Stdout, home["root"])
	}
	project, err := resolveProjectID(ctx, client, ref)
	if err != nil {
		return fmt.Errorf("resolve project: %w", err)
	}
	override, _ := home["projects"].(map[string]any)[project.ID].(map[string]any)
	if override == nil {
		override = map[string]any{}
	}
	return cli.PrintJSON(os.Stdout, override)
}

func runProjectTemplateSet(cmd *cobra.Command, _ []string) error {
	var raw []byte
	var err error
	if path, _ := cmd.Flags().GetString("file"); path != "" {
		raw, err = os.ReadFile(path)
	} else {
		raw, err = io.ReadAll(os.Stdin)
	}
	if err != nil {
		return fmt.Errorf("read template: %w", err)
	}
	var value map[string]any
	if err := json.Unmarshal(raw, &value); err != nil {
		return fmt.Errorf("template must be a JSON object: %w", err)
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	settings, home, err := loadProjectHomeSettings(ctx, client)
	if err != nil {
		return err
	}
	ref, _ := cmd.Flags().GetString("project")
	if ref == "" {
		delete(home, "root_is_default")
		if _, ok := value["sections"].([]any); !ok {
			return fmt.Errorf(`the shared template needs a "sections" array`)
		}
		home["root"] = value
	} else {
		project, err := resolveProjectID(ctx, client, ref)
		if err != nil {
			return fmt.Errorf("resolve project: %w", err)
		}
		projects := home["projects"].(map[string]any)
		if len(value) == 0 {
			delete(projects, project.ID)
		} else {
			projects[project.ID] = value
		}
	}
	if err := saveProjectHome(ctx, client, settings, home); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "Saved.")
	return nil
}

// projectHomeLinkSections returns the link sections a project's Home shows:
// the shared template's, minus hidden ones, plus the project's own.
func projectHomeLinkSections(home map[string]any, projectID string) []map[string]any {
	override, _ := home["projects"].(map[string]any)[projectID].(map[string]any)
	hidden := map[string]bool{}
	if hide, ok := override["hide"].([]any); ok {
		for _, h := range hide {
			if s, ok := h.(string); ok {
				hidden[s] = true
			}
		}
	}
	sectionID := func(s map[string]any) string {
		if id, _ := s["id"].(string); id != "" {
			return id
		}
		t, _ := s["type"].(string)
		return t
	}
	var out []map[string]any
	collect := func(list []any, skipHidden bool) {
		for _, item := range list {
			s, ok := item.(map[string]any)
			if !ok || s["type"] != "links" || (skipHidden && hidden[sectionID(s)]) {
				continue
			}
			out = append(out, s)
		}
	}
	if root, ok := home["root"].(map[string]any); ok {
		sections, _ := root["sections"].([]any)
		collect(sections, true)
	}
	if add, ok := override["add"].([]any); ok {
		collect(add, false)
	}
	return out
}
