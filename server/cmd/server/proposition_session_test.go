package main

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/daemon"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// TestPropositionChatSessionContinuity pins the claim-time session choice:
// a Main Agent message continues the manager issue's latest conversation,
// while a research node launch still starts in its own conversation.
func TestPropositionChatSessionContinuity(t *testing.T) {
	g := newGateTree(t, "Session continuity")
	managerIssue := g.backingIssue("Manager log")
	g.f.Exec(t, "UPDATE project SET manager_agent_id=$1,manager_issue_id=$2,manager_assigned_by=$3 WHERE id=$4",
		g.agent, managerIssue, testUserID, g.project)

	const (
		chatSession = "manager-chat-session"
		chatWorkDir = "/tmp/manager-chat-workdir"
		nodeSession = "node-launch-session"
		nodeWorkDir = "/tmp/node-launch-workdir"
	)
	g.f.Comment(t, managerIssue, "Earlier issue comment")
	for _, content := range []string{"Older Main message", "Latest Main message"} {
		g.f.Insert(t, "node_messages", testutil.Cols{
			"workspace_id": testWorkspaceID, "project_id": g.project, "role": "user",
			"actor_user_id": testUserID, "content": content,
		})
	}
	g.f.Task(t, g.agent, testutil.Cols{
		"issue_id": managerIssue, "runtime_id": g.runtime, "status": "completed",
		"session_id": chatSession, "work_dir": chatWorkDir,
	})

	propositionRequest(t, "POST", g.base+"/steer", testWorkspaceID, `{"content":"What is next?"}`, http.StatusCreated, nil)
	var claim struct{ Task daemon.Task }
	propositionRequest(t, "POST", "/api/daemon/runtimes/"+g.runtime+"/tasks/claim", testWorkspaceID, "{}", http.StatusOK, &claim)
	chatTask := claim.Task
	if chatTask.IssueID != managerIssue || chatTask.ResearchContext == nil || !chatTask.ResearchContext.MainQuestion {
		t.Fatalf("Main Agent claim = %+v, want manager issue %s MainQuestion", chatTask, managerIssue)
	}
	if chatTask.PriorSessionID != chatSession || chatTask.PriorWorkDir != chatWorkDir {
		t.Fatalf("Main Agent claim resumed (%q, %q), want (%q, %q)",
			chatTask.PriorSessionID, chatTask.PriorWorkDir, chatSession, chatWorkDir)
	}
	if len(chatTask.PropositionHistory) != 1 || chatTask.PropositionHistory[0].Content != "Latest Main message" ||
		len(chatTask.ResearchContext.Comments) != 0 {
		t.Fatalf("expected one combined Main Agent excerpt: history=%+v comments=%+v",
			chatTask.PropositionHistory, chatTask.ResearchContext.Comments)
	}
	chatPath := "/api/daemon/tasks/" + chatTask.ID
	propositionRequest(t, "POST", chatPath+"/start", testWorkspaceID, `{"proposition_opening_input":true}`, http.StatusOK, nil)
	propositionRequest(t, "POST", chatPath+"/complete", testWorkspaceID,
		`{"output":"Checked the next step.","proposition_opening_delivered":true}`, http.StatusOK, nil)

	nodeIssue := g.backingIssue("Node backing issue")
	g.branchFor("scoped", "root", "AND", nodeIssue)
	nodeID := g.ids["scoped"]
	g.f.Task(t, g.agent, testutil.Cols{
		"issue_id": nodeIssue, "runtime_id": g.runtime, "status": "completed",
		"session_id": nodeSession, "work_dir": nodeWorkDir,
	})
	var launch struct {
		TaskID string `json:"task_id"`
	}
	propositionRequest(t, "POST", g.base+"/nodes/"+nodeID+"/runs", testWorkspaceID, "{}", http.StatusCreated, &launch)
	claim = struct{ Task daemon.Task }{}
	propositionRequest(t, "POST", "/api/daemon/runtimes/"+g.runtime+"/tasks/claim", testWorkspaceID, "{}", http.StatusOK, &claim)
	nodeTask := claim.Task
	if nodeTask.ID != launch.TaskID || nodeTask.NodeID != nodeID {
		t.Fatalf("node launch claim = %+v, want task %s for node %s", nodeTask, launch.TaskID, nodeID)
	}
	if nodeTask.IssueID != nodeIssue {
		t.Fatalf("node launch issue = %s, want %s (manager %s)", nodeTask.IssueID, nodeIssue, managerIssue)
	}
	if nodeTask.PriorSessionID != "" || nodeTask.PriorWorkDir != "" {
		t.Fatalf("research node launch reused prior session (%q, %q), want fresh",
			nodeTask.PriorSessionID, nodeTask.PriorWorkDir)
	}
}

// TestPropositionNodeQuestionSessionContinuity pins node-chat continuity: a
// second question on the same node resumes the first question's session, while
// an ordinary issue run on that backing issue never inherits the node-chat
// session.
func TestPropositionNodeQuestionSessionContinuity(t *testing.T) {
	g := newGateTree(t, "Node question continuity")
	nodeIssue := g.backingIssue("Node question issue")
	g.branchFor("scoped", "root", "AND", nodeIssue)
	nodeID := g.ids["scoped"]

	ask := func(content string) daemon.Task {
		t.Helper()
		propositionRequest(t, "POST", g.base+"/steer", testWorkspaceID,
			fmt.Sprintf(`{"node_id":%q,"message_id":%q,"content":%q}`, nodeID, uuid.NewString(), content),
			http.StatusCreated, nil)
		var claim struct{ Task daemon.Task }
		propositionRequest(t, "POST", "/api/daemon/runtimes/"+g.runtime+"/tasks/claim", testWorkspaceID, "{}", http.StatusOK, &claim)
		return claim.Task
	}
	finish := func(taskID, sessionID, workDir string) {
		t.Helper()
		path := "/api/daemon/tasks/" + taskID
		propositionRequest(t, "POST", path+"/start", testWorkspaceID, `{"proposition_opening_input":true}`, http.StatusOK, nil)
		propositionRequest(t, "POST", path+"/complete", testWorkspaceID,
			fmt.Sprintf(`{"output":"Scoped answer.","session_id":%q,"work_dir":%q,"proposition_opening_delivered":true}`, sessionID, workDir),
			http.StatusOK, nil)
	}

	const nodeChatSession, nodeChatWorkDir = "node-chat-session", "/tmp/node-chat-workdir"
	first := ask("What is the status?")
	if first.IssueID != nodeIssue || first.NodeID != nodeID || first.PriorSessionID != "" || first.PriorWorkDir != "" {
		t.Fatalf("first node question claim = %+v, want fresh task on issue %s node %s", first, nodeIssue, nodeID)
	}
	finish(first.ID, nodeChatSession, nodeChatWorkDir)

	second := ask("Can you elaborate?")
	if second.NodeID != nodeID || second.PriorSessionID != nodeChatSession || second.PriorWorkDir != nodeChatWorkDir {
		t.Fatalf("second node question claim resumed (%q, %q), want (%q, %q)",
			second.PriorSessionID, second.PriorWorkDir, nodeChatSession, nodeChatWorkDir)
	}
	if len(second.PropositionHistory) != 1 || second.PropositionHistory[0].Content != "Scoped answer." ||
		second.ResearchContext == nil || len(second.ResearchContext.Comments) != 0 {
		t.Fatalf("expected one combined Node Chat excerpt: history=%+v context=%+v",
			second.PropositionHistory, second.ResearchContext)
	}
	finish(second.ID, nodeChatSession, nodeChatWorkDir)

	resetWorkspaceSettings(t, g.f)
	propositionRequest(t, "PATCH", "/api/workspaces/"+testWorkspaceID, testWorkspaceID,
		`{"settings":{"features":{"research":{"chat_history_limit":0}}}}`, http.StatusOK, nil)
	third := ask("Can you summarize?")
	if third.PriorSessionID != nodeChatSession || len(third.PropositionHistory) != 0 ||
		third.ResearchContext == nil || len(third.ResearchContext.Comments) != 0 {
		t.Fatalf("expected resumed Node Chat to use the updated workspace limit: %+v", third)
	}
	finish(third.ID, nodeChatSession, nodeChatWorkDir)

	g.f.Task(t, g.agent, testutil.Cols{"issue_id": nodeIssue, "runtime_id": g.runtime})
	var claim struct{ Task daemon.Task }
	propositionRequest(t, "POST", "/api/daemon/runtimes/"+g.runtime+"/tasks/claim", testWorkspaceID, "{}", http.StatusOK, &claim)
	if claim.Task.IssueID != nodeIssue || claim.Task.NodeID != "" ||
		claim.Task.PriorSessionID != "" || claim.Task.PriorWorkDir != "" {
		t.Fatalf("ordinary issue claim inherited node-chat session: %+v", claim.Task)
	}
}

func TestPropositionChatHistoryLimit(t *testing.T) {
	resetWorkspaceSettings(t, testutil.New(testPool, testWorkspaceID, testUserID))
	for _, tt := range []struct {
		name     string
		research string
		want     int
	}{
		{"default", `{}`, 1},
		{"disabled", `{"chat_history_limit":0}`, 0},
		{"increased", `{"chat_history_limit":2}`, 2},
		{"invalid", `{"chat_history_limit":-1}`, 1},
		{"cleared", `{}`, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			propositionRequest(t, "PATCH", "/api/workspaces/"+testWorkspaceID, testWorkspaceID,
				fmt.Sprintf(`{"settings":{"features":{"research":%s}}}`, tt.research), http.StatusOK, nil)
			g := newGateTree(t, "Configurable chat excerpts")
			issue := g.backingIssue("Manager log")
			g.f.Exec(t, "UPDATE project SET manager_agent_id=$1,manager_issue_id=$2,manager_assigned_by=$3 WHERE id=$4",
				g.agent, issue, testUserID, g.project)
			g.f.Comment(t, issue, "Earlier comment")
			g.f.Comment(t, issue, "Latest comment")
			propositionRequest(t, "POST", g.base+"/steer", testWorkspaceID, `{"content":"Current input"}`, http.StatusCreated, nil)
			var claim struct{ Task daemon.Task }
			propositionRequest(t, "POST", "/api/daemon/runtimes/"+g.runtime+"/tasks/claim", testWorkspaceID, "{}", http.StatusOK, &claim)
			shared := claim.Task.ResearchContext
			if claim.Task.PriorSessionID != "" || len(claim.Task.PropositionHistory) != 0 ||
				shared == nil || len(shared.Comments) != tt.want {
				t.Fatalf("expected a fresh claim with %d fallback issue comments: %+v", tt.want, claim.Task)
			}
			if tt.want > 0 && shared.Comments[tt.want-1].Content != "Latest comment" {
				t.Fatalf("most recent issue comment missing: %+v", shared.Comments)
			}
			var started struct {
				Messages []struct{ Content string } `json:"proposition_opening_messages"`
			}
			propositionRequest(t, "POST", "/api/daemon/tasks/"+claim.Task.ID+"/start", testWorkspaceID,
				`{"proposition_opening_input":true}`, http.StatusOK, &started)
			if len(started.Messages) != 1 || started.Messages[0].Content != "Current input" {
				t.Fatalf("current input was lost at history limit %d: %+v", tt.want, started.Messages)
			}
		})
	}
}
