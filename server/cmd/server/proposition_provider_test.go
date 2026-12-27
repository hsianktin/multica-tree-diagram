package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/daemon"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	propositionProviderArg = "proposition-test-provider"
	propositionReply       = "Scoped completion text for the node only"
	propositionFailure     = "Fake provider rejected this node turn"
	ordinaryIssueReply     = "Ordinary agent reply to the backing issue"
)

type propositionProviderCapture struct {
	Prompt        string
	Brief         string
	CommentStatus int
	CommentError  string
}

func TestPropositionProviderReplyDelivery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake OpenCode launcher uses a shell script")
	}
	dir := t.TempDir()
	t.Setenv(cli.TaskConfigRootEnv, filepath.Join(dir, "cli"))
	if err := cli.SaveCLIConfig(cli.CLIConfig{Token: testToken}); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string, perms os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), perms); err != nil {
			t.Fatal(err)
		}
	}
	write("opencode", `#!/bin/sh
case "$1" in
  --version|-v) echo "1.17.7" ;;
  run) exec "$PROPOSITION_TEST_BINARY" proposition-test-provider ;;
esac
`, 0o755)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	// Gate the daemon at either side of claim without replacing the production
	// queue, claim handlers or provider execution.
	var holdClaim, holdStart atomic.Bool
	resumeStart := make(chan struct{})
	daemonServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/daemon/ws" {
			// Use the production HTTP fallback so the test can gate claims.
			http.NotFound(w, r)
			return
		}
		if holdClaim.Load() && strings.HasSuffix(r.URL.Path, "/tasks/claim") {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"task":null,"tasks":[]}`)
			return
		}
		if holdStart.Load() && strings.HasPrefix(r.URL.Path, "/api/daemon/tasks/") && strings.HasSuffix(r.URL.Path, "/start") {
			select {
			case <-resumeStart:
			case <-r.Context().Done():
				return
			}
		}
		testServer.Config.Handler.ServeHTTP(w, r)
	}))
	defer daemonServer.Close()

	daemonID := uuid.NewString()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	runner := daemon.New(daemon.Config{
		ServerBaseURL: daemonServer.URL, DaemonID: daemonID, DeviceName: "Proposition replay",
		CLIVersion: "0.0.0-test", Agents: map[string]daemon.AgentEntry{"opencode": {Path: filepath.Join(dir, "opencode")}},
		WorkspacesRoot: filepath.Join(dir, "workspaces"), PollInterval: 100 * time.Millisecond,
		HeartbeatInterval: time.Minute, AgentTimeout: 5 * time.Second, MaxConcurrentTasks: 1,
	}, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	stopped := make(chan error, 1)
	go func() { stopped <- runner.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case err := <-stopped:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Error("daemon did not stop")
		}
	}()
	wait := func(description string, ready func() bool) {
		t.Helper()
		ticker := time.NewTicker(25 * time.Millisecond)
		defer ticker.Stop()
		for !ready() {
			select {
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %s", description)
			case <-ticker.C:
			}
		}
	}
	var runtimeID string
	wait("the daemon's OpenCode registration", func() bool {
		err := testPool.QueryRow(ctx, `SELECT id::text FROM agent_runtime
			WHERE daemon_id = $1 AND workspace_id = $2 AND provider = 'opencode' AND status = 'online'`, daemonID, testWorkspaceID).Scan(&runtimeID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			t.Fatal(err)
		}
		return err == nil
	})

	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Proposition provider replay", testutil.Cols{"mode": "research"})
	cleanupPropositionProject(t, project)
	agent := f.Agent(t, "Proposition provider agent", runtimeID, testutil.Cols{
		"visibility": "workspace", "permission_mode": "public_to",
	})
	const description = "Bound the loss using the corrected variance estimate."
	issue := f.Issue(t, "Proposition replay backing issue", testutil.Cols{"description": description, "project_id": project, "assignee_id": agent, "assignee_type": "agent"})
	env, err := json.Marshal(map[string]string{
		"PROPOSITION_TEST_BINARY": executable, "PROPOSITION_TEST_DIR": dir,
		"PROPOSITION_TEST_ISSUE": issue, "MULTICA_TERMINAL_MODE": "0",
	})
	if err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE agent SET custom_env = $1 WHERE id = $2", env, agent)
	projectPath := "/api/projects/" + project
	issuePath := "/api/issues/" + issue
	call := func(method, path, body string, want int, out any) {
		t.Helper()
		propositionRequest(t, method, path, testWorkspaceID, body, want, out)
	}
	var node propositionNodeWrite
	call("POST", projectPath+"/nodes", fmt.Sprintf(`{"title":"Scoped","issue_id":%q}`, issue), 201, &node)
	nodeID := node.Node.ID.String()
	nodeHistory := func() []db.NodeMessage {
		t.Helper()
		var history []db.NodeMessage
		call("GET", projectPath+"/messages?node_id="+nodeID, "", 200, &history)
		return history
	}
	type issueComment struct {
		Content    string
		AuthorType string `json:"author_type"`
		ParentID   string `json:"parent_id"`
	}
	issueComments := func() []issueComment {
		t.Helper()
		var comments []issueComment
		call("GET", issuePath+"/comments", "", 200, &comments)
		return comments
	}
	readCapture := func(taskID, wantStatus string) propositionProviderCapture {
		t.Helper()
		wait(taskID+" to become "+wantStatus, func() bool {
			var status, errorText string
			if err := testPool.QueryRow(ctx, "SELECT status, coalesce(error, '') FROM agent_task_queue WHERE id = $1", taskID).Scan(&status, &errorText); err != nil {
				t.Fatal(err)
			}
			if (status == "completed" || status == "failed") && status != wantStatus {
				t.Fatalf("task %s ended as %s: %s", taskID, status, errorText)
			}
			return status == wantStatus
		})
		body, err := os.ReadFile(filepath.Join(dir, taskID+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var captured propositionProviderCapture
		if err := json.Unmarshal(body, &captured); err != nil {
			t.Fatal(err)
		}
		return captured
	}
	launchNode := func(mode, wantStatus string) propositionProviderCapture {
		t.Helper()
		write("mode", mode, 0o600)
		var launch struct {
			ID string `json:"task_id"`
		}
		call("POST", projectPath+"/nodes/"+nodeID+"/runs", "{}", 201, &launch)
		captured := readCapture(launch.ID, wantStatus)
		if strings.Count(captured.Prompt, description) != 1 || !strings.Contains(captured.Prompt, "multica issue comment list "+issue) {
			t.Fatalf("node prompt missing issue context: %s", captured.Prompt)
		}
		if !strings.Contains(captured.Brief, "multica project tree run "+project+" <node-id>") {
			t.Fatalf("missing Research CLI instructions in provider brief: %s", captured.Brief)
		}
		if !strings.Contains(captured.Prompt, "multica project consensus list") || strings.Contains(captured.Prompt, "## Research result review") {
			t.Fatalf("wrong consensus or reporting guidance for worker: %s", captured.Prompt)
		}
		for _, entry := range []struct{ name, body string }{{"prompt", captured.Prompt}, {"runtime brief", captured.Brief}} {
			if !strings.Contains(entry.body, nodeID) || !strings.Contains(entry.body, "final assistant message") ||
				strings.Contains(entry.body, "multica issue comment add") {
				t.Fatalf("incorrect node %s:\n%s", entry.name, entry.body)
			}
		}
		return captured
	}

	if captured := launchNode("node", "completed"); captured.CommentStatus != http.StatusConflict ||
		!strings.Contains(captured.CommentError, "for delivery to the node conversation") ||
		strings.Contains(captured.Prompt, "## Project Tree conversation") {
		t.Fatalf("expected the empty-history node prompt and a scoped rejection, got %d %q\n%s", captured.CommentStatus, captured.CommentError, captured.Prompt)
	}
	history := nodeHistory()
	if len(history) != 1 || history[0].NodeID != node.Node.ID || history[0].Role != "agent" || history[0].Content != propositionReply {
		t.Fatalf("node completion history: %+v", history)
	}
	var mainHistory []db.NodeMessage
	call("GET", projectPath+"/messages", "", 200, &mainHistory)
	if len(mainHistory) != 0 || len(issueComments()) != 0 {
		t.Fatal("node reply escaped to Main Agent or the backing issue before sync")
	}

	captured := launchNode("fail", "failed")
	if !strings.Contains(captured.Prompt, propositionReply) || !strings.Contains(captured.Prompt, "> Prefer paired evidence") {
		t.Fatal("node continuation missed the previously delivered reply or saved memory")
	}
	history = nodeHistory()
	if len(history) != 2 || history[1].NodeID != node.Node.ID || history[1].Role != "agent" ||
		!strings.Contains(history[1].Content, propositionFailure) {
		t.Fatalf("node failure history: %+v", history)
	}
	call("GET", projectPath+"/messages", "", 200, &mainHistory)
	if comments := issueComments(); len(comments) != 0 || len(mainHistory) != 0 {
		t.Fatalf("node failure escaped its conversation: issue comments %+v, Main Agent history %+v", comments, mainHistory)
	}

	write("mode", "issue", 0o600)
	var ordinary struct{ ID string }
	call("POST", issuePath+"/rerun", "{}", 202, &ordinary)
	captured = readCapture(ordinary.ID, "completed")
	if !strings.Contains(captured.Brief, "Final results MUST be delivered via `multica issue comment add`") ||
		!strings.Contains(captured.Prompt, "multica project tree messages "+project+" "+nodeID) ||
		!strings.Contains(captured.Prompt, "> Prefer paired evidence") || !strings.Contains(captured.Prompt, "Consider sending a chat update") ||
		strings.Count(captured.Prompt, propositionReply) != 1 || !strings.Contains(captured.Prompt, history[0].ID.String()) ||
		strings.Contains(captured.Brief, nodeID) || captured.CommentStatus != 201 {
		t.Fatalf("ordinary issue workflow was lost, comment status %d\n%s\n%s", captured.CommentStatus, captured.Prompt, captured.Brief)
	}
	comments := issueComments()
	if len(comments) != 1 || comments[0].Content != ordinaryIssueReply || comments[0].AuthorType != "agent" {
		t.Fatalf("ordinary issue comments: %+v", comments)
	}
	if history := nodeHistory(); len(history) != 2 {
		t.Fatalf("ordinary issue run changed the node conversation: %+v", history)
	}

	syncBody := fmt.Sprintf(`{"node_id":%q,"source_message_id":%q,"sync_to_main":true}`, nodeID, history[0].ID.String())
	t.Run("concurrent saved result sync", func(t *testing.T) {
		for _, name := range []string{"first", "retry"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				var synced db.NodeMessage
				propositionRequest(t, "POST", projectPath+"/steer", testWorkspaceID, syncBody, 201, &synced)
				if synced.NodeID.Valid || synced.SourceNodeID != node.Node.ID || synced.Role != "agent" ||
					synced.Content != propositionReply || !synced.SyncedToMain {
					t.Fatalf("unexpected synced result: %+v", synced)
				}
			})
		}
	})
	call("GET", projectPath+"/messages", "", 200, &mainHistory)
	if len(mainHistory) != 1 || mainHistory[0].SourceNodeID != node.Node.ID || mainHistory[0].Content != propositionReply {
		t.Fatalf("explicit sync did not share the reply with Main Agent: %+v", mainHistory)
	}
	if comments := issueComments(); len(comments) != 1 || comments[0].Content != ordinaryIssueReply {
		t.Fatalf("explicit sync changed the backing-issue comments: %+v", comments)
	}
	if scoped := nodeHistory(); len(scoped) != 2 || scoped[0].ID != history[0].ID || !scoped[0].SyncedToMain {
		t.Fatalf("explicit sync replaced or duplicated the source reply: %+v", scoped)
	}
	syncAttribution := "Synced from node " + nodeID

	authorEmail := "proposition-issue-comment-author@example.test"
	author := f.User(t, "Ordinary Comment Author", authorEmail)
	f.Member(t, testWorkspaceID, author, "admin")
	f.Insert(t, "agent_invocation_target", testutil.Cols{"agent_id": agent, "target_type": "member", "target_id": author})
	authorToken, err := generateTestJWT(author, authorEmail, "Ordinary Comment Author")
	if err != nil {
		t.Fatal(err)
	}
	write("mode", "mixed", 0o600)
	for _, nodeStatus := range []string{"queued", "dispatched"} {
		t.Logf("replaying an ordinary issue mention while the node run is %s", nodeStatus)
		taskCountQuery := "SELECT count(*) FROM agent_task_queue WHERE issue_id = $1"
		wantTaskCount := f.Count(t, taskCountQuery, issue) + 2
		nodeCount, commentCount := len(nodeHistory()), len(issueComments())
		holdClaim.Store(nodeStatus == "queued")
		holdStart.Store(nodeStatus == "dispatched")
		var launch struct {
			ID string `json:"task_id"`
		}
		call("POST", projectPath+"/nodes/"+nodeID+"/runs", "{}", 201, &launch)
		var before db.AgentTaskQueue
		queries := db.New(testPool)
		wait("the node run to be "+nodeStatus, func() bool {
			var err error
			before, err = queries.GetAgentTask(ctx, toPgUUID(t, launch.ID))
			if err != nil {
				t.Fatal(err)
			}
			return before.Status == nodeStatus
		})

		instruction := "Backing issue request posted while the node run is " + nodeStatus
		content := fmt.Sprintf("[@Proposition provider agent](mention://agent/%s) %s", agent, instruction)
		req := testutil.JSONRequest("POST", issuePath+"/comments", map[string]string{"content": content}).WithContext(ctx)
		testutil.WithHeaders(req, "Authorization", "Bearer "+authorToken, "X-Workspace-ID", testWorkspaceID)
		var mention struct {
			ID              string
			TriggerOutcomes []struct {
				Status     string
				ReasonCode string `json:"reason_code"`
			} `json:"trigger_outcomes"`
		}
		testutil.Call(t, testServer.Config.Handler.ServeHTTP, req).Want(201).JSON(&mention)
		if len(mention.TriggerOutcomes) != 1 || mention.TriggerOutcomes[0].Status != "queued" {
			t.Fatalf("ordinary mention should durably enqueue: %+v", mention)
		}
		var ordinaryID string
		if err := testPool.QueryRow(ctx, `
			SELECT id::text FROM agent_task_queue
			WHERE issue_id = $1 AND agent_id = $2 AND trigger_comment_id = $3 AND status = 'queued'
		`, issue, agent, mention.ID).Scan(&ordinaryID); err != nil {
			t.Fatalf("find queued ordinary mention task: %v", err)
		}
		if ordinaryID == launch.ID {
			t.Fatal("ordinary mention took over the node run")
		}
		nodeAfterMention, err := queries.GetAgentTask(ctx, before.ID)
		if err != nil || nodeAfterMention.Status != nodeStatus {
			t.Fatalf("node left %s before the test released it: status=%s err=%v", nodeStatus, nodeAfterMention.Status, err)
		}

		if nodeStatus == "queued" {
			holdClaim.Store(false)
		} else {
			close(resumeStart)
		}
		nodeCapture := readCapture(launch.ID, "completed")
		ordinaryCapture := readCapture(ordinaryID, "completed")
		if !strings.Contains(nodeCapture.Prompt, nodeID) || !strings.Contains(nodeCapture.Prompt, ordinaryIssueReply) ||
			strings.Contains(nodeCapture.Prompt+nodeCapture.Brief, instruction) ||
			strings.Contains(nodeCapture.Prompt, syncAttribution) || nodeCapture.CommentStatus != http.StatusConflict {
			t.Fatalf("node run crossed the issue boundary: comment status %d (%s)\n%s", nodeCapture.CommentStatus, nodeCapture.CommentError, nodeCapture.Prompt)
		}
		if !strings.Contains(ordinaryCapture.Prompt, instruction) || !strings.Contains(ordinaryCapture.Prompt, mention.ID) ||
			!strings.Contains(ordinaryCapture.Prompt, nodeID) || !strings.Contains(ordinaryCapture.Prompt, propositionReply) ||
			strings.Contains(ordinaryCapture.Brief, nodeID) || ordinaryCapture.CommentStatus != http.StatusCreated {
			t.Fatalf("ordinary run missed its own instruction or replied on the wrong surface: comment status %d (%s)", ordinaryCapture.CommentStatus, ordinaryCapture.CommentError)
		}

		nodeTask, err := queries.GetAgentTask(ctx, before.ID)
		if err != nil {
			t.Fatal(err)
		}
		ordinaryTask, err := queries.GetAgentTask(ctx, toPgUUID(t, ordinaryID))
		if err != nil {
			t.Fatal(err)
		}
		if nodeTask.OriginatorUserID.String() != testUserID || nodeTask.AccountableUserID != nodeTask.OriginatorUserID ||
			nodeTask.TriggerCommentID.Valid || len(nodeTask.CoalescedCommentIds)+len(nodeTask.DeliveredCommentIds) != 0 ||
			!slices.Equal(nodeTask.RuntimeConnectedApps, before.RuntimeConnectedApps) ||
			!slices.Equal(nodeTask.RuntimeMcpOverlay, before.RuntimeMcpOverlay) {
			t.Fatalf("node run changed its attribution, apps, or comment receipt: %+v", nodeTask)
		}
		if ordinaryTask.OriginatorUserID.String() != author || ordinaryTask.AccountableUserID != ordinaryTask.OriginatorUserID ||
			ordinaryTask.TriggerCommentID.String() != mention.ID || len(ordinaryTask.DeliveredCommentIds) != 1 ||
			ordinaryTask.DeliveredCommentIds[0] != ordinaryTask.TriggerCommentID {
			t.Fatalf("ordinary run missed its attribution or comment receipt: %+v", ordinaryTask)
		}
		history := nodeHistory()
		if len(history) != nodeCount+1 || history[nodeCount].Content != propositionReply || history[nodeCount].Role != "agent" {
			t.Fatalf("node reply was not isolated: %+v", history)
		}
		comments := issueComments()
		if len(comments) != commentCount+2 || comments[commentCount+1].Content != ordinaryIssueReply ||
			comments[commentCount+1].AuthorType != "agent" || comments[commentCount+1].ParentID != mention.ID {
			t.Fatalf("issue reply was not isolated: %+v", comments)
		}
		if taskCount := f.Count(t, taskCountQuery, issue); taskCount != wantTaskCount {
			t.Fatalf("expected %d runs without a duplicate follow-up, got %d", wantTaskCount, taskCount)
		}
	}

	t.Run("Main Agent startup with saved results", func(t *testing.T) {
		write("mode", "capture", 0o600)
		var launch struct {
			ID     string
			TaskID string `json:"task_id"`
		}
		siblingIssue := f.Issue(t, "Sibling backing issue", testutil.Cols{
			"project_id": project, "assignee_id": agent, "assignee_type": "agent",
		})
		var sibling propositionNodeWrite
		call("POST", projectPath+"/nodes/"+nodeID+"/branches",
			fmt.Sprintf(`{"title":"Sibling","relation_type":"AND","issue_id":%q}`, siblingIssue), 201, &sibling)
		siblingID := sibling.Node.ID.String()
		call("POST", projectPath+"/nodes/"+siblingID+"/runs", "{}", 201, &launch)
		siblingPrompt := readCapture(launch.TaskID, "completed").Prompt
		if !strings.Contains(siblingPrompt, "conversation for node "+siblingID) ||
			strings.Contains(siblingPrompt, "Prefer paired evidence") || strings.Contains(siblingPrompt, description) || strings.Contains(siblingPrompt, ordinaryIssueReply) ||
			strings.Contains(siblingPrompt, propositionReply) || strings.Contains(siblingPrompt, syncAttribution) {
			t.Fatalf("sibling node startup crossed conversation scope:\n%s", siblingPrompt)
		}

		manager := f.Agent(t, "Main Agent", runtimeID, testutil.Cols{
			"visibility": "workspace", "permission_mode": "public_to", "custom_env": env,
		})
		managerIssue := f.Issue(t, "Manager coordination", testutil.Cols{
			"project_id": project, "assignee_id": manager, "assignee_type": "agent",
		})
		f.Exec(t, "UPDATE project SET manager_issue_id = $1, manager_agent_id = $2 WHERE id = $3", managerIssue, manager, project)

		syncAs := func(messageID, token string) db.NodeMessage {
			t.Helper()
			req := testutil.JSONRequest("POST", projectPath+"/steer", map[string]any{
				"node_id": nodeID, "source_message_id": messageID, "sync_to_main": true,
			})
			testutil.WithHeaders(req, "Authorization", "Bearer "+token, "X-Workspace-ID", testWorkspaceID)
			var mirror db.NodeMessage
			testutil.Call(t, testServer.Config.Handler.ServeHTTP, req).Want(201).JSON(&mirror)
			return mirror
		}
		saveReply := func(content string, shareOnSave bool) string {
			t.Helper()
			id := uuid.NewString()
			save := testutil.JSONRequest("POST", projectPath+"/steer", map[string]any{
				"node_id": nodeID, "message_id": id, "content": content, "sync_to_main": shareOnSave,
			})
			testutil.WithHeaders(save, "Authorization", "Bearer "+testToken, "X-Workspace-ID", testWorkspaceID,
				"X-Agent-ID", agent, "X-Task-ID", ordinary.ID)
			testutil.Call(t, testServer.Config.Handler.ServeHTTP, save).Want(201)
			return id
		}
		// This member can share a visible result but cannot invoke the manager.
		recoveredID := history[1].ID.String()
		first := syncAs(recoveredID, authorToken)
		if confirmed := syncAs(recoveredID, testToken); confirmed.ID != first.ID {
			t.Fatalf("owner confirmation created a new mirror: first %s, confirmed %s", first.ID, confirmed.ID)
		}

		const immediateResult = "Result shared on save and then confirmed by the owner"
		immediateID := saveReply(immediateResult, true)
		confirmed := syncAs(immediateID, testToken)
		if repeat := syncAs(immediateID, authorToken); repeat.ID != confirmed.ID {
			t.Fatalf("unauthorized share created a new mirror: confirmed %s, repeated %s", confirmed.ID, repeat.ID)
		}

		const unauthorizedResult = "Result shared only by a member who cannot invoke the manager"
		unauthorized := syncAs(saveReply(unauthorizedResult, false), authorToken)
		call("GET", projectPath+"/messages", "", 200, &mainHistory)
		if len(mainHistory) != 4 || mainHistory[1].ID != first.ID ||
			mainHistory[2].ID != confirmed.ID || mainHistory[3].ID != unauthorized.ID {
			t.Fatalf("expected one visible entry for each source: %+v", mainHistory)
		}

		call("POST", "/api/issues/"+managerIssue+"/rerun", "{}", 202, &launch)
		mainCapture := readCapture(launch.ID, "completed")
		if !strings.Contains(mainCapture.Brief, "multica project tree list "+project) {
			t.Fatal("Main Agent did not receive Research tree guidance")
		}
		prompt := mainCapture.Prompt
		if strings.Contains(prompt, propositionReply) || strings.Count(prompt, immediateResult) != 1 ||
			strings.Count(prompt, syncAttribution) != 2 ||
			strings.Count(prompt, propositionFailure) != 1 ||
			!strings.Contains(prompt, "agent:\n> "+syncAttribution+"\n> "+history[1].Content) ||
			!strings.Contains(prompt, "agent:\n> "+syncAttribution+"\n> "+immediateResult) ||
			strings.Contains(prompt, unauthorizedResult) {
			t.Fatalf("Main Agent startup must receive only the latest two authorized results once with attribution:\n%s", prompt)
		}

		const agedResult = "Result confirmed after twelve newer authorized shares"
		agedID := saveReply(agedResult, false)
		agedMirror := syncAs(agedID, authorToken)
		agedPosition := len(mainHistory)
		for i := range 12 {
			syncAs(saveReply(fmt.Sprintf("Newer authorized result %d", i+1), false), testToken)
		}
		confirmed = syncAs(agedID, testToken)
		if confirmed.ID != agedMirror.ID || confirmed.CreatedAt != agedMirror.CreatedAt || confirmed.SourceNodeID != agedMirror.SourceNodeID {
			t.Fatalf("confirmation changed the visible mirror: before %+v, after %+v", agedMirror, confirmed)
		}
		call("GET", projectPath+"/messages", "", 200, &mainHistory)
		visibleCopies := 0
		for _, message := range mainHistory {
			if message.Content == agedResult {
				visibleCopies++
			}
		}
		if visibleCopies != 1 || len(mainHistory) != agedPosition+13 || mainHistory[agedPosition].ID != agedMirror.ID {
			t.Fatalf("expected one aged mirror at its original display position, got %+v", mainHistory)
		}

		call("POST", "/api/issues/"+managerIssue+"/rerun", "{}", 202, &launch)
		prompt = readCapture(launch.ID, "completed").Prompt
		if strings.Count(prompt, agedResult) != 1 || !strings.Contains(prompt, "agent:\n> "+syncAttribution+"\n> "+agedResult) {
			t.Fatalf("Main Agent startup must receive the newly confirmed aged result once with attribution:\n%s", prompt)
		}
	})

	t.Run("idle leaf wakes the current assignee in node chat", func(t *testing.T) {
		write("mode", "main-answer", 0o600)
		g := newGateTree(t, "Idle follow-up")
		g.conclude("root", "proved", 200)
		// The current assignee also manages the project, but this question
		// belongs to the leaf, not the management issue or the previous worker.
		assignee := g.f.Agent(t, "Current assignee", runtimeID, testutil.Cols{"custom_env": env})
		main := g.f.Issue(t, "Project", testutil.Cols{"project_id": g.project, "assignee_type": "agent", "assignee_id": assignee})
		g.f.Exec(t, "UPDATE project SET manager_issue_id=$1,manager_agent_id=$2,manager_assigned_by=$3 WHERE id=$4", main, assignee, testUserID, g.project)
		issue := g.f.Issue(t, "Review", testutil.Cols{"project_id": g.project, "assignee_type": "agent", "assignee_id": assignee, "status": "in_review"})
		g.branchFor("leaf", "root", "SUBSET", issue)
		g.bind("leaf", g.f.Task(t, g.agent, testutil.Cols{"issue_id": issue, "runtime_id": g.runtime, "status": "completed"}))
		node := g.ids["leaf"]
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
		holdClaim.Store(true)
		defer holdClaim.Store(false)
		id := uuid.NewString()
		const question, followUp = "Why not continue?", "What remains?"
		send(id, question, "queued")
		send(id, question, "")
		send(uuid.NewString(), followUp, "steered")
		var task string
		g.f.QueryRow(t, "SELECT id FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND status='queued'", issue, assignee).Scan(&task)
		holdClaim.Store(false)
		prompt := readCapture(task, "completed").Prompt
		if strings.Count(prompt, question) != 1 || strings.Count(prompt, followUp) != 1 ||
			!strings.Contains(prompt, "conversation for node "+node) || !strings.Contains(prompt, "backing issue "+issue) ||
			strings.Contains(prompt, "## Project manager role") || strings.Contains(prompt, "## Research node manager role") {
			t.Fatalf("wrong leaf chat prompt: %s", prompt)
		}
		g.expect(map[string]string{"root": "proved", "leaf": "running"})
		if g.f.Count(t, "SELECT count(*) FROM node_messages WHERE node_id=$1 AND role='agent' AND content=$2", node, propositionReply) != 1 ||
			g.f.Count(t, "SELECT count(*) FROM issue WHERE id=$1 AND status='in_review'", issue) != 1 ||
			g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id IN ($1,$2)", issue, main) != 2 ||
			g.f.Count(t, "SELECT count(*) FROM comment WHERE issue_id IN ($1,$2)", issue, main) != 0 {
			t.Fatal("expected one new chat turn and one reply on the idle leaf, preserving issue review")
		}
	})
	t.Run("direct question wakes an idle manager once", func(t *testing.T) {
		write("mode", "main-answer", 0o600)
		g := newGateTree(t, "Direct manager question")
		manager := g.f.Agent(t, "Roadmap manager", runtimeID, testutil.Cols{"custom_env": env})
		managerIssue := g.f.Issue(t, "Manager coordination", testutil.Cols{"project_id": g.project, "assignee_id": manager, "assignee_type": "agent"})
		g.f.Exec(t, "UPDATE project SET manager_issue_id=$1,manager_agent_id=$2,manager_assigned_by=$3 WHERE id=$4", managerIssue, manager, testUserID, g.project)
		const decision = "Review the variance estimate before starting stage two."
		decisionID := g.f.Comment(t, managerIssue, decision)
		const question = "What is your re-organized roadmap?"
		msg := fmt.Sprintf(`{"message_id":%q,"content":%q}`, uuid.NewString(), question)
		send := func() {
			t.Helper()
			propositionRequest(t, "POST", g.base+"/steer", testWorkspaceID, msg, 201, nil)
		}
		holdClaim.Store(true)
		defer holdClaim.Store(false)
		send()
		send()
		var task string
		if err := testPool.QueryRow(ctx, `SELECT id::text FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND originator_user_id=$3 AND status='queued'`, managerIssue, manager, testUserID).Scan(&task); err != nil {
			t.Fatal(err)
		}
		holdClaim.Store(false)
		capture := readCapture(task, "completed")
		if strings.Count(capture.Prompt, question) != 1 || !strings.Contains(capture.Prompt, "## Project manager role") ||
			strings.Count(capture.Prompt, decision) != 1 || !strings.Contains(capture.Prompt, decisionID) ||
			!strings.Contains(capture.Brief, "Project Manager activation policy") || !strings.Contains(capture.Prompt, "multica issue comment add") ||
			!strings.Contains(capture.Brief, "multica project tree run") || !strings.Contains(capture.Prompt, "Answer ordinary questions directly without dispatching work") ||
			!strings.Contains(capture.Prompt, "Answer the new user input") {
			t.Fatalf("bad manager prompt: %s", capture.Prompt)
		}
		send()
		var count int
		if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1`, managerIssue).Scan(&count); err != nil || count != 1 {
			t.Fatalf("got %d manager tasks, err=%v", count, err)
		}
		var history []db.NodeMessage
		propositionRequest(t, "GET", g.base+"/messages", testWorkspaceID, "", 200, &history)
		if len(history) != 2 || history[0].Content != question || history[1].Role != "agent" || history[1].Content != propositionReply {
			t.Fatalf("main history: %+v", history)
		}
		if count := g.f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1", managerIssue); count != 1 {
			t.Fatalf("Main Agent answer was copied to the management log (%d comments)", count)
		}
		var launch struct{ ID string }
		propositionRequest(t, "POST", "/api/issues/"+managerIssue+"/rerun", testWorkspaceID, "{}", 202, &launch)
		management := readCapture(launch.ID, "completed")
		if strings.Count(management.Prompt, question) != 1 || strings.Count(management.Prompt, propositionReply) != 1 ||
			!strings.Contains(management.Prompt, "## Project manager role") || !strings.Contains(management.Brief, "Project Manager activation policy") ||
			!strings.Contains(management.Prompt, "multica project tree messages "+g.project+" main") {
			t.Fatalf("invalid management activation: %s", management.Prompt)
		}
		propositionRequest(t, "GET", g.base+"/messages", testWorkspaceID, "", 200, &history)
		wait("the management log entry", func() bool {
			return g.f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1 AND author_id=$2", managerIssue, manager) == 1
		})
		if len(history) != 2 {
			t.Fatalf("management result should stay on the issue: %+v", history)
		}
	})
	t.Run("Main Agent startup with a prune advisory", func(t *testing.T) {
		write("mode", "capture", 0o600)
		g := newGateTree(t, "Prune advisory startup")
		branchTask := replayNodeTask(t, g, g.agent, g.runtime, "Stalled branch", "AND")
		manager := g.f.Agent(t, "Advisory Main Agent", runtimeID, testutil.Cols{"custom_env": env})
		managerIssue := g.f.Issue(t, "Advisory coordination", testutil.Cols{
			"project_id": g.project, "assignee_id": manager, "assignee_type": "agent",
		})
		g.f.Exec(t, "UPDATE project SET manager_issue_id = $1, manager_agent_id = $2 WHERE id = $3", managerIssue, manager, g.project)
		g.f.Exec(t, "UPDATE agent_task_queue SET created_at = now() - interval '31 minutes' WHERE id = $1", branchTask)

		holdClaim.Store(true)
		defer holdClaim.Store(false)
		var launch struct{ ID string }
		propositionRequest(t, "POST", "/api/issues/"+managerIssue+"/rerun", testWorkspaceID, "{}", 202, &launch)
		if status, _ := taskState(t, launch.ID); status != "queued" {
			t.Fatalf("Main Agent was %s before the sweep, want queued", status)
		}
		if err := testAPIHandler.TaskService.ProposeStalledPropositionPrunes(ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
		const humanInput = "Please summarize the evidence so far."
		propositionRequest(t, "POST", g.base+"/steer", testWorkspaceID,
			fmt.Sprintf(`{"message_id":%q,"content":%q}`, uuid.NewString(), humanInput), 201, nil)
		holdClaim.Store(false)
		prompt := readCapture(launch.ID, "completed").Prompt
		advisory := fmt.Sprintf("Prune proposal for branch %s (run %s)", g.ids["Stalled branch"], branchTask)
		if strings.Count(prompt, advisory) != 1 || !strings.Contains(prompt, "system:\n> "+advisory) ||
			!strings.Contains(prompt, "ask a human to confirm before pruning or lowering priority") {
			t.Fatalf("expected one system advisory requesting a human decision:\n%s", prompt)
		}
		if strings.Count(prompt, humanInput) != 1 || !strings.Contains(prompt, "user:\n> "+humanInput) {
			t.Fatalf("expected one human input with user attribution:\n%s", prompt)
		}
		if status, _ := taskState(t, branchTask); status != "queued" {
			t.Fatalf("startup advisory changed the branch task to %s", status)
		}
		g.expect(map[string]string{"Stalled branch": "running"})
	})
}

// runPropositionTestProvider runs in a subprocess as a fake OpenCode CLI.
// It sees the real provider stdin, runtime brief and task-scoped credentials.
func runPropositionTestProvider() error {
	dir := os.Getenv("PROPOSITION_TEST_DIR")
	prompt, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	brief, err := os.ReadFile("AGENTS.md")
	if err != nil {
		return err
	}
	mode, err := os.ReadFile(filepath.Join(dir, "mode"))
	if err != nil {
		return err
	}
	captured := propositionProviderCapture{Prompt: string(prompt), Brief: string(brief)}
	issueMode := string(mode) == "issue" || (string(mode) == "mixed" &&
		!strings.Contains(captured.Prompt, "You are working in the Project Tree conversation for node "))
	if string(mode) != "fail" && string(mode) != "capture" && string(mode) != "main-answer" {
		content := propositionReply
		if issueMode {
			content = ordinaryIssueReply
		}
		body := map[string]string{"content": content}
		if issueMode && string(mode) == "mixed" {
			replyCommand := "multica issue comment add " + os.Getenv("PROPOSITION_TEST_ISSUE") + " --parent "
			_, parentArg, ok := strings.Cut(captured.Prompt, replyCommand)
			parentID, _, _ := strings.Cut(parentArg, " ")
			if _, err := uuid.Parse(parentID); !ok || err != nil {
				return fmt.Errorf("ordinary comment prompt omitted a valid reply parent")
			}
			body["parent_id"] = parentID
		}
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		req, err := http.NewRequest(http.MethodPost, os.Getenv("MULTICA_SERVER_URL")+"/api/issues/"+os.Getenv("PROPOSITION_TEST_ISSUE")+"/comments", strings.NewReader(string(encoded)))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+os.Getenv("MULTICA_TOKEN"))
		req.Header.Set("X-Workspace-ID", os.Getenv("MULTICA_WORKSPACE_ID"))
		client := http.Client{Timeout: 3 * time.Second}
		if string(mode) == "node" {
			// Exercise the same task-scoped metadata write the CLI uses.
			_, args, found := strings.Cut(captured.Prompt, "multica issue metadata set "+os.Getenv("PROPOSITION_TEST_ISSUE")+" --key ")
			key, _, _ := strings.Cut(args, " ")
			if !found || !strings.HasPrefix(key, "research.chat.") {
				return fmt.Errorf("missing chat memory command")
			}
			path := os.Getenv("MULTICA_SERVER_URL") + "/api/issues/" + os.Getenv("PROPOSITION_TEST_ISSUE") + "/metadata/" + key
			save, err := http.NewRequest(http.MethodPut, path, strings.NewReader(`{"value":"Prefer paired evidence"}`))
			if err != nil {
				return err
			}
			save.Header = req.Header.Clone()
			saved, err := client.Do(save)
			if err != nil {
				return err
			}
			saved.Body.Close()
			if saved.StatusCode != http.StatusOK {
				return fmt.Errorf("saving node memory: %s", saved.Status)
			}
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		captured.CommentStatus = resp.StatusCode
		if resp.StatusCode != http.StatusCreated {
			response, err := io.ReadAll(resp.Body)
			if err != nil {
				return err
			}
			captured.CommentError = string(response)
		}
	}
	body, err := json.Marshal(captured)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, os.Getenv("MULTICA_TASK_ID")+".json"), body, 0o600); err != nil {
		return err
	}
	if string(mode) == "fail" {
		fmt.Printf("{\"type\":\"error\",\"error\":{\"data\":{\"message\":%q}}}\n", propositionFailure)
		return nil
	}
	reply := propositionReply
	if issueMode || string(mode) == "capture" {
		reply = "Done"
	}
	fmt.Println(`{"type":"step_start","sessionID":"replay","part":{"type":"step-start"}}`)
	fmt.Printf("{\"type\":\"text\",\"sessionID\":\"replay\",\"part\":{\"type\":\"text\",\"text\":%q}}\n", reply)
	fmt.Println(`{"type":"step_finish","sessionID":"replay","part":{"type":"step-finish"}}`)
	return nil
}
