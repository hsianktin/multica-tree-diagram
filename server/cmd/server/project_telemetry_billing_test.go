package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/testutil"
)

type replayBillingCounts struct {
	Input     int64 `json:"input_tokens"`
	Output    int64 `json:"output_tokens"`
	Cached    int64 `json:"cached_input_tokens"`
	Inference int64 `json:"inference_tokens"`
}

type replayBillingUsage struct {
	Tokens      replayBillingCounts            `json:"tokens"`
	BySource    map[string]replayBillingCounts `json:"by_source"`
	WallMs      int64                          `json:"wall_ms"`
	QueueKeyMs  int64                          `json:"queue_key_ms"`
	EffectiveMs int64                          `json:"effective_ms"`
}

type replayBilling struct {
	ProjectID   string             `json:"project_id"`
	WorkspaceID string             `json:"workspace_id"`
	Since       time.Time          `json:"since"`
	Until       time.Time          `json:"until"`
	Total       replayBillingUsage `json:"total"`
	Unlinked    replayBillingUsage `json:"unlinked"`
	Health      struct {
		OccupiedSlots int64    `json:"occupied_slots"`
		Tokens        int64    `json:"tokens_24h"`
		QueueKeyShare *float64 `json:"queue_key_share"`
		CacheHitRate  *float64 `json:"prefix_cache_hit_rate"`
	} `json:"health"`
	Branches []struct {
		ID          string             `json:"node_id"`
		ParentID    *string            `json:"parent_id"`
		Descendants int                `json:"descendant_count"`
		Depth       int                `json:"depth"`
		Direct      replayBillingUsage `json:"direct"`
		Subtree     replayBillingUsage `json:"subtree"`
		HighSpend   bool               `json:"high_spend_no_progress"`
		KeyWait     bool               `json:"abnormal_key_wait"`
		Pruning     struct {
			ReleasedSlots int64  `json:"released_slots"`
			SavedTokens   *int64 `json:"estimated_saved_tokens"`
		} `json:"pruning"`
	} `json:"branches"`
}

func TestProjectTelemetryBillingReconcilesPersistedSpans(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Billing replay", testutil.Cols{"mode": "research"})
	issue := f.Issue(t, "Billing tasks", testutil.Cols{"project_id": project})
	runtime := f.Runtime(t, "billing-runtime")
	agent := f.Agent(t, "billing-agent", runtime)
	now := time.Now().UTC().Truncate(time.Millisecond)
	gates := make(map[string]string)
	node := func(parent, title, status string, done, total int) string {
		cols := testutil.Cols{
			"workspace_id": testWorkspaceID, "project_id": project, "title": title,
			"status": status, "progress_done": done, "progress_total": total, "created_at": now.Add(-time.Hour),
			"relation_type": "ROOT",
		}
		if parent != "" {
			gate := gates[parent]
			if gate == "" {
				gate = f.Insert(t, "logic_gates", testutil.Cols{
					"workspace_id": testWorkspaceID, "project_id": project, "parent_node_id": parent, "gate_type": "AND",
				})
				gates[parent] = gate
			}
			cols["relation_type"], cols["parent_node_id"], cols["gate_id"] = "AND", parent, gate
		}
		return f.Insert(t, "proposition_nodes", cols)
	}
	root := node("", "Root", "running", 0, 1)
	expensive := node(root, "Expensive branch", "running", 0, 1)
	nested := node(expensive, "Key bottleneck", "running", 0, 1)
	empty := node(root, "Unused branch", "pending", 0, 1)
	pruned := node(root, "Pruned branch", "pruned", 1, 4)

	task := func(nodeID, status string, overrides testutil.Cols) string {
		cols := testutil.Cols{"issue_id": issue, "runtime_id": runtime, "status": status}
		maps.Copy(cols, overrides)
		id := f.Task(t, agent, cols)
		if nodeID != "" {
			f.InsertNoID(t, "proposition_node_runs", testutil.Cols{
				"workspace_id": testWorkspaceID, "project_id": project, "node_id": nodeID, "task_id": id,
			}, "task_id = $1", id)
		}
		return id
	}
	start := now.Add(-10 * time.Minute)
	span := func(kind string, offset, seconds int) handler.TaskTelemetrySpanRequest {
		return handler.TaskTelemetrySpanRequest{
			StateKind: kind, StartedAt: start.Add(time.Duration(offset) * time.Second).Format(time.RFC3339Nano),
			EndedAt: start.Add(time.Duration(offset+seconds) * time.Second).Format(time.RFC3339Nano),
		}
	}
	model := func(offset, seconds int, source string, input, output, cached, inference int64) handler.TaskTelemetrySpanRequest {
		s := span("generating", offset, seconds)
		s.TokenSource, s.InputTokens, s.OutputTokens, s.CachedInputTokens, s.InferenceTokens = source, input, output, cached, inference
		return s
	}
	report := func(id string, spans ...handler.TaskTelemetrySpanRequest) string {
		body, err := json.Marshal(handler.TaskTelemetryBatchRequest{Spans: spans})
		if err != nil {
			t.Fatal(err)
		}
		telemetryCall(t, "/api/daemon/tasks/"+id+"/telemetry", testWorkspaceID, string(body), http.StatusOK, nil)
		return string(body)
	}
	expensiveTask := task(expensive, "running", nil)
	report(expensiveTask, model(0, 20, "provider", 120_001, 99, 30_000, 150_001))
	nestedTask := task(nested, "running", nil)
	tool, exec, parallel := span("tool", 100, 2), span("exec_cmd", 102, 2), span("exec_cmd", 101, 3)
	tool.CallID, exec.CallID, parallel.CallID, parallel.Parallelism = "read", "shell", "shell", true
	replay := report(nestedTask, span("queue_key", 0, 90), model(90, 10, "provider_turn", 700, 60, 500, 1200), tool, exec, parallel)
	nestedOther := task(nested, "completed", nil)
	report(nestedOther, model(0, 10, "apportioned", 300, 40, 60, 360))
	ordinary := task("", "waiting_local_directory", nil)
	report(ordinary, model(0, 10, "provider", 80, 20, 20, 100))
	prunedTask := task(pruned, "cancelled", testutil.Cols{
		"started_at": start, "completed_at": now.Add(-time.Minute), "failure_reason": "proposition_pruned",
	})
	report(prunedTask, model(0, 10, "provider", 50, 5, 5, 55))
	task(pruned, "cancelled", testutil.Cols{"completed_at": now.Add(-time.Minute), "failure_reason": "proposition_pruned"})
	task(empty, "queued", nil)
	ordinaryOld := task("", "completed", nil)
	outside := model(0, 10, "provider", 999, 999, 999, 1998)
	outside.StartedAt = now.Add(-25 * time.Hour).Format(time.RFC3339Nano)
	outside.EndedAt = now.Add(-25*time.Hour + 10*time.Second).Format(time.RFC3339Nano)
	report(ordinaryOld, outside)

	sameWorkspace := f.Project(t, "Unrelated project", testutil.Cols{"mode": "research"})
	sameIssue := f.Issue(t, "Unrelated task", testutil.Cols{"project_id": sameWorkspace})
	sameTask := task("", "running", testutil.Cols{"issue_id": sameIssue})
	report(sameTask, model(0, 1, "provider", 1000, 0, 20, 1020))
	workspace := f.Workspace(t, "Other billing scope", "other-billing-scope")
	f.Member(t, workspace, testUserID, "owner")
	foreign := testutil.New(testPool, workspace, testUserID).Project(t, "Other workspace project", testutil.Cols{"mode": "research"})
	// A mismatched historical row cannot enter the bill merely by having the
	// requested project ID. The fixture deliberately bypasses ingestion here.
	f.Insert(t, "run_telemetry_spans", testutil.Cols{
		"workspace_id": workspace, "project_id": project, "node_id": nested, "task_id": sameTask, "run_id": sameTask,
		"state_kind": "generating", "started_at": start, "input_tokens": 555, "token_source": "provider",
	})

	path := fmt.Sprintf("/api/projects/%s/telemetry/billing", project)
	var before, after replayBilling
	telemetryGet(t, path, testWorkspaceID, http.StatusOK, &before)
	var receipt struct{ Changed int }
	telemetryCall(t, "/api/daemon/tasks/"+nestedTask+"/telemetry", testWorkspaceID, replay, http.StatusOK, &receipt)
	telemetryGet(t, path, testWorkspaceID, http.StatusOK, &after)
	before.Since, before.Until = after.Since, after.Until
	if receipt.Changed != 0 || !reflect.DeepEqual(before, after) {
		t.Fatalf("exact replay changed the bill or wrote rows: changed=%d\nbefore=%+v\nafter=%+v", receipt.Changed, before, after)
	}

	reconcile := func(label string, actual replayBillingUsage, tasks ...string) {
		t.Helper()
		rows, err := testPool.Query(t.Context(), `
			SELECT token_source, sum(input_tokens), sum(output_tokens), sum(cached_input_tokens), sum(inference_tokens)
			FROM run_telemetry_spans WHERE task_id = ANY($1::uuid[]) AND NOT parallelism
			GROUP BY token_source`, tasks)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var want replayBillingCounts
		sources := make(map[string]replayBillingCounts)
		for rows.Next() {
			var source string
			var counts replayBillingCounts
			if err := rows.Scan(&source, &counts.Input, &counts.Output, &counts.Cached, &counts.Inference); err != nil {
				t.Fatal(err)
			}
			if counts != (replayBillingCounts{}) {
				sources[source] = counts
			}
			want.Input += counts.Input
			want.Output += counts.Output
			want.Cached += counts.Cached
			want.Inference += counts.Inference
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if actual.Tokens != want || !maps.Equal(actual.BySource, sources) {
			t.Errorf("%s attribution = %+v, want counts %+v and sources %+v", label, actual, want, sources)
		}
	}
	reconcile("project", after.Total, expensiveTask, nestedTask, nestedOther, ordinary, prunedTask)
	if tokens := after.Total.Tokens; after.Health.Tokens != tokens.Input+tokens.Cached+tokens.Output {
		t.Errorf("health tokens = %d, want %d from fresh input, cached input, and output",
			after.Health.Tokens, tokens.Input+tokens.Cached+tokens.Output)
	}
	reconcile("unlinked", after.Unlinked)
	if len(after.Branches) != 5 {
		t.Fatalf("got %d branches, want 5", len(after.Branches))
	}
	for _, branch := range after.Branches {
		switch branch.ID {
		case root:
			reconcile("ordinary", branch.Direct, ordinary)
			reconcile("root", branch.Subtree, expensiveTask, nestedTask, nestedOther, prunedTask, ordinary)
			if branch.Descendants != 4 || branch.Depth != 0 || !branch.KeyWait || branch.HighSpend {
				t.Errorf("wrong root rollup: %+v", branch)
			}
		case expensive:
			reconcile("expensive direct", branch.Direct, expensiveTask)
			reconcile("expensive subtree", branch.Subtree, expensiveTask, nestedTask, nestedOther)
			if !branch.HighSpend || !branch.KeyWait || branch.Descendants != 1 || branch.Depth != 1 || branch.ParentID == nil || *branch.ParentID != root {
				t.Errorf("wrong expensive branch rollup: %+v", branch)
			}
		case nested:
			reconcile("nested", branch.Subtree, nestedTask, nestedOther)
			if branch.HighSpend || !branch.KeyWait || branch.Descendants != 0 || branch.Depth != 2 ||
				branch.Subtree.WallMs != 114_000 || branch.Subtree.EffectiveMs != 24_000 || branch.Subtree.QueueKeyMs != 90_000 {
				t.Errorf("wrong nested branch wall time or flags: %+v", branch)
			}
		case empty:
			if !reflect.DeepEqual(branch.Subtree, replayBillingUsage{}) || branch.HighSpend || branch.KeyWait {
				t.Errorf("unused branch has usage or flags: %+v", branch)
			}
		case pruned:
			if branch.Pruning.ReleasedSlots != 1 || branch.Pruning.SavedTokens == nil || *branch.Pruning.SavedTokens != 180 {
				t.Errorf("wrong pruning benefit: %+v", branch.Pruning)
			}
		default:
			t.Errorf("unexpected node %s", branch.ID)
		}
	}
	if after.ProjectID != project || after.WorkspaceID != testWorkspaceID || after.Until.Sub(after.Since) != 24*time.Hour ||
		after.Health.OccupiedSlots != 3 || after.Health.Tokens != 151_940 ||
		after.Health.QueueKeyShare == nil || *after.Health.QueueKeyShare != 90.0/154 ||
		after.Health.CacheHitRate == nil || *after.Health.CacheHitRate != 30_585.0/151_716 {
		t.Errorf("wrong project identity, window or health: %+v (total: %+v)", after.Health, after.Total)
	}
	t.Logf("project subtotal %d tokens, %d cached / %d inference, %d ms key wait / %d ms run time, %d occupied slots",
		after.Health.Tokens, after.Total.Tokens.Cached, after.Total.Tokens.Inference,
		after.Total.QueueKeyMs, after.Total.WallMs, after.Health.OccupiedSlots)

	telemetryGet(t, path, workspace, http.StatusNotFound, nil)
	telemetryGet(t, fmt.Sprintf("/api/projects/%s/telemetry/billing", foreign), testWorkspaceID, http.StatusNotFound, nil)
	var noUsage replayBilling
	telemetryGet(t, fmt.Sprintf("/api/projects/%s/telemetry/billing", foreign), workspace, http.StatusOK, &noUsage)
	if noUsage.Branches == nil || len(noUsage.Branches) != 0 || noUsage.Health.Tokens != 0 || noUsage.Health.OccupiedSlots != 0 ||
		noUsage.Health.CacheHitRate != nil || noUsage.Health.QueueKeyShare != nil {
		t.Errorf("empty project should show zero totals and absent rates: %+v", noUsage)
	}

	updateMode := func(mode string) {
		t.Helper()
		update := authRequest(t, http.MethodPut, "/api/projects/"+project, map[string]string{"mode": mode})
		defer update.Body.Close()
		if update.StatusCode != http.StatusOK {
			t.Fatalf("switch to %s = %d", mode, update.StatusCode)
		}
	}
	updateMode("development")
	var development, reopened replayBilling
	telemetryGet(t, path, testWorkspaceID, http.StatusOK, &development)
	if development.Branches == nil || len(development.Branches) != 0 {
		t.Errorf("Development returned branch details: %+v", development.Branches)
	}
	if !reflect.DeepEqual(development.Total, after.Total) ||
		!reflect.DeepEqual(development.Unlinked, after.Unlinked) ||
		!reflect.DeepEqual(development.Health, after.Health) {
		t.Errorf("mode changed totals, ordinary usage or health: %+v", development)
	}
	telemetryGet(t, path, workspace, http.StatusNotFound, nil)
	updateMode("research")
	telemetryGet(t, path, testWorkspaceID, http.StatusOK, &reopened)
	reopened.Since, reopened.Until = after.Since, after.Until
	if !reflect.DeepEqual(reopened, after) {
		t.Errorf("reopening Research changed billing: got %+v, want %+v", reopened, after)
	}

	cacheHeavy := node(root, "Cache-heavy branch", "running", 0, 1)
	cacheHeavyTask := task(cacheHeavy, "completed", nil)
	// Fresh input plus output is 80,100. Cached input takes the branch
	// beyond the 100,000-token threshold despite zero recorded progress.
	report(cacheHeavyTask, model(0, 10, "provider", 80_000, 100, 20_000, 100_000))
	var withCacheHeavy replayBilling
	telemetryGet(t, path, testWorkspaceID, http.StatusOK, &withCacheHeavy)
	reconcile("project with cache-heavy branch", withCacheHeavy.Total, expensiveTask, nestedTask, nestedOther, ordinary, prunedTask, cacheHeavyTask)
	if withCacheHeavy.Health.Tokens != after.Health.Tokens+100_100 {
		t.Errorf("health tokens with cache-heavy branch = %d, want %d", withCacheHeavy.Health.Tokens, after.Health.Tokens+100_100)
	}
	for _, branch := range withCacheHeavy.Branches {
		if branch.ID != cacheHeavy {
			continue
		}
		reconcile("cache-heavy direct", branch.Direct, cacheHeavyTask)
		reconcile("cache-heavy subtree", branch.Subtree, cacheHeavyTask)
		if !branch.HighSpend || branch.KeyWait {
			t.Errorf("wrong cache-heavy branch flags: %+v", branch)
		}
		return
	}
	t.Fatal("cache-heavy branch missing from billing")
}

func TestProjectTelemetryBillingDevelopmentOrdinaryRun(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Development bill")
	issue := f.Issue(t, "Ordinary run", testutil.Cols{"project_id": project})
	runtime := f.Runtime(t, "development-billing")
	task := f.Task(t, f.Agent(t, "development-billing", runtime), testutil.Cols{
		"issue_id": issue, "runtime_id": runtime, "status": "running",
	})
	now := time.Now().UTC()
	body, err := json.Marshal(handler.TaskTelemetryBatchRequest{Spans: []handler.TaskTelemetrySpanRequest{{
		StateKind: "generating", TokenSource: "provider", InputTokens: 79, OutputTokens: 36,
		CachedInputTokens: 21, InferenceTokens: 100,
		StartedAt: now.Add(-2 * time.Minute).Format(time.RFC3339Nano),
		EndedAt:   now.Add(-time.Minute).Format(time.RFC3339Nano),
	}}})
	if err != nil {
		t.Fatal(err)
	}
	telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, string(body), http.StatusOK, nil)
	base := "/api/projects/" + project
	path := base + "/telemetry/billing"
	var persisted replayBillingCounts
	if err := testPool.QueryRow(t.Context(), `
		SELECT input_tokens, output_tokens, cached_input_tokens, inference_tokens
		FROM run_telemetry_spans WHERE workspace_id = $1 AND project_id = $2 AND task_id = $3 AND node_id IS NULL
	`, testWorkspaceID, project, task).Scan(&persisted.Input, &persisted.Output, &persisted.Cached, &persisted.Inference); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"development", "research", "development"} {
		update := authRequest(t, http.MethodPut, base, map[string]string{"mode": mode})
		update.Body.Close()
		if update.StatusCode != http.StatusOK {
			t.Fatalf("switch to %s = %d", mode, update.StatusCode)
		}
		var bill replayBilling
		telemetryGet(t, path, testWorkspaceID, http.StatusOK, &bill)
		// Switching modes creates a root but leaves historical Development charges alone.
		wantBranches := 0
		if mode == "research" {
			wantBranches = 1
		}
		if bill.Total.Tokens != persisted || !reflect.DeepEqual(bill.Total, bill.Unlinked) ||
			bill.Branches == nil || len(bill.Branches) != wantBranches ||
			bill.Health.Tokens != 136 || bill.Health.OccupiedSlots != 1 {
			t.Fatalf("%s historical project: %+v, want ordinary tokens %+v and one occupied slot", mode, bill, persisted)
		}
	}
	outsider := f.User(t, "Billing outsider", "development-bill-outsider@example.test")
	token, err := generateTestJWT(outsider, "development-bill-outsider@example.test", "Billing outsider")
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range []struct{ method, path, body string }{
		{http.MethodGet, path, ""},
		{http.MethodPut, base, `{"mode":"research"}`},
	} {
		req, err := http.NewRequestWithContext(t.Context(), route.method, testServer.URL+route.path, strings.NewReader(route.body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Workspace-ID", testWorkspaceID)
		resp, err := testServer.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusNotFound {
			t.Errorf("non-member %s %s = %d", route.method, route.path, resp.StatusCode)
		}
	}
}

func TestProjectTelemetryBillingKeepsFullWindowBeyondSwimlaneCap(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Large telemetry bill", testutil.Cols{"mode": "research"})
	issue := f.Issue(t, "Large telemetry task", testutil.Cols{"project_id": project})
	runtime := f.Runtime(t, "billing-cap-runtime")
	task := f.Task(t, f.Agent(t, "billing-cap-agent", runtime), testutil.Cols{
		"issue_id": issue, "status": "completed", "runtime_id": runtime,
	})
	now := time.Now().UTC().Truncate(time.Millisecond)
	start := now.Add(-time.Hour)
	t.Cleanup(func() {
		f.Exec(t, "DELETE FROM run_telemetry_spans WHERE project_id = $1", project)
	})
	// Derive the load from the raw swimlane limit. A separate billing query
	// must return every eligible token rather than the cap's partial subtotal.
	const spans = 20_001
	f.Exec(t, `
		INSERT INTO run_telemetry_spans
			(task_id, run_id, workspace_id, project_id, state_kind, started_at, ended_at, duration_ms,
			 input_tokens, output_tokens, cached_input_tokens, inference_tokens, token_source)
		SELECT $1, $1, $2, $3, 'generating', $4::timestamptz + n * interval '1ms',
		       $4::timestamptz + (n + 1) * interval '1ms', 1, 2, 3, 1, 3, 'provider'
		FROM generate_series(1, $5::integer) AS n`, task, testWorkspaceID, project, start, spans)
	boundary := now.Add(-24 * time.Hour)
	crossingEnd := boundary.Add(time.Minute)
	f.Insert(t, "run_telemetry_spans", testutil.Cols{
		"task_id": task, "run_id": task, "workspace_id": testWorkspaceID, "project_id": project, "state_kind": "generating",
		"started_at": boundary.Add(-time.Minute), "ended_at": crossingEnd, "duration_ms": 120_000,
		"input_tokens": 400, "output_tokens": 100, "token_source": "provider",
	})
	f.Insert(t, "run_telemetry_spans", testutil.Cols{
		"task_id": task, "run_id": task, "workspace_id": testWorkspaceID, "project_id": project, "state_kind": "generating",
		"started_at": now.Add(time.Minute), "input_tokens": 499, "output_tokens": 100, "token_source": "provider",
	})

	path := fmt.Sprintf("/api/projects/%s/telemetry/", project)
	var swimlane struct {
		Truncated bool `json:"truncated"`
	}
	telemetryGet(t, path+"swimlanes", testWorkspaceID, http.StatusOK, &swimlane)
	if !swimlane.Truncated {
		t.Fatal("fixture must exceed the raw swimlane response's row limit")
	}
	var bill replayBilling
	telemetryGet(t, path+"billing", testWorkspaceID, http.StatusOK, &bill)
	clippedMs := crossingEnd.Sub(bill.Since).Milliseconds()
	if diff := bill.Total.WallMs - spans - clippedMs; diff < -1 || diff > 1 ||
		bill.Total.WallMs != bill.Total.EffectiveMs || clippedMs <= 0 || clippedMs >= 60_000 {
		t.Errorf("window wall/effective time = %d/%d, expected %d ± 1ms", bill.Total.WallMs, bill.Total.EffectiveMs, spans+clippedMs)
	}
	if bill.Total.Tokens != (replayBillingCounts{2 * spans, 3 * spans, spans, 3 * spans}) ||
		bill.Health.Tokens != 6*spans || bill.Health.CacheHitRate == nil || *bill.Health.CacheHitRate != 1.0/3 {
		t.Errorf("bill includes wrong spans: %+v (health %+v)", bill.Total, bill.Health)
	}
	t.Logf("swimlane truncated; billing counted all %d eligible spans for %d tokens", spans, bill.Health.Tokens)
}
