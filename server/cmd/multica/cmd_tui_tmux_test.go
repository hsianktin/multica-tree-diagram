//go:build linux && tmuxintegration

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Run with go test -tags tmuxintegration ./cmd/multica -run TestTUITmux.
// Both tmux servers, the profile and the HTTP API are private to this test.
func TestTUITmux(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("go", "build", "-o", filepath.Join(dir, "multica"), ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	const id = "00000000-0000-4000-8000-000000000001"
	var terminal, fail, hold atomic.Bool
	var createFail, commentFail, readFail atomic.Bool
	held := make(chan struct{})
	canceled := make(chan struct{})
	var reads, sends, readAttempts, inboxGets atomic.Int32
	posts := make(chan string, 16)
	var mu sync.Mutex
	quotaRemaining := 34.0
	issues := []map[string]any{{"id": "i", "identifier": "LAB-1", "title": "Study", "project_id": "p", "status": "todo"}}
	inbox := []map[string]any{
		{"id": "note1", "workspace_id": "selected", "type": "new_comment", "severity": "info", "issue_id": "i", "title": "Manager replied", "body": "Please review", "issue_status": "todo", "read": false, "created_at": "2026-12-17T02:00:00Z", "actor_type": "agent", "actor_id": "a", "details": map[string]any{"manager_project_id": "p", "comment_id": "c1", "message_id": "m1"}},
		{"id": "note2", "workspace_id": "selected", "type": "new_comment", "severity": "info", "issue_id": "i2", "title": "Another notice", "body": "Second message", "issue_status": "todo", "read": false, "created_at": "2026-12-17T01:00:00Z", "actor_type": "agent", "actor_id": "a", "details": map[string]any{"comment_id": "c1"}},
	}
	comments := []map[string]any{{"id": "c1", "issue_id": "i", "author_type": "agent", "author_id": "a", "content": "Notified comment body", "created_at": "2026-12-17T00:00:00Z"}}
	var created []map[string]any
	var commentAttempts []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Workspace-ID") != "selected" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("request outside fixture profile or workspace")
			http.Error(w, "wrong scope", 403)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/projects":
			fmt.Fprint(w, `{"projects":[{"id":"p","title":"Lab","mode":"research"},{"id":"d","title":"Dev","mode":"development"}]}`)
		case "GET /api/projects/p/tree":
			if hold.Swap(false) {
				close(held)
				<-r.Context().Done()
				close(canceled)
				return
			}
			fmt.Fprint(w, `{"nodes":[{"id":"root","issue_id":"i","title":"Research question A","relation_type":"ROOT"},{"id":"left","parent_node_id":"root","title":"Check lemma"},{"id":"right","parent_node_id":"root","title":"Test cases"}]}`)
		case "GET /api/issues/i":
			fmt.Fprint(w, `{"id":"i","identifier":"LAB-1","title":"Study","workspace_id":"selected","project_id":"p","status":"todo","priority":"high","description":"Linked study"}`)
		case "GET /api/issues/i/comments":
			mu.Lock()
			_ = json.NewEncoder(w).Encode(comments)
			mu.Unlock()
		case "POST /api/issues/i/comments":
			var body struct {
				Content string `json:"content"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			mu.Lock()
			commentAttempts = append(commentAttempts, body.Content)
			failed := commentFail.Load()
			if !failed && body.Content != "" {
				comments = append(comments, map[string]any{"id": "c-new", "issue_id": "i", "author_type": "member", "author_id": "u", "content": body.Content, "created_at": "2026-12-17T02:00:00Z"})
			}
			mu.Unlock()
			if failed {
				http.Error(w, "fixture comment failure", http.StatusServiceUnavailable)
				return
			}
			if body.Content == "" {
				t.Error("empty comment posted")
			}
			fmt.Fprintf(w, `{"id":"c-new","issue_id":"i","content":%q,"type":"comment"}`, body.Content)
		case "POST /api/issues":
			var body struct {
				Title       string `json:"title"`
				Description string `json:"description"`
				Project     string `json:"project_id"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if createFail.Load() {
				http.Error(w, "fixture create failure", http.StatusServiceUnavailable)
				return
			}
			if body.Project != "d" || body.Title == "" {
				t.Errorf("unexpected create request %+v", body)
				http.Error(w, "bad fixture create", http.StatusBadRequest)
				return
			}
			issue := map[string]any{"id": "new-issue", "workspace_id": "selected", "project_id": body.Project, "identifier": "DEV-9", "title": body.Title, "description": body.Description, "status": "todo"}
			mu.Lock()
			created = append(created, issue)
			issues = append(issues, issue)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(issue)
		case "GET /api/inbox":
			inboxGets.Add(1)
			mu.Lock()
			_ = json.NewEncoder(w).Encode(inbox)
			mu.Unlock()
		case "POST /api/inbox/note1/read", "POST /api/inbox/note2/read":
			id := strings.Split(r.URL.Path, "/")[3]
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body) != 0 {
				t.Errorf("unexpected mark-read body %v err=%v", body, err)
			}
			readAttempts.Add(1)
			mu.Lock()
			failed := readFail.Load()
			found := false
			read := false
			for _, item := range inbox {
				if item["id"] == id {
					found = true
					if !failed {
						item["read"] = true
					}
					read, _ = item["read"].(bool)
				}
			}
			mu.Unlock()
			if failed {
				http.Error(w, "fixture mark failure", http.StatusServiceUnavailable)
				return
			}
			if !found {
				http.NotFound(w, r)
				return
			}
			fmt.Fprintf(w, `{"id":%q,"workspace_id":"selected","read":%v}`, id, read)
		case "GET /api/projects/p/messages":
			if r.URL.RawQuery == "" {
				fmt.Fprint(w, `[{"id":"m1","workspace_id":"selected","project_id":"p","node_id":null,"role":"agent","content":"Shared history"}]`)
				return
			}
			if r.URL.Query().Get("node_id") != "root" {
				t.Error("wrong thread")
			}
			fmt.Fprintf(w, `[{"id":"reply","workspace_id":"selected","project_id":"p","node_id":"root","role":"agent","content":"%sNode reply $x^2$"}]`, strings.Repeat(`older line\n`, 22))
		case "POST /api/projects/p/steer":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if len(body) != 2 || !uuidRegexp.MatchString(body["message_id"]) || body["content"] != "[Node right] Test cases\nWhat next?" {
				t.Errorf("unexpected send %v", body)
			}
			sends.Add(1)
			fmt.Fprintf(w, `{"id":%q,"workspace_id":"selected","project_id":"p","node_id":null,"manager_delivery":"queued"}`, body["message_id"])
		case "GET /api/agents":
			fmt.Fprintf(w, `[{"id":"a","name":"Fixture-%d","status":"online","runtime_id":"r1"}]`, reads.Add(1))
		case "GET /api/runtimes":
			fmt.Fprint(w, `[{"id":"r1","provider":"codex"}]`)
		case "GET /api/agent-quota":
			mu.Lock()
			remaining := quotaRemaining
			mu.Unlock()
			fmt.Fprintf(w, `{"configured":true,"providers":{"magpie":{"configured":true}},"accounts":[{"provider":"codex","name":"Codex","kind":"subscription","windows":[{"name":"5 hours","used":%.0f,"remaining":%.0f,"resets_at":"2026-12-17T23:00:00Z"}]}]}`, 100-remaining, remaining)
		case "GET /api/agent-task-snapshot":
			fmt.Fprintf(w, `[{"id":"%s","agent_id":"a","issue_id":"i","status":"running"}]`, id)
		case "GET /api/issues":
			mu.Lock()
			_ = json.NewEncoder(w).Encode(map[string]any{"issues": issues})
			mu.Unlock()
		case "GET /api/autopilots":
			fmt.Fprint(w, `{"autopilots":[]}`)
		case "GET /api/compute":
			fmt.Fprint(w, `{"jobs":[]}`)
		case "GET /api/tasks/" + id + "/interventions":
			if fail.Load() {
				http.Error(w, "fixture task gone", 404)
				return
			}
			task := map[string]any{"id": id, "status": "running"}
			if terminal.Load() {
				task["terminal"] = taskTerminal{Host: host, Socket: "inner", Session: "fixture"}
			}
			if err := json.NewEncoder(w).Encode(map[string]any{"task_status": "running", "task": task}); err != nil {
				t.Error(err)
			}
		case "GET /api/tasks/" + id + "/messages":
			fmt.Fprint(w, `[]`)
		case "POST /api/tasks/" + id + "/interventions":
			var iv struct{ Kind, Content string }
			if err := json.NewDecoder(r.Body).Decode(&iv); err != nil {
				t.Error(err)
			}
			posts <- iv.Kind + "/" + iv.Content
			fmt.Fprint(w, `{"id":"event"}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	profile := filepath.Join(dir, ".multica", "profiles", "lab")
	if err := os.MkdirAll(profile, 0700); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`{"server_url":%q,"token":"fixture","workspace_id":"overridden"}`, api.URL)
	if err := os.WriteFile(filepath.Join(profile, "config.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}

	tmux := func(socket string, args ...string) string {
		t.Helper()
		cmd := exec.Command("tmux", append([]string{"-L", socket, "-f", "/dev/null"}, args...)...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "TMUX_TMPDIR=" + dir, "LANG=C.UTF-8", "SHELL=/bin/sh", "TERM=xterm-256color"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %s %v: %v %s", socket, args, err, out)
		}
		return string(out)
	}
	outer := func(args ...string) string { t.Helper(); return tmux("outer", args...) }
	send := func(keys ...string) { outer(append([]string{"send-keys"}, keys...)...) }
	expect := func(text string) {
		t.Helper()
		t.Log("checking", text)
		deadline := time.Now().Add(5 * time.Second)
		for {
			screen := outer("capture-pane", "-p")
			if strings.Contains(screen, text) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("waiting for %q, screen:\n%s", text, screen)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !ok() {
			if time.Now().After(deadline) {
				t.Fatalf("waiting for %s", what)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	inboxRead := func(id string) bool {
		mu.Lock()
		defer mu.Unlock()
		for _, item := range inbox {
			if item["id"] == id {
				read, _ := item["read"].(bool)
				return read
			}
		}
		return false
	}
	tmux("inner", "new-session", "-d", "-s", "fixture", "echo INNER-TASK; exec cat")
	defer tmux("inner", "kill-server")
	outer("new-session", "-d", "-s", "dashboard", "-x", "96", "-y", "24",
		`set -m; before=$(stty -g); ./multica tui --profile lab --workspace-id selected --refresh 1s && test "$before" = "$(stty -g)" && echo TERMINAL-RESTORED; exec cat`)
	defer outer("kill-server")
	expect("MULTICA · Projects · lab / selected")
	expect("1/2  research")
	expect("Keys")
	send("1")
	expect("Fixture-1")
	expect("Fixture-2")
	expect("Quota · Fixture-")
	expect("codex 5h 34%")
	mu.Lock()
	quotaRemaining = 21
	mu.Unlock()
	send("r")
	expect("Fixture-3")
	expect("codex 5h 21%")
	// The compact quota line stays legible and intact after narrow resizes.
	outer("resize-window", "-x", "40", "-y", "12")
	expect("Q·Fixture-")
	expect("codex 5h 21%")
	expect("@12-17")
	outer("resize-window", "-x", "96", "-y", "24")
	expect("Quota · Fixture-")
	for _, view := range []struct{ key, marker string }{{"Right", "Enter open"}, {"3", "No autopilots"}, {"4", "Workspace statistics"}, {"5", "No compute jobs"}, {"?", "Keyboard help"}, {"?", "No compute jobs"}} {
		send(view.key)
		expect(view.marker)
		if view.key == "?" && view.marker == "Keyboard help" {
			expect("m marks selected read")
			expect("Quota line: selected agent allowance")
		}
	}
	// Inbox navigation, conversation context and explicit single-item mark-read.
	send("6")
	expect("Inbox · lab / selected")
	expect("Manager replied")
	expect("Another notice")
	expect("unread")
	if readAttempts.Load() != 0 {
		t.Fatal("browsing inbox wrote read state")
	}
	send("Enter")
	expect("Inbox message")
	expect("Destination: LAB-1 · Study")
	expect("Notified comment body")
	expect("Main Agent conversation")
	expect("Shared history")
	if readAttempts.Load() != 0 || inboxRead("note1") || inboxRead("note2") {
		t.Fatal("opening a notification marked it read")
	}
	send("m")
	expect("Marked read")
	if readAttempts.Load() != 1 || !inboxRead("note1") || inboxRead("note2") {
		t.Fatalf("detail mark read: attempts=%d note1=%v note2=%v", readAttempts.Load(), inboxRead("note1"), inboxRead("note2"))
	}
	send("Escape")
	expect("Enter opens conversation")
	// A manual refresh keeps the other notification unread and does not post.
	gets := inboxGets.Load()
	send("r")
	waitFor("inbox refresh", func() bool { return inboxGets.Load() > gets })
	if readAttempts.Load() != 1 || inboxRead("note2") {
		t.Fatal("refresh changed unread notifications")
	}
	// Failure keeps the selected notification unread and surfaces the error;
	// retrying the explicit key succeeds without touching its sibling.
	send("Down")
	readFail.Store(true)
	send("m")
	expect("Mark read failed")
	if readAttempts.Load() != 2 || inboxRead("note2") {
		t.Fatalf("failed mark read changed state: attempts=%d note2=%v", readAttempts.Load(), inboxRead("note2"))
	}
	readFail.Store(false)
	send("m")
	expect("Marked read")
	if readAttempts.Load() != 3 || !inboxRead("note2") || !inboxRead("note1") {
		t.Fatalf("retry mark read: attempts=%d note1=%v note2=%v", readAttempts.Load(), inboxRead("note1"), inboxRead("note2"))
	}
	// Already-read items do not issue another write.
	send("m")
	expect("Already read")
	if readAttempts.Load() != 3 {
		t.Fatalf("already-read notification posted: %d", readAttempts.Load())
	}
	send("2")
	expect("1/2  research")
	outer("resize-window", "-x", "35", "-y", "8")
	expect("Resize")
	outer("resize-window", "-x", "96", "-y", "24")
	send("/", "lab", "Enter")
	expect("Research question A")
	hold.Store(true)
	send("r")
	select {
	case <-held:
	case <-time.After(5 * time.Second):
		t.Fatal("missing in-flight refresh")
	}
	send("Escape")
	expect("1/2  research")
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("project request not canceled")
	}
	send("Down", "Enter")
	expect("No open issues")
	// New issue: cancel, review, narrow-window guard, failure retains draft,
	// retry succeeds and refreshes the development project.
	send("n")
	expect("New issue → Dev")
	expect("Esc cancel")
	send("discarded title")
	send("Escape")
	expect("No open issues")
	mu.Lock()
	if len(created) != 0 {
		t.Fatal("cancel created an issue")
	}
	mu.Unlock()
	send("n")
	send("Fixture", "Space", "title")
	send("Enter")
	send("Fixture", "Space", "body")
	send("C-y")
	expect("Create issue → Dev")
	expect("Fixture title")
	expect("Fixture body")
	expect("Ctrl-Y create")
	outer("resize-window", "-x", "35", "-y", "8")
	expect("Resize")
	send("C-y")
	outer("resize-window", "-x", "96", "-y", "24")
	expect("Ctrl-Y create")
	mu.Lock()
	if len(created) != 0 {
		t.Fatal("narrow create submitted while review hidden")
	}
	mu.Unlock()
	createFail.Store(true)
	send("C-y")
	expect("Create failed")
	expect("Fixture title")
	expect("Ctrl-Y create")
	createFail.Store(false)
	send("C-y")
	expect("Created DEV-9")
	expect("DEV-9")
	expect("Fixture title")
	mu.Lock()
	if len(created) != 1 || created[0]["title"] != "Fixture title" || created[0]["description"] != "Fixture body" || created[0]["project_id"] != "d" {
		t.Fatalf("created = %+v", created)
	}
	mu.Unlock()
	send("1")
	expect("No active runs")
	send("Escape")
	expect("2/2  development")
	send("Up", "Enter")
	expect("Research question A")
	expect("┌─[Check lemma")
	send("Right", "Down", "M")
	expect("Shared history")
	expect("Node right")
	send("draft", "Enter")
	expect("Ctrl-Y send")
	send("Escape")
	expect("Enter review")
	send("Escape")
	expect("Enter inspect")
	send("M", "What next?", "Enter")
	expect("[Node right] Test cases")
	if sends.Load() != 0 {
		t.Fatal("browsing or review sent a message")
	}
	outer("resize-window", "-x", "35", "-y", "8")
	expect("Resize")
	send("C-y")
	outer("resize-window", "-x", "80", "-y", "24")
	expect("Ctrl-Y send")
	if sends.Load() != 0 {
		t.Fatal("sent while review was hidden")
	}
	send("C-y")
	expect("Manager queued")
	if sends.Load() != 1 {
		t.Fatal("expected exactly one manager send")
	}
	send("Escape")
	expect("Enter inspect")
	send("Left", "Enter")
	expect("Node reply x²")
	send("N")
	expect("Linked study")
	send("n")
	expect("Node reply x²")
	send("Home")
	expect("Linked study")
	send("Escape")
	expect("Enter inspect")
	send("i")
	expect("Enter details & discussion")
	// Issue details and discussion: cancel keeps server clean, review hides at
	// narrow width, failure keeps draft, retry posts and refreshes comments.
	send("Enter")
	expect("Issue details")
	expect("Destination: LAB-1 · Study")
	expect("Linked study")
	expect("Notified comment body")
	send("c")
	expect("Comment → LAB-1 · Study")
	send("discarded comment")
	send("Escape")
	expect("Issue details")
	mu.Lock()
	if len(commentAttempts) != 0 {
		t.Fatal("cancel posted a comment")
	}
	mu.Unlock()
	send("c")
	expect("Comment → LAB-1 · Study")
	send("Please", "Space", "check")
	send("Enter")
	expect("Post comment → LAB-1 · Study")
	expect("Please check")
	expect("Ctrl-Y post")
	outer("resize-window", "-x", "35", "-y", "8")
	expect("Resize")
	send("C-y")
	outer("resize-window", "-x", "80", "-y", "24")
	expect("Ctrl-Y post")
	mu.Lock()
	if len(commentAttempts) != 0 {
		t.Fatal("narrow comment submitted while review hidden")
	}
	mu.Unlock()
	commentFail.Store(true)
	send("C-y")
	expect("Post failed")
	expect("Please check")
	expect("Ctrl-Y post")
	mu.Lock()
	if len(commentAttempts) != 1 {
		t.Fatalf("failed comment attempts = %d", len(commentAttempts))
	}
	mu.Unlock()
	commentFail.Store(false)
	send("C-y")
	expect("Comment posted to LAB-1 · Study")
	expect("Please check")
	mu.Lock()
	if len(commentAttempts) != 2 || len(comments) != 2 || comments[1]["content"] != "Please check" {
		t.Fatalf("comments after retry: attempts=%v comments=%+v", commentAttempts, comments)
	}
	mu.Unlock()
	send("Escape")
	expect("Enter details & discussion")
	send("t")
	expect("Enter attach")
	expect("Enter")
	send("Enter")
	expect("Type a line")
	send("/quit", "Enter")
	expect("Returned from task attach")
	send("w")
	expect("attached read-only")
	send("C-c")
	expect("Returned from task attach")

	terminal.Store(true)
	for _, mode := range []string{"", "read-only"} {
		if mode == "" {
			send("Enter")
		} else {
			send("w")
		}
		expect("INNER-TASK")
		flags := tmux("inner", "list-clients", "-F", "#{client_flags}")
		if strings.Contains(flags, "read-only") != (mode != "") {
			t.Fatalf("mode %q flags %q", mode, flags)
		}
		send("C-b", "d")
		expect("Returned from task attach")
		tmux("inner", "has-session", "-t", "fixture")
		for _, kind := range []string{"attach", "detach"} {
			select {
			case got := <-posts:
				if got != kind+"/"+mode {
					t.Fatalf("unexpected intervention %q", got)
				}
			default:
				t.Fatalf("missing %s", kind)
			}
		}
	}
	if len(posts) != 0 {
		t.Fatal("unexpected task intervention")
	}
	fail.Store(true)
	send("Enter")
	expect("Attach failed")
	send("q")
	expect("TERMINAL-RESTORED")
}
