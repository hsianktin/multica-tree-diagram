//go:build agentintegration

package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/pkg/agent"
)

// This probe runs real Pi against a loopback-only provider with a dummy key.
// It checks the request Pi sends, not whether a model follows the policy.
func TestPiActivationSystemPromptAtProvider(t *testing.T) {
	if os.Getenv("MULTICA_RUN_REAL_AGENT_SMOKE") != "1" {
		t.Skip("set MULTICA_RUN_REAL_AGENT_SMOKE=1 to run the installed Pi CLI against loopback")
	}
	pi, err := exec.LookPath("pi")
	if err != nil {
		t.Fatal(err)
	}
	const heading = "Project Manager activation policy"
	policy := execenv.ProjectManagerSystemPrompt("pi", true)
	if !strings.Contains(policy, heading) {
		t.Fatal("missing Pi activation policy")
	}
	type message struct {
		Role    string
		Content json.RawMessage
	}
	requests := make(chan []message, 8)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Messages []message }
		if r.URL.Path != "/v1/chat/completions" {
			http.Error(w, "unexpected fixture path: "+r.URL.Path, http.StatusNotFound)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "decode fixture request: "+err.Error(), http.StatusBadRequest)
			return
		}
		select {
		case requests <- request.Messages:
		default:
			http.Error(w, "too many fixture requests", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"fixture\",\"model\":\"local\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"ok\"},\"finish_reason\":null}]}\n\n")
		fmt.Fprint(w, "data: {\"id\":\"fixture\",\"model\":\"local\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer endpoint.Close()
	home, config, cwd := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	models := fmt.Sprintf(`{"providers":{"fixture":{"baseUrl":%q,"api":"openai-completions","apiKey":"fixture-key","models":[{"id":"local"}]}}}`, endpoint.URL+"/v1")
	if err := os.WriteFile(filepath.Join(config, "models.json"), []byte(models), 0o600); err != nil {
		t.Fatal(err)
	}
	backend, err := agent.ResolveBackend("pi", agent.Config{ExecutablePath: pi, Env: map[string]string{"PI_CODING_AGENT_DIR": config}, Logger: slog.Default()})
	if err != nil {
		t.Fatal(err)
	}
	opts := agent.ExecOptions{Cwd: cwd, Model: "fixture/local", Timeout: 20 * time.Second, CustomArgs: []string{"--offline", "--no-extensions"}}
	var firstStoredCopies int
	for i, turn := range []struct {
		trigger string
		policy  string
		want    int
	}{
		{"manual activation", policy, 1},
		{"resumed automatic milestone", policy, 1},
		{"ordinary turn without policy", "", 0},
	} {
		opts.ActivationSystemPrompt = turn.policy
		session, err := backend.Execute(context.Background(), turn.trigger, opts)
		if err != nil {
			t.Fatal(err)
		}
		for range session.Messages {
		}
		result := <-session.Result
		if result.Status != "completed" || result.Output != "ok" || result.SessionID == "" {
			t.Fatalf("Pi %s: %+v", turn.trigger, result)
		}
		opts.ResumeSessionID = result.SessionID
		var messages []message
		select {
		case messages = <-requests:
		default:
			t.Fatalf("Pi %s completed without a loopback provider request", turn.trigger)
		}
		copies := 0
		for _, msg := range messages {
			var text string
			if json.Unmarshal(msg.Content, &text) != nil {
				var parts []struct{ Text string }
				if err := json.Unmarshal(msg.Content, &parts); err != nil {
					t.Fatal(err)
				}
				for _, part := range parts {
					text += part.Text
				}
			}
			count := strings.Count(text, policy)
			if count != 0 && msg.Role != "system" && msg.Role != "developer" {
				t.Fatalf("Pi serialized policy as %s history", msg.Role)
			}
			copies += count
		}
		if copies != turn.want {
			t.Fatalf("Pi %s provider policy copies = %d, want %d", turn.trigger, copies, turn.want)
		}
		data, err := os.ReadFile(result.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		// Pi 1.x may record system prompt sections as structured snapshots.
		// Verify reuse does not add a copy each turn and that user history
		// never contains the policy.
		for line := range strings.SplitSeq(string(data), "\n") {
			if !strings.Contains(line, heading) {
				continue
			}
			var entry struct{ Message struct{ Role string } }
			if err := json.Unmarshal([]byte(line), &entry); err != nil || entry.Message.Role == "user" {
				t.Fatalf("unexpected policy-bearing session entry, role=%q, err=%v", entry.Message.Role, err)
			}
		}
		storedCopies := strings.Count(string(data), heading)
		if i == 0 {
			firstStoredCopies = storedCopies
		} else if storedCopies > firstStoredCopies {
			t.Fatalf("policy copies grew on resume: first=%d latest=%d", firstStoredCopies, storedCopies)
		}
	}
}
