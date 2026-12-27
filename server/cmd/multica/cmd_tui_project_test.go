package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/multica-ai/multica/server/internal/cli"
)

func TestTUIProjectScope(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Workspace-ID") != "selected" || r.Method != http.MethodGet {
			t.Errorf("wrong workspace or method %v", r.URL)
		}
		switch r.URL.Path {
		case "/api/agents":
			fmt.Fprint(w, `[{"id":"a","name":"Ada"},{"id":"b","name":"Outside"}]`)
		case "/api/runtimes":
			fmt.Fprint(w, `[]`)
		case "/api/agent-quota":
			fmt.Fprint(w, `{}`)
		case "/api/agent-task-snapshot":
			fmt.Fprint(w, `[{"id":"run","agent_id":"a","status":"running","issue_id":"i"},{"id":"outside","agent_id":"a","status":"running","issue_id":"other"}]`)
		case "/api/issues":
			if r.URL.Query().Get("project_id") != "p" || r.URL.Query().Get("open_only") != "true" {
				t.Error("missing issue filter")
			}
			fmt.Fprint(w, `{"issues":[{"id":"i","project_id":"p","identifier":"A-1","title":"Study","status":"blocked"},{"id":"other","project_id":"b","title":"Outside"}]}`)
		case "/api/autopilots":
			fmt.Fprint(w, `{"autopilots":[{"id":"x","title":"Daily","project_id":"p"},{"id":"y","title":"Outside"}]}`)
		case "/api/compute":
			if r.URL.Query().Get("project_id") != "p" {
				t.Error("missing job filter")
			}
			fmt.Fprint(w, `{"jobs":[{"id":"j","project_id":"p","owner_issue_id":"i","hostname":"node"},{"id":"k","project_id":"b","hostname":"Outside"}]}`)
		case "/api/projects/p/tree":
			fmt.Fprint(w, `{"nodes":[{"id":"child","title":"Claim","parent_node_id":"root","issue_id":"i","is_active_front":true},{"id":"root","title":"Goal"}]}`)
		case "/api/inbox":
			fmt.Fprint(w, `[]`)
		default:
			t.Errorf("unexpected request %v", r.URL)
		}
	}))
	defer api.Close()
	project := tuiProject{ID: "p", Title: "Study", Mode: "research"}
	data := loadTUI(context.Background(), cli.NewAPIClient(api.URL, "selected", ""), project)
	for page, want := range map[int]string{tuiAgents: "Ada", tuiBoard: "Study", tuiAutopilots: "Daily", tuiStats: "1 blocked", tuiCompute: "A-1", tuiTree: "Claim"} {
		p := data.pages[page]
		if p.warning != "" || !strings.Contains(fmt.Sprint(p.rows), want) || strings.Contains(strings.ToLower(fmt.Sprint(p.rows)), "outside") {
			t.Errorf("page %d = %+v", page, p)
		}
	}
	if got := data.overview; !strings.Contains(got, "Tasks 1") || !strings.Contains(got, "Open 1") || !strings.Contains(got, "Jobs 1") || !strings.Contains(got, "Autopilots 1") {
		t.Fatal(got)
	}
	tree := data.pages[tuiTree].rows
	if len(tree) != 2 || tree[0].id != "root" || tree[1].issue != "i" || !strings.Contains(tree[1].detail, "A-1") {
		t.Fatalf("tree %+v", tree)
	}
}

func TestTUIProjectNavigation(t *testing.T) {
	m := tuiModel{page: tuiBoard}
	press := func(r rune) tuiAction { return m.key(tcell.NewEventKey(tcell.KeyRune, r, 0), 24) }
	key := func(k tcell.Key) tuiAction { return m.key(tcell.NewEventKey(k, 0, 0), 24) }
	var data tuiData
	data.pages[tuiBoard].rows = []tuiRow{{id: "a", label: "Development"}, {id: "b", label: "Query", status: "research"}}
	m.update(data)
	press('/')
	press('q')
	m.update(data)
	if key(tcell.KeyEnter) != tuiSwitch || m.project.ID != "b" || m.page != tuiTree || m.selected(tuiBoard).id != "" {
		t.Fatal("search and open research")
	}
	var research tuiData
	research.pages[tuiTree].rows = tuiTreeRows([]tuiNode{{ID: "node", Issue: "linked", Summary: "Proof sketch"}}, nil)
	research.pages[tuiBoard].rows = []tuiRow{{id: "first"}, {id: "linked"}}
	m.update(research)
	key(tcell.KeyEnter)
	if m.panel == nil || !strings.Contains(tuiScreenText(t, &m, 80, 24), "Proof sketch") {
		t.Fatal("did not open inspector")
	}
	key(tcell.KeyEscape)
	if m.panel != nil || m.selected(tuiTree).id != "node" {
		t.Fatal("lost graph selection")
	}
	key(tcell.KeyEnter)
	press('i')
	if m.panel != nil || m.page != tuiBoard || m.selected(m.page).id != "linked" {
		t.Fatal("open linked issue")
	}
	if key(tcell.KeyEscape) != tuiSwitch || m.project.ID != "" {
		t.Fatal("return to projects")
	}
	m.update(data)
	if m.selected(m.page).id != "b" {
		t.Fatal("lost project selection")
	}
	press('g')
	if key(tcell.KeyEnter) != tuiSwitch || m.project.ID != "a" || m.page != tuiBoard {
		t.Fatal("open development")
	}
	press('6')
	if m.page != tuiInbox {
		t.Fatal("expected Inbox at slot 6 in a development project")
	}
	for _, page := range m.pageOrder() {
		if page == tuiTree {
			t.Fatal("tree visible in development")
		}
	}
}

func TestTUIProjectFlag(t *testing.T) {
	projects := []tuiProject{{ID: "1234abcd-0000-4000-8000-000000000001", Title: "Query"}, {ID: "1234efab-0000-4000-8000-000000000002", Title: "Other"}}
	for _, ref := range []string{"query", "1234AB", projects[0].ID} {
		p, err := tuiFindProject(projects, ref)
		if err != nil || p != projects[0] {
			t.Errorf("%q resolved to %+v, %v", ref, p, err)
		}
	}
	for _, ref := range []string{"1234", "123", "missing", "Que"} {
		if _, err := tuiFindProject(projects, ref); err == nil {
			t.Errorf("accepted %q", ref)
		}
	}
}

func TestTUIProjectIssueFailure(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/issues":
			http.Error(w, "unavailable", 503)
		case "/api/agent-task-snapshot":
			fmt.Fprint(w, `[{"id":"run","status":"running","issue_id":"i"}]`)
		case "/api/agents":
			fmt.Fprint(w, "[]")
		case "/api/compute":
			fmt.Fprint(w, `{"jobs":[{"id":"j","project_id":"p"}]}`)
		case "/api/inbox":
			fmt.Fprint(w, `[]`)
		default:
			fmt.Fprint(w, "{}")
		}
	}))
	defer api.Close()
	data := loadTUI(context.Background(), cli.NewAPIClient(api.URL, "selected", ""), tuiProject{ID: "p"})
	if data.pages[tuiAgents].warning == "" || len(data.pages[tuiAgents].rows) != 0 || len(data.pages[tuiCompute].rows) != 1 {
		t.Fatalf("bad scoped failure %+v", data)
	}
}
