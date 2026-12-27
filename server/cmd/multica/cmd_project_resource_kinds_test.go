package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/spf13/cobra"
)

func TestBuildKindResourceRef(t *testing.T) {
	newCmd := func(set map[string]string) *cobra.Command {
		c := newProjectResourceUpdateTestCmd()
		addKindFlags(c)
		for k, v := range set {
			if err := c.Flags().Set(k, v); err != nil {
				t.Fatalf("set --%s: %v", k, err)
			}
		}
		return c
	}

	t.Run("link from flags", func(t *testing.T) {
		ref, has, err := buildResourceRefFromFlags(newCmd(map[string]string{"url": " https://grafana.test ", "kind": "dashboard"}), "link", nil)
		if err != nil || !has {
			t.Fatalf("has=%v err=%v", has, err)
		}
		if want := map[string]any{"url": "https://grafana.test", "kind": "dashboard"}; !reflect.DeepEqual(ref, want) {
			t.Fatalf("got %v want %v", ref, want)
		}
	})

	t.Run("host update keeps unmentioned fields and clears an emptied one", func(t *testing.T) {
		existing := map[string]any{"host": "demo1", "user": "xt", "workdir": "/srv/a"}
		ref, has, err := buildResourceRefFromFlags(newCmd(map[string]string{"workdir": "/srv/b", "user": ""}), "host", existing)
		if err != nil || !has {
			t.Fatalf("has=%v err=%v", has, err)
		}
		if want := map[string]any{"host": "demo1", "workdir": "/srv/b"}; !reflect.DeepEqual(ref, want) {
			t.Fatalf("got %v want %v", ref, want)
		}
	})

	t.Run("note from file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "note.md")
		if err := os.WriteFile(path, []byte("\nNever push to GitHub.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		ref, has, err := buildResourceRefFromFlags(newCmd(map[string]string{"text-file": path}), "note", nil)
		if err != nil || !has || ref["text"] != "Never push to GitHub." {
			t.Fatalf("ref=%v has=%v err=%v", ref, has, err)
		}
	})

	t.Run("missing required field", func(t *testing.T) {
		if _, _, err := buildResourceRefFromFlags(newCmd(map[string]string{"user": "xt"}), "host", nil); err == nil {
			t.Fatal("host without --host must fail")
		}
	})

	t.Run("flag of another type is rejected", func(t *testing.T) {
		if _, _, err := buildResourceRefFromFlags(newCmd(map[string]string{"url": "https://x.test", "workdir": "/srv"}), "link", nil); err == nil {
			t.Fatal("--workdir on a link must fail")
		}
	})

	t.Run("no shortcut flags means no change", func(t *testing.T) {
		_, has, err := buildResourceRefFromFlags(newCmd(nil), "note", map[string]any{"text": "x"})
		if err != nil || has {
			t.Fatalf("has=%v err=%v", has, err)
		}
	})
}

func TestSummarizeResourceRefKinds(t *testing.T) {
	for raw, want := range map[string]map[string]any{
		"xt@demo1:/srv/a":      {"host": "demo1", "user": "xt", "workdir": "/srv/a"},
		"First line":           {"text": "First line\nsecond"},
		"https://grafana.test": {"url": "https://grafana.test", "kind": "dashboard"},
	} {
		if got := summarizeResourceRef(want); got != raw {
			t.Errorf("summarize(%v) = %q, want %q", want, got, raw)
		}
	}
}
