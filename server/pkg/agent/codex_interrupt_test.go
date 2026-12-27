package agent

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// respondingStdin answers every JSON-RPC request written to it with an empty
// success result, as the app-server would.
func respondingStdin(c *codexClient) *fakeStdinWithHook {
	fs := &fakeStdinWithHook{}
	fs.afterWrite = func() {
		lines := fs.Lines()
		var req struct {
			ID int `json:"id"`
		}
		if json.Unmarshal([]byte(lines[len(lines)-1]), &req) == nil && req.ID != 0 {
			go c.handleLine(`{"jsonrpc":"2.0","id":` + strconv.Itoa(req.ID) + `,"result":{}}`)
		}
	}
	return fs
}

func lastRPC(t *testing.T, fs *fakeStdinWithHook) (string, map[string]any) {
	t.Helper()
	lines := fs.Lines()
	if len(lines) == 0 {
		t.Fatal("nothing written")
	}
	var req struct {
		Method string         `json:"method"`
		Params map[string]any `json:"params"`
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &req); err != nil {
		t.Fatalf("decode %q: %v", lines[len(lines)-1], err)
	}
	return req.Method, req.Params
}

func TestCodexInterruptStopSendsTurnInterrupt(t *testing.T) {
	t.Parallel()
	c, _, _ := newTestCodexClient(t)
	fs := respondingStdin(c)
	c.stdin = fs
	c.steerThreadID, c.steerTurnID = "thr-1", "turn-1"

	if err := c.interrupt(context.Background(), ""); err != nil {
		t.Fatalf("interrupt: %v", err)
	}
	method, params := lastRPC(t, fs)
	if method != "turn/interrupt" || params["threadId"] != "thr-1" || params["turnId"] != "turn-1" {
		t.Fatalf("rpc = %s %v, want turn/interrupt thr-1/turn-1", method, params)
	}
	if !c.userStopped.Load() {
		t.Fatal("a user stop must mark the turn user-stopped")
	}
}

func TestCodexInterruptRedirectSteersWithPrefix(t *testing.T) {
	t.Parallel()
	c, _, _ := newTestCodexClient(t)
	fs := respondingStdin(c)
	c.stdin = fs
	c.steerThreadID, c.steerTurnID = "thr-1", "turn-1"

	if err := c.interrupt(context.Background(), "do Y"); err != nil {
		t.Fatalf("interrupt: %v", err)
	}
	method, params := lastRPC(t, fs)
	if method != "turn/steer" || params["expectedTurnId"] != "turn-1" {
		t.Fatalf("rpc = %s %v, want turn/steer on turn-1", method, params)
	}
	raw, _ := json.Marshal(params["input"])
	if !strings.Contains(string(raw), `[USER INTERRUPT] Stop what you are doing and follow this instead:\n\ndo Y`) {
		t.Fatalf("input = %s", raw)
	}
	if c.userStopped.Load() {
		t.Fatal("a redirect is not a stop")
	}
}

func TestCodexInterruptAfterTurnEndedIsClosed(t *testing.T) {
	t.Parallel()
	c, fs, _ := newTestCodexClient(t)
	c.steerThreadID, c.steerTurnID, c.steerDone = "thr-1", "turn-1", true
	if err := c.interrupt(context.Background(), ""); !errors.Is(err, ErrSteerClosed) {
		t.Fatalf("err = %v, want ErrSteerClosed", err)
	}
	if len(fs.Lines()) != 0 || c.userStopped.Load() {
		t.Fatal("a closed turn must not be interrupted")
	}
}

// End to end through Execute and its retry wrapper: the interrupted turn a
// user stop causes reports completed, not aborted (DEMO1-383).
func TestCodexExecuteUserStopCompletes(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}
	fakePath := writeFakeCodexAppServer(t, ""+
		`read line`+"\n"+
		`echo '{"jsonrpc":"2.0","id":1,"result":{}}'`+"\n"+
		`read line`+"\n"+
		`read line`+"\n"+
		`echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"thr-stop"}}}'`+"\n"+
		`read line`+"\n"+
		`echo '{"jsonrpc":"2.0","id":3,"result":{}}'`+"\n"+
		`echo '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"thr-stop","turn":{"id":"turn-stop"}}}'`+"\n"+
		`read line`+"\n"+
		`case "$line" in *turn/interrupt*) ;; *) exit 3;; esac`+"\n"+
		`echo '{"jsonrpc":"2.0","id":4,"result":{}}'`+"\n"+
		`echo '{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"thr-stop","turn":{"id":"turn-stop","status":"interrupted"}}}'`+"\n")

	backend, err := New("codex", Config{ExecutablePath: fakePath})
	if err != nil {
		t.Fatalf("new codex backend: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := backend.Execute(ctx, "prompt", ExecOptions{Timeout: 8 * time.Second, SemanticInactivityTimeout: 8 * time.Second})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	go func() {
		for range session.Messages {
		}
	}()
	// The turn id is only known after turn/started; until then the session
	// reports it cannot take input.
	for {
		err := session.Interrupt(ctx, "")
		if err == nil {
			break
		}
		if !errors.Is(err, ErrSteerClosed) || ctx.Err() != nil {
			t.Fatalf("interrupt: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case result := <-session.Result:
		if result.Status != "completed" || result.Output != UserStoppedOutput || result.SessionID != "thr-stop" {
			t.Fatalf("result = %+v, want completed %q on thr-stop", result, UserStoppedOutput)
		}
	case <-ctx.Done():
		t.Fatal("timeout waiting for result")
	}
}
