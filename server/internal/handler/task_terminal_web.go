package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/realtime"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type terminalTicket struct {
	TaskID, WorkspaceID, UserID string
	ReadOnly                    bool
	Expires                     time.Time
}

func (h *Handler) taskHasTerminal(ctx context.Context, task db.AgentTaskQueue) bool {
	if task.Status != "running" {
		return false
	}
	var raw []byte
	if h.DB.QueryRow(ctx, `SELECT terminal FROM agent_task_queue WHERE id=$1`, task.ID).Scan(&raw) != nil {
		return false
	}
	var info TaskTerminalInfo
	if json.Unmarshal(raw, &info) != nil {
		return false
	}
	return info.Socket == "multica" && info.Session == "multica-"+uuidToString(task.ID)
}

func (h *Handler) CreateTaskTerminalTicket(w http.ResponseWriter, r *http.Request) {
	if isMachineCredentialActor(r) {
		writeError(w, 403, "terminal access requires a human member")
		return
	}
	task, wsID, ok := h.loadTaskForMember(w, r)
	if !ok {
		return
	}
	if h.cfg.TerminalBridgeURL == "" || h.cfg.TerminalBridgeToken == "" || h.terminalTickets == nil {
		writeError(w, 503, "browser terminal is not configured")
		return
	}
	if !h.taskHasTerminal(r.Context(), task) {
		writeError(w, 409, "This run has no interactive terminal. Start a new run with terminal mode enabled.")
		return
	}
	var req struct {
		ReadOnly bool `json:"read_only"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req) != nil {
		writeError(w, 400, "invalid request")
		return
	}
	token := randomID() + randomID()
	h.terminalTickets.Store(token, terminalTicket{TaskID: uuidToString(task.ID), WorkspaceID: wsID, UserID: requestUserID(r), ReadOnly: req.ReadOnly, Expires: time.Now().Add(30 * time.Second)})
	time.AfterFunc(30*time.Second, func() { h.terminalTickets.Delete(token) })
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]string{"ticket": token})
}

// Tickets travel in the first WebSocket frame, never in URLs or access logs.
// Normal authenticated POST issues them, so both cookie and bearer clients work.
func (h *Handler) TaskTerminalWebSocket(w http.ResponseWriter, r *http.Request) {
	upgrader := websocket.Upgrader{CheckOrigin: realtime.CheckOrigin}
	browser, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer browser.Close()
	browser.SetReadLimit(64 << 10)
	_ = browser.SetReadDeadline(time.Now().Add(5 * time.Second))
	var auth struct {
		Ticket string `json:"ticket"`
	}
	if browser.ReadJSON(&auth) != nil {
		return
	}
	if h.terminalTickets == nil {
		return
	}
	value, ok := h.terminalTickets.LoadAndDelete(auth.Ticket)
	if !ok {
		return
	}
	ticket := value.(terminalTicket)
	if time.Now().After(ticket.Expires) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	// Rebuild the member context from the ticket's server-owned identity,
	// then reuse the same task/agent/private-chat access checks as the CLI.
	checked := r.Clone(ctx)
	checked.Header = r.Header.Clone()
	checked.Header.Set("X-User-ID", ticket.UserID)
	route := chi.NewRouteContext()
	route.URLParams.Add("taskId", ticket.TaskID)
	checked = checked.WithContext(context.WithValue(checked.Context(), chi.RouteCtxKey, route))
	allowed := func() bool {
		member, err := h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: parseUUID(ticket.UserID), WorkspaceID: parseUUID(ticket.WorkspaceID)})
		if err != nil {
			return false
		}
		req := checked.WithContext(middleware.SetMemberContext(checked.Context(), ticket.WorkspaceID, member))
		capture := &rpcResponseCapture{}
		task, _, ok := h.loadTaskForMember(capture, req)
		if !ok {
			slog.Warn("terminal access check failed", "status", capture.status, "body", capture.body.String())
		}
		return ok && h.taskHasTerminal(ctx, task)
	}
	if !allowed() {
		slog.Warn("terminal ticket access revoked", "task_id", ticket.TaskID)
		return
	}
	target, err := url.Parse(h.cfg.TerminalBridgeURL)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") {
		return
	}
	if target.Scheme == "https" {
		target.Scheme = "wss"
	} else {
		target.Scheme = "ws"
	}
	target.Path = "/tasks/" + ticket.TaskID
	target.RawQuery = fmt.Sprintf("read_only=%t", ticket.ReadOnly)
	headers := http.Header{"Authorization": []string{"Bearer " + h.cfg.TerminalBridgeToken}}
	bridge, _, err := websocket.DefaultDialer.DialContext(ctx, target.String(), headers)
	if err != nil {
		_ = browser.WriteJSON(map[string]string{"type": "error", "message": "Terminal host is unavailable."})
		return
	}
	defer bridge.Close()
	mode := "browser interactive"
	if ticket.ReadOnly {
		mode = "browser read-only"
	}
	audit := func(kind string) error {
		auditCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		tag, err := h.DB.Exec(auditCtx, `INSERT INTO task_intervention (id,workspace_id,task_id,issue_id,agent_id,session_id,actor_type,actor_id,kind,content,status,delivered_at)
   SELECT gen_random_uuid(),$5,id,issue_id,agent_id,session_id,'member',$2,$3,$4,'delivered',now() FROM agent_task_queue WHERE id=$1 AND (status='running' OR $3='detach')`, parseUUID(ticket.TaskID), parseUUID(ticket.UserID), kind, mode, parseUUID(ticket.WorkspaceID))
		if err == nil && tag.RowsAffected() != 1 {
			return fmt.Errorf("task ended before attach")
		}
		return err
	}
	if err := audit("attach"); err != nil {
		slog.Warn("terminal attach audit failed", "error", err)
		return
	}
	defer func() { _ = audit("detach") }()
	_ = browser.SetReadDeadline(time.Time{})
	if browser.WriteJSON(map[string]string{"type": "ready"}) != nil {
		return
	}
	// Either side closing detaches only this transport; tmux and the task live on.
	relayDone := make(chan struct{})
	go func() {
		defer close(relayDone)
		defer browser.Close()
		for {
			kind, data, err := bridge.ReadMessage()
			if err != nil {
				return
			}
			_ = browser.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if browser.WriteMessage(kind, data) != nil {
				return
			}
		}
	}()
	defer func() { _ = bridge.Close(); <-relayDone }()
	checkDone := make(chan struct{})
	go func() {
		defer close(checkDone)
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				_ = browser.Close()
				return
			case <-tick.C:
				if !allowed() {
					_ = browser.Close()
					return
				}
			}
		}
	}()
	defer func() { cancel(); <-checkDone }()
	for {
		kind, data, err := browser.ReadMessage()
		if err != nil {
			return
		}
		if kind != websocket.TextMessage {
			return
		}
		_ = bridge.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if bridge.WriteMessage(kind, data) != nil {
			return
		}
	}
}
