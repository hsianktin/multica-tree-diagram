package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestInputScheduleBrowser(t *testing.T) {
	if os.Getenv("MULTICA_RUN_INPUT_SCHEDULE_BROWSER_TEST") != "1" {
		t.Skip("explicit browser fixture opt-in required")
	}
	if testHandler == nil {
		t.Fatal("isolated database required")
	}
	runtimeID := dbfx.Runtime(t, "browser-scheduled-input")
	agentID := dbfx.Agent(t, "Codex", runtimeID)
	issueID := dbfx.Issue(t, "browser scheduled input")
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", r.Header.Get("Origin"))
		w.Header().Set("Access-Control-Allow-Credentials", "true")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Request-ID, X-Workspace-Slug")
		if r.Method == http.MethodOptions {
			w.WriteHeader(204)
			return
		}
		req := newRequest(r.Method, r.URL.Path, nil)
		req.Body = r.Body
		req.ContentLength = r.ContentLength
		req = withURLParam(req, "id", issueID)
		switch {
		case strings.HasSuffix(r.URL.Path, "/comments/trigger-preview"):
			testHandler.PreviewCommentTriggers(w, req)
		case strings.HasSuffix(r.URL.Path, "/comments"):
			testHandler.CreateComment(w, req)
		case strings.HasSuffix(r.URL.Path, "/preview-trigger"):
			testHandler.PreviewIssueTrigger(w, req)
		default:
			http.NotFound(w, r)
		}
	}))
	defer fixture.Close()
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	shot := os.Getenv("MULTICA_INPUT_SCHEDULE_SCREENSHOT")
	if shot == "" {
		shot = filepath.Join(t.TempDir(), "scheduled-input.png")
	}
	cmd := exec.Command("node", filepath.Join(root, "scripts/input-schedule-browser-smoke.mjs"), fixture.URL, issueID, agentID, shot)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("browser: %v\n%s", err, out)
	}
	t.Log(string(out))
	rows, err := testHandler.Queries.ListTasksByIssue(context.Background(), parseUUID(issueID))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != "deferred" || !rows[0].TriggerCommentID.Valid {
		t.Fatalf("browser comment did not persist one deferred input: %+v", rows)
	}
}
