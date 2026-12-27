package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/cli"
)

func TestTUIWorkspaceSnapshot(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("X-Workspace-ID") != "selected" {
			t.Errorf("wrong scope %s %s", r.Method, r.Header.Get("X-Workspace-ID"))
		}
		switch r.URL.Path {
		case "/api/projects":
			fmt.Fprint(w, `{"projects":[{"id":"project","title":"Lab","mode":"research"}]}`)
		case "/api/agents":
			if r.URL.Query().Get("workspace_id") != "selected" {
				t.Error("wrong agent workspace")
			}
			fmt.Fprint(w, `[{"id":"a","name":"Ada","status":"online","runtime_mode":"local","runtime_id":"rt-a"},{"id":"b","name":"Ben","status":"offline"}]`)
		case "/api/runtimes":
			fmt.Fprint(w, `[{"id":"rt-a","provider":"codex"}]`)
		case "/api/agent-quota":
			fmt.Fprint(w, `{"configured":true,"providers":{"magpie":{"configured":true}},"accounts":[{"provider":"codex","name":"Codex","kind":"subscription","windows":[{"name":"5 hours","used":66,"remaining":34,"resets_at":"2026-12-17T18:00:00Z"}]}]}`)
		case "/api/agent-task-snapshot":
			fmt.Fprint(w, `[{"id":"old","agent_id":"a","status":"completed"},{"id":"queued","agent_id":"a","status":"queued"},{"id":"first","agent_id":"a","status":"running","issue_id":"issue"},{"id":"second","agent_id":"a","status":"running"}]`)
		case "/api/issues":
			if r.URL.Query().Get("open_only") != "true" || r.URL.Query().Get("workspace_id") != "selected" {
				t.Error("wrong issue query")
			}
			fmt.Fprint(w, `{"issues":[{"id":"issue","project_id":"project","identifier":"A-5","title":"Review","status":"doing","status_category":"in_progress","assignee_id":"a"}]}`)
		case "/api/autopilots":
			fmt.Fprint(w, `{"autopilots":[{"id":"schedule","title":"Daily","assignee_id":"a","status":"active","execution_mode":"issue"}]}`)
		case "/api/compute":
			fmt.Fprint(w, `{"jobs":[{"id":"job","hostname":"node","status":"running","workload":"sweep","progress":{"percent":42,"eta_seconds":90},"resources":{"cpu_util":0.75}}]}`)
		case "/api/inbox":
			fmt.Fprint(w, `[{"id":"note","workspace_id":"selected","type":"new_comment","severity":"info","issue_id":"issue","title":"Agent replied","body":"Looks good","read":false,"created_at":"2026-12-17T00:00:00Z","actor_type":"agent","actor_id":"a"}]`)
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
	}))
	defer api.Close()
	data := loadTUI(context.Background(), cli.NewAPIClient(api.URL, "selected", ""), tuiProject{})
	for _, page := range []int{tuiAgents, tuiBoard, tuiAutopilots, tuiStats, tuiCompute, tuiInbox} {
		p := data.pages[page]
		if p.warning != "" || len(p.rows) == 0 {
			t.Fatalf("missing data page %d: %+v", page, p)
		}
	}
	rows := data.pages[tuiAgents].rows
	if len(rows) != 4 || rows[0].task != "first" || rows[1].task != "second" || rows[2].task != "" || rows[3].task != "" || !strings.Contains(rows[0].summary, "A-5") {
		t.Fatalf("agents %+v", rows)
	}
	for page, want := range map[int]string{tuiBoard: "1 in progress", tuiAutopilots: "Daily", tuiStats: "2 running", tuiCompute: "42%"} {
		if got := fmt.Sprint(data.pages[page].rows); !strings.Contains(got, want) {
			t.Errorf("page %d missing %q in %s", page, want, got)
		}
	}
}

func TestTUIPartialFailure(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/projects":
			fmt.Fprint(w, `{"projects":[{"id":"project","title":"Lab","mode":"research"}]}`)
		case "/api/agents":
			fmt.Fprint(w, `[]`)
		case "/api/agent-task-snapshot":
			fmt.Fprint(w, `[{"id":"run","agent_id":"a","status":"running"}]`)
		case "/api/issues":
			http.Error(w, "unavailable", 503)
		case "/api/autopilots":
			fmt.Fprint(w, `{"autopilots":[]}`)
		case "/api/compute":
			fmt.Fprint(w, `{"jobs":"bad"}`)
		case "/api/inbox":
			fmt.Fprint(w, `[]`)
		case "/api/runtimes":
			fmt.Fprint(w, `[]`)
		case "/api/agent-quota":
			fmt.Fprint(w, `{}`)
		}
	}))
	defer api.Close()
	data := loadTUI(context.Background(), cli.NewAPIClient(api.URL, "selected", ""), tuiProject{})
	if data.pages[tuiBoard].warning == "" || data.pages[tuiCompute].warning == "" || data.pages[tuiAutopilots].warning != "" || data.pages[tuiAgents].rows[0].task != "run" {
		t.Fatalf("bad partial response %+v", data)
	}
}
