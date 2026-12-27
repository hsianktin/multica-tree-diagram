//go:build !windows

package daemon

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeFakeCodexTurn writes a fake `codex app-server` that answers the
// handshake, starts thread sessionID, completes one turn and then touches
// doneFile. It never writes a rollout, so the daemon's missing-rollout check
// has to wait out codexRolloutFlushWait.
func writeFakeCodexTurn(t *testing.T, sessionID, doneFile string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "codex")
	script := "#!/bin/sh\n" +
		`if [ "$1" = "--version" ]; then echo "codex-cli 0.130.0"; exit 0; fi` + "\n" +
		`read line` + "\n" +
		`echo '{"jsonrpc":"2.0","id":1,"result":{}}'` + "\n" +
		`read line` + "\n" +
		`read line` + "\n" +
		`echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"` + sessionID + `"}}}'` + "\n" +
		`read line` + "\n" +
		`echo '{"jsonrpc":"2.0","id":3,"result":{}}'` + "\n" +
		`echo '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"` + sessionID + `","turn":{"id":"turn-1"}}}'` + "\n" +
		`echo '{"jsonrpc":"2.0","method":"item/completed","params":{"threadId":"` + sessionID + `","item":{"type":"agentMessage","id":"msg-1","text":"done"}}}'` + "\n" +
		`echo '{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"` + sessionID + `","turn":{"id":"turn-1","status":"completed"}}}'` + "\n" +
		`touch '` + doneFile + `'` + "\n" +
		`while read line; do :; done` + "\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestCodexMissingRolloutWaitYieldsToPrune runs a fake Codex turn through the
// production handleTask. The turn reports a session whose rollout never
// lands, so the daemon checks for the rollout for codexRolloutFlushWait
// (lengthened here to 10 s) before reporting.
//
//   - pruned: the prune arrives during that wait. The slot must come back
//     within 2 s of it; the pruned run's result is discarded, so no session
//     pointer is persisted either way.
//   - ordinary: with no prune the wait runs to its end and the completion
//     still withholds the session and flags session_rollout_missing, the
//     existing resume-pointer behaviour.
func TestCodexMissingRolloutWaitYieldsToPrune(t *testing.T) {
	for _, prune := range []bool{true, false} {
		name := "ordinary"
		if prune {
			name = "pruned"
		}
		t.Run(name, func(t *testing.T) {
			const taskID = "44444444-5555-4666-8777-888888888888"
			const runtimeID = "rt-codex"
			const sessionID = "019a0000-0000-7000-8000-00000000c0de"
			t.Setenv("HOME", t.TempDir())
			t.Setenv("CODEX_HOME", t.TempDir())
			old := codexRolloutFlushWait
			codexRolloutFlushWait = 10 * time.Second
			if !prune {
				codexRolloutFlushWait = 500 * time.Millisecond
			}
			t.Cleanup(func() { codexRolloutFlushWait = old })

			s := newRunCancelServer(t, taskID, 0)
			doneFile := filepath.Join(t.TempDir(), "turn-done")
			d := New(Config{
				ServerBaseURL:  s.srv.URL,
				WorkspacesRoot: t.TempDir(),
				Agents:         map[string]AgentEntry{"codex": {Path: writeFakeCodexTurn(t, sessionID, doneFile)}},
			}, slog.New(slog.NewTextHandler(io.Discard, nil)))
			d.executionEnvironmentCommand = nil
			d.cancelPollInterval = time.Hour
			d.runtimeIndex = map[string]Runtime{runtimeID: {ID: runtimeID, Provider: "codex"}}
			conn := s.connect(t, d, runtimeID)

			slotFreed := make(chan time.Time, 1)
			go func() {
				d.handleTask(context.Background(), Task{
					ID: taskID, WorkspaceID: "ws-codex", RuntimeID: runtimeID, IssueID: "issue-codex",
					AgentID: "agent-codex", Agent: &AgentData{ID: "agent-codex", Name: "codex"}, AuthToken: "mat_test",
				}, 0)
				slotFreed <- time.Now()
			}()
			deadline := time.Now().Add(15 * time.Second)
			for {
				if _, err := os.Stat(doneFile); err == nil {
					break
				}
				select {
				case at := <-slotFreed:
					t.Fatalf("run ended %s before the fake codex completed its turn", time.Until(at))
				default:
				}
				if time.Now().After(deadline) {
					t.Fatal("fake codex never completed its turn")
				}
				time.Sleep(10 * time.Millisecond)
			}

			if !prune {
				select {
				case <-slotFreed:
				case <-time.After(10 * time.Second):
					t.Fatal("ordinary codex run never finished")
				}
				body, _ := s.completeBody.Load().(string)
				var complete map[string]any
				if err := json.Unmarshal([]byte(body), &complete); err != nil {
					t.Fatalf("complete body %q: %v", body, err)
				}
				if complete["session_rollout_missing"] != true || complete["session_id"] != nil && complete["session_id"] != "" {
					t.Fatalf("completion did not withhold the rolloutless session: %s", body)
				}
				return
			}

			// The backend has returned; the daemon is now checking for the
			// rollout. Prune the run during that wait.
			time.Sleep(200 * time.Millisecond)
			s.status.Store("cancelled")
			sentAt := sendRunCancel(t, conn, runtimeID, taskID)
			select {
			case at := <-slotFreed:
				t.Logf("slot back %s after daemon.run.cancel during the missing-rollout wait", at.Sub(sentAt))
			case <-time.After(2 * time.Second):
				t.Fatal("slot held beyond 2s by the missing-rollout wait after a prune")
			}
			select {
			case <-s.acked:
			case <-time.After(5 * time.Second):
				t.Fatal("pruned codex run never acknowledged its cancellation")
			}
			d.cancelSettles.Wait()
		})
	}
}
