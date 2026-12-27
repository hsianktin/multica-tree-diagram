package main

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestIssueProgress(t *testing.T) {
	t.Run("Research sibling nodes", func(t *testing.T) { testIssueProgress(t, true) })
	t.Run("Development issues", func(t *testing.T) { testIssueProgress(t, false) })
}

func testIssueProgress(t *testing.T, research bool) {
	var g *gateTree
	if research {
		g = newGateTree(t, "Sibling progress")
	} else {
		f := testutil.New(testPool, testWorkspaceID, testUserID)
		project := f.Project(t, "Development progress", testutil.Cols{"mode": "development"})
		cleanupPropositionProject(t, project)
		runtime := f.Runtime(t, "Development progress")
		g = &gateTree{t: t, f: f, project: project, runtime: runtime,
			agent: f.Agent(t, "Development progress", runtime), ids: make(map[string]string)}
	}
	a, b := g.backingIssue("Source A"), g.backingIssue("Recipient B")
	actor := g.f.User(t, "Progress author", "progress-author@example.test")
	g.f.Member(t, testWorkspaceID, actor, "member")
	actorToken, err := generateTestJWT(actor, "progress-author@example.test", "Progress author")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { cleanupInboxForIssue(t, a); cleanupInboxForIssue(t, b) })
	formerMember := g.f.User(t, "Former member", "progress-former-member@example.test")
	g.f.Member(t, testWorkspaceID, formerMember, "member")
	optedOutMember := g.f.User(t, "Opted-out member", "progress-opted-out-member@example.test")
	g.f.Member(t, testWorkspaceID, optedOutMember, "member")
	for _, user := range []string{testUserID, formerMember, optedOutMember} {
		g.f.Exec(t, `INSERT INTO issue_subscriber (issue_id, user_type, user_id, reason)
			VALUES ($1, 'member', $2, 'manual')`, b, user)
	}
	inboxCount := func(source, recipient, kind string) int {
		t.Helper()
		return g.f.Count(t, `SELECT count(*) FROM inbox_item
			WHERE issue_id = $1 AND recipient_id = $2 AND type = 'issue_progress'
			AND details->>'progress_kind' = $3`, source, recipient, kind)
	}
	if !research {
		g.f.Insert(t, "issue_dependency", testutil.Cols{"issue_id": b, "depends_on_issue_id": a, "type": "blocked_by"})
	}
	keys := map[string]string{"A": a, "B": b}
	path := func(key string) string { return "/api/issues/" + keys[key] + "/progress" }
	if research {
		g.branchFor("A", "root", "SUBSET", a)
		g.branchFor("B", "root", "SUBSET", b)
		g.branchFor("Descendant", "A", "SUBSET", g.backingIssue("Non-sibling"))
		g.branch("Unlinked", "root", "SUBSET")
		keys = g.ids
		path = func(key string) string { return g.base + "/nodes/" + keys[key] + "/progress" }
	}
	otherProject := g.f.Project(t, "Other project", testutil.Cols{"mode": "development"})
	crossProjectIssue := g.f.Issue(t, "Foreign issue", testutil.Cols{"project_id": otherProject})
	call := func(method, path, body string, want int, out any) {
		t.Helper()
		propositionRequest(t, method, path, testWorkspaceID, body, want, out)
	}
	read := func(node string) []db.ListFollowedIssueProgressRow {
		t.Helper()
		var result struct {
			Candidates []db.ListIssueProgressSourcesRow
			Updates    []db.ListFollowedIssueProgressRow
		}
		call(http.MethodGet, path(node), "", 200, &result)
		if len(result.Candidates) != 1 {
			t.Fatalf("%s: unexpected candidates %+v", node, result.Candidates)
		}
		return result.Updates
	}

	// Replay exactly the status event emitted by issue updates, through the production
	// activity listener. That listener is optional in the shared test router.
	bus := events.New()
	defer func() {
		for _, issue := range []string{a, b} {
			if _, err := testPool.Exec(context.Background(), "DELETE FROM activity_log WHERE issue_id = $1", issue); err != nil {
				t.Errorf("clean up status activity: %v", err)
			}
		}
	}()
	registerActivityListeners(bus, db.New(testPool))
	var last events.Event
	var lastMu sync.Mutex
	testAPIHandler.Bus.Subscribe(protocol.EventIssueUpdated, func(event events.Event) {
		payload, _ := event.Payload.(map[string]any)
		issue, _ := payload["issue"].(handler.IssueResponse)
		changed, _ := payload["status_changed"].(bool)
		if changed && (issue.ID == a || issue.ID == b) {
			lastMu.Lock()
			last = event
			lastMu.Unlock()
			bus.Publish(event)
		}
	})
	retryStatus := func() {
		lastMu.Lock()
		event := last
		lastMu.Unlock()
		bus.Publish(event)
	}
	status := func(issue, value string) {
		t.Helper()
		req := testutil.JSONRequest(http.MethodPut, "/api/issues/"+issue, map[string]any{"status": value, "suppress_run": true})
		testutil.WithHeaders(req, "Authorization", "Bearer "+actorToken, "X-Workspace-ID", testWorkspaceID)
		testutil.Call(t, testServer.Config.Handler.ServeHTTP, req).Want(200)
	}

	status(a, "done")
	follow := path("B") + "/follows/"
	invalidSources := []string{keys["B"], crossProjectIssue}
	if research {
		invalidSources = append(invalidSources, keys["Descendant"], keys["Unlinked"])
		call(http.MethodGet, "/api/issues/"+b+"/progress", "", 409, nil)
	}
	for _, invalid := range invalidSources {
		call(http.MethodPut, follow+invalid, "", 404, nil)
	}
	var beforeFollow, afterFollow handler.IssueResponse
	call(http.MethodGet, "/api/issues/"+b, "", 200, &beforeFollow)
	call(http.MethodPut, follow+keys["A"], "", 204, nil)
	call(http.MethodGet, "/api/issues/"+b, "", 200, &afterFollow)
	if afterFollow.Revision != beforeFollow.Revision || afterFollow.Status != beforeFollow.Status {
		t.Fatalf("following changed an issue revision or status: %+v → %+v", beforeFollow, afterFollow)
	}
	var persisted int
	g.f.QueryRow(t, `SELECT count(*) FROM issue_progress_follow
	    WHERE workspace_id = $1 AND project_id = $2 AND recipient_issue_id = $3 AND source_issue_id = $4`, testWorkspaceID, g.project, b, a).Scan(&persisted)
	if persisted != 1 {
		t.Fatalf("expected one persisted issue-to-issue relationship, got %d", persisted)
	}
	retryStatus() // delivery retry after the subscription took effect
	if count := inboxCount(a, testUserID, "done"); count != 0 {
		t.Fatalf("status replay backfilled %d inbox items", count)
	}
	if rows := read("B"); len(rows) != 0 {
		t.Fatalf("subscription backfilled an earlier transition: %+v", rows)
	}
	call(http.MethodPost, "/api/issues/"+b+"/unsubscribe", `{"user_type":"member","user_id":"`+optedOutMember+`"}`, 200, nil)
	if count := g.f.Count(t, `SELECT count(*) FROM issue_subscriber s
		JOIN member m ON m.workspace_id = $1 AND m.user_id = s.user_id
		WHERE s.issue_id = $2 AND s.user_type = 'member' AND s.user_id = $3
		  AND s.unsubscribed_at IS NOT NULL`, testWorkspaceID, b, optedOutMember); count != 1 {
		t.Fatalf("expected an opted-out subscriber who still belongs to the workspace, got %d", count)
	}
	status(a, "blocked")
	retryStatus()
	call(http.MethodPut, follow+keys["A"], "", 204, nil)
	if rows := read("B"); len(rows) != 1 || rows[0].Kind != "blocked" || rows[0].SourceType != "status" || rows[0].IssueID.String() != a {
		t.Fatalf("expected one traceable blocked update: %+v", rows)
	}

	if count := inboxCount(a, testUserID, "blocked"); count != 1 {
		t.Fatalf("expected one persisted blocked notification after replay, got %d", count)
	}
	if count := inboxCount(a, optedOutMember, "blocked"); count != 0 {
		t.Errorf("opted-out member received %d blocked notifications", count)
	}
	if count := inboxCount(a, formerMember, "blocked"); count != 1 {
		t.Fatalf("expected delivery before loss of membership, got %d", count)
	}
	g.f.Exec(t, "DELETE FROM member WHERE workspace_id = $1 AND user_id = $2", testWorkspaceID, formerMember)
	comment := g.f.Comment(t, a, "Milestone evidence", testutil.Cols{"author_id": actor})
	wrong := g.f.Comment(t, b, "Another issue's comment")
	call(http.MethodPost, path("A")+"/milestones/"+wrong, "", 404, nil)
	for range 2 {
		call(http.MethodPost, path("A")+"/milestones/"+comment, "", 204, nil)
	}
	if count := inboxCount(a, optedOutMember, "milestone"); count != 0 {
		t.Errorf("opted-out member received %d milestone notifications", count)
	}
	if rows := read("B"); len(rows) != 2 || rows[0].Kind != "milestone" || rows[0].ID.String() != comment {
		t.Fatalf("expected the original milestone comment once: %+v", rows)
	}

	var inbox []handler.InboxItemResponse
	call(http.MethodGet, "/api/inbox", "", 200, &inbox)
	anchors := map[string]string{}
	for _, item := range inbox {
		if item.Type != "issue_progress" || item.IssueID == nil || *item.IssueID != a {
			continue
		}
		var details map[string]string
		if err := json.Unmarshal(item.Details, &details); err != nil {
			t.Fatal(err)
		}
		anchors[details["progress_kind"]] = details["activity_id"] + details["comment_id"]
	}
	if rows := read("B"); anchors["blocked"] != rows[1].ID.String() || anchors["milestone"] != comment || inboxCount(a, formerMember, "milestone") != 0 || inboxCount(a, testUserID, "milestone") != 1 {
		t.Fatalf("incorrect persisted inbox anchors or audience: %+v", anchors)
	}
	call(http.MethodPut, path("A")+"/follows/"+keys["B"], "", 204, nil)
	replacement := g.f.Agent(t, "Replacement", g.runtime)
	call(http.MethodPut, "/api/issues/"+b, `{"assignee_type":"agent","assignee_id":"`+replacement+`","suppress_run":true}`, 200, nil)
	if rows := read("B"); len(rows) != 2 {
		t.Fatalf("reassignment lost history: %+v", rows)
	}
	status(b, "done")
	if inboxCount(b, g.agent, "done") != 1 || inboxCount(b, replacement, "done") != 0 {
		t.Fatal("completion did not reach exactly the assigned agent on the following issue")
	}
	newMilestone := g.f.Comment(t, a, "After reassignment", testutil.Cols{"author_id": actor})
	call(http.MethodPost, path("A")+"/milestones/"+newMilestone, "", 204, nil)
	if inboxCount(a, replacement, "milestone") != 1 || inboxCount(a, g.agent, "milestone") != 1 {
		t.Fatal("future delivery did not switch to the replacement agent")
	}
	if rows := read("A"); len(rows) != 1 || rows[0].IssueID.String() != b || rows[0].Kind != "done" {
		t.Fatalf("expected only B's original completion: %+v", rows)
	}
	if rows := read("B"); len(rows) != 3 {
		t.Fatalf("B received a reflected update: %+v", rows)
	}
	for _, id := range []string{a, b} {
		if count := g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id = $1", id); count != 0 {
			t.Fatalf("subscribed progress started %d tasks on %s", count, id)
		}
	}
	outsider := g.f.User(t, "Outsider", "research-progress-outsider@example.test")
	token, err := generateTestJWT(outsider, "research-progress-outsider@example.test", "Outsider")
	if err != nil {
		t.Fatal(err)
	}
	req := testutil.JSONRequest(http.MethodGet, path("B"), nil)
	testutil.WithHeaders(req, "Authorization", "Bearer "+token, "X-Workspace-ID", testWorkspaceID)
	testutil.Call(t, testServer.Config.Handler.ServeHTTP, req).Want(404)

	readAs := func(agent string, want int) {
		t.Helper()
		task := g.f.Task(t, agent, testutil.Cols{"status": "completed", "runtime_id": g.runtime, "completed_at": testutil.Raw("now()")})
		req := testutil.JSONRequest(http.MethodGet, path("B"), nil)
		testutil.WithHeaders(req, "Authorization", "Bearer "+testToken, "X-Workspace-ID", testWorkspaceID,
			"X-Agent-ID", agent, "X-Task-ID", task)
		testutil.Call(t, testServer.Config.Handler.ServeHTTP, req).Want(want)
	}
	readAs(g.agent, 403)
	readAs(replacement, 200)

	call(http.MethodDelete, follow+keys["A"], "", 204, nil)
	status(a, "done")
	if inboxCount(a, testUserID, "done") != 0 || inboxCount(a, replacement, "done") != 0 {
		t.Fatal("completion reached an unfollowed recipient")
	}
	if rows := read("B"); len(rows) != 0 {
		t.Fatalf("the unfollowed source still appears: %+v", rows)
	}
	call(http.MethodPut, follow+keys["A"], "", 204, nil)
	retryStatus()
	call(http.MethodPost, path("A")+"/milestones/"+comment, "", 204, nil)
	if rows := read("B"); len(rows) != 0 {
		t.Fatalf("resubscription replayed earlier updates: %+v", rows)
	}
	call(http.MethodDelete, "/api/comments/"+comment, "", 204, nil)
	if count := g.f.Count(t, "SELECT count(*) FROM issue_progress_milestone WHERE project_id = $1 AND comment_id = $2", g.project, comment); count != 0 {
		t.Fatalf("deleting a comment left %d milestone records", count)
	}
	call(http.MethodPost, path("A")+"/milestones/"+comment, "", 404, nil)
	if !research {
		if count := g.f.Count(t, "SELECT count(*) FROM issue_dependency WHERE issue_id = $1 AND depends_on_issue_id = $2 AND type = 'blocked_by'", b, a); count != 1 {
			t.Fatalf("expected one independent blocking relation, got %d", count)
		}
		return
	}
	var tree struct {
		Nodes []db.PropositionNode
	}
	call(http.MethodGet, g.base+"/tree", "", 200, &tree)
	for _, node := range tree.Nodes {
		if (node.ID.String() == g.ids["A"] || node.ID.String() == g.ids["B"]) &&
			(node.ParentNodeID.String() != g.ids["root"] || node.RelationType != "SUBSET" || node.Status != "pending") {
			t.Fatalf("subscriptions changed proof topology or readiness: %+v", node)
		}
	}
}

func TestIssueProgressStatusRecipientOverlap(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Related progress dedup", testutil.Cols{"mode": "development"})
	parent := f.Issue(t, "Parent", testutil.Cols{"project_id": project})
	source := f.Issue(t, "Source", testutil.Cols{"project_id": project, "parent_issue_id": parent})
	follower := f.Issue(t, "Follower", testutil.Cols{"project_id": project})
	t.Cleanup(func() {
		cleanupInboxForIssue(t, source)
		f.Exec(t, "DELETE FROM activity_log WHERE issue_id=$1", source)
	})
	f.InsertNoID(t, "issue_progress_follow", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": project, "source_issue_id": source, "recipient_issue_id": follower}, "source_issue_id=$1 AND recipient_issue_id=$2", source, follower)
	ids := map[string]string{"self": testUserID}
	for _, name := range []string{"overlap", "parent", "muted", "indirect", "unsubscribed", "unrelated"} {
		id := f.User(t, name, "progress-"+name+"@example.test")
		ids[name] = id
		f.Member(t, testWorkspaceID, id, "member")
		if name != "unrelated" {
			addTestSubscriber(t, follower, "member", id, "manual")
		}
	}
	addTestSubscriber(t, follower, "member", testUserID, "manual")
	addTestSubscriber(t, source, "member", testUserID, "manual")
	addTestSubscriber(t, source, "member", ids["overlap"], "manual")
	addTestSubscriber(t, parent, "member", ids["parent"], "manual")
	addTestSubscriber(t, source, "member", ids["muted"], "manual")
	f.InsertNoID(t, "notification_preference", testutil.Cols{"workspace_id": testWorkspaceID, "user_id": ids["muted"], "preferences": `{"status_changes":"muted"}`}, "workspace_id=$1 AND user_id=$2", testWorkspaceID, ids["muted"])
	f.Exec(t, "UPDATE issue_subscriber SET unsubscribed_at=now() WHERE issue_id=$1 AND user_id=$2", follower, ids["unsubscribed"])
	queries := db.New(testPool)
	bus := events.New()
	registerNotificationListeners(bus, queries, nil)
	registerActivityListeners(bus, queries)
	agent := f.Agent(t, "Progress actor", f.Runtime(t, "Progress actor"))
	var revision int64 = 10
	for _, actor := range []struct{ kind, id string }{{"member", testUserID}, {"agent", agent}, {"", ""}} {
		revision++
		f.Exec(t, "DELETE FROM inbox_item WHERE issue_id=$1", source)
		bus.Publish(events.Event{Type: protocol.EventIssueUpdated, WorkspaceID: testWorkspaceID, ActorType: actor.kind, ActorID: actor.id,
			Payload: map[string]any{"issue": handler.IssueResponse{ID: source, WorkspaceID: testWorkspaceID, ProjectID: &project, Title: "Source", Status: "blocked", StatusCategory: "blocked", Revision: revision}, "status_changed": true, "prev_status": "todo", "status_changed_at": time.Now()}})
		for name, id := range ids {
			want := "issue_progress"
			switch name {
			case "overlap", "parent":
				want = "status_changed"
			case "unsubscribed", "unrelated":
				want = ""
			case "self":
				if actor.kind == "member" {
					want = ""
				} else {
					want = "status_changed"
				}
			}
			total := f.Count(t, "SELECT count(*) FROM inbox_item WHERE issue_id=$1 AND recipient_id=$2", source, id)
			if want == "" {
				if total != 0 {
					t.Errorf("%s/%s: expected no inbox rows, got %d", actor.kind, name, total)
				}
				continue
			}
			typed := f.Count(t, "SELECT count(*) FROM inbox_item WHERE issue_id=$1 AND recipient_id=$2 AND type=$3", source, id, want)
			if total != 1 || typed != 1 {
				t.Errorf("%s/%s: total=%d %s=%d", actor.kind, name, total, want, typed)
			}
		}
	}
	// A milestone has its own identity and must also exclude its acting member.
	cid := f.Comment(t, source, "self milestone")
	f.Exec(t, `INSERT INTO issue_progress_milestone(workspace_id,project_id,source_issue_id,comment_id) VALUES ($1,$2,$3,$4)`, testWorkspaceID, project, source, cid)
	t.Cleanup(func() { f.Exec(t, "DELETE FROM issue_progress_milestone WHERE comment_id=$1", cid) })
	items, err := queries.DeliverIssueProgress(context.Background(), db.DeliverIssueProgressParams{WorkspaceID: parseUUID(testWorkspaceID), ProjectID: parseUUID(project), SourceIssueID: parseUUID(source), CommentID: parseUUID(cid)})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.RecipientID.String() == testUserID {
			t.Fatal("milestone notified its author")
		}
	}
	if len(items) != 4 {
		t.Fatalf("milestone delivered %d items, want 4", len(items))
	}
}
