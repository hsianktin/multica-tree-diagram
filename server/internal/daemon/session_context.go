package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type contextRevision struct {
	Source string `json:"source"`
	Digest string `json:"digest"`
}

type contextReceipt struct {
	Workspace contextRevision        `json:"workspace"`
	Project   contextRevision        `json:"project"`
	Research  *researchPromptReceipt `json:"research,omitempty"`
	TurnEnd   *time.Time             `json:"turn_end,omitempty"`
}

func contextSnapshotForTask(task Task) protocol.TaskContextSnapshot {
	return protocol.TaskContextSnapshot{
		WorkspaceID: task.WorkspaceID, WorkspacePolicy: task.WorkspaceContext,
		ProjectID: task.ProjectID, ProjectMode: task.ProjectMode, ProjectBrief: task.ProjectDescription,
	}
}

func revisionFor(source, body string) contextRevision {
	if source == "" {
		return contextRevision{}
	}
	return contextRevision{Source: source, Digest: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(body)))}
}

// contextReplacement compares sources independently: changing one must not
// cause the other to be appended. A cleared body or detached project has
// explicit replacement semantics, even when there is no new text to send.
func contextReplacement(previous contextReceipt, snapshot protocol.TaskContextSnapshot) (string, contextReceipt) {
	policy := execenv.NormalizeWorkspacePolicy(snapshot.WorkspacePolicy)
	brief := execenv.NormalizeProjectBrief(snapshot.ProjectBrief)
	if guide := execenv.ProjectCLIGuidance(snapshot.ProjectID, snapshot.ProjectMode); guide != "" {
		brief = guide + brief
	}
	next := contextReceipt{
		Workspace: revisionFor(snapshot.WorkspaceID, policy),
		Project:   revisionFor(snapshot.ProjectID, brief),
	}
	if next.Workspace == previous.Workspace && next.Project == previous.Project {
		return "", next
	}
	var b strings.Builder
	b.WriteString("[Multica context update]\nThe sources below replace earlier versions of the same guidance, including copies in your session history or startup brief. Apply them at their original scope and precedence; this is not a new task or a request for a separate reply.\n")
	if next.Workspace != previous.Workspace {
		writeContextReplacement(&b, "Workspace Context", next.Workspace, previous.Workspace, policy)
	}
	if next.Project != previous.Project {
		writeContextReplacement(&b, "Project Brief", next.Project, previous.Project, brief)
	}
	return b.String(), next
}

func writeContextReplacement(b *strings.Builder, label string, next, previous contextRevision, body string) {
	fmt.Fprintf(b, "\n## %s\n", label)
	if previous.Source != "" {
		fmt.Fprintf(b, "Supersedes %s at %s.\n", previous.Source, previous.Digest)
	}
	if next.Source == "" {
		b.WriteString("This source no longer applies. Do not use its earlier guidance.\n")
		return
	}
	fmt.Fprintf(b, "Source: %s · revision: %s\n", next.Source, next.Digest)
	if body == "" {
		b.WriteString("This source has been cleared. There is no replacement text.\n")
		return
	}
	b.WriteString("\n")
	for _, line := range strings.Split(body, "\n") {
		fmt.Fprintf(b, "> %s\n", line)
	}
}

func (d *Daemon) pumpContextUpdates(ctx context.Context, taskID string, claim protocol.TaskContextSnapshot, receipt *contextReceipt, steer func(context.Context, string) error, log *slog.Logger) {
	ticker := time.NewTicker(d.inputPollInterval)
	defer ticker.Stop()
	query := url.Values{"project_id": {claim.ProjectID}}.Encode()
	path := fmt.Sprintf("/api/daemon/tasks/%s/context?%s", taskID, query)
	for {
		var snapshot protocol.TaskContextSnapshot
		fetchCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := d.client.getJSON(fetchCtx, path, &snapshot)
		cancel()
		var responseErr *requestError
		if errors.As(err, &responseErr) && (responseErr.StatusCode == http.StatusNotFound || responseErr.StatusCode == http.StatusConflict) {
			return // older server, or this task no longer accepts updates
		}
		if err == nil && snapshot.WorkspaceID == claim.WorkspaceID && (snapshot.ProjectID == "" || snapshot.ProjectID == claim.ProjectID) {
			if text, next := contextReplacement(*receipt, snapshot); text != "" {
				inputCtx, done := context.WithTimeout(ctx, 30*time.Second)
				err = steer(inputCtx, text)
				done()
				if err == nil {
					*receipt = next
					log.Debug("appended refreshed context to running session")
				}
				// The adapter may still be starting, or may have passed its
				// last input boundary. Do not record rejected input.
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// contextUpdatingBackend attaches the poller to one provider invocation, not to
// the conversation pointer: a cold fallback starts with a clean receipt.
// Execution without a live-input transport still refreshes on normal resume.
type contextUpdatingBackend struct {
	agent.Backend
	start func(context.Context, *agent.Session)
}

func (b contextUpdatingBackend) Execute(ctx context.Context, prompt string, opts agent.ExecOptions) (*agent.Session, error) {
	session, err := b.Backend.Execute(ctx, prompt, opts)
	if err == nil && session != nil {
		b.start(ctx, session)
	}
	return session, err
}

func (d *Daemon) executeWithSessionContext(ctx context.Context, backend agent.Backend, prompt string, opts agent.ExecOptions, log *slog.Logger, task Task, runtime, codexHome string, seq *atomic.Int32, promptOptions ...PromptOption) (agent.Result, int32, error) {
	if task.WorkspaceID == "" || task.AgentID == "" {
		return d.executeAndDrain(ctx, backend, prompt, opts, log, task.ID, codexHome, seq)
	}
	// Receipts live with daemon state, not in a repository or task workdir,
	// which can be replaced even when a provider's session store survives.
	profile, err := cli.ProfileDir(d.cfg.Profile)
	if err != nil {
		log.Warn("context receipts unavailable", "error", err)
		profile = ""
	}
	pathFor := func(sessionID string) string {
		key := strings.Join([]string{d.client.baseURL, task.WorkspaceID, task.AgentID, runtime, sessionID}, "\x00")
		return filepath.Join(profile, "session-context", fmt.Sprintf("%x.json", sha256.Sum256([]byte(key))))
	}

	claim := contextSnapshotForTask(task)
	var receipt contextReceipt
	var replacement string
	var priorResearch *researchPromptReceipt
	var priorTurnEnd time.Time
	if opts.ResumeSessionID != "" {
		if profile != "" {
			if data, err := os.ReadFile(pathFor(opts.ResumeSessionID)); err == nil {
				var saved contextReceipt
				if json.Unmarshal(data, &saved) == nil && saved.Workspace.Source == task.WorkspaceID {
					receipt = saved
				}
			}
		}
		// Explicitly replace any stale policy carried by a prior transcript.
		// A pre-upgrade session without a receipt gets one synchronization.
		priorResearch = receipt.Research
		if receipt.TurnEnd != nil {
			priorTurnEnd = *receipt.TurnEnd
		}
		text, next := contextReplacement(receipt, claim)
		if receipt.Workspace.Source == "" && claim.ProjectID == "" {
			// A legacy transcript may contain a project Brief even though
			// its new claim is unscoped. Retire it without naming or reading
			// any project on the new task's behalf.
			text += "\n## Project Brief\nNo project is in scope. Do not use any earlier project Brief.\n"
		}
		if text != "" {
			replacement = text + "\n"
			prompt = replacement + prompt
		}
		receipt = next
	} else {
		// Cold launches already get the claim through ordinary composition.
		_, receipt = contextReplacement(contextReceipt{}, claim)
	}

	resumePrompt, nextResearch := researchSessionPrompt(task, runtime, promptOptions, priorResearch)
	if resumePrompt != "" {
		opts.ConfirmedResumePrompt = replacement + resumePrompt
	}
	log.Debug("provider prompt sizes", "full_bytes", len(prompt), "confirmed_resume_bytes", len(opts.ConfirmedResumePrompt))

	var done chan struct{}
	wrapped := contextUpdatingBackend{Backend: backend, start: func(agentCtx context.Context, session *agent.Session) {
		if session.Steer == nil || d.inputPollInterval <= 0 {
			return
		}
		done = make(chan struct{})
		go func() {
			defer close(done)
			d.pumpContextUpdates(agentCtx, task.ID, claim, &receipt, session.Steer, log)
		}()
	}}
	var probe *managerCacheProbe
	role := ""
	switch {
	case task.ProjectMode == "research" && taskIsProjectManager(task):
		role = "project_manager"
	case taskIsNodeManager(task):
		role = "node_manager"
	}
	if role != "" {
		probe = &managerCacheProbe{start: time.Now()}
		ctx = context.WithValue(ctx, managerCacheProbeKey{}, probe)
	}
	result, tools, err := d.executeAndDrain(ctx, wrapped, prompt, opts, log, task.ID, codexHome, seq)
	if done != nil {
		<-done // executeAndDrain cancelled the session before returning
	}
	if probe != nil {
		now := time.Now().UTC()
		receipt.TurnEnd = &now
		probe.log(log, runtime, role, opts.Model, opts.ResumeSessionID, priorTurnEnd, result)
	}
	if profile != "" && err == nil && result.Status == "completed" && result.SessionID != "" && result.Output != agent.UserStoppedOutput {
		receipt.Research = nextResearch
		if err := writeContextReceipt(pathFor(result.SessionID), receipt); err != nil {
			log.Warn("could not save session context receipt", "error", err)
		}
	}
	return result, tools, err
}

func writeContextReceipt(path string, receipt contextReceipt) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".receipt-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	writeErr := json.NewEncoder(tmp).Encode(receipt)
	closeErr := tmp.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}
