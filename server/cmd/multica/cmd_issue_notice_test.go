package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

// noticeServer plays the server side of one decision and records what the
// command did to the issue.
type noticeServer struct {
	decide  map[string]any
	final   map[string]any
	actions []string
	bodies  []map[string]any
}

func (s *noticeServer) run(t *testing.T, flags map[string]string) error {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/decision"):
			_ = json.NewEncoder(w).Encode(s.decide)
		case strings.HasSuffix(r.URL.Path, "/reactivation"):
			_ = json.NewEncoder(w).Encode(s.final)
		default:
			s.actions = append(s.actions, r.Method+" "+r.URL.Path)
			s.bodies = append(s.bodies, body)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "x"})
		}
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "mat_test")
	cmd := &cobra.Command{}
	for _, name := range []string{"decision", "rationale", "next-action", "to", "to-id", "recover-by", "human-reason", "output"} {
		cmd.Flags().String(name, "", "")
	}
	values := map[string]string{"rationale": "r", "next-action": "n", "output": "table"}
	for k, v := range flags {
		values[k] = v
	}
	for k, v := range values {
		if err := cmd.Flags().Set(k, v); err != nil {
			t.Fatal(err)
		}
	}
	return runIssueNoticeDecide(cmd, []string{"notice-1"})
}

func decided(ownerType string, extra map[string]any) map[string]any {
	out := map[string]any{
		"notice":        map[string]any{"id": "notice-1", "issue_id": "issue-1", "next_owner_type": ownerType, "next_owner_id": "owner-1", "recover_by": "2026-12-24T00:00:00Z"},
		"action_marker": "<!-- notice-decision:notice-1 -->", "reply_to_comment_id": "thread-1", "owner_name": "worker",
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func TestNoticeDecideCarriesOutEachDecisionOnce(t *testing.T) {
	restarted := map[string]any{"id": "notice-1", "issue_id": "issue-1", "state": "reactivated", "reactivation_task_id": "run-1", "reactivation_status": "queued"}
	settled := map[string]any{"id": "notice-1", "issue_id": "issue-1", "state": "decided"}
	for name, tc := range map[string]struct {
		decision string
		decide   map[string]any
		final    map[string]any
		action   string
		contains []string
	}{
		"accept":                {"accept", decided("", nil), settled, "", nil},
		"stop":                  {"stop", decided("", nil), settled, "", nil},
		"request changes":       {"request_changes", decided("agent", nil), restarted, "POST /api/issues/issue-1/comments", []string{"[@worker](mention://agent/owner-1)", "Next action: n", "2026-12-24", `"parent_id":"thread-1"`, "notice-decision:notice-1"}},
		"request changes again": {"request_changes", decided("agent", map[string]any{"action_comment_id": "c"}), restarted, "", nil},
		"reassign":              {"reassign", decided("agent", nil), restarted, "PUT /api/issues/issue-1", []string{`"assignee_id":"owner-1"`, `"handoff_note":"n`}},
		"reassign again":        {"reassign", decided("agent", map[string]any{"owner_assigned": true}), restarted, "", nil},
		"escalate":              {"escalate", decided("member", nil), settled, "POST /api/issues/issue-1/comments", []string{"[@worker](mention://member/owner-1)", "Why an agent cannot do it: licence", "2026-12-24"}},
		"escalate again":        {"escalate", decided("member", map[string]any{"action_comment_id": "c"}), settled, "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			s := &noticeServer{decide: tc.decide, final: tc.final}
			if err := s.run(t, map[string]string{"decision": tc.decision, "human-reason": "licence", "recover-by": "4h"}); err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(s.actions, ","); got != tc.action {
				t.Fatalf("actions = %q, want %q", got, tc.action)
			}
			if tc.action == "" {
				return
			}
			var buf strings.Builder
			enc := json.NewEncoder(&buf)
			enc.SetEscapeHTML(false)
			_ = enc.Encode(s.bodies[0])
			for _, want := range tc.contains {
				if !strings.Contains(buf.String(), want) {
					t.Errorf("request misses %q: %s", want, buf.String())
				}
			}
		})
	}
}

// A saved mention is not a run: the command must fail so the agent notices.
func TestNoticeDecideFailsWithoutSuccessorRun(t *testing.T) {
	s := &noticeServer{decide: decided("agent", nil), final: map[string]any{"issue_id": "issue-1", "state": "awaiting_run"}}
	err := s.run(t, map[string]string{"decision": "request_changes"})
	if err == nil || !strings.Contains(err.Error(), "no queued or running run") {
		t.Fatalf("err = %v", err)
	}
	if err := (&noticeServer{}).run(t, map[string]string{"decision": "accept", "rationale": " "}); err == nil {
		t.Fatal("a decision without a rationale was sent")
	}
}

func TestParseRecoverBy(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	for in, want := range map[string]string{"": "", "4h": "2026-12-23T14:00:00Z", "2026-12-24T01:00:00+01:00": "2026-12-24T00:00:00Z"} {
		if got, err := parseRecoverBy(in, now); err != nil || got != want {
			t.Errorf("%q = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"soon", "-1h", "0s"} {
		if _, err := parseRecoverBy(in, now); err == nil {
			t.Errorf("%q was accepted", in)
		}
	}
}
