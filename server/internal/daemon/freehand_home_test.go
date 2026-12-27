package daemon

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func readFreehandConfig(t *testing.T, home string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, "config.json"))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("parse config: %v", err)
	}
	return cfg
}

func TestPrepareFreehandTaskHomeWritesProviderTrustAndHooks(t *testing.T) {
	t.Setenv("MULTICA_FREEHAND_PROVIDER", "openai-responses")
	t.Setenv("MULTICA_FREEHAND_API_BASE", "http://127.0.0.1:3425/v1")
	t.Setenv("MULTICA_FREEHAND_API_KEY_ENV", "MAGPIE_FREEHAND_API_KEY")

	envRoot := t.TempDir()
	workDir := t.TempDir()
	workspacesRoot := filepath.Dir(workDir)

	home, err := prepareFreehandTaskHome(envRoot, workDir, workspacesRoot, nil)
	if err != nil {
		t.Fatalf("prepare freehand home: %v", err)
	}
	if home != filepath.Join(envRoot, "freehand-home") {
		t.Fatalf("home = %q", home)
	}
	cfg := readFreehandConfig(t, home)
	for key, want := range map[string]string{
		"provider":    "openai-responses",
		"api_base":    "http://127.0.0.1:3425/v1",
		"api_key_env": "MAGPIE_FREEHAND_API_KEY",
		"auth":        "api_key",
	} {
		if got, _ := cfg[key].(string); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}

	projects, _ := cfg["projects"].(map[string]any)
	key := freehandProjectKey(workDir)
	if level, _ := projects[key].(string); level != "trusted" {
		t.Errorf("projects[%q] = %v, want trusted (projects=%v)", key, projects[key], projects)
	}

	hooks, _ := cfg["hooks"].(map[string]any)
	for _, event := range []string{"on_session_start", "post_turn"} {
		entries, _ := hooks[event].([]any)
		if len(entries) != 1 {
			t.Fatalf("hooks[%s] = %v", event, hooks[event])
		}
		if cmd, _ := entries[0].(string); cmd == "" || cmd != "sh '"+filepath.Join(home, "multica-hook.sh")+"'" {
			t.Fatalf("hooks[%s] = %q", event, cmd)
		}
	}

	info, err := os.Stat(filepath.Join(home, "multica-hook.sh"))
	if err != nil {
		t.Fatalf("hook script: %v", err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Errorf("hook script mode = %v, want 0700", info.Mode().Perm())
	}
	script, err := os.ReadFile(filepath.Join(home, "multica-hook.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "MULTICA_FREEHAND_SIGNAL_FILE"; !strings.Contains(string(script), want) {
		t.Errorf("hook script does not route to %s:\n%s", want, script)
	}

	// A second prepare keeps the answer and stays valid JSON.
	if _, err := prepareFreehandTaskHome(envRoot, workDir, workspacesRoot, nil); err != nil {
		t.Fatalf("second prepare: %v", err)
	}
	cfg = readFreehandConfig(t, home)
	projects, _ = cfg["projects"].(map[string]any)
	if level, _ := projects[key].(string); level != "trusted" {
		t.Errorf("trust entry lost on refresh")
	}
}

func TestPrepareFreehandTaskHomePrunesRemovedTaskFolders(t *testing.T) {
	envRoot := t.TempDir()
	workDir := filepath.Join(t.TempDir(), "issue-1", "work")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	workspacesRoot := filepath.Dir(filepath.Dir(workDir))
	if _, err := prepareFreehandTaskHome(envRoot, workDir, workspacesRoot, nil); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(envRoot, "freehand-home")
	cfg := readFreehandConfig(t, home)

	// Simulate a task folder the daemon's GC has since removed, whether the
	// entry was ours or one a person added by hand.
	projects, _ := cfg["projects"].(map[string]any)
	stale := filepath.Join(workspacesRoot, "issue-0", "work")
	projects[stale] = "trusted"
	other := filepath.Join(t.TempDir(), "not-a-task")
	projects[other] = "trusted"
	data, err := json.MarshalIndent(cfg, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := prepareFreehandTaskHome(envRoot, workDir, workspacesRoot, nil); err != nil {
		t.Fatal(err)
	}
	cfg = readFreehandConfig(t, home)
	projects, _ = cfg["projects"].(map[string]any)
	if _, ok := projects[stale]; ok {
		t.Errorf("stale entry under the workspaces root was not pruned: %v", projects)
	}
	if _, ok := projects[other]; !ok {
		t.Errorf("entry outside the workspaces root must be untouched: %v", projects)
	}
	if level, _ := projects[freehandProjectKey(workDir)].(string); level != "trusted" {
		t.Errorf("own entry missing after prune: %v", projects)
	}
}

func TestFreehandProjectKeyUsesGitRoot(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "nested", "dir")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	initCmd := exec.Command("git", "init", "-q", root)
	if out, err := initCmd.CombinedOutput(); err != nil {
		t.Skipf("git unavailable: %v (%s)", err, out)
	}
	if got, want := freehandProjectKey(sub), mustEval(t, root); got != want {
		t.Fatalf("project key = %q, want the repository root %q", got, want)
	}
	plain := t.TempDir()
	if got, want := freehandProjectKey(plain), mustEval(t, plain); got != want {
		t.Fatalf("project key for a non-repo = %q, want %q", got, want)
	}
}

func mustEval(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}
