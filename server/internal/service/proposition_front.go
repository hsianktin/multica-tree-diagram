package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/proptree"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/workspacefeatures"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// DefaultPropositionFrontWindow is how long a run stays on the Active Front
// after its last activity (PRD M2: run activity within the last 15 minutes).
const DefaultPropositionFrontWindow = 15 * time.Minute

// propositionHeartbeatMinInterval bounds how often one run's heartbeats are
// written to its node. The Front window is minutes long, so a few seconds of
// staleness is invisible, and it keeps transcript bursts off the node row.
const propositionHeartbeatMinInterval = 2 * time.Second

// propositionRunScopeTTL bounds how long a task is remembered as not being a
// node run, in case an event raced the commit that bound it.
const propositionRunScopeTTL = time.Minute

const propositionRunScopeCacheLimit = 20000

// PropositionFrontService keeps each project's Active Front, AND critical path
// and step totals current, and publishes tree.front.updated to the project's
// realtime scope whenever they change.
//
// It recomputes a project when a node or gate of it changes, when one of its
// node runs is queued, claimed, started, reports progress or transcript, or
// ends, and when a Front node's activity window expires. Heartbeats are stored
// on the run that sent them (proposition_node_runs.last_active_at, mirrored to
// proposition_nodes.last_active_at) so every server instance and a restarted
// server see the same Front, and a heartbeat never keeps a different run of
// the node alive. Callbacks from a run that has already finished are ignored
// at the storage boundary: they neither refresh activity nor change progress. The computed flags are stored on the
// nodes (is_active_front, is_critical) for the scheduler.
//
// Unfinished compute jobs make their owner issue's node live as well (see
// proptree.ComputeFront). ComputeJobs reads them from the daemon reports, and
// MarkComputeIssues recomputes the projects of issues whose jobs started,
// changed state or finished.
type PropositionFrontService struct {
	Queries   *db.Queries
	TxStarter TxStarter
	Bus       *events.Bus
	// ComputeJobs returns a workspace's unfinished compute jobs. Nil means
	// no job counts.
	ComputeJobs func(workspaceID string) []FrontComputeJob
	now         func() time.Time

	mu      sync.Mutex
	window  time.Duration
	started bool
	dirty   map[frontProject]bool
	tasks   map[string]frontTaskSignal
	// computeIssues holds owner issues, per workspace, whose jobs changed.
	computeIssues map[string]map[string]bool
	wake          chan struct{}
	last          map[frontProject]string // the last published snapshot, as JSON
	timers        map[frontProject]*time.Timer
	runScope      map[string]frontRunScope
	touched       map[string]time.Time
	idle          *sync.Cond
	busy          bool
	paused        bool
}

type frontProject struct{ workspaceID, projectID string }

// FrontComputeJob is an unfinished (queued or running) compute job and the
// latest daemon report that listed it.
type FrontComputeJob struct {
	ID           string
	Status       string
	OwnerIssueID string
	OwnerAgentID string
	OwnerTaskID  string
	ReportedAt   time.Time
}

// frontTaskSignal is what a task's events since the last recompute reported.
type frontTaskSignal struct {
	heartbeat bool
	// step and total are the latest step report (task:progress with a
	// total), stored on the node as progress_done/progress_total.
	hasSteps    bool
	step, total int
}

type frontRunScope struct {
	project frontProject
	isRun   bool
	until   time.Time // negative entries only
}

// NewPropositionFrontService returns a service using the window from
// MULTICA_PROPOSITION_FRONT_WINDOW (a Go duration), or the default.
func NewPropositionFrontService(q *db.Queries, tx TxStarter, bus *events.Bus) *PropositionFrontService {
	window := DefaultPropositionFrontWindow
	if raw := os.Getenv("MULTICA_PROPOSITION_FRONT_WINDOW"); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			window = d
		} else {
			slog.Warn("ignoring invalid MULTICA_PROPOSITION_FRONT_WINDOW", "value", raw)
		}
	}
	s := &PropositionFrontService{
		Queries: q, TxStarter: tx, Bus: bus, now: time.Now, window: window,
		dirty: map[frontProject]bool{}, tasks: map[string]frontTaskSignal{}, computeIssues: map[string]map[string]bool{}, wake: make(chan struct{}, 1),
		last: map[frontProject]string{}, timers: map[frontProject]*time.Timer{},
		runScope: map[string]frontRunScope{}, touched: map[string]time.Time{},
	}
	s.idle = sync.NewCond(&s.mu)
	return s
}

// Window is the current activity window.
func (s *PropositionFrontService) Window() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.window
}

// SetWindow changes the activity window; tests use it to observe expiry.
func (s *PropositionFrontService) SetWindow(d time.Duration) {
	s.mu.Lock()
	s.window = d
	s.mu.Unlock()
}

// Start subscribes to the bus and runs the recompute loop until ctx ends. It
// also re-evaluates the projects whose stored Front is not empty, so Fronts
// that expired while no server was running are cleared.
func (s *PropositionFrontService) Start(ctx context.Context) {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.mu.Unlock()

	for _, t := range []string{protocol.EventTreeNodeUpdated, protocol.EventTreeGateEvaluated} {
		s.Bus.Subscribe(t, s.onTreeEvent)
	}
	heartbeats := []string{protocol.EventTaskDispatch, protocol.EventTaskRunning, protocol.EventTaskProgress, protocol.EventTaskMessage}
	for _, t := range heartbeats {
		s.Bus.Subscribe(t, func(e events.Event) { s.onTaskEvent(e, true) })
	}
	lifecycle := []string{
		protocol.EventTaskQueued, protocol.EventTaskWaitingLocalDirectory, protocol.EventTaskCompleted,
		protocol.EventTaskFailed, protocol.EventTaskCancelled,
	}
	for _, t := range lifecycle {
		s.Bus.Subscribe(t, func(e events.Event) { s.onTaskEvent(e, false) })
	}

	go s.loop(ctx)
	go func() {
		rows, err := s.Queries.ListPropositionFrontProjects(ctx)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("proposition front: listing stored fronts failed", "error", err)
			}
			return
		}
		for _, row := range rows {
			s.MarkProject(util.UUIDToString(row.WorkspaceID), util.UUIDToString(row.ProjectID))
		}
	}()
}

// MarkProject schedules a recompute of one project.
func (s *PropositionFrontService) MarkProject(workspaceID, projectID string) {
	if workspaceID == "" || projectID == "" {
		return
	}
	s.mu.Lock()
	s.dirty[frontProject{workspaceID, projectID}] = true
	s.mu.Unlock()
	s.signal()
}

// MarkComputeIssues schedules a recompute of the Research projects whose
// nodes the given owner issues work on, after their compute jobs changed.
func (s *PropositionFrontService) MarkComputeIssues(workspaceID string, issueIDs []string) {
	if workspaceID == "" || len(issueIDs) == 0 {
		return
	}
	s.mu.Lock()
	set := s.computeIssues[workspaceID]
	if set == nil {
		set = map[string]bool{}
		s.computeIssues[workspaceID] = set
	}
	for _, id := range issueIDs {
		if id != "" {
			set[id] = true
		}
	}
	s.mu.Unlock()
	s.signal()
}

// resolveComputeIssues maps owner issues to the projects whose Front they
// can change.
func (s *PropositionFrontService) resolveComputeIssues(ctx context.Context, issues map[string]map[string]bool, dirty map[frontProject]bool) {
	for workspaceID, set := range issues {
		wsID, err := util.ParseUUID(workspaceID)
		if err != nil {
			continue
		}
		ids := make([]pgtype.UUID, 0, len(set))
		for id := range set {
			// Owner ids come from daemon reports; skip any that are not UUIDs.
			if u, err := util.ParseUUID(id); err == nil {
				ids = append(ids, u)
			}
		}
		if len(ids) == 0 {
			continue
		}
		rows, err := s.Queries.ListResearchComputeOwnerNodes(ctx, db.ListResearchComputeOwnerNodesParams{WorkspaceID: wsID, IssueIds: ids})
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("proposition front: resolving compute owners failed", "workspace_id", workspaceID, "error", err)
			}
			continue
		}
		for _, row := range rows {
			dirty[frontProject{workspaceID, util.UUIDToString(row.ProjectID)}] = true
		}
	}
}

func (s *PropositionFrontService) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Pause stops recomputation until the returned resume is called; requests made
// meanwhile are kept and run on resume. It returns once a recompute already in
// flight has finished, so no stored flag is written after it returns. Tests
// that seed the stored is_active_front/is_critical flags by hand use it so the
// service does not overwrite them. Flush must not be called while paused.
func (s *PropositionFrontService) Pause() (resume func()) {
	s.mu.Lock()
	s.paused = true
	for s.busy {
		s.idle.Wait()
	}
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		s.paused = false
		s.mu.Unlock()
		s.signal()
	}
}

// Flush blocks until every recompute requested before the call has finished.
// Tests use it to order assertions; production code never needs to wait.
func (s *PropositionFrontService) Flush() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.busy || len(s.dirty) > 0 || len(s.tasks) > 0 || len(s.computeIssues) > 0 {
		s.idle.Wait()
	}
}

func (s *PropositionFrontService) onTreeEvent(e events.Event) {
	payload, ok := e.Payload.(map[string]any)
	if !ok {
		return
	}
	s.MarkProject(e.WorkspaceID, anyUUIDString(payload["project_id"]))
}

func (s *PropositionFrontService) onTaskEvent(e events.Event, heartbeat bool) {
	taskID := e.TaskID
	var steps *protocol.TaskProgressPayload
	switch p := e.Payload.(type) {
	case map[string]any:
		if taskID == "" {
			taskID = anyUUIDString(p["task_id"])
		}
	case protocol.TaskProgressPayload:
		if taskID == "" {
			taskID = p.TaskID
		}
		if p.Total > 0 {
			steps = &p
		}
	}
	if taskID == "" {
		return
	}
	s.mu.Lock()
	sig := s.tasks[taskID]
	sig.heartbeat = sig.heartbeat || heartbeat
	if steps != nil {
		sig.hasSteps, sig.step, sig.total = true, steps.Step, steps.Total
	}
	s.tasks[taskID] = sig
	s.mu.Unlock()
	s.signal()
}

func anyUUIDString(v any) string {
	switch id := v.(type) {
	case string:
		return id
	case pgtype.UUID:
		if id.Valid {
			return util.UUIDToString(id)
		}
	case *pgtype.UUID:
		if id != nil && id.Valid {
			return util.UUIDToString(*id)
		}
	}
	return ""
}

func (s *PropositionFrontService) loop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			s.mu.Lock()
			for _, t := range s.timers {
				t.Stop()
			}
			s.mu.Unlock()
			return
		case <-s.wake:
		}
		for {
			s.mu.Lock()
			tasks, dirty, computeIssues := s.tasks, s.dirty, s.computeIssues
			if s.paused || (len(tasks) == 0 && len(dirty) == 0 && len(computeIssues) == 0) {
				s.busy = false
				s.idle.Broadcast()
				s.mu.Unlock()
				break
			}
			s.tasks, s.dirty, s.computeIssues, s.busy = map[string]frontTaskSignal{}, map[frontProject]bool{}, map[string]map[string]bool{}, true
			s.mu.Unlock()

			s.resolveComputeIssues(ctx, computeIssues, dirty)

			for taskID, sig := range tasks {
				if p, ok := s.resolveRun(ctx, taskID, sig); ok {
					dirty[p] = true
				}
			}
			for p := range dirty {
				if err := s.Recompute(ctx, p.workspaceID, p.projectID); err != nil && ctx.Err() == nil {
					slog.Warn("proposition front: recompute failed", "project_id", p.projectID, "error", err)
				}
			}
		}
	}
}

// resolveRun maps a task to its node's project, recording a heartbeat and the
// latest step report on the node when the events carried them.
func (s *PropositionFrontService) resolveRun(ctx context.Context, taskID string, sig frontTaskSignal) (frontProject, bool) {
	now := s.now()
	s.mu.Lock()
	scope, cached := s.runScope[taskID]
	s.mu.Unlock()
	if cached && !scope.isRun && now.After(scope.until) {
		cached = false
	}
	if !cached {
		id, err := util.ParseUUID(taskID)
		if err != nil {
			return frontProject{}, false
		}
		row, err := s.Queries.GetPropositionNodeRunScope(ctx, id)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			scope = frontRunScope{until: now.Add(propositionRunScopeTTL)}
		case err != nil:
			slog.Warn("proposition front: resolving task failed", "task_id", taskID, "error", err)
			return frontProject{}, false
		default:
			scope = frontRunScope{isRun: true, project: frontProject{
				util.UUIDToString(row.WorkspaceID), util.UUIDToString(row.ProjectID),
			}}
		}
		s.mu.Lock()
		if len(s.runScope) >= propositionRunScopeCacheLimit {
			s.runScope = map[string]frontRunScope{}
			s.touched = map[string]time.Time{}
		}
		s.runScope[taskID] = scope
		s.mu.Unlock()
	}
	if !scope.isRun {
		return frontProject{}, false
	}
	if sig.hasSteps {
		// A step report changes the node's progress, so it is never
		// throttled; it is also a heartbeat.
		s.mu.Lock()
		s.touched[taskID] = now
		s.mu.Unlock()
		id, _ := util.ParseUUID(taskID)
		node, err := s.Queries.SetPropositionNodeRunProgress(ctx, db.SetPropositionNodeRunProgressParams{
			TaskID: id, Done: clampInt32(sig.step), Total: clampInt32(sig.total),
		})
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			slog.Warn("proposition front: recording progress failed", "task_id", taskID, "error", err)
		default:
			s.Bus.Publish(events.Event{
				Type: protocol.EventTreeNodeUpdated, WorkspaceID: scope.project.workspaceID, ActorType: "system",
				Payload: map[string]any{
					"project_id": node.ProjectID, "node_id": node.ID, "status": node.Status,
					"progress_done": node.ProgressDone, "progress_total": node.ProgressTotal,
					"wait_tag": node.WaitTag, "last_active_at": node.LastActiveAt,
				},
			})
		}
	} else if sig.heartbeat {
		s.mu.Lock()
		last := s.touched[taskID]
		due := now.Sub(last) >= propositionHeartbeatMinInterval
		if due {
			s.touched[taskID] = now
		}
		s.mu.Unlock()
		if due {
			id, _ := util.ParseUUID(taskID)
			if err := s.Queries.TouchPropositionNodeRunActivity(ctx, id); err != nil {
				slog.Warn("proposition front: recording heartbeat failed", "task_id", taskID, "error", err)
			}
		}
	}
	return scope.project, true
}

// Snapshot computes a project's Front from the tree read through q and the
// compute jobs ComputeJobs reports. The caller holds the project tree lock
// (read or write).
func (s *PropositionFrontService) Snapshot(ctx context.Context, q *db.Queries, workspaceID, projectID pgtype.UUID) (proptree.FrontSnapshot, error) {
	var jobs []FrontComputeJob
	if s.ComputeJobs != nil {
		jobs = s.ComputeJobs(util.UUIDToString(workspaceID))
	}
	return s.SnapshotWithJobs(ctx, q, workspaceID, projectID, jobs)
}

// SnapshotWithJobs is Snapshot with the workspace's unfinished compute jobs
// given by the caller.
func (s *PropositionFrontService) SnapshotWithJobs(ctx context.Context, q *db.Queries, workspaceID, projectID pgtype.UUID, jobs []FrontComputeJob) (proptree.FrontSnapshot, error) {
	nodes, err := q.ListPropositionNodes(ctx, db.ListPropositionNodesParams{WorkspaceID: workspaceID, ProjectID: projectID})
	if err != nil {
		return proptree.FrontSnapshot{}, err
	}
	gates, err := q.ListLogicGates(ctx, db.ListLogicGatesParams{WorkspaceID: workspaceID, ProjectID: projectID})
	if err != nil {
		return proptree.FrontSnapshot{}, err
	}
	runs, err := q.ListPropositionFrontRuns(ctx, db.ListPropositionFrontRunsParams{WorkspaceID: workspaceID, ProjectID: projectID})
	if err != nil {
		return proptree.FrontSnapshot{}, err
	}
	jobRuns, err := computeJobRuns(ctx, q, workspaceID, projectID, jobs)
	if err != nil {
		return proptree.FrontSnapshot{}, err
	}
	window := s.Window()
	if ws, err := q.GetWorkspace(ctx, workspaceID); err == nil {
		window = workspacefeatures.Read(ws.Settings).ResearchFrontWindow(window)
	}
	in := proptree.FrontInput{Now: s.now(), Window: window, Runs: jobRuns}
	for _, n := range nodes {
		in.Nodes = append(in.Nodes, proptree.FrontNode{
			ID: util.UUIDToString(n.ID), ParentID: optionalUUID(n.ParentNodeID), GateID: optionalUUID(n.GateID),
			Status: n.Status, ProgressDone: int64(n.ProgressDone), ProgressTotal: int64(n.ProgressTotal),
			CreatedAt: n.CreatedAt.Time,
		})
	}
	for _, g := range gates {
		in.Gates = append(in.Gates, proptree.FrontGate{ID: util.UUIDToString(g.ID), ParentID: util.UUIDToString(g.ParentNodeID), Type: g.GateType})
	}
	for _, r := range runs {
		in.Runs = append(in.Runs, proptree.RunActivity{
			AgentID: util.UUIDToString(r.AgentID), NodeID: util.UUIDToString(r.NodeID), TaskID: util.UUIDToString(r.TaskID),
			TaskStatus: r.TaskStatus, LastActiveAt: r.LastActiveAt.Time, IssueRun: r.IssueRun,
		})
	}
	return proptree.ComputeFront(in), nil
}

// computeJobRuns binds unfinished compute jobs to the nodes of their owner
// issues in one project. A job counts like an issue-launched run.
func computeJobRuns(ctx context.Context, q *db.Queries, workspaceID, projectID pgtype.UUID, jobs []FrontComputeJob) ([]proptree.RunActivity, error) {
	ids := make([]pgtype.UUID, 0, len(jobs))
	seen := map[string]bool{}
	for _, job := range jobs {
		if job.OwnerIssueID == "" || seen[job.OwnerIssueID] {
			continue
		}
		seen[job.OwnerIssueID] = true
		if id, err := util.ParseUUID(job.OwnerIssueID); err == nil {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := q.ListResearchComputeOwnerNodes(ctx, db.ListResearchComputeOwnerNodesParams{WorkspaceID: workspaceID, IssueIds: ids})
	if err != nil {
		return nil, err
	}
	nodeOf := make(map[string]string, len(rows))
	for _, row := range rows {
		if row.ProjectID == projectID {
			nodeOf[util.UUIDToString(row.IssueID)] = util.UUIDToString(row.NodeID)
		}
	}
	var runs []proptree.RunActivity
	for _, job := range jobs {
		node := nodeOf[job.OwnerIssueID]
		if node == "" {
			continue
		}
		runs = append(runs, proptree.RunActivity{
			IssueRun: true, JobID: job.ID, AgentID: job.OwnerAgentID, NodeID: node,
			TaskID: job.OwnerTaskID, TaskStatus: job.Status, LastActiveAt: job.ReportedAt,
		})
	}
	return runs, nil
}

func clampInt32(v int) int32 {
	return int32(min(max(v, -1<<31), 1<<31-1))
}

func optionalUUID(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return util.UUIDToString(id)
}

// Recompute evaluates one project, stores the flags, re-arms its expiry timer,
// and publishes tree.front.updated when the result differs from the last one
// published.
func (s *PropositionFrontService) Recompute(ctx context.Context, workspaceID, projectID string) error {
	p := frontProject{workspaceID, projectID}
	wsID, err := util.ParseUUID(workspaceID)
	if err != nil {
		return err
	}
	projID, err := util.ParseUUID(projectID)
	if err != nil {
		return err
	}
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := s.Queries.WithTx(tx)
	// The write lock orders this read after any tree write in flight, so the
	// stored flags always describe a committed tree.
	if _, err := q.LockProjectForTreeWrite(ctx, db.LockProjectForTreeWriteParams{WorkspaceID: wsID, ID: projID}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			s.forget(p)
			return nil
		}
		return err
	}
	snap, err := s.Snapshot(ctx, q, wsID, projID)
	if err != nil {
		return err
	}
	if err := q.SetPropositionFrontFlags(ctx, db.SetPropositionFrontFlagsParams{
		WorkspaceID: wsID, ProjectID: projID,
		FrontIds: uuidList(snap.FrontNodeIDs), CriticalIds: uuidList(snap.CriticalNodeIDs),
	}); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}

	s.mu.Lock()
	if t := s.timers[p]; t != nil {
		t.Stop()
		delete(s.timers, p)
	}
	if next := snap.NextExpiry(); !next.IsZero() {
		// Re-evaluate just after the earliest Front node would expire.
		delay := max(next.Sub(s.now())+50*time.Millisecond, 50*time.Millisecond)
		s.timers[p] = time.AfterFunc(delay, func() { s.MarkProject(workspaceID, projectID) })
	}
	encoded, _ := json.Marshal(snap)
	changed := s.last[p] != string(encoded)
	if changed {
		s.last[p] = string(encoded)
	}
	s.mu.Unlock()
	if changed {
		s.Bus.Publish(events.Event{
			Type: protocol.EventTreeFrontUpdated, WorkspaceID: workspaceID, ProjectID: projectID,
			ActorType: "system", Payload: FrontUpdatedPayload(projectID, snap),
		})
	}
	return nil
}

func (s *PropositionFrontService) forget(p frontProject) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t := s.timers[p]; t != nil {
		t.Stop()
	}
	delete(s.timers, p)
	delete(s.last, p)
}

// FrontUpdatedPayload is the tree.front.updated payload, also used for the
// Front fields of GET /tree.
func FrontUpdatedPayload(projectID string, snap proptree.FrontSnapshot) map[string]any {
	return map[string]any{
		"project_id":        projectID,
		"front_node_ids":    snap.FrontNodeIDs,
		"critical_node_ids": snap.CriticalNodeIDs,
		"front":             snap.Front,
		"live_runs":         snap.LiveRuns,
		"total_done":        snap.Stats.TotalDone,
		"total_steps":       snap.Stats.TotalSteps,
		"stats":             snap.Stats,
	}
}

func uuidList(ids []string) []pgtype.UUID {
	out := make([]pgtype.UUID, 0, len(ids))
	for _, id := range ids {
		u, err := util.ParseUUID(id)
		if err != nil {
			panic(fmt.Sprintf("proposition front: computed id %q is not a UUID", id))
		}
		out = append(out, u)
	}
	return out
}
