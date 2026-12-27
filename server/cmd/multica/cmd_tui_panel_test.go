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

func TestTUINodeInspection(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("X-Workspace-ID") != "workspace" {
			t.Errorf("unexpected request %v", r)
		}
		switch r.URL.RequestURI() {
		case "/api/projects/p/messages?node_id=n":
			fmt.Fprint(w, `[{"id":"m","workspace_id":"workspace","project_id":"p","node_id":"n","role":"agent","content":"A reply"}]`)
		case "/api/issues/closed":
			fmt.Fprint(w, `{"id":"closed","workspace_id":"workspace","project_id":"p","identifier":"LAB-42","title":"Solved","description":"Proof details","status":"done"}`)
		case "/api/projects/p/messages?node_id=other":
			fmt.Fprint(w, `[{"id":"m","workspace_id":"workspace","project_id":"p","node_id":null,"role":"agent","content":"wrong thread"}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	c := cli.NewAPIClient(api.URL, "workspace", "")
	m := graphModel([]tuiNode{{ID: "n", Title: "Result", Issue: "closed", Summary: "Statement\nSecond line"}})
	m.key(tcell.NewEventKey(tcell.KeyEnter, 0, 0), 24)
	p := m.panel
	p.data = loadTUIPanel(context.Background(), c, "p", p.node)
	got := tuiScreenText(t, &m, 80, 24)
	for _, want := range []string{"Statement", "Second line", "LAB-42", "done", "Proof details", "A reply"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %s\n%s", want, got)
		}
	}
	p.data = loadTUIPanel(context.Background(), c, "p", tuiNode{ID: "other", Issue: "gone"})
	got = tuiScreenText(t, &m, 80, 24)
	if strings.Contains(got, "wrong thread") || !strings.Contains(got, "Issue unavailable") || !strings.Contains(got, "Conversation unavailable") {
		t.Fatal(got)
	}
}

func TestTUIPanelScroll(t *testing.T) {
	m := graphModel([]tuiNode{{ID: "n", Title: "Node", Summary: strings.Repeat("界", 1000) + " end"}})
	m.key(tcell.NewEventKey(tcell.KeyEnter, 0, 0), 10)
	m.panel.data = &tuiPanelData{hasMessages: true, issue: strings.Repeat("issue text ", 50), conversation: strings.Repeat("Older reply ", 50) + "latest reply"}
	if !strings.Contains(tuiScreenText(t, &m, 40, 10), "latest reply") {
		t.Fatal("missing latest reply on entry")
	}
	for _, title := range []string{"界界", "Linked issue", "Node conversation"} {
		m.key(tcell.NewEventKey(tcell.KeyTab, 0, 0), 10)
		if got := tuiScreenText(t, &m, 40, 10); !strings.Contains(got, title) {
			t.Fatalf("missing %s in %s", title, got)
		}
	}
	m.key(tcell.NewEventKey(tcell.KeyEnd, 0, 0), 10)
	if got := tuiScreenText(t, &m, 40, 10); !strings.Contains(got, "latest reply") || strings.Contains(got, "Tab switch") {
		t.Fatal(got)
	}
}

func TestTUIWrap(t *testing.T) {
	text := "a string with 界 and é and words"
	lines := tuiWrap(text, 10)
	if lines[0] != "a string " || strings.Join(lines, "") != text {
		t.Fatalf("bad wrapping %q", lines)
	}
}
