package handler

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// TestNoticeReplay loads exported issues into the test database, fires their
// real events and writes the notices the manager would receive. It uses only
// entry points older revisions also have, so the same file can be copied into
// an earlier checkout to compare prompts.
//
// MULTICA_NOTICE_REPLAY names a directory holding cases.json, a list of
// {"key","event"}, and `multica ... --output json` exports named
// <key>.issue.json, <key>.comments.json and <key>.runs.json. Results go to
// MULTICA_NOTICE_REPLAY_OUT.
func TestNoticeReplay(t *testing.T) {
	dir, out := os.Getenv("MULTICA_NOTICE_REPLAY"), os.Getenv("MULTICA_NOTICE_REPLAY_OUT")
	if dir == "" || out == "" {
		t.Skip("set MULTICA_NOTICE_REPLAY and MULTICA_NOTICE_REPLAY_OUT to replay exported issues")
	}
	load := func(name string, dest any) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err == nil {
			err = json.Unmarshal(raw, dest)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	var cases []struct{ Key, Event, Parent string }
	load("cases.json", &cases)
	type issueExport struct{ Title, Description, Status string }
	type result struct {
		Key, Event, Notice                                         string
		Notices, Threads, RunsAfterRepeat, RunsAfterLostWakeRepeat int
	}
	var results []result
	for _, c := range cases {
		t.Run(c.Key+"/"+c.Event, func(t *testing.T) {
			project := dbfx.Project(t, "multica")
			manager := dbfx.Agent(t, "PM", testRuntimeID)
			worker := dbfx.Agent(t, "worker-"+c.Key, testRuntimeID)
			cleanupManagerRuntime(t, project)
			testutil.Call(t, testHandler.SetProjectManager, projectManagerRequest("PUT", project, "/manager", map[string]any{"manager_agent_id": manager})).Want(http.StatusOK)
			pm := projectManagerIssueID(t, project)
			var src issueExport
			load(c.Key+".issue.json", &src)
			cols := testutil.Cols{"project_id": project, "status": "in_progress", "assignee_type": "agent", "assignee_id": worker, "description": src.Description}
			if c.Parent != "" {
				var p issueExport
				load(c.Parent+".issue.json", &p)
				cols["parent_issue_id"] = dbfx.Issue(t, p.Title, testutil.Cols{"project_id": project, "status": "in_progress", "description": p.Description})
			}
			issue := dbfx.Issue(t, src.Title, cols)
			watch := newDeliveryWatch(t, map[string]string{pm: "PM", issue: "issue"})
			_ = watch
			var comments []struct {
				ID, Content, Type string
				AuthorType        string `json:"author_type"`
				ParentID          string `json:"parent_id"`
				CreatedAt         string `json:"created_at"`
			}
			load(c.Key+".comments.json", &comments)
			ids := map[string]string{}
			for _, m := range comments {
				cc := testutil.Cols{"author_type": m.AuthorType, "created_at": m.CreatedAt}
				switch m.AuthorType {
				case "agent":
					cc["author_id"] = worker
				case "member":
					cc["author_id"] = testUserID
				default:
					continue
				}
				if p := ids[m.ParentID]; p != "" {
					cc["parent_id"] = p
				}
				ids[m.ID] = dbfx.Comment(t, issue, m.Content, cc)
			}
			var runs []struct {
				Status      string
				CreatedAt   string `json:"created_at"`
				CompletedAt string `json:"completed_at"`
			}
			load(c.Key+".runs.json", &runs)
			for _, r := range runs {
				if r.CompletedAt == "" {
					continue
				}
				dbfx.Task(t, worker, testutil.Cols{"issue_id": issue, "runtime_id": testRuntimeID, "status": r.Status, "created_at": r.CreatedAt, "started_at": r.CreatedAt, "completed_at": r.CompletedAt})
			}

			fire := func() {
				t.Helper()
				if strings.HasPrefix(c.Event, "run_") {
					var task string
					dbfx.QueryRow(t, `SELECT id FROM agent_task_queue WHERE issue_id = $1 AND status = $2 ORDER BY created_at DESC LIMIT 1`, issue, strings.TrimPrefix(c.Event, "run_")).Scan(&task)
					if _, err := testHandler.NotifyManagerOfRunEnd(t.Context(), task, strings.TrimPrefix(c.Event, "run_")); err != nil {
						t.Fatal(err)
					}
					return
				}
				dbfx.Exec(t, `UPDATE issue SET status = $2 WHERE id = $1`, issue, c.Event)
				row, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(issue))
				if err != nil {
					t.Fatal(err)
				}
				if _, err := testHandler.NotifyManagerOfIssueDelivery(t.Context(), issueToResponse(row, "DEMO1"), "in_progress", "member", testUserID); err != nil {
					t.Fatal(err)
				}
			}
			managerRuns := func() int {
				return dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND status = 'queued'`, pm)
			}
			fire()
			r := result{Key: c.Key, Event: c.Event, Notice: lastSystemComment(t, pm)}
			fire()
			r.RunsAfterRepeat = managerRuns()
			dbfx.Exec(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, pm)
			fire()
			r.RunsAfterLostWakeRepeat = managerRuns()
			// The issue is sent back and blocks: a second event on the same work.
			dbfx.Exec(t, `UPDATE issue SET revision = revision + 1 WHERE id = $1`, issue)
			if c.Event = "blocked"; r.Event == "blocked" {
				c.Event = "in_review"
			}
			fire()
			r.Notices = dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id = $1`, pm)
			r.Threads = dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id = $1 AND parent_id IS NULL`, pm)
			results = append(results, r)
		})
	}
	raw, err := json.MarshalIndent(results, "", " ")
	if err == nil {
		err = os.WriteFile(out, raw, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}
