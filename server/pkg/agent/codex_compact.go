package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// CompactSession runs a native Codex compaction in the existing thread.
func (b *codexBackend) CompactSession(ctx context.Context, opts ExecOptions) (Result, error) {
	if opts.ResumeSessionID == "" || strings.TrimSpace(b.cfg.Env["CODEX_HOME"]) == "" {
		return Result{}, errors.New("codex compact requires an existing thread and managed CODEX_HOME")
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	opts.Timeout = 2 * time.Minute
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()
	// The real turn has already released its temp directory and credentials.
	maintenance := *b
	maintenance.cfg.Env = make(map[string]string, len(b.cfg.Env))
	for key, value := range b.cfg.Env {
		switch strings.ToUpper(key) {
		case "TMPDIR", "TMP", "TEMP":
			continue
		}
		if !strings.HasPrefix(strings.ToUpper(key), "MULTICA_") {
			maintenance.cfg.Env[key] = value
		}
	}
	session, err := maintenance.executeOnce(ctx, "", opts, 1, true)
	if err != nil {
		return Result{}, err
	}
	result := <-session.Result
	// The message channel closes only after the app-server is reaped.
	for range session.Messages {
	}
	if result.Status != "completed" {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		return result, errors.New(result.Error)
	}
	return result, nil
}

type codexCompaction struct {
	threadID string

	mu            sync.Mutex
	armed         bool
	turnID        string
	itemCompleted bool
	started       chan struct{}
	done          chan error
}

func newCodexCompaction(threadID string) *codexCompaction {
	return &codexCompaction{threadID: threadID, started: make(chan struct{}), done: make(chan error, 1)}
}

// observe runs on the reader. Every notification is consumed here, keeping
// maintenance out of the ordinary turn and its transcript.
func (op *codexCompaction) observe(method string, params map[string]any) bool {
	if params["threadId"] != op.threadID {
		return false
	}
	op.mu.Lock()
	defer op.mu.Unlock()
	if !op.armed {
		return false
	}
	switch method {
	case "turn/started":
		if turnID := extractNestedString(params, "turn", "id"); op.turnID == "" && turnID != "" {
			op.turnID = turnID
			close(op.started)
		}
	case "item/completed":
		if op.turnID != "" && params["turnId"] == op.turnID &&
			extractNestedString(params, "item", "type") == "contextCompaction" {
			op.itemCompleted = true
		}
	case "turn/completed":
		if op.turnID == "" || extractNestedString(params, "turn", "id") != op.turnID {
			break
		}
		var err error
		if status := extractNestedString(params, "turn", "status"); status != "completed" || !op.itemCompleted {
			err = fmt.Errorf("codex compact ended with status %q and compaction item completed=%t", status, op.itemCompleted)
		}
		op.armed = false
		op.done <- err
	}
	return false
}

func (c *codexClient) compactThread(ctx context.Context, opts ExecOptions, op *codexCompaction) error {
	resumed, err := c.resumeThread(ctx, opts)
	if err != nil {
		return fmt.Errorf("codex compact resume: %w", err)
	}
	if extractThreadID(resumed) != op.threadID {
		return errors.New("codex compact resume returned a different thread")
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	op.mu.Lock()
	op.armed = true
	op.mu.Unlock()
	_, err = c.request(ctx, "thread/compact/start", map[string]string{"threadId": op.threadID})
	if err == nil {
		select {
		case err = <-op.done:
			return err
		case <-c.processDone:
			select {
			case err = <-op.done:
				return err
			default:
				return c.getProcessErr()
			}
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	if ctx.Err() != nil {
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		c.interruptCompaction(stopCtx, op)
	}
	return err
}

func (c *codexClient) interruptCompaction(ctx context.Context, op *codexCompaction) {
	// The start response carries no turn ID. A cancellation can arrive
	// after the request but before the reader sees turn/started.
	select {
	case <-op.started:
	case <-c.processDone:
		return
	case <-ctx.Done():
		return
	}
	op.mu.Lock()
	turnID, active := op.turnID, op.armed
	op.mu.Unlock()
	if !active {
		return
	}
	if _, err := c.request(ctx, "turn/interrupt", map[string]string{"threadId": op.threadID, "turnId": turnID}); err != nil {
		return
	}
	select {
	case <-op.done:
	case <-c.processDone:
	case <-ctx.Done():
	}
}
