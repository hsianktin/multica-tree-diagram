package handler

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/terminalbridge"
)

// Explicitly gated: this test launches a browser and real tmux, but no model
// or installed agent CLI. Its DB, task, shell, and credentials are test-only.
func TestTaskTerminalBrowserIntegration(t *testing.T) {
	if os.Getenv("MULTICA_RUN_TERMINAL_BROWSER_TEST") != "1" {
		t.Skip("set MULTICA_RUN_TERMINAL_BROWSER_TEST=1")
	}
	if testHandler == nil {
		t.Fatal("isolated DATABASE_URL required")
	}
	_, taskID := interventionFixture(t, "browser terminal integration")
	socket := "multica-browser-test"
	name := "multica-" + taskID
	if out, err := exec.Command("tmux", "-L", socket, "new-session", "-d", "-s", name, "/bin/sh").CombinedOutput(); err != nil {
		t.Fatalf("tmux: %v %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-session", "-t", "="+name).Run() })
	if code := reportTaskTerminal(t, taskID, map[string]any{"socket": "multica", "session": name, "host": "demo1"}); code != 200 {
		t.Fatal(code)
	}
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		terminalbridge.Bridge{Socket: socket, Token: "browser-fixture-secret"}.ServeHTTP(w, r)
	}))
	defer bridge.Close()
	cfg := testHandler.cfg
	testHandler.cfg.TerminalBridgeURL = bridge.URL
	testHandler.cfg.TerminalBridgeToken = "browser-fixture-secret"
	t.Cleanup(func() { testHandler.cfg = cfg })
	mux := http.NewServeMux()
	mux.HandleFunc("/api/terminal/ws", testHandler.TaskTerminalWebSocket)
	mux.HandleFunc("/api/tasks/"+taskID+"/terminal-ticket", func(w http.ResponseWriter, r *http.Request) {
		// Authenticate solely as the isolated test fixture member.
		req := memberInterventionRequest(t, http.MethodPost, taskID, nil)
		req.Body = r.Body
		testHandler.CreateTaskTerminalTicket(w, req)
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", r.Header.Get("Origin"))
		w.Header().Set("Access-Control-Allow-Credentials", "true")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Request-ID, X-Workspace-Slug")
		if r.Method == http.MethodOptions {
			w.WriteHeader(204)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	defer server.Close()
	// The fixture web page runs on another ephemeral loopback port.
	// This allowlist change is confined to the test process.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	uiPort := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	realtime.SetAllowedOrigins([]string{"http://127.0.0.1:" + strconv.Itoa(uiPort)})
	t.Cleanup(func() { realtime.SetAllowedOrigins(nil) })
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	shot := os.Getenv("MULTICA_TERMINAL_SCREENSHOT")
	if shot == "" {
		shot = filepath.Join(t.TempDir(), "terminal.png")
	}
	cmd := exec.Command("node", filepath.Join(root, "scripts/terminal-browser-smoke.mjs"), server.URL, taskID, shot)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "MULTICA_TERMINAL_FIXTURE_UI_PORT="+strconv.Itoa(uiPort))
	if out, err := cmd.CombinedOutput(); err != nil {
		screen, _ := exec.Command("tmux", "-L", socket, "capture-pane", "-p", "-t", "="+name+":").CombinedOutput()
		t.Fatalf("browser: %v\n%s\nActual task screen:\n%s", err, out, screen)
	} else {
		t.Log(string(out))
	}
}
