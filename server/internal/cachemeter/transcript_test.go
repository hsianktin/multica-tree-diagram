package cachemeter

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProviderTranscriptBoundaries(t *testing.T) {
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		provider, body     string
		input, read, write int64
		knownWrite         bool
	}{
		{"claude", `{"type":"assistant","sessionId":"session-1","requestId":"%[1]s","timestamp":"%[2]s","message":{"model":"m","usage":{"input_tokens":3,"cache_read_input_tokens":70,"cache_creation_input_tokens":7}}}`, 80, 70, 7, true},
		{"codex", `{"type":"token_usage_record","timestamp":"%[2]s","payload":{"thread_id":"session-1","response_id":"%[1]s","model":"m","usage":{"input_tokens":80,"cached_input_tokens":70}}}`, 80, 70, 0, false},
		{"codex", `{"type":"token_usage_record","timestamp":"%[2]s","payload":{"thread_id":"session-1","response_id":"%[1]s","model":"m","usage":{"input_tokens":80,"cached_input_tokens":70,"cache_write_input_tokens":0}}}`, 80, 70, 0, true},
		{"pi", `{"type":"message","id":"%[1]s","timestamp":"%[2]s","message":{"role":"assistant","model":"m","usage":{"input":3,"cacheRead":70,"cacheWrite":7}}}`, 80, 70, 7, true},
		{"antigravity", `{"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","response_id":"%[1]s","created_at":"%[2]s","model":"m","input_tokens":10,"cache_read_tokens":70}`, 80, 70, 0, false},
		{"freehand", `{"kind":"model_call","status":"completed","turn":"%[1]s","ts":%[3]d,"model":"m","input_tokens":80,"cached_tokens":70,"cache_write_tokens":4}`, 80, 70, 4, true},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			home := t.TempDir()
			root := filepath.Join(home, "workspaces")
			work := filepath.Join(root, "task", "workdir")
			source := Source{Provider: tc.provider, Model: "m", SessionID: "session-1", WorkDir: work, Root: root, Home: home}
			var path string
			switch tc.provider {
			case "claude":
				path = filepath.Join(home, ".claude", "projects", slugPattern.ReplaceAllString(work, "-"), "session-1.jsonl")
			case "codex":
				path = filepath.Join(filepath.Dir(work), "codex-home", "sessions", "2026", "12", "26", "rollout-2026-session-1.jsonl")
			case "pi":
				path = filepath.Join(home, ".pi", "agent", "sessions", "--"+replaceSlashes(work[1:])+"--", "x_session-1.jsonl")
			case "antigravity":
				path = filepath.Join(home, ".gemini", "antigravity-cli", "brain", "session-1", ".system_generated", "logs", "transcript_full.jsonl")
			case "freehand":
				path = filepath.Join(filepath.Dir(work), "freehand-home", "sessions", "session-1", "log", "journal.jsonl")
			}
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			line := func(id string, when time.Time) string {
				if tc.provider == "freehand" {
					return fmt.Sprintf(tc.body, id, when.Format(time.RFC3339), when.Unix())
				}
				return fmt.Sprintf(tc.body, id, when.Format(time.RFC3339))
			}
			log := line("prev", at.Add(-time.Minute)) + "\n" + line("last", at.Add(2*time.Second)) + "\n" + line("first", at.Add(time.Second)) + "\n" + line("first", at.Add(time.Second)) + "\n"
			if err := os.WriteFile(path, []byte(log), 0600); err != nil {
				t.Fatal(err)
			}
			result := Read(t.Context(), source).Measure(Observation{Provider: tc.provider, Model: "m", SessionID: source.SessionID, ObservedAt: at.Add(3 * time.Second)}, at, at.Add(3*time.Second))
			if result.MissingReason != "" || result.First == nil || result.Last == nil || result.PrecedingRequestAt == nil {
				t.Fatalf("missing boundary %+v", result)
			}
			for _, req := range []*Request{result.First, result.Last} {
				if req.Input != tc.input || req.CacheRead != tc.read || (req.CacheWrite != nil) != tc.knownWrite || req.CacheWrite != nil && *req.CacheWrite != tc.write {
					t.Fatalf("wrong provider counters %+v", req)
				}
			}
			if !result.First.At.Equal(at.Add(time.Second)) || !result.Last.At.Equal(at.Add(2*time.Second)) || !result.PrecedingRequestAt.Equal(at.Add(-time.Minute)) {
				t.Fatalf("wrong time ordering %+v", result)
			}
			if err := result.Validate(); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			missing := Read(t.Context(), source).Measure(Observation{Provider: tc.provider, Model: "m"}, at, at.Add(time.Second))
			if missing.MissingReason != "transcript_unavailable" || missing.First != nil || missing.Last != nil {
				t.Fatalf("deleted log appeared measured %+v", missing)
			}
		})
	}
}

func replaceSlashes(path string) string {
	return strings.ReplaceAll(path, "/", "-")
}

func TestCacheObservationCompactionAndIncompleteBoundaries(t *testing.T) {
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	n, z := int64(100), int64(0)
	request := func(offset time.Duration, id, model string) event {
		return event{at: at.Add(offset), id: id, model: model, input: &n, cached: &z}
	}
	e := Events{events: []event{
		request(-time.Minute, "prior", "m"),
		{at: at.Add(-time.Second), compact: true},
		request(time.Second, "first", "m"),
		{at: at.Add(2 * time.Second), compact: true},
	}}
	observation := e.Measure(Observation{Provider: "codex", Model: "m"}, at, at.Add(3*time.Second))
	if !observation.Compacted || observation.PrecedingRequestAt != nil || observation.First == nil || observation.First.CacheRead != 0 ||
		observation.Last != nil || observation.MissingReason != "unmeasured_boundary" {
		t.Fatalf("wrong compact boundary %+v", observation)
	}
	e.events = []event{request(-time.Minute, "prior", ""), request(time.Second, "first", "")}
	observation = e.Measure(Observation{Provider: "codex", Model: "m"}, at, at.Add(3*time.Second))
	if observation.First == nil || !observation.First.ModelInferred || observation.PrecedingRequestAt == nil {
		t.Fatalf("legacy Codex request not inferred %+v", observation)
	}
	observation = e.Measure(Observation{Provider: "pi", Model: "m"}, at, at.Add(3*time.Second))
	if observation.First != nil || observation.MissingReason != "unmeasured_boundary" {
		t.Fatalf("inferred non-Codex model %+v", observation)
	}
}

func TestCacheObservationRejectsHistorySymlinkEscape(t *testing.T) {
	root := t.TempDir()
	external := t.TempDir()
	work := filepath.Join(root, "task", "workdir")
	store := filepath.Join(filepath.Dir(work), "codex-home")
	if err := os.MkdirAll(filepath.Dir(store), 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(external, "sessions", "2026", "12", "26", "rollout-2026-session-1.jsonl")
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, store); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	source := Source{Provider: "codex", Model: "m", SessionID: "session-1", WorkDir: work, Root: root}
	if _, err := source.path(); err == nil {
		t.Fatal("historical transcript escaped the configured workspace root")
	}
}

func TestCacheObservationLegacyPiAndNumberSemantics(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(home, ".multica", "pi-sessions", "20261226T100000.000000001.jsonl")
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"message","id":"one","timestamp":"2026-12-26T10:00:00Z","message":{"role":"assistant","provider":"anthropic","model":"m","usage":{"input":1e1,"cacheRead":70.0,"cacheWrite":0}}}`
	if err := os.WriteFile(file, []byte(line+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	source := Source{Provider: "pi", Model: "anthropic/m", SessionID: file, Home: home}
	start := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	observation := Read(t.Context(), source).Measure(Observation{Provider: "pi", Model: source.Model}, start, start.Add(time.Minute))
	if observation.First == nil || observation.First.Input != 80 || observation.First.CacheRead != 70 ||
		observation.First.CacheWrite == nil || *observation.First.CacheWrite != 0 {
		t.Fatalf("legacy Pi route or numeric counter mismatch %+v", observation)
	}
	var invalid object
	if err := json.Unmarshal([]byte(`{"string":"0","fraction":1.1,"negative":-5,"too_large":9007199254740992}`), &invalid); err != nil {
		t.Fatal(err)
	}
	for key := range invalid {
		if invalid.int(key) != nil {
			t.Fatalf("invalid %s counter was accepted", key)
		}
	}
}
