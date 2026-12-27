//go:build propositionreplay

package daemon

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

// ReplayHarness drives one task through the production claim, handleTask and
// runner against a live server, for the proposition prune replay (cmd/server,
// build tag propositionreplay). It is compiled only under that tag; production
// builds export nothing from this file.
type ReplayHarness struct {
	d         *Daemon
	runtimeID string
}

// ReplayOptions selects the cancellation paths a ReplayHarness keeps.
type ReplayOptions struct {
	// SocketOnly sets every status poll to an hour, so only a
	// daemon.run.cancel frame can stop a run. Left false, the daemon keeps
	// its production poll intervals.
	SocketOnly bool
	// DaemonID is the daemon's identity, which a local_directory resource
	// pins its runs to. Empty keeps the default.
	DaemonID string
}

// NewReplayHarness builds a daemon that talks to serverURL with token and
// hosts runtimeID with provider. Workdirs are prepared in-process.
func NewReplayHarness(serverURL, token, workspacesRoot, runtimeID, provider string, agents map[string]AgentEntry, opts ReplayOptions, logger *slog.Logger) *ReplayHarness {
	d := New(Config{ServerBaseURL: serverURL, WorkspacesRoot: workspacesRoot, Agents: agents, DaemonID: opts.DaemonID}, logger)
	d.client.SetToken(token)
	d.executionEnvironmentCommand = nil
	if opts.SocketOnly {
		d.cancelPollInterval = time.Hour
		d.propositionCancelPollInterval = time.Hour
	}
	d.runtimeIndex = map[string]Runtime{runtimeID: {ID: runtimeID, Provider: provider}}
	return &ReplayHarness{d: d, runtimeID: runtimeID}
}

// CancelPollIntervals reports the status poll interval the daemon uses for an
// unbound run and for one bound to a proposition node.
func (h *ReplayHarness) CancelPollIntervals() (unbound, bound time.Duration) {
	return h.d.taskCancelPollInterval(Task{}), h.d.taskCancelPollInterval(Task{NodeID: "bound"})
}

// ConnectWakeup opens the daemon's wakeup WebSocket until ctx ends.
func (h *ReplayHarness) ConnectWakeup(ctx context.Context) {
	go func() {
		_, _ = h.d.runTaskWakeupConnection(ctx, []string{h.runtimeID}, make(chan taskWakeup, 8), make(chan struct{}))
	}()
}

// Claim claims the runtime's next queued task through the production claim
// endpoint, as the poll loop would.
func (h *ReplayHarness) Claim(ctx context.Context) (Task, error) {
	task, err := h.d.client.ClaimTask(ctx, h.runtimeID)
	if err != nil {
		return Task{}, err
	}
	if task == nil {
		return Task{}, errors.New("no task to claim")
	}
	return *task, nil
}

// Run handles task in one slot and returns when the slot is free again, as
// the poll loop would release it.
func (h *ReplayHarness) Run(ctx context.Context, task Task) time.Time {
	h.d.handleTask(ctx, task, 0)
	return time.Now()
}

// WaitSettled waits for background cancellation settles.
func (h *ReplayHarness) WaitSettled() { h.d.cancelSettles.Wait() }

// SetDetachedSettleTimeout shortens the deadline of a pruned run's detached
// post-run reporting, so a replay can hold a terminal callback past it. It
// returns a func restoring the previous value.
func SetDetachedSettleTimeout(timeout time.Duration) (restore func()) {
	previous := detachedSettleTimeout
	detachedSettleTimeout = timeout
	return func() { detachedSettleTimeout = previous }
}
