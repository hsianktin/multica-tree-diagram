package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

type pinConversation struct {
	kind string
	id   string
	link string
}

func (c pinConversation) endpoint() string {
	return "/api/conversations/" + c.kind + "/" + c.id + "/pins"
}

func (c pinConversation) pinLink(label string) string {
	if label == "" {
		return c.link
	}
	return c.link + "&pin=" + url.QueryEscape(label)
}

// Keep links copyable directly from terminal JSON, including query separators.
func printPinJSON(w io.Writer, value any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(value)
}

func newProjectPinCommand() *cobra.Command {
	cmd := newConversationPinCommand("")
	legacy := &cobra.Command{
		Use: "legacy-list <project>", Short: "Recover old project pin paths (read-only)", Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return projectJSONRequest(cmd, args[0], func(ctx context.Context, client *cli.APIClient, path string, result *json.RawMessage) error {
				return client.GetJSON(ctx, path+"/files/pins?legacy=true", result)
			})
		},
	}
	cmd.AddCommand(legacy)
	return cmd
}

func init() {
	issueCmd.AddCommand(newConversationPinCommand("issue"))
	chatCmd.AddCommand(newConversationPinCommand("chat"))
}

// The project-facing commands keep their positional project argument. The
// issue/chat variants also support conversations with no attached project.
func newConversationPinCommand(kind string) *cobra.Command {
	pins := &cobra.Command{Use: "pin", Short: "Manage the files pinned in a conversation"}
	pins.PersistentFlags().String("output", "json", "Output format: json")
	if kind != "chat" {
		pins.PersistentFlags().String("issue", "", "Issue identifier or UUID")
	}
	if kind != "issue" {
		pins.PersistentFlags().String("chat", "", "Chat session UUID")
	}
	if kind == "" {
		pins.MarkFlagsMutuallyExclusive("issue", "chat")
	}
	projectArg := ""
	nargs := 0
	if kind == "" {
		projectArg = " <project>"
		nargs = 1
	}
	list := &cobra.Command{Use: "list" + projectArg, Short: "List conversation pins and their links", Args: exactArgs(nargs)}
	add := &cobra.Command{Use: "add" + projectArg, Aliases: []string{"update"}, Short: "Pin a file or replace the same label in this conversation", Args: exactArgs(nargs)}
	remove := &cobra.Command{Use: "remove" + projectArg, Short: "Unpin a label without deleting its file", Args: exactArgs(nargs)}
	link := &cobra.Command{Use: "link" + projectArg, Short: "Print a link to the Pin sidebar or a named file", Args: exactArgs(nargs)}
	add.Flags().String("path", "", "Published project-relative path")
	add.Flags().String("attachment-id", "", "Attachment UUID from this conversation")
	add.MarkFlagsOneRequired("path", "attachment-id")
	add.MarkFlagsMutuallyExclusive("path", "attachment-id")
	for _, cmd := range []*cobra.Command{add, remove, link} {
		cmd.Flags().String("label", "", "Stable conversation sidebar label")
		if cmd != link {
			_ = cmd.MarkFlagRequired("label")
		}
	}
	for _, sub := range []*cobra.Command{list, add, remove, link} {
		sub.RunE = func(cmd *cobra.Command, args []string) error {
			if mustString(cmd, "output") != "json" {
				return fmt.Errorf("this command supports only --output json")
			}
			client, err := newAPIClient(cmd)
			if err != nil {
				return err
			}
			ctx, cancel := cli.APIContext(cmd.Context())
			defer cancel()
			project := ""
			if kind == "" {
				project = args[0]
			}
			scope, err := resolvePinConversation(ctx, cmd, client, kind, project)
			if err != nil {
				return err
			}
			path := scope.endpoint()
			switch cmd {
			case list:
				var result []map[string]any
				if err := client.GetJSON(ctx, path, &result); err != nil {
					return err
				}
				if result == nil {
					result = []map[string]any{}
				}
				for _, pin := range result {
					if label := strVal(pin, "label"); label != "" {
						pin["link"] = scope.pinLink(label)
					}
				}
				return printPinJSON(cmd.OutOrStdout(), result)
			case link:
				return printPinJSON(cmd.OutOrStdout(), map[string]string{"link": scope.pinLink(mustString(cmd, "label"))})
			case remove:
				var result json.RawMessage
				if err := client.DeleteJSONResponse(ctx, path+"?label="+url.QueryEscape(mustString(cmd, "label")), &result); err != nil {
					return err
				}
				return printPinJSON(cmd.OutOrStdout(), result)
			default:
				label := mustString(cmd, "label")
				payload := map[string]string{"label": label}
				if file := mustString(cmd, "path"); file != "" {
					payload["path"] = file
				} else {
					payload["attachment_id"] = mustString(cmd, "attachment-id")
				}
				var result map[string]any
				if err := client.PutJSON(ctx, path, payload, &result); err != nil {
					return err
				}
				if result == nil {
					result = map[string]any{}
				}
				result["link"] = scope.pinLink(label)
				return printPinJSON(cmd.OutOrStdout(), result)
			}
		}
		pins.AddCommand(sub)
	}
	pins.AddCommand(newProjectPinPublishCommand(kind, projectArg, nargs))
	return pins
}

// Explicit flags override the daemon's current conversation. Old daemons
// without these task-bound identity variables require an explicit target.
func resolvePinConversation(ctx context.Context, cmd *cobra.Command, client *cli.APIClient, kind, projectRef string) (pinConversation, error) {
	projectScoped := kind == ""
	if projectScoped && strings.TrimSpace(projectRef) == "" {
		return pinConversation{}, fmt.Errorf("project argument must not be empty")
	}
	issue, _ := cmd.Flags().GetString("issue")
	chat, _ := cmd.Flags().GetString("chat")
	issue, chat = strings.TrimSpace(issue), strings.TrimSpace(chat)
	if (cmd.Flags().Changed("issue") && issue == "") || (cmd.Flags().Changed("chat") && chat == "") {
		return pinConversation{}, fmt.Errorf("conversation flag must not be empty")
	}
	if issue == "" && chat == "" && strings.HasPrefix(client.Token, cli.TaskTokenPrefix) && client.TaskID != "" && client.AgentID != "" {
		issue = strings.TrimSpace(os.Getenv("MULTICA_ISSUE_ID"))
		chat = strings.TrimSpace(os.Getenv("MULTICA_CHAT_SESSION_ID"))
	}
	if (issue == "") == (chat == "") || (kind == "issue" && issue == "") || (kind == "chat" && chat == "") {
		return pinConversation{}, fmt.Errorf("select exactly one conversation with --issue or --chat (as appropriate)")
	}

	var entity map[string]any
	var err error
	ref := issue
	if issue != "" {
		kind = "issue"
		if !uuidRegexp.MatchString(issue) && !looksLikeIssueIdentifier(issue) {
			return pinConversation{}, fmt.Errorf("--issue requires an issue key or UUID")
		}
		entity, err = fetchIssue(ctx, client, issue)
	} else {
		kind, ref = "chat", chat
		if !uuidRegexp.MatchString(chat) {
			return pinConversation{}, fmt.Errorf("--chat requires a session UUID")
		}
		err = client.GetJSON(ctx, "/api/chat/sessions/"+chat, &entity)
	}
	if err != nil {
		return pinConversation{}, fmt.Errorf("resolve %s: %w", kind, err)
	}
	id := strVal(entity, "id")
	workspaceID := strVal(entity, "workspace_id")
	if !uuidRegexp.MatchString(id) || !uuidRegexp.MatchString(workspaceID) || (uuidRegexp.MatchString(ref) && !strings.EqualFold(id, ref)) {
		return pinConversation{}, fmt.Errorf("invalid %s identity returned by server", kind)
	}
	if uuidRegexp.MatchString(client.WorkspaceID) && !strings.EqualFold(client.WorkspaceID, workspaceID) {
		return pinConversation{}, fmt.Errorf("%s %q is in a different workspace", kind, ref)
	}
	if projectScoped {
		project, err := resolveProjectID(ctx, client, projectRef)
		if err != nil {
			return pinConversation{}, fmt.Errorf("resolve project: %w", err)
		}
		if !strings.EqualFold(strVal(entity, "project_id"), project.ID) {
			return pinConversation{}, fmt.Errorf("%s %q does not belong to project %q", kind, ref, projectRef)
		}
	}
	// Resolve the current slug from the server; a workspace UUID is not an
	// application route, and slugs can change independently of CLI config.
	var ws struct {
		Slug string `json:"slug"`
	}
	if err := client.GetJSON(ctx, "/api/workspaces/"+workspaceID, &ws); err != nil {
		return pinConversation{}, fmt.Errorf("resolve workspace for pin link: %w", err)
	}
	if ws.Slug == "" {
		return pinConversation{}, fmt.Errorf("workspace has no slug")
	}
	base := tryResolveAppURL(cmd)
	if base == "" && client.BaseURL == defaultCloudServerURL {
		base = defaultCloudAppURL
	}
	link := base + "/" + url.PathEscape(ws.Slug)
	if kind == "issue" {
		link += "/issues/" + id + "?pins=1"
	} else {
		link += "/chat?session=" + id + "&pins=1"
	}
	return pinConversation{kind: kind, id: id, link: link}, nil
}
