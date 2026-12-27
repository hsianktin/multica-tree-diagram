package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const bridgeEnv = "MULTICA_RESEARCH_MENTION_BRIDGE_MEMBER_IDS"

func TestResearchMentionStartup(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), mainSourceFile, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "main" {
			continue
		}
		for node := range ast.Preorder(fn.Body) {
			call, ok := node.(*ast.CallExpr)
			if !ok || calleeName(call) != "registerNotificationListeners" || len(call.Args) != 3 {
				continue
			}
			if config, ok := call.Args[2].(*ast.CallExpr); ok && calleeName(config) == "researchMentionBridgeMembersFromEnv" {
				return
			}
		}
	}
	t.Fatal("main must pass the configured Research mention bridge members to the listeners")
}

func TestResearchMentionBridgeMembersFromEnv(t *testing.T) {
	for _, raw := range []string{"", "  , ", "bad," + uuid.Nil.String(), strings.Replace(testUserID, "-", "!", 1)} {
		t.Setenv(bridgeEnv, raw)
		if members := researchMentionBridgeMembersFromEnv(); len(members) != 0 {
			t.Fatalf("invalid config enabled %v", members)
		}
	}
	other := uuid.NewString()
	t.Setenv(bridgeEnv, "  "+strings.ToUpper(testUserID)+", invalid, "+other+", "+testUserID+", ")
	if members := researchMentionBridgeMembersFromEnv(); len(members) != 2 || !members[testUserID] || !members[other] {
		t.Fatalf("unexpected members %v", members)
	}
}

func TestResearchMentionQuery(t *testing.T) {
	g := newGateTree(t, "Mention query")
	issue := g.backingIssue("Research")
	other := g.backingIssue("Another issue")
	development := g.f.Issue(t, "Development", testutil.Cols{"project_id": g.f.Project(t, "Dev")})
	for _, id := range []string{issue, other, development} {
		t.Cleanup(func() { cleanupInboxForIssue(t, id) })
	}
	ws := g.f.Workspace(t, "Elsewhere", uuid.NewString())
	outsider := g.f.User(t, "Outsider", uuid.NewString()+"@example.com")
	g.f.Member(t, ws, outsider, "member")
	body := "[@Bridge](mention://member/" + testUserID + ")"
	comment := g.f.Comment(t, issue, body, testutil.Cols{"author_type": "agent", "author_id": g.agent})
	system := g.f.Comment(t, issue, body, testutil.Cols{"type": "system"})
	foreign := g.f.Comment(t, issue, body, testutil.Cols{"workspace_id": ws})
	foreignIssue := g.f.Issue(t, "Elsewhere", testutil.Cols{"workspace_id": ws, "project_id": g.project})
	foreignAnchor := g.f.Comment(t, foreignIssue, body, testutil.Cols{"workspace_id": ws})
	t.Cleanup(func() { cleanupInboxForIssue(t, foreignIssue) })
	q := db.New(testPool)
	for _, tc := range []struct {
		name, issue, recipient, comment, kind string
		bridge, want                          bool
	}{
		{"disabled", issue, testUserID, comment, "mentioned", false, false},
		{"subscriber", issue, testUserID, comment, "new_comment", false, false},
		{"development", development, testUserID, g.f.Comment(t, development, body), "mentioned", false, true},
		{"outside workspace", issue, outsider, comment, "mentioned", true, false},
		{"wrong issue", other, testUserID, comment, "mentioned", true, false},
		{"foreign issue", foreignIssue, testUserID, foreignAnchor, "mentioned", true, false},
		{"foreign comment", issue, testUserID, foreign, "mentioned", true, false},
		{"missing", issue, testUserID, uuid.NewString(), "mentioned", true, false},
		{"empty", issue, testUserID, "", "mentioned", true, false},
		{"system", issue, testUserID, system, "mentioned", true, false},
		{"direct", issue, testUserID, comment, "mentioned", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			if tc.bridge {
				_, err = q.CreateResearchDirectMentionInboxItem(t.Context(), db.CreateResearchDirectMentionInboxItemParams{
					WorkspaceID: parseUUID(testWorkspaceID), IssueID: parseUUID(tc.issue),
					RecipientID: parseUUID(tc.recipient), CommentID: optionalUUID(tc.comment),
				})
			} else {
				details, _ := json.Marshal(map[string]string{"comment_id": tc.comment})
				_, err = q.CreateInboxItem(t.Context(), db.CreateInboxItemParams{
					WorkspaceID: parseUUID(testWorkspaceID), RecipientType: "member", RecipientID: parseUUID(tc.recipient),
					Type: tc.kind, Severity: "info", IssueID: parseUUID(tc.issue), Details: details,
				})
			}
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				t.Fatal(err)
			}
			if (err == nil) != tc.want {
				t.Errorf("returned row = %t, want %t (%v)", err == nil, tc.want, err)
			}
		})
	}
}

func TestResearchMentionConcurrentReplay(t *testing.T) {
	g := newGateTree(t, "Concurrent replay")
	issue := g.backingIssue("Replay")
	t.Cleanup(func() { cleanupInboxForIssue(t, issue) })
	id := g.f.Comment(t, issue, "[@Bridge](mention://member/"+testUserID+")", testutil.Cols{"author_type": "agent", "author_id": g.agent})
	q := db.New(testPool)
	params := db.CreateResearchDirectMentionInboxItemParams{
		WorkspaceID: parseUUID(testWorkspaceID), IssueID: parseUUID(issue),
		RecipientID: parseUUID(testUserID), CommentID: parseUUID(id),
	}
	const attempts = 8
	results := make(chan error, attempts)
	for range attempts {
		go func() {
			_, err := q.CreateResearchDirectMentionInboxItem(t.Context(), params)
			results <- err
		}()
	}
	inserted := 0
	for range attempts {
		if err := <-results; err == nil {
			inserted++
		} else if !errors.Is(err, pgx.ErrNoRows) {
			t.Error(err)
		}
	}
	if inserted != 1 {
		t.Errorf("concurrent replay inserted %d rows, want 1", inserted)
	}
}

func TestResearchMentionScope(t *testing.T) {
	g := newGateTree(t, "Mention scope")
	issue := g.backingIssue("Scope")
	t.Cleanup(func() { cleanupInboxForIssue(t, issue) })
	squad := g.f.Squad(t, "Test squad", g.agent)
	g.f.SquadMember(t, squad, "member", testUserID)
	direct := "[@Bridge](mention://member/" + testUserID + ")"
	muted := g.f.User(t, "Muted", uuid.NewString()+"@example.com")
	g.f.Member(t, testWorkspaceID, muted, "member")
	g.f.Insert(t, "notification_preference", testutil.Cols{"workspace_id": testWorkspaceID, "user_id": muted, "preferences": `{"mentions":"muted"}`})
	addTestSubscriber(t, issue, "member", testUserID, "manual")
	for _, tc := range []struct{ name, body, author, actor, allow string }{
		{"disabled", direct, "agent", g.agent, ""},
		{"not configured", direct, "agent", g.agent, muted},
		{"muted", "[@Muted](mention://member/" + muted + ")", "agent", g.agent, muted},
		{"self", direct, "member", testUserID, testUserID},
		{"system", direct, "system", g.agent, testUserID},
		{"squad", "[@Team](mention://squad/" + squad + ")", "agent", g.agent, testUserID},
		{"all", "[@All](mention://all/all)", "agent", g.agent, testUserID},
		{"no comment ID", direct, "agent", g.agent, testUserID},
		{"subscriber", "no mention", "agent", g.agent, testUserID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bus, seen := mentionTestBus(t, tc.allow)
			id := g.f.Comment(t, issue, tc.body, testutil.Cols{"author_type": tc.author, "author_id": tc.actor})
			if tc.name == "no comment ID" {
				id = ""
			}
			bus.Publish(events.Event{
				Type: protocol.EventCommentCreated, WorkspaceID: testWorkspaceID,
				ActorType: tc.author, ActorID: tc.actor,
				Payload: map[string]any{"comment": map[string]any{
					"issue_id": issue, "id": id, "content": tc.body, "author_type": tc.author,
				}},
			})
			if n := g.f.Count(t, "SELECT count(*) FROM inbox_item WHERE issue_id=$1", issue); n != 0 || len(seen) != 0 {
				t.Errorf("unexpected rows=%d events=%v", n, seen)
			}
		})
	}
	bus, seen := mentionTestBus(t, testUserID)
	for _, kind := range []string{protocol.EventIssueCreated, protocol.EventIssueUpdated, protocol.EventReactionAdded} {
		bus.Publish(events.Event{Type: kind, WorkspaceID: testWorkspaceID, ActorType: "agent", ActorID: g.agent, Payload: map[string]any{
			"issue": handler.IssueResponse{ID: issue, WorkspaceID: testWorkspaceID, Description: &direct}, "description_changed": true,
			"reaction": handler.ReactionResponse{Emoji: "👍"}, "comment_author_type": "member", "comment_author_id": testUserID, "issue_id": issue,
		}})
	}
	if n := g.f.Count(t, "SELECT count(*) FROM inbox_item WHERE issue_id=$1", issue); n != 0 || len(seen) != 0 {
		t.Errorf("non-comment rows=%d events=%v", n, seen)
	}
}

func mentionTestBus(t *testing.T, allow string) (*events.Bus, map[string]int) {
	t.Helper()
	bus := events.New()
	members := map[string]bool{}
	if allow != "" {
		members[allow] = true
	}
	registerNotificationListeners(bus, db.New(testPool), members)
	seen := map[string]int{}
	bus.Subscribe(protocol.EventInboxNew, func(e events.Event) {
		item := e.Payload.(map[string]any)["item"].(map[string]any)
		seen[item["recipient_id"].(string)+"/"+item["type"].(string)]++
	})
	return bus, seen
}

func TestResearchMentionDelivery(t *testing.T) {
	for _, tc := range []struct {
		name          string
		manager, same bool
	}{
		{"DEMO1-3096", false, false}, {"DEMO1-3101", true, false}, {"manager is bridge", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newGateTree(t, "Direct mention")
			issue := g.backingIssue("Agent issue")
			t.Cleanup(func() { cleanupInboxForIssue(t, issue) })
			owner := testUserID
			if tc.manager {
				if !tc.same {
					owner = g.f.User(t, "Manager assigner", uuid.NewString()+"@example.com")
					g.f.Member(t, testWorkspaceID, owner, "member")
				}
				g.f.Exec(t, "UPDATE project SET manager_agent_id=$1,manager_issue_id=$2,manager_assigned_by=$3 WHERE id=$4", g.agent, issue, owner, g.project)
			}
			task := g.f.Task(t, g.agent, testutil.Cols{"issue_id": issue, "runtime_id": g.runtime, "status": "running"})
			body := strings.Repeat(fmt.Sprintf("[@Bridge](mention://member/%s) ", testUserID), 2)
			id := g.f.Comment(t, issue, body, testutil.Cols{"author_type": "agent", "author_id": g.agent, "source_task_id": task})
			bus, seen := mentionTestBus(t, testUserID)
			var comment any = handler.CommentResponse{
				ID: id, IssueID: issue, Content: body, AuthorType: "agent", AuthorID: g.agent, SourceTaskID: &task, Type: "comment",
			}
			if !tc.manager {
				// Agent task completions publish a map instead of the HTTP response.
				comment = map[string]any{"id": id, "issue_id": issue, "content": body, "author_type": "agent", "type": "comment"}
			}
			event := events.Event{
				Type: protocol.EventCommentCreated, WorkspaceID: testWorkspaceID,
				ActorType: "agent", ActorID: g.agent, TaskID: task,
				Payload: map[string]any{"comment": comment},
			}
			want := "mentioned"
			if tc.same {
				want = "new_comment"
			}
			var receipt string
			for range 2 {
				bus.Publish(event)
				if tc.manager {
					n := g.f.Count(t, `SELECT count(*) FROM inbox_item WHERE issue_id=$1 AND recipient_id=$2 AND type='new_comment' AND details->>'manager_project_id'=$3 AND details->>'comment_id'=$4`, issue, owner, g.project, id)
					if n != 1 || seen[owner+"/new_comment"] != 1 {
						t.Errorf("manager rows=%d events=%v, want one new_comment", n, seen)
					}
				}
				n := g.f.Count(t, "SELECT count(*) FROM inbox_item WHERE issue_id=$1 AND recipient_id=$2 AND type=$3 AND details->>'comment_id'=$4", issue, testUserID, want, id)
				if n != 1 || seen[testUserID+"/"+want] != 1 {
					t.Errorf("bridge rows=%d events=%d, want one %s each", n, seen[testUserID+"/"+want], want)
				}
				var inbox []handler.InboxItemResponse
				propositionRequest(t, "GET", "/api/inbox", testWorkspaceID, "", 200, &inbox)
				found := 0
				for _, item := range inbox {
					if item.IssueID != nil && *item.IssueID == issue {
						found++
						if item.Type != want || (receipt != "" && receipt != item.ID) {
							t.Errorf("unexpected receipt %s %s", item.Type, item.ID)
						}
						receipt = item.ID
					}
				}
				if found != 1 {
					t.Errorf("GET /api/inbox returned %d items, want 1", found)
				}
			}
			total := 1
			if tc.manager && !tc.same {
				total = 2
			}
			if n := g.f.Count(t, "SELECT count(*) FROM inbox_item WHERE issue_id=$1", issue); n != total || len(seen) != total {
				t.Errorf("after replay rows=%d events=%v, want %d", n, seen, total)
			}
		})
	}
}
