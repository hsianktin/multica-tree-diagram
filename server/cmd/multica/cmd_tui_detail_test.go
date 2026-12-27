package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/multica-ai/multica/server/internal/cli"
)

func tuiDetailModel(rows []tuiRow, inbox []tuiInboxItem) tuiModel {
	var m tuiModel
	m.workspace = "ws"
	m.switchProject(tuiProject{ID: "p", Title: "Dev", Mode: "development"})
	var data tuiData
	data.pages[tuiBoard].rows = rows
	data.inbox = inbox
	data.pages[tuiInbox].rows, data.inbox = tuiInboxRows(inbox, m.workspace)
	m.update(data)
	return m
}

func TestTUIInboxRowsDeduplicateAndAnchor(t *testing.T) {
	items := []tuiInboxItem{
		{ID: "other", Workspace: "foreign", Type: "new_comment", Issue: "i1", CreatedAt: "2026-12-17T05:00:00Z"},
		{ID: "archived", Workspace: "ws", Archived: true, Issue: "i1", CreatedAt: "2026-12-17T06:00:00Z"},
		{ID: "old", Workspace: "ws", Type: "new_comment", Issue: "i1", Title: "Old", Read: true, CreatedAt: "2026-12-17T00:00:00Z", Details: map[string]any{"comment_id": "c-anchor"}},
		{ID: "new", Workspace: "ws", Type: "new_comment", Issue: "i1", Title: "New", Read: false, CreatedAt: "2026-12-17T02:00:00Z"},
		{ID: "notec", Workspace: "ws", Type: "issue_assigned", Title: "No issue", Read: true, CreatedAt: "2026-12-17T01:00:00Z", Details: map[string]any{"count": 2}},
	}
	rows, mergedItems := tuiInboxRows(items, "ws")
	if len(rows) != 2 || len(mergedItems) != 2 {
		t.Fatalf("rows=%+v items=%+v", rows, mergedItems)
	}
	if rows[0].id != "new" || rows[0].label != "new_comment" || rows[0].status != "unread" || rows[0].issue != "i1" {
		t.Fatalf("newest merged row = %+v", rows[0])
	}
	if rows[1].id != "notec" || rows[1].issue != "" || rows[1].label != "issue_assigned" {
		t.Fatalf("issue-less row = %+v", rows[1])
	}
	// A merged row keeps the newest notification's identity and fields but
	// preserves the comment anchor from an older item in the same issue thread.
	merged := mergedItems[0]
	if merged.detail("comment_id") != "c-anchor" || merged.ID != "new" || merged.Read {
		t.Fatalf("merge lost anchor: %+v", merged)
	}
	// Unknown details values are ignored rather than breaking the inbox.
	if items[4].detail("count") != "" || items[4].managerProject() != "" {
		t.Fatal("non-string details leaked")
	}
	if got := tuiInboxUnread(mergedItems); got != 1 {
		t.Fatalf("unread = %d", got)
	}
}

func TestTUIInboxOpenConversation(t *testing.T) {
	var requestMu sync.Mutex
	requests := map[string]int{}
	requestCount := func(path string) int {
		requestMu.Lock()
		defer requestMu.Unlock()
		return requests[path]
	}
	requestTotal := func() int {
		requestMu.Lock()
		defer requestMu.Unlock()
		return len(requests)
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("X-Workspace-ID") != "ws" {
			t.Errorf("unexpected request %v", r)
		}
		requestMu.Lock()
		requests[r.URL.Path]++
		requestMu.Unlock()
		switch r.URL.Path {
		case "/api/issues/i1":
			fmt.Fprint(w, `{"id":"i1","workspace_id":"ws","project_id":"p","identifier":"LAB-7","title":"Thread issue","description":"Issue body","status":"todo","priority":"high","assignee_id":"1234abcd","created_at":"2026-12-16T00:00:00Z"}`)
		case "/api/issues/i1/comments":
			fmt.Fprint(w, `[{"id":"c0","issue_id":"i1","author_type":"member","author_id":"m1","content":"Earlier comment","created_at":"2026-12-16T01:00:00Z"},{"id":"c1","issue_id":"i1","author_type":"agent","author_id":"a1","content":"Notified comment body","created_at":"2026-12-17T00:00:00Z"}]`)
		case "/api/projects/mp/messages":
			if r.URL.Query().Get("node_id") != "" {
				t.Errorf("manager messages must not filter node_id: %v", r.URL)
			}
			fmt.Fprint(w, `[{"id":"m0","workspace_id":"ws","project_id":"mp","node_id":null,"role":"user","content":"Earlier main reply"},{"id":"m1","workspace_id":"ws","project_id":"mp","node_id":null,"role":"agent","content":"Manager notified reply"}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	c := cli.NewAPIClient(api.URL, "ws", "")
	item := tuiInboxItem{
		ID: "note", Workspace: "ws", Type: "new_comment", Severity: "info", Issue: "i1",
		Title: "Manager replied", Body: "Notification summary", Read: false, CreatedAt: "2026-12-17T00:00:00Z",
		ActorType: "agent", ActorID: "a1", IssueStatus: "todo", IssuePriority: "high",
		Details: map[string]any{"manager_project_id": "mp", "comment_id": "c1", "message_id": "m1"},
	}
	d := loadTUIDetail(context.Background(), c, item.Issue, item, true, "p")
	for _, want := range []string{"LAB-7", "Thread issue", "Issue body", "Earlier comment", "▶ agent", "Notified comment body", "Manager notified reply", "Main Agent conversation"} {
		if !strings.Contains(d.issue+d.discussion+d.manager+d.managerLabel, want) {
			t.Fatalf("missing %q in %+v", want, d)
		}
	}
	if !strings.Contains(d.discussion, "Notified comment body") || !strings.Contains(d.manager, "▶ agent") {
		t.Fatalf("missing anchors: %q / %q", d.discussion, d.manager)
	}

	// Notification without a linked issue: no issue/manager requests; the
	// overlay still opens as notification-only context.
	before := requestTotal()
	noteOnly := tuiInboxItem{ID: "only", Workspace: "ws", Type: "issue_assigned", Title: "Just a note", Body: "Body line", Read: false}
	empty := loadTUIDetail(context.Background(), c, "", noteOnly, true, "")
	if empty.issue != "" || empty.discussion != "" || empty.manager != "" || requestTotal() != before {
		t.Fatalf("notification-only made requests: %+v", empty)
	}
	m := tuiDetailModel(nil, []tuiInboxItem{noteOnly})
	m.key(tcell.NewEventKey(tcell.KeyRune, '6', 0), 24)
	if m.page != tuiInbox || len(m.pages[tuiInbox].rows) != 1 {
		t.Fatalf("inbox page not reachable: page=%d rows=%d", m.page, len(m.pages[tuiInbox].rows))
	}
	m.key(tcell.NewEventKey(tcell.KeyEnter, 0, 0), 24)
	if m.detail == nil || !m.detail.fromInbox || m.detail.issueID != "" {
		t.Fatal("inbox item did not open")
	}
	m.detail.data = empty
	got := tuiScreenText(t, &m, 80, 24)
	for _, want := range []string{"Inbox message", "Just a note", "Body line", "notification only", "Esc back"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in\n%s", want, got)
		}
	}
	if m.key(tcell.NewEventKey(tcell.KeyRune, 'c', 0), 24) != tuiNone || m.detail.feedback == "" {
		t.Fatal("comment allowed without issue")
	}
	m.key(tcell.NewEventKey(tcell.KeyEscape, 0, 0), 24)
	if m.detail != nil || m.page != tuiInbox || m.selected(tuiInbox).id != "only" {
		t.Fatal("closing detail lost inbox selection")
	}

	// Mapping without manager_project_id: an ordinary issue notification does
	// not inspect the Main Agent thread even if it is a new_comment.
	beforeManager := requestCount("/api/projects/mp/messages")
	plain := tuiDetailModel([]tuiRow{{id: "i1", label: "LAB-7", summary: "Thread issue"}}, nil)
	plain.key(tcell.NewEventKey(tcell.KeyEnter, 0, 0), 24)
	plainNote := tuiInboxItem{ID: "n", Workspace: "ws", Type: "new_comment", Issue: "i1", Details: map[string]any{"comment_id": "c1"}}
	onlyIssue := loadTUIDetail(context.Background(), c, "i1", plainNote, true, "p")
	if onlyIssue.manager != "" || requestCount("/api/projects/mp/messages") != beforeManager {
		t.Fatalf("unexpected manager load: %+v", onlyIssue)
	}
	if plain.detail == nil || plain.detail.issueID != "i1" {
		t.Fatal("issue row did not open detail")
	}
}

func TestTUIDetailValidation(t *testing.T) {
	mode := "valid"
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/issues/i1":
			switch mode {
			case "issue-workspace":
				fmt.Fprint(w, `{"id":"i1","workspace_id":"other","project_id":"p"}`)
			default:
				fmt.Fprint(w, `{"id":"i1","workspace_id":"ws","project_id":"p","identifier":"LAB-1","title":"T"}`)
			}
		case "/api/issues/i1/comments":
			switch mode {
			case "comment-issue":
				fmt.Fprint(w, `[{"id":"c","issue_id":"other","content":"wrong"}]`)
			default:
				fmt.Fprint(w, `[]`)
			}
		case "/api/projects/mp/messages":
			switch mode {
			case "manager-node":
				fmt.Fprint(w, `[{"id":"m","workspace_id":"ws","project_id":"mp","node_id":"n","role":"agent","content":"wrong"}]`)
			default:
				fmt.Fprint(w, `[]`)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	c := cli.NewAPIClient(api.URL, "ws", "")
	item := tuiInboxItem{ID: "n", Workspace: "ws", Type: "new_comment", Issue: "i1", Details: map[string]any{"manager_project_id": "mp"}}
	for _, tc := range []struct{ mode, path, want string }{
		{"issue-workspace", "", "Issue unavailable · unexpected response"},
		{"comment-issue", "", "Discussion unavailable · unexpected response"},
		{"manager-node", "", "Main Agent conversation unavailable · unexpected response"},
	} {
		mode = tc.mode
		d := loadTUIDetail(context.Background(), c, "i1", item, true, "p")
		if !strings.Contains(d.issue+d.discussion+d.manager, tc.want) {
			t.Fatalf("%s: missing %q in %+v", tc.mode, tc.want, d)
		}
	}
	mode = "valid"
	d := loadTUIDetail(context.Background(), c, "i1", item, true, "other")
	if !strings.Contains(d.issue, "Issue unavailable · unexpected response") {
		t.Fatalf("project scope not validated: %+v", d)
	}
}

func TestTUICommentComposeReviewAndRetry(t *testing.T) {
	m := tuiDetailModel([]tuiRow{{id: "i1", label: "LAB-7", summary: "Thread issue"}}, nil)
	key := func(k tcell.Key) tuiAction { return m.key(tcell.NewEventKey(k, 0, 0), 24) }
	press := func(r rune) tuiAction { return m.key(tcell.NewEventKey(tcell.KeyRune, r, 0), 24) }
	if key(tcell.KeyEnter) != tuiNone || m.detail == nil {
		t.Fatal("issue did not open")
	}
	if got := tuiScreenText(t, &m, 80, 24); !strings.Contains(got, "Issue details") || !strings.Contains(got, "Loading") {
		t.Fatal(got)
	}
	// Without loaded header data the fallback destination still comes from the
	// selected issue row, so review cannot hide where the write will go.
	press('c')
	got := tuiScreenText(t, &m, 80, 10)
	if !strings.Contains(got, "Comment → LAB-7 · Thread issue") || !strings.Contains(got, "Esc cancel") {
		t.Fatal(got)
	}
	if key(tcell.KeyEnter) != tuiNone || m.detail.review || m.detail.feedback == "" {
		t.Fatal("empty comment accepted")
	}
	for _, r := range "Fix q? 中文" {
		press(r)
	}
	key(tcell.KeyCtrlJ)
	for _, r := range "second" {
		press(r)
	}
	if !strings.Contains(m.detail.draft, "Fix q? 中文\nsecond") {
		t.Fatal(m.detail.draft)
	}
	key(tcell.KeyEnter)
	if !m.detail.review || m.detail.feedback != "" {
		t.Fatal("did not review")
	}
	got = tuiScreenText(t, &m, 80, 24)
	for _, want := range []string{"Post comment → LAB-7 · Thread issue", "Review", "Fix q? 中文", "second", "Ctrl-Y post", "Esc edit"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in\n%s", want, got)
		}
	}
	key(tcell.KeyEscape)
	if m.detail.review || m.detail.draft != "Fix q? 中文\nsecond" {
		t.Fatal("edit lost draft")
	}
	key(tcell.KeyCtrlU)
	if m.detail.draft != "" {
		t.Fatal("Ctrl-U did not clear")
	}
	key(tcell.KeyEscape)
	if m.detail.composing || m.detail.draft != "" {
		t.Fatal("cancel did not discard draft")
	}
	// Composer intercepts global keys such as q and ?.
	press('c')
	press('q')
	press('?')
	if m.detail == nil || m.detail.draft != "q?" {
		t.Fatal("composer leaked global keys")
	}
	if key(tcell.KeyEscape) != tuiNone || m.detail == nil {
		t.Fatal("cancel closed detail")
	}

	// Review and retry preserve the draft and exact destination.
	press('c')
	for _, r := range "retry me" {
		press(r)
	}
	key(tcell.KeyEnter)
	if got := key(tcell.KeyCtrlY); got != tuiSendComment || !m.detail.sending {
		t.Fatal("missing send")
	}
	if got := key(tcell.KeyCtrlY); got != tuiNone {
		t.Fatal("duplicate send while in flight")
	}
	if got := tuiScreenText(t, &m, 80, 24); !strings.Contains(got, "Posting comment") || strings.Contains(got, "Ctrl-Y post") {
		t.Fatal(got)
	}
	if m.detail.finishComment(tuiCommentReceipt{err: fmt.Errorf("network down")}) {
		t.Fatal("failure reported success")
	}
	if m.detail.sending || !m.detail.review || m.detail.draft != "retry me" || !strings.Contains(m.detail.feedback, "Post failed") {
		t.Fatalf("draft not preserved: %+v", m.detail)
	}
	if got := tuiScreenText(t, &m, 80, 24); !strings.Contains(got, "Post failed") || !strings.Contains(got, "retry me") || !strings.Contains(got, "Ctrl-Y post") {
		t.Fatal(got)
	}
	if got := key(tcell.KeyCtrlY); got != tuiSendComment {
		t.Fatal("missing retry")
	}
	if m.detail.finishComment(tuiCommentReceipt{}) != true {
		t.Fatal("success not accepted")
	}
	if m.detail.draft != "" || m.detail.composing || m.detail.review || m.detail.sending || m.detail.data != nil || !m.detail.landed {
		t.Fatalf("success did not reset composer: %+v", m.detail)
	}
	if key(tcell.KeyEscape) != tuiNone || m.detail != nil {
		t.Fatal("back failed after post")
	}
	// Feed a loaded detail and check sections, anchor landing, and jump-to-run.
	m.detail = &tuiDetail{issueID: "i1", fromInbox: true, fallbackDest: "LAB-7", data: &tuiDetailData{
		issue:      "LAB-7  ·  todo  ·  priority high\nThread issue\nDescription\nBody",
		discussion: strings.Repeat("older comment line\n", 30) + "▶ agent\nnewest anchored comment",
	}}
	got = tuiScreenText(t, &m, 80, 10)
	if !strings.Contains(got, "Inbox message") || !strings.Contains(got, "Destination: LAB-7") || !strings.Contains(got, "newest anchored comment") {
		t.Fatal(got)
	}
	press('t')
	if m.detail == nil || !strings.Contains(m.detail.feedback, "No active run") {
		t.Fatal("missing no-run feedback")
	}
	key(tcell.KeyTab)
	if got := tuiScreenText(t, &m, 80, 12); !strings.Contains(got, "Discussion") && !strings.Contains(got, "newest anchored comment") {
		t.Fatal(got)
	}
}

func TestTUICommentAPI(t *testing.T) {
	mode := "valid"
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/issues/i1/comments" || r.Header.Get("X-Workspace-ID") != "ws" {
			t.Errorf("unexpected request %v %v", r.Method, r.URL)
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body["content"] != "hello\nworld" {
			t.Errorf("content = %q", body["content"])
		}
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("content type = %q", r.Header.Get("Content-Type"))
		}
		switch mode {
		case "bad":
			fmt.Fprint(w, `{"id":"","issue_id":"i1"}`)
		case "other-issue":
			fmt.Fprint(w, `{"id":"c","issue_id":"i2","content":"hello\nworld"}`)
		case "http-error":
			http.Error(w, "denied", http.StatusForbidden)
		default:
			fmt.Fprint(w, `{"id":"c1","issue_id":"i1","content":"hello\nworld","type":"comment"}`)
		}
	}))
	defer api.Close()
	c := cli.NewAPIClient(api.URL, "ws", "")
	if got := postTUIComment(context.Background(), c, "i1", "hello\nworld"); got.err != nil {
		t.Fatal(got.err)
	}
	for _, failure := range []string{"bad", "other-issue", "http-error"} {
		mode = failure
		if got := postTUIComment(context.Background(), c, "i1", "hello\nworld"); got.err == nil {
			t.Fatalf("%s: missing error", failure)
		}
	}
}

func TestTUINewIssueFlow(t *testing.T) {
	m := tuiDetailModel(nil, nil)
	key := func(k tcell.Key) tuiAction { return m.key(tcell.NewEventKey(k, 0, 0), 24) }
	press := func(r rune) tuiAction { return m.key(tcell.NewEventKey(tcell.KeyRune, r, 0), 24) }
	typeText := func(s string) {
		for _, r := range s {
			if got := press(r); got != tuiNone {
				t.Fatalf("typing %q returned %v", string(r), got)
			}
		}
	}
	if got := tuiScreenText(t, &m, 80, 24); !strings.Contains(got, "n new issue") {
		t.Fatal(got)
	}
	press('n')
	if m.newIssue == nil {
		t.Fatal("new issue did not open")
	}
	got := tuiScreenText(t, &m, 80, 12)
	if !strings.Contains(got, "New issue → Dev  ·  p") || !strings.Contains(got, "Destination: Dev") || !strings.Contains(got, "Esc cancel") {
		t.Fatal(got)
	}
	if key(tcell.KeyCtrlY) != tuiNone || m.newIssue.review || m.newIssue.feedback == "" {
		t.Fatal("empty title accepted")
	}
	typeText("NewTitle q?")
	key(tcell.KeyEnter)
	if m.newIssue.field != 1 {
		t.Fatal("Enter did not move to description")
	}
	typeText("Line1")
	key(tcell.KeyCtrlJ)
	typeText("Line2")
	got = tuiScreenText(t, &m, 80, 24)
	if !strings.Contains(got, "NewTitle q?") || !strings.Contains(got, "Line1") || !strings.Contains(got, "Line2") {
		t.Fatal(got)
	}
	if key(tcell.KeyCtrlY) != tuiNone || !m.newIssue.review {
		t.Fatal("missing review")
	}
	got = tuiScreenText(t, &m, 80, 24)
	for _, want := range []string{"Create issue → Dev  ·  p", "Review", "Project: Dev", "NewTitle q?", "Line1", "Line2", "Ctrl-Y create", "Esc edit"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in\n%s", want, got)
		}
	}
	key(tcell.KeyEscape)
	if m.newIssue.review || m.newIssue.title != "NewTitle q?" || !strings.Contains(m.newIssue.description, "Line1\nLine2") {
		t.Fatal("edit lost draft")
	}
	key(tcell.KeyEscape)
	if m.newIssue != nil {
		t.Fatal("cancel did not close new issue")
	}

	// Retry keeps fields and destination.
	press('n')
	typeText("Retry title")
	key(tcell.KeyCtrlY)
	if got := key(tcell.KeyCtrlY); got != tuiCreateIssue || !m.newIssue.sending {
		t.Fatal("missing create")
	}
	if got := key(tcell.KeyCtrlY); got != tuiNone {
		t.Fatal("duplicate create in flight")
	}
	if m.newIssue.finishCreate(tuiCreateReceipt{err: fmt.Errorf("server unavailable")}) {
		t.Fatal("failure reported success")
	}
	if m.newIssue.sending || !m.newIssue.review || m.newIssue.title != "Retry title" || !strings.Contains(m.newIssue.feedback, "Create failed") {
		t.Fatalf("draft not preserved: %+v", m.newIssue)
	}
	got = tuiScreenText(t, &m, 80, 24)
	if !strings.Contains(got, "Create failed") || !strings.Contains(got, "Retry title") || !strings.Contains(got, "Ctrl-Y create") {
		t.Fatal(got)
	}
	if got := key(tcell.KeyCtrlY); got != tuiCreateIssue {
		t.Fatal("missing retry")
	}
	if !m.newIssue.finishCreate(tuiCreateReceipt{id: "newid", identifier: "DEV-9", title: "Retry title"}) {
		t.Fatal("success rejected")
	}

	// Development only, scoped or open; Esc does not quit from the overlay.
	m2 := tuiDetailModel(nil, nil)
	m2.key(tcell.NewEventKey(tcell.KeyRune, 'n', 0), 24)
	m2.key(tcell.NewEventKey(tcell.KeyEscape, 0, 0), 24)
	if m2.newIssue != nil || m2.page != tuiBoard {
		t.Fatal("Esc in new issue escaped overlay incorrectly")
	}
	m3 := graphModel([]tuiNode{{ID: "n"}})
	m3.key(tcell.NewEventKey(tcell.KeyRune, 'n', 0), 24)
	if m3.newIssue != nil || !strings.Contains(m3.notice, "development project") {
		t.Fatalf("research project opened new issue: %+v", m3.newIssue)
	}
	var workspace tuiModel
	workspace.key(tcell.NewEventKey(tcell.KeyRune, 'n', 0), 24)
	if workspace.newIssue != nil || !strings.Contains(workspace.notice, "development project") {
		t.Fatalf("workspace opened new issue: %q", workspace.notice)
	}
}

func TestTUICreateIssueAPI(t *testing.T) {
	mode := "valid"
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/issues" || r.Header.Get("X-Workspace-ID") != "ws" {
			t.Errorf("unexpected request %v %v", r.Method, r.URL)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body["project_id"] != "p" || body["title"] != "Title" || body["description"] != "Body" {
			t.Errorf("body = %v", body)
		}
		switch mode {
		case "bad":
			fmt.Fprint(w, `{"id":"","workspace_id":"ws","project_id":"p"}`)
		case "other-project":
			fmt.Fprint(w, `{"id":"i","workspace_id":"ws","project_id":"other"}`)
		case "other-workspace":
			fmt.Fprint(w, `{"id":"i","workspace_id":"other","project_id":"p"}`)
		case "http-error":
			http.Error(w, "denied", http.StatusForbidden)
		default:
			fmt.Fprint(w, `{"id":"i9","workspace_id":"ws","project_id":"p","identifier":"DEV-9","title":"Title"}`)
		}
	}))
	defer api.Close()
	c := cli.NewAPIClient(api.URL, "ws", "")
	got := createTUIIssue(context.Background(), c, "p", "Title", "Body")
	if got.err != nil || got.id != "i9" || got.identifier != "DEV-9" || got.title != "Title" {
		t.Fatal(got)
	}
	for _, failure := range []string{"bad", "other-project", "other-workspace", "http-error"} {
		mode = failure
		if got := createTUIIssue(context.Background(), c, "p", "Title", "Body"); got.err == nil {
			t.Fatalf("%s: missing receipt validation", failure)
		}
	}
}

func TestTUIStatusBarsAndNarrowLayout(t *testing.T) {
	m := tuiDetailModel([]tuiRow{{id: "i1", label: "LAB-7", status: "todo", summary: "Thread issue", detail: "Project Dev · todo"}}, nil)
	m.interval = 15 * time.Second
	m.updated = time.Date(2026, 12, 17, 12, 34, 56, 0, time.UTC)
	m.notice = "Comment posted to LAB-7 · Thread issue"
	got := tuiScreenText(t, &m, 96, 24)
	for _, want := range []string{"MULTICA · Issues · Dev · development · ws", "12:34:56 15s", "Comment posted to LAB-7", "Enter details", "n new issue", "Keys", "? help", "q quit"} {
		if !strings.Contains(got, want) {
			t.Fatalf("wide missing %q in\n%s", want, got)
		}
	}
	m.loading = true
	m.notice = ""
	got = tuiScreenText(t, &m, 80, 24)
	if !strings.Contains(got, "Refreshing...") || strings.Contains(got, "Comment posted") {
		t.Fatal(got)
	}
	m.loading = false
	m.page = tuiInbox
	m.workspace = "lab / selected"
	m.updated = time.Date(2026, 12, 17, 12, 34, 56, 0, time.UTC)
	got = tuiScreenText(t, &m, 40, 10)
	for _, want := range []string{"Issues", "Dev", "lab / selected", "12:34:56", "Keys", "q quit"} {
		// m.page is Inbox here; the view name updates while project scope stays.
		if want == "Issues" {
			want = "Inbox"
		}
		if !strings.Contains(got, want) {
			t.Fatalf("narrow missing %q in\n%s", want, got)
		}
	}
	if strings.ContainsRune(got, '\x1b') {
		t.Fatal("escape control character on screen")
	}
	// Narrow detail/new-issue overlays still show destination and keys.
	m.page = tuiBoard
	m.key(tcell.NewEventKey(tcell.KeyEnter, 0, 0), 24)
	m.key(tcell.NewEventKey(tcell.KeyRune, 'c', 0), 24)
	got = tuiScreenText(t, &m, 40, 10)
	if !strings.Contains(got, "Comment → LAB-7") || !strings.Contains(got, "Enter review") || !strings.Contains(got, "Esc cancel") {
		t.Fatal(got)
	}
	m.key(tcell.NewEventKey(tcell.KeyEscape, 0, 0), 24)
	m.key(tcell.NewEventKey(tcell.KeyEscape, 0, 0), 24)
	m.key(tcell.NewEventKey(tcell.KeyRune, 'n', 0), 24)
	got = tuiScreenText(t, &m, 40, 10)
	if !strings.Contains(got, "New issue → Dev") || !strings.Contains(got, "Ctrl-Y review") || !strings.Contains(got, "Esc cancel") {
		t.Fatal(got)
	}
	// A too-small window is safe and restores when resized.
	m.newIssue = nil
	got = tuiScreenText(t, &m, 30, 5)
	if !strings.Contains(got, "Resize") {
		t.Fatal(got)
	}
	got = tuiScreenText(t, &m, 40, 10)
	if !strings.Contains(got, "Issues") || !strings.Contains(got, "Keys") {
		t.Fatal(got)
	}
}

func TestTUIViewOrderAndHelpScroll(t *testing.T) {
	// Development/workspace preserves existing 1-5 and appends Inbox at 6.
	var workspace tuiModel
	workspace.key(tcell.NewEventKey(tcell.KeyRune, '6', 0), 24)
	if workspace.page != tuiInbox {
		t.Fatal("workspace slot 6 not Inbox")
	}
	m := tuiDetailModel(nil, nil)
	m.key(tcell.NewEventKey(tcell.KeyRune, '6', 0), 24)
	if m.page != tuiInbox {
		t.Fatal("development slot 6 not Inbox")
	}
	// Research keeps 6 = Tree and adds 7 = Inbox.
	r := graphModel([]tuiNode{{ID: "n"}})
	r.workspace = "ws"
	r.project = tuiProject{ID: "p", Title: "Study", Mode: "research"}
	r.key(tcell.NewEventKey(tcell.KeyRune, '6', 0), 24)
	if r.page != tuiTree {
		t.Fatal("research slot 6 not Tree")
	}
	r.key(tcell.NewEventKey(tcell.KeyRune, '7', 0), 24)
	if r.page != tuiInbox {
		t.Fatal("research slot 7 not Inbox")
	}
	if r.pageSlot(tuiTree) != 5 || r.pageSlot(tuiInbox) != 6 {
		t.Fatalf("research slots tree=%d inbox=%d", r.pageSlot(tuiTree), r.pageSlot(tuiInbox))
	}
	// Number slots outside the view set are ignored.
	r.key(tcell.NewEventKey(tcell.KeyRune, '8', 0), 24)
	if r.page != tuiInbox {
		t.Fatal("out-of-range digit changed page")
	}
	m.help = true
	top := tuiScreenText(t, &m, 80, 10)
	if !strings.Contains(top, "Keyboard help") || !strings.Contains(top, "Scope:") {
		t.Fatal(top)
	}
	for i := 0; i < 12; i++ {
		m.key(tcell.NewEventKey(tcell.KeyDown, 0, 0), 10)
	}
	scrolled := tuiScreenText(t, &m, 80, 10)
	if scrolled == top || !strings.Contains(scrolled, "Destinations are shown") {
		t.Fatal(scrolled)
	}
	m.key(tcell.NewEventKey(tcell.KeyEscape, 0, 0), 10)
	if m.help {
		t.Fatal("help did not close")
	}
}

func TestTUIJumpAndInboxNavigation(t *testing.T) {
	var m tuiModel
	m.workspace = "ws"
	m.switchProject(tuiProject{ID: "p", Title: "Dev", Mode: "development"})
	var data tuiData
	data.pages[tuiBoard].rows = []tuiRow{{id: "i1", label: "LAB-1", summary: "Issue"}, {id: "i2", label: "LAB-2", summary: "Other"}}
	data.pages[tuiAgents].rows = []tuiRow{{task: "01234567-1234-1234-1234-123456789abc", issue: "i2", label: "Agent", summary: "Running"}}
	data.inbox = []tuiInboxItem{{ID: "n1", Workspace: "ws", Type: "new_comment", Issue: "i1", Title: "Ping", Read: false}, {ID: "n2", Workspace: "ws", Type: "new_comment", Issue: "i2", Title: "Pong"}}
	data.pages[tuiInbox].rows, data.inbox = tuiInboxRows(data.inbox, "ws")
	m.update(data)
	m.key(tcell.NewEventKey(tcell.KeyRune, '6', 0), 24)
	if m.page != tuiInbox || m.selected(tuiInbox).id != "n1" {
		t.Fatal("inbox selection")
	}
	// Enter on an inbox row for an issue opens that issue's conversation.
	m.key(tcell.NewEventKey(tcell.KeyEnter, 0, 0), 24)
	if m.detail == nil || m.detail.issueID != "i1" || !m.detail.fromInbox {
		t.Fatalf("inbox open: %+v", m.detail)
	}
	m.key(tcell.NewEventKey(tcell.KeyEscape, 0, 0), 24)
	m.key(tcell.NewEventKey(tcell.KeyRune, '6', 0), 24)
	m.key(tcell.NewEventKey(tcell.KeyRune, '1', 0), 24)
	m.key(tcell.NewEventKey(tcell.KeyRune, '2', 0), 24)
	if m.page != tuiBoard || m.selected(tuiBoard).id != "i1" {
		t.Fatal("board selection")
	}
	// t without a matching active run gives feedback and stays put.
	m.key(tcell.NewEventKey(tcell.KeyRune, 't', 0), 24)
	if m.page != tuiBoard || !strings.Contains(m.notice, "No active run") {
		t.Fatalf("no-run feedback: %d %q", m.page, m.notice)
	}
	m.key(tcell.NewEventKey(tcell.KeyDown, 0, 0), 24)
	if m.selected(tuiBoard).id != "i2" {
		t.Fatal("board cursor")
	}
	m.key(tcell.NewEventKey(tcell.KeyRune, 't', 0), 24)
	if m.page != tuiAgents || m.selected(tuiAgents).issue != "i2" || m.notice != "" {
		t.Fatalf("jump failed: page=%d selected=%+v notice=%q", m.page, m.selected(tuiAgents), m.notice)
	}
	// Detail's t jumps out of the overlay to the active run, or reports why
	// it cannot without losing the open issue.
	m.key(tcell.NewEventKey(tcell.KeyRune, '2', 0), 24)
	m.key(tcell.NewEventKey(tcell.KeyHome, 0, 0), 24)
	m.key(tcell.NewEventKey(tcell.KeyEnter, 0, 0), 24)
	m.key(tcell.NewEventKey(tcell.KeyRune, 't', 0), 24)
	if m.detail == nil || !strings.Contains(m.detail.feedback, "No active run") {
		t.Fatalf("i1 detail jump should report no run: %+v", m.detail)
	}
	m.key(tcell.NewEventKey(tcell.KeyEscape, 0, 0), 24)
	m.key(tcell.NewEventKey(tcell.KeyDown, 0, 0), 24)
	m.key(tcell.NewEventKey(tcell.KeyEnter, 0, 0), 24)
	m.key(tcell.NewEventKey(tcell.KeyRune, 't', 0), 24)
	if m.detail != nil || m.page != tuiAgents || m.selected(tuiAgents).issue != "i2" {
		t.Fatalf("detail jump: page=%d detail=%+v", m.page, m.detail)
	}
}
