package handler

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestReviewDispatchWorkspaceCounts(t *testing.T) {
	for _, k := range []string{"MULTICA_QUOTA_BRIDGE_URL", "MULTICA_QUOTA_BRIDGE_TOKEN", "MAGPIE_GATEWAY_URL", "MAGPIE_GATEWAY_KEY", "STEPFUN_API_KEY"} {
		t.Setenv(k, "")
	}
	rt := dbfx.Runtime(t, "review-rt", testutil.Cols{"provider": "claude"})
	a := dbfx.Agent(t, "review-counts", rt)
	otherWS := dbfx.Workspace(t, "review other", "review-dispatch-other")
	other := testutil.New(testPool, otherWS, testUserID)
	other.Member(t, otherWS, testUserID, "owner")
	foreign := other.Issue(t, "outside workspace")
	for _, state := range []string{"completed", "failed"} {
		dbfx.Task(t, a, testutil.Cols{"issue_id": foreign, "status": state, "completed_at": testutil.Raw("now()")})
	}
	dbfx.Task(t, a, testutil.Cols{"issue_id": foreign, "status": "running", "runtime_id": rt})
	var v DispatchView
	testutil.Call(t, testHandler.GetAgentDispatchView, newRequest(http.MethodGet, "/api/agent-dispatch", nil)).Want(http.StatusOK).JSON(&v)
	row := dispatchAgentByID(t, v, a)
	if row.Active.Issues != 0 || row.Outcomes.CompletedIssues != 0 || row.Outcomes.FailedIssues != 0 {
		t.Errorf("foreign issue only: active=%d completed=%d failed=%d, want 0/0/0. issue_id in active run: %v", row.Active.Issues, row.Outcomes.CompletedIssues, row.Outcomes.FailedIssues, row.Active.Runs[0].IssueID)
	}
}

func TestReviewDispatchMissingReading(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"provider":"claude","windows":[{"name":"5 hours","remaining":null}]},{"provider":"codex","windows":[{"name":"5 hours","remaining":0}]},{"provider":"copilot","windows":[]},{"provider":"gemini","windows":[{"name":"week","remaining":62}]}]}`)
	}))
	defer gateway.Close()
	t.Setenv("MULTICA_QUOTA_BRIDGE_URL", "")
	t.Setenv("MAGPIE_GATEWAY_URL", gateway.URL)
	t.Setenv("MAGPIE_GATEWAY_KEY", "")
	t.Setenv("STEPFUN_API_KEY", "")
	workers := map[string]string{}
	for _, p := range []string{"claude", "codex", "copilot", "gemini"} {
		workers[p] = dbfx.Agent(t, "review-"+p, dbfx.Runtime(t, "review-"+p, testutil.Cols{"provider": p}))
	}
	var v DispatchView
	testutil.Call(t, testHandler.GetAgentDispatchView, newRequest(http.MethodGet, "/api/agent-dispatch", nil)).Want(http.StatusOK).JSON(&v)
	for p, id := range workers {
		src := dispatchAgentByID(t, v, id).Allowance.Sources[0]
		remaining := "nil"
		if src.Tightest != nil && src.Tightest.Remaining != nil {
			remaining = fmt.Sprint(*src.Tightest.Remaining)
		}
		t.Logf("%s status=%s tightest remaining=%s", p, src.Status, remaining)
		switch p {
		case "claude", "copilot":
			if remaining != "nil" || src.Status == "available" {
				t.Errorf("%s missing reading must be explicit", p)
			}
		case "codex":
			if remaining != "0" || src.Status != "available" {
				t.Error("real zero lost")
			}
		case "gemini":
			if remaining != "62" || src.Status != "available" {
				t.Error("known reading lost")
			}
		}
	}
}
