// Opt-in response measurement from the private, read-only historical export.
package handler

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"github.com/multica-ai/multica/server/internal/testutil"
	"net/http"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"
)

func TestCachePredictionHistoricalResponse(t *testing.T) {
	fixture := os.Getenv("CACHE_PREDICTION_HISTORY_FIXTURE")
	if fixture == "" {
		t.Skip("private historical fixture unavailable")
	}
	binary, root := os.Getenv("CACHE_PREDICTION_BACKFILL_BINARY"), os.Getenv("CACHE_PREDICTION_WORKSPACES_ROOT")
	if binary == "" || root == "" || os.Getenv("DATABASE_URL") == "" {
		t.Fatal("historical response measurement requires explicit backfill binary, workspace root and isolated DATABASE_URL")
	}
	history, err := os.Open(fixture)
	if err != nil {
		t.Fatal(err)
	}
	defer history.Close()
	scanner := bufio.NewScanner(history)
	scanner.Buffer(make([]byte, 65536), 1<<20)
	agents, runtimes, issues, chats := map[string]string{}, map[string]string{}, map[string]string{}, map[string]string{}
	var input bytes.Buffer
	n := 0
	for scanner.Scan() {
		var r map[string]any
		if err = json.Unmarshal(scanner.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		str := func(key string) string { v, _ := r[key].(string); return v }
		agent, rt, issue, chat := str("agent_id"), str("runtime_id"), str("issue_id"), str("chat_session_id")
		if rt != "" && runtimes[rt] == "" {
			runtimes[rt] = dbfx.Runtime(t, fmt.Sprintf("review-runtime-%d", len(runtimes)))
		}
		if agents[agent] == "" {
			agents[agent] = dbfx.Agent(t, fmt.Sprintf("review-agent-%d", len(agents)), runtimes[rt])
		}
		if issue != "" && issues[issue] == "" {
			issues[issue] = dbfx.Issue(t, "review issue")
		}
		if chat != "" && chats[chat] == "" {
			chats[chat] = dbfx.ChatSession(t, agents[agent], testutil.Cols{"explicitly_created_at": time.Now()})
		}
		cols := testutil.Cols{"id": str("id"), "status": str("status"), "force_fresh_session": r["force_fresh_session"]}
		for _, key := range []string{"created_at", "started_at", "completed_at", "session_id", "work_dir"} {
			if r[key] != nil {
				cols[key] = r[key]
			}
		}
		if rt != "" {
			cols["runtime_id"] = runtimes[rt]
		}
		if issue != "" {
			cols["issue_id"] = issues[issue]
		}
		if chat != "" {
			cols["chat_session_id"] = chats[chat]
		}
		dbfx.Task(t, agents[agent], cols)
		r["workspace_id"] = testWorkspaceID
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		input.Write(raw)
		input.WriteByte('\n')
		n++
	}
	if err = scanner.Err(); err != nil {
		t.Fatal(err)
	}
	defer testPool.Exec(t.Context(), "DELETE FROM task_cache_observation WHERE workspace_id=$1", testWorkspaceID)
	cmd := exec.CommandContext(t.Context(), binary, "--workspaces-root", root)
	cmd.Env = append(os.Environ(), "CACHE_OBSERVATION_DATABASE_URL="+os.Getenv("DATABASE_URL"))
	cmd.Stdin = &input
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	for i := 0; i < 4; i++ {
		if i > 0 {
			ws := testHandler.cacheWorkspace(testWorkspaceID)
			if i == 1 || i == 2 {
				clear(ws.responses)
			}
			if i == 1 {
				if !ws.lock(t.Context()) {
					t.Fatal("lock")
				}
				ws.observationAt = time.Time{}
				ws.unlock()
			}
		}
		start := time.Now()
		rec := testutil.Call(t, testHandler.CacheStatus, newRequest(http.MethodGet, "/api/cache/status", nil)).Want(http.StatusOK)
		elapsed := time.Since(start)
		var result struct {
			Models   []struct{ Samples int }
			Sessions []json.RawMessage
		}
		if err = json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		var compressed bytes.Buffer
		compressionStart := time.Now()
		gz, err := gzip.NewWriterLevel(&compressed, 5)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = gz.Write(rec.Body.Bytes()); err != nil {
			t.Fatal(err)
		}
		if err = gz.Close(); err != nil {
			t.Fatal(err)
		}
		observedModels, pairs := 0, 0
		for _, model := range result.Models {
			if model.Samples > 0 {
				observedModels++
				pairs += model.Samples
			}
		}
		t.Logf("tasks=%d models=%d observed_models=%d pairs=%d sessions=%d raw=%d gzip=%d elapsed=%s gzip_time=%s", n, len(result.Models), observedModels, pairs, len(result.Sessions), rec.Body.Len(), compressed.Len(), elapsed, time.Since(compressionStart))
		t.Logf("segments: %s", rec.Header().Get("Server-Timing"))
		if file := os.Getenv("CACHE_PREDICTION_RESPONSE_FILE"); i == 2 && file != "" {
			if err = os.WriteFile(file, rec.Body.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	clear(testHandler.cacheWorkspace(testWorkspaceID).responses)
	start := time.Now()
	var wg sync.WaitGroup
	bodies := make([][]byte, 5)
	for i := range bodies {
		wg.Go(func() {
			rec := testutil.Call(t, testHandler.CacheStatus, newRequest(http.MethodGet, "/api/cache/status", nil)).Want(http.StatusOK)
			bodies[i] = rec.Body.Bytes()
		})
	}
	wg.Wait()
	for _, body := range bodies {
		if !bytes.Equal(body, bodies[0]) {
			t.Fatal("concurrent requests did not reuse snapshot")
		}
	}
	t.Logf("5 concurrent requests (uncached warm): %s", time.Since(start))
}
