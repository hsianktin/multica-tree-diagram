package daemon

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// Terminal mode (DEMO1-383 phase 2): an agent whose custom_env sets
// MULTICA_TERMINAL_MODE=1 runs its CLI's interactive TUI in a daemon-owned
// tmux session instead of the headless pipe, so a member can attach to the
// real terminal. Agents without it keep the headless path untouched.

// terminalModeEnvKey is the custom_env key that opts an agent in. It is a
// daemon directive and never reaches the agent's environment.
const terminalModeEnvKey = "MULTICA_TERMINAL_MODE"

func terminalModeRequested(customEnv map[string]string) bool {
	switch strings.ToLower(strings.TrimSpace(customEnv[terminalModeEnvKey])) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// newTerminalBackend is agent.NewTerminalBackend; tests swap it.
var newTerminalBackend = agent.NewTerminalBackend

// terminalBackendFor returns the terminal-mode backend when the agent opted
// in and its CLI has a terminal adapter, else nil: the caller then resolves
// the headless backend as before. A request that cannot be honoured is
// logged and falls back rather than failing the task.
func (d *Daemon) terminalBackendFor(taskID, provider string, customEnv map[string]string, envRoot string, cfg agent.Config, taskLog *slog.Logger) agent.Backend {
	if !terminalModeEnabled(customEnv) {
		return nil
	}
	if !agent.HasTerminalAdapter(provider) {
		taskLog.Warn("terminal mode requested but not supported for this agent CLI; running headless", "provider", provider)
		return nil
	}
	backend, err := newTerminalBackend(provider, cfg, agent.TerminalConfig{
		StateDir:   envRoot,
		HumanGrace: -1, // default grace while a member drives the session
		OnStart: func(info agent.TerminalInfo) {
			go d.reportTaskTerminal(taskID, info, taskLog)
		},
	})
	if err != nil {
		taskLog.Warn("terminal mode unavailable; running headless", "provider", provider, "error", err)
		return nil
	}
	taskLog.Info("terminal mode enabled", "provider", provider)
	return backend
}

// reportTaskTerminal tells the server where the run's terminal can be
// attached. Best effort: without it `multica task attach` falls back to the
// message view.
func (d *Daemon) reportTaskTerminal(taskID string, info agent.TerminalInfo, taskLog *slog.Logger) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := d.client.ReportTaskTerminal(ctx, taskID, info); err != nil {
		taskLog.Warn("terminal mode: report terminal to server failed", "error", err)
	}
}

// A dedicated self-hosted terminal daemon can opt supported providers in by
// default without rewriting agents' secret custom_env maps. An explicit agent
// value, including false, always wins over the daemon default.
func terminalModeEnabled(customEnv map[string]string) bool {
	if _, explicit := customEnv[terminalModeEnvKey]; explicit {
		return terminalModeRequested(customEnv)
	}
	return terminalModeRequested(map[string]string{terminalModeEnvKey: os.Getenv("MULTICA_TERMINAL_MODE_DEFAULT")})
}
