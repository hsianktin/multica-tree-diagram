package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

const dispatchSample = `{
  "window": {"days": 7},
  "agents": [
    {"agent_id": "a1", "name": "claude-a", "description": "Stochastic process specialist", "runtime_provider": "claude", "runtime_status": "online",
     "active": {"queued_runs": 1, "running_runs": 1, "issues": 1},
     "outcomes": {"completed_runs": 4, "failed_runs": 1, "cancelled_runs": 1, "completed_issues": 2, "failed_issues": 1, "finished_issues": 1},
     "allowance": {"sources": [{"source": "magpie", "account": "claude", "status": "available",
       "tightest": {"name": "7 days", "remaining": 18, "resets_at": "2026-12-18T00:00:00Z"}}]}},
    {"agent_id": "a2", "name": "claude-b", "runtime_provider": "claude",
     "active": {}, "outcomes": {},
     "allowance": {"sources": [{"source": "magpie", "account": "claude", "status": "available",
       "tightest": {"name": "7 days", "remaining": 18, "resets_at": "2026-12-18T00:00:00Z"}}]}},
    {"agent_id": "a3", "name": "agy", "runtime_provider": "antigravity",
     "active": {}, "outcomes": {},
     "allowance": {"sources": [{"source": "antigravity", "group": "Gemini Models", "status": "stale",
       "tightest": {"name": "Weekly", "remaining": 35, "resets_at": null}}]}},
    {"agent_id": "a5", "name": "agy-off", "runtime_provider": "antigravity",
     "active": {}, "outcomes": {},
     "allowance": {"sources": [{"source": "antigravity", "status": "unconfigured", "tightest": null}]}},
    {"agent_id": "a4", "name": "odd", "runtime_provider": null,
     "active": {}, "outcomes": {},
     "allowance": {"sources": [{"source": "", "status": "unmapped", "tightest": null}]}}
  ],
  "shared_allowance": [{"key": "magpie:claude", "status": "available", "agent_ids": ["a1", "a2"]}]
}`

func TestPrintDispatchTableKeepsRunsIssuesAndUnknownAllowanceApart(t *testing.T) {
	var view dispatchCLIView
	if err := json.Unmarshal([]byte(dispatchSample), &view); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	printDispatchTable(&buf, view)
	out := buf.String()
	for _, want := range []string{
		"DONE 7d (RUNS/ISSUES)",
		"claude-a: Stochastic process specialist",
		"Choose by capability and task domain first.",
		"4/2",
		"claude 18% 7 days resets 2026-12-18T00:00:00Z",
		"antigravity unconfigured",
		"antigravity Gemini Models 35% Weekly reset unknown (stale; current allowance unknown)",
		"no quota source unmapped",
		"magpie:claude (available) shared by 2 agents",
		"Unknown or stale allowance is neither full nor exhausted",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("table missing %q:\n%s", want, out)
		}
	}
}

// DEMO1-2864 review: an account read without a metered remaining value is
// unknown, a real 0 is exhausted, and neither looks like the other.
func TestFormatDispatchAllowanceKeepsUnknownApartFromExhausted(t *testing.T) {
	zero, small, pct := 0.0, 0.04, 62.0
	for _, tc := range []struct {
		src  dispatchCLISource
		want string
	}{
		{dispatchCLISource{Source: "magpie", Account: "claude", Status: "unknown"}, "claude unknown (no metered reading)"},
		{dispatchCLISource{Source: "magpie", Account: "codex", Status: "available", Tightest: &dispatchCLIWindow{Name: "5 hours", Remaining: &zero}}, "codex 0% 5 hours reset unknown (exhausted)"},
		{dispatchCLISource{Source: "antigravity", Group: "Gemini", Status: "available", Tightest: &dispatchCLIWindow{Name: "5h", Remaining: &small}}, "antigravity Gemini <1% 5h reset unknown"},
		{dispatchCLISource{Source: "magpie", Account: "gemini", Status: "available", Tightest: &dispatchCLIWindow{Name: "week", Remaining: &pct}}, "gemini 62% week reset unknown"},
	} {
		if got := formatDispatchAllowance([]dispatchCLISource{tc.src}); got != tc.want {
			t.Errorf("format = %q, want %q", got, tc.want)
		}
	}
}

func TestAgentDispatchCommandQueriesWindowAndPassesJSONThrough(t *testing.T) {
	var gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		w.Write([]byte(dispatchSample))
	}))
	defer srv.Close()
	t.Chdir(t.TempDir()) // away from any daemon task marker in the checkout
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := &cobra.Command{Use: "dispatch"}
	cmd.Flags().Int("days", 7, "")
	cmd.Flags().Int("recent", 5, "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("profile", "", "")
	_ = cmd.Flags().Set("days", "3")
	if err := runAgentDispatch(cmd, nil); err != nil {
		t.Fatalf("runAgentDispatch: %v", err)
	}
	if gotPath != "/api/agent-dispatch" || gotQuery != "days=3&recent=5" {
		t.Fatalf("request = %s?%s", gotPath, gotQuery)
	}

	_ = cmd.Flags().Set("days", "31")
	if err := runAgentDispatch(cmd, nil); err == nil {
		t.Fatal("days=31 must be rejected before the request")
	}
}
