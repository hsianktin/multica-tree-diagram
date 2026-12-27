package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/multica-ai/multica/server/internal/cli"
)

func TestTUIManagerConsent(t *testing.T) {
	m := graphModel([]tuiNode{{ID: "r", Title: "Root"}, {ID: "a", Title: "Bound", Parent: "r"}})
	key := func(k tcell.Key) tuiAction { return m.key(tcell.NewEventKey(k, 0, 0), 24) }
	typeText := func(text string) {
		for _, r := range text {
			if got := m.key(tcell.NewEventKey(tcell.KeyRune, r, 0), 24); got != tuiNone {
				t.Fatalf("action %v typing %q", got, r)
			}
		}
	}
	key(tcell.KeyRight)
	key(tcell.KeyEnter)
	typeText("M")
	if got := tuiScreenText(t, &m, 40, 10); !strings.Contains(got, "Manager") || !strings.Contains(got, "Bound") {
		t.Fatal(got)
	}
	if key(tcell.KeyCtrlY) != tuiNone || key(tcell.KeyEnter) != tuiNone || m.panel.review {
		t.Fatal("empty send")
	}
	typeText("q?rM中文")
	if key(tcell.KeyCtrlY) != tuiNone || key(tcell.KeyEnter) != tuiNone || !m.panel.review {
		t.Fatal("missing review")
	}
	if got := tuiScreenText(t, &m, 80, 24); !strings.Contains(got, "[Node a] Bound") || !strings.Contains(got, "q?rM中文") {
		t.Fatal(got)
	}
	key(tcell.KeyEscape)
	if m.panel.review || m.panel.draft != "q?rM中文" {
		t.Fatal("discarded draft")
	}
	key(tcell.KeyEnter)
	if key(tcell.KeyCtrlY) != tuiSend || key(tcell.KeyCtrlY) != tuiNone {
		t.Fatal("duplicate or missing send")
	}
	id := m.panel.messageID
	m.panel.finishSend(tuiReceipt{err: fmt.Errorf("network")})
	key(tcell.KeyEnter)
	if key(tcell.KeyCtrlY) != tuiSend || m.panel.messageID != id {
		t.Fatal("retry changed message ID")
	}
	m.panel.finishSend(tuiReceipt{delivery: "queued"})
	if m.panel.draft != "" || m.panel.review || m.panel.sending {
		t.Fatal("failed to clear sent draft")
	}
	typeText("discard")
	key(tcell.KeyEscape)
	if m.panel != nil || m.selected(tuiTree).id != "a" {
		t.Fatal("cancel lost selection")
	}
	typeText("Mcheck")
	m.update(graphModel([]tuiNode{{ID: "r", Title: "Other"}}).tuiData)
	key(tcell.KeyEnter)
	if key(tcell.KeyCtrlY) == tuiSend || m.panel.node.ID != "a" {
		t.Fatal("retargeted a removed node")
	}
}

func TestTUIManagerAPI(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Workspace-ID") != "workspace" {
			t.Error("wrong scope")
		}
		switch r.Method + " " + r.URL.RequestURI() {
		case "GET /api/projects/p/messages":
			fmt.Fprint(w, `[{"id":"m","workspace_id":"workspace","project_id":"p","node_id":null,"role":"agent","content":"Manager reply"}]`)
		case "POST /api/projects/p/steer":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if len(body) != 2 || body["content"] != "[Node a] Bound\nWhy?" || body["message_id"] == "" {
				t.Errorf("invalid manager draft %v", body)
			}
			fmt.Fprintf(w, `{"id":%q,"workspace_id":"workspace","project_id":"p","node_id":null,"manager_delivery":"steered"}`, body["message_id"])
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	c := cli.NewAPIClient(api.URL, "workspace", "")
	d := loadTUIPanel(context.Background(), c, "p", tuiNode{})
	if !strings.Contains(d.conversation, "Manager reply") {
		t.Fatal(d.conversation)
	}
	got := sendTUIManager(context.Background(), c, "p", "id", "[Node a] Bound\nWhy?")
	if got.err != nil || got.delivery != "steered" {
		t.Fatal(got)
	}
	if got := sendTUIManager(context.Background(), c, "outside", "id", "draft"); got.err == nil {
		t.Fatal("missing error")
	}
}
