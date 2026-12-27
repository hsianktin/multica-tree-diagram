package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestTaskTerminalTicketRequiresLiveBoundTerminal(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	_, taskID := interventionFixture(t, "terminal ticket")
	cfg := testHandler.cfg
	testHandler.cfg.TerminalBridgeURL = "http://127.0.0.1:8095"
	testHandler.cfg.TerminalBridgeToken = "test"
	t.Cleanup(func() { testHandler.cfg = cfg })
	req := func() *http.Request {
		return memberInterventionRequest(t, http.MethodPost, taskID, map[string]any{"read_only": true})
	}
	testutil.Call(t, testHandler.CreateTaskTerminalTicket, req()).Want(http.StatusConflict)
	if code := reportTaskTerminal(t, taskID, map[string]any{"socket": "multica", "session": "multica-" + taskID, "host": "demo1"}); code != 200 {
		t.Fatal(code)
	}

	var body struct {
		Ticket string `json:"ticket"`
	}
	testutil.Call(t, testHandler.CreateTaskTerminalTicket, req()).Want(http.StatusOK).JSON(&body)
	value, ok := testHandler.terminalTickets.LoadAndDelete(body.Ticket)
	if !ok || len(body.Ticket) < 32 {
		t.Fatal("ticket missing")
	}
	ticket := value.(terminalTicket)
	if ticket.TaskID != taskID || !ticket.ReadOnly || ticket.UserID == "" || time.Until(ticket.Expires) > 31*time.Second {
		t.Fatalf("invalid binding: %+v", ticket)
	}
	if _, ok := testHandler.terminalTickets.LoadAndDelete(body.Ticket); ok {
		t.Fatal("ticket reused")
	}
}

func TestTaskTerminalWebSocketTicketProxyAndAudit(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	_, taskID := interventionFixture(t, "browser terminal proxy")
	if code := reportTaskTerminal(t, taskID, map[string]any{"socket": "multica", "session": "multica-" + taskID, "host": "demo1"}); code != 200 {
		t.Fatal(code)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer bridge-secret" || r.URL.Path != "/tasks/"+taskID {
			http.Error(w, "bad binding", 403)
			return
		}
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		for {
			kind, data, err := ws.ReadMessage()
			if err != nil {
				return
			}
			if ws.WriteMessage(kind, data) != nil {
				return
			}
		}
	}))
	defer upstream.Close()
	cfg := testHandler.cfg
	testHandler.cfg.TerminalBridgeURL = upstream.URL
	testHandler.cfg.TerminalBridgeToken = "bridge-secret"
	t.Cleanup(func() { testHandler.cfg = cfg })

	var body struct {
		Ticket string `json:"ticket"`
	}
	testutil.Call(t, testHandler.CreateTaskTerminalTicket, memberInterventionRequest(t, http.MethodPost, taskID, map[string]any{"read_only": true})).Want(http.StatusOK).JSON(&body)
	done := make(chan struct{}, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		testHandler.TaskTerminalWebSocket(w, r)
		done <- struct{}{}
	}))
	defer server.Close()
	addr := "ws" + strings.TrimPrefix(server.URL, "http")
	browser, _, err := websocket.DefaultDialer.Dial(addr, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = browser.SetReadDeadline(time.Now().Add(5 * time.Second))
	if err := browser.WriteJSON(body); err != nil {
		t.Fatal(err)
	}
	var ready map[string]string
	if err := browser.ReadJSON(&ready); err != nil || ready["type"] != "ready" {
		t.Fatalf("ready=%v err=%v", ready, err)
	}
	if err := browser.WriteJSON(map[string]string{"type": "ping"}); err != nil {
		t.Fatal(err)
	}
	var echoed map[string]string
	if err := browser.ReadJSON(&echoed); err != nil || echoed["type"] != "ping" {
		t.Fatalf("echo=%v err=%v", echoed, err)
	}
	browser.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("detach did not finish")
	}
	audit := listInterventionsAsMember(t, taskID)
	if len(audit) != 2 || audit[0].Kind != "attach" || audit[1].Kind != "detach" {
		t.Fatalf("audit=%+v", audit)
	}
	replay, _, err := websocket.DefaultDialer.Dial(addr, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer replay.Close()
	_ = replay.SetReadDeadline(time.Now().Add(2 * time.Second))
	_ = replay.WriteJSON(body)
	if _, _, err := replay.ReadMessage(); err == nil {
		t.Fatal("single-use ticket accepted twice")
	}
}
