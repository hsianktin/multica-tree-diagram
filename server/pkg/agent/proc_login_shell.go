package agent

import (
	"os"
	"os/exec"
	"strings"
	"sync"
)

// loginShellPath resolves the interactive PATH for daemon-launched runtimes.
// This probe is configuration discovery, not a managed runtime process.
var loginShellPath = sync.OnceValue(func() string {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	path, err := exec.Command(shell, "-lc", `printf '%s' "$PATH"`).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(path))
})
