package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func resetWorkspaceSettings(t *testing.T, f *testutil.Fixture) {
	t.Helper()
	f.Exec(t, `UPDATE workspace SET settings='{}'::jsonb WHERE id=$1`, testWorkspaceID)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `UPDATE workspace SET settings='{}'::jsonb WHERE id=$1`, testWorkspaceID)
	})
}

func TestProjectFilesUsesConfiguredFolder(t *testing.T) {
	g := newGateTree(t, "Configured files")
	resetWorkspaceSettings(t, g.f)
	base := t.TempDir()
	t.Setenv("MULTICA_PROJECT_FILES_ROOT", base)
	t.Setenv("MULTICA_PROJECT_FILES_EDIT", "true")

	var list struct {
		Entries []struct{ Name string }
		Mounted bool
	}
	propositionRequest(t, "GET", g.base+"/files", testWorkspaceID, "", 200, &list)
	if list.Mounted || len(list.Entries) != 0 {
		t.Fatalf("default folder without a mount should be unmounted: %+v", list)
	}

	folder := filepath.Join(base, "papers", "2026")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	paper := filepath.Join(folder, "paper.md")
	if err := os.WriteFile(paper, []byte("draft"), 0640); err != nil {
		t.Fatal(err)
	}
	g.f.Exec(t, `UPDATE workspace SET settings=$2::jsonb WHERE id=$1`, testWorkspaceID,
		fmt.Sprintf(`{"features":{"project_files":{"folders":{%q:"papers/2026"}}}}`, g.project))

	propositionRequest(t, "GET", g.base+"/files", testWorkspaceID, "", 200, &list)
	if !list.Mounted || len(list.Entries) != 1 || list.Entries[0].Name != "paper.md" {
		t.Fatalf("configured folder was not listed: %+v", list)
	}
	propositionRequest(t, "GET", g.base+"/files/download?path=paper.md", testWorkspaceID, "", 200, nil)
	propositionRequest(t, "PUT", g.base+"/files/content?path=paper.md", testWorkspaceID, `{"base":"draft","text":"revised"}`, 200, nil)
	data, err := os.ReadFile(paper)
	if err != nil || string(data) != "revised" {
		t.Fatalf("configured folder was not edited: %q (%v)", data, err)
	}

	// A malformed folder setting falls back to the default, never escapes.
	g.f.Exec(t, `UPDATE workspace SET settings=$2::jsonb WHERE id=$1`, testWorkspaceID,
		fmt.Sprintf(`{"features":{"project_files":{"folders":{%q:"../papers/2026"}}}}`, g.project))
	propositionRequest(t, "GET", g.base+"/files", testWorkspaceID, "", 200, &list)
	if list.Mounted || len(list.Entries) != 0 {
		t.Fatalf("invalid folder setting escaped the root: %+v", list)
	}
}

func TestCreateProjectUsesWorkspaceDefaultMode(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	resetWorkspaceSettings(t, f)
	f.Exec(t, `UPDATE workspace SET settings='{"features":{"research":{"default_project_mode":"research"}}}'::jsonb WHERE id=$1`, testWorkspaceID)

	var created struct {
		ID   string `json:"id"`
		Mode string `json:"mode"`
	}
	propositionRequest(t, "POST", "/api/projects", testWorkspaceID, `{"title":"Default research project"}`, 201, &created)
	f.Cleanup(t, `DELETE FROM project WHERE id=$1`, created.ID)
	cleanupPropositionProject(t, created.ID)
	if created.Mode != "research" {
		t.Fatalf("default mode = %q, want research", created.Mode)
	}
	var roots int
	f.QueryRow(t, `SELECT count(*) FROM proposition_nodes WHERE project_id=$1 AND parent_node_id IS NULL`, created.ID).Scan(&roots)
	if roots != 1 {
		t.Fatalf("research project root nodes = %d, want 1", roots)
	}

	var explicit struct {
		ID   string `json:"id"`
		Mode string `json:"mode"`
	}
	propositionRequest(t, "POST", "/api/projects", testWorkspaceID, `{"title":"Explicit development project","mode":"development"}`, 201, &explicit)
	f.Cleanup(t, `DELETE FROM project WHERE id=$1`, explicit.ID)
	if explicit.Mode != "development" {
		t.Fatalf("explicit mode = %q, want development", explicit.Mode)
	}
}

func TestResearchFrontWindowFromWorkspaceSettings(t *testing.T) {
	g := newGateTree(t, "Front window setting")
	resetWorkspaceSettings(t, g.f)
	g.branchFor("A", "root", "AND", g.backingIssue("Front window A"))
	task := g.launch("A")
	// Age the run beyond the default 15 minute window.
	g.f.Exec(t, `UPDATE agent_task_queue SET created_at=now()-interval '20 minutes', dispatched_at=NULL, started_at=NULL WHERE id=$1`, task)
	g.f.Exec(t, `UPDATE proposition_node_runs SET last_active_at=now()-interval '20 minutes' WHERE task_id=$1`, task)

	var tree frontPayload
	propositionRequest(t, "GET", g.base+"/tree", testWorkspaceID, "", 200, &tree)
	if len(tree.FrontNodeIDs) != 0 {
		t.Fatalf("default window should expire the 20m-old run: %v", tree.FrontNodeIDs)
	}

	g.f.Exec(t, `UPDATE workspace SET settings='{"features":{"research":{"front_window_minutes":30}}}'::jsonb WHERE id=$1`, testWorkspaceID)
	propositionRequest(t, "GET", g.base+"/tree", testWorkspaceID, "", 200, &tree)
	if len(tree.FrontNodeIDs) != 1 || tree.FrontNodeIDs[0] != g.ids["A"] {
		t.Fatalf("30 minute setting should keep the run on the front: %v", tree.FrontNodeIDs)
	}
	if len(tree.Front) != 1 || tree.Front[0].ExpiresAt.Before(time.Now().Add(5*time.Minute)) {
		t.Fatalf("front expiry should extend past now: %+v", tree.Front)
	}
}
