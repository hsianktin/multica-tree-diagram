package daemon

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

func TestTerminalModeRequested(t *testing.T) {
	for v, want := range map[string]bool{"1": true, "true": true, " ON ": true, "0": false, "": false, "no": false} {
		if got := terminalModeRequested(map[string]string{terminalModeEnvKey: v}); got != want {
			t.Errorf("%q: got %v, want %v", v, got, want)
		}
	}
	if terminalModeRequested(nil) {
		t.Error("nil custom env must not request terminal mode")
	}
}

func TestTerminalModeKeyNeverReachesAgentEnv(t *testing.T) {
	env := map[string]string{}
	layerCustomEnvAndHermesHome(env, map[string]string{terminalModeEnvKey: "1", "FOO": "bar"}, "", nil)
	if _, ok := env[terminalModeEnvKey]; ok || env["FOO"] != "bar" {
		t.Fatalf("env = %v", env)
	}
}

func TestTerminalBackendFor(t *testing.T) {
	reported := make(chan agent.TerminalInfo, 1)
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/daemon/tasks/t1/terminal" {
			http.NotFound(w, r)
			return
		}
		var info agent.TerminalInfo
		_ = json.NewDecoder(r.Body).Decode(&info)
		reported <- info
		w.Write([]byte(`{}`))
	}))
	defer hs.Close()
	d := &Daemon{client: NewClient(hs.URL)}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	var gotProvider string
	var gotCfg agent.TerminalConfig
	orig := newTerminalBackend
	t.Cleanup(func() { newTerminalBackend = orig })
	newTerminalBackend = func(provider string, cfg agent.Config, tcfg agent.TerminalConfig) (agent.Backend, error) {
		gotProvider, gotCfg = provider, tcfg
		return nil, errors.New("stub")
	}

	optIn := map[string]string{terminalModeEnvKey: "1"}
	if b := d.terminalBackendFor("t1", "claude", nil, "/env", agent.Config{}, log); b != nil {
		t.Fatal("no opt-in must keep the headless backend")
	}
	if b := d.terminalBackendFor("t1", "gemini", optIn, "/env", agent.Config{}, log); b != nil || gotProvider != "" {
		t.Fatal("a CLI without a terminal adapter must fall back to headless")
	}
	// A backend that cannot be built (e.g. Windows) falls back too.
	if b := d.terminalBackendFor("t1", "claude", optIn, "/env", agent.Config{}, log); b != nil {
		t.Fatal("construction error must fall back to headless")
	}
	if gotProvider != "claude" || gotCfg.StateDir != "/env" || gotCfg.HumanGrace >= 0 || gotCfg.OnStart == nil {
		t.Fatalf("terminal config = %q %+v", gotProvider, gotCfg)
	}
	// OnStart reports where to attach.
	want := agent.TerminalInfo{Socket: "multica", Session: "multica-t1", Host: "demo1"}
	gotCfg.OnStart(want)
	select {
	case got := <-reported:
		if got != want {
			t.Fatalf("reported %+v, want %+v", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("terminal info not reported to the server")
	}
}

func TestTerminalModeDaemonDefault(t *testing.T) {
	t.Setenv("MULTICA_TERMINAL_MODE_DEFAULT", "1")
	if !terminalModeEnabled(nil) {
		t.Fatal("daemon default ignored")
	}
	if terminalModeEnabled(map[string]string{terminalModeEnvKey: "false"}) {
		t.Fatal("agent opt-out ignored")
	}
}
