package handler

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/cacheprediction"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"golang.org/x/sync/errgroup"
)

type cacheWorkspace struct {
	gate                  chan struct{}
	engine                *cacheprediction.Engine
	responseGate          chan struct{}
	responses             map[string]cacheResponse
	generation            atomic.Uint64
	observationRows       []cacheprediction.Observation
	observationAt         time.Time
	observationGeneration uint64
}

func (ws *cacheWorkspace) lock(ctx context.Context) bool {
	select {
	case ws.gate <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}
func (ws *cacheWorkspace) unlock() { <-ws.gate }

type cacheResponse struct {
	body       []byte
	expires    time.Time
	generation uint64
}

func cacheResponseKey(user, actorType, actorID string, allowed map[string]struct{}, chats map[string]bool) string {
	keys := make([]string, 0, len(allowed)+len(chats))
	for id := range allowed {
		keys = append(keys, "agent:"+id)
	}
	for id, visible := range chats {
		if visible {
			keys = append(keys, "chat:"+id)
		}
	}
	sort.Strings(keys)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(append([]string{user, actorType, actorID}, keys...), "\x00"))))
}

func writeCacheBody(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func cacheParallel(ctx context.Context, n int, fn func(int)) {
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range min(n, runtime.GOMAXPROCS(0), 8) {
		wg.Go(func() {
			for i := range jobs {
				if ctx.Err() == nil {
					fn(i)
				}
			}
		})
	}
loop:
	for i := range n {
		select {
		case jobs <- i:
		case <-ctx.Done():
			break loop
		}
	}
	close(jobs)
	wg.Wait()
}

type cacheSessionPrediction struct {
	Session       string                          `json:"session"`
	Issue         string                          `json:"issue"`
	Chat          string                          `json:"chat"`
	Agent         string                          `json:"agent_id"`
	Path          cacheprediction.Path            `json:"path"`
	Status        string                          `json:"status"`
	LastRequest   *time.Time                      `json:"last_request_at,omitempty"`
	LocalEvidence []cacheprediction.LocalEvidence `json:"local_evidence,omitempty"`
	Prediction    *cacheprediction.Estimate       `json:"prediction,omitempty"`
}

// cacheContinuity describes the cache left by the last completed request.
func cacheContinuity(status, session string, path cacheprediction.Path, last *time.Time, compacted, freshNext, missing bool) string {
	switch {
	case status == "running" || status == "dispatched":
		return "running"
	case freshNext:
		return "fresh_session"
	case missing:
		return "session_missing"
	case compacted && last == nil:
		return "compacted"
	case status != "completed" || last == nil || session == "" || path.Provider == "" || path.Model == "":
		return "unknown"
	default:
		return ""
	}
}

func (h *Handler) CacheStatus(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	allowed, ok := h.accessibleAgentIDs(r.Context(), workspaceID, actorType, actorID, member.Role)
	if !ok {
		writeError(w, 500, "failed to resolve agent access")
		return
	}
	visibleChats, err := h.cacheVisibleChats(r, workspaceID, userID)
	if err != nil {
		writeError(w, 500, "failed to resolve chat access")
		return
	}
	issueFilter := r.URL.Query().Get("issue")
	var issueID pgtype.UUID
	if issueFilter != "" {
		issue, found := h.loadIssueForUser(w, r, issueFilter)
		if !found {
			return
		}
		issueFilter = uuidToString(issue.ID)
		issueID = issue.ID
	}
	ws := h.cacheWorkspace(workspaceID)
	ctx := r.Context()
	full := issueFilter == "" && r.URL.Query().Get("session") == "" && r.URL.Query().Get("format") != "summary"
	key := ""
	var generation uint64
	if full {
		key = cacheResponseKey(userID, actorType, actorID, allowed, visibleChats)
		select {
		case ws.responseGate <- struct{}{}:
		case <-ctx.Done():
			return
		}
		defer func() { <-ws.responseGate }()
		generation = ws.generation.Load()
		if hit, ok := ws.responses[key]; ok && hit.generation == generation && time.Now().Before(hit.expires) {
			writeCacheBody(w, hit.body)
			return
		}
	}
	requestStart := time.Now()
	var observations []cacheprediction.Observation
	var engine *cacheprediction.Engine
	var sessions []cacheSessionPrediction
	var calibration map[cacheprediction.Path]*cacheCalibration
	var syncElapsed, sessionElapsed, calibrationElapsed time.Duration
	group, readCtx := errgroup.WithContext(ctx)
	group.Go(func() error {
		start := time.Now()
		defer func() { syncElapsed = time.Since(start) }()
		if !ws.lock(readCtx) {
			return readCtx.Err()
		}
		defer ws.unlock()
		currentGeneration := ws.generation.Load()
		if currentGeneration == ws.observationGeneration && time.Since(ws.observationAt) < 3*time.Second {
			observations = ws.observationRows
			engine = ws.engine.Snapshot()
			return nil
		}
		var err error
		observations, err = h.syncCacheObservations(readCtx, workspaceID, ws, time.Now())
		if err != nil {
			return err
		}
		ws.observationRows = observations
		ws.observationAt = time.Now()
		ws.observationGeneration = currentGeneration
		engine = ws.engine.Snapshot()
		return nil
	})
	group.Go(func() error {
		start := time.Now()
		defer func() { sessionElapsed = time.Since(start) }()
		var err error
		sessions, err = h.cacheStatusSessions(readCtx, workspaceID, issueID, issueFilter, r.URL.Query().Get("session"), allowed, visibleChats)
		return err
	})
	group.Go(func() error {
		start := time.Now()
		defer func() { calibrationElapsed = time.Since(start) }()
		var err error
		calibration, err = h.cacheCalibration(readCtx, workspaceID)
		return err
	})
	if err := group.Wait(); err != nil {
		if ctx.Err() == nil {
			writeError(w, 500, "failed to read cache status")
		}
		return
	}
	readElapsed := time.Since(requestStart)
	now := time.Now().UTC().Truncate(time.Millisecond)
	retained := map[cacheprediction.Path]map[int]bool{}
	modelPaths := map[cacheprediction.Path]bool{}
	if issueFilter == "" && r.URL.Query().Get("session") == "" {
		for _, o := range observations {
			modelPaths[o.Path] = true
		}
	}
	for _, s := range sessions {
		if s.Path.Provider != "" && s.Path.Model != "" {
			modelPaths[s.Path] = true
		}
	}
	if ctx.Err() != nil {
		return
	}
	paths := make([]cacheprediction.Path, 0, len(modelPaths))
	for path := range modelPaths {
		paths = append(paths, path)
	}
	sort.Slice(paths, func(i, j int) bool {
		if paths[i].Provider != paths[j].Provider {
			return paths[i].Provider < paths[j].Provider
		}
		return paths[i].Model < paths[j].Model
	})
	base := make([]cacheprediction.Posterior, len(paths))
	sparse := make([]cacheprediction.Posterior, len(paths))
	mids := make([][3]float64, len(paths))
	cacheParallel(ctx, len(paths), func(i int) {
		path := paths[i]
		p := engine.Posterior(path, now)
		base[i] = p
		sparse[i], _ = engine.SparseForecast(p, path, "", now)
		mids[i] = sparse[i].Predict(3600).MidpointSeconds
	})
	if ctx.Err() != nil {
		return
	}
	pathIndex := map[cacheprediction.Path]int{}
	for i, path := range paths {
		pathIndex[path] = i
	}
	posteriorElapsed := time.Since(requestStart) - readElapsed
	supports := make([][]int, len(sessions))
	cacheParallel(ctx, len(sessions), func(i int) {
		s := &sessions[i]
		if s.Status != "" {
			return
		}
		index := pathIndex[s.Path]
		seconds := now.Sub(*s.LastRequest).Seconds()
		var estimate cacheprediction.Estimate
		if engine.HasSession(s.Path, s.Session) {
			p, ids := engine.SparseForecast(base[index], s.Path, s.Session, now)
			supports[i] = ids
			s.LocalEvidence = engine.SessionEvidence(s.Path, s.Session, now)
			estimate = p.Predict(seconds)
		} else {
			estimate = sparse[index].PredictWithMidpoint(seconds, mids[index])
		}
		s.Prediction = &estimate
		s.Status = "more_likely_expired"
		if estimate.Q >= .5 {
			s.Status = "more_likely_reusable"
		}
	})
	if ctx.Err() != nil {
		return
	}
	for i, ids := range supports {
		if len(ids) == 0 {
			continue
		}
		path := sessions[i].Path
		if retained[path] == nil {
			retained[path] = map[int]bool{}
		}
		for _, id := range ids {
			retained[path][id] = true
		}
	}
	forecastElapsed := time.Since(requestStart) - readElapsed - posteriorElapsed
	type curvePoint struct {
		Seconds float64 `json:"seconds"`
		cacheprediction.Estimate
	}
	type model struct {
		GridRef     *int                 `json:"grid_ref,omitempty"`
		Curve       []curvePoint         `json:"curve"`
		Calibration *cacheCalibration    `json:"calibration,omitempty"`
		Path        cacheprediction.Path `json:"path"`
		cacheprediction.Posterior
	}
	list := make([]model, len(paths))
	predictedPaths := map[cacheprediction.Path]bool{}
	for _, s := range sessions {
		if s.Prediction != nil {
			predictedPaths[s.Path] = true
		}
	}
	cacheParallel(ctx, len(paths), func(i int) {
		path := paths[i]
		p := base[i]
		curve := make([]curvePoint, 0, 10)
		for _, seconds := range []float64{1, 60, 300, 900, 1800, 3600, 7200, 21600, 86400, 604800} {
			if ctx.Err() != nil {
				return
			}
			curve = append(curve, curvePoint{seconds, roundedCacheEstimate(sparse[i].PredictWithMidpoint(seconds, mids[i]))})
		}
		if r.URL.Query().Get("format") != "summary" && (p.Samples > 0 || predictedPaths[path]) {
			p = p.Pack(retained[path])
		}
		list[i] = model{nil, curve, calibration[path], path, p}
	})
	if ctx.Err() != nil {
		return
	}
	grids := map[string]int{}
	for i := range list {
		p := &list[i]
		if p.GridWeights == "" {
			continue
		}
		if index, ok := grids[p.GridWeights]; ok {
			p.GridRef = &index
			p.GridWeights = ""
		} else {
			grids[p.GridWeights] = i
		}
	}
	packElapsed := time.Since(requestStart) - readElapsed - posteriorElapsed - forecastElapsed
	response := map[string]any{"as_of": now, "models": list, "gap_basis": "last_request", "measured_gap_bounds_seconds": []int{60, 300, 1800, 3600, 21600, 86400}}
	if r.URL.Query().Get("format") == "summary" {
		response["sessions"] = sessions
	} else {
		rows, agents, statuses := packCacheSessions(sessions, pathIndex)
		response["sessions"], response["agent_ids"], response["statuses"] = rows, agents, statuses
	}
	body, err := json.Marshal(response)
	if err != nil {
		writeError(w, 500, "failed to encode cache response")
		return
	}
	body = append(body, '\n')
	if ctx.Err() != nil {
		return
	}
	if full {
		if len(ws.responses) >= 8 {
			clear(ws.responses)
		}
		ws.responses[key] = cacheResponse{body: body, expires: time.Now().Add(3 * time.Second), generation: generation}
	}
	slog.Debug("cache status timings", "sync", syncElapsed, "sessions_db", sessionElapsed, "calibration_db", calibrationElapsed, "read", readElapsed, "posteriors", posteriorElapsed, "forecasts", forecastElapsed, "pack", packElapsed, "total", time.Since(requestStart))
	w.Header().Set("Server-Timing", fmt.Sprintf("sync;dur=%.2f, sessions_db;dur=%.2f, calibration_db;dur=%.2f, read;dur=%.2f, posterior;dur=%.2f, forecast;dur=%.2f, pack;dur=%.2f", float64(syncElapsed.Microseconds())/1000, float64(sessionElapsed.Microseconds())/1000, float64(calibrationElapsed.Microseconds())/1000, float64(readElapsed.Microseconds())/1000, float64(posteriorElapsed.Microseconds())/1000, float64(forecastElapsed.Microseconds())/1000, float64(packElapsed.Microseconds())/1000))
	writeCacheBody(w, body)
}

func (h *Handler) cacheStatusSessions(ctx context.Context, workspaceID string, issueID pgtype.UUID, issueFilter, sessionFilter string, allowed map[string]struct{}, visibleChats map[string]bool) ([]cacheSessionPrediction, error) {
	rows, err := h.DB.Query(ctx, `
 WITH latest AS (
 SELECT DISTINCT ON (g.agent_id,g.issue_id,g.chat_session_id)
 g.task_id,g.agent_id,g.session_key,g.issue_id,g.chat_session_id,g.provider,g.model,g.status,g.last_request_at,g.is_compacted
 FROM task_cache_observation_gaps g
 WHERE g.workspace_id=$1 AND (g.started_at IS NOT NULL OR g.status='dispatched')
 AND ($2::uuid IS NULL OR g.issue_id=$2)
 ORDER BY g.agent_id,g.issue_id,g.chat_session_id,(g.status IN ('running','dispatched')) DESC,g.started_at DESC NULLS LAST,g.created_at DESC,g.task_id DESC
 ), pending AS (
 SELECT DISTINCT ON (n.agent_id,n.issue_id,n.chat_session_id)
 n.agent_id,n.issue_id,n.chat_session_id,n.force_fresh_session
 FROM agent_task_queue n JOIN agent a ON a.id=n.agent_id
 WHERE a.workspace_id=$1 AND n.status IN ('queued','dispatched','waiting_local_directory')
 ORDER BY n.agent_id,n.issue_id,n.chat_session_id,(n.status<>'queued') DESC,n.priority DESC,n.created_at,n.id
 )
 SELECT g.agent_id::text,coalesce(g.session_key,''),coalesce(g.issue_id::text,''),coalesce(g.chat_session_id::text,''),
 coalesce(g.provider,''),coalesce(g.model,''),g.status,g.last_request_at,coalesce(g.is_compacted,false),
 coalesce(n.force_fresh_session,false),t.session_rollout_missing
 FROM latest g JOIN agent_task_queue t ON t.id=g.task_id
 LEFT JOIN pending n ON n.agent_id=g.agent_id AND n.issue_id IS NOT DISTINCT FROM g.issue_id AND n.chat_session_id IS NOT DISTINCT FROM g.chat_session_id`, parseUUID(workspaceID), issueID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sessions := make([]cacheSessionPrediction, 0)
	for rows.Next() {
		var s cacheSessionPrediction
		var status, agentID string
		var compacted, fresh, missingSession bool
		if err = rows.Scan(&agentID, &s.Session, &s.Issue, &s.Chat, &s.Path.Provider, &s.Path.Model, &status, &s.LastRequest, &compacted, &fresh, &missingSession); err != nil {
			break
		}
		s.Agent = agentID
		if s.Chat != "" && !visibleChats[s.Chat] {
			continue
		}
		if _, exists := allowed[agentID]; !exists {
			continue
		}
		if issueFilter != "" && issueFilter != s.Issue {
			continue
		}
		if sessionFilter != "" && sessionFilter != s.Session && sessionFilter != s.Chat {
			continue
		}
		s.Status = cacheContinuity(status, s.Session, s.Path, s.LastRequest, compacted, fresh, missingSession)

		sessions = append(sessions, s)
	}
	if err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return sessions, nil
}

func (h *Handler) cacheWorkspace(workspaceID string) *cacheWorkspace {
	if existing, ok := h.cachePredictions.Load(workspaceID); ok {
		return existing.(*cacheWorkspace)
	}
	entry, _ := h.cachePredictions.LoadOrStore(workspaceID, &cacheWorkspace{gate: make(chan struct{}, 1), engine: newCacheEngine(), responseGate: make(chan struct{}, 1), responses: map[string]cacheResponse{}})
	return entry.(*cacheWorkspace)
}
func (h *Handler) syncCacheObservations(ctx context.Context, workspaceID string, ws *cacheWorkspace, cutoff time.Time) ([]cacheprediction.Observation, error) {
	rows, err := h.DB.Query(ctx, `
 SELECT task_id::text,session_key,provider,model,completed_at,
 request_gap_seconds::float8,first_cache_read_tokens::numeric * 2 >= first_input_tokens,first_cache_read_tokens::float8/first_input_tokens
 FROM task_cache_observation_gaps g
 WHERE workspace_id=$1 AND is_eligible_pair AND EXISTS (SELECT 1 FROM task_cache_observation c WHERE c.task_id=g.task_id AND c.received_at <= $2) AND EXISTS (SELECT 1 FROM task_cache_observation c WHERE c.task_id=g.previous_task_id AND c.received_at <= $2) AND completed_at <= $2
 AND first_input_tokens>0 AND first_cache_read_tokens IS NOT NULL
 ORDER BY first_request_at,task_id`, parseUUID(workspaceID), cutoff)
	if err != nil {
		return nil, err
	}
	var observations []cacheprediction.Observation
	for rows.Next() {
		var o cacheprediction.Observation
		if err = rows.Scan(&o.ID, &o.Session, &o.Path.Provider, &o.Path.Model, &o.At, &o.Seconds, &o.Hit, &o.Ratio); err != nil {
			break
		}
		observations = append(observations, o)
	}
	rows.Close()
	if err != nil {
		return nil, err
	}
	if rows.Err() != nil {
		return nil, rows.Err()
	}
	if err := ws.engine.SyncContext(ctx, observations); err != nil {
		return nil, err
	}
	return observations, nil
}

func (h *Handler) recordCacheStart(ctx context.Context, workspaceID string, task db.AgentTaskQueue) {
	if task.ForceFreshSession || !task.StartedAt.Valid || len(task.CachePrediction) > 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	shared := h.cacheWorkspace(workspaceID)
	var previous, session, status string
	var compacted, missing, received bool
	var path cacheprediction.Path
	var last *time.Time
	err := h.DB.QueryRow(ctx, `
 SELECT task_id::text, coalesce(session_key,''),coalesce(provider,''),coalesce(model,''),last_request_at,status,coalesce(is_compacted,false), EXISTS(SELECT 1 FROM agent_task_queue prior_task WHERE prior_task.id=task_cache_observation_gaps.task_id AND prior_task.session_rollout_missing), EXISTS(SELECT 1 FROM task_cache_observation c WHERE c.task_id=task_cache_observation_gaps.task_id AND c.received_at <= $6) AND coalesce(completed_at <= $6,false)
 FROM task_cache_observation_gaps
 WHERE workspace_id=$1 AND agent_id=$2 AND issue_id IS NOT DISTINCT FROM $3
 AND chat_session_id IS NOT DISTINCT FROM $4 AND task_id<>$5
 AND started_at < $6
 ORDER BY started_at DESC,task_id DESC LIMIT 1
 `, parseUUID(workspaceID), task.AgentID, task.IssueID, task.ChatSessionID, task.ID, task.StartedAt).Scan(&previous, &session, &path.Provider, &path.Model, &last, &status, &compacted, &missing, &received)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("cache forecast missed reading predecessor", "task_id", task.ID, "error", err)
		}
		return
	}
	if cacheContinuity(status, session, path, last, compacted, false, missing) != "" || last.After(task.StartedAt.Time) {
		return
	}
	if !received {
		slog.Warn("cache forecast missed: predecessor measurement unavailable before start", "task_id", task.ID)
		return
	}
	if !shared.lock(ctx) {
		slog.Warn("cache forecast missed waiting for snapshot", "task_id", task.ID)
		return
	}
	ws := &cacheWorkspace{engine: shared.engine.Snapshot()}
	shared.unlock()
	if _, err = h.syncCacheObservations(ctx, workspaceID, ws, task.StartedAt.Time); err != nil {
		slog.Warn("cache forecast missed", "task_id", task.ID, "error", err)
		return
	}
	posterior := ws.engine.PosteriorForSession(path, session, task.StartedAt.Time)
	p, q := posterior.MeanAndQ(task.StartedAt.Time.Sub(*last).Seconds())
	hits := 0
	for _, bin := range posterior.Measured {
		hits += bin[1]
	}
	baseline := (float64(hits) + 1) / (float64(posterior.Samples) + 2)
	payload, err := json.Marshal(map[string]any{"previous_task_id": previous, "provider": path.Provider, "model": path.Model, "p": p, "q": q, "baseline_p": baseline, "at": task.StartedAt.Time})
	if err != nil {
		slog.Warn("cache forecast serialization failed", "task_id", task.ID, "error", err)
		return
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		slog.Warn("cache forecast missed", "task_id", task.ID, "error", err)
		return
	}
	defer tx.Rollback(ctx)
	var currentStatus string
	if err = tx.QueryRow(ctx, "SELECT status FROM agent_task_queue WHERE id=$1 FOR UPDATE", task.ID).Scan(&currentStatus); err != nil {
		slog.Warn("cache forecast missed", "task_id", task.ID, "error", err)
		return
	}
	result, err := tx.Exec(ctx, `UPDATE agent_task_queue SET cache_prediction=$2 WHERE id=$1 AND cache_prediction IS NULL AND status='running' AND NOT EXISTS (SELECT 1 FROM task_cache_observation WHERE task_id=$1)`, task.ID, payload)
	if err != nil {
		slog.Warn("persist cache prediction failed", "error", err)
		return
	}
	if err = tx.Commit(ctx); err != nil {
		slog.Warn("cache forecast commit failed", "error", err)
		return
	}
	if result.RowsAffected() == 0 {
		slog.Warn("cache forecast missed or already recorded", "task_id", task.ID)
	}

}

type cacheCalibrationDay struct {
	Day   string  `json:"day"`
	N     int     `json:"n"`
	Brier float64 `json:"brier"`
}

type cacheCalibration struct {
	Daily             []cacheCalibrationDay `json:"daily,omitempty"`
	N                 int                   `json:"n"`
	Brier             float64               `json:"brier"`
	LogLoss           float64               `json:"log_loss"`
	BaselineBrier     float64               `json:"baseline_brier"`
	BaselineLogLoss   float64               `json:"baseline_log_loss"`
	WorseThanBaseline bool                  `json:"worse_than_baseline"`
	// Each bin contains count, sum of forecasts, and sum of observed hits.
	PBins [10][3]float64 `json:"p_bins"`
	QBins [10][3]float64 `json:"q_bins"`
}

func (h *Handler) cacheCalibration(ctx context.Context, workspaceID string) (map[cacheprediction.Path]*cacheCalibration, error) {
	var exists bool
	if err := h.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM agent_task_queue t JOIN agent a ON a.id=t.agent_id WHERE a.workspace_id=$1 AND t.cache_prediction IS NOT NULL)`, parseUUID(workspaceID)).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return map[cacheprediction.Path]*cacheCalibration{}, nil
	}
	rows, err := h.DB.Query(ctx, `
 SELECT g.provider,g.model,(t.cache_prediction->>'p')::float8,(t.cache_prediction->>'q')::float8,(t.cache_prediction->>'baseline_p')::float8,
 g.first_cache_read_tokens::numeric*2>=g.first_input_tokens, g.first_request_at
 FROM task_cache_observation_gaps g JOIN agent_task_queue t ON t.id=g.task_id
 WHERE g.workspace_id=$1 AND g.is_eligible_pair AND g.first_input_tokens>0 AND g.first_cache_read_tokens IS NOT NULL
 AND t.cache_prediction->>'previous_task_id'=g.previous_task_id::text
 AND t.cache_prediction->>'provider'=g.provider AND t.cache_prediction->>'model'=g.model
 ORDER BY g.first_request_at
 `, parseUUID(workspaceID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[cacheprediction.Path]*cacheCalibration{}
	for rows.Next() {
		var path cacheprediction.Path
		var p, q, baseline float64
		var hit bool
		var scoredAt time.Time
		if err := rows.Scan(&path.Provider, &path.Model, &p, &q, &baseline, &hit, &scoredAt); err != nil {
			return nil, err
		}
		c := result[path]
		if c == nil {
			c = &cacheCalibration{}
			result[path] = c
		}
		y := 0.
		if hit {
			y = 1
		}
		c.N++
		c.Brier += (p - y) * (p - y)
		day := scoredAt.UTC().Format("2006-01-02")
		if len(c.Daily) == 0 || c.Daily[len(c.Daily)-1].Day != day {
			c.Daily = append(c.Daily, cacheCalibrationDay{Day: day})
		}
		daily := &c.Daily[len(c.Daily)-1]
		daily.N++
		daily.Brier += (p - y) * (p - y)
		safe := math.Max(1e-12, math.Min(1-1e-12, p))
		c.LogLoss -= y*math.Log(safe) + (1-y)*math.Log1p(-safe)
		c.BaselineBrier += (baseline - y) * (baseline - y)
		c.BaselineLogLoss -= y*math.Log(baseline) + (1-y)*math.Log1p(-baseline)
		pb, qb := int(math.Min(9, p*10)), int(math.Min(9, q*10))
		c.PBins[pb][0]++
		c.PBins[pb][1] += p
		c.PBins[pb][2] += y
		c.QBins[qb][0]++
		c.QBins[qb][1] += q
		c.QBins[qb][2] += y
	}
	for _, c := range result {
		c.Brier /= float64(c.N)
		for i := range c.Daily {
			c.Daily[i].Brier /= float64(c.Daily[i].N)
		}
		c.LogLoss /= float64(c.N)
		c.BaselineBrier /= float64(c.N)
		c.BaselineLogLoss /= float64(c.N)
		c.WorseThanBaseline = c.Brier > c.BaselineBrier || c.LogLoss > c.BaselineLogLoss
	}
	return result, rows.Err()
}

// Reconcile after either side of the measurement/terminal transition arrives.
// The durable view determines eligibility, including late predecessor reports.
func (h *Handler) refreshCacheWorkspace(ctx context.Context, workspaceID string) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ws := h.cacheWorkspace(workspaceID)
	if !ws.lock(ctx) {
		slog.Warn("cache posterior refresh skipped waiting for snapshot", "workspace_id", workspaceID)
		return
	}
	defer ws.unlock()
	generation := ws.generation.Load()
	if rows, err := h.syncCacheObservations(ctx, workspaceID, ws, time.Now()); err != nil {
		slog.Warn("refresh cache posterior failed", "workspace_id", workspaceID, "error", err)
	} else {
		ws.observationRows = rows
		ws.observationAt = time.Now()
		ws.observationGeneration = generation
	}
}

// Preserve the same creator/public-message and task-token binding gates as
// the chat handlers. Load the accessible set once, independent of task count.
func (h *Handler) cacheVisibleChats(r *http.Request, workspaceID, userID string) (map[string]bool, error) {
	result := map[string]bool{}
	if r.Header.Get("X-Actor-Source") == "task_token" {
		if task, found := h.taskFromRequestHeader(r); found && task.ChatSessionID.Valid {
			result[uuidToString(task.ChatSessionID)] = true
		}
		return result, nil
	}
	rows, err := h.DB.Query(r.Context(), `
 SELECT c.id::text FROM chat_session c WHERE c.workspace_id=$1 AND c.creator_id=$2
 AND (c.explicitly_created_at IS NOT NULL OR EXISTS
 (SELECT 1 FROM chat_message m WHERE m.chat_session_id=c.id AND m.message_kind<>'channel_command'))
 `, parseUUID(workspaceID), parseUUID(userID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		result[id] = true
	}
	return result, rows.Err()
}

func newCacheEngine() *cacheprediction.Engine {
	e := cacheprediction.New(.125, 1, 7*24*time.Hour)
	e.FadeParentPrior()
	return e
}

// Task callbacks enqueue best-effort work independently of request cancellation.
// The returned completion channel lets integration tests verify both outcomes.
func (h *Handler) queueCacheStart(workspaceID string, task db.AgentTaskQueue) <-chan struct{} {
	h.invalidateCacheResponses(workspaceID)
	done := make(chan struct{})
	go func() { defer close(done); h.recordCacheStart(context.Background(), workspaceID, task) }()
	return done
}
func (h *Handler) queueCacheRefresh(workspaceID string) <-chan struct{} {
	h.invalidateCacheResponses(workspaceID)
	done := make(chan struct{})
	go func() { defer close(done); h.refreshCacheWorkspace(context.Background(), workspaceID) }()
	return done
}

// packCacheSessions removes repeated keys and dictionary-encodes shared identities.
// The frontend schema restores the public session objects before consumption.
func packCacheSessions(sessions []cacheSessionPrediction, paths map[cacheprediction.Path]int) ([][]any, []string, []string) {
	rows := make([][]any, 0, len(sessions))
	agents, statuses := []string{}, []string{}
	agentIndex, statusIndex := map[string]int{}, map[string]int{}
	intern := func(value string, values *[]string, index map[string]int) int {
		if i, ok := index[value]; ok {
			return i
		}
		i := len(*values)
		*values = append(*values, value)
		index[value] = i
		return i
	}
	roundEvidence := func(v float64) float64 { return roundCacheNumber(v, 12) }
	for _, s := range sessions {
		route, ok := paths[s.Path]
		if !ok {
			route = -1
		}
		row := []any{s.Session, s.Issue, s.Chat, intern(s.Agent, &agents, agentIndex), route, intern(s.Status, &statuses, statusIndex)}
		if s.LastRequest != nil || s.Prediction != nil {
			var last any
			if s.LastRequest != nil {
				last = s.LastRequest.UnixMilli()
			}
			row = append(row, last)
		}
		if p := s.Prediction; p != nil {
			rounded := roundedCacheEstimate(*p)
			row = append(row, []any{rounded.P, rounded.Lower, rounded.Upper, rounded.Q, rounded.MidpointSeconds, rounded.OutsideRange})
			if len(s.LocalEvidence) > 0 {
				evidence := make([][]any, 0, len(s.LocalEvidence))
				for _, e := range s.LocalEvidence {
					evidence = append(evidence, []any{roundEvidence(e.LogGap), e.Hit, roundEvidence(e.Weight)})
				}
				row = append(row, evidence)
			}
		}
		rows = append(rows, row)
	}
	return rows, agents, statuses
}

func roundCacheNumber(v float64, digits int) float64 {
	result, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'g', digits, 64), 64)
	return result
}
func roundedCacheEstimate(e cacheprediction.Estimate) cacheprediction.Estimate {
	e.P = roundCacheNumber(e.P, 9)
	e.Lower = roundCacheNumber(e.Lower, 9)
	e.Upper = roundCacheNumber(e.Upper, 9)
	e.Q = roundCacheNumber(e.Q, 9)
	e.Confidence = math.Max(e.Q, 1-e.Q)
	for i, v := range e.MidpointSeconds {
		e.MidpointSeconds[i] = roundCacheNumber(v, 9)
	}
	return e
}

func (h *Handler) invalidateCacheResponses(workspaceID string) {
	if stored, ok := h.cachePredictions.Load(workspaceID); ok {
		stored.(*cacheWorkspace).generation.Add(1)
	}
}
