package daemon

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/pkg/agent"
)

type managerSessionCompactor interface {
	CompactSession(context.Context, agent.ExecOptions) (agent.Result, error)
}

type managerCompactScope struct {
	workspace, issue, agent string
}

func managerScope(task Task) managerCompactScope {
	return managerCompactScope{task.WorkspaceID, task.IssueID, task.AgentID}
}

type managerCompactCandidate struct {
	owner     Task // only the fields required to validate ownership of the workdir
	compactor managerSessionCompactor
	opts      agent.ExecOptions
	codexHome string
	due       time.Time
}

func newManagerCompact(task Task, backend agent.Backend, opts agent.ExecOptions, codexHome, session string, due time.Time) *managerCompactCandidate {
	compactor, ok := backend.(managerSessionCompactor)
	if !ok || (!taskIsProjectManager(task) && !taskIsNodeManager(task)) {
		return nil
	}
	return &managerCompactCandidate{
		owner:     Task{ID: task.ID, WorkspaceID: task.WorkspaceID, IssueID: task.IssueID, AgentID: task.AgentID, PriorWorkDir: opts.Cwd},
		compactor: compactor, codexHome: codexHome, due: due,
		opts: agent.ExecOptions{
			Cwd: opts.Cwd, Model: opts.Model, ResumeSessionID: session,
			ThinkingLevel: opts.ThinkingLevel, ServiceTier: opts.ServiceTier,
			ExtraArgs: opts.ExtraArgs, CustomArgs: opts.CustomArgs, McpConfig: opts.McpConfig,
			HandshakeTimeout: opts.HandshakeTimeout,
		},
	}
}

type idleManagerCompactions struct {
	mu      sync.Mutex
	pending map[managerCompactScope]managerCompactCandidate
	current map[managerCompactScope]string
}

func (q *idleManagerCompactions) schedule(candidate managerCompactCandidate) {
	q.mu.Lock()
	defer q.mu.Unlock()
	scope := managerScope(candidate.owner)
	// A successor can be claimed as soon as the server commits completion,
	// before the old task's daemon receives the HTTP response.
	if candidate.owner.ID == "" || q.current[scope] != candidate.owner.ID {
		return
	}
	if q.pending == nil {
		q.pending = make(map[managerCompactScope]managerCompactCandidate)
	}
	q.pending[scope] = candidate
}

func (q *idleManagerCompactions) claim(task Task) {
	if task.IssueID == "" || task.ID == "" {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.current == nil {
		q.current = make(map[managerCompactScope]string)
	}
	scope := managerScope(task)
	q.current[scope] = task.ID
	delete(q.pending, scope)
}

func (q *idleManagerCompactions) finish(task Task) {
	q.mu.Lock()
	defer q.mu.Unlock()
	scope := managerScope(task)
	if q.current[scope] == task.ID {
		delete(q.current, scope)
	}
}

func (q *idleManagerCompactions) take(now time.Time) (managerCompactCandidate, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	var selected managerCompactCandidate
	for _, candidate := range q.pending {
		if !candidate.due.After(now) && (selected.due.IsZero() || candidate.due.Before(selected.due)) {
			selected = candidate
		}
	}
	if selected.due.IsZero() {
		return managerCompactCandidate{}, false
	}
	// At most one attempt per completed turn. Cancellation and failure leave
	// the thread available for its next real message.
	delete(q.pending, managerScope(selected.owner))
	return selected, true
}

type runningManagerCompact struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (r *runningManagerCompact) finished() bool {
	if r == nil {
		return true
	}
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

func (r *runningManagerCompact) stop() {
	if r != nil {
		r.cancel()
		<-r.done
	}
}

// Called only by the batch poller while it holds the auto-update claim barrier.
func (d *Daemon) startManagerCompact(parent context.Context, wakeup chan struct{}) *runningManagerCompact {
	candidate, ok := d.managerIdleCompaction.take(time.Now())
	if !ok {
		return nil
	}
	ctx, cancel := context.WithCancel(parent)
	running := &runningManagerCompact{cancel: cancel, done: make(chan struct{})}
	d.activeTasks.Add(1)
	go func() {
		defer close(running.done)
		defer signalPollerWakeup(wakeup)
		defer cancel()
		defer d.activeTasks.Add(-1)
		d.compactManagerSession(ctx, candidate)
	}()
	return running
}

func (d *Daemon) compactManagerSession(ctx context.Context, candidate managerCompactCandidate) {
	claim, workdir, _, ok := d.lockReusablePriorEnvRoot(candidate.owner, nil, "")
	if !ok || claim == nil {
		return
	}
	defer claim.Release()
	if ctx.Err() != nil || !execenv.CodexResumeRolloutPresent(candidate.codexHome, candidate.opts.ResumeSessionID) {
		return
	}

	candidate.opts.Cwd = workdir
	start := time.Now()
	result, err := candidate.compactor.CompactSession(ctx, candidate.opts)
	outcome := "completed"
	switch {
	case errors.Is(err, context.Canceled):
		outcome = "preempted"
	case err != nil:
		outcome = "failed"
	}
	d.logger.Info("manager idle compaction", "workspace_id", candidate.owner.WorkspaceID,
		"issue_id", candidate.owner.IssueID, "agent_id", candidate.owner.AgentID,
		"session_id", candidate.opts.ResumeSessionID, "configured_model", candidate.opts.Model,
		"outcome", outcome, "duration_ms", time.Since(start).Milliseconds(),
		"provider_reported_usage_by_model", result.Usage)
}
