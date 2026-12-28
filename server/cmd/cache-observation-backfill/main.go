// Backfill cache observations from a private, read-only history.sql export.
// The destination must contain the corresponding workspace task ledger.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/cachemeter"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type historyTask struct {
	ID           string     `json:"id"`
	WorkspaceID  string     `json:"workspace_id"`
	SessionID    string     `json:"session_id"`
	WorkDir      string     `json:"work_dir"`
	Routes       [][]string `json:"routes"`
	FreshSession bool       `json:"force_fresh_session"`
	StartedAt    time.Time  `json:"started_at"`
	CompletedAt  time.Time  `json:"completed_at"`
	Cutoff       time.Time  `json:"cutoff"`
}

type tally struct {
	Written int64          `json:"written"`
	Tasks   int            `json:"tasks"`
	First   int            `json:"first_measured"`
	Last    int            `json:"last_measured"`
	Missing map[string]int `json:"missing"`
}

func run(ctx context.Context, root, dsn string) error {
	if root == "" || dsn == "" {
		return fmt.Errorf("workspaces-root and CACHE_OBSERVATION_DATABASE_URL are required")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("workspaces-root is unavailable")
	}
	groups := make(map[cachemeter.Source][]historyTask)
	underRoot := false
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		var t historyTask
		if err := json.Unmarshal(scanner.Bytes(), &t); err != nil {
			return fmt.Errorf("invalid history export: %w", err)
		}
		if t.CompletedAt.IsZero() || !t.Cutoff.IsZero() && t.CompletedAt.After(t.Cutoff) {
			continue
		}
		// Task directories sit at <root>/<task>/<workdir>. A parent directory given
		// by mistake would silently record every transcript as unavailable.
		underRoot = underRoot || filepath.Dir(filepath.Dir(t.WorkDir)) == root
		s := cachemeter.Source{Root: root, WorkDir: t.WorkDir, SessionID: t.SessionID,
			ClaudeConfigDir: os.Getenv("CLAUDE_CONFIG_DIR"), PiAgentDir: os.Getenv("PI_CODING_AGENT_DIR")}
		if len(t.Routes) == 1 && len(t.Routes[0]) == 2 {
			s.Provider, s.Model = t.Routes[0][0], t.Routes[0][1]
		}
		groups[s] = append(groups[s], t)
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if len(groups) == 0 {
		return fmt.Errorf("no terminal tasks in history export")
	}
	if !underRoot {
		return fmt.Errorf("no task directory lies two levels below workspaces-root; pass the workspace's own directory")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	queries := db.New(pool)
	totals := map[string]*tally{}
	for source, tasks := range groups {
		events := cachemeter.Read(ctx, source)
		if source.Provider == "" {
			events.MissingReason = "no_usage_route"
		}
		// One transcript read per path/model/session, then discard events.
		sort.Slice(tasks, func(i, j int) bool { return tasks[i].StartedAt.Before(tasks[j].StartedAt) })
		group := totals[source.Provider]
		if group == nil {
			group = &tally{Missing: map[string]int{}}
			totals[source.Provider] = group
		}
		for _, task := range tasks {
			observation := events.Measure(cachemeter.Observation{
				Provider: source.Provider, Model: source.Model, SessionID: source.SessionID, WorkDir: source.WorkDir,
				FreshSession: task.FreshSession, ObservedAt: task.CompletedAt,
			}, task.StartedAt, task.CompletedAt)
			if err := observation.Validate(); err != nil {
				return fmt.Errorf("invalid derived measurement for %s: %w", task.ID, err)
			}
			var id, workspace pgtype.UUID
			if err := id.Scan(task.ID); err != nil {
				return err
			}
			if err := workspace.Scan(task.WorkspaceID); err != nil {
				return err
			}
			payload, err := json.Marshal(observation)
			if err != nil {
				return err
			}
			written, err := queries.UpsertTaskCacheObservation(ctx, db.UpsertTaskCacheObservationParams{TaskID: id, WorkspaceID: workspace, Observation: payload, Source: "history"})
			if err != nil {
				return fmt.Errorf("store measurement for %s: %w", task.ID, err)
			}
			group.Tasks++
			group.Written += written
			if observation.First != nil {
				group.First++
			}
			if observation.Last != nil {
				group.Last++
			}
			if observation.MissingReason != "" {
				group.Missing[observation.MissingReason]++
			}
		}
	}
	return json.NewEncoder(os.Stdout).Encode(totals)
}

func main() {
	root := flag.String("workspaces-root", "", "absolute daemon workspace directory")
	flag.Parse()
	if err := run(context.Background(), *root, os.Getenv("CACHE_OBSERVATION_DATABASE_URL")); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
