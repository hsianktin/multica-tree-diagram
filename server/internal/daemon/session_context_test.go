package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestResearchModeContextReplacement(t *testing.T) {
	claim := contextSnapshotForTask(Task{WorkspaceID: "ws", ProjectID: "p", ProjectMode: "research", ProjectDescription: "Same brief"})
	_, research := contextReplacement(contextReceipt{}, claim)
	claim.ProjectMode = "development"
	text, dev := contextReplacement(research, claim)
	if !strings.Contains(text, "Same brief") || strings.Contains(text, "multica project tree") || strings.Contains(text, "multica project reports") || !strings.Contains(text, "multica project files list p") {
		t.Fatalf("mode change did not retire tree guidance: %s", text)
	}
	claim.ProjectMode = "research"
	text, resumed := contextReplacement(dev, claim)
	if !strings.Contains(text, "multica project tree list p") || !strings.Contains(text, "multica project reports list p") || resumed != research {
		t.Fatalf("Research resume missing guidance: %s", text)
	}
	if text, _ := contextReplacement(resumed, claim); text != "" {
		t.Fatalf("repeated unchanged guidance: %s", text)
	}
}

func TestContextReplacement(t *testing.T) {
	claim := protocol.TaskContextSnapshot{WorkspaceID: "ws", WorkspacePolicy: "Keep logs.\r\n", ProjectID: "project", ProjectBrief: "Use fixture A."}
	_, original := contextReplacement(contextReceipt{}, claim)
	claim.WorkspacePolicy = "Keep logs.\n"
	if text, _ := contextReplacement(original, claim); text != "" {
		t.Fatalf("whitespace-only edit generated an update: %q", text)
	}
	claim.ProjectBrief = "Use fixture B. ![](data:image/png;base64,NOT_FOR_MODEL)"
	text, updated := contextReplacement(original, claim)
	for _, expected := range []string{"## Project Brief", "Use fixture B.", "Source: project", original.Project.Digest, updated.Project.Digest, "Supersedes"} {
		if !strings.Contains(text, expected) {
			t.Errorf("update missing %q: %s", expected, text)
		}
	}
	for _, unexpected := range []string{"## Workspace Context", "Keep logs", "NOT_FOR_MODEL"} {
		if strings.Contains(text, unexpected) {
			t.Errorf("update unexpectedly contains %q: %s", unexpected, text)
		}
	}
	// A manager claim retires old project guidance while keeping project scope.
	claim.ProjectBrief = ""
	text, manager := contextReplacement(updated, claim)
	if manager.Project.Source != claim.ProjectID || manager.Workspace != updated.Workspace ||
		!strings.Contains(text, "This source has been cleared") || strings.Contains(text, "Use fixture B") {
		t.Fatalf("brief removal should retain project and workspace scope: %q, %+v", text, manager)
	}
	claim.WorkspacePolicy, claim.ProjectID, claim.ProjectBrief = "", "", ""
	text, cleared := contextReplacement(updated, claim)
	for _, expected := range []string{"has been cleared", "no longer applies", updated.Project.Digest} {
		if !strings.Contains(text, expected) {
			t.Errorf("clear/detach missing %q: %s", expected, text)
		}
	}
	if text, _ := contextReplacement(cleared, claim); text != "" {
		t.Fatalf("repeated clearing generated an update: %q", text)
	}
}

type contextTestBackend struct {
	agent.Backend
	launched chan<- contextTestLaunch
	steer    func(context.Context, string) error
}

type contextTestLaunch struct {
	prompt, resumeID, resumePrompt string
	finish                         func(string)
}

func (b contextTestBackend) Execute(_ context.Context, prompt string, opts agent.ExecOptions) (*agent.Session, error) {
	messages := make(chan agent.Message)
	result := make(chan agent.Result, 1)
	b.launched <- contextTestLaunch{prompt: prompt, resumeID: opts.ResumeSessionID, resumePrompt: opts.ConfirmedResumePrompt, finish: func(id string) {
		close(messages)
		result <- agent.Result{SessionID: id, Status: "completed"}
		close(result)
	}}
	return &agent.Session{Messages: messages, Result: result, Steer: b.steer}, nil
}

// Exercise both launch paths through the actual runner and transport. The test
// edits the server snapshot after both active sessions have already launched.
func TestSessionContextRefreshActiveAndResume(t *testing.T) {
	t.Setenv(cli.TaskConfigRootEnv, t.TempDir())
	var edited atomic.Bool
	var activePolls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/context") {
			http.NotFound(w, r)
			return
		}
		project := r.URL.Query().Get("project_id")
		snapshot := protocol.TaskContextSnapshot{WorkspaceID: "workspace", WorkspacePolicy: "workspace before", ProjectID: project, ProjectBrief: project + " before"}
		if edited.Load() {
			snapshot.WorkspacePolicy = "workspace after"
			if project == "target" {
				snapshot.ProjectBrief = "target after"
			}
		}
		if strings.Contains(r.URL.Path, "/active/") {
			activePolls.Add(1)
		}
		_ = json.NewEncoder(w).Encode(snapshot)
	}))
	t.Cleanup(server.Close)
	d := &Daemon{client: NewClient(server.URL), inputPollInterval: 10 * time.Millisecond}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	start := func(task Task, resumeID string, steer func(context.Context, string) error) (contextTestLaunch, <-chan error) {
		launched, done := make(chan contextTestLaunch, 1), make(chan error, 1)
		go func() {
			result, _, err := d.executeWithSessionContext(ctx, contextTestBackend{launched: launched, steer: steer}, "perform the task", agent.ExecOptions{ResumeSessionID: resumeID}, slog.Default(), task, "fake", "", new(atomic.Int32))
			if err == nil && result.Status != "completed" {
				err = fmt.Errorf("unexpected result: %+v", result)
			}
			done <- err
		}()
		select {
		case launch := <-launched:
			return launch, done
		case <-ctx.Done():
			t.Fatal("backend did not launch")
			return contextTestLaunch{}, nil
		}
	}
	finish := func(run contextTestLaunch, done <-chan error, id string) {
		t.Helper()
		run.finish(id)
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("backend did not finish")
		}
	}
	idle := Task{ID: "idle", AgentID: "agent", WorkspaceID: "workspace", WorkspaceContext: "workspace before", ProjectID: "target", ProjectDescription: "target before"}
	idleRun, idleDone := start(idle, "", nil)
	finish(idleRun, idleDone, "idle-thread")

	active, unrelated := idle, idle
	active.ID = "active"
	unrelated.ID, unrelated.ProjectID, unrelated.ProjectDescription = "unrelated", "other", "other before"
	inA, inB := make(chan string, 8), make(chan string, 8)
	var callsA, callsB atomic.Int32
	a, aDone := start(active, "", func(_ context.Context, text string) error {
		if callsA.Add(1) == 1 {
			return errors.New("input boundary not open yet")
		}
		inA <- text
		return nil
	})
	b, bDone := start(unrelated, "", func(_ context.Context, text string) error {
		callsB.Add(1)
		inB <- text
		return nil
	})
	if a.prompt != "perform the task" || b.prompt != a.prompt {
		t.Fatalf("cold starts duplicated their startup context: %q / %q", a.prompt, b.prompt)
	}
	edited.Store(true)
	for _, test := range []struct {
		input       <-chan string
		projectWant bool
	}{{inA, true}, {inB, false}} {
		select {
		case text := <-test.input:
			if !strings.Contains(text, "workspace after") || strings.Contains(text, "target after") != test.projectWant || strings.Contains(text, "other before") {
				t.Errorf("wrong scope for live update: %s", text)
			}
		case <-ctx.Done():
			t.Fatal("missing live update")
		}
	}
	// Observe refresh after delivery, not merely a single successful poll.
	before := activePolls.Load()
	for activePolls.Load() < before+3 {
		select {
		case <-ctx.Done():
			t.Fatal("missing repeated refresh")
		case <-time.After(time.Millisecond):
		}
	}
	finish(a, aDone, "active-thread")
	finish(b, bDone, "unrelated-thread")
	if callsA.Load() != 2 || callsB.Load() != 1 {
		t.Fatalf("wanted one retry then one delivery (A) and one delivery (B); calls %d and %d", callsA.Load(), callsB.Load())
	}

	active.WorkspaceContext, active.ProjectDescription = "workspace after", "target after"
	a, aDone = start(active, "active-thread", nil)
	if a.resumeID != "active-thread" || a.prompt != "perform the task" {
		t.Errorf("live revision repeated on same-session resume: %+v", a)
	}
	finish(a, aDone, "active-thread")

	idle.WorkspaceContext, idle.ProjectDescription = active.WorkspaceContext, active.ProjectDescription
	idleRun, idleDone = start(idle, "idle-thread", nil)
	if idleRun.resumeID != "idle-thread" || !strings.Contains(idleRun.prompt, "target after") || !strings.Contains(idleRun.prompt, "workspace after") {
		t.Errorf("idle resume did not carry both edits in the same session: %+v", idleRun)
	}
	finish(idleRun, idleDone, "idle-thread")
	idleRun, idleDone = start(idle, "idle-thread", nil)
	if idleRun.resumeID != "idle-thread" || idleRun.prompt != "perform the task" {
		t.Errorf("resume repeated a delivered revision or replaced the session: %+v", idleRun)
	}
	finish(idleRun, idleDone, "idle-thread")

	unscoped := idle
	unscoped.ProjectID, unscoped.ProjectDescription = "", ""
	legacy, legacyDone := start(unscoped, "legacy-thread", nil)
	if !strings.Contains(legacy.prompt, "No project is in scope") || strings.Contains(legacy.prompt, "target after") {
		t.Errorf("legacy unscoped resume did not retire historic guidance: %q", legacy.prompt)
	}
	finish(legacy, legacyDone, "legacy-thread")
	legacy, legacyDone = start(unscoped, "legacy-thread", nil)
	if legacy.prompt != "perform the task" {
		t.Errorf("legacy session was synchronized again: %q", legacy.prompt)
	}
	finish(legacy, legacyDone, "legacy-thread")
}

func TestResearchSessionPromptReceiptFollowsProviderSession(t *testing.T) {
	t.Setenv(cli.TaskConfigRootEnv, t.TempDir())
	d := &Daemon{client: NewClient("http://127.0.0.1:1")}
	task := researchChatFixture(false)
	task.propositionOpening = []protocol.PropositionHistoryMessage{{ID: "current", Role: "user", Content: "Explain the last result."}}
	run := func(resumeID, completedID string) contextTestLaunch {
		t.Helper()
		launched := make(chan contextTestLaunch, 1)
		finished := make(chan error, 1)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		go func() {
			full := BuildPrompt(task, "codex")
			_, _, err := d.executeWithSessionContext(ctx, contextTestBackend{launched: launched}, full, agent.ExecOptions{ResumeSessionID: resumeID}, slog.Default(), task, "codex", "", new(atomic.Int32))
			finished <- err
		}()
		select {
		case launch := <-launched:
			launch.finish(completedID)
			select {
			case err := <-finished:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("provider did not finish")
			}
			return launch
		case <-ctx.Done():
			t.Fatal("provider did not launch")
		}
		return contextTestLaunch{}
	}

	if cold := run("", "first"); cold.resumePrompt != "" || !strings.Contains(cold.prompt, "Research log") {
		t.Fatalf("cold session should have full context: %+v", cold)
	}
	if warm := run("first", "fallback"); !strings.Contains(warm.prompt, "Research log") || warm.resumePrompt == "" || strings.Contains(warm.resumePrompt, "Research log") {
		t.Fatalf("resume should have both full fallback and compact payloads: %+v", warm)
	}
	if warm := run("fallback", "fallback"); warm.resumePrompt == "" || strings.Contains(warm.resumePrompt, "Research log") {
		t.Fatalf("the fresh session should have a receipt after completion: %+v", warm)
	}
	if changed := run("unseen", "unseen"); changed.resumePrompt != "" || !strings.Contains(changed.prompt, "Research log") {
		t.Fatalf("unknown session should receive full context: %+v", changed)
	}
}
