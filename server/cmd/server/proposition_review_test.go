package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/daemon"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestPropositionReviewRetrySurvivesOrdinaryRerun(t *testing.T) {
	for _, tc := range []struct {
		name            string
		rerunBeforeFail bool
		recoverOrphans  bool
	}{
		{name: "rerun while node is running", rerunBeforeFail: true},
		{name: "rerun before daemon recovery", rerunBeforeFail: true, recoverOrphans: true},
		{name: "rerun during retry backoff"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reviewRerun(t, tc.rerunBeforeFail, tc.recoverOrphans)
		})
	}
}

func reviewRerun(t *testing.T, rerunBeforeFail, recoverOrphans bool) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Review node retry", testutil.Cols{"mode": "research"})
	cleanupPropositionProject(t, project)
	runtimeID := f.Runtime(t, "Review runtime")
	agent := f.Agent(t, "Review agent", runtimeID)
	issue := f.Issue(t, "Review backing issue", testutil.Cols{"project_id": project, "assignee_id": agent, "assignee_type": "agent"})
	call := func(path, body string, want int, out any) {
		t.Helper()
		propositionRequest(t, "POST", "/api/"+path, testWorkspaceID, body, want, out)
	}
	var node propositionNodeWrite
	call("projects/"+project+"/nodes", fmt.Sprintf(`{"title":"Scoped","issue_id":%q}`, issue), 201, &node)
	nodeID := node.Node.ID.String()
	var launch struct {
		ID string `json:"task_id"`
	}
	call("projects/"+project+"/nodes/"+nodeID+"/runs", "{}", 201, &launch)
	const instruction = "Review scoped instruction"
	call("projects/"+project+"/steer", fmt.Sprintf(`{"message_id":%q,"node_id":%q,"content":%q}`, uuid.NewString(), nodeID, instruction), 201, nil)

	claim := func() string {
		t.Helper()
		var response struct{ Task struct{ ID string } }
		call("daemon/runtimes/"+runtimeID+"/tasks/claim", "{}", 200, &response)
		return response.Task.ID
	}
	start := func(taskID string, want ...string) {
		t.Helper()
		var response struct {
			Inputs []string `json:"proposition_opening_inputs"`
		}
		call("daemon/tasks/"+taskID+"/start", `{"proposition_opening_input":true}`, 200, &response)
		if !slices.Equal(response.Inputs, want) {
			t.Fatalf("opening Steer for %s = %q, want %q", taskID, response.Inputs, want)
		}
	}
	const failure = `{"failure_reason":"agent_error.provider_network","error":"connection reset by peer"}`
	fail := func(taskID string) {
		t.Helper()
		call("daemon/tasks/"+taskID+"/fail", failure, 200, nil)
	}
	rerun := func() string {
		t.Helper()
		var response struct{ ID string }
		call("issues/"+issue+"/rerun", "{}", 202, &response)
		if response.ID == "" {
			t.Fatal("issue rerun response omitted the task ID")
		}
		return response.ID
	}

	if got := claim(); got != launch.ID {
		t.Fatalf("claimed %q, want launch %q", got, launch.ID)
	}
	start(launch.ID, instruction)
	parent := launch.ID
	var ordinary string
	if rerunBeforeFail {
		ordinary = rerun()
		if recoverOrphans {
			call("daemon/runtimes/"+runtimeID+"/recover-orphans", "{}", 200, nil)
		} else {
			fail(parent)
		}
	} else {
		fail(parent)
		second := claim()
		if second == "" || second == parent {
			t.Fatalf("expected immediate second attempt, got %q", second)
		}
		start(second, instruction)
		parent = second
		fail(parent)
	}

	var retryID, status, binding string
	err := testPool.QueryRow(t.Context(), `
		SELECT t.id::text, t.status, b.node_id::text
		FROM agent_task_queue t LEFT JOIN proposition_node_runs b ON b.task_id = t.id
		WHERE t.retry_of_task_id = $1`, parent).Scan(&retryID, &status, &binding)
	if err != nil || status != "deferred" || binding != nodeID {
		t.Fatalf("expected deferred retry for node %s, got id=%q status=%q node=%q (err=%v)", nodeID, retryID, status, binding, err)
	}
	if !rerunBeforeFail {
		ordinary = rerun()
	}
	if got := claim(); got != ordinary {
		t.Fatalf("claimed %q, want ordinary rerun %q", got, ordinary)
	}
	start(ordinary)
	call("daemon/tasks/"+ordinary+"/complete", "{}", 200, nil)
	if !rerunBeforeFail {
		// Advance only the delayed retry's eligibility. Claim still exercises
		// the production promotion path without waiting out the backoff.
		f.Exec(t, "UPDATE agent_task_queue SET fire_at = now() WHERE id = $1", retryID)
	}
	if got := claim(); got != retryID {
		t.Fatalf("claimed %q after ordinary rerun, want scoped retry %q", got, retryID)
	}
	start(retryID, instruction)
}

func TestPropositionReviewNodeReplyStaysInNodeConversation(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Review node reply isolation", testutil.Cols{"mode": "research"})
	cleanupPropositionProject(t, project)
	runtimeID := f.Runtime(t, "Review runtime")
	agent := f.Agent(t, "Review agent", runtimeID)
	issue := f.Issue(t, "Review backing issue", testutil.Cols{"project_id": project, "assignee_id": agent, "assignee_type": "agent"})
	call := func(method, path, body string, want int, out any) {
		t.Helper()
		propositionRequest(t, method, "/api/"+path, testWorkspaceID, body, want, out)
	}
	var node propositionNodeWrite
	call("POST", "projects/"+project+"/nodes", fmt.Sprintf(`{"title":"Scoped","issue_id":%q}`, issue), 201, &node)
	nodeID := node.Node.ID.String()
	var launch struct {
		ID string `json:"task_id"`
	}
	call("POST", "projects/"+project+"/nodes/"+nodeID+"/runs", "{}", 201, &launch)
	complete := func(taskID, reply string) {
		t.Helper()
		var response struct{ Task struct{ ID string } }
		call("POST", "daemon/runtimes/"+runtimeID+"/tasks/claim", "{}", 200, &response)
		if response.Task.ID != taskID {
			t.Fatalf("claimed %q, want %q", response.Task.ID, taskID)
		}
		call("POST", "daemon/tasks/"+taskID+"/start", `{"proposition_opening_input":true}`, 200, nil)
		call("POST", "daemon/tasks/"+taskID+"/complete", fmt.Sprintf(`{"output":%q}`, reply), 200, nil)
	}
	const scopedReply = "Scoped completion text for the node only"
	complete(launch.ID, scopedReply)

	var history []db.NodeMessage
	call("GET", "projects/"+project+"/messages?node_id="+nodeID, "", 200, &history)
	if len(history) != 1 || history[0].NodeID != node.Node.ID || history[0].Role != "agent" || history[0].Content != scopedReply {
		t.Fatalf("unexpected node history after completion: %+v", history)
	}
	commentsPath := "issues/" + issue + "/comments"
	var comments []struct{ Content string }
	call("GET", commentsPath, "", 200, &comments)
	if len(comments) != 0 {
		t.Fatalf("node completion wrote backing-issue comments: %+v", comments)
	}

	var ordinary struct{ ID string }
	call("POST", "issues/"+issue+"/rerun", "{}", 202, &ordinary)
	const ordinaryReply = "Ordinary completion text for the issue"
	complete(ordinary.ID, ordinaryReply)
	call("GET", commentsPath, "", 200, &comments)
	if len(comments) != 1 || comments[0].Content != ordinaryReply {
		t.Fatalf("unexpected issue comments after unbound completion: %+v", comments)
	}
	call("GET", "projects/"+project+"/messages?node_id="+nodeID, "", 200, &history)
	if len(history) != 1 || history[0].Content != scopedReply {
		t.Fatalf("ordinary completion changed node history: %+v", history)
	}
}

func TestResearchContextScopeAndBudget(t *testing.T) {
	g := newGateTree(t, "Research context")
	issue := g.backingIssue("Linked issue")
	g.branchFor("linked", "root", "AND", issue)
	outsider := g.f.User(t, "No permission", "research-context@example.test")
	g.f.Member(t, testWorkspaceID, outsider, "member")
	g.f.Exec(t, "UPDATE issue SET description=$1 WHERE id=$2", strings.Repeat("文", 4001), issue)
	g.f.Comment(t, issue, "outside window")
	var ids []string
	for i := range 8 {
		ids = append(ids, g.f.Comment(t, issue, fmt.Sprintf("entry %d ", i)+strings.Repeat("文", 1501)))
	}
	g.f.Comment(t, issue, "cannot invoke", testutil.Cols{"author_id": outsider})
	g.f.Comment(t, issue, "system noise", testutil.Cols{"type": "system"})
	unlinked := g.backingIssue("Unlinked")
	g.f.Comment(t, unlinked, "other issue")
	key := "research.chat." + g.ids["linked"]
	saveNote := func(note string) {
		propositionRequest(t, "PUT", "/api/issues/"+issue+"/metadata/"+key, testWorkspaceID, fmt.Sprintf(`{"value":%q}`, note), 200, nil)
	}
	saveNote("Prefer paired trials")
	for _, text := range []string{"outside chat window", strings.Repeat("文", 501)} {
		g.f.Insert(t, "node_messages", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": g.project, "node_id": g.ids["linked"], "role": "user", "actor_user_id": testUserID, "content": text})
	}
	for _, user := range []string{testUserID, outsider} {
		g.f.Insert(t, "node_messages", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": g.project, "node_id": g.ids["linked"], "role": "user", "actor_user_id": user, "content": "message " + user})
	}
	claim := func(taskID string) daemon.Task {
		t.Helper()
		var response struct{ Task daemon.Task }
		propositionRequest(t, "POST", "/api/daemon/runtimes/"+g.runtime+"/tasks/claim", testWorkspaceID, "{}", 200, &response)
		if response.Task.ID != taskID {
			t.Fatalf("claimed %s, want %s", response.Task.ID, taskID)
		}
		propositionRequest(t, "POST", "/api/daemon/tasks/"+taskID+"/start", testWorkspaceID, "{}", 200, nil)
		propositionRequest(t, "POST", "/api/daemon/tasks/"+taskID+"/complete", testWorkspaceID, "{}", 200, nil)
		return response.Task
	}
	node := claim(g.launch("linked"))
	shared := node.ResearchContext
	if shared == nil || !shared.DirectIssue || shared.ChatMemory != "Prefer paired trials" ||
		shared.Description != strings.Repeat("文", 500)+"…" || len(shared.Comments) != 2 {
		t.Fatal("wrong description or recent comment window")
	}
	for i, c := range shared.Comments {
		if c.ID != ids[len(ids)-2+i] || utf8.RuneCountInString(c.Content) != 500 {
			t.Fatalf("comment %d got %s length %d", i, c.ID, utf8.RuneCountInString(c.Content))
		}
	}
	ordinary := func(id string) daemon.Task {
		t.Helper()
		return claim(g.f.Task(t, g.agent, testutil.Cols{"issue_id": id, "runtime_id": g.runtime}))
	}
	if len(node.PropositionHistory) != 2 || node.PropositionHistory[0].Content != strings.Repeat("文", 500) ||
		node.PropositionHistory[1].Content != "message "+testUserID {
		t.Fatalf("unexpected startup excerpts: %+v", node.PropositionHistory)
	}
	saveNote("Use fresh paired trials")
	task := ordinary(issue)
	shared = task.ResearchContext
	if task.NodeID != "" || len(task.PropositionHistory) != 0 || shared == nil || shared.LinkedNodeID != g.ids["linked"] ||
		!shared.DirectIssue || shared.ChatMemory != "Use fresh paired trials" ||
		len(shared.History) != 2 || shared.History[0].Content != strings.Repeat("文", 500) || shared.History[1].Content != "message "+testUserID {
		t.Fatalf("ordinary claim lost scope or read unauthorized messages: %+v", shared)
	}
	propositionRequest(t, "PUT", "/api/issues/"+unlinked+"/metadata/research.chat."+g.ids["root"], testWorkspaceID, `{"value":"unrelated"}`, 200, nil)
	if root := ordinary(unlinked).ResearchContext; root == nil || root.DirectIssue || root.ChatMemory != "" || root.LinkedNodeID != g.ids["root"] || len(root.History) != 0 {
		t.Fatalf("default binding should receive only root context: %+v", root)
	}
	other := g.f.Project(t, "Other project", testutil.Cols{"mode": "research"})
	g.f.Exec(t, "UPDATE issue SET project_id=$1 WHERE id=$2", other, issue)
	if ordinary(issue).ResearchContext != nil {
		t.Fatal("old project link followed a moved issue")
	}
	g.f.Exec(t, "UPDATE issue SET project_id=$1 WHERE id=$2", g.project, issue)
	g.f.Exec(t, "UPDATE project SET mode='development' WHERE id=$1", g.project)
	if ordinary(issue).ResearchContext != nil {
		t.Fatal("Development issue received Tree context")
	}
}

func TestResearchMainQuestionRetry(t *testing.T) {
	g := newGateTree(t, "Main retry")
	issue := g.backingIssue("Management log")
	g.f.Exec(t, "UPDATE project SET manager_agent_id=$1,manager_issue_id=$2,manager_assigned_by=$3 WHERE id=$4", g.agent, issue, testUserID, g.project)
	post := func(path, body string, status int, result any) {
		t.Helper()
		propositionRequest(t, "POST", path, testWorkspaceID, body, status, result)
	}
	post(g.base+"/steer", `{"content":"What did we learn?"}`, 201, nil)
	var openingID string
	for i := range 2 {
		var response struct{ Task daemon.Task }
		post("/api/daemon/runtimes/"+g.runtime+"/tasks/claim", "{}", 200, &response)
		task := response.Task
		if task.ResearchContext == nil || !task.ResearchContext.MainQuestion || task.ProjectManager == nil ||
			len(task.PropositionHistory) > 0 || task.NodeID != "" || task.TriggerCommentID != "" {
			t.Fatalf("attempt %d lost chat scope or duplicated the opening input: %+v", i, task.ResearchContext)
		}
		var start struct {
			Inputs   []string                             `json:"proposition_opening_inputs"`
			Messages []protocol.PropositionHistoryMessage `json:"proposition_opening_messages"`
		}
		path := "/api/daemon/tasks/" + task.ID
		post(path+"/start", `{"proposition_opening_input":true}`, 200, &start)
		if !slices.Equal(start.Inputs, []string{"What did we learn?"}) {
			t.Fatalf("attempt %d inputs: %v", i, start.Inputs)
		}
		if len(start.Messages) != 1 || start.Messages[0].ID == "" || start.Messages[0].Content != start.Inputs[0] {
			t.Fatalf("attempt %d opening message lacks its Tree identity: %+v", i, start.Messages)
		}
		if i == 0 {
			openingID = start.Messages[0].ID
		}
		if start.Messages[0].ID != openingID {
			t.Fatalf("retry changed the opening message ID: %+v", start.Messages)
		}
		post(path+"/start", `{"proposition_opening_input":true}`, 200, &start)
		if len(start.Messages) != 1 || start.Messages[0].ID != openingID {
			t.Fatalf("repeated start changed the opening message ID: %+v", start.Messages)
		}
		if i == 0 {
			post(path+"/fail", `{"failure_reason":"agent_error.provider_network","error":"connection reset by peer"}`, 200, nil)
		} else {
			post(path+"/complete", `{"output":"We verified the estimate.","proposition_opening_delivered":true}`, 200, nil)
		}
	}
	if g.f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1", issue) != 0 ||
		g.f.Count(t, "SELECT count(*) FROM node_messages WHERE project_id=$1 AND node_id IS NULL", g.project) != 2 {
		t.Fatal("retried chat answer must appear once in Main Agent only")
	}
	post(g.base+"/steer", `{"content":"Can you elaborate?"}`, 201, nil)
	var response struct{ Task daemon.Task }
	post("/api/daemon/runtimes/"+g.runtime+"/tasks/claim", "{}", 200, &response)
	path := "/api/daemon/tasks/" + response.Task.ID
	post(path+"/start", `{"proposition_opening_input":true}`, 200, nil)
	post(path+"/fail", `{"failure_reason":"agent_error.unknown","error":"terminal failure"}`, 200, nil)
	if g.f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1", issue) != 0 ||
		g.f.Count(t, "SELECT count(*) FROM node_messages WHERE project_id=$1 AND node_id IS NULL AND content='Run failed: terminal failure'", g.project) != 1 {
		t.Fatal("terminal failure must stay in Main Agent")
	}
}

func TestResearchMainChatFigureReplies(t *testing.T) {
	g := newGateTree(t, "Main chat figures")
	issue := g.backingIssue("Management log")
	g.f.Exec(t, "UPDATE project SET manager_agent_id=$1,manager_issue_id=$2,manager_assigned_by=$3 WHERE id=$4", g.agent, issue, testUserID, g.project)

	card := "```viz\n<v-tracks>\n" + strings.Repeat(`<v-track label="Progress" spans="0.1-0.5"></v-track>`+"\n", 60) + "</v-tracks>\n```"
	three := "Overview\n\n" + strings.Join([]string{card, card, card}, "\n\n")
	big := "```svg\n<svg><!--" + strings.Repeat("x", 18<<10) + "--></svg>\n```"
	for _, tc := range []struct {
		name, output string
		final        bool
	}{
		{"three figures", three, true},
		{"oversized figure", "Before\n\n" + big + "\n\n" + card + "\n\nAfter", true},
		{"legacy execution stream", strings.Repeat("tool call\n", 900) + three, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			propositionRequest(t, "POST", g.base+"/steer", testWorkspaceID, `{"content":"Show the results."}`, 201, nil)
			var claim struct{ Task daemon.Task }
			propositionRequest(t, "POST", "/api/daemon/runtimes/"+g.runtime+"/tasks/claim", testWorkspaceID, "{}", 200, &claim)
			id := claim.Task.ID
			path := "/api/daemon/tasks/" + id
			propositionRequest(t, "POST", path+"/start", testWorkspaceID, `{"proposition_opening_input":true}`, 200, nil)
			payload := fmt.Sprintf(`{"output":%q,"output_is_final_message":%t,"proposition_opening_delivered":true}`, tc.output, tc.final)
			propositionRequest(t, "POST", path+"/complete", testWorkspaceID, payload, 200, nil)

			var history []db.NodeMessage
			propositionRequest(t, "GET", g.base+"/messages", testWorkspaceID, "", 200, &history)
			got := history[len(history)-1].Content
			switch tc.name {
			case "three figures":
				if got != tc.output {
					t.Fatalf("expected all three figures, got %.200s", got)
				}
			case "oversized figure":
				link := "[Figure omitted due to size. View full run output](mention://run/" + issue + "/" + id + ")"
				if want := strings.Replace(tc.output, big, link, 1); got != want {
					t.Fatalf("expected the exact run link between prose and retained figure, got %.200s", got)
				}
			default:
				if !strings.Contains(got, "too large to post safely") || strings.Contains(got, "tool call") {
					t.Fatalf("legacy output guard failed: %.200s", got)
				}
			}
			var runs []struct {
				ID     string
				Result struct{ Output string }
			}
			propositionRequest(t, "GET", "/api/issues/"+issue+"/task-runs", testWorkspaceID, "", 200, &runs)
			if !slices.ContainsFunc(runs, func(row struct {
				ID     string
				Result struct{ Output string }
			}) bool {
				return row.ID == id && row.Result.Output == tc.output
			}) {
				t.Fatal("the execution record lost the complete output")
			}
		})
	}
}

func TestResearchManagerChatDispatch(t *testing.T) {
	for _, target := range []string{"main", "branch"} {
		t.Run(target, func(t *testing.T) {
			g := newGateTree(t, "Manager chat")
			manager := g.backingIssue("Manager")
			workerAgent := g.f.Agent(t, "Worker", g.runtime)
			worker := g.f.Issue(t, "Stopped worker", testutil.Cols{"project_id": g.project, "assignee_type": "agent", "assignee_id": workerAgent})
			parent := "root"
			var nodeID string
			if target == "main" {
				g.f.Exec(t, "UPDATE project SET manager_agent_id=$1,manager_issue_id=$2,manager_assigned_by=$3 WHERE id=$4", g.agent, manager, testUserID, g.project)
			} else {
				g.branchFor("parent", "root", "AND", manager)
				parent, nodeID = "parent", g.ids["parent"]
			}
			g.branchFor("work", parent, "AND", worker)
			g.f.Task(t, workerAgent, testutil.Cols{"issue_id": worker, "status": "cancelled", "runtime_id": g.runtime})
			send := func(id, content, want string) {
				t.Helper()
				body := fmt.Sprintf(`{"message_id":%q,"node_id":%q,"content":%q}`, id, nodeID, content)
				var receipt struct {
					Delivery string `json:"manager_delivery"`
				}
				propositionRequest(t, "POST", g.base+"/steer", testWorkspaceID, body, 201, &receipt)
				if receipt.Delivery != want {
					t.Fatalf("manager delivery %q, want %q", receipt.Delivery, want)
				}
			}
			id := uuid.NewString()
			const request = "Can you resume the stopped worker?"
			send(id, request, "queued")
			send(id, request, "")
			send(uuid.NewString(), "Reuse completed results.", "steered")
			if g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", manager) != 1 {
				t.Fatal("expected one manager wake")
			}
			var claim struct{ Task daemon.Task }
			propositionRequest(t, "POST", "/api/daemon/runtimes/"+g.runtime+"/tasks/claim", testWorkspaceID, "{}", 200, &claim)
			task := claim.Task
			if task.IssueID != manager || task.NodeID != nodeID || task.ResearchContext == nil ||
				task.ResearchContext.MainQuestion != (target == "main") || task.ResearchContext.NodeManager != (target == "branch") {
				t.Fatalf("wrong manager scope: %+v", task.ResearchContext)
			}
			if prompt := daemon.BuildPrompt(task, "codex"); !strings.Contains(prompt, "multica issue comment add") || !strings.Contains(prompt, "resume") ||
				!strings.Contains(prompt, "consensus pool") || !strings.Contains(prompt, "write a progress report") {
				t.Fatalf("missing management guidance: %s", prompt)
			}
			var start struct {
				Inputs []string `json:"proposition_opening_inputs"`
			}
			path := "/api/daemon/tasks/" + task.ID
			propositionRequest(t, "POST", path+"/start", testWorkspaceID, `{"proposition_opening_input":true}`, 200, &start)
			if !slices.Equal(start.Inputs, []string{request, "Reuse completed results."}) {
				t.Fatalf("unexpected opening messages: %q", start.Inputs)
			}
			call := researchTaskAPI(t, g, task.ID, g.agent)
			call("POST", "/api/issues/"+manager+"/comments", `{"content":"Decision to resume."}`, 201, nil)
			call("POST", "/api/issues/"+worker+"/comments", `{"content":"Reuse completed results."}`, 201, nil)
			run := g.base + "/nodes/" + g.ids["work"] + "/runs"
			var launched struct {
				ID string `json:"task_id"`
			}
			call("POST", run, "{}", 201, &launched)
			call("POST", run, "{}", 409, nil)
			if launched.ID == "" || g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND status='queued' AND originator_user_id=$2 AND agent_id=$3", worker, testUserID, workerAgent) != 1 {
				t.Fatal("expected one worker run on behalf of the member")
			}
			propositionRequest(t, "POST", path+"/complete", testWorkspaceID, `{"output":"Worker queued.","proposition_opening_delivered":true}`, 200, nil)
			send(id, request, "")
			if g.f.Count(t, "SELECT count(*) FROM node_messages WHERE project_id=$1 AND coalesce(node_id::text,'')=$2 AND role='agent' AND content='Worker queued.'", g.project, nodeID) != 1 ||
				g.f.Count(t, "SELECT count(*) FROM comment WHERE issue_id IN ($1,$2) AND content='Worker queued.'", manager, worker) != 0 ||
				g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", manager) != 1 {
				t.Fatal("chat answer or retried request crossed delivery boundaries")
			}
		})
	}
}

func TestResearchManagerChatScope(t *testing.T) {
	g := newGateTree(t, "Node chat scope")
	issue := g.backingIssue("Branch manager")
	g.branchFor("parent", "root", "AND", issue)
	g.branch("leaf", "parent", "AND")
	g.branch("unassigned", "root", "AND")
	g.branch("child", "unassigned", "AND")
	send := func(node string) {
		t.Helper()
		propositionRequest(t, "POST", g.base+"/steer", testWorkspaceID,
			fmt.Sprintf(`{"node_id":%q,"content":"How is the work going?"}`, g.ids[node]), 201, nil)
	}
	send("leaf")
	send("unassigned")
	if g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE agent_id=$1", g.agent) != 0 {
		t.Fatal("a message to an unassigned node started work")
	}
	send("parent")
	var task string
	g.f.QueryRow(t, "SELECT id FROM agent_task_queue WHERE issue_id=$1", issue).Scan(&task)
	g.f.Exec(t, "UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1", task)
	send("parent")
	if g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", issue) != 1 ||
		g.f.Count(t, "SELECT count(*) FROM task_intervention WHERE task_id=$1", task) != 2 {
		t.Fatal("live chat did not reach the existing node manager")
	}
	other := g.f.Agent(t, "New manager", g.runtime)
	g.f.Exec(t, "UPDATE issue SET assignee_id=$1 WHERE id=$2", other, issue)
	call := researchTaskAPI(t, g, task, g.agent)
	call("POST", "/api/issues/"+issue+"/comments", `{"content":"Stale decision."}`, 409, nil)
}

func TestResearchConcludedNodeChat(t *testing.T) {
	for _, verdict := range []string{"proved", "refuted"} {
		t.Run(verdict, func(t *testing.T) {
			g := newGateTree(t, "Discuss the verdict")
			issue := g.f.Issue(t, "Evidence", testutil.Cols{"project_id": g.project, "assignee_type": "agent", "assignee_id": g.agent, "status": "done"})
			g.branchFor("question", "root", "AND", issue)
			branch := verdict == "proved"
			if branch {
				g.branch("child", "question", "SUBSET")
			}
			g.conclude("question", verdict, 200)
			node := g.ids["question"]
			manager := g.f.Agent(t, "Project manager", g.runtime)
			main := g.f.Issue(t, "Project", testutil.Cols{"project_id": g.project, "assignee_type": "agent", "assignee_id": manager})
			g.f.Exec(t, "UPDATE project SET manager_agent_id=$1,manager_issue_id=$2,manager_assigned_by=$3 WHERE id=$4", manager, main, testUserID, g.project)
			send := func(id, content, want string) {
				t.Helper()
				var msg struct {
					Delivery string `json:"manager_delivery"`
				}
				propositionRequest(t, "POST", g.base+"/steer", testWorkspaceID, fmt.Sprintf(`{"node_id":%q,"message_id":%q,"content":%q}`, node, id, content), 201, &msg)
				if msg.Delivery != want {
					t.Fatalf("delivery %q, want %q", msg.Delivery, want)
				}
			}
			id := uuid.NewString()
			send(id, "Why?", "queued")
			send(id, "Why?", "")
			send(uuid.NewString(), "Show evidence.", "steered")
			var claim struct{ Task daemon.Task }
			propositionRequest(t, "POST", "/api/daemon/runtimes/"+g.runtime+"/tasks/claim", testWorkspaceID, "{}", 200, &claim)
			task := claim.Task
			if task.NodeID != node || task.IssueID != issue || task.ResearchContext == nil || task.ResearchContext.NodeManager != branch || task.ResearchContext.MainQuestion {
				t.Fatalf("wrong chat target %s %s %+v", task.NodeID, task.IssueID, task.ResearchContext)
			}
			var start struct {
				Inputs []string `json:"proposition_opening_inputs"`
			}
			path := "/api/daemon/tasks/" + task.ID
			propositionRequest(t, "POST", path+"/start", testWorkspaceID, `{"proposition_opening_input":true}`, 200, &start)
			if !slices.Equal(start.Inputs, []string{"Why?", "Show evidence."}) {
				t.Fatalf("opening %q", start.Inputs)
			}
			call := researchTaskAPI(t, g, task.ID, g.agent)
			want := 409
			if branch {
				want = 201
			}
			call("POST", "/api/issues/"+issue+"/comments", `{"content":"Review decision."}`, want, nil)
			propositionRequest(t, "POST", path+"/complete", testWorkspaceID, `{"output":"The bound is tight.","proposition_opening_delivered":true}`, 200, nil)
			propositionRequest(t, "POST", g.base+"/nodes/"+node+"/runs", testWorkspaceID, "{}", 409, nil)
			g.expect(map[string]string{"root": verdict, "question": verdict})
			if g.f.Count(t, "SELECT count(*) FROM node_messages WHERE project_id=$1 AND node_id=$2 AND role='agent' AND content='The bound is tight.'", g.project, node) != 1 ||
				g.f.Count(t, "SELECT count(*) FROM issue WHERE id=$1 AND status='done'", issue) != 1 ||
				g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", issue) != 1 ||
				g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", main) != 0 ||
				g.f.Count(t, "SELECT count(*) FROM project_report WHERE project_id=$1", g.project) != 1 {
				t.Fatal("chat changed the verdict record or escaped its node")
			}
		})
	}
}

func TestResearchNodeQuestionWithoutOpenRun(t *testing.T) {
	for _, state := range []string{"pruned", "pruned during chat", "stale", "closed ancestor", "proved"} {
		t.Run(state, func(t *testing.T) {
			g := newGateTree(t, "Discuss inactive work")
			issue := g.backingIssue("Evidence")
			g.branchFor("question", "root", "OR", issue)
			g.branch("other", "root", "OR")
			node := g.ids["question"]
			expected := state
			switch state {
			case "pruned":
				g.concludeWithPruning("other", "proved", 200)
			case "pruned during chat":
				expected = "pruned"
			case "stale":
				g.f.Exec(t, "UPDATE proposition_nodes SET status='stale' WHERE id=$1", node)
			case "closed ancestor":
				// Simulate an older tree with an open child below a closed route.
				g.f.Exec(t, "UPDATE proposition_nodes SET status='proved' WHERE id=$1", g.ids["root"])
				expected = "pending"
			case "proved":
				g.concludeWithPruning("question", "proved", 200)
			}
			send := func(content, want string) {
				t.Helper()
				var receipt struct {
					Delivery string `json:"manager_delivery"`
				}
				propositionRequest(t, "POST", g.base+"/steer", testWorkspaceID, fmt.Sprintf(`{"node_id":%q,"content":%q}`, node, content), 201, &receipt)
				if receipt.Delivery != want {
					t.Fatalf("delivery %q, want %q", receipt.Delivery, want)
				}
			}
			send("What happened?", "queued")
			if state == "pruned during chat" {
				g.concludeWithPruning("other", "proved", 200)
			}
			send("Please explain.", "steered")
			for attempt := range 2 {
				var claim struct{ Task daemon.Task }
				propositionRequest(t, "POST", "/api/daemon/runtimes/"+g.runtime+"/tasks/claim", testWorkspaceID, "{}", 200, &claim)
				task := claim.Task
				if task.NodeID != node || task.IssueID != issue || task.ResearchContext == nil || task.ResearchContext.NodeManager {
					t.Fatalf("wrong chat target on attempt %d: %+v", attempt, task.ResearchContext)
				}
				var start struct {
					Inputs []string `json:"proposition_opening_inputs"`
				}
				path := "/api/daemon/tasks/" + task.ID
				propositionRequest(t, "POST", path+"/start", testWorkspaceID, `{"proposition_opening_input":true}`, 200, &start)
				if !slices.Equal(start.Inputs, []string{"What happened?", "Please explain."}) {
					t.Fatalf("unexpected inputs on attempt %d: %q", attempt, start.Inputs)
				}
				if attempt == 0 {
					propositionRequest(t, "POST", path+"/fail", testWorkspaceID, `{"failure_reason":"agent_error.provider_network","error":"connection reset by peer"}`, 200, nil)
				} else {
					propositionRequest(t, "POST", path+"/complete", testWorkspaceID, `{"output":"Here is the evidence.","proposition_opening_delivered":true}`, 200, nil)
				}
			}
			g.expect(map[string]string{"question": expected})
			propositionRequest(t, "POST", g.base+"/nodes/"+node+"/runs", testWorkspaceID, "{}", 409, nil)
			if g.f.Count(t, "SELECT count(*) FROM node_messages WHERE node_id=$1 AND role='agent' AND content='Here is the evidence.'", node) != 1 {
				t.Fatal("expected exactly one reply on the selected node")
			}
		})
	}
}

func TestResearchNodeChatReassignment(t *testing.T) {
	g := newGateTree(t, "Reassigned chat")
	issue := g.backingIssue("Changing owner")
	g.branchFor("question", "root", "AND", issue)
	send := func(content string) {
		t.Helper()
		propositionRequest(t, "POST", g.base+"/steer", testWorkspaceID, fmt.Sprintf(`{"node_id":%q,"content":%q}`, g.ids["question"], content), 201, nil)
	}
	send("First question")
	var claim struct{ Task daemon.Task }
	propositionRequest(t, "POST", "/api/daemon/runtimes/"+g.runtime+"/tasks/claim", testWorkspaceID, "{}", 200, &claim)
	path := "/api/daemon/tasks/" + claim.Task.ID
	propositionRequest(t, "POST", path+"/start", testWorkspaceID, `{"proposition_opening_input":true}`, 200, nil)
	other := g.f.Agent(t, "New assignee", g.runtime)
	g.f.Exec(t, "UPDATE issue SET assignee_id=$1 WHERE id=$2", other, issue)
	send("New question")
	send("Follow up")
	if g.f.Count(t, "SELECT count(*) FROM task_intervention WHERE task_id=$1", claim.Task.ID) != 1 ||
		g.f.Count(t, "SELECT count(*) FROM task_intervention WHERE issue_id=$1 AND agent_id=$2", issue, other) != 2 {
		t.Fatal("new questions must reach only the new assignee")
	}
	propositionRequest(t, "POST", path+"/fail", testWorkspaceID, `{"failure_reason":"agent_error.provider_network","error":"connection reset by peer"}`, 200, nil)
	if g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", issue) != 2 {
		t.Fatal("retry woke the former assignee or follow-up queued another run")
	}
}
