package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
)

func newProjectPinPublishCommand(kind, projectArg string, nargs int) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "publish" + projectArg + " <file>...",
		Short:   "Upload local files to a conversation and replace its pins by filename",
		Example: "  multica issue pin publish index.html chart.png --issue MUL-123\n  multica chat pin publish chart.png",
		Args:    cobra.MinimumNArgs(nargs + 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			project := ""
			if nargs == 1 {
				project = args[0]
			}
			return runProjectPinPublish(cmd, kind, project, args[nargs:])
		},
	}
	cmd.Flags().String("label", "", "Stable label for one file (default: filename)")
	cmd.Flags().Bool("allow-external-file", false, "Allow files outside the current working directory")
	return cmd
}

func runProjectPinPublish(cmd *cobra.Command, kind, project string, files []string) error {
	if mustString(cmd, "output") != "json" {
		return fmt.Errorf("this command supports only --output json")
	}
	custom := cmd.Flags().Changed("label")
	if custom && len(files) != 1 {
		return fmt.Errorf("--label is only valid for a single file")
	}
	labels := make([]string, len(files))
	seen := make(map[string]bool, len(files))
	for i, file := range files {
		if isHTTPURL(file) {
			return fmt.Errorf("publish requires local files, got %q", file)
		}
		label := filepath.Base(file)
		if custom {
			label = mustString(cmd, "label")
		}
		if strings.TrimSpace(label) == "" || len(label) > 1024 || !utf8.ValidString(label) || strings.ContainsRune(label, 0) {
			return fmt.Errorf("expected a nonempty UTF-8 label up to 1024 bytes")
		}
		if seen[label] {
			return fmt.Errorf("duplicate pin label %q, publish separately with distinct --label values", label)
		}
		seen[label] = true
		labels[i] = label
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	// The client times out each request independently so a batch of large
	// uploads is not constrained by a single request's deadline.
	ctx := cmd.Context()
	scope, err := resolvePinConversation(ctx, cmd, client, kind, project)
	if err != nil {
		return err
	}
	pending, err := collectLocalAttachments(cmd, files)
	if err != nil {
		return err
	}

	// Upload and pin are independent writes. Preserve the successful prefix
	// and expose the attachment ID if the second write fails.
	published := make([]map[string]string, 0, len(pending))
	for i, file := range pending {
		upload := client.UploadFile
		if scope.kind == "chat" {
			upload = client.UploadChatSessionFile
		}
		id, err := upload(ctx, file.data, file.path, scope.id)
		if err != nil {
			return publishPinFailure(cmd, published, fmt.Errorf("published %d/%d pins, upload %q: %w", i, len(files), file.path, err))
		}
		pin := map[string]string{"label": labels[i], "attachment_id": id}
		if err := client.PutJSON(ctx, scope.endpoint(), pin, nil); err != nil {
			return publishPinFailure(cmd, published, fmt.Errorf("published %d/%d pins, failed to pin %q (retry with multica %s pin update --%s %s --label %q --attachment-id %s): %w", i, len(files), labels[i], scope.kind, scope.kind, scope.id, labels[i], id, err))
		}
		pin["link"] = scope.pinLink(labels[i])
		published = append(published, pin)
	}
	return printPinJSON(cmd.OutOrStdout(), published)
}

// Print the completed prefix even on failure so each successful link is
// available to the caller without another request.
func publishPinFailure(cmd *cobra.Command, published []map[string]string, err error) error {
	if len(published) == 0 {
		return err
	}
	return errors.Join(err, printPinJSON(cmd.OutOrStdout(), published))
}
