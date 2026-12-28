package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A parent of the workspace directory matches no transcript. It must fail
// before any row is written as "transcript unavailable".
func TestBackfillRejectsParentOfWorkspaceRoot(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "workspace")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	row := `{"id":"t","completed_at":"2026-12-27T00:00:00Z","work_dir":"` + filepath.Join(root, "task", "worktree") + `"}`
	backfill := func(dir string) error {
		input := filepath.Join(t.TempDir(), "history.jsonl")
		if err := os.WriteFile(input, []byte(row), 0o600); err != nil {
			t.Fatal(err)
		}
		file, err := os.Open(input)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		stdin := os.Stdin
		os.Stdin = file
		defer func() { os.Stdin = stdin }()
		return run(t.Context(), dir, "not-a-dsn\x00")
	}
	if err := backfill(parent); err == nil || !strings.Contains(err.Error(), "two levels below") {
		t.Fatalf("parent directory accepted: %v", err)
	}
	// The correct root passes the check and only then fails on the database.
	if err := backfill(root); err == nil || strings.Contains(err.Error(), "two levels below") {
		t.Fatalf("workspace directory rejected: %v", err)
	}
}
