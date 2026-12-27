package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// pumpTaskInputs appends comments posted while a task runs to the agent's live
// session (NUC1-384). It polls the server for comments routed to this run,
// writes each into the session as a user message, and acknowledges the ones
// that went in. A comment that could not be appended is never acknowledged, so
// the queued follow-up run still carries it. Stops when the run ends, when the
// session stops accepting input, or when the server lacks the endpoint.
func (d *Daemon) pumpTaskInputs(ctx context.Context, taskID string, steer func(context.Context, string) error, taskLog *slog.Logger) {
	ticker := time.NewTicker(d.inputPollInterval)
	defer ticker.Stop()
	var awaitingAck []string
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if len(awaitingAck) > 0 {
			ackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			err := d.client.AckTaskInputs(ackCtx, taskID, awaitingAck)
			cancel()
			if err != nil {
				taskLog.Warn("ack appended comments failed", "count", len(awaitingAck), "error", err)
				continue
			}
			taskLog.Info("comments appended to running session", "count", len(awaitingAck))
			awaitingAck = nil
		}
		inputs, err := d.client.ListTaskInputs(ctx, taskID)
		if err != nil {
			if isEndpointMissing(err) || isTaskNotFoundError(err) {
				return
			}
			continue // transient; next tick retries
		}
		if len(inputs) == 0 {
			continue
		}
		// Pi's default steering mode delivers one queued message per assistant
		// turn. Coalesce everything visible in this poll into one message so all
		// comments reach the next steering opportunity together, in server order.
		// One steer call also makes acknowledgement atomic: either the whole batch
		// entered the session or none of it did.
		stepCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err = steer(stepCtx, formatTaskInputs(inputs))
		cancel()
		closed := errors.Is(err, agent.ErrSteerClosed)
		if err != nil {
			taskLog.Info("comments not appended to running session", "count", len(inputs), "error", err)
		} else {
			awaitingAck = make([]string, 0, len(inputs))
			for _, in := range inputs {
				awaitingAck = append(awaitingAck, in.ID)
			}
			ackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			err = d.client.AckTaskInputs(ackCtx, taskID, awaitingAck)
			cancel()
			if err != nil {
				taskLog.Warn("ack appended comments failed", "count", len(awaitingAck), "error", err)
			} else {
				taskLog.Info("comments appended to running session", "count", len(awaitingAck))
				awaitingAck = nil
			}
		}
		if closed {
			return
		}
	}
}

// formatTaskInputs renders comments as one user message appended to the
// session. The server returns them in arrival order; keeping one block per
// comment preserves that order and gives each comment its own reply target.
func formatTaskInputs(inputs []CoalescedCommentData) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[%d NEW COMMENTS while you are working] Take all of these into account together at this steering opportunity, in the order shown. They may change what you should do next. Do not require a separate assistant turn between comments.\n", len(inputs))
	for i, in := range inputs {
		who := "A user"
		switch in.AuthorType {
		case "agent":
			who = "Another agent"
		case "system":
			who = "The platform"
		}
		if in.AuthorName != "" {
			who = fmt.Sprintf("%s (%s)", who, in.AuthorName)
		}
		thread := in.ThreadID
		if thread == "" {
			thread = in.ID
		}
		fmt.Fprintf(&b, "\n## Comment %d — %s\n\n", i+1, who)
		for _, line := range strings.Split(strings.TrimRight(in.Content, "\n"), "\n") {
			fmt.Fprintf(&b, "> %s\n", line)
		}
		fmt.Fprintf(&b, "\nReply target for this comment: --parent %s\n", thread)
	}
	b.WriteString("\nIf a tool is still running and cannot be detached safely, acknowledge the steering at the first opportunity and state the blocker or cancellation option instead of silently waiting or killing the work.\n")
	return b.String()
}
