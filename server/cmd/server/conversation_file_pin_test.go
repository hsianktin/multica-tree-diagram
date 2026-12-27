package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type conversationPin struct {
	Label, Path, Filename string
	AttachmentID          string `json:"attachment_id"`
	Size                  int64
}

func pinRoute(kind, id string) string { return "/api/conversations/" + kind + "/" + id + "/pins" }

func pinBody(field, value string) string { return `{"label":"Draft","` + field + `":"` + value + `"}` }

type apiCall func(method, path, body string, want int, result any)

// callAs sends member requests with a chosen token.
func callAs(t *testing.T, token string) apiCall {
	return func(method, path, body string, want int, result any) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, testServer.URL+path, bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		testutil.WithHeaders(req, "Authorization", "Bearer "+token, "X-Workspace-ID", testWorkspaceID, "Content-Type", "application/json")
		call := testutil.Call(t, testServer.Config.Handler.ServeHTTP, req).Want(want)
		if result != nil {
			call.JSON(result)
		}
	}
}

func wantPins(t *testing.T, call apiCall, kind, id string, want ...conversationPin) {
	t.Helper()
	var got []conversationPin
	call("GET", pinRoute(kind, id), "", 200, &got)
	if len(got) != len(want) {
		t.Fatalf("%s pins = %+v, want %+v", kind, got, want)
	}
	for i := range want {
		if got[i].Label != want[i].Label || got[i].Path != want[i].Path || got[i].AttachmentID != want[i].AttachmentID {
			t.Fatalf("%s pins = %+v, want %+v", kind, got, want)
		}
	}
}

func chatAttachment(t *testing.T, g *gateTree, session string) string {
	t.Helper()
	return g.f.Insert(t, "attachment", testutil.Cols{
		"workspace_id": testWorkspaceID, "chat_session_id": session, "uploader_type": "member", "uploader_id": testUserID,
		"filename": "chat.txt", "url": "https://example.com/chat.txt", "content_type": "text/plain", "size_bytes": 7,
	})
}

func openChat(t *testing.T, g *gateTree, over testutil.Cols) string {
	t.Helper()
	cols := testutil.Cols{"explicitly_created_at": testutil.Raw("now()")}
	for k, v := range over {
		cols[k] = v
	}
	return g.f.ChatSession(t, g.agent, cols)
}

func pinCount(t *testing.T, g *gateTree, conversation string) int {
	t.Helper()
	return g.f.Count(t, `SELECT count(*) FROM conversation_file_pin WHERE conversation_id = $1`, conversation)
}

func TestConversationFilePinsAreIsolated(t *testing.T) {
	g := newGateTree(t, "Isolated pins")
	me := callAs(t, testToken)
	issues := []string{g.backingIssue("One"), g.backingIssue("Two")}
	// The second chat and second issue differ in project: neither needs one.
	g.f.Exec(t, `UPDATE issue SET project_id = NULL WHERE id = $1`, issues[1])
	chats := []string{openChat(t, g, testutil.Cols{"project_id": g.project}), openChat(t, g, nil)}
	issueFiles := []string{createTestAttachment(t, issues[0]), createTestAttachment(t, issues[1])}
	chatFiles := []string{chatAttachment(t, g, chats[0]), chatAttachment(t, g, chats[1])}
	for i := range 2 {
		me("PUT", pinRoute("issue", issues[i]), pinBody("attachment_id", issueFiles[i]), 200, nil)
		me("PUT", pinRoute("chat", chats[i]), pinBody("attachment_id", chatFiles[i]), 200, nil)
	}
	for i := range 2 {
		wantPins(t, me, "issue", issues[i], conversationPin{Label: "Draft", AttachmentID: issueFiles[i]})
		wantPins(t, me, "chat", chats[i], conversationPin{Label: "Draft", AttachmentID: chatFiles[i]})
	}

	// Every attachment is bound to exactly one conversation.
	for _, c := range []struct{ kind, id, attachment string }{
		{"issue", issues[0], issueFiles[1]}, {"issue", issues[0], chatFiles[0]},
		{"chat", chats[0], chatFiles[1]}, {"chat", chats[0], issueFiles[0]},
	} {
		me("PUT", pinRoute(c.kind, c.id), pinBody("attachment_id", c.attachment), 404, nil)
		me("GET", pinRoute(c.kind, c.id)+"/attachment?attachment_id="+c.attachment, "", 404, nil)
	}
	source := g.f.Insert(t, "attachment", testutil.Cols{
		"workspace_id": testWorkspaceID, "issue_id": issues[0], "source_context_id": testutil.Raw("gen_random_uuid()"), "uploader_type": "member",
		"uploader_id": testUserID, "filename": "s.txt", "url": "https://example.com/s.txt", "content_type": "text/plain", "size_bytes": 1,
	})
	me("PUT", pinRoute("issue", issues[0]), pinBody("attachment_id", source), 404, nil)

	replacement := createTestAttachment(t, issues[0])
	me("PUT", pinRoute("issue", issues[0]), pinBody("attachment_id", replacement), 200, nil)
	wantPins(t, me, "issue", issues[0], conversationPin{Label: "Draft", AttachmentID: replacement})
	me("DELETE", pinRoute("issue", issues[0])+"?label=Draft", "", 200, nil)
	wantPins(t, me, "issue", issues[0])
	wantPins(t, me, "issue", issues[1], conversationPin{Label: "Draft", AttachmentID: issueFiles[1]})

	// Moving an attachment away hides its pin.
	g.f.Exec(t, `UPDATE attachment SET issue_id = $1 WHERE id = $2`, issues[0], issueFiles[1])
	wantPins(t, me, "issue", issues[1])

	for _, bad := range []string{`{"label":"Draft"}`, `{"label":"Draft","path":"a","attachment_id":"b"}`, `{"label":" ","path":"a"}`, pinBody("attachment_id", "invalid")} {
		me("PUT", pinRoute("issue", issues[0]), bad, 400, nil)
	}
	me("GET", pinRoute("project", g.project), "", 404, nil)
	me("GET", pinRoute("issue", "invalid"), "", 400, nil)
}

func TestConversationFilePinPathsStayInTheirProject(t *testing.T) {
	g := newGateTree(t, "Path pins")
	other := newGateTree(t, "Other paths")
	me := callAs(t, testToken)
	base := t.TempDir()
	t.Setenv("MULTICA_PROJECT_FILES_ROOT", base)
	for _, project := range []string{g.project, other.project} {
		dir := filepath.Join(base, testWorkspaceID, project)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "a.pdf"), []byte("pdf"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	issue, chat := g.backingIssue("Paper"), openChat(t, g, testutil.Cols{"project_id": g.project})
	want := conversationPin{Label: "Draft", Path: "a.pdf"}
	for _, c := range []struct{ kind, id, table string }{{"issue", issue, "issue"}, {"chat", chat, "chat_session"}} {
		route := pinRoute(c.kind, c.id)
		for _, path := range []string{"../a.pdf", ".hidden", "absent", "."} {
			me("PUT", route, pinBody("path", path), 404, nil)
		}
		me("PUT", route, pinBody("path", "a.pdf"), 200, nil)
		wantPins(t, me, c.kind, c.id, want)
		// The other project has the same path, and must not inherit the pin.
		g.f.Exec(t, `UPDATE `+c.table+` SET project_id = $1 WHERE id = $2`, other.project, c.id)
		wantPins(t, me, c.kind, c.id)
		g.f.Exec(t, `UPDATE `+c.table+` SET project_id = NULL WHERE id = $1`, c.id)
		wantPins(t, me, c.kind, c.id)
		me("PUT", route, pinBody("path", "a.pdf"), 404, nil)
		g.f.Exec(t, `UPDATE `+c.table+` SET project_id = $1 WHERE id = $2`, g.project, c.id)
		wantPins(t, me, c.kind, c.id, want)
	}
}

func TestConversationFilePinAccess(t *testing.T) {
	g := newGateTree(t, "Pin access")
	other := newGateTree(t, "Other access")
	me := callAs(t, testToken)
	issue := g.backingIssue("Paper")
	chat, sibling := openChat(t, g, testutil.Cols{"project_id": g.project}), openChat(t, g, testutil.Cols{"project_id": g.project})
	issueFile, chatFile := createTestAttachment(t, issue), chatAttachment(t, g, chat)
	me("PUT", pinRoute("issue", issue), pinBody("attachment_id", issueFile), 200, nil)
	me("PUT", pinRoute("chat", chat), pinBody("attachment_id", chatFile), 200, nil)

	denied := func(call apiCall, kind, id, attachment string, want int) {
		t.Helper()
		route := pinRoute(kind, id)
		call("GET", route, "", want, nil)
		call("PUT", route, pinBody("attachment_id", attachment), want, nil)
		call("DELETE", route+"?label=Draft", "", want, nil)
		call("GET", route+"/attachment?attachment_id="+attachment, "", want, nil)
	}

	const email = "conversation-pin-member@example.test"
	member := g.f.User(t, "Member", email)
	token, err := generateTestJWT(member, email, "Member")
	if err != nil {
		t.Fatal(err)
	}
	colleague := callAs(t, token)
	denied(colleague, "issue", issue, issueFile, 404) // Not in this workspace yet.
	denied(colleague, "chat", chat, chatFile, 404)
	g.f.Member(t, testWorkspaceID, member, "admin")
	wantPins(t, colleague, "issue", issue, conversationPin{Label: "Draft", AttachmentID: issueFile})
	denied(colleague, "chat", chat, chatFile, 403) // Admins do not read private chats.

	// A conversation of another workspace is absent from this one.
	workspace := g.f.Workspace(t, "Pin tenant", "conversation-pin-tenant")
	g.f.Member(t, workspace, testUserID, "owner")
	for _, route := range []string{pinRoute("issue", issue), pinRoute("chat", chat)} {
		propositionRequest(t, "GET", route, workspace, "", 404, nil)
		propositionRequest(t, "DELETE", route+"?label=Draft", workspace, "", 404, nil)
	}

	running := func(g *gateTree, cols testutil.Cols) apiCall {
		cols["status"], cols["runtime_id"] = "running", g.runtime
		return researchTaskAPI(t, g, g.f.Task(t, g.agent, cols), g.agent)
	}
	issueTask := running(g, testutil.Cols{"issue_id": g.backingIssue("Same project")})
	chatTask := running(g, testutil.Cols{"chat_session_id": chat})
	foreignTask := running(other, testutil.Cols{"issue_id": other.backingIssue("Foreign")})
	issueTask("PUT", pinRoute("issue", issue), pinBody("attachment_id", issueFile), 200, nil)
	chatTask("PUT", pinRoute("chat", chat), pinBody("attachment_id", chatFile), 200, nil)
	wantPins(t, chatTask, "chat", chat, conversationPin{Label: "Draft", AttachmentID: chatFile})
	denied(foreignTask, "issue", issue, issueFile, 404)
	// Same project, same agent and same user, but not the token's own chat.
	denied(issueTask, "chat", chat, chatFile, 404)
	denied(chatTask, "chat", sibling, chatFile, 404)
	denied(foreignTask, "chat", chat, chatFile, 404)
	wantPins(t, me, "issue", issue, conversationPin{Label: "Draft", AttachmentID: issueFile})
	wantPins(t, me, "chat", chat, conversationPin{Label: "Draft", AttachmentID: chatFile})
}

// uploadTo posts a file to a conversation and returns the attachment ID.
func uploadTo(t *testing.T, g *gateTree, token, field, conversation, content string, want int) string {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	_ = form.WriteField(field, conversation)
	part, err := form.CreateFormFile("file", "note.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte(content))
	form.Close()
	resp := conversationHTTP(t, token, "POST", "/api/upload-file", form.FormDataContentType(), &body)
	defer resp.Body.Close()
	var file struct{ ID string }
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		t.Fatalf("upload to %s = %d, want %d: %s", field, resp.StatusCode, want, data)
	}
	if want == 200 {
		if err := json.Unmarshal(data, &file); err != nil {
			t.Fatal(err)
		}
		g.f.Cleanup(t, `DELETE FROM attachment WHERE id = $1`, file.ID)
	}
	return file.ID
}

func conversationHTTP(t *testing.T, token, method, path, contentType string, body io.Reader) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, testServer.URL+path, body)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WithHeaders(req, "Authorization", "Bearer "+token, "X-Workspace-ID", testWorkspaceID, "Content-Type", contentType)
	resp, err := testServer.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func wantBytes(t *testing.T, token, kind, id, attachment, want string) {
	t.Helper()
	resp := conversationHTTP(t, token, "GET", pinRoute(kind, id)+"/attachment?attachment_id="+attachment, "", nil)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != 200 || string(data) != want {
		t.Fatalf("%s attachment = %d %q (%v)", kind, resp.StatusCode, data, err)
	}
}

func TestConversationAttachmentBytesWithoutProject(t *testing.T) {
	g := newGateTree(t, "Pin bytes")
	issue, chat := g.f.Issue(t, "No project"), openChat(t, g, nil)
	wantBytes(t, testToken, "issue", issue, uploadTo(t, g, testToken, "issue_id", issue, "issue bytes", 200), "issue bytes")
	wantBytes(t, testToken, "chat", chat, uploadTo(t, g, testToken, "chat_session_id", chat, "chat bytes", 200), "chat bytes")
}

// The CLI publishes from a chat run by reading the session, uploading to it and
// pinning the result. The run's token carries the runtime owner, who here is not
// the chat's creator, so only the task's own chat may authorize it.
func TestChatTaskPublishesToItsOwnChat(t *testing.T) {
	g := newGateTree(t, "Pin publish")
	const email = "conversation-pin-creator@example.test"
	creator := g.f.User(t, "Creator", email)
	g.f.Member(t, testWorkspaceID, creator, "member")
	chat := openChat(t, g, testutil.Cols{"creator_id": creator, "project_id": g.project})
	owned := openChat(t, g, testutil.Cols{"project_id": g.project}) // Created by the token's own user.
	task := g.f.Task(t, g.agent, testutil.Cols{"chat_session_id": chat, "status": "running", "runtime_id": g.runtime})
	token := chatTaskToken(t, g, task)
	agent := callAs(t, token)

	var session struct {
		ID        string
		ProjectID string `json:"project_id"`
	}
	agent("GET", "/api/chat/sessions/"+chat, "", 200, &session)
	if session.ID != chat || session.ProjectID != g.project {
		t.Fatalf("own chat = %+v", session)
	}
	file := uploadTo(t, g, token, "chat_session_id", chat, "agent bytes", 200)
	agent("PUT", pinRoute("chat", chat), pinBody("attachment_id", file), 200, nil)
	wantBytes(t, token, "chat", chat, file, "agent bytes")

	creatorToken, err := generateTestJWT(creator, email, "Creator")
	if err != nil {
		t.Fatal(err)
	}
	// The creator reads the pin only while they may use the chat's agent.
	callAs(t, creatorToken)("GET", pinRoute("chat", chat), "", 403, nil)
	g.f.Exec(t, `UPDATE agent SET permission_mode = 'public_to' WHERE id = $1`, g.agent)
	g.f.Insert(t, "agent_invocation_target", testutil.Cols{"agent_id": g.agent, "target_type": "member", "target_id": creator})
	wantPins(t, callAs(t, creatorToken), "chat", chat, conversationPin{Label: "Draft", AttachmentID: file})

	// Another chat stays closed, even one the token's user created.
	agent("GET", "/api/chat/sessions/"+owned, "", 404, nil)
	uploadTo(t, g, token, "chat_session_id", owned, "x", 404)
	agent("PUT", pinRoute("chat", owned), pinBody("attachment_id", file), 404, nil)
	// The binding opens nothing else on the session, and nothing to that user.
	agent("DELETE", "/api/chat/sessions/"+chat, "", 403, nil)
	callAs(t, testToken)("GET", "/api/chat/sessions/"+chat, "", 403, nil)
	uploadTo(t, g, testToken, "chat_session_id", chat, "x", 403)
}

func chatTaskToken(t *testing.T, g *gateTree, task string) string {
	t.Helper()
	token, err := auth.GenerateAgentTaskToken()
	if err != nil {
		t.Fatal(err)
	}
	g.f.Insert(t, "task_token", testutil.Cols{
		"token_hash": auth.HashToken(token), "task_id": task, "agent_id": g.agent,
		"workspace_id": testWorkspaceID, "user_id": testUserID, "expires_at": time.Now().Add(time.Hour),
	})
	return token
}

func TestConversationFilePinCleanup(t *testing.T) {
	g := newGateTree(t, "Pin cleanup")
	me := callAs(t, testToken)
	base := t.TempDir()
	t.Setenv("MULTICA_PROJECT_FILES_ROOT", base)
	dir := filepath.Join(base, testWorkspaceID, g.project)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.pdf"), []byte("pdf"), 0600); err != nil {
		t.Fatal(err)
	}
	deleted, batch, survivor, manager := g.backingIssue("Deleted"), g.backingIssue("Batch"), g.backingIssue("Survivor"), g.backingIssue("Manager")
	chat, keptChat := openChat(t, g, nil), openChat(t, g, testutil.Cols{"project_id": g.project})
	for _, issue := range []string{deleted, batch, survivor, manager} {
		me("PUT", pinRoute("issue", issue), pinBody("attachment_id", createTestAttachment(t, issue)), 200, nil)
	}
	me("PUT", pinRoute("issue", survivor), `{"label":"Path","path":"a.pdf"}`, 200, nil)
	me("PUT", pinRoute("chat", keptChat), `{"label":"Path","path":"a.pdf"}`, 200, nil)
	me("PUT", pinRoute("chat", chat), pinBody("attachment_id", chatAttachment(t, g, chat)), 200, nil)

	me("DELETE", "/api/issues/"+deleted, "", 204, nil)
	me("POST", "/api/issues/batch-delete", `{"issue_ids":["`+batch+`"]}`, 200, nil)
	me("DELETE", "/api/chat/sessions/"+chat, "", 204, nil)
	for _, id := range []string{deleted, batch, chat} {
		if n := pinCount(t, g, id); n != 0 {
			t.Fatalf("%d pins outlived their conversation", n)
		}
	}

	// Project deletion drops its path pins and the manager conversation. The
	// surviving issue keeps the attachment it owns.
	g.f.Exec(t, `UPDATE project SET manager_agent_id = $1, manager_issue_id = $2, manager_assigned_by = $3 WHERE id = $4`, g.agent, manager, testUserID, g.project)
	me("DELETE", g.base, "", 204, nil)
	if m, s, c := pinCount(t, g, manager), pinCount(t, g, survivor), pinCount(t, g, keptChat); m != 0 || s != 1 || c != 0 {
		t.Fatalf("pins after project delete: manager=%d survivor=%d chat=%d", m, s, c)
	}

	// Sessions of a runtime's system agents cascade away with the agent.
	system := g.f.Agent(t, "Pin system agent", g.runtime, testutil.Cols{"kind": "system"})
	systemChat := g.f.ChatSession(t, system)
	insert := func(workspace, kind, id string) {
		g.f.Exec(t, `INSERT INTO conversation_file_pin (workspace_id, conversation_type, conversation_id, label, attachment_id) VALUES ($1, $2, $3, 'x', gen_random_uuid())`, workspace, kind, id)
	}
	insert(testWorkspaceID, "chat", systemChat)
	insert(testWorkspaceID, "chat", keptChat)
	runtime, err := util.ParseUUID(g.runtime)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.New(testPool).DeleteConversationFilePinsBySystemRuntimeAgents(t.Context(), runtime); err != nil {
		t.Fatal(err)
	}
	if s, k := pinCount(t, g, systemChat), pinCount(t, g, keptChat); s != 0 || k != 1 {
		t.Fatalf("pins after runtime cleanup: system=%d ordinary=%d", s, k)
	}

	workspace := g.f.Workspace(t, "Pin teardown", "conversation-pin-teardown")
	g.f.Member(t, workspace, testUserID, "owner")
	insert(workspace, "issue", survivor)
	propositionRequest(t, "DELETE", "/api/workspaces/"+workspace, workspace, "", 204, nil)
	if n := g.f.Count(t, `SELECT count(*) FROM conversation_file_pin WHERE workspace_id = $1`, workspace); n != 0 {
		t.Fatalf("%d pins outlived their workspace", n)
	}
}

// A pin written while its conversation is being deleted must not survive it.
func TestConversationFilePinWriteWaitsForDelete(t *testing.T) {
	g := newGateTree(t, "Pin race")
	issue, chat := g.backingIssue("Racing"), openChat(t, g, nil)
	for _, c := range []struct{ kind, id, table, attachment string }{
		{"issue", issue, "issue", createTestAttachment(t, issue)},
		{"chat", chat, "chat_session", chatAttachment(t, g, chat)},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		tx, err := testPool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(context.Background())
		var pid int
		if err := tx.QueryRow(ctx, `SELECT pg_backend_pid() FROM `+c.table+` WHERE id = $1 FOR UPDATE`, c.id).Scan(&pid); err != nil {
			t.Fatal(err)
		}
		status := make(chan int, 1)
		go func() {
			req, _ := http.NewRequestWithContext(ctx, "PUT", testServer.URL+pinRoute(c.kind, c.id), bytes.NewBufferString(pinBody("attachment_id", c.attachment)))
			testutil.WithHeaders(req, "Authorization", "Bearer "+testToken, "X-Workspace-ID", testWorkspaceID, "Content-Type", "application/json")
			resp, err := testServer.Client().Do(req)
			if err != nil {
				status <- 0
				return
			}
			resp.Body.Close()
			status <- resp.StatusCode
		}()
		for blocked := false; !blocked; {
			if err := testPool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)))`, pid).Scan(&blocked); err != nil {
				t.Fatalf("pin write never waited for the %s lock: %v", c.kind, err)
			}
			time.Sleep(5 * time.Millisecond)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM `+c.table+` WHERE id = $1`, c.id); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if got := <-status; got != 404 || pinCount(t, g, c.id) != 0 {
			t.Fatalf("%s pin racing a delete = %d with %d rows, want 404 and none", c.kind, got, pinCount(t, g, c.id))
		}
	}
}
