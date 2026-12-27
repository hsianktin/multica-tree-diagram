package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/pkg/dbid"
)

// Mid-run control from a chat channel (DEMO1-1104).
//
// A channel message whose first line is /stop, /steer or /redirect does not
// become a chat turn. It is applied to the chat's running task through the
// same task_intervention rows the web terminal and `multica task intervene`
// write, so the daemon's intervention pump delivers it into the live agent
// session:
//
//	/stop             interrupt the run; the session stays resumable
//	/steer <text>     append <text> to the running session without stopping it
//	/redirect <text>  interrupt and continue with <text> as the new instruction
//
// A message without a command while a run is active keeps its existing
// meaning: it is queued as the next turn.

const (
	stopCommandPrefix     = "/stop"
	steerCommandPrefix    = "/steer"
	redirectCommandPrefix = "/redirect"
)

// TaskControlKind is one mid-run control verb.
type TaskControlKind string

const (
	TaskControlStop     TaskControlKind = "stop"
	TaskControlSteer    TaskControlKind = "steer"
	TaskControlRedirect TaskControlKind = "redirect"
)

// TaskControlCommand is a parsed mid-run control message.
type TaskControlCommand struct {
	Kind TaskControlKind
	Text string
}

// NeedsText reports whether the verb requires an instruction body.
func (c TaskControlCommand) NeedsText() bool {
	return c.Kind == TaskControlSteer || c.Kind == TaskControlRedirect
}

// ParseTaskControlCommand classifies a first-line /stop, /steer or /redirect.
// Matching follows the other channel commands: case-sensitive, token-bounded,
// first non-empty line only. /steer and /redirect without text still parse, so
// the caller can answer with usage instead of queuing the bare command as chat.
func ParseTaskControlCommand(body string) (TaskControlCommand, bool) {
	for _, c := range []struct {
		prefix string
		kind   TaskControlKind
	}{
		{redirectCommandPrefix, TaskControlRedirect},
		{steerCommandPrefix, TaskControlSteer},
		{stopCommandPrefix, TaskControlStop},
	} {
		if text, ok := parseLeadingCommand(body, c.prefix); ok {
			return TaskControlCommand{Kind: c.kind, Text: text}, true
		}
	}
	return TaskControlCommand{}, false
}

// TaskControlStatus is what happened to a control command.
type TaskControlStatus string

const (
	// TaskControlApplied: an intervention was recorded on the running task.
	TaskControlApplied TaskControlStatus = "applied"
	// TaskControlNoRunningTask: the chat has no running task to act on.
	TaskControlNoRunningTask TaskControlStatus = "no_running_task"
	// TaskControlUsage: /steer or /redirect arrived without text.
	TaskControlUsage TaskControlStatus = "usage"
)

// TaskControlRequest is one control command bound to its chat and sender.
type TaskControlRequest struct {
	WorkspaceID   pgtype.UUID
	ChatSessionID pgtype.UUID
	ActorUserID   pgtype.UUID
	Command       TaskControlCommand
	// Source names the channel for the steering text the agent sees
	// ("Feishu", "Slack", ...). Empty means "chat".
	Source string
}

// TaskSteerer applies a control command to the chat session's running task.
type TaskSteerer interface {
	ControlChatTask(ctx context.Context, req TaskControlRequest) (TaskControlStatus, pgtype.UUID, error)
}

// DBTaskSteerer records interventions directly in task_intervention.
type DBTaskSteerer struct {
	pool *pgxpool.Pool
}

// NewDBTaskSteerer builds the production TaskSteerer.
func NewDBTaskSteerer(pool *pgxpool.Pool) *DBTaskSteerer { return &DBTaskSteerer{pool: pool} }

// interventionFor maps a control verb onto the intervention kinds the daemon
// understands: input = Steer, interrupt = Interrupt (with content = redirect).
func interventionFor(req TaskControlRequest) (kind, content string) {
	source := strings.TrimSpace(req.Source)
	if source == "" {
		source = "chat"
	}
	switch req.Command.Kind {
	case TaskControlSteer:
		return "input", "(via " + source + ") " + req.Command.Text
	case TaskControlRedirect:
		return "interrupt", req.Command.Text
	default:
		return "interrupt", ""
	}
}

// ControlChatTask records the intervention on the most recent running task of
// the chat session, in one statement so a run that ends between lookup and
// insert collects nothing.
func (s *DBTaskSteerer) ControlChatTask(ctx context.Context, req TaskControlRequest) (TaskControlStatus, pgtype.UUID, error) {
	if req.Command.NeedsText() && strings.TrimSpace(req.Command.Text) == "" {
		return TaskControlUsage, pgtype.UUID{}, nil
	}
	if s == nil || s.pool == nil {
		return "", pgtype.UUID{}, errors.New("task steerer: no database")
	}
	kind, content := interventionFor(req)
	var taskID pgtype.UUID
	err := s.pool.QueryRow(ctx, `
		INSERT INTO task_intervention (id, workspace_id, task_id, issue_id, agent_id, session_id,
		                               actor_type, actor_id, kind, content, status)
		SELECT COALESCE($1::uuid, gen_random_uuid()), $2, t.id, t.issue_id, t.agent_id, t.session_id, 'member', $4, $5, $6, 'pending'
		FROM agent_task_queue t
		WHERE t.chat_session_id = $3 AND t.status = 'running'
		ORDER BY t.created_at DESC
		LIMIT 1
		RETURNING task_id`,
		dbid.NewV7(), req.WorkspaceID, req.ChatSessionID, req.ActorUserID, kind, content,
	).Scan(&taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		return TaskControlNoRunningTask, pgtype.UUID{}, nil
	}
	if err != nil {
		return "", pgtype.UUID{}, fmt.Errorf("record intervention: %w", err)
	}
	return TaskControlApplied, taskID, nil
}

// TaskControlNotice is the short confirmation a channel posts back.
func TaskControlNotice(cmd TaskControlCommand, status TaskControlStatus) string {
	switch status {
	case TaskControlUsage:
		return "Usage: /steer <text> adds guidance to the running task; /redirect <text> interrupts it and continues with <text>; /stop interrupts it."
	case TaskControlNoRunningTask:
		return "Nothing is running in this chat right now, so there is nothing to " + string(cmd.Kind) + ". Send a normal message to start a new turn."
	case TaskControlApplied:
		switch cmd.Kind {
		case TaskControlStop:
			return "Stopping the current run. The conversation is kept; send a message to continue."
		case TaskControlSteer:
			return "Guidance sent to the running agent; it continues with your note."
		case TaskControlRedirect:
			return "Interrupting the current run and continuing with your new instruction."
		}
	}
	return ""
}


// ---- quote-replies to proactive notices (DEMO1-1104) ----

// QuotedReplyRequest is an inbound message that quotes an earlier platform
// message, from an identified workspace member.
type QuotedReplyRequest struct {
	InstallationID  pgtype.UUID
	WorkspaceID     pgtype.UUID
	ChannelType     string
	QuotedMessageID string
	SenderUserID    pgtype.UUID
	Text            string
}

// QuotedReplyRouter claims quote-replies to messages it sent (for example a
// task-completion notice) and turns them into work elsewhere (an issue
// comment for the agent that finished). handled=false leaves the message to
// the normal chat path; notice is the confirmation to post back.
type QuotedReplyRouter interface {
	RouteQuotedReply(ctx context.Context, req QuotedReplyRequest) (handled bool, notice string, err error)
}
