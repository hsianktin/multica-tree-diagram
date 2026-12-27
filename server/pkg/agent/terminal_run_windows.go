//go:build windows

package agent

import "errors"

// NewTerminalBackend is unavailable on Windows: terminal mode runs the CLI
// under tmux (DEMO1-383).
func NewTerminalBackend(provider string, cfg Config, tcfg TerminalConfig) (Backend, error) {
	return nil, errors.New("terminal mode is not supported on Windows")
}
