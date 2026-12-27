package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Which consensus a node receives is decided by the server
// (internal/contextpack, internal/handler/context_pack_test.go). These tests
// cover the daemon half: when it asks, what it puts in the prompt, and the
// audit entry that opens the run's transcript.

func testContextPack() protocol.ContextPack {
	return protocol.ContextPack{
		ProjectID: "project-1", NodeID: "node-a", NodeTitle: "Bound the error term\nfor small n", TaskID: "task-node-a",
		DeadEnds: []protocol.ContextPackEntry{{
			ID: "dead-1", Type: "DEAD_END", Title: "Induction on n", Summary: "Fails at n=3:\nthe base case does not close.",
			Status: "dead_end", Relation: "self",
		}},
		Lemmas: []protocol.ContextPackEntry{{
			ID: "lemma-1", Type: "LEMMA", Title: "Monotonicity", Summary: "f is increasing on [0, 1].",
			Status: "valid", Relation: "ancestor",
		}},
		EntityIDs: []string{"dead-1", "lemma-1"},
	}
}

type fakeContextPackSource struct {
	pack  protocol.ContextPack
	err   error
	calls int
}

func (f *fakeContextPackSource) GetTaskContextPack(context.Context, string) (protocol.ContextPack, error) {
	f.calls++
	return f.pack, f.err
}

func nodeRunTask() Task {
	return Task{ID: "task-node-a", IssueID: "issue-1", ProjectID: "project-1", WorkspaceID: "ws-1", NodeID: "node-a"}
}

func TestLoadContextPackOnlyAsksForNodeRuns(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for name, task := range map[string]Task{
		"no project":             {ID: "t", IssueID: "i"},
		"chat":                   {ID: "t", IssueID: "i", ProjectID: "p", ChatSessionID: "c"},
		"no issue":               {ID: "t", ProjectID: "p"},
		"ordinary project issue": {ID: "t", IssueID: "i", ProjectID: "p"},
	} {
		src := &fakeContextPackSource{pack: testContextPack()}
		if got := loadContextPack(context.Background(), src, task, logger); got != nil || src.calls != 0 {
			t.Errorf("%s: pack=%v calls=%d, want no request", name, got, src.calls)
		}
	}
	src := &fakeContextPackSource{pack: testContextPack()}
	if got := loadContextPack(context.Background(), src, nodeRunTask(), logger); got == nil || got.NodeID != "node-a" || src.calls != 1 {
		t.Fatalf("node run: pack=%v calls=%d", got, src.calls)
	}
}

func TestLoadContextPackFailsOpen(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for name, src := range map[string]*fakeContextPackSource{
		"old server":   {err: &requestError{StatusCode: http.StatusNotFound}},
		"server error": {err: errors.New("boom")},
		"not a node":   {pack: protocol.ContextPack{TaskID: "task-node-a"}},
	} {
		if got := loadContextPack(context.Background(), src, nodeRunTask(), logger); got != nil {
			t.Errorf("%s: pack=%v, want nil", name, got)
		}
	}
}

func TestBuildPromptCarriesContextPack(t *testing.T) {
	pack := testContextPack()
	task := nodeRunTask()
	if strings.Contains(BuildPrompt(task, "claude"), "Project consensus for this node") {
		t.Fatal("prompt without a pack carries the consensus block")
	}
	task.ContextPack = &pack
	prompt := BuildPrompt(task, "claude")
	for _, want := range []string{
		"## Project consensus for this node",
		"proposition node `node-a` — Bound the error term for small n",
		"### Dead ends — do not retry",
		"- `DEAD_END dead-1` **Induction on n** _(self)_\n  Fails at n=3:\n  the base case does not close.",
		"### Established lemmas — reuse instead of re-deriving",
		"- `LEMMA lemma-1` **Monotonicity** _(ancestor)_",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q\n%s", want, prompt)
		}
	}
	if strings.Index(prompt, "DEAD_END dead-1") > strings.Index(prompt, "LEMMA lemma-1") {
		t.Error("dead ends should precede lemmas")
	}
}

func TestContextPackBlockForNodeWithoutConsensus(t *testing.T) {
	block := buildContextPackBlock(&protocol.ContextPack{NodeID: "node-a"})
	if !strings.Contains(block, "No LEMMA or DEAD_END entries apply to this node yet.") || strings.Contains(block, "### Dead ends") {
		t.Fatalf("empty pack block = %q", block)
	}
}

func TestContextPackBlockClipsLongText(t *testing.T) {
	pack := testContextPack()
	pack.DeadEnds[0].Summary = strings.Repeat("é", contextPackMaxSummaryBytes)
	block := buildContextPackBlock(&pack)
	if !strings.Contains(block, "…") || len(block) > 4*contextPackMaxSummaryBytes {
		t.Fatalf("summary not clipped: %d bytes", len(block))
	}
	if !strings.Contains(block, strings.Repeat("é", 10)) {
		t.Fatal("clipping split a rune")
	}
}

func TestContextPackAuditMessagesTakeTheFirstSequenceNumbers(t *testing.T) {
	pack := testContextPack()
	var seq atomic.Int32
	msgs := contextPackAuditMessages(&pack, &seq)
	if len(msgs) != 2 || msgs[0].Seq != 1 || msgs[1].Seq != 2 || seq.Load() != 2 {
		t.Fatalf("audit messages = %+v (seq %d)", msgs, seq.Load())
	}
	if msgs[0].Type != "tool_use" || msgs[0].Tool != contextPackAuditTool || msgs[0].Input["node_id"] != "node-a" {
		t.Fatalf("tool_use = %+v", msgs[0])
	}
	if got := msgs[1].Output; got != "Selected consensus for node node-a: LEMMA [lemma-1]; DEAD_END [dead-1]" {
		t.Fatalf("tool_result output = %q", got)
	}
	if contextPackAuditMessages(nil, &seq) != nil {
		t.Fatal("nil pack produced audit messages")
	}
}

// TestRunTaskInjectsContextPackAndRecordsItFirst drives a real runTask with a
// fake agent CLI: the daemon fetches the pack, the agent's first prompt holds
// the entries, and the run's transcript opens with their IDs.
func TestRunTaskInjectsContextPackAndRecordsItFirst(t *testing.T) {
	testDir := t.TempDir()
	fakeBin := filepath.Join(testDir, "claude")
	promptFile := filepath.Join(testDir, "prompt.jsonl")
	script := `#!/bin/sh
IFS= read -r line
printf '%s\n' "$line" > "` + promptFile + `"
printf '%s\n' '{"type":"system","session_id":"session-context-pack"}'
printf '%s\n' '{"type":"assistant","message":{"content":[{"type":"text","text":"working"}]}}'
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"session_id":"session-context-pack","result":"done"}'
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake agent: %v", err)
	}

	var mu sync.Mutex
	var packRequests int
	var reported []TaskMessageData
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/daemon/tasks/task-node-a/context-pack":
			mu.Lock()
			packRequests++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(testContextPack())
		case r.Method == http.MethodPost && r.URL.Path == "/api/daemon/tasks/task-node-a/start":
			_, _ = io.WriteString(w, `{"proposition_opening_inputs":[]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/daemon/tasks/task-node-a/messages":
			var body struct {
				Messages []TaskMessageData `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			reported = append(reported, body.Messages...)
			mu.Unlock()
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	d := &Daemon{
		client:         NewClient(srv.URL),
		logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		workspaces:     make(map[string]*workspaceState),
		runtimeIndex:   map[string]Runtime{"rt-node": {ID: "rt-node", Provider: "claude"}},
		activeEnvRoots: make(map[string]int),
		cfg: Config{
			WorkspacesRoot: t.TempDir(),
			AgentTimeout:   5 * time.Second,
			ServerBaseURL:  srv.URL,
			Agents:         map[string]AgentEntry{"claude": {Path: fakeBin}},
		},
	}
	task := nodeRunTask()
	task.RuntimeID, task.AgentID, task.AuthToken = "rt-node", "agent-node", "mat_context_pack"
	task.Agent = &AgentData{ID: "agent-node", Name: "node-agent"}
	if _, err := d.runTask(context.Background(), task, "claude", 0, d.logger); err != nil {
		t.Fatalf("runTask: %v", err)
	}

	raw, err := os.ReadFile(promptFile)
	if err != nil {
		t.Fatalf("read prompt: %v", err)
	}
	var first struct {
		Message struct {
			Content any `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(raw, &first); err != nil {
		t.Fatalf("decode first prompt %q: %v", raw, err)
	}
	firstPrompt, _ := json.Marshal(first.Message.Content)
	for _, want := range []string{"Project consensus for this node", "DEAD_END dead-1", "LEMMA lemma-1"} {
		if !strings.Contains(string(firstPrompt), want) {
			t.Errorf("first prompt missing %q: %s", want, firstPrompt)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if packRequests != 1 {
		t.Errorf("context pack requests = %d, want 1", packRequests)
	}
	if len(reported) < 2 {
		t.Fatalf("reported messages = %+v", reported)
	}
	if reported[0].Seq != 1 || reported[0].Tool != contextPackAuditTool ||
		reported[1].Seq != 2 || !strings.Contains(reported[1].Output, "LEMMA [lemma-1]; DEAD_END [dead-1]") {
		t.Fatalf("transcript does not open with the audit entry: %+v", reported[:2])
	}
	for _, m := range reported[2:] {
		if m.Seq <= 2 {
			t.Errorf("agent message reused audit seq: %+v", m)
		}
	}
}
