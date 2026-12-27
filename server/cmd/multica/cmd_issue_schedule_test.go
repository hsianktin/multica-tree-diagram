package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/agentquota"
	"github.com/spf13/cobra"
)

func TestQuotaStartTime(t *testing.T) {
	now := time.Date(2026, 10, 29, 4, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, data, provider string
		want                 time.Duration
		bad                  bool
	}{
		{"five-hour", `[{"provider":"claude","windows":[{"remaining":0,"resets_at":"2026-10-29T09:00:00Z"}]}]`, "claude", 5*time.Hour + time.Minute, false},
		{"weekly-also-exhausted", `[{"provider":"codex","windows":[{"remaining":0,"resets_at":"2026-10-29T09:00:00Z"},{"remaining":0,"resets_at":"2026-11-01T04:00:00Z"}]}]`, "codex", 72*time.Hour + time.Minute, false},
		{"available", `[{"provider":"codex","windows":[{"remaining":80}]}]`, "codex", time.Minute, false},
		{"gateway-cooldown", `[{"provider":"codex","windows":[{"remaining":80}],"resets":{"until":"2026-10-29T09:00:00Z"}}]`, "codex", 5*time.Hour + time.Minute, false},
		{"missing-reset", `[{"provider":"claude","windows":[{"remaining":0}]}]`, "claude", 0, true},
		{"missing-remaining", `[{"provider":"codex","windows":[{}]}]`, "codex", 0, true},
		{"no-windows", `[{"provider":"codex","windows":[]}]`, "codex", 0, true},
		{"wrong-provider", `[{"provider":"claude","windows":[{"remaining":0}]}]`, "codex", 0, true},
		{"aside", `[{"provider":"codex","windows":[{"aside":true,"remaining":0},{"remaining":25}]}]`, "codex", time.Minute, false},
		{"missing", `[{"provider":"codex","windows":[{"remaining":0,"remaining_missing":true,"resets_at":"2026-10-29T09:00:00Z"}]}]`, "codex", 0, true},
		{"expired", `[{"provider":"codex","windows":[{"remaining":0,"resets_at":"2026-10-29T01:00:00Z"}]}]`, "codex", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := agentquota.Response{Configured: true, Source: "bridge"}
			if err := json.Unmarshal([]byte(tc.data), &snapshot.Accounts); err != nil {
				t.Fatal(err)
			}
			at, err := quotaStartTime(snapshot, tc.provider, now)
			if tc.bad {
				if err == nil {
					t.Fatal("expected error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if at.Sub(now) != tc.want {
				t.Fatalf("wait=%s want %s", at.Sub(now), tc.want)
			}
		})
	}
}

func TestIssueScheduleCLIRequest(t *testing.T) {
	const issueID = "11111111-1111-1111-1111-111111111111"
	const agentID = "22222222-2222-2222-2222-222222222222"
	at := time.Now().Add(5 * time.Hour).Truncate(time.Second)
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/issues/"+issueID+"/schedule" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "scheduled", "agent_id": agentID, "run_at": at.UTC().Format(time.RFC3339), "status": "deferred"})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-test")
	t.Setenv("MULTICA_TOKEN", "mat_test-token")
	cmd := &cobra.Command{Use: "schedule"}
	cmd.Flags().String("agent", agentID, "")
	cmd.Flags().String("at", at.Format(time.RFC3339), "")
	cmd.Flags().String("after-quota", "", "")
	cmd.Flags().String("output", "json", "")
	if _, err := captureStdout(t, func() error { return runIssueSchedule(cmd, []string{issueID}) }); err != nil {
		t.Fatal(err)
	}
	if body["agent_id"] != agentID || body["run_at"] != at.UTC().Format(time.RFC3339) {
		t.Fatalf("wrong scheduled request: %+v", body)
	}
}

func TestScheduleReadsServerBridge(t *testing.T) {
	const issueID = "11111111-1111-7111-8111-111111111111"
	const agentID = "22222222-2222-7222-8222-222222222222"
	reset := time.Now().UTC().Truncate(time.Second).Add(2 * time.Hour)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/agent-quota":
			_ = json.NewEncoder(w).Encode(map[string]any{"source": "bridge", "configured": true, "accounts": []any{map[string]any{
				"provider": "copilot", "windows": []any{map[string]any{"remaining": 0, "resets_at": reset}},
			}}})
		case "POST /api/issues/" + issueID + "/schedule":
			var body struct {
				RunAt time.Time `json:"run_at"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !body.RunAt.Equal(reset.Add(time.Minute)) {
				t.Errorf("schedule start = %v (err %v)", body.RunAt, err)
			}
			_, _ = w.Write([]byte(`{"id":"scheduled"}`))
		default:
			t.Errorf("unexpected %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-test")
	t.Setenv("MULTICA_TOKEN", "mat_test-token")
	cmd := &cobra.Command{Use: "schedule"}
	cmd.Flags().String("agent", agentID, "")
	cmd.Flags().String("at", "", "")
	cmd.Flags().String("after-quota", "copilot", "")
	cmd.Flags().String("output", "json", "")
	if _, err := captureStdout(t, func() error { return runIssueSchedule(cmd, []string{issueID}) }); err != nil {
		t.Fatal(err)
	}
}
