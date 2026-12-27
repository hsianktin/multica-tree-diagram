//go:build !windows && agentintegration

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestCodexTerminalResumeIntegration creates its own history and resumes it
// through a separate task home with a symlink to the shared rollout directory.
func TestCodexTerminalResumeIntegration(t *testing.T) {
	if os.Getenv("MULTICA_RUN_REAL_AGENT_SMOKE") != "1" {
		t.Skip("set MULTICA_RUN_REAL_AGENT_SMOKE=1 to run Codex")
	}
	authHome := os.Getenv("MULTICA_CODEX_SMOKE_AUTH_HOME")
	if authHome == "" {
		t.Fatal("set MULTICA_CODEX_SMOKE_AUTH_HOME to a credentials directory with a minimal config.toml and/or auth.json")
	}
	codex, err := exec.LookPath("codex")
	if err != nil {
		t.Fatal(err)
	}
	tmuxPath := requireTestTmux(t)
	dir := t.TempDir()
	socket := fmt.Sprintf("multica-codex-resume-%d", os.Getpid())
	t.Cleanup(func() { _ = exec.Command(tmuxPath, "-L", socket, "kill-server").Run() })
	work := filepath.Join(dir, "work")
	rollouts := filepath.Join(dir, "rollouts")
	for _, path := range []string{work, rollouts} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	run := func(name, prompt, resume string) ([]Message, Result, string) {
		t.Helper()
		home := filepath.Join(dir, name)
		state := filepath.Join(home, "state")
		if err := os.MkdirAll(state, 0700); err != nil {
			t.Fatal(err)
		}
		for _, file := range []string{"config.toml", "auth.json"} {
			data, err := os.ReadFile(filepath.Join(authHome, file))
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, file), data, 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(rollouts, filepath.Join(home, "sessions")); err != nil {
			t.Fatal(err)
		}
		backend, err := NewTerminalBackend("codex", Config{
			TaskID: name, ExecutablePath: codex, Logger: terminalTestLogger(),
			Env: map[string]string{"CODEX_HOME": home},
		}, TerminalConfig{Socket: socket, SessionName: name, StateDir: state})
		if err != nil {
			t.Fatal(err)
		}
		s, err := backend.Execute(context.Background(), prompt, ExecOptions{
			Cwd: work, ResumeSessionID: resume, Timeout: 100 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		messages, result := collectTerminal(t, s, 110*time.Second)
		if result.Status != "completed" || result.SessionID == "" {
			t.Fatalf("%s: terminal %s: %s", name, result.Status, result.Error)
		}
		signals, err := os.ReadFile(filepath.Join(state, "terminal", "signal.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		return messages, result, string(signals)
	}
	read := func(id string) (string, []byte) {
		t.Helper()
		paths := findCodexSessionRollouts(rollouts, id)
		if len(paths) != 1 {
			t.Fatalf("rollouts for session = %d, want 1", len(paths))
		}
		data, err := os.ReadFile(paths[0])
		if err != nil {
			t.Fatal(err)
		}
		return paths[0], data
	}

	firstMessages, first, _ := run("baseline", "Remember the code word CITRON492. Use the shell once to run: echo BASELINE492 . Then answer exactly BASELINE-OK.", "")
	path, before := read(first.SessionID)
	baseline := summarizeCodexSmokeRollout(t, before)
	checkCodexSmokeMessages(t, "baseline", firstMessages, baseline)
	_, firstUsage := checkCodexSmokeUsage(t, "baseline", first, baseline.usage)
	t.Logf("baseline raw lines=%d, usage=%+v (reasoning=%d)", baseline.lines, firstUsage, baseline.usage.Reasoning)

	resumedMessages, resumed, signals := run("resume", "Use the shell once to run: echo RESUME764 . Then answer with only the code word I asked you to remember.", first.SessionID)
	if resumed.SessionID != first.SessionID || strings.TrimSpace(resumed.Output) != "CITRON492" {
		t.Fatal("resume did not recall the code word in the same session")
	}
	_, after := read(first.SessionID)
	if !bytes.HasPrefix(after, before) || len(after) == len(before) {
		t.Fatal("resume must append to the existing rollout")
	}
	if !strings.Contains(signals, path) {
		t.Fatal("real hooks did not report the canonical rollout path")
	}
	t.Log("real hooks reported the canonical path while the adapter located the rollout through the task symlink")
	live := summarizeCodexSmokeRollout(t, after[len(before):])
	checkCodexSmokeMessages(t, "resume", resumedMessages, live)
	delta := live.usage
	delta.Input -= baseline.usage.Input
	delta.Cached -= baseline.usage.Cached
	delta.Output -= baseline.usage.Output
	delta.Reasoning -= baseline.usage.Reasoning
	model, resumedUsage := checkCodexSmokeUsage(t, "resume", resumed, delta)
	t.Logf("resume raw lines=%d, same session=%s, model=%s, usage=%+v (reasoning=%d)",
		live.lines, resumed.SessionID, model, resumedUsage, delta.Reasoning)
}

type codexSmokeUsage struct {
	Input     int64 `json:"input_tokens"`
	Cached    int64 `json:"cached_input_tokens"`
	Output    int64 `json:"output_tokens"`
	Reasoning int64 `json:"reasoning_output_tokens"`
}

type codexSmokeRollout struct {
	lines   int
	texts   []string
	calls   map[string]int
	results map[string]int
	usage   codexSmokeUsage
}

func summarizeCodexSmokeRollout(t *testing.T, data []byte) codexSmokeRollout {
	t.Helper()
	out := codexSmokeRollout{calls: map[string]int{}, results: map[string]int{}}
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte{'\n'}) {
		out.lines++
		var row struct {
			Type    string
			Payload struct {
				Type    string
				Role    string
				CallID  string `json:"call_id"`
				Content []struct{ Text string }
				Info    *struct {
					Total codexSmokeUsage `json:"total_token_usage"`
				}
			}
		}
		if err := json.Unmarshal(line, &row); err != nil {
			t.Fatal(err)
		}
		switch row.Type + "/" + row.Payload.Type {
		case "event_msg/token_count":
			if row.Payload.Info != nil {
				out.usage = row.Payload.Info.Total
			}
		case "response_item/function_call", "response_item/custom_tool_call":
			out.calls[row.Payload.CallID]++
		case "response_item/function_call_output", "response_item/custom_tool_call_output":
			out.results[row.Payload.CallID]++
		case "response_item/message":
			if row.Payload.Role == "assistant" {
				var content []string
				for _, part := range row.Payload.Content {
					if part.Text != "" {
						content = append(content, part.Text)
					}
				}
				if len(content) > 0 {
					out.texts = append(out.texts, strings.Join(content, "\n"))
				}
			}
		}
	}
	return out
}

func checkCodexSmokeMessages(t *testing.T, phase string, messages []Message, raw codexSmokeRollout) {
	t.Helper()
	calls, results := map[string]int{}, map[string]int{}
	var texts []string
	for _, message := range messages {
		switch message.Type {
		case MessageToolUse:
			calls[message.CallID]++
		case MessageToolResult:
			results[message.CallID]++
		case MessageText:
			texts = append(texts, message.Content)
		}
	}
	if len(calls) == 0 || !reflect.DeepEqual(raw.calls, calls) ||
		!reflect.DeepEqual(raw.results, results) || !reflect.DeepEqual(calls, results) || !reflect.DeepEqual(texts, raw.texts) {
		t.Fatalf("%s: actual call/result/text counts %d/%d/%d, rollout %d/%d/%d, or streamed call IDs/text differ",
			phase, len(calls), len(results), len(texts), len(raw.calls), len(raw.results), len(raw.texts))
	}
	for _, count := range calls {
		if count != 1 {
			t.Fatalf("%s: repeated call ID", phase)
		}
	}
	t.Logf("%s streamed calls=%d results=%d assistant=%d", phase, len(calls), len(results), len(texts))
}

func checkCodexSmokeUsage(t *testing.T, phase string, result Result, raw codexSmokeUsage) (string, TokenUsage) {
	t.Helper()
	want := TokenUsage{InputTokens: raw.Input - raw.Cached, CacheReadTokens: raw.Cached, OutputTokens: raw.Output}
	if raw.Input <= 0 || raw.Output <= 0 || raw.Cached < 0 || raw.Cached > raw.Input || raw.Reasoning > raw.Output || len(result.Usage) != 1 {
		t.Fatalf("%s: invalid usage delta %+v or result %+v", phase, raw, result.Usage)
	}
	for model, got := range result.Usage {
		if got != want {
			t.Fatalf("%s: usage=%+v, provider delta=%+v (reasoning=%d)", phase, got, want, raw.Reasoning)
		}
		return model, got
	}
	panic("unreachable: usage length checked above")
}
