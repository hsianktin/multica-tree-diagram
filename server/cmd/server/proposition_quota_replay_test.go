package main

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/daemon"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

const quotaReplayDaemon = "proposition-quota-replay"

func configureQuotaReplay(t *testing.T, pools any) {
	t.Helper()
	raw, err := json.Marshal(pools)
	if err != nil {
		t.Fatal(err)
	}
	config, err := service.ParseTaskQuotaPools(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	old := testAPIHandler.TaskService.QuotaPools
	testAPIHandler.TaskService.QuotaPools = config
	t.Cleanup(func() { testAPIHandler.TaskService.QuotaPools = old })
}

func replayPool(runtimeIDs ...string) map[string]any {
	return map[string]any{"slots": 1, "runtime_ids": runtimeIDs}
}

func replayDaemonClient() *daemon.Client {
	client := daemon.NewClient(testServer.URL)
	client.SetToken(testToken)
	return client
}

func replayNodeTask(t *testing.T, g *gateTree, agent, runtime, name, relation string) string {
	t.Helper()
	issue := g.f.Issue(t, name, testutil.Cols{"project_id": g.project, "assignee_id": agent, "assignee_type": "agent"})
	g.branchFor(name, "root", relation, issue)
	taskID := g.f.Task(t, agent, testutil.Cols{
		"runtime_id": runtime, "issue_id": issue, "context": testutil.Raw(`'{"proposition_node_run":true}'::jsonb`),
	})
	g.bind(name, taskID)
	return taskID
}

func finishQuotaSlot(t *testing.T, f *testutil.Fixture, id string) {
	t.Helper()
	// Model a provider completion without a real provider or a follow-up run.
	f.Exec(t, "UPDATE agent_task_queue SET status = 'completed', completed_at = clock_timestamp() WHERE id = $1", id)
}

func TestPropositionQuotaSaturatedReplay(t *testing.T) {
	g := newGateTree(t, "Saturated key pools")
	resume := testAPIHandler.PropositionFront.Pause()
	t.Cleanup(resume)
	ctx := t.Context()
	f := g.f
	client := replayDaemonClient()
	rtA := f.Runtime(t, "Key A", testutil.Cols{"daemon_id": quotaReplayDaemon, "provider": "key-a-runtime"})
	rtB := f.Runtime(t, "Key B", testutil.Cols{"daemon_id": quotaReplayDaemon, "provider": "key-b-runtime"})
	// Another binding for Key A preserves the same slot limit across runtimes.
	rtA2 := f.Runtime(t, "Key A replica", testutil.Cols{"daemon_id": quotaReplayDaemon, "provider": "key-a-replica-runtime"})
	rtExcluded := f.Runtime(t, "Excluded", testutil.Cols{"daemon_id": "another-machine"})
	configureQuotaReplay(t, map[string]any{"key-a": replayPool(rtA, rtA2), "key-b": replayPool(rtB)})
	runtimeIDs := []string{rtA, rtB, rtA2, rtExcluded}
	type replayCandidate struct {
		critical bool
		runtime  string
	}
	candidates := make(map[string]replayCandidate)
	ids := []pgtype.UUID{}
	var holders []string
	for _, rt := range []string{rtA, rtB} {
		agent := f.Agent(t, "Comparable branches "+rt, rt, testutil.Cols{"max_concurrent_tasks": 4})
		for j := range 12 {
			for _, critical := range []bool{false, true} {
				name := fmt.Sprintf("%s/%02d/%t", rt, j, critical)
				relation := "OR"
				if critical {
					relation = "AND"
				}
				task := replayNodeTask(t, g, agent, rt, name, relation)
				f.Exec(t, "UPDATE proposition_nodes SET is_active_front = true, is_critical = $2 WHERE id = $1", g.ids[name], critical)
				candidates[task] = replayCandidate{critical, rt}
				ids = append(ids, toPgUUID(t, task))
			}
		}
		holderRuntime := rt
		if rt == rtA {
			holderRuntime = rtA2
		}
		holderAgent := f.Agent(t, "Occupying provider slot "+holderRuntime, holderRuntime)
		holders = append(holders, f.Task(t, holderAgent, testutil.Cols{
			"runtime_id": holderRuntime, "status": "running", "started_at": testutil.Raw("now()"),
		}))
	}
	excludedAgent := f.Agent(t, "Excluded agent", rtExcluded)
	excluded := replayNodeTask(t, g, excludedAgent, rtExcluded, "Excluded branch", "AND")
	f.Exec(t, "UPDATE proposition_nodes SET is_critical = true WHERE id = $1", g.ids["Excluded branch"])
	f.Exec(t, "UPDATE agent_task_queue SET created_at = statement_timestamp() WHERE id = ANY($1)", ids)

	claim := func() []*daemon.Task {
		t.Helper()
		tasks, err := client.ClaimTasks(ctx, quotaReplayDaemon, runtimeIDs, 10)
		if err != nil {
			t.Fatal(err)
		}
		return tasks
	}
	if tasks := claim(); len(tasks) != 0 {
		t.Fatalf("both pools saturated: received %v", tasks)
	}

	var criticalWait, ordinaryWait []float64
	// Keep both slots occupied for the same service time, then settle and
	// compete for both again. The server's actual claim timestamps supply the
	// two endpoints that ISS-13 uses for queue_key before daemon preparation.
	for wave := range 24 {
		time.Sleep(25 * time.Millisecond)
		for _, holder := range holders {
			finishQuotaSlot(t, f, holder)
		}
		holders = holders[:0]
		tasks := claim()
		if len(tasks) != 2 || tasks[0].RuntimeID == tasks[1].RuntimeID {
			t.Fatalf("wave %d: wanted one claim per key pool, got %v", wave, tasks)
		}
		for _, task := range tasks {
			candidate, ok := candidates[task.ID]
			if !ok || candidate.runtime != task.RuntimeID {
				t.Fatalf("wave %d: unexpected claim %s on %s", wave, task.ID, task.RuntimeID)
			}
			delete(candidates, task.ID)
			created, createErr := time.Parse(time.RFC3339Nano, task.CreatedAt)
			dispatched, dispatchErr := time.Parse(time.RFC3339Nano, task.DispatchedAt)
			spans := daemon.HandoffWait(created, dispatched, 0)
			if createErr != nil || dispatchErr != nil || len(spans) != 1 || spans[0].StateKind != "queue_key" {
				t.Fatalf("invalid handoff for %s: %s -> %s; spans %v", task.ID, task.CreatedAt, task.DispatchedAt, spans)
			}
			wait := float64(spans[0].EndedAt.Sub(spans[0].StartedAt)) / float64(time.Millisecond)
			if candidate.critical {
				criticalWait = append(criticalWait, wait)
			} else {
				ordinaryWait = append(ordinaryWait, wait)
			}
			holders = append(holders, task.ID)
		}
	}
	if len(candidates) != 0 || len(ordinaryWait) != 24 || len(criticalWait) != 24 {
		t.Fatalf("incomplete replay: %d ordinary, %d critical, %d remaining", len(ordinaryWait), len(criticalWait), len(candidates))
	}
	if got, _ := taskState(t, excluded); got != "queued" {
		t.Fatalf("excluded runtime task is %q, want queued", got)
	}
	criticalMean, criticalSD := replayWaitStats(criticalWait)
	ordinaryMean, ordinarySD := replayWaitStats(ordinaryWait)
	t.Logf("queue_key critical n=%d mean=%.1f ms SD=%.1f ms, ordinary n=%d mean=%.1f ms SD=%.1f ms",
		len(criticalWait), criticalMean, criticalSD, len(ordinaryWait), ordinaryMean, ordinarySD)
	if criticalMean > .75*ordinaryMean {
		t.Fatalf("critical mean %.1f ms exceeds 75%% of ordinary mean %.1f ms", criticalMean, ordinaryMean)
	}
}

func replayWaitStats(samples []float64) (mean, sd float64) {
	for _, sample := range samples {
		mean += sample
	}
	mean /= float64(len(samples))
	for _, sample := range samples {
		sd += (sample - mean) * (sample - mean)
	}
	return mean, math.Sqrt(sd / float64(len(samples)-1))
}

func TestPropositionQuotaPriorityAgeAndCooldown(t *testing.T) {
	g := newGateTree(t, "Priority and cooldown")
	resume := testAPIHandler.PropositionFront.Pause()
	t.Cleanup(resume)
	f := g.f
	client := replayDaemonClient()
	rtA := g.runtime
	rtB := f.Runtime(t, "Independent key")
	agentB := f.Agent(t, "Independent key agent", rtB)
	configureQuotaReplay(t, map[string]any{"key-a": replayPool(rtA), "key-b": replayPool(rtB)})
	side := replayNodeTask(t, g, g.agent, rtA, "Side", "OR")
	front := replayNodeTask(t, g, g.agent, rtA, "Front", "OR")
	refutation := replayNodeTask(t, g, g.agent, rtA, "Refutation", "REFUTATION")
	critical := replayNodeTask(t, g, g.agent, rtA, "Critical", "AND")
	aged := replayNodeTask(t, g, g.agent, rtA, "Aged ordinary", "OR")
	manual := replayNodeTask(t, g, g.agent, rtA, "Human priority", "OR")
	independent := replayNodeTask(t, g, agentB, rtB, "Other pool", "OR")
	f.Exec(t, "UPDATE proposition_nodes SET is_active_front = true WHERE id IN ($1, $2, $3)",
		g.ids["Front"], g.ids["Refutation"], g.ids["Critical"])
	f.Exec(t, "UPDATE proposition_nodes SET is_critical = true WHERE id = $1", g.ids["Critical"])
	f.Exec(t, "UPDATE agent_task_queue SET created_at = now() - interval '3 minutes' WHERE id = $1", aged)
	f.Exec(t, "UPDATE agent_task_queue SET priority = 5 WHERE id = $1", manual)
	failed := f.Task(t, g.agent, testutil.Cols{
		"runtime_id": rtA, "status": "failed", "failure_reason": string(taskfailure.ReasonAgentProviderCapacityOrRateLimit),
		"error": "HTTP 429: retry-after 60 seconds", "completed_at": testutil.Raw("now()"),
	})
	tasks, err := client.ClaimTasks(t.Context(), quotaReplayDaemon, []string{rtA, rtB}, 4)
	if err != nil || len(tasks) != 1 || tasks[0].ID != independent {
		t.Fatalf("429 should only hold key A, got %v, %v", tasks, err)
	}
	f.Exec(t, "UPDATE agent_task_queue SET completed_at = now() - interval '3 minutes' WHERE id = $1", failed)
	for _, want := range []string{manual, aged, critical, refutation, front, side} {
		task, err := client.ClaimTask(t.Context(), rtA)
		if err != nil || task == nil || task.ID != want {
			t.Fatalf("singular claim wanted %s, got %+v, %v", want, task, err)
		}
		finishQuotaSlot(t, f, task.ID)
	}
}

func TestPropositionStalledFollowUp(t *testing.T) {
	g := newGateTree(t, "Stalled follow-up")
	g.conclude("root", "proved", 200)
	managerIssue := g.backingIssue("Main Agent")
	g.f.Exec(t, "UPDATE project SET manager_agent_id = $1, manager_issue_id = $2 WHERE id = $3", g.agent, managerIssue, g.project)
	task := replayNodeTask(t, g, g.agent, g.runtime, "Follow-up", "SUBSET")
	g.f.Exec(t, "UPDATE agent_task_queue SET created_at = now() - interval '31 minutes' WHERE id = $1", task)
	if err := testAPIHandler.TaskService.ProposeStalledPropositionPrunes(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if g.f.Count(t, "SELECT count(*) FROM node_messages WHERE project_id=$1 AND tag=$2", g.project, "prune_proposal:"+task) != 1 {
		t.Fatal("missing stalled follow-up advisory")
	}
	g.expect(map[string]string{"root": "proved", "Follow-up": "running"})
}

func TestPropositionStalledPruneProposalRetries(t *testing.T) {
	g := newGateTree(t, "Stalled proposal")
	f := g.f
	managerIssue := g.backingIssue("Main Agent")
	managerTask := f.Task(t, g.agent, testutil.Cols{
		"runtime_id": g.runtime, "issue_id": managerIssue, "status": "running",
		"started_at": testutil.Raw("now()"), "dispatched_at": testutil.Raw("now()"),
	})
	f.Exec(t, "UPDATE project SET manager_agent_id = $1, manager_issue_id = $2 WHERE id = $3", g.agent, managerIssue, g.project)
	stalled := replayNodeTask(t, g, g.agent, g.runtime, "Stalled", "AND")
	recent := replayNodeTask(t, g, g.agent, g.runtime, "Recently eligible retry", "AND")
	heavy := replayNodeTask(t, g, g.agent, g.runtime, "High usage", "AND")
	below := replayNodeTask(t, g, g.agent, g.runtime, "Below token threshold", "AND")
	f.Exec(t, "UPDATE agent_task_queue SET created_at = now() - interval '31 minutes' WHERE id IN ($1, $2, $3, $4)", stalled, recent, heavy, below)
	f.Exec(t, "UPDATE agent_task_queue SET fire_at = now() - interval '1 minute' WHERE id = $1", recent)
	f.Exec(t, "UPDATE agent_task_queue SET status = 'running', started_at = created_at, dispatched_at = created_at WHERE id IN ($1, $2)", heavy, below)
	f.Insert(t, "run_telemetry_spans", testutil.Cols{
		"task_id": heavy, "run_id": heavy, "workspace_id": testWorkspaceID, "project_id": g.project, "node_id": g.ids["High usage"],
		"token_source": "provider_turn", "input_tokens": 20_000, "cached_input_tokens": 90_000, "output_tokens": 1_000,
		"state_kind": "generating",
		"started_at": testutil.Raw("now() - interval '5 minutes'"), "ended_at": testutil.Raw("now() - interval '4 minutes'"),
	})
	f.Insert(t, "run_telemetry_spans", testutil.Cols{
		"task_id": below, "run_id": below, "workspace_id": testWorkspaceID, "project_id": g.project, "node_id": g.ids["Below token threshold"],
		"token_source": "provider_turn", "input_tokens": 20_000, "cached_input_tokens": 78_999, "output_tokens": 1_000,
		"state_kind": "generating",
		"started_at": testutil.Raw("now() - interval '5 minutes'"), "ended_at": testutil.Raw("now() - interval '4 minutes'"),
	})
	// A second count from non-provider telemetry must not move the control over the threshold.
	f.Insert(t, "run_telemetry_spans", testutil.Cols{
		"task_id": below, "run_id": below, "workspace_id": testWorkspaceID, "project_id": g.project, "node_id": g.ids["Below token threshold"],
		"input_tokens": 120_000, "state_kind": "generating",
		"started_at": testutil.Raw("now() - interval '4 minutes'"), "ended_at": testutil.Raw("now() - interval '3 minutes'"),
	})
	offlineRuntime := f.Runtime(t, "Offline runtime", testutil.Cols{"status": "offline"})
	offlineAgent := f.Agent(t, "Offline agent", offlineRuntime)
	offline := replayNodeTask(t, g, offlineAgent, offlineRuntime, "Offline", "AND")
	f.Exec(t, "UPDATE agent_task_queue SET created_at = now() - interval '31 minutes' WHERE id = $1", offline)

	g.branch("Stale ancestor", "root", "AND")
	hiddenIssue := g.backingIssue("Below stale ancestor")
	g.branchFor("Below stale ancestor", "Stale ancestor", "AND", hiddenIssue)
	hidden := f.Task(t, g.agent, testutil.Cols{
		"runtime_id": g.runtime, "issue_id": hiddenIssue, "created_at": testutil.Raw("now() - interval '31 minutes'"),
	})
	g.bind("Below stale ancestor", hidden)
	f.Exec(t, "UPDATE proposition_nodes SET status = 'stale' WHERE id = $1", g.ids["Stale ancestor"])

	now := time.Now()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if err := testAPIHandler.TaskService.ProposeStalledPropositionPrunes(t.Context(), now); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if err := testAPIHandler.TaskService.ProposeStalledPropositionPrunes(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	var messages []db.NodeMessage
	propositionRequest(t, "GET", g.base+"/messages", testWorkspaceID, "", 200, &messages)
	var proposed []string
	for _, message := range messages {
		if message.Role != "system" || !strings.HasPrefix(message.Tag, "prune_proposal:") || message.NodeID.Valid ||
			!strings.Contains(message.Content, "ask a human to confirm") {
			t.Fatalf("unexpected proposal: %+v", message)
		}
		proposed = append(proposed, message.SourceNodeID.String())
	}
	want := []string{g.ids["Stalled"], g.ids["High usage"]}
	slices.Sort(want)
	slices.Sort(proposed)
	if !slices.Equal(want, proposed) {
		t.Fatalf("expected exactly one advisory per stalled branch: got %v, want %v", proposed, want)
	}
	inputs, err := replayDaemonClient().ListTaskInterventions(t.Context(), managerTask)
	if err != nil || len(inputs) != 2 {
		t.Fatalf("Main Agent live interventions = %+v, want 2: %v", inputs, err)
	}
	for i, input := range inputs {
		if input.Kind != "input" || input.ActorType != "system" || input.Content != messages[i].Content {
			t.Fatalf("proposal %d reached the live endpoint as %+v, want system input with content %q", i, input, messages[i].Content)
		}
	}
	// With no current Main Agent run, the durable proposals remain in the
	// next run's startup conversation for the same project.
	finishQuotaSlot(t, f, managerTask)
	nextManager := f.Task(t, g.agent, testutil.Cols{"runtime_id": g.runtime, "issue_id": managerIssue})
	_, history, err := testAPIHandler.TaskService.PropositionHistory(t.Context(),
		db.AgentTaskQueue{ID: toPgUUID(t, nextManager), AgentID: toPgUUID(t, g.agent)}, 1)
	if err != nil || len(history) != 2 {
		t.Fatalf("Main Agent history = %v, %v", history, err)
	}
	var branchInputs int
	if err := testPool.QueryRow(t.Context(), "SELECT count(*) FROM task_intervention WHERE task_id IN ($1, $2)",
		stalled, heavy).Scan(&branchInputs); err != nil || branchInputs != 0 {
		t.Fatalf("branch runs received %d inputs, want 0: %v", branchInputs, err)
	}
	g.expect(map[string]string{"Stalled": "running", "Recently eligible retry": "running", "High usage": "running", "Below token threshold": "running", "Offline": "running"})
	for id, want := range map[string]string{stalled: "queued", recent: "queued", heavy: "running", below: "running", offline: "queued", hidden: "queued"} {
		if status, _ := taskState(t, id); status != want {
			t.Fatalf("proposal changed task %s to %s, want %s", id, status, want)
		}
	}
}

func TestPropositionQuotaSharedSlotConcurrentClaims(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	rtA := f.Runtime(t, "Shared slot runtime A")
	rtB := f.Runtime(t, "Shared slot runtime B")
	configureQuotaReplay(t, map[string]any{"shared-credential": replayPool(rtA, rtB)})
	for _, rt := range []string{rtA, rtB} {
		agent := f.Agent(t, "Independent agent "+rt, rt)
		f.Task(t, agent, testutil.Cols{"runtime_id": rt, "issue_id": f.Issue(t, "Shared credential queue")})
	}
	client := replayDaemonClient()
	var wg sync.WaitGroup
	start := make(chan struct{})
	claims := make(chan string, 2)
	for _, rt := range []string{rtA, rtB} {
		wg.Go(func() {
			<-start
			task, err := client.ClaimTask(t.Context(), rt)
			if err != nil {
				t.Error(err)
			} else if task != nil {
				claims <- task.ID
			}
		})
	}
	close(start)
	wg.Wait()
	close(claims)
	if len(claims) != 1 {
		t.Fatalf("concurrent claims = %d, want 1 across both runtimes", len(claims))
	}
	finishQuotaSlot(t, f, <-claims)
	tasks, err := client.ClaimTasks(t.Context(), quotaReplayDaemon, []string{rtA, rtB}, 2)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("remaining task should claim after the slot releases: %v, %v", tasks, err)
	}
}

func TestPropositionQuotaUsesComputedCriticalPath(t *testing.T) {
	g := newGateTree(t, "Computed critical path")
	fast := replayNodeTask(t, g, g.agent, g.runtime, "Fast", "AND")
	slow := replayNodeTask(t, g, g.agent, g.runtime, "Slow", "AND")
	g.f.Exec(t, "UPDATE proposition_nodes SET progress_done = 7, progress_total = 10 WHERE id = $1", g.ids["Fast"])
	g.f.Exec(t, "UPDATE agent_task_queue SET created_at = now() - interval '1 second' WHERE id = $1", fast)
	if err := testAPIHandler.PropositionFront.Recompute(t.Context(), testWorkspaceID, g.project); err != nil {
		t.Fatal(err)
	}
	task, err := replayDaemonClient().ClaimTask(t.Context(), g.runtime)
	if err != nil || task == nil || task.ID != slow {
		t.Fatalf("wanted computed AND slow branch %s before older branch %s: %+v, %v", slow, fast, task, err)
	}
}

func TestReviewPropositionSharedQuotaPrioritizesAcrossDaemons(t *testing.T) {
	for _, transport := range []string{"batch", "singular"} {
		t.Run(transport, func(t *testing.T) {
			for _, scenario := range []string{
				"ordinary-polls-first", "critical-polls-first", "spare-slot",
				"offline", "stale-heartbeat", "expired-poll", "compute-only",
				"private-owner-mismatch", "rebound", "agent-at-capacity", "serialized-issue",
			} {
				t.Run(scenario, func(t *testing.T) {
					replayCrossDaemonQuotaPriority(t, transport, scenario)
				})
			}
		})
	}
}

func replayCrossDaemonQuotaPriority(t *testing.T, transport, scenario string) {
	t.Helper()
	g := newGateTree(t, "Shared credential across daemons")
	resume := testAPIHandler.PropositionFront.Pause()
	t.Cleanup(resume)
	f := g.f
	daemonA, daemonB := g.project+"-a", g.project+"-b"
	rtA := f.Runtime(t, "Ordinary runtime", testutil.Cols{"daemon_id": daemonA})
	rtB := f.Runtime(t, "Critical runtime", testutil.Cols{"daemon_id": daemonB})
	slots := 1
	if scenario == "spare-slot" {
		slots = 2
	}
	configureQuotaReplay(t, map[string]any{
		"shared-key": map[string]any{"slots": slots, "runtime_ids": []string{rtA, rtB}},
	})
	clientA := quotaReplayMachineClient(t, f, daemonA)
	clientB := quotaReplayMachineClient(t, f, daemonB)
	agentA := f.Agent(t, "Ordinary agent", rtA)
	agentB := f.Agent(t, "Critical agent", rtB)
	ordinary := replayNodeTask(t, g, agentA, rtA, "Ordinary", "OR")
	critical := replayNodeTask(t, g, agentB, rtB, "Critical", "AND")
	f.Exec(t, "UPDATE proposition_nodes SET is_active_front = true WHERE id IN ($1, $2)", g.ids["Ordinary"], g.ids["Critical"])
	f.Exec(t, "UPDATE proposition_nodes SET is_critical = true WHERE id = $1", g.ids["Critical"])
	f.Exec(t, "UPDATE agent_task_queue SET created_at = statement_timestamp() WHERE id IN ($1, $2)", ordinary, critical)
	holders := make([]string, 0, slots)
	for range slots {
		holders = append(holders, f.Task(t, agentB, testutil.Cols{
			"runtime_id": rtB, "status": "running", "started_at": testutil.Raw("now()"),
		}))
	}

	poll := func(client *daemon.Client, daemonID, runtimeID, wantID string) {
		t.Helper()
		var tasks []*daemon.Task
		if transport == "singular" {
			task, err := client.ClaimTask(t.Context(), runtimeID)
			if err != nil {
				t.Fatal(err)
			}
			if task != nil {
				tasks = append(tasks, task)
			}
		} else {
			// Include the other daemon's runtime to exercise server-side ownership.
			var err error
			tasks, err = client.ClaimTasks(t.Context(), daemonID, []string{rtA, rtB}, 1)
			if err != nil {
				t.Fatal(err)
			}
		}
		if wantID == "" {
			if len(tasks) != 0 {
				t.Fatalf("daemon %s claimed %s on %s while it should wait", daemonID, tasks[0].ID, tasks[0].RuntimeID)
			}
		} else if len(tasks) != 1 || tasks[0].ID != wantID || tasks[0].RuntimeID != runtimeID {
			t.Fatalf("daemon %s wanted task %s on %s, got %+v", daemonID, wantID, runtimeID, tasks)
		}
	}

	poll(clientA, daemonA, rtA, "")
	poll(clientB, daemonB, rtB, "")
	// Release all simulated provider slots before the two daemons compete.
	for _, holder := range holders {
		finishQuotaSlot(t, f, holder)
	}
	if transport == "singular" {
		if _, err := clientA.ClaimTask(t.Context(), rtB); err == nil || !strings.Contains(err.Error(), "returned 404:") {
			t.Fatalf("machine token from daemon A should get 404 for daemon B's runtime, got %v", err)
		}
	}

	if scenario == "ordinary-polls-first" || scenario == "critical-polls-first" {
		if scenario == "ordinary-polls-first" {
			poll(clientA, daemonA, rtA, "")
		}
		poll(clientB, daemonB, rtB, critical)
		poll(clientA, daemonA, rtA, "")
		finishQuotaSlot(t, f, critical)
		poll(clientA, daemonA, rtA, ordinary)
		return
	}
	if scenario == "spare-slot" {
		poll(clientA, daemonA, rtA, ordinary)
		poll(clientB, daemonB, rtB, critical)
		return
	}

	var restore func()
	switch scenario {
	case "offline":
		f.Exec(t, "UPDATE agent_runtime SET status = 'offline' WHERE id = $1", rtB)
		restore = func() { f.Exec(t, "UPDATE agent_runtime SET status = 'online' WHERE id = $1", rtB) }
	case "stale-heartbeat":
		f.Exec(t, "UPDATE agent_runtime SET last_seen_at = now() - interval '5 minutes' WHERE id = $1", rtB)
		restore = func() { f.Exec(t, "UPDATE agent_runtime SET last_seen_at = now() WHERE id = $1", rtB) }
	case "expired-poll":
		f.Exec(t, "UPDATE agent_runtime SET last_quota_claim_poll_at = now() - interval '5 minutes' WHERE id = $1", rtB)
		restore = func() {} // The next positive poll renews the lease.
	case "compute-only":
		report := func(computeOnly bool) {
			body := fmt.Sprintf(`{"workspace_id":%q,"daemon_id":%q,"compute_only":%t}`, testWorkspaceID, daemonB, computeOnly)
			propositionRequest(t, "POST", "/api/daemon/compute/report", testWorkspaceID, body, 200, nil)
		}
		report(true)
		restore = func() { report(false) }
	case "private-owner-mismatch":
		otherOwner := f.User(t, "Other runtime owner", g.project+"@example.test")
		f.Exec(t, "UPDATE agent_runtime SET owner_id = $2 WHERE id = $1", rtB, otherOwner)
		restore = func() { f.Exec(t, "UPDATE agent_runtime SET owner_id = $2 WHERE id = $1", rtB, testUserID) }
		t.Cleanup(restore)
	case "rebound":
		f.Exec(t, "UPDATE agent SET runtime_id = $2 WHERE id = $1", agentB, g.runtime)
		restore = func() { f.Exec(t, "UPDATE agent SET runtime_id = $2 WHERE id = $1", agentB, rtB) }
	case "agent-at-capacity", "serialized-issue":
		fields := testutil.Cols{"runtime_id": g.runtime, "status": "running", "started_at": testutil.Raw("now()")}
		if scenario == "serialized-issue" {
			var issueID string
			f.QueryRow(t, "SELECT issue_id FROM agent_task_queue WHERE id = $1", critical).Scan(&issueID)
			fields["issue_id"] = issueID
			f.Exec(t, "UPDATE agent SET max_concurrent_tasks = 2 WHERE id = $1", agentB)
		}
		active := f.Task(t, agentB, fields)
		restore = func() { finishQuotaSlot(t, f, active) }
	default:
		t.Fatalf("unknown scenario %q", scenario)
	}

	poll(clientA, daemonA, rtA, ordinary)
	if state, _ := taskState(t, critical); state != "queued" {
		t.Fatalf("higher-ranked task on ineligible runtime changed to %q", state)
	}
	finishQuotaSlot(t, f, ordinary)
	restore()
	poll(clientB, daemonB, rtB, critical)
}

func quotaReplayMachineClient(t *testing.T, f *testutil.Fixture, daemonID string) *daemon.Client {
	t.Helper()
	token, err := auth.GenerateDaemonToken()
	if err != nil {
		t.Fatal(err)
	}
	f.Insert(t, "daemon_token", testutil.Cols{
		"token_hash": auth.HashToken(token), "workspace_id": testWorkspaceID,
		"daemon_id": daemonID, "expires_at": testutil.Raw("now() + interval '5 minutes'"),
	})
	client := daemon.NewClient(testServer.URL)
	client.SetToken(token)
	return client
}

func TestReviewPropositionSharedQuotaUsesSpareSlotWhenPeerIsFull(t *testing.T) {
	for _, transport := range []string{"batch", "singular", "batch-with-local-capacity", "singular-reclaim"} {
		t.Run(transport, func(t *testing.T) {
			g := newGateTree(t, "Shared quota with full peer")
			resume := testAPIHandler.PropositionFront.Pause()
			t.Cleanup(resume)
			f := g.f
			daemonA, daemonB := g.project+"-a", g.project+"-b"
			rtA := f.Runtime(t, "Ordinary runtime", testutil.Cols{"daemon_id": daemonA})
			rtB := f.Runtime(t, "Critical runtime", testutil.Cols{"daemon_id": daemonB})
			configureQuotaReplay(t, map[string]any{
				"shared-key": map[string]any{"slots": 2, "runtime_ids": []string{rtA, rtB}},
			})
			clientA := quotaReplayMachineClient(t, f, daemonA)
			clientB := quotaReplayMachineClient(t, f, daemonB)
			agentA := f.Agent(t, "Ordinary agent", rtA)
			agentB := f.Agent(t, "Critical agent", rtB, testutil.Cols{"max_concurrent_tasks": 2})
			ordinary := replayNodeTask(t, g, agentA, rtA, "Ordinary", "OR")
			critical := replayNodeTask(t, g, agentB, rtB, "Critical first", "AND")
			queued := replayNodeTask(t, g, agentB, rtB, "Critical second", "AND")
			f.Exec(t, "UPDATE proposition_nodes SET is_active_front = true WHERE id IN ($1, $2, $3)", g.ids["Ordinary"], g.ids["Critical first"], g.ids["Critical second"])
			f.Exec(t, "UPDATE proposition_nodes SET is_critical = true WHERE id IN ($1, $2)", g.ids["Critical first"], g.ids["Critical second"])
			f.Exec(t, "UPDATE agent_task_queue SET created_at = statement_timestamp() - interval '1 second' WHERE id = $1", critical)
			if transport == "singular-reclaim" {
				f.Exec(t, `UPDATE agent_task_queue SET status = 'dispatched',
					dispatched_at = now() - interval '5 minutes' WHERE id = $1`, critical)
			}

			poll := func(client *daemon.Client, machine, runtimeID string) *daemon.Task {
				t.Helper()
				if strings.HasPrefix(transport, "singular") {
					task, err := client.ClaimTask(t.Context(), runtimeID)
					if err != nil {
						t.Fatal(err)
					}
					return task
				}
				maxTasks := 1
				if transport == "batch-with-local-capacity" && machine == daemonB {
					maxTasks = 2
				}
				tasks, err := client.ClaimTasks(t.Context(), machine, []string{runtimeID}, maxTasks)
				if err != nil {
					t.Fatal(err)
				}
				if len(tasks) == 0 {
					return nil
				}
				if len(tasks) != 1 {
					t.Fatalf("daemon %s got %d tasks, want at most one", machine, len(tasks))
				}
				return tasks[0]
			}

			// A one-task response exhausts the critical host's advertised
			// capacity unless it asked for a second slot.
			got := poll(clientB, daemonB, rtB)
			if got == nil || got.ID != critical {
				t.Fatalf("critical daemon wanted task %s, got %+v", critical, got)
			}
			if state, _ := taskState(t, queued); state != "queued" {
				t.Fatalf("second critical task state = %q, want queued", state)
			}

			got = poll(clientA, daemonA, rtA)
			if transport == "batch-with-local-capacity" {
				// The batch picked one task for this agent and still has
				// capacity for the second critical task on its next poll.
				if got != nil {
					t.Fatalf("ordinary daemon used the slot remaining for critical work: %+v", got)
				}
				if got := poll(clientB, daemonB, rtB); got == nil || got.ID != queued {
					t.Fatalf("critical daemon wanted %s on its spare local slot, got %+v", queued, got)
				}
				finishQuotaSlot(t, f, critical)
				if got := poll(clientA, daemonA, rtA); got == nil || got.ID != ordinary {
					t.Fatalf("ordinary daemon wanted %s when the provider reopened, got %+v", ordinary, got)
				}
				return
			}
			if got == nil {
				// Control: leaving the critical run in flight and advancing
				// only the poll lease should make the spare slot visible.
				f.Exec(t, "UPDATE agent_runtime SET last_quota_claim_poll_at = now() - interval '66 seconds' WHERE id = $1", rtB)
				afterExpiry := poll(clientA, daemonA, rtA)
				if afterExpiry == nil || afterExpiry.ID != ordinary {
					t.Fatalf("wanted the ordinary task after peer lease expiry, got %+v", afterExpiry)
				}
				t.Fatal("ordinary task could claim the free provider slot only after the full daemon's poll lease expired")
			}
			if got.ID != ordinary {
				t.Fatalf("ordinary daemon wanted task %s, got %+v", ordinary, got)
			}
			finishQuotaSlot(t, f, critical)
			if got := poll(clientB, daemonB, rtB); got == nil || got.ID != queued {
				t.Fatalf("critical daemon wanted %s after regaining local capacity, got %+v", queued, got)
			}
			if state, _ := taskState(t, ordinary); state != "dispatched" {
				t.Fatalf("ordinary task state = %q while the second critical task starts, want dispatched", state)
			}
		})
	}
}

func TestReviewPropositionSharedQuotaUsesOneBudgetAcrossBindings(t *testing.T) {
	for _, firstDelivery := range []string{"shared-pool", "other-pool", "reclaim"} {
		t.Run(firstDelivery, func(t *testing.T) {
			g := newGateTree(t, "Shared machine capacity")
			t.Cleanup(testAPIHandler.PropositionFront.Pause())
			f := g.f
			daemonA, daemonB := g.project+"-a", g.project+"-b"
			rtA := f.Runtime(t, "Ordinary runtime", testutil.Cols{"daemon_id": daemonA})
			rtB := f.Runtime(t, "Critical runtime", testutil.Cols{"daemon_id": daemonB, "provider": "critical"})
			rtB2 := f.Runtime(t, "Second binding", testutil.Cols{"daemon_id": daemonB, "provider": "other"})
			agentA := f.Agent(t, "Ordinary agent", rtA)
			agentB := f.Agent(t, "Critical agent", rtB)
			agentB2 := f.Agent(t, "Second agent", rtB2)
			ordinary := replayNodeTask(t, g, agentA, rtA, "Ordinary", "OR")
			critical := replayNodeTask(t, g, agentB, rtB, "Critical first in shared pool", "AND")
			sibling := replayNodeTask(t, g, agentB2, rtB2, "Second binding's task", "AND")
			f.Exec(t, "UPDATE proposition_nodes SET is_critical = true WHERE id IN ($1, $2)",
				g.ids["Critical first in shared pool"], g.ids["Second binding's task"])
			clientA := quotaReplayMachineClient(t, f, daemonA)
			clientB := quotaReplayMachineClient(t, f, daemonB)
			pollB := func(want string) {
				t.Helper()
				tasks, err := clientB.ClaimTasks(t.Context(), daemonB, []string{rtB, rtB2}, 1)
				if err != nil {
					t.Fatal(err)
				}
				if want == "" && len(tasks) == 0 {
					return
				}
				if len(tasks) != 1 || tasks[0].ID != want {
					t.Fatalf("critical daemon wanted task %q, got %+v", want, tasks)
				}
			}
			pollA := func() {
				t.Helper()
				task, err := clientA.ClaimTask(t.Context(), rtA)
				if err != nil || task == nil || task.ID != ordinary {
					t.Fatalf("ordinary daemon wanted spare slot for %s, got %+v (err %v)", ordinary, task, err)
				}
			}

			if firstDelivery == "shared-pool" {
				configureQuotaReplay(t, map[string]any{
					"shared-key": map[string]any{"slots": 2, "runtime_ids": []string{rtA, rtB, rtB2}},
				})
				holders := []string{
					f.Task(t, agentB, testutil.Cols{"runtime_id": rtB, "status": "running"}),
					f.Task(t, agentB2, testutil.Cols{"runtime_id": rtB2, "status": "running"}),
				}
				pollB("")
				for _, holder := range holders {
					finishQuotaSlot(t, f, holder)
				}
				// Both critical tasks are eligible, but B can use only one
				// of the two free provider slots in its current poll.
				pollA()
				pollB(critical)
				finishQuotaSlot(t, f, critical)
				pollB(sibling)
				return
			}

			configureQuotaReplay(t, map[string]any{
				"shared-key": replayPool(rtA, rtB),
				"other-key":  replayPool(rtB2),
			})
			if firstDelivery == "reclaim" {
				f.Exec(t, `UPDATE agent_task_queue
					SET status = 'dispatched', dispatched_at = now() - interval '5 minutes'
					WHERE id = $1`, sibling)
			} else {
				f.Exec(t, "UPDATE agent_task_queue SET priority = priority + 1 WHERE id = $1", sibling)
			}
			// Delivery on a runtime outside this pool still spends B's
			// only local slot across the entire batch.
			pollB(sibling)
			pollA()
			finishQuotaSlot(t, f, sibling)
			pollB("")
			finishQuotaSlot(t, f, ordinary)
			pollB(critical)
		})
	}
}
