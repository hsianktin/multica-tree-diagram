package handler

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

type conversationFixture struct {
	project, main, work, manager, sender, senderTask string
}

// newConversationFixture is a project whose manager has a main conversation,
// and a sub-issue where another agent is running.
func newConversationFixture(t *testing.T, mode string) conversationFixture {
	t.Helper()
	f := conversationFixture{
		project: dbfx.Project(t, "Conversation routing", testutil.Cols{"mode": mode}),
		manager: dbfx.Agent(t, "Routing PM", testRuntimeID),
		sender:  dbfx.Agent(t, "Routing node manager", testRuntimeID),
	}
	cleanupManagerRuntime(t, f.project)
	testutil.Call(t, testHandler.SetProjectManager, projectManagerRequest("PUT", f.project, "/manager", map[string]any{"manager_agent_id": f.manager})).Want(http.StatusOK)
	f.main = projectManagerIssueID(t, f.project)
	f.work = dbfx.Issue(t, "Node issue", testutil.Cols{"project_id": f.project, "assignee_type": "agent", "assignee_id": f.sender, "status": "in_progress"})
	f.senderTask = dbfx.Task(t, f.sender, testutil.Cols{"issue_id": f.work, "runtime_id": testRuntimeID, "status": "running", "originator_user_id": testUserID, "accountable_user_id": testUserID})
	f.cleanup(t, f.work)
	return f
}

// cleanup removes the comments and tasks a test creates through the handlers.
func (f conversationFixture) cleanup(t *testing.T, issues ...string) {
	t.Cleanup(func() {
		for _, issue := range issues {
			dbfx.Exec(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, issue)
			dbfx.Exec(t, `DELETE FROM comment WHERE issue_id = $1`, issue)
		}
	})
}

func (f conversationFixture) comment(t *testing.T, content string, asMember bool) CommentResponse {
	t.Helper()
	req := withURLParam(newRequest("POST", "/api/issues/"+f.work+"/comments", map[string]any{"content": content}), "id", f.work)
	if !asMember {
		req = managerAgentRequest(req, f.sender, f.senderTask)
	}
	var out CommentResponse
	testutil.Call(t, testHandler.CreateComment, req).Want(http.StatusCreated).JSON(&out)
	return out
}

func queuedRuns(t *testing.T, issue, agent string) int {
	t.Helper()
	return dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'`, issue, agent)
}

func TestAgentMentionOfResearchManagerReachesMainConversation(t *testing.T) {
	f := newConversationFixture(t, "research")
	body := formatMention("Routing PM", "agent", f.manager) + " figure 3 is ready.\n\ncc " + formatMention("Someone", "member", testUserID)

	req := withURLParam(newRequest("POST", "/api/issues/"+f.work+"/comments/trigger-preview", map[string]any{"content": body}), "id", f.work)
	testutil.Call(t, testHandler.PreviewCommentTriggers, managerAgentRequest(req, f.sender, f.senderTask)).Want(http.StatusOK)
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id = $1`, f.main); n != 0 {
		t.Fatalf("preview wrote %d comments", n)
	}

	posted := f.comment(t, body, false)
	if len(posted.TriggerOutcomes) != 1 || posted.TriggerOutcomes[0].Status != DispatchQueued || posted.TriggerOutcomes[0].DeliveredIssueID != f.main {
		t.Fatalf("outcomes: %+v", posted.TriggerOutcomes)
	}
	if queuedRuns(t, f.work, f.manager) != 0 || queuedRuns(t, f.main, f.manager) != 1 {
		t.Fatalf("manager runs: sub-issue %d, main %d", queuedRuns(t, f.work, f.manager), queuedRuns(t, f.main, f.manager))
	}
	var copied, author, sourceTask string
	dbfx.QueryRow(t, `SELECT c.content, c.author_id::text, c.source_task_id::text FROM agent_task_queue q JOIN comment c ON c.id = q.trigger_comment_id
		WHERE q.issue_id = $1 AND q.status = 'queued'`, f.main).Scan(&copied, &author, &sourceTask)
	if author != f.sender || sourceTask != f.senderTask || !strings.Contains(copied, "figure 3 is ready") || !strings.Contains(copied, posted.ID) ||
		strings.Contains(copied, "mention://member/") {
		t.Fatalf("relayed copy by %s from %s: %s", author, sourceTask, copied)
	}

	// A second message joins the queued turn. A replay of the first adds nothing.
	if again := f.comment(t, body, false); again.TriggerOutcomes[0].Status != DispatchCoalesced {
		t.Fatalf("second message: %+v", again.TriggerOutcomes)
	}
	issue, err := testHandler.Queries.GetIssue(context.Background(), parseUUID(f.work))
	if err != nil {
		t.Fatal(err)
	}
	triggers, _ := testHandler.computeCommentAgentTriggers(context.Background(), issue, body, nil, "agent", f.sender, commentTriggerComputeOptions{OriginatorUserID: testUserID})
	testHandler.enqueueCommentAgentTriggers(context.Background(), issue, parseUUID(posted.ID), triggers)
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id = $1`, f.main); n != 2 || queuedRuns(t, f.main, f.manager) != 1 {
		t.Fatalf("main conversation has %d messages and %d runs", n, queuedRuns(t, f.main, f.manager))
	}

	// People keep talking to the manager on the issue they are reading.
	if local := f.comment(t, body, true); len(local.TriggerOutcomes) != 1 || local.TriggerOutcomes[0].DeliveredIssueID != "" || queuedRuns(t, f.work, f.manager) != 1 {
		t.Fatalf("member mention was rerouted: %+v", local.TriggerOutcomes)
	}
}

func TestConversationMentions(t *testing.T) {
	f := newConversationFixture(t, "research")
	owner := dbfx.Agent(t, "Routing owner", testRuntimeID)
	other := dbfx.Issue(t, "Neighbour", testutil.Cols{"project_id": f.project, "assignee_type": "agent", "assignee_id": owner, "status": "in_progress"})
	unowned := dbfx.Issue(t, "Unowned", testutil.Cols{"project_id": f.project})
	f.cleanup(t, other, unowned)
	linked := dbfx.Insert(t, "proposition_nodes", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": f.project, "relation_type": "ROOT", "title": "Linked", "issue_id": other})
	bare := dbfx.Insert(t, "proposition_nodes", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": f.project, "relation_type": "ROOT", "title": "Bare"})

	reset := func() {
		dbfx.Exec(t, `DELETE FROM agent_task_queue WHERE status = 'queued' AND issue_id = ANY($1::uuid[])`, []string{f.main, other, unowned, f.work})
	}
	for _, tc := range []struct {
		name, content, issue, agent string
		reason                      DispatchReasonCode
	}{
		{"issue", formatMention("NUC-1", "issue", other), other, owner, ""},
		{"node with an issue", formatMention("Linked", "node", linked), other, owner, ""},
		{"node without an issue", formatMention("Bare", "node", bare), f.main, f.manager, ""},
		{"project", formatMention("Project", "project", f.project), f.main, f.manager, ""},
		{"issue nobody owns", formatMention("NUC-2", "issue", unowned), "", "", ReasonTargetUnavailable},
		{"own issue", formatMention("NUC-3", "issue", f.work), "", "", ReasonSelfTriggerSuppressed},
		{"unknown project", formatMention("Gone", "project", other), "", "", ReasonTargetUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer reset()
			got := f.comment(t, "Please check. "+tc.content, false).TriggerOutcomes
			if len(got) != 1 || got[0].DeliveredIssueID != tc.issue {
				t.Fatalf("outcomes: %+v", got)
			}
			if tc.reason != "" {
				if got[0].Status != DispatchBlocked || got[0].ReasonCode != tc.reason {
					t.Fatalf("outcomes: %+v", got)
				}
				return
			}
			if got[0].Status != DispatchQueued || queuedRuns(t, tc.issue, tc.agent) != 1 {
				t.Fatalf("outcomes: %+v, runs %d", got, queuedRuns(t, tc.issue, tc.agent))
			}
		})
	}
	t.Run("one run for two names of the same conversation", func(t *testing.T) {
		defer reset()
		got := f.comment(t, formatMention("Routing PM", "agent", f.manager)+" "+formatMention("Project", "project", f.project), false).TriggerOutcomes
		if len(got) != 2 || got[0].DeliveredIssueID != f.main || got[1].DeliveredIssueID != f.main || queuedRuns(t, f.main, f.manager) != 1 {
			t.Fatalf("outcomes: %+v", got)
		}
	})
	t.Run("a member addresses a node", func(t *testing.T) {
		defer reset()
		got := f.comment(t, formatMention("Linked", "node", linked)+" what is the status?", true).TriggerOutcomes
		if len(got) != 1 || got[0].Status != DispatchQueued || got[0].DeliveredIssueID != other || queuedRuns(t, other, owner) != 1 {
			t.Fatalf("outcomes: %+v", got)
		}
	})
	t.Run("references and quotes stay inert", func(t *testing.T) {
		defer reset()
		before := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue`)
		got := f.comment(t, "See [NUC-1](mention://issue/"+other+") and [Project](mention://project/"+f.project+").\n\n> "+formatMention("NUC-1", "issue", other), false)
		if len(got.TriggerOutcomes) != 0 || dbfx.Count(t, `SELECT count(*) FROM agent_task_queue`) != before {
			t.Fatalf("a reference started work: %+v", got.TriggerOutcomes)
		}
	})
}

// A copy that lands while the manager is running is not in that run's input,
// so its completion must queue the follow-up in either project mode.
func TestRelayedMessageDuringManagerRunIsReplayed(t *testing.T) {
	for _, mode := range []string{"research", "development"} {
		t.Run(mode, func(t *testing.T) {
			f := newConversationFixture(t, mode)
			running := dbfx.Task(t, f.manager, testutil.Cols{"issue_id": f.main, "runtime_id": testRuntimeID, "status": "running", "started_at": testutil.Raw("now()")})
			got := f.comment(t, "Blocked on data. "+formatMention("Project", "project", f.project), false).TriggerOutcomes
			if len(got) != 1 || got[0].Status == DispatchBlocked || got[0].DeliveredIssueID != f.main {
				t.Fatalf("outcomes: %+v", got)
			}
			dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, running)
			task, err := testHandler.Queries.GetAgentTask(context.Background(), parseUUID(running))
			if err != nil {
				t.Fatal(err)
			}
			testHandler.reconcileCommentsOnCompletion(context.Background(), &task)
			if n := queuedRuns(t, f.main, f.manager); n != 1 {
				t.Fatalf("follow-up runs: %d", n)
			}
		})
	}
}
