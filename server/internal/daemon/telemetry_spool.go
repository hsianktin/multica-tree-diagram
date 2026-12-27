package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// A finished run's telemetry must survive an endpoint that is down.
//
// The first cut sent each chunk twice and then dropped it. Against a server
// returning 503 for both attempts — a restart, a draining node, a bad gateway —
// the run's whole account was lost, and the next run behind it dropped too once
// sixteen uploads were in flight. ISS-13's job is that every LLM request and
// command execution is stored with no duration missing, so "the endpoint was
// briefly unreachable" cannot be a reason to forget one.
//
// Delivery is therefore durable: a report that cannot be delivered is written to
// a spool file under the daemon's workspaces root (atomically, via rename) and a
// sweeper retries it until the server accepts the batch or the spool entry ages
// out. The spool also survives a daemon restart, which is the other half of the
// same failure: a restart in the middle of an outage used to lose every report
// that had not yet landed.

const (
	// telemetrySpoolRetryInterval is how often the sweeper looks for work that
	// failed to send. Delivery is not latency-sensitive — the run has ended —
	// and a busy interval would hammer a server that is already unwell.
	telemetrySpoolRetryInterval = 15 * time.Second
	// telemetrySpoolMaxAge bounds how long an undeliverable report is kept. It is
	// deliberately long: an outage that outlives it is an incident, and the worse
	// failure is silently forgetting telemetry that could still be delivered.
	telemetrySpoolMaxAge = 7 * 24 * time.Hour
	// telemetrySpoolMaxEntries bounds the spool so an endpoint that never
	// recovers cannot fill the disk. At the cap the OLDEST entry is dropped (and
	// logged as lost), because the newest runs are the ones an operator is
	// looking at.
	telemetrySpoolMaxEntries = 512
	// telemetryRetryBudget is how long one sweeper pass may spend sending. It is
	// larger than a live report's budget because a sweeper has no slot to hold,
	// but still finite so one pass cannot run forever.
	telemetryRetryBudget = 20 * time.Second
)

// telemetrySpool is the on-disk queue of undelivered reports.
type telemetrySpool struct {
	dir string
	log *slog.Logger

	mu sync.Mutex
	// inflight is the tasks currently being sent by a live report or a sweep,
	// so the same run is not uploaded twice concurrently.
	inflight map[string]bool
}

func newTelemetrySpool(root string, log *slog.Logger) *telemetrySpool {
	if root == "" {
		return nil
	}
	return &telemetrySpool{
		dir:      filepath.Join(root, "telemetry-spool"),
		log:      log,
		inflight: map[string]bool{},
	}
}

// telemetrySpoolEntry is one task's undelivered spans. The task id is the file
// name stem so a restart can resume without parsing every file.
type telemetrySpoolEntry struct {
	TaskID string                  `json:"task_id"`
	Spans  []TaskTelemetrySpanData `json:"spans"`
}

func (s *telemetrySpool) path(taskID string) string {
	// Task ids are server UUIDs; anything else is refused rather than escaped
	// into a path, so a malformed id cannot write outside the spool.
	return filepath.Join(s.dir, sanitizeSpoolName(taskID)+".json")
}

func sanitizeSpoolName(taskID string) string {
	var b strings.Builder
	for _, r := range taskID {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}

// save writes one entry atomically. A crash mid-write leaves the previous entry
// (or none) rather than a truncated JSON that the sweeper cannot read.
func (s *telemetrySpool) save(taskID string, spans []TaskTelemetrySpanData) error {
	if s == nil || len(spans) == 0 {
		return nil
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	body, err := json.Marshal(telemetrySpoolEntry{TaskID: taskID, Spans: spans})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, s.path(taskID))
}

// load reads one task's pending spans, if any.
func (s *telemetrySpool) load(taskID string) ([]TaskTelemetrySpanData, bool) {
	if s == nil {
		return nil, false
	}
	body, err := os.ReadFile(s.path(taskID))
	if err != nil {
		return nil, false
	}
	var entry telemetrySpoolEntry
	if err := json.Unmarshal(body, &entry); err != nil {
		// A corrupt entry cannot be replayed; drop it so it does not block the
		// sweeper forever, and say so.
		s.log.Warn("telemetry spool entry unreadable", "task", shortID(taskID), "error", err)
		os.Remove(s.path(taskID))
		return nil, false
	}
	if len(entry.Spans) == 0 {
		os.Remove(s.path(taskID))
		return nil, false
	}
	return entry.Spans, true
}

// remove deletes a delivered entry.
func (s *telemetrySpool) remove(taskID string) {
	if s == nil {
		return
	}
	if err := os.Remove(s.path(taskID)); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.log.Warn("telemetry spool entry not removed", "task", shortID(taskID), "error", err)
	}
}

// pending lists the task ids with an undelivered entry, oldest first so the
// sweeper drains in arrival order.
func (s *telemetrySpool) pending() []string {
	if s == nil {
		return nil
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil
	}
	type item struct {
		taskID string
		mod    time.Time
	}
	items := make([]item, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".json") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		items = append(items, item{
			taskID: strings.TrimSuffix(name, ".json"),
			mod:    info.ModTime(),
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].mod.Before(items[j].mod) })
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.taskID)
	}
	return ids
}

// prune bounds the spool by count and age. It runs before a save so a full spool
// makes room for the newest run rather than refusing it.
func (s *telemetrySpool) prune() {
	ids := s.pending()
	now := time.Now()
	for i, taskID := range ids {
		info, err := os.Stat(s.path(taskID))
		if err != nil {
			continue
		}
		tooOld := now.Sub(info.ModTime()) > telemetrySpoolMaxAge
		tooMany := len(ids)-i > telemetrySpoolMaxEntries
		if !tooOld && !tooMany {
			continue
		}
		s.log.Warn("telemetry spool entry expired undelivered",
			"task", shortID(taskID), "age", now.Sub(info.ModTime()).Round(time.Second))
		os.Remove(s.path(taskID))
	}
}

// claim marks a task as being sent, so a live report and a sweep do not upload
// the same run at once. It reports false when the task is already in flight.
func (s *telemetrySpool) claim(taskID string) bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inflight[taskID] {
		return false
	}
	s.inflight[taskID] = true
	return true
}

func (s *telemetrySpool) release(taskID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	delete(s.inflight, taskID)
	s.mu.Unlock()
}

// telemetryDeliverer sends one report's spans, chunk by chunk, to the server.
//
// Every chunk is retried on a transient failure. A chunk that still fails keeps
// its spans in the undelivered remainder, which the reporter spools: a partial
// delivery is remembered as a partial delivery, never as a complete one.
func (r *telemetryReporter) deliver(ctx context.Context, taskID string, spans []telemetrySpan, budget time.Duration) (persisted int, missing []TaskTelemetrySpanData) {
	deadline, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	for start := 0; start < len(spans); start += telemetryChunk {
		endIdx := start + telemetryChunk
		if endIdx > len(spans) {
			endIdx = len(spans)
		}
		payload := spanPayload(spans[start:endIdx])
		if err := r.sendChunk(deadline, taskID, payload); err != nil {
			r.log.Warn("report run telemetry chunk failed",
				"task", shortID(taskID), "spans", len(payload), "of", len(spans), "error", err)
			// The rest of the run is undelivered too: a later chunk would arrive
			// out of order and the sweeper sends the entry whole anyway.
			for _, span := range spans[start:] {
				missing = append(missing, spanPayloadOne(span))
			}
			return persisted, missing
		}
		persisted += len(payload)
	}
	return persisted, nil
}

// telemetrySweeper retries spooled reports until they land, and runs at daemon
// start so a restart mid-outage resumes delivery instead of forgetting it.
type telemetrySweeper struct {
	spool    *telemetrySpool
	reporter *telemetryReporter
}

// Run sweeps until ctx ends.
func (s *telemetrySweeper) Run(ctx context.Context) {
	if s == nil || s.spool == nil {
		return
	}
	ticker := time.NewTicker(telemetrySpoolRetryInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.sweep(ctx)
		}
	}
}

// sweep makes one pass over the spool. A delivered entry is removed; an entry
// that fails again is left for the next pass.
func (s *telemetrySweeper) sweep(ctx context.Context) int {
	if s == nil || s.spool == nil {
		return 0
	}
	delivered := 0
	for _, taskID := range s.spool.pending() {
		if !s.spool.claim(taskID) {
			continue
		}
		spans, ok := s.spool.load(taskID)
		if !ok {
			s.spool.release(taskID)
			continue
		}
		_, missing := s.reporter.deliver(ctx, taskID, payloadSpans(spans), telemetryRetryBudget)
		if len(missing) == 0 {
			s.spool.remove(taskID)
			delivered++
			s.reporter.log.Info("run telemetry replayed after recovery", "task", shortID(taskID), "spans", len(spans))
		} else if err := s.spool.save(taskID, missing); err != nil {
			s.reporter.log.Warn("telemetry spool entry not rewritten", "task", shortID(taskID), "error", err)
		}
		s.spool.release(taskID)
	}
	return delivered
}

// payloadSpans turns wire payloads back into the tracker's span shape, so a
// spooled entry goes through the same chunker as a fresh report.
func payloadSpans(payload []TaskTelemetrySpanData) []telemetrySpan {
	spans := make([]telemetrySpan, 0, len(payload))
	for _, p := range payload {
		started, ok := parseTaskInstant(p.StartedAt)
		if !ok {
			continue
		}
		ended := started
		if p.EndedAt != "" {
			if parsed, ok := parseTaskInstant(p.EndedAt); ok {
				ended = parsed
			}
		}
		spans = append(spans, telemetrySpan{
			StateKind:         p.StateKind,
			ToolName:          p.ToolName,
			CallID:            p.CallID,
			StartedAt:         started,
			EndedAt:           ended,
			InputTokens:       p.InputTokens,
			OutputTokens:      p.OutputTokens,
			CachedInputTokens: p.CachedInputTokens,
			InferenceTokens:   p.InferenceTokens,
			TokenSource:       p.TokenSource,
			Overlap:           p.Parallelism,
		})
	}
	return spans
}

func spanPayloadOne(span telemetrySpan) TaskTelemetrySpanData {
	return spanPayload([]telemetrySpan{span})[0]
}

// spoolPathFor logs where the spool lives, so an operator can inspect it.
func (s *telemetrySpool) String() string {
	if s == nil {
		return ""
	}
	return s.dir
}

var _ = fmt.Sprintf
