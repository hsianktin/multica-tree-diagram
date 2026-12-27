package daemon

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// pumpTaskInterventions applies live-terminal interventions to the running
// session (DEMO1-383). It polls the server for interventions a member typed
// into this run, applies each — input as a Steer, interrupt as an Interrupt —
// and reports the outcome, so the intervention log says whether it went in.
// Nothing here ever enqueues work: an intervention the session cannot take is
// reported failed, not deferred. Stops when the run ends, when the server
// lacks the endpoint, or when the task is gone.
func (d *Daemon) pumpTaskInterventions(ctx context.Context, taskID string, session *agent.Session, taskLog *slog.Logger) {
	// applied remembers each intervention this pump has already applied and
	// its outcome. If reporting the outcome fails the row stays pending on the
	// server; the next tick must only retry the report — applying it again
	// would type the input twice, or let a second interrupt abort the very
	// turn a redirect just started.
	type outcome struct{ status, errMsg string }
	applied := map[string]outcome{}
	ticker := time.NewTicker(d.inputPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		pending, err := d.client.ListTaskInterventions(ctx, taskID)
		if err != nil {
			if isEndpointMissing(err) || isTaskNotFoundError(err) {
				return
			}
			continue // transient; next tick retries
		}
		for _, iv := range pending {
			out, done := applied[iv.ID]
			if !done {
				stepCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
				err := applyTaskIntervention(stepCtx, session, iv)
				cancel()
				out = outcome{status: "delivered"}
				if err != nil {
					out = outcome{status: "failed", errMsg: err.Error()}
					if errors.Is(err, agent.ErrSteerClosed) {
						out.errMsg = "the run no longer accepts input"
					}
				}
				applied[iv.ID] = out
				taskLog.Info("intervention applied to running session", "intervention_id", iv.ID, "kind", iv.Kind, "status", out.status, "error", out.errMsg)
			}
			reportCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			if rerr := d.client.ReportTaskInterventionResult(reportCtx, taskID, iv.ID, out.status, out.errMsg); rerr != nil {
				taskLog.Warn("report intervention result failed; will retry the report", "intervention_id", iv.ID, "error", rerr)
			}
			cancel()
		}
	}
}

// errInterventionUnsupported* name a backend without the needed hook.
var (
	errInterventionInputUnsupported     = errors.New("agent backend does not support live input")
	errInterventionInterruptUnsupported = errors.New("agent backend does not support interrupt")
)

func applyTaskIntervention(ctx context.Context, session *agent.Session, iv TaskIntervention) error {
	switch iv.Kind {
	case "input":
		if session.Steer == nil {
			return errInterventionInputUnsupported
		}
		if iv.ActorType == "system" {
			return session.Steer(ctx, "[SYSTEM — advisory] "+iv.Content)
		}
		return session.Steer(ctx, formatTerminalInput(iv.Content))
	case "interrupt":
		if session.Interrupt == nil {
			return errInterventionInterruptUnsupported
		}
		return session.Interrupt(ctx, iv.Content)
	default:
		return errors.New("unknown intervention kind " + iv.Kind)
	}
}

// formatTerminalInput renders a line typed into the live terminal as the user
// message appended to the session. Unlike a comment it has no thread to reply
// in; the member is watching the run itself.
func formatTerminalInput(content string) string {
	return "[USER — live terminal] " + content
}
