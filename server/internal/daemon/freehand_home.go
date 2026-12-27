package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Freehand keeps everything it knows in one state directory ($FREEHAND_HOME,
// default ~/.freehand): config.json, auth, sessions, skills. A task gets its own
// instead of sharing the person's, for three reasons:
//
//   - Trust. Freehand only loads a folder's AGENTS.md and project skills when
//     the folder is trusted (`projects` in config.json); headless runs never
//     ask, so a fresh task workdir would reach the model without the Multica
//     brief, silently (cli.py: UNTRUSTED_HEADLESS). A task-local home can answer
//     for its own workdir without editing the person's config.
//   - Hooks. Terminal mode needs Freehand's lifecycle hooks
//     (on_session_start, post_turn) to turn the TUI's state into signals. They
//     are read from config.json only, so wiring them means owning the file.
//   - Isolation. Sessions and snapshots of one task stay out of the person's
//     `freehand sessions`, and two agents never see each other's transcripts.
//
// What the model talks to is the daemon's decision, not the person's: the home
// is written from MULTICA_FREEHAND_* (see freehandHomeSettings below), so a task
// cannot pick up a stray provider, gateway or API key from ~/.freehand.

// freehandHomeSettings are the provider knobs the daemon writes into every
// task-local Freehand config.
type freehandHomeSettings struct {
	Provider  string
	APIBase   string
	APIKeyEnv string
}

// freehandHomeSettingsFromEnv reads the daemon-level configuration. Defaults
// match the CLI's own: the Responses API signed with OPENAI_API_KEY.
func freehandHomeSettingsFromEnv() freehandHomeSettings {
	settings := freehandHomeSettings{
		Provider:  strings.TrimSpace(os.Getenv("MULTICA_FREEHAND_PROVIDER")),
		APIBase:   strings.TrimSpace(os.Getenv("MULTICA_FREEHAND_API_BASE")),
		APIKeyEnv: strings.TrimSpace(os.Getenv("MULTICA_FREEHAND_API_KEY_ENV")),
	}
	if settings.Provider == "" {
		settings.Provider = "openai-responses"
	}
	if settings.APIKeyEnv == "" {
		settings.APIKeyEnv = "OPENAI_API_KEY"
	}
	return settings
}

// prepareFreehandTaskHome creates (or refreshes) the task's Freehand home under
// the task environment root and returns its path for FREEHAND_HOME. The home
// lives inside envRoot, so the daemon's GC reclaims it with the rest of the
// task environment.
func prepareFreehandTaskHome(envRoot, workDir, workspacesRoot string, logger *slog.Logger) (string, error) {
	if strings.TrimSpace(envRoot) == "" {
		return "", errors.New("freehand: empty environment root")
	}
	if strings.TrimSpace(workDir) == "" {
		return "", errors.New("freehand: empty workdir")
	}
	home := filepath.Join(envRoot, "freehand-home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		return "", fmt.Errorf("create freehand home %s: %w", home, err)
	}
	unlock, err := lockFreehandSettings(home)
	if err != nil {
		return "", fmt.Errorf("lock freehand home: %w", err)
	}
	defer unlock()

	path := filepath.Join(home, "config.json")
	settings := map[string]any{}
	if data, err := os.ReadFile(path); err == nil {
		if len(strings.TrimSpace(string(data))) > 0 {
			// Only this daemon writes this file, so a parse failure means a
			// hand edit or a torn write: start from a clean config rather than
			// stopping every run of the task on it.
			if json.Unmarshal(data, &settings) != nil {
				settings = map[string]any{}
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read freehand config %s: %w", path, err)
	}

	knobs := freehandHomeSettingsFromEnv()
	settings["provider"] = knobs.Provider
	settings["api_key_env"] = knobs.APIKeyEnv
	settings["auth"] = "api_key"
	if knobs.APIBase != "" {
		settings["api_base"] = knobs.APIBase
	} else {
		delete(settings, "api_base")
	}

	// The Multica brief and the task's skills only load from a trusted folder.
	projects := map[string]any{}
	if existing, ok := settings["projects"].(map[string]any); ok {
		projects = existing
	}
	key := freehandProjectKey(workDir)
	projects[key] = "trusted"
	pruneStaleFreehandTrust(projects, workspacesRoot, logger)
	settings["projects"] = projects

	hookScript := filepath.Join(home, "multica-hook.sh")
	if err := writeFreehandHookScript(hookScript, envRoot); err != nil {
		return "", err
	}
	// Terminal mode's signals. Harmless headless: the interactive TUI is the
	// only process that fires them, and the script no-ops without the run's
	// signal-file variable.
	settings["hooks"] = map[string]any{
		"on_session_start": []any{shellQuotedCommand(hookScript)},
		"post_turn":        []any{shellQuotedCommand(hookScript)},
	}

	out, err := json.MarshalIndent(settings, "", " ")
	if err != nil {
		return "", fmt.Errorf("encode freehand config: %w", err)
	}
	out = append(out, '\n')
	if err := writeFreehandSettings(path, out); err != nil {
		return "", err
	}
	if logger != nil {
		logger.Info("freehand: prepared task home", "home", home, "project", key, "provider", knobs.Provider)
	}
	return home, nil
}

// writeFreehandHookScript writes the lifecycle hook that appends Freehand's
// payload to the current run's signal file. The file path travels in
// MULTICA_FREEHAND_SIGNAL_FILE (set by the terminal adapter for each run), so
// one home shared by two runs still routes each signal to its own run.
func writeFreehandHookScript(path, envRoot string) error {
	script := "#!/bin/sh\n" +
		"# Multica terminal-mode turn hook for Freehand (DEMO1-383).\n" +
		"[ -n \"$MULTICA_FREEHAND_SIGNAL_FILE\" ] || exit 0\n" +
		"payload=$(cat | tr '\\n' ' ')\n" +
		"printf '%s\\n' \"$payload\" >> \"$MULTICA_FREEHAND_SIGNAL_FILE\"\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		return fmt.Errorf("write freehand hook script: %w", err)
	}
	return nil
}

// shellQuotedCommand is the hook entry Freehand runs with `shell=True`: the
// script path, quoted so a home under a path with spaces still works.
func shellQuotedCommand(path string) string {
	return "sh " + shellQuote(path)
}

// shellQuote single-quotes a string for /bin/sh.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// freehandProjectKey mirrors Freehand's session.project_key(): the repository a
// folder is in, or the folder itself when it is not in one. Both sides resolve
// symlinks, so a workdir reached through a link and the same workdir reached
// directly cannot disagree about which trust entry applies.
func freehandProjectKey(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	// core.fsmonitor=false for the same reason Freehand sets it: a
	// repository's own .git/config can name a command that git would run.
	cmd := exec.Command("git", "-c", "core.fsmonitor=false", "rev-parse", "--show-toplevel")
	cmd.Dir = abs
	out, err := cmd.Output()
	if err == nil {
		if root := strings.TrimSpace(string(out)); root != "" {
			if resolved, err := filepath.EvalSymlinks(root); err == nil {
				root = resolved
			}
			return root
		}
	}
	return abs
}

// pruneStaleFreehandTrust drops trust entries under the Multica workspaces root
// whose directory has since been removed. The task home is per task, so this
// map only ever holds a handful of entries; the prune keeps a home reused by a
// retried task from accumulating them.
func pruneStaleFreehandTrust(projects map[string]any, workspacesRoot string, logger *slog.Logger) {
	root := strings.TrimSpace(workspacesRoot)
	if root == "" {
		return
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	root = filepath.Clean(root) + string(os.PathSeparator)
	for key := range projects {
		if !strings.HasPrefix(key, root) {
			continue
		}
		if _, err := os.Stat(key); errors.Is(err, os.ErrNotExist) {
			delete(projects, key)
			if logger != nil {
				logger.Debug("freehand: dropped trust entry for a removed task folder", "path", key)
			}
		}
	}
}

// writeFreehandSettings replaces config.json atomically, 0600 like Freehand's
// own writer, so a reader never observes a half-written file.
func writeFreehandSettings(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config.json.*")
	if err != nil {
		return fmt.Errorf("write freehand config: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod freehand config: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write freehand config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write freehand config: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("install freehand config: %w", err)
	}
	return nil
}
