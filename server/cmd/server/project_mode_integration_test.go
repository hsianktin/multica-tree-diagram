package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Run with the just-built CLI to exercise the actual command, HTTP transport,
// task-token middleware and transaction together against the isolated test DB.
func TestProjectModeChatCLI(t *testing.T) {
	binary := os.Getenv("MULTICA_PROJECT_MODE_TEST_CLI")
	if binary == "" {
		t.Skip("set MULTICA_PROJECT_MODE_TEST_CLI to an explicitly built CLI")
	}
	if !filepath.IsAbs(binary) {
		t.Fatal("CLI path must be absolute")
	}
	g := newGateTree(t, "Mode chat token")
	chat := openChat(t, g, nil)
	task := g.f.Task(t, g.agent, testutil.Cols{"chat_session_id": chat, "status": "running", "runtime_id": g.runtime})
	token := chatTaskToken(t, g, task)
	observed := make(chan events.Event, 10)
	for _, kind := range []string{protocol.EventProjectCreated, protocol.EventProjectUpdated} {
		testAPIHandler.Bus.Subscribe(kind, func(event events.Event) {
			if event.ActorID == g.agent {
				select {
				case observed <- event:
				default:
				}
			}
		})
	}
	run := func(args ...string) map[string]any {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), binary, args...)
		cmd.Env = append(os.Environ(), "MULTICA_TOKEN="+token, "MULTICA_SERVER_URL="+testServer.URL, "MULTICA_WORKSPACE_ID="+testWorkspaceID)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("multica %v: %v (%s)", args, err, out)
		}
		var result map[string]any
		if err := json.Unmarshal(out, &result); err != nil {
			t.Fatalf("decode CLI output: %v: %s", err, out)
		}
		t.Logf("multica %v => %s", args, out)
		return result
	}
	created := run("project", "create", "--title", "Chat-created research", "--mode", "research", "--output", "json")
	project := created["id"].(string)
	g.f.Cleanup(t, "DELETE FROM project WHERE id=$1", project)
	cleanupPropositionProject(t, project)
	if created["mode"] != "research" {
		t.Fatal("chat failed to create research project")
	}
	// An explicitly named root remains eligible for a backing issue.
	g.f.Exec(t, "UPDATE proposition_nodes SET is_default_root=false,title='Named research root' WHERE project_id=$1", project)
	preview := run("project", "update", project, "--mode", "development", "--dry-run")
	if preview["mode"] != "development" {
		t.Fatal("preview did not target development")
	}
	if run("project", "get", project)["mode"] != "research" {
		t.Fatal("preview committed")
	}
	if run("project", "update", project, "--mode", "development", "--title", "Converted", "--create-missing-issues")["mode"] != "development" {
		t.Fatal("conversion failed")
	}
	var creatorType, creatorID string
	g.f.QueryRow(t, "SELECT creator_type, creator_id FROM issue WHERE project_id=$1", project).Scan(&creatorType, &creatorID)
	if creatorType != "agent" || creatorID != g.agent {
		t.Fatalf("backing issue actor=%s/%s", creatorType, creatorID)
	}
	g.f.Cleanup(t, "DELETE FROM issue WHERE project_id=$1", project)
	g.f.Issue(t, "Chat mapping fixture", testutil.Cols{"project_id": project})
	run("project", "update", project, "--mode", "research", "--dry-run")
	if run("project", "update", project, "--mode", "research")["mode"] != "research" {
		t.Fatal("return conversion failed")
	}
	for _, kind := range []string{protocol.EventProjectCreated, protocol.EventProjectUpdated, protocol.EventProjectUpdated} {
		select {
		case event := <-observed:
			if event.Type != kind || event.ActorType != "agent" {
				t.Fatalf("unexpected project event: %+v", event)
			}
		case <-time.After(time.Second):
			t.Fatalf("missing agent-authored %s", kind)
		}
	}
}

func TestProjectModePermission(t *testing.T) {
	g := newGateTree(t, "Mode permission")
	outsider := g.f.User(t, "Outside", "outside-project-mode@example.test")
	token, err := generateTestJWT(outsider, "outside-project-mode@example.test", "Outside")
	if err != nil {
		t.Fatal(err)
	}
	agent := callAs(t, token)
	agent("POST", g.base+"/mode-preview", `{"mode":"development"}`, 404, nil)
	agent("PUT", g.base, `{"mode":"development"}`, 404, nil)
}
