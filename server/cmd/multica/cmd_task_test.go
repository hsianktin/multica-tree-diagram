package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/cli"
)

func TestParseAttachLine(t *testing.T) {
	cases := []struct {
		line    string
		want    attachAction
		ok      bool
		wantErr bool
	}{
		{line: "   ", ok: false},
		{line: "check the logs", want: attachAction{kind: "input", content: "check the logs"}, ok: true},
		{line: "/stop", want: attachAction{kind: "interrupt"}, ok: true},
		{line: "/redirect  write tests first ", want: attachAction{kind: "interrupt", content: "write tests first"}, ok: true},
		{line: "/redirect", wantErr: true},
		{line: "/log", want: attachAction{log: true}, ok: true},
		{line: "/quit", want: attachAction{quit: true}, ok: true},
		{line: "/frobnicate", wantErr: true},
	}
	for _, tc := range cases {
		got, ok, err := parseAttachLine(tc.line)
		if (err != nil) != tc.wantErr || ok != tc.ok || got != tc.want {
			t.Fatalf("parseAttachLine(%q) = %+v, %v, %v; want %+v, %v, err=%v", tc.line, got, ok, err, tc.want, tc.ok, tc.wantErr)
		}
	}
}

func TestInterventionFromFlags(t *testing.T) {
	cases := []struct {
		message  string
		stop     bool
		redirect string
		kind     string
		content  string
		wantErr  bool
	}{
		{message: "hi", kind: "input", content: "hi"},
		{stop: true, kind: "interrupt", content: ""},
		{redirect: "do Y", kind: "interrupt", content: "do Y"},
		{wantErr: true},
		{message: "hi", stop: true, wantErr: true},
		{stop: true, redirect: "do Y", wantErr: true},
	}
	for _, tc := range cases {
		kind, content, err := interventionFromFlags(tc.message, tc.stop, tc.redirect)
		if (err != nil) != tc.wantErr || kind != tc.kind || content != tc.content {
			t.Fatalf("interventionFromFlags(%q, %v, %q) = %q, %q, %v", tc.message, tc.stop, tc.redirect, kind, content, err)
		}
	}
}

func TestRenderTaskMessage(t *testing.T) {
	cases := []struct {
		msg  map[string]any
		want string
	}{
		{map[string]any{"type": "text", "content": "Looking at it.\n"}, "Looking at it."},
		{map[string]any{"type": "thinking", "content": "hmm"}, ""},
		{map[string]any{"type": "tool_use", "tool": "Bash", "input": map[string]any{"command": "go test ./...\necho done", "timeout": 5.0}}, "▶ Bash(go test ./...)"},
		{map[string]any{"type": "tool_use", "tool": "Custom", "input": map[string]any{"b": 1.0, "a": "x"}}, `▶ Custom({"a":"x","b":1})`},
		{map[string]any{"type": "tool_result", "tool": "Bash", "output": "\nok  pkg 0.1s\nPASS"}, "  ↳ ok  pkg 0.1s"},
		{map[string]any{"type": "error", "content": "boom"}, "✖ boom"},
	}
	for _, tc := range cases {
		if got := renderTaskMessage(tc.msg); got != tc.want {
			t.Fatalf("renderTaskMessage(%v) = %q, want %q", tc.msg, got, tc.want)
		}
	}
}

// fakeAttachServer serves one running task: its messages, its intervention
// log, and intervention creation. finish() ends the run.
type fakeAttachServer struct {
	t      *testing.T
	mu     sync.Mutex
	gone   bool // the task was deleted: every request 404s
	status string
	msgs   []map[string]any
	posted []map[string]any
}

func (s *fakeAttachServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gone {
		http.Error(w, `{"error":"task not found"}`, http.StatusNotFound)
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/tasks/task-1/messages":
		since := r.URL.Query().Get("since")
		var out []map[string]any
		for _, m := range s.msgs {
			if since == "" || m["seq"].(int) > mustAtoi(s.t, since) {
				out = append(out, m)
			}
		}
		json.NewEncoder(w).Encode(out)
	case r.Method == http.MethodGet && r.URL.Path == "/api/tasks/task-1/interventions":
		ivs := []map[string]any{}
		// By the next poll the daemon has delivered everything posted.
		for _, p := range s.posted {
			ivs = append(ivs, map[string]any{"id": p["id"], "kind": p["kind"], "content": p["content"], "status": "delivered"})
		}
		json.NewEncoder(w).Encode(map[string]any{
			"task_status":   s.status,
			"task":          map[string]any{"id": "task-1", "status": s.status, "issue_identifier": "DEMO1-383", "agent_name": "claude", "session_id": "sess-1"},
			"interventions": ivs,
		})
	case r.Method == http.MethodPost && r.URL.Path == "/api/tasks/task-1/interventions":
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		body["id"] = "iv-" + string(rune('a'+len(s.posted)))
		s.posted = append(s.posted, body)
		json.NewEncoder(w).Encode(map[string]any{"id": body["id"], "kind": body["kind"], "content": body["content"], "status": "pending"})
	default:
		s.t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
		http.NotFound(w, r)
	}
}

func mustAtoi(t *testing.T, s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Errorf("since = %q: %v", s, err)
	}
	return n
}

func (s *fakeAttachServer) postedBodies() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.posted...)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// syncBuffer is an io.Writer safe to read while attachTask writes.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestAttachTaskSendsInterventionsAndExitsWhenRunEnds(t *testing.T) {
	fake := &fakeAttachServer{t: t, status: "running", msgs: []map[string]any{
		{"seq": 1, "type": "text", "content": "Starting."},
		{"seq": 2, "type": "tool_use", "tool": "Bash", "input": map[string]any{"command": "make test"}},
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")

	stdinR, stdinW := io.Pipe()
	defer stdinW.Close()
	sigCh := make(chan os.Signal, 2)
	out := &syncBuffer{}
	done := make(chan error, 1)
	go func() {
		done <- attachTask(context.Background(), client, "task-1", stdinR, out, sigCh, 10*time.Millisecond)
	}()

	waitFor(t, "header and backlog", func() bool { return strings.Contains(out.String(), "▶ Bash(make test)") })
	io.WriteString(stdinW, "also run lint\n/redirect write tests first\n")
	waitFor(t, "two interventions", func() bool { return len(fake.postedBodies()) == 2 })

	// Ctrl-C twice: the first only asks for confirmation.
	sigCh <- os.Interrupt
	waitFor(t, "confirmation prompt", func() bool { return strings.Contains(out.String(), "press Ctrl-C again within 3s") })
	if len(fake.postedBodies()) != 2 {
		t.Fatal("first Ctrl-C must not interrupt")
	}
	sigCh <- os.Interrupt
	waitFor(t, "stop interrupt", func() bool { return len(fake.postedBodies()) == 3 })

	fake.mu.Lock()
	fake.msgs = append(fake.msgs, map[string]any{"seq": 3, "type": "text", "content": "Stopped."})
	fake.status = "completed"
	fake.mu.Unlock()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("attachTask: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("attach did not exit when the run ended")
	}

	posted := fake.postedBodies()
	want := [][2]string{{"input", "also run lint"}, {"interrupt", "write tests first"}, {"interrupt", ""}}
	for i, w := range want {
		if posted[i]["kind"] != w[0] || posted[i]["content"] != w[1] {
			t.Fatalf("intervention %d = %v, want %v", i, posted[i], w)
		}
	}
	got := out.String()
	for _, wantLine := range []string{
		"── task task-1 · issue DEMO1-383 · agent claude · session sess-1 · running ──",
		"Starting.",
		"· intervention iv-a (input): pending",
		"· intervention iv-b (redirect): pending",
		"· intervention iv-c (stop): pending",
		"· intervention iv-a (input): delivered",
		"Stopped.",
		"── task completed ──",
	} {
		if !strings.Contains(got, wantLine) {
			t.Fatalf("output missing %q:\n%s", wantLine, got)
		}
	}
	if strings.Count(got, "Starting.") != 1 {
		t.Fatalf("backlog printed more than once:\n%s", got)
	}
}

func TestAttachTaskDetachLeavesRunAlone(t *testing.T) {
	fake := &fakeAttachServer{t: t, status: "running"}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
	out := &syncBuffer{}
	err := attachTask(context.Background(), client, "task-1", strings.NewReader("/quit\n"), out, make(chan os.Signal), time.Hour)
	if err != nil {
		t.Fatalf("attachTask: %v", err)
	}
	if len(fake.postedBodies()) != 0 || !strings.Contains(out.String(), "detached; the run keeps going") {
		t.Fatalf("detach sent %v; output:\n%s", fake.postedBodies(), out.String())
	}
}

func TestAttachTaskExitsWhenTaskIsGone(t *testing.T) {
	fake := &fakeAttachServer{t: t, status: "running"}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
	stdinR, stdinW := io.Pipe()
	defer stdinW.Close()
	out := &syncBuffer{}
	done := make(chan error, 1)
	go func() {
		done <- attachTask(context.Background(), client, "task-1", stdinR, out, make(chan os.Signal), 10*time.Millisecond)
	}()
	waitFor(t, "attached", func() bool { return strings.Contains(out.String(), "attached.") })
	fake.mu.Lock()
	fake.gone = true
	fake.mu.Unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("attachTask: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("attach kept polling a task that is gone")
	}
	if !strings.Contains(out.String(), "task is no longer available") {
		t.Fatalf("output:\n%s", out.String())
	}
}

func TestTaskGone(t *testing.T) {
	if !taskGone(&cli.HTTPError{StatusCode: http.StatusNotFound}) || !taskGone(&cli.HTTPError{StatusCode: http.StatusForbidden}) {
		t.Fatal("404 and 403 end the attach")
	}
	if taskGone(&cli.HTTPError{StatusCode: http.StatusBadGateway}) || taskGone(context.DeadlineExceeded) {
		t.Fatal("transient errors are retried")
	}
}

func TestRunningTerminal(t *testing.T) {
	term := map[string]any{"socket": "multica", "session": "multica-task-1", "host": "demo1"}
	got, ok := runningTerminal(taskInterventionLog{TaskStatus: "running", Task: map[string]any{"terminal": term}})
	if !ok || got != (taskTerminal{Socket: "multica", Session: "multica-task-1", Host: "demo1"}) {
		t.Fatalf("running terminal task: %+v %v", got, ok)
	}
	for name, log := range map[string]taskInterventionLog{
		"headless":   {TaskStatus: "running", Task: map[string]any{"terminal": nil}},
		"ended":      {TaskStatus: "completed", Task: map[string]any{"terminal": term}},
		"shell-ish":  {TaskStatus: "running", Task: map[string]any{"terminal": map[string]any{"socket": "multica", "session": "a;b", "host": "h"}}},
		"flag-host":  {TaskStatus: "running", Task: map[string]any{"terminal": map[string]any{"socket": "multica", "session": "s", "host": "-oProxyCommand=x"}}},
		"no summary": {TaskStatus: "running"},
	} {
		if _, ok := runningTerminal(log); ok {
			t.Errorf("%s: must fall back to the message view", name)
		}
	}
}

func TestTerminalAttachArgv(t *testing.T) {
	term := taskTerminal{Socket: "multica", Session: "multica-task-1", Host: "demo1"}
	cases := []struct {
		local    string
		readOnly bool
		want     string
	}{
		{"demo1", false, "tmux -L multica attach-session -t =multica-task-1"},
		{"DEMO1.lan", true, "tmux -L multica attach-session -t =multica-task-1 -r"},
		{"lab-b", false, "ssh -t -- demo1 tmux -L multica attach-session -t =multica-task-1"},
		{"lab-b", true, "ssh -t -- demo1 tmux -L multica attach-session -t =multica-task-1 -r"},
	}
	for _, c := range cases {
		if got := strings.Join(terminalAttachArgv(term, c.readOnly, c.local), " "); got != c.want {
			t.Errorf("local=%s readOnly=%v:\n got %s\nwant %s", c.local, c.readOnly, got, c.want)
		}
	}
}

func TestAttachTerminalRecordsAttachAndDetach(t *testing.T) {
	fake := &fakeAttachServer{t: t, status: "running"}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
	term := taskTerminal{Socket: "multica", Session: "multica-task-1", Host: "demo1"}

	var ran []string
	var postedDuringRun int
	out := &syncBuffer{}
	err := attachTerminal(context.Background(), client, "task-1", term, true, "lab-b", out, func(argv []string) error {
		ran = argv
		postedDuringRun = len(fake.postedBodies())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(ran, " ") != "ssh -t -- demo1 tmux -L multica attach-session -t =multica-task-1 -r" {
		t.Fatalf("ran %q", ran)
	}
	posted := fake.postedBodies()
	if postedDuringRun != 1 || len(posted) != 2 ||
		posted[0]["kind"] != "attach" || posted[0]["content"] != "read-only" ||
		posted[1]["kind"] != "detach" {
		t.Fatalf("audit rows = %+v (during run: %d)", posted, postedDuringRun)
	}
	if !strings.Contains(out.String(), "detached; the run keeps going") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestAttachTaskReadOnlyViewSendsNothing(t *testing.T) {
	fake := &fakeAttachServer{t: t, status: "running", msgs: []map[string]any{{"seq": 1, "type": "text", "content": "Working."}}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
	out := &syncBuffer{}
	done := make(chan error, 1)
	go func() { done <- attachTask(context.Background(), client, "task-1", nil, out, nil, 10*time.Millisecond) }()
	waitFor(t, "read-only banner", func() bool { return strings.Contains(out.String(), "attached read-only") })
	fake.mu.Lock()
	fake.status = "completed"
	fake.mu.Unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("read-only view did not exit when the run ended")
	}
	if n := len(fake.postedBodies()); n != 0 {
		t.Fatalf("read-only view posted %d interventions", n)
	}
}
