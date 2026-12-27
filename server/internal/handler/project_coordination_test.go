package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The state matrix. Handler tests below cover the SQL that feeds it.
func TestCoordinationStates(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	ago := func(m int) pgtype.Timestamptz {
		return pgtype.Timestamptz{Time: now.Add(-time.Duration(m) * time.Minute), Valid: true}
	}
	id := func(b byte) pgtype.UUID { return pgtype.UUID{Bytes: [16]byte{b}, Valid: true} }
	text := func(s string) pgtype.Text { return pgtype.Text{String: s, Valid: true} }
	type row = db.ListProjectCoordinationNoticesRow
	base := row{ID: id(1), CommentID: id(2), RecipientAgentID: id(3), CreatedAt: ago(120)}
	read := func(status string, ended int) row {
		n := base
		n.AckID, n.AckAgentID, n.AckStatus, n.AckAt = id(4), id(3), status, ago(110)
		if ended >= 0 {
			n.AckCompletedAt = ago(ended)
		}
		return n
	}
	with := func(n row, edit func(*row)) row { edit(&n); return n }
	for name, c := range map[string]struct {
		row               row
		hidden, truncated bool
		state, basis      string
	}{
		"nothing received it":       {row: base, state: coordUndelivered, basis: "recorded"},
		"just sent":                 {row: with(base, func(n *row) { n.CreatedAt = ago(14) }), state: coordQueued, basis: "recorded"},
		"run still queued":          {row: with(base, func(n *row) { n.PendingID, n.PendingStatus, n.PendingAt = id(5), "queued", ago(119) }), state: coordQueued, basis: "recorded"},
		"being read":                {row: read("running", -1), state: coordWorking, basis: "recorded"},
		"reader failed":             {row: read("failed", 100), state: coordFailed, basis: "recorded"},
		"reader failed, retrying":   {row: with(read("failed", 100), func(n *row) { n.PendingID, n.PendingStatus, n.PendingAt = id(5), "queued", ago(99) }), state: coordQueued, basis: "recorded"},
		"reader cancelled":          {row: read("cancelled", 100), state: coordCancelled, basis: "recorded"},
		"ended 14 minutes ago":      {row: read("completed", 14), state: coordSettling, basis: "recorded"},
		"ended 15 minutes ago":      {row: read("completed", 15), state: coordNoResponse, basis: "inferred"},
		"no end time":               {row: read("completed", -1), state: coordUnknown, basis: "incomplete"},
		"truncated":                 {row: read("completed", 100), truncated: true, state: coordUnknown, basis: "incomplete"},
		"hidden reader":             {row: read("completed", 100), hidden: true, state: coordUnknown, basis: "incomplete"},
		"replied":                   {row: with(read("completed", 100), func(n *row) { n.ReplyID, n.ReplyAt = id(6), ago(101) }), state: coordAnswered, basis: "recorded"},
		"later request decided":     {row: with(read("completed", 100), func(n *row) { n.SupersededAt = ago(50) }), state: coordAnswered, basis: "recorded"},
		"subject closed afterwards": {row: with(base, func(n *row) { n.SubjectClosedAt = ago(50) }), state: coordAnswered, basis: "recorded"},
		"nobody to wake":            {row: with(base, func(n *row) { n.RecipientAgentID = pgtype.UUID{} }), state: coordNote, basis: "recorded"},
		"comment deleted":           {row: with(base, func(n *row) { n.CommentID = pgtype.UUID{} }), state: coordUnknown, basis: "incomplete"},
	} {
		if got := coordinationRequestState(c.row, now, c.hidden, c.truncated); got.state != c.state || got.basis != c.basis {
			t.Errorf("request, %s: got %+v, want %s/%s", name, got, c.state, c.basis)
		}
	}

	decided := func(decision, owner string, minutes int) row {
		return with(base, func(n *row) {
			n.Decision, n.NextOwnerType, n.NextOwnerID, n.DecidedAt = text(decision), text(owner), id(7), ago(minutes)
		})
	}
	successor := func(status string, started bool) row {
		return with(decided("request_changes", "agent", 60), func(n *row) {
			n.SuccessorID, n.SuccessorStatus, n.SuccessorCreatedAt = id(8), status, ago(59)
			if started {
				n.SuccessorStartedAt = ago(58)
			}
		})
	}
	for name, c := range map[string]struct {
		row    row
		hidden bool
		state  string
	}{
		"accept":                  {row: decided("accept", "agent", 60), state: coordNote},
		"no run":                  {row: decided("request_changes", "agent", 60), state: coordNoRun},
		"decided just now":        {row: decided("reassign", "agent", 5), state: coordQueued},
		"run started":             {row: successor("completed", true), state: coordAnswered},
		"run queued":              {row: successor("queued", false), state: coordQueued},
		"run cancelled unstarted": {row: successor("cancelled", false), state: coordNoRun},
		"later request":           {row: with(decided("request_changes", "agent", 60), func(n *row) { n.FollowupAt = ago(20) }), state: coordAnswered},
		"closed before decision":  {row: with(decided("request_changes", "agent", 60), func(n *row) { n.SubjectClosedAt = ago(70) }), state: coordNoRun},
		"hidden owner":            {row: decided("request_changes", "agent", 60), hidden: true, state: coordUnknown},
		"member":                  {row: decided("escalate", "member", 600), state: coordMember},
		"member replied":          {row: with(decided("escalate", "member", 600), func(n *row) { n.OwnerReplyAt = ago(20) }), state: coordAnswered},
	} {
		if got := coordinationDecisionState(c.row, now, c.hidden); got.state != c.state {
			t.Errorf("decision, %s: got %+v, want %s", name, got, c.state)
		}
	}
}

func readCoordination(t *testing.T, h *Handler, project, query, user string) projectCoordination {
	t.Helper()
	req := withURLParam(newRequest("GET", "/"+query, nil), "id", project)
	if user != "" {
		req.Header.Set("X-User-ID", user)
	}
	return testutil.Decode[projectCoordination](t, h.GetProjectCoordination, req, http.StatusOK)
}

type coordScene struct {
	project, manager, managerIssue, worker string
}

func newCoordScene(t *testing.T, mode string) coordScene {
	t.Helper()
	s := coordScene{project: dbfx.Project(t, "Coordination", testutil.Cols{"mode": mode}), manager: dbfx.Agent(t, "Coord manager", testRuntimeID), worker: dbfx.Agent(t, "Coord worker", testRuntimeID)}
	s.managerIssue = dbfx.Issue(t, "Manager log", testutil.Cols{"project_id": s.project, "assignee_type": "agent", "assignee_id": s.manager})
	dbfx.Exec(t, "UPDATE project SET manager_issue_id=$1, manager_agent_id=$2 WHERE id=$3", s.managerIssue, s.manager, s.project)
	return s
}

func (s coordScene) issue(t *testing.T, title string, extra testutil.Cols) string {
	cols := testutil.Cols{"project_id": s.project, "status": "in_progress", "assignee_type": "agent", "assignee_id": s.worker}
	for k, v := range extra {
		cols[k] = v
	}
	return dbfx.Issue(t, title, cols)
}

// request records one notice about issue on the manager log.
func (s coordScene) request(t *testing.T, issue string, at time.Time, extra testutil.Cols) (notice, comment string) {
	t.Helper()
	comment = dbfx.Comment(t, s.managerIssue, "SECRET PACKET TEXT", testutil.Cols{"author_type": "system", "author_id": "00000000-0000-0000-0000-000000000000", "created_at": at})
	cols := testutil.Cols{
		"id": testutil.Raw("gen_random_uuid()"), "workspace_id": testWorkspaceID, "issue_id": issue, "recipient_issue_id": s.managerIssue, "recipient_agent_id": s.manager,
		"recipient_role": "main-agent", "kind": "review", "dedupe_key": "coord:" + comment, "comment_id": comment, "thread_root_id": comment, "created_at": at,
	}
	for k, v := range extra {
		cols[k] = v
	}
	return dbfx.Insert(t, "decision_notice", cols), comment
}

func (s coordScene) read(t *testing.T, comment, status string, start time.Time, end any) string {
	t.Helper()
	return dbfx.Task(t, s.manager, testutil.Cols{
		"issue_id": s.managerIssue, "runtime_id": testRuntimeID, "status": status, "trigger_comment_id": comment,
		"delivered_comment_ids": testutil.Raw("ARRAY['" + comment + "']::uuid[]"), "created_at": start, "dispatched_at": start, "started_at": start, "completed_at": end,
	})
}

func exchangeByID(t *testing.T, c projectCoordination, id string) coordinationExchange {
	t.Helper()
	for _, e := range c.Exchanges {
		if e.ID == id {
			return *e
		}
	}
	t.Fatalf("no exchange %s in %+v", id, c.Exchanges)
	return coordinationExchange{}
}

func TestProjectCoordinationEvidenceAndChronology(t *testing.T) {
	s := newCoordScene(t, "development")
	now := time.Now().UTC().Truncate(time.Millisecond)
	ago := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }

	if empty := readCoordination(t, testHandler, s.project, "", ""); len(empty.Exchanges) != 0 || empty.Summary != (coordinationSummary{}) || empty.Truncated || empty.Restricted || len(empty.Conversations) != 0 {
		t.Fatalf("a quiet project reports activity %+v", empty)
	}

	lost, lostComment := s.request(t, s.issue(t, "Lost", nil), ago(60*24*3), nil)
	silentIssue := s.issue(t, "Silent", nil)
	silent, silentComment := s.request(t, silentIssue, ago(90), nil)
	silentRun := s.read(t, silentComment, "completed", ago(85), ago(80))
	answeredIssue := s.issue(t, "Answered", nil)
	replied, repliedComment := s.request(t, answeredIssue, ago(90), nil)
	replyRun := s.read(t, repliedComment, "completed", ago(85), ago(80))
	reply := dbfx.Comment(t, answeredIssue, "Looks right", testutil.Cols{"author_type": "agent", "author_id": s.manager, "source_task_id": replyRun, "created_at": ago(82)})
	failed, failedComment := s.request(t, s.issue(t, "Failed", nil), ago(90), nil)
	s.read(t, failedComment, "failed", ago(85), ago(70))

	decide := testutil.Cols{"decision": "request_changes", "rationale": "r", "next_action": "Rerun\n the  tests", "next_owner_type": "agent", "next_owner_id": s.worker, "decided_by_type": "agent", "decided_by_id": s.manager, "decided_at": ago(80)}
	stuckIssue := s.issue(t, "No run", nil)
	stuck, stuckComment := s.request(t, stuckIssue, ago(90), decide)
	s.read(t, stuckComment, "completed", ago(85), ago(79))
	// Work that was already running when the decision came proves nothing.
	dbfx.Task(t, s.worker, testutil.Cols{"issue_id": stuckIssue, "runtime_id": testRuntimeID, "status": "completed", "created_at": ago(100), "started_at": ago(100), "completed_at": ago(75)})
	restartedIssue := s.issue(t, "Restarted", nil)
	restarted, restartedComment := s.request(t, restartedIssue, ago(90), decide)
	s.read(t, restartedComment, "completed", ago(85), ago(79))
	action := dbfx.Comment(t, restartedIssue, "Rerun the tests\n\n"+fmt.Sprintf("<!-- notice-decision:%s -->", restarted), testutil.Cols{"author_type": "agent", "author_id": s.manager, "created_at": ago(79)})
	successor := dbfx.Task(t, s.worker, testutil.Cols{"issue_id": restartedIssue, "runtime_id": testRuntimeID, "status": "completed", "trigger_comment_id": action, "created_at": ago(78), "started_at": ago(77), "completed_at": ago(70)})

	// Assignment packets ask for no decision.
	dbfx.Insert(t, "decision_notice", testutil.Cols{"id": testutil.Raw("gen_random_uuid()"), "workspace_id": testWorkspaceID, "issue_id": stuckIssue, "recipient_issue_id": stuckIssue,
		"recipient_agent_id": s.worker, "recipient_role": "worker", "kind": "assigned", "dedupe_key": "coord-assigned:" + stuckIssue, "created_at": ago(500)})

	got := readCoordination(t, testHandler, s.project, "", "")
	for id, want := range map[string][2]string{
		"notice:" + lost: {coordUndelivered, "recorded"}, "notice:" + silent: {coordNoResponse, "inferred"}, "notice:" + replied: {coordAnswered, "recorded"},
		"notice:" + failed: {coordFailed, "recorded"}, "notice:" + stuck: {coordAnswered, "recorded"}, "decision:" + stuck: {coordNoRun, "recorded"}, "decision:" + restarted: {coordAnswered, "recorded"},
	} {
		if e := exchangeByID(t, got, id); e.State != want[0] || e.Basis != want[1] {
			t.Errorf("%s: got %s/%s, want %v", id, e.State, e.Basis, want)
		}
	}
	if got.Summary.Attention != 4 || got.Summary.Waiting != 0 || len(got.Exchanges) != 9 {
		t.Errorf("summary %+v with %d exchanges", got.Summary, len(got.Exchanges))
	}
	for i, e := range got.Exchanges {
		if i > 0 && e.At.Before(got.Exchanges[i-1].At) {
			t.Fatal("exchanges are not in time order")
		}
		for j, step := range e.Steps {
			if step.At == nil || j > 0 && step.At.Before(*e.Steps[j-1].At) {
				t.Fatalf("steps out of order %+v", e.Steps)
			}
		}
	}
	e := exchangeByID(t, got, "notice:"+silent)
	if e.From != silentIssue || e.To != s.managerIssue || !e.StateSince.Equal(ago(80)) || e.Comment.ID != silentComment || e.Comment.IssueID != s.managerIssue ||
		len(e.Steps) != 3 || e.Steps[1].Step != "read" || e.Steps[1].RunID != silentRun || e.Steps[1].Actor.Name != "Coord manager" || !e.Steps[1].At.Equal(ago(85)) || e.Steps[2].Step != "run_completed" {
		t.Errorf("request lifecycle %+v", e)
	}
	if m := exchangeByID(t, got, "message:"+reply); m.CauseID != "notice:"+replied || m.From != s.managerIssue || m.To != answeredIssue {
		t.Errorf("the reply is not tied to its request %+v", m)
	}
	d := exchangeByID(t, got, "decision:"+restarted)
	if d.From != s.managerIssue || d.To != restartedIssue || d.CauseID != "notice:"+restarted || d.Comment.ID != action || d.Comment.IssueID != restartedIssue || d.NextAction != "Rerun the tests" ||
		d.Actor.ID != s.manager || d.Steps[1].Step != "restarted" || d.Steps[1].RunID != successor || d.Steps[1].Actor.ID != s.worker {
		t.Errorf("decision lifecycle %+v", d)
	}
	if exchangeByID(t, got, "notice:"+lost).Comment.ID != lostComment {
		t.Error("the old unresolved request lost its link")
	}
	if len(got.Conversations) != 7 || got.LedgerSince == nil {
		t.Errorf("conversations %+v", got.Conversations)
	}
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), "SECRET") || strings.Contains(string(raw), "Looks right") {
		t.Error("comment text left the server")
	}
}

func TestProjectCoordinationLaterEvidenceResolves(t *testing.T) {
	s := newCoordScene(t, "development")
	now := time.Now().UTC()
	ago := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }
	twice := s.issue(t, "Asked twice", nil)
	first, _ := s.request(t, twice, ago(90), nil)
	s.request(t, twice, ago(60), testutil.Cols{"decision": "accept", "decided_by_type": "member", "decided_by_id": testUserID, "decided_at": ago(50)})
	closed := s.issue(t, "Closed later", testutil.Cols{"status": "done"})
	closedNotice, _ := s.request(t, closed, ago(90), nil)
	dbfx.Insert(t, "activity_log", testutil.Cols{"workspace_id": testWorkspaceID, "issue_id": closed, "action": "status_changed", "details": `{"from":"in_review","to":"done"}`, "created_at": ago(30)})
	// Finished before the notice: the decision is still owed.
	before := s.issue(t, "Done first", testutil.Cols{"status": "done"})
	dbfx.Insert(t, "activity_log", testutil.Cols{"workspace_id": testWorkspaceID, "issue_id": before, "action": "status_changed", "details": `{"from":"in_review","to":"done"}`, "created_at": ago(100)})
	owed, _ := s.request(t, before, ago(90), testutil.Cols{"kind": "done"})
	escalated := s.issue(t, "Needs a person", nil)
	person, _ := s.request(t, escalated, ago(90), testutil.Cols{"decision": "escalate", "next_owner_type": "member", "next_owner_id": testUserID, "decided_by_type": "agent", "decided_by_id": s.manager, "decided_at": ago(80)})

	got := readCoordination(t, testHandler, s.project, "", "")
	for id, want := range map[string][2]string{"notice:" + first: {coordAnswered, "later_decision"}, "notice:" + closedNotice: {coordAnswered, "subject_closed"}, "notice:" + owed: {coordUndelivered, ""}, "decision:" + person: {coordMember, ""}} {
		if e := exchangeByID(t, got, id); e.State != want[0] || e.Reason != want[1] {
			t.Errorf("%s: got %s/%s, want %v", id, e.State, e.Reason, want)
		}
	}
	if e := exchangeByID(t, got, "decision:"+person); e.To != "member:"+testUserID || got.Summary.Waiting != 1 {
		t.Errorf("escalation %+v, %+v", e, got.Summary)
	}
	dbfx.Comment(t, escalated, "Approved", testutil.Cols{"author_type": "member", "author_id": testUserID, "created_at": ago(10)})
	if e := exchangeByID(t, readCoordination(t, testHandler, s.project, "", ""), "decision:"+person); e.State != coordAnswered {
		t.Errorf("a member's reply did not end the wait: %+v", e)
	}
}

func TestProjectCoordinationLineageAndWaits(t *testing.T) {
	s := newCoordScene(t, "development")
	now := time.Now().UTC()
	from, to := s.issue(t, "Source", nil), s.issue(t, "Target", nil)
	writer := dbfx.Task(t, s.worker, testutil.Cols{"issue_id": from, "runtime_id": testRuntimeID, "status": "completed", "started_at": now.Add(-time.Hour), "completed_at": now.Add(-30 * time.Minute)})
	cross := dbfx.Comment(t, to, "For your information", testutil.Cols{"author_type": "agent", "author_id": s.worker, "source_task_id": writer})
	dbfx.Comment(t, from, "On its own issue", testutil.Cols{"author_type": "agent", "author_id": s.worker, "source_task_id": writer})
	// A mention in prose has no recorded sender run, so nothing is claimed.
	dbfx.Comment(t, to, "[@Source](mention://issue/"+from+")", testutil.Cols{"author_type": "member", "author_id": testUserID})
	child := s.issue(t, "Delegated", nil)
	run := dbfx.Task(t, s.worker, testutil.Cols{"issue_id": child, "runtime_id": testRuntimeID, "status": "deferred", "fire_at": now.Add(time.Hour), "delegated_from_task_id": writer})
	foreign := dbfx.Issue(t, "Elsewhere")
	h := *testHandler
	h.Compute = NewComputeStore()
	job := func(id, issue, status string) ComputeJob {
		j := computeJobFixture(id, issue, status)
		j.OwnerAgentID = s.worker
		return j
	}
	h.Compute.apply(computeReport{WorkspaceID: testWorkspaceID, DaemonID: "coordination", Jobs: []ComputeJob{job("held", to, "queued"), job("busy", to, "running"), job("other", foreign, "queued")}})

	got := readCoordination(t, &h, s.project, "", "")
	if len(got.Exchanges) != 2 {
		t.Fatalf("exchanges %+v", got.Exchanges)
	}
	if e := exchangeByID(t, got, "message:"+cross); e.From != from || e.To != to || e.State != coordNote {
		t.Errorf("message %+v", e)
	}
	if e := exchangeByID(t, got, "dispatch:"+run); e.From != from || e.To != child || e.State != coordNote {
		t.Errorf("dispatch %+v", e)
	}
	kinds := map[string]string{}
	for _, w := range got.Waits {
		kinds[w.Kind] = w.IssueID
	}
	if len(got.Waits) != 2 || kinds["compute"] != to || kinds["scheduled"] != child || got.Summary.Waiting != 2 || got.Summary.Attention != 0 {
		t.Errorf("waits %+v, summary %+v", got.Waits, got.Summary)
	}
	for _, c := range got.Conversations {
		if c.ID == foreign {
			t.Error("a job of another project added a conversation")
		}
	}
}

func TestProjectCoordinationWaitCap(t *testing.T) {
	s := newCoordScene(t, "development")
	issue := s.issue(t, "Waiting work", nil)
	dbfx.Exec(t, `INSERT INTO agent_task_queue (agent_id, issue_id, runtime_id, status, fire_at)
		SELECT $1, $2, $3, 'deferred', now()+interval '1 hour' FROM generate_series(1, $4::integer)`, s.worker, issue, testRuntimeID, maxCoordinationEvents+1)
	t.Cleanup(func() { dbfx.Exec(t, `DELETE FROM agent_task_queue WHERE issue_id=$1`, issue) })
	got := readCoordination(t, testHandler, s.project, "", "")
	if !got.Truncated || len(got.Waits) != maxCoordinationEvents {
		t.Fatalf("wait cap: truncated=%v, rows=%d", got.Truncated, len(got.Waits))
	}
}

func TestProjectCoordinationAccess(t *testing.T) {
	private, owner, plain := privateAgentTestFixture(t)
	s := newCoordScene(t, "development")
	s.manager = private
	issue := s.issue(t, "Subject", nil)
	at := time.Now().UTC().Add(-2 * time.Hour)
	notice, _ := s.request(t, issue, at, testutil.Cols{"next_action": "PRIVATE PLAN", "decision": "request_changes", "next_owner_type": "agent", "next_owner_id": private,
		"decided_by_type": "agent", "decided_by_id": private, "decided_at": at.Add(time.Minute)})
	open, openComment := s.request(t, issue, at.Add(5*time.Minute), nil)
	run := s.read(t, openComment, "completed", at.Add(6*time.Minute), at.Add(7*time.Minute))
	dbfx.Comment(t, issue, "x", testutil.Cols{"author_type": "agent", "author_id": private, "source_task_id": run})

	// Everyone else sees that a request exists, and nothing about the reader.
	got := readCoordination(t, testHandler, s.project, "", plain)
	raw, _ := json.Marshal(got)
	for _, secret := range []string{private, run, "PRIVATE PLAN", "private-agent"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("response leaks %q", secret)
		}
	}
	if e := exchangeByID(t, got, "notice:"+open); !got.Restricted || e.State != coordUnknown || e.Reason != "restricted" || got.Summary.Attention != 0 || len(got.Runs) != 0 {
		t.Errorf("hidden reader was judged: %+v, %+v", e, got.Summary)
	}
	if e := exchangeByID(t, got, "decision:"+notice); e.Actor.Type != "hidden" || e.Actor.ID != "" {
		t.Errorf("hidden decider %+v", e.Actor)
	}
	if visible := readCoordination(t, testHandler, s.project, "", owner); visible.Restricted || exchangeByID(t, visible, "notice:"+open).State != coordAnswered {
		t.Error("the agent's owner should see its receipt")
	}

	foreign := dbfx.Workspace(t, "Other coordination", "other-coordination")
	other := dbfx.Project(t, "Other", testutil.Cols{"workspace_id": foreign})
	call := func(project, query string, want int) {
		testutil.Call(t, testHandler.GetProjectCoordination, withURLParam(newRequest("GET", "/"+query, nil), "id", project)).Want(want)
	}
	call(other, "", http.StatusNotFound)
	call("bad", "", http.StatusBadRequest)
	call(s.project, "?window=1y", http.StatusBadRequest)
	req := withURLParam(newRequest("GET", "/", nil), "id", other)
	req.Header.Set("X-Workspace-ID", foreign)
	testutil.Call(t, testHandler.GetProjectCoordination, req).Want(http.StatusNotFound)
}

func TestProjectCoordinationResearchAndCap(t *testing.T) {
	s := newCoordScene(t, "research")
	now := time.Now().UTC()
	rootIssue := s.issue(t, "Root issue", nil)
	node := func(title, issue, parent string) string {
		cols := testutil.Cols{"workspace_id": testWorkspaceID, "project_id": s.project, "relation_type": "ROOT", "title": title}
		if issue != "" {
			cols["issue_id"] = issue
		}
		if parent != "" {
			cols["relation_type"], cols["parent_node_id"], cols["gate_id"] = "AND", parent, testutil.Raw("gen_random_uuid()")
		}
		return dbfx.Insert(t, "proposition_nodes", cols)
	}
	root := node("Root claim", rootIssue, "")
	middle := node("No conversation", "", root)
	leafIssue := s.issue(t, "Leaf issue", nil)
	leaf := node("Leaf claim", leafIssue, middle)
	work := s.issue(t, "Leaf work", testutil.Cols{"parent_issue_id": leafIssue})
	s.request(t, work, now.Add(-time.Hour), nil)

	got := readCoordination(t, testHandler, s.project, "?window=7d", "")
	byID := map[string]*coordConversation{}
	for _, c := range got.Conversations {
		byID[c.ID] = c
	}
	if len(byID) != 4 || byID[s.managerIssue].Kind != "manager" || byID[work].Kind != "issue" || byID[work].NodeID != leaf || byID[work].ParentID != leafIssue ||
		byID[leafIssue].Kind != "node" || byID[leafIssue].Title != "Leaf claim" || byID[leafIssue].ParentID != rootIssue || byID[rootIssue].NodeID != root {
		t.Fatalf("research conversations %s", mustJSON(got.Conversations))
	}

	// A read, ended and unanswered request is not judged once rows were cut.
	_, comment := s.request(t, work, now.Add(-50*time.Minute), nil)
	s.read(t, comment, "completed", now.Add(-49*time.Minute), now.Add(-48*time.Minute))
	dbfx.Exec(t, `INSERT INTO decision_notice (id, workspace_id, issue_id, recipient_issue_id, recipient_agent_id, recipient_role, kind, dedupe_key, comment_id, created_at)
		SELECT gen_random_uuid(), $1, $2, $3, $4, 'main-agent', 'review', 'coord-cap:' || n, gen_random_uuid(), now() - interval '40 minutes' FROM generate_series(1, 400) n`,
		testWorkspaceID, work, s.managerIssue, s.manager)
	t.Cleanup(func() { dbfx.Exec(t, `DELETE FROM decision_notice WHERE recipient_issue_id = $1`, s.managerIssue) })
	start := time.Now()
	got = readCoordination(t, testHandler, s.project, "", "")
	t.Logf("400 open requests: %s", time.Since(start))
	if !got.Truncated || len(got.Exchanges) != maxCoordinationNotices {
		t.Fatalf("truncated %v with %d exchanges", got.Truncated, len(got.Exchanges))
	}
	for _, e := range got.Exchanges {
		if e.State == coordNoResponse {
			t.Fatal("inferred a missing response from truncated data")
		}
	}
}

func mustJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}
