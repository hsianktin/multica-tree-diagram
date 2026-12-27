package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/internal/agentquota"
)

// Antigravity quota collection (DEMO1-2865). The daemon that runs agy is the
// only place its signed-in quota can be read, so it reads `agy usage --json`
// about once a minute and sends the cleaned reading with its compute report.
// Compute-only daemons host no agents and never read it.

const (
	antigravityUsageEvery     = time.Minute
	antigravityUsageTimeout   = 20 * time.Second
	antigravityUsageMaxOutput = 1 << 20
)

type antigravityUsage struct {
	mu      sync.Mutex
	reading *agentquota.AntigravityReading
	// run executes `<path> usage --json` and returns its stdout. Tests
	// replace it; nil means the real command.
	run func(ctx context.Context, path string) ([]byte, error)
}

// refresh reads the quota once. A reading without any usable window counts
// as a failed refresh: the last good reading is kept with its own time and
// the error, so the server reports it as stale. An empty path means agy is
// not available on this daemon: any earlier reading is dropped so the server
// reports the provider as unconfigured rather than serving an old reading as
// current.
func (u *antigravityUsage) refresh(ctx context.Context, path string, now time.Time) {
	if path == "" {
		u.mu.Lock()
		u.reading = nil
		u.mu.Unlock()
		return
	}
	run := u.run
	if run == nil {
		run = runAgyUsage
	}
	ctx, cancel := context.WithTimeout(ctx, antigravityUsageTimeout)
	out, err := run(ctx, path)
	cancel()
	var groups []agentquota.AntigravityGroup
	if err == nil {
		groups, err = agentquota.ParseAntigravityUsage(out)
	}

	u.mu.Lock()
	defer u.mu.Unlock()
	next := &agentquota.AntigravityReading{}
	if err != nil {
		// Keep the last good groups so the server can show them as stale.
		if u.reading != nil {
			next.ReadAt, next.Groups = u.reading.ReadAt, u.reading.Groups
		}
		next.Error = err.Error()
	} else {
		// A group missing from this reading stays, marked stale, so it is
		// not silently dropped from the status bar or dispatch.
		if u.reading != nil {
			groups = agentquota.MergeAntigravityGroups(groups, u.reading.Groups, u.reading.ReadAt, now)
		}
		next.ReadAt = now.UTC().Format(time.RFC3339)
		next.Groups = groups
	}
	u.reading = next
}

// latest returns the current reading, or nil when agy is not available.
// The reading is replaced, never edited, so sharing it is safe.
func (u *antigravityUsage) latest() *agentquota.AntigravityReading {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.reading
}

// runAgyUsage runs agy and keeps stdout only: stderr can carry account
// details and is never forwarded.
func runAgyUsage(ctx context.Context, path string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, path, "usage", "--json")
	var stdout bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &stdout, n: antigravityUsageMaxOutput}
	cmd.Stderr = io.Discard
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, errors.New("agy usage timed out")
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return nil, fmt.Errorf("agy usage exited with status %d", exit.ExitCode())
		}
		return nil, errors.New("agy usage could not be started")
	}
	return stdout.Bytes(), nil
}

type limitedWriter struct {
	w io.Writer
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n <= 0 {
		return len(p), nil
	}
	keep := p
	if len(keep) > l.n {
		keep = keep[:l.n]
	}
	l.n -= len(keep)
	if _, err := l.w.Write(keep); err != nil {
		return 0, err
	}
	return len(p), nil
}

// antigravityUsageLoop refreshes the reading while the daemon runs.
func (d *Daemon) antigravityUsageLoop(ctx context.Context) {
	ticker := time.NewTicker(antigravityUsageEvery)
	defer ticker.Stop()
	for {
		d.agyUsage.refresh(ctx, d.agents()["antigravity"].Path, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
