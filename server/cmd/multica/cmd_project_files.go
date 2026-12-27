package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

func newProjectFilesCommand() *cobra.Command {
	files := &cobra.Command{Use: "files", Short: "Browse project attachments and published folders"}
	files.PersistentFlags().String("output", "json", "Output format: json")
	list := &cobra.Command{Use: "list <project>", Short: "List attachments at the root or browse a published directory", Args: exactArgs(1)}
	list.Flags().String("path", "", "Relative directory in the published folder")
	list.RunE = func(cmd *cobra.Command, args []string) error {
		return projectJSONRequest(cmd, args[0], func(ctx context.Context, client *cli.APIClient, path string, result *json.RawMessage) error {
			path += "/files"
			if dir := mustString(cmd, "path"); dir != "" {
				path += "?path=" + url.QueryEscape(dir)
			}
			return client.GetJSON(ctx, path, result)
		})
	}
	download := &cobra.Command{Use: "download <project> <path>", Short: "Save a published file to a new local file (for attachments use multica attachment download)", Args: exactArgs(2)}
	download.Flags().String("file", "", "New local destination path")
	_ = download.MarkFlagRequired("file")
	download.RunE = func(cmd *cobra.Command, args []string) error {
		return projectJSONRequest(cmd, args[0], func(ctx context.Context, client *cli.APIClient, path string, result *json.RawMessage) error {
			body, err := client.OpenDownload(ctx, path+"/files/download?path="+url.QueryEscape(args[1]))
			if err != nil {
				return err
			}
			defer body.Close()
			dest := mustString(cmd, "file")
			out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			n, copyErr := io.Copy(out, body)
			if err := errors.Join(copyErr, out.Close()); err != nil {
				return errors.Join(err, os.Remove(dest))
			}
			*result, err = json.Marshal(map[string]any{"file": dest, "size": n})
			return err
		})
	}
	save := &cobra.Command{Use: "save <project> <path>", Short: "Save text to an editable original if the base still matches", Args: exactArgs(2)}
	save.Flags().String("base-file", "", "Unmodified download")
	save.Flags().String("file", "", "Replacement text (UTF-8, up to 1 MiB)")
	_ = save.MarkFlagRequired("file")
	_ = save.MarkFlagRequired("base-file")
	save.RunE = func(cmd *cobra.Command, args []string) error {
		base, err := os.ReadFile(mustString(cmd, "base-file"))
		if err != nil {
			return err
		}
		next, err := os.ReadFile(mustString(cmd, "file"))
		if err != nil {
			return err
		}
		if !utf8.Valid(base) || !utf8.Valid(next) || len(base) > 1<<20 || len(next) > 1<<20 {
			return errors.New("expected UTF-8 files up to 1 MiB")
		}
		return projectJSONRequest(cmd, args[0], func(ctx context.Context, client *cli.APIClient, path string, result *json.RawMessage) error {
			return client.PutJSON(ctx, path+"/files/content?path="+url.QueryEscape(args[1]), map[string]string{"base": string(base), "text": string(next)}, result)
		})
	}
	attach := &cobra.Command{Use: "attach <project> <path>", Short: "Link the current original to an issue in this project without uploading a copy", Args: exactArgs(2)}
	attach.Flags().String("issue", "", "Issue identifier or UUID")
	_ = attach.MarkFlagRequired("issue")
	attach.RunE = func(cmd *cobra.Command, args []string) error {
		return projectJSONRequest(cmd, args[0], func(ctx context.Context, client *cli.APIClient, path string, result *json.RawMessage) error {
			return client.PostJSON(ctx, path+"/files/attach", map[string]string{"path": args[1], "issue": mustString(cmd, "issue")}, result)
		})
	}
	files.AddCommand(list, download, save, attach)
	return files
}
