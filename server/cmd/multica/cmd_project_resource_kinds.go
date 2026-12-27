package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

// Shortcut flags for the resource types that are not code: link, note, host.
// Each maps one flag onto one resource_ref field; an update seeds from the
// stored ref, because the server replaces resource_ref wholesale.

var kindRequiredFlags = map[string]string{
	"link": "--url is required (or pass a JSON payload via --ref)",
	"note": "--text or --text-file is required (or pass a JSON payload via --ref)",
	"host": "--host is required (or pass a JSON payload via --ref)",
}

// kindFields lists, per type, the resource_ref fields and the flag that sets
// each. --text-file is read into "text" separately.
var kindFields = map[string][][2]string{
	"link": {{"url", "url"}, {"kind", "kind"}, {"note", "note"}},
	"note": {{"text", "text"}},
	"host": {{"host", "host"}, {"user", "user"}, {"workdir", "workdir"}, {"note", "note"}},
}

var kindRequiredField = map[string]string{"link": "url", "note": "text", "host": "host"}

func addKindFlags(cmd *cobra.Command) {
	cmd.Flags().String("kind", "", "Shortcut: what the link is — docs, dashboard, design, service, download… (--type link)")
	cmd.Flags().String("note", "", "Shortcut: one line on what the link or host is for (--type link, host)")
	cmd.Flags().String("text", "", "Shortcut: the note's text, Markdown (--type note)")
	cmd.Flags().String("text-file", "", "Shortcut: read the note's text from a file, - for stdin (--type note)")
	cmd.Flags().String("host", "", "Shortcut: ssh alias, hostname or address — no user@, no credentials (--type host)")
	cmd.Flags().String("user", "", "Shortcut: login name on the host (--type host)")
	cmd.Flags().String("workdir", "", "Shortcut: directory the project's work lives in on that host (--type host)")
}

func kindFlagChanged(cmd *cobra.Command) bool {
	for _, name := range []string{"kind", "note", "text", "text-file", "host", "user", "workdir"} {
		if f := cmd.Flags().Lookup(name); f != nil && f.Changed {
			return true
		}
	}
	return false
}

func buildKindResourceRef(cmd *cobra.Command, resourceType string, existingRef map[string]any) (map[string]any, bool, error) {
	fields := kindFields[resourceType]
	changed := false
	for _, f := range fields {
		if cmd.Flags().Changed(f[1]) {
			changed = true
		}
	}
	if resourceType == "note" && cmd.Flags().Changed("text-file") {
		changed = true
	}
	// A shortcut flag that belongs to another type is a mistake worth naming:
	// silently dropping --workdir on a link would look like success.
	for _, name := range []string{"url", "kind", "note", "text", "text-file", "host", "user", "workdir"} {
		if !cmd.Flags().Changed(name) || flagBelongsTo(resourceType, name) {
			continue
		}
		return nil, false, fmt.Errorf("--%s does not apply to resource type %q", name, resourceType)
	}
	if !changed {
		return nil, false, nil
	}

	ref := map[string]any{}
	for _, f := range fields {
		if v, ok := existingRef[f[0]].(string); ok && strings.TrimSpace(v) != "" {
			ref[f[0]] = v
		}
	}
	for _, f := range fields {
		if !cmd.Flags().Changed(f[1]) {
			continue
		}
		v := strings.TrimSpace(mustString(cmd, f[1]))
		if v == "" {
			delete(ref, f[0])
		} else {
			ref[f[0]] = v
		}
	}
	if resourceType == "note" && cmd.Flags().Changed("text-file") {
		if cmd.Flags().Changed("text") {
			return nil, false, fmt.Errorf("pass --text or --text-file, not both")
		}
		text, err := readTextFileFlag(mustString(cmd, "text-file"))
		if err != nil {
			return nil, false, err
		}
		ref["text"] = text
	}
	required := kindRequiredField[resourceType]
	if v, ok := ref[required].(string); !ok || strings.TrimSpace(v) == "" {
		return nil, false, fmt.Errorf("%s: %s", resourceType, kindRequiredFlags[resourceType])
	}
	return ref, true, nil
}

func flagBelongsTo(resourceType, flag string) bool {
	if resourceType == "note" && flag == "text-file" {
		return true
	}
	for _, f := range kindFields[resourceType] {
		if f[1] == flag {
			return true
		}
	}
	return false
}

func readTextFileFlag(path string) (string, error) {
	var data []byte
	var err error
	if path == "-" {
		data, err = io.ReadAll(os.Stdin)
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return "", fmt.Errorf("read --text-file: %w", err)
	}
	return strings.TrimSpace(string(data)), nil
}
