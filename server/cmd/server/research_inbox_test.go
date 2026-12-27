package main

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/daemon"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestResearchManagerInbox(t *testing.T) {
	g := newGateTree(t, "Manager inbox")
	issue := g.backingIssue("Manager log")
	owner := g.f.User(t, "Manager assigner", uuid.NewString()+"@example.com")
	g.f.Member(t, testWorkspaceID, owner, "member")
	g.f.Exec(t, "UPDATE project SET manager_agent_id=$1,manager_issue_id=$2,manager_assigned_by=$3 WHERE id=$4", g.agent, issue, owner, g.project)
	t.Cleanup(func() { cleanupInboxForIssue(t, issue) })
	check := func(recipient, body, anchor string, count int) {
		t.Helper()
		if got := g.f.Count(t, "SELECT count(*) FROM inbox_item WHERE issue_id=$1", issue); got != count {
			t.Fatalf("after %q got %d manager notifications, want %d", body, got, count)
		}
		for _, item := range inboxItemsForRecipient(t, db.New(testPool), recipient) {
			if item.IssueID.String() != issue || item.Body.String != body {
				continue
			}
			var details map[string]string
			if err := json.Unmarshal(item.Details, &details); err != nil {
				t.Fatal(err)
			}
			if item.Read || item.ActorID.String() != g.agent || item.Type != "new_comment" || details["manager_project_id"] != g.project || details[anchor] == "" {
				t.Fatalf("unexpected item %+v, details %v", item, details)
			}
			return
		}
		t.Fatalf("no delivery to %s for %q", recipient, body)
	}
	post := func(path, body string, status int, out any) {
		t.Helper()
		propositionRequest(t, "POST", path, testWorkspaceID, body, status, out)
	}
	post(g.base+"/steer", `{"content":"Any news?"}`, 201, nil)
	var claim struct{ Task daemon.Task }
	post("/api/daemon/runtimes/"+g.runtime+"/tasks/claim", "{}", 200, &claim)
	path := "/api/daemon/tasks/" + claim.Task.ID
	post(path+"/start", `{"proposition_opening_input":true}`, 200, nil)
	post(path+"/complete", `{"output":"The estimate holds.","proposition_opening_delivered":true}`, 200, nil)
	check(testUserID, "The estimate holds.", "message_id", 1)
	var inbox []handler.InboxItemResponse
	propositionRequest(t, "GET", "/api/inbox", testWorkspaceID, "", 200, &inbox)
	var receipt string
	for _, item := range inbox {
		if item.IssueID != nil && *item.IssueID == issue {
			receipt = item.ID
		}
	}
	if receipt == "" {
		t.Fatal("manager reply missing from the member Inbox API")
	}
	post("/api/inbox/"+receipt+"/read", "{}", 200, nil)
	post(path+"/complete", `{"output":"The estimate holds.","proposition_opening_delivered":true}`, 200, nil)
	if g.f.Count(t, "SELECT count(*) FROM inbox_item WHERE issue_id=$1 AND read", issue) != 1 {
		t.Fatal("retry lost the read receipt")
	}

	// A proactive post belongs to the member who appointed the manager.
	task := g.f.Task(t, g.agent, testutil.Cols{"status": "running", "issue_id": issue, "runtime_id": g.runtime})
	call := researchTaskAPI(t, g, task, g.agent)
	var comment handler.CommentResponse
	call("POST", "/api/issues/"+issue+"/comments", `{"content":"New milestone."}`, 201, &comment)
	check(owner, comment.Content, "comment_id", 2)
	// The linked issue and Tree render the same comment. Replaying its event
	// must not create a second unread row, even for a direct subscriber.
	bus := newNotificationBus(t, db.New(testPool))
	addTestSubscriber(t, issue, "member", testUserID, "creator")
	bus.Publish(events.Event{Type: protocol.EventCommentCreated, WorkspaceID: testWorkspaceID, ActorType: "agent", ActorID: g.agent, Payload: map[string]any{"comment": comment}})
	check(owner, comment.Content, "comment_id", 2)

	parent := g.f.Comment(t, issue, "Details?")
	call("POST", "/api/issues/"+issue+"/comments", fmt.Sprintf(`{"parent_id":%q,"content":"Here are the details."}`, parent), 201, nil)
	check(testUserID, "Here are the details.", "comment_id", 3)
	id := uuid.NewString()
	for range 2 {
		call("POST", g.base+"/steer", fmt.Sprintf(`{"message_id":%q,"content":"Proactive Tree update."}`, id), 201, nil)
	}
	check(owner, "Proactive Tree update.", "message_id", 4)
	call("POST", g.base+"/steer", fmt.Sprintf(`{"node_id":%q,"content":"Internal result.","sync_to_main":true}`, g.ids["root"]), 201, nil)
	system := g.f.Comment(t, issue, "Internal status.", testutil.Cols{"author_type": "system", "type": "system"})
	bus.Publish(events.Event{Type: protocol.EventCommentCreated, WorkspaceID: testWorkspaceID, ActorType: "system", Payload: map[string]any{"comment": handler.CommentResponse{ID: system, IssueID: issue, AuthorType: "system"}}})
	g.f.Exec(t, "DELETE FROM member WHERE workspace_id=$1 AND user_id=$2", testWorkspaceID, owner)
	call("POST", "/api/issues/"+issue+"/comments", `{"content":"Former member."}`, 201, nil)
	check(testUserID, "Here are the details.", "comment_id", 4)
}

// A manager woken by a project milestone can report via its final output,
// without a chat prompt, a CLI comment, or any issue subscribers.
func TestResearchManagerInboxProactiveCompletion(t *testing.T) {
	g := newGateTree(t, "Proactive update")
	issue := g.backingIssue("Manager log")
	g.f.Exec(t, "UPDATE project SET manager_agent_id=$1,manager_issue_id=$2,manager_assigned_by=$3 WHERE id=$4", g.agent, issue, testUserID, g.project)
	t.Cleanup(func() { cleanupInboxForIssue(t, issue) })
	task := g.f.Task(t, g.agent, testutil.Cols{
		"issue_id": issue, "runtime_id": g.runtime, "status": "running", "started_at": testutil.Raw("now()"),
	})
	conn := connectPropositionWS(t, testWorkspaceID)
	propositionRequest(t, "POST", "/api/daemon/tasks/"+task+"/complete", testWorkspaceID, `{"output":"The proof is ready for review."}`, 200, nil)
	for {
		var frame struct {
			Type    string
			Payload struct{ Item handler.InboxItemResponse }
		}
		if err := conn.ReadJSON(&frame); err != nil {
			t.Fatal(err)
		}
		if frame.Type != protocol.EventInboxNew {
			continue
		}
		item := frame.Payload.Item
		if item.Read || item.RecipientID != testUserID || item.IssueID == nil || *item.IssueID != issue || item.ActorID == nil || *item.ActorID != g.agent || item.Body == nil || *item.Body != "The proof is ready for review." {
			t.Fatalf("wrong proactive Inbox event: %+v", item)
		}
		break
	}
}
