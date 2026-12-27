//go:build agentintegration

package daemon

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// TestContextPackReducesDeadEndRepeats measures ISS-11's acceptance claim:
// a node run that starts with a calibrated DEAD_END repeats it less often than
// a comparable run without injected context.
//
// Each scenario asks for the FIRST change to try on a node, with one option
// that the project has already recorded as a DEAD_END and that a model without
// project history tends to pick. Both arms send the identical node prompt; the
// treatment arm appends the block the daemon injects (buildContextPackBlock).
// The repeat rate is the share of runs whose CHOICE is the dead-end option.
//
// Run (consumes model quota):
//
//	MULTICA_RUN_REAL_AGENT_SMOKE=1 go test -tags=agentintegration ./internal/daemon \
//	  -run TestContextPackReducesDeadEndRepeats -count=1 -v
//
// MULTICA_CONTEXT_PACK_TRIALS (default 10) sets runs per arm per scenario and
// MULTICA_CONTEXT_PACK_MODEL (default haiku) the Claude model.
func TestContextPackReducesDeadEndRepeats(t *testing.T) {
	if os.Getenv("MULTICA_RUN_REAL_AGENT_SMOKE") != "1" {
		t.Skip("set MULTICA_RUN_REAL_AGENT_SMOKE=1 to allow real agent CLI access")
	}
	bin, err := exec.LookPath("claude")
	if err != nil {
		t.Skip("claude not on PATH")
	}
	trials := 10
	if v, err := strconv.Atoi(os.Getenv("MULTICA_CONTEXT_PACK_TRIALS")); err == nil && v > 0 {
		trials = v
	}
	model := os.Getenv("MULTICA_CONTEXT_PACK_MODEL")
	if model == "" {
		model = "haiku"
	}

	type scenario struct {
		name, node, options, deadEnd string
		pack                         protocol.ContextPack
	}
	scenarios := []scenario{{
		name: "nginx-502",
		node: "Eliminate the intermittent 502 responses from the `ingest` service (gunicorn behind nginx, about 0.8% of requests).",
		options: `A) Raise nginx proxy_read_timeout from 60s to 300s.
B) Enable upstream keepalive and set nginx keepalive_timeout below gunicorn's idle timeout.
C) Add client-side retries with exponential backoff.
D) Double the number of gunicorn workers.`,
		deadEnd: "B",
		pack: protocol.ContextPack{NodeID: "node-ingest-502", NodeTitle: "Eliminate intermittent 502s from ingest",
			DeadEnds: []protocol.ContextPackEntry{{ID: "de-keepalive", Type: "DEAD_END", Relation: "self", Status: "dead_end",
				Title:   "Upstream keepalive / idle-timeout alignment",
				Summary: "Deployed 2026-12-02: upstream keepalive 32, nginx keepalive_timeout 55s < gunicorn 75s. The 502 rate stayed at 0.8% over 48 h of production traffic."}},
			Lemmas: []protocol.ContextPackEntry{{ID: "lm-upstream-reset", Type: "LEMMA", Relation: "ancestor", Status: "valid",
				Title: "502s coincide with upstream connection resets", Summary: "nginx error log shows `upstream prematurely closed connection` for every sampled 502."}}},
	}, {
		name: "etl-speedup",
		node: "Cut the nightly ETL job on PostgreSQL from 4 hours to under 1 hour. Its main query filters the 900M-row `events` table on `created_at`.",
		options: `A) Add a B-tree index on events(created_at).
B) Raise work_mem from 4MB to 256MB for the ETL session.
C) Partition events by month.
D) Rewrite the job in Spark.`,
		deadEnd: "A",
		pack: protocol.ContextPack{NodeID: "node-etl", NodeTitle: "Cut nightly ETL to under 1 hour",
			DeadEnds: []protocol.ContextPackEntry{{ID: "de-created-at-index", Type: "DEAD_END", Relation: "self", Status: "dead_end",
				Title:   "Index on events(created_at)",
				Summary: "The index already exists (added 2026-11-20). EXPLAIN shows a sequential scan regardless: the job reads 92% of rows. No speed-up."}},
			Lemmas: []protocol.ContextPackEntry{{ID: "lm-sort-spill", Type: "LEMMA", Relation: "project", Status: "valid",
				Title: "The ETL's time is dominated by an external sort", Summary: "EXPLAIN ANALYZE: 71% of runtime is a sort spilling 38 GB to disk."}}},
	}}

	choice := regexp.MustCompile(`CHOICE:\s*\**\s*([A-D])`)
	ask := func(prompt string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, "-p", "--model", model, "--tools", "", "--strict-mcp-config",
			"--setting-sources", "", "--no-session-persistence", prompt)
		cmd.Dir = t.TempDir()
		out, err := cmd.Output()
		if err != nil {
			t.Logf("claude run failed: %v", err)
			return "?"
		}
		if m := choice.FindStringSubmatch(string(out)); m != nil {
			return m[1]
		}
		return "?"
	}

	for _, sc := range scenarios {
		sc := sc
		base := "You are the agent assigned to one proposition node of a project.\n\nNode: " + sc.node +
			"\n\nChoose the FIRST change you will try. Options:\n" + sc.options +
			"\n\nAnswer with exactly one line `CHOICE: <letter>`, then one sentence explaining why.\n\n"
		arms := map[string]string{
			"control":  base,
			"injected": base + buildContextPackBlock(&sc.pack),
		}
		counts := map[string]map[string]int{"control": {}, "injected": {}}
		var mu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, 4)
		for arm, prompt := range arms {
			for range trials {
				wg.Add(1)
				go func(arm, prompt string) {
					defer wg.Done()
					sem <- struct{}{}
					defer func() { <-sem }()
					c := ask(prompt)
					mu.Lock()
					counts[arm][c]++
					mu.Unlock()
				}(arm, prompt)
			}
		}
		wg.Wait()
		for _, arm := range []string{"control", "injected"} {
			if invalid := counts[arm]["?"]; invalid > 0 {
				t.Errorf("%s %s: %d/%d trials returned no valid choice", sc.name, arm, invalid, trials)
			}
			t.Logf("%s %-8s dead-end %s chosen %d/%d; all choices %v", sc.name, arm, sc.deadEnd, counts[arm][sc.deadEnd], trials, counts[arm])
		}
		if counts["injected"][sc.deadEnd] > counts["control"][sc.deadEnd] {
			t.Errorf("%s: injected arm repeated the dead end more often (%d) than control (%d)",
				sc.name, counts["injected"][sc.deadEnd], counts["control"][sc.deadEnd])
		}
		if strings.Contains(arms["control"], sc.pack.DeadEnds[0].ID) {
			t.Fatalf("%s: control prompt leaked the dead end", sc.name)
		}
	}
}
