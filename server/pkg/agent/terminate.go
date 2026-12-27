package agent

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"syscall"
	"time"
)

// TerminateRequest is a context cancellation cause that bounds how long a
// cancelled agent process group may keep running after SIGTERM before it is
// SIGKILLed. A caller that has a latency budget on stopping a run, such as a
// pruned proposition branch, cancels the context it passed to Execute with
//
//	cancel(&agent.TerminateRequest{Grace: 500 * time.Millisecond, Reason: "..."})
//
// and every backend that escalates SIGTERM to SIGKILL uses the shorter grace.
// A plain cancellation keeps each backend's default grace.
type TerminateRequest struct {
	Grace  time.Duration
	Reason string
}

func (r *TerminateRequest) Error() string {
	if r.Reason == "" {
		return "agent run terminated"
	}
	return "agent run terminated: " + r.Reason
}

// terminateGrace returns the SIGTERM → SIGKILL grace for a cancelled ctx: the
// TerminateRequest's grace when its cause carries a shorter one, otherwise def.
func terminateGrace(ctx context.Context, def time.Duration) time.Duration {
	var req *TerminateRequest
	if errors.As(context.Cause(ctx), &req) && req.Grace > 0 && req.Grace < def {
		return req.Grace
	}
	return def
}

// terminatedGroupReapTimeout bounds how long a run stopped by a
// TerminateRequest waits, after its group was SIGKILLed, for the members to
// finish exiting. SIGKILL is uncatchable, so this only covers the kernel's
// teardown of processes that are already dying.
const terminatedGroupReapTimeout = 250 * time.Millisecond

// terminatedTeardownTimeout caps the wait for a backend's own teardown
// goroutine. That goroutine is bounded by its graces; the cap only guards the
// result against a teardown that never finishes.
const terminatedTeardownTimeout = 3 * time.Second

// awaitTerminatedGroup holds a run stopped by a TerminateRequest until its
// whole process group has stopped, so a caller that frees a slot on the run's
// result never frees it while a CLI process still runs. Other runs return at
// once.
//
// The leader exiting is not enough: a leader that exits on SIGTERM leaves
// its SIGTERM-ignoring descendants to the backend's escalation, which fires
// only after the grace. So the wait first follows the backend's teardown
// (teardownDone closes when that goroutine returns, after any SIGKILL), then
// SIGKILLs whatever is left of the group itself, which also covers a
// teardown that returned early because the leader had already exited.
func awaitTerminatedGroup(ctx context.Context, cmd *exec.Cmd, teardownDone <-chan struct{}) {
	var req *TerminateRequest
	if !errors.As(context.Cause(ctx), &req) {
		return
	}
	timer := time.NewTimer(terminatedTeardownTimeout)
	select {
	case <-teardownDone:
	case <-timer.C:
	}
	timer.Stop()
	if runtime.GOOS == "windows" {
		// Releasing the Job Object has already killed the whole tree.
		return
	}
	if waitProcessGroupGone(cmd, 0) {
		return
	}
	signalProcessGroup(cmd, syscall.SIGKILL)
	waitProcessGroupGone(cmd, terminatedGroupReapTimeout)
}
