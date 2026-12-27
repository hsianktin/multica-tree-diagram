package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestEventSubscriptionTaskTokenRoute(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	runtime := f.Runtime(t, "Event task runtime")
	agent := f.Agent(t, "Event task agent", runtime)
	issue := f.Issue(t, "Event task issue")
	otherIssue := f.Issue(t, "Unrelated event destination")
	task := f.Task(t, agent, testutil.Cols{"runtime_id": runtime, "issue_id": issue, "status": "running"})
	const token = "mat_event-integration-token"
	f.Insert(t, "task_token", testutil.Cols{"task_id": task, "agent_id": agent, "workspace_id": testWorkspaceID, "user_id": testUserID, "token_hash": auth.HashToken(token), "expires_at": testutil.Raw("now()+interval '5 minutes'")})
	f.Cleanup(t, "DELETE FROM event_subscription WHERE agent_id=$1", agent)
	call := func(method, path, credential string, body any, want int) map[string]any {
		t.Helper()
		data, _ := json.Marshal(body)
		req, err := http.NewRequest(method, testServer.URL+path, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+credential)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Workspace-ID", testWorkspaceID)
		// Forged task identity must be overwritten by the token middleware.
		req.Header.Set("X-Agent-ID", "00000000-0000-0000-0000-000000000000")
		req.Header.Set("X-Task-ID", "00000000-0000-0000-0000-000000000000")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != want {
			t.Fatalf("%s %s status %d want %d: %s (%v)", method, path, resp.StatusCode, want, raw, err)
		}
		var result map[string]any
		_ = json.Unmarshal(raw, &result)
		return result
	}
	condition := map[string]any{"kind": "runtime.online", "runtime_id": runtime}
	call("POST", "/api/events", token, map[string]any{"condition": condition, "issue_id": otherIssue}, http.StatusForbidden)
	out := call("POST", "/api/events", token, map[string]any{"condition": condition}, http.StatusCreated)
	if out["agent_id"] != agent || out["issue_id"] != issue || out["source_task_id"] != task || out["status"] != "waiting" {
		t.Fatalf("bad binding: %+v", out)
	}
	id, ok := out["id"].(string)
	if !ok {
		t.Fatalf("missing id: %+v", out)
	}
	out = call("DELETE", "/api/events/"+id, token, nil, http.StatusOK)
	if out["status"] != "cancelled" {
		t.Fatalf("cancel result: %+v", out)
	}
	out = call("POST", "/api/events", testToken, map[string]any{"condition": condition, "issue_id": otherIssue, "agent_id": agent}, http.StatusCreated)
	if out["issue_id"] != otherIssue || out["source_task_id"] != nil {
		t.Fatalf("bad member destination: %+v", out)
	}
}
