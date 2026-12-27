//go:build !windows

package daemon

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestRunTaskIncludesPropositionSteerBeforeProviderLaunch(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "opencode")
	promptFile := filepath.Join(dir, "prompt")
	// The real OpenCode adapter has no live-input hook. Its fake CLI exits
	// immediately after reading its one opening turn and emitting a result.
	const script = `#!/bin/sh
cat >> "$CAPTURE_PROMPT"
printf '%s\n' '{"type":"step_start","sessionID":"short","part":{"type":"step-start"}}' \
  '{"type":"text","sessionID":"short","part":{"type":"text","text":"A scoped result."}}' \
  '{"type":"step_finish","sessionID":"short","part":{"type":"step-finish"}}'
`
	if err := os.WriteFile(binary, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var starts, polls, completions atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/daemon/tasks/short-run/start":
			attempt := starts.Add(1)
			var body struct {
				Opening bool `json:"proposition_opening_input"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !body.Opening {
				t.Errorf("start request did not negotiate opening input: %v, %v", body, err)
			}
			if attempt == 1 {
				// The server reserved both inputs but its response body was lost.
				w.WriteHeader(http.StatusOK)
				return
			}
			_, _ = io.WriteString(w, `{"proposition_opening_inputs":["local-before-start","global-before-start"]}`)
		case "/api/daemon/tasks/short-run/complete":
			completions.Add(1)
			var body struct {
				OpeningDelivered bool `json:"proposition_opening_delivered"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !body.OpeningDelivered {
				t.Errorf("completion did not acknowledge the opening input: %v, %v", body, err)
			}
		case "/api/daemon/tasks/short-run/interventions":
			polls.Add(1)
			t.Error("the provider should finish before the live intervention poll")
			_, _ = io.WriteString(w, `{"interventions":[]}`)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer server.Close()

	d := New(Config{
		ServerBaseURL: server.URL, WorkspacesRoot: t.TempDir(), AgentTimeout: 5 * time.Second,
		Agents: map[string]AgentEntry{"opencode": {Path: binary}},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	// The go test binary does not implement the CLI's prepare-helper entry
	// point. Use the daemon's in-process preparation seam for the fixture.
	d.executionEnvironmentCommand = nil
	task := Task{
		ID: "short-run", WorkspaceID: "ws", RuntimeID: "rt", IssueID: "issue", AgentID: "branch-agent",
		AuthToken: "mat_short", Agent: &AgentData{ID: "branch-agent", Name: "branch",
			CustomEnv: map[string]string{"CAPTURE_PROMPT": promptFile, "MULTICA_TERMINAL_MODE": "0"}},
		PropositionHistory: []protocol.PropositionHistoryMessage{{Role: "user", Content: "earlier-node-history"}},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	result, err := d.runTask(ctx, task, "opencode", 0, d.logger)
	if err != nil || result.Status != "completed" || result.Comment != "A scoped result." {
		t.Fatalf("short provider result: %+v, %v", result, err)
	}
	prompt, err := os.ReadFile(promptFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"earlier-node-history", "local-before-start", "global-before-start"} {
		if got := strings.Count(string(prompt), want); got != 1 {
			t.Fatalf("%q in opening prompt %d times, want once", want, got)
		}
	}
	d.reportTaskResult(ctx, task.ID, result, d.logger)
	if starts.Load() != 2 || polls.Load() != 0 || completions.Load() != 1 {
		t.Fatalf("start calls = %d, live polls = %d, completions = %d", starts.Load(), polls.Load(), completions.Load())
	}
}
