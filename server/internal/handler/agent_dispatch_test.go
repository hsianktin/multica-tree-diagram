package handler

import (
	"net/http"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/agentquota"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func dispatchAgentByID(t *testing.T, view DispatchView, id string) DispatchAgent {
	t.Helper()
	for _, a := range view.Agents {
		if a.AgentID == id {
			return a
		}
	}
	t.Fatalf("agent %s missing from dispatch view", id)
	return DispatchAgent{}
}

// Outcome counts keep runs and issues apart, the window bounds history but not
// active work, and nothing from another workspace leaks in. The per-status
// matrix of allowance resolution lives in agentquota/dispatch_test.go.
func TestAgentDispatchViewCountsRunsAndIssuesSeparately(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	for _, k := range []string{"MULTICA_QUOTA_BRIDGE_URL", "MULTICA_QUOTA_BRIDGE_TOKEN", "MAGPIE_GATEWAY_URL", "MAGPIE_GATEWAY_KEY", "STEPFUN_API_KEY"} {
		t.Setenv(k, "")
	}
	rt := dbfx.Runtime(t, "dispatch-claude-rt", testutil.Cols{"provider": "claude"})
	worker := dbfx.Agent(t, "dispatch-worker", rt, testutil.Cols{"description": "Stochastic process specialist"})
	peer := dbfx.Agent(t, "dispatch-peer", rt)
	odd := dbfx.Agent(t, "dispatch-unmapped", dbfx.Runtime(t, "dispatch-other-rt"))

	done := dbfx.Issue(t, "dispatch done issue", testutil.Cols{"status": "done"})
	open := dbfx.Issue(t, "dispatch open issue")
	active := dbfx.Issue(t, "dispatch active issue")
	ago := func(d string) testutil.Raw { return testutil.Raw("now() - interval '" + d + "'") }
	terminal := func(issue, status, when string) {
		dbfx.Task(t, worker, testutil.Cols{"issue_id": issue, "status": status, "completed_at": ago(when)})
	}
	// Three runs on one issue: three runs, one issue.
	terminal(done, "completed", "1 hour")
	terminal(done, "completed", "2 hours")
	terminal(done, "completed", "3 hours")
	terminal(open, "completed", "4 hours")
	terminal(open, "failed", "5 hours")
	terminal(open, "cancelled", "6 hours")
	terminal(open, "completed", "20 days") // outside the 7-day window
	dbfx.Task(t, worker, testutil.Cols{"issue_id": active, "status": "running", "runtime_id": rt, "started_at": ago("10 minutes")})
	dbfx.Task(t, worker, testutil.Cols{"issue_id": active, "status": "queued", "runtime_id": rt})

	// Another workspace: its agent must not appear, and its issue must not
	// lend a title to a run of ours.
	otherWS := dbfx.Workspace(t, "dispatch other ws", "dispatch-other-ws")
	other := testutil.New(testPool, otherWS, testUserID)
	other.Member(t, otherWS, testUserID, "owner")
	otherAgent := other.Agent(t, "dispatch-foreign", other.Runtime(t, "dispatch-foreign-rt", testutil.Cols{"provider": "claude"}))
	foreignIssue := other.Issue(t, "dispatch foreign issue")
	other.Task(t, otherAgent, testutil.Cols{"issue_id": foreignIssue, "status": "completed", "completed_at": ago("1 hour")})
	dbfx.Task(t, peer, testutil.Cols{"issue_id": foreignIssue, "status": "running", "runtime_id": rt})

	var view DispatchView
	testutil.Call(t, testHandler.GetAgentDispatchView, newRequest(http.MethodGet, "/api/agent-dispatch?recent=3", nil)).
		Want(http.StatusOK).JSON(&view)

	for _, a := range view.Agents {
		if a.AgentID == otherAgent {
			t.Fatalf("agent from another workspace leaked into the view")
		}
	}

	w := dispatchAgentByID(t, view, worker)
	if w.Description != "Stochastic process specialist" {
		t.Fatalf("description = %q", w.Description)
	}
	o := w.Outcomes
	if o.CompletedRuns != 4 || o.CompletedIssues != 2 || o.FinishedIssues != 1 {
		t.Fatalf("completed runs/issues/finished = %d/%d/%d, want 4/2/1", o.CompletedRuns, o.CompletedIssues, o.FinishedIssues)
	}
	if o.FailedRuns != 1 || o.FailedIssues != 1 || o.CancelledRuns != 1 {
		t.Fatalf("failed runs/issues, cancelled = %d/%d/%d, want 1/1/1", o.FailedRuns, o.FailedIssues, o.CancelledRuns)
	}
	if len(o.Recent) != 3 || o.Recent[0].Status != "completed" || o.Recent[0].IssueIdentifier == nil {
		t.Fatalf("recent runs = %+v, want the 3 newest with issue identifiers", o.Recent)
	}
	if w.Active.RunningRuns != 1 || w.Active.QueuedRuns != 1 || w.Active.Issues != 1 || len(w.Active.Runs) != 2 {
		t.Fatalf("active = %+v, want 1 running + 1 queued on 1 issue", w.Active)
	}

	p := dispatchAgentByID(t, view, peer)
	if len(p.Active.Runs) != 1 || p.Active.Runs[0].IssueID != nil || p.Active.Runs[0].IssueTitle != nil {
		t.Fatalf("run on a foreign issue exposed issue fields: %+v", p.Active.Runs)
	}

	// Without quota credentials every mapped source is explicitly
	// unconfigured, the two claude agents share one reading, and an unknown
	// provider is unmapped rather than silently empty.
	if src := w.Allowance.Sources; len(src) != 1 || src[0].Key() != "magpie:claude" || src[0].Status != agentquota.AllowanceUnconfigured {
		t.Fatalf("worker allowance = %+v", src)
	}
	if src := dispatchAgentByID(t, view, odd).Allowance.Sources; len(src) != 1 || src[0].Status != agentquota.AllowanceUnmapped {
		t.Fatalf("unmapped allowance = %+v", src)
	}
	var claude *DispatchSharedSource
	for i := range view.Shared {
		if view.Shared[i].Key == "magpie:claude" {
			claude = &view.Shared[i]
		}
	}
	if claude == nil || len(claude.AgentIDs) != 2 {
		t.Fatalf("shared allowance = %+v, want magpie:claude shared by 2 agents", view.Shared)
	}
}

// DEMO1-2864 review: distinct issue counts take only workspace-matched
// issues. Runs on a foreign issue, and issue-less runs, still count as runs;
// they add no issue. TestReviewDispatchWorkspaceCounts covers the
// foreign-only case.
func TestAgentDispatchViewCountsOnlyWorkspaceIssues(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	for _, k := range []string{"MULTICA_QUOTA_BRIDGE_URL", "MULTICA_QUOTA_BRIDGE_TOKEN", "MAGPIE_GATEWAY_URL", "MAGPIE_GATEWAY_KEY", "STEPFUN_API_KEY"} {
		t.Setenv(k, "")
	}
	rt := dbfx.Runtime(t, "dispatch-mixed-rt", testutil.Cols{"provider": "claude"})
	a := dbfx.Agent(t, "dispatch-mixed", rt)
	local := dbfx.Issue(t, "dispatch mixed local issue")
	otherWS := dbfx.Workspace(t, "dispatch mixed other", "dispatch-mixed-other")
	other := testutil.New(testPool, otherWS, testUserID)
	other.Member(t, otherWS, testUserID, "owner")
	foreign := other.Issue(t, "dispatch mixed foreign issue")
	now := testutil.Raw("now()")
	for _, issue := range []string{local, foreign} {
		for _, state := range []string{"completed", "failed"} {
			dbfx.Task(t, a, testutil.Cols{"issue_id": issue, "status": state, "completed_at": now})
		}
		dbfx.Task(t, a, testutil.Cols{"issue_id": issue, "status": "running", "runtime_id": rt})
	}
	// Issue-less work (chat, autopilot) is a run without an issue.
	dbfx.Task(t, a, testutil.Cols{"status": "completed", "completed_at": now})
	dbfx.Task(t, a, testutil.Cols{"status": "running", "runtime_id": rt})

	var v DispatchView
	testutil.Call(t, testHandler.GetAgentDispatchView, newRequest(http.MethodGet, "/api/agent-dispatch", nil)).
		Want(http.StatusOK).JSON(&v)
	row := dispatchAgentByID(t, v, a)
	if row.Active.RunningRuns != 3 || row.Active.Issues != 1 {
		t.Errorf("active runs/issues = %d/%d, want 3/1", row.Active.RunningRuns, row.Active.Issues)
	}
	o := row.Outcomes
	if o.CompletedRuns != 3 || o.CompletedIssues != 1 || o.FailedRuns != 2 || o.FailedIssues != 1 {
		t.Errorf("completed runs/issues, failed runs/issues = %d/%d, %d/%d, want 3/1, 2/1",
			o.CompletedRuns, o.CompletedIssues, o.FailedRuns, o.FailedIssues)
	}
}

func TestAgentDispatchViewRejectsBadWindow(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	for _, q := range []string{"days=0", "days=31", "days=x", "recent=-1", "recent=21"} {
		testutil.Call(t, testHandler.GetAgentDispatchView, newRequest(http.MethodGet, "/api/agent-dispatch?"+q, nil)).
			Want(http.StatusBadRequest)
	}
}

// reportAntigravity feeds a daemon compute report carrying an agy reading
// into the handler's store, and removes that host again when the test ends.
func reportAntigravity(t *testing.T, workspaceID, daemonID string, reading *agentquota.AntigravityReading) {
	t.Helper()
	store := testHandler.computeStore()
	store.apply(computeReport{WorkspaceID: workspaceID, DaemonID: daemonID, Antigravity: reading})
	t.Cleanup(func() {
		store.mu.Lock()
		defer store.mu.Unlock()
		delete(store.hosts[workspaceID], daemonID)
	})
}

// The PM reads agy through the same path as the status bar: the workspace's
// daemon report reaches the dispatch view as one source per model group, with
// both windows, null resets and stale state intact. A second workspace with
// no reporting daemon is the control.
func TestAgentDispatchViewCarriesAntigravityFromComputeReport(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	for _, k := range []string{"MULTICA_QUOTA_BRIDGE_URL", "MULTICA_QUOTA_BRIDGE_TOKEN", "MAGPIE_GATEWAY_URL", "MAGPIE_GATEWAY_KEY", "STEPFUN_API_KEY"} {
		t.Setenv(k, "")
	}
	agy := dbfx.Agent(t, "dispatch-agy", dbfx.Runtime(t, "dispatch-agy-rt", testutil.Cols{"provider": "antigravity"}))

	otherWS := dbfx.Workspace(t, "dispatch agy control", "dispatch-agy-control")
	other := testutil.New(testPool, otherWS, testUserID)
	other.Member(t, otherWS, testUserID, "owner")
	otherAgy := other.Agent(t, "dispatch-agy-control", other.Runtime(t, "dispatch-agy-control-rt", testutil.Cols{"provider": "antigravity"}))

	f := func(v float64) *float64 { return &v }
	reset := "2026-12-15T05:00:00Z"
	reading := &agentquota.AntigravityReading{
		ReadAt: time.Now().UTC().Format(time.RFC3339),
		Groups: []agentquota.AntigravityGroup{
			{Name: "Gemini Models", Windows: []agentquota.AntigravityWindow{
				{Name: "5 hours", Window: "5h", Remaining: f(80), ResetsAt: &reset},
				{Name: "Weekly", Window: "weekly", Remaining: f(35)},
			}},
			{Name: "Claude and GPT Models", Windows: []agentquota.AntigravityWindow{
				{Name: "5 hours", Window: "5h", Remaining: f(60)},
				{Name: "Weekly", Window: "weekly", Remaining: f(90)},
			}},
		},
	}
	reportAntigravity(t, testWorkspaceID, "dispatch-agy-daemon", reading)

	get := func(ws string) (DispatchView, map[string]any) {
		req := newRequest(http.MethodGet, "/api/agent-dispatch", nil)
		req.Header.Set("X-Workspace-ID", ws)
		resp := testutil.Call(t, testHandler.GetAgentDispatchView, req).Want(http.StatusOK)
		var view DispatchView
		resp.JSON(&view)
		return view, resp.Map()
	}

	view, raw := get(testWorkspaceID)
	src := dispatchAgentByID(t, view, agy).Allowance.Sources
	if len(src) != 2 || src[0].Group != "Gemini Models" || src[1].Group != "Claude and GPT Models" {
		t.Fatalf("agy sources = %+v, want one per model group", src)
	}
	gem := src[0]
	if gem.Status != agentquota.AllowanceAvailable || len(gem.Windows) != 2 ||
		gem.Windows[0].Window != "5h" || gem.Windows[0].ResetsAt == nil || *gem.Windows[0].ResetsAt != reset ||
		gem.Windows[1].Window != "weekly" || gem.Windows[1].ResetsAt != nil {
		t.Fatalf("gemini group = %+v", gem)
	}
	if gem.Tightest == nil || gem.Tightest.Window != "weekly" || *gem.Tightest.Remaining != 35 {
		t.Fatalf("gemini tightest = %+v", gem.Tightest)
	}
	// The null reset is serialized as null, not dropped or zeroed.
	agents := raw["agents"].([]any)
	for _, a := range agents {
		am := a.(map[string]any)
		if am["agent_id"] != agy {
			continue
		}
		w := am["allowance"].(map[string]any)["sources"].([]any)[0].(map[string]any)["windows"].([]any)[1].(map[string]any)
		if v, ok := w["resets_at"]; !ok || v != nil {
			t.Fatalf("weekly resets_at on the wire = %v (present=%v), want null", v, ok)
		}
	}
	if ag, ok := raw["quota"].(map[string]any)["providers"].(map[string]any)["antigravity"].(map[string]any); !ok || ag["configured"] != true {
		t.Fatalf("quota.providers.antigravity missing from the dispatch view: %v", raw["quota"])
	}
	shared := 0
	for _, s := range view.Shared {
		if s.Key == "antigravity:Gemini Models" || s.Key == "antigravity:Claude and GPT Models" {
			shared++
		}
	}
	if shared != 2 {
		t.Fatalf("shared allowance = %+v, want both agy groups", view.Shared)
	}

	// Control: the other workspace has no reporting daemon.
	ctl, _ := get(otherWS)
	if s := dispatchAgentByID(t, ctl, otherAgy).Allowance.Sources; len(s) != 1 || s[0].Status != agentquota.AllowanceUnconfigured || s[0].Group != "" {
		t.Fatalf("control workspace agy = %+v, want unconfigured", s)
	}
	for _, a := range ctl.Agents {
		if a.AgentID == agy {
			t.Fatal("agent leaked into the control workspace")
		}
	}

	// The daemon carries a group the latest reading left out (DEMO1-2864
	// review): that group keeps its earlier read_at and is stale and
	// incomplete in both its source and the shared summary, while the
	// freshly read group stays current. A complete refresh clears both.
	prior := time.Now().UTC().Add(-time.Hour).Truncate(time.Second).Format(time.RFC3339)
	carried := *reading
	carried.Groups = []agentquota.AntigravityGroup{reading.Groups[0], reading.Groups[1]}
	carried.Groups[1].ReadAt, carried.Groups[1].Stale = prior, true
	reportAntigravity(t, testWorkspaceID, "dispatch-agy-daemon", &carried)
	view, _ = get(testWorkspaceID)
	src = dispatchAgentByID(t, view, agy).Allowance.Sources
	if s := src[0]; s.Status != agentquota.AllowanceAvailable || s.Incomplete || s.ReadAt == nil || *s.ReadAt != reading.ReadAt {
		t.Fatalf("fresh group beside a carried one = %+v", s)
	}
	if s := src[1]; s.Status != agentquota.AllowanceStale || !s.Incomplete || s.ReadAt == nil || *s.ReadAt != prior {
		t.Fatalf("carried group = %+v, want stale with read_at %s", s, prior)
	}
	for _, s := range view.Shared {
		if s.Key == "antigravity:Claude and GPT Models" && (s.Status != agentquota.AllowanceStale || !s.Incomplete || s.ReadAt == nil || *s.ReadAt != prior || s.Error == "") {
			t.Fatalf("shared carried group = %+v", s)
		}
		if s.Key == "antigravity:Gemini Models" && (s.Status != agentquota.AllowanceAvailable || s.Incomplete) {
			t.Fatalf("shared fresh group = %+v", s)
		}
	}
	reportAntigravity(t, testWorkspaceID, "dispatch-agy-daemon", reading)
	view, _ = get(testWorkspaceID)
	for _, s := range dispatchAgentByID(t, view, agy).Allowance.Sources {
		if s.Status != agentquota.AllowanceAvailable || s.Incomplete || s.Error != "" || *s.ReadAt != reading.ReadAt {
			t.Fatalf("recovered agy source = %+v", s)
		}
	}

	// A failed refresh keeps the groups, marked stale with its error.
	failed := *reading
	failed.Error = "agy usage timed out"
	reportAntigravity(t, testWorkspaceID, "dispatch-agy-daemon", &failed)
	view, _ = get(testWorkspaceID)
	for _, s := range dispatchAgentByID(t, view, agy).Allowance.Sources {
		if s.Status != agentquota.AllowanceStale || s.Error == "" || len(s.Windows) != 2 {
			t.Fatalf("stale agy source = %+v", s)
		}
	}

	// A daemon that reports but has not read agy yet: missing data stays explicit.
	reportAntigravity(t, testWorkspaceID, "dispatch-agy-daemon", &agentquota.AntigravityReading{Error: "agy usage has not been read yet"})
	view, _ = get(testWorkspaceID)
	if s := dispatchAgentByID(t, view, agy).Allowance.Sources; len(s) != 1 || s[0].Status != agentquota.AllowanceUnavailable || s[0].Error == "" {
		t.Fatalf("unread agy source = %+v", s)
	}
}
