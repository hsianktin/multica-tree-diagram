package handler

import (
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/agentquota"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Project Manager dispatch view (DEMO1-2864).
//
// One read-only answer to "who should take this issue?": each agent's active
// work, its recent outcomes in a window and the subscription allowance it
// draws on. It changes nothing; assignment still goes through the ordinary
// issue assign/update path and the choice stays with the caller.

const (
	dispatchDefaultDays   = 7
	dispatchMaxDays       = 30
	dispatchRecentDefault = 5
	dispatchRecentMax     = 20
)

type DispatchRun struct {
	TaskID              string  `json:"task_id"`
	Status              string  `json:"status"`
	IssueID             *string `json:"issue_id"`
	IssueIdentifier     *string `json:"issue_identifier"`
	IssueTitle          *string `json:"issue_title"`
	IssueStatusCategory *string `json:"issue_status_category"`
	Attempt             int32   `json:"attempt"`
	CreatedAt           string  `json:"created_at"`
	StartedAt           *string `json:"started_at"`
	CompletedAt         *string `json:"completed_at"`
	FailureReason       *string `json:"failure_reason"`
}

type DispatchActive struct {
	QueuedRuns  int32         `json:"queued_runs"`
	RunningRuns int32         `json:"running_runs"`
	Issues      int32         `json:"issues"`
	Runs        []DispatchRun `json:"runs"`
}

// DispatchOutcomes keeps runs and issues apart: retries and repeated
// comments on one issue add runs, not issues.
type DispatchOutcomes struct {
	CompletedRuns   int32         `json:"completed_runs"`
	FailedRuns      int32         `json:"failed_runs"`
	CancelledRuns   int32         `json:"cancelled_runs"`
	CompletedIssues int32         `json:"completed_issues"`
	FailedIssues    int32         `json:"failed_issues"`
	FinishedIssues  int32         `json:"finished_issues"`
	LastCompletedAt *string       `json:"last_completed_at"`
	LastFailedAt    *string       `json:"last_failed_at"`
	Recent          []DispatchRun `json:"recent"`
}

type DispatchAllowance struct {
	// Basis says how sources were matched: from the runtime provider only.
	Basis   string                       `json:"basis"`
	Sources []agentquota.AllowanceSource `json:"sources"`
}

type DispatchAgent struct {
	AgentID         string            `json:"agent_id"`
	Name            string            `json:"name"`
	Description     string            `json:"description"`
	Status          string            `json:"status"`
	RuntimeID       *string           `json:"runtime_id"`
	RuntimeProvider *string           `json:"runtime_provider"`
	RuntimeStatus   *string           `json:"runtime_status"`
	Model           *string           `json:"model"`
	MaxConcurrent   int32             `json:"max_concurrent_tasks"`
	Active          DispatchActive    `json:"active"`
	Outcomes        DispatchOutcomes  `json:"outcomes"`
	Allowance       DispatchAllowance `json:"allowance"`
}

// DispatchSharedSource lists which agents draw on one reading, so a caller
// does not count one subscription's allowance once per agent.
type DispatchSharedSource struct {
	Key    string `json:"key"`
	Status string `json:"status"`
	// ReadAt is when this reading's values were read; for a carried agy
	// group it is the earlier reading's time, not the latest fetch.
	ReadAt *string `json:"read_at"`
	// Incomplete and Error repeat the source's gaps so the summary does
	// not present a stale or partial reading as a current one.
	Incomplete bool     `json:"incomplete,omitempty"`
	Error      string   `json:"error,omitempty"`
	AgentIDs   []string `json:"agent_ids"`
}

type DispatchView struct {
	GeneratedAt string                 `json:"generated_at"`
	Window      DispatchWindow         `json:"window"`
	Agents      []DispatchAgent        `json:"agents"`
	Shared      []DispatchSharedSource `json:"shared_allowance"`
	// Quota is the full reading the status bar shows: bridge and gateway readings
	// are server-wide, Antigravity comes from this workspace's daemons.
	Quota agentquota.Response `json:"quota"`
	Notes []string            `json:"notes"`
}

type DispatchWindow struct {
	Days   int    `json:"days"`
	Since  string `json:"since"`
	Recent int    `json:"recent_per_agent"`
}

func dispatchIntParam(r *http.Request, name string, def, lo, hi int) (int, bool) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return def, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < lo || n > hi {
		return 0, false
	}
	return n, true
}

// GetAgentDispatchView serves GET /api/agent-dispatch?days=&recent=.
func (h *Handler) GetAgentDispatchView(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return
	}
	days, ok := dispatchIntParam(r, "days", dispatchDefaultDays, 1, dispatchMaxDays)
	if !ok {
		writeError(w, http.StatusBadRequest, "days must be an integer from 1 to 30")
		return
	}
	recent, ok := dispatchIntParam(r, "recent", dispatchRecentDefault, 0, dispatchRecentMax)
	if !ok {
		writeError(w, http.StatusBadRequest, "recent must be an integer from 0 to 20")
		return
	}

	// The same reading as the status bar: bridge and gateway readings from the
	// server, Antigravity from this workspace's daemon reports.
	quota := h.loadAgentQuota(r, workspaceID)
	view, err := h.buildDispatchView(r, workspaceID, member.Role, time.Now(), days, recent, quota)
	if err != nil {
		slog.Error("build dispatch view", "workspace_id", workspaceID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to build dispatch view")
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *Handler) buildDispatchView(r *http.Request, workspaceID, role string, now time.Time, days, recent int, quota agentquota.Response) (DispatchView, error) {
	ctx := r.Context()
	wsUUID := parseUUID(workspaceID)
	since := now.Add(-time.Duration(days) * 24 * time.Hour)
	sinceTS := pgtype.Timestamptz{Time: since, Valid: true}

	agents, err := h.Queries.ListAgents(ctx, wsUUID)
	if err != nil {
		return DispatchView{}, err
	}
	actorType, actorID := h.resolveActor(r, requestUserID(r), workspaceID)
	allowed, ok := h.accessibleAgentIDs(ctx, workspaceID, actorType, actorID, role)
	if !ok {
		return DispatchView{}, errDispatchAccess
	}
	runtimes, err := h.Queries.ListAgentRuntimes(ctx, wsUUID)
	if err != nil {
		return DispatchView{}, err
	}
	runtimeByID := make(map[string]db.AgentRuntime, len(runtimes))
	for _, rt := range runtimes {
		runtimeByID[uuidToString(rt.ID)] = rt
	}
	stats, err := h.Queries.ListWorkspaceAgentDispatchStats(ctx, db.ListWorkspaceAgentDispatchStatsParams{
		Since: sinceTS, WorkspaceID: wsUUID,
	})
	if err != nil {
		return DispatchView{}, err
	}
	statsByAgent := make(map[string]db.ListWorkspaceAgentDispatchStatsRow, len(stats))
	for _, s := range stats {
		statsByAgent[uuidToString(s.AgentID)] = s
	}
	runs, err := h.Queries.ListWorkspaceAgentDispatchRuns(ctx, db.ListWorkspaceAgentDispatchRunsParams{
		Since: sinceTS, RecentLimit: int32(recent), WorkspaceID: wsUUID,
	})
	if err != nil {
		return DispatchView{}, err
	}
	prefix := h.getIssuePrefix(ctx, wsUUID)
	activeRuns := map[string][]DispatchRun{}
	recentRuns := map[string][]DispatchRun{}
	for _, run := range runs {
		agentID := uuidToString(run.AgentID)
		item := dispatchRunFromRow(run, prefix)
		switch run.Status {
		case "completed", "failed", "cancelled":
			recentRuns[agentID] = append(recentRuns[agentID], item)
		default:
			activeRuns[agentID] = append(activeRuns[agentID], item)
		}
	}

	view := DispatchView{
		GeneratedAt: now.UTC().Format(time.RFC3339),
		Window:      DispatchWindow{Days: days, Since: since.UTC().Format(time.RFC3339), Recent: recent},
		Agents:      []DispatchAgent{},
		Shared:      []DispatchSharedSource{},
		Quota:       quota,
		Notes: []string{
			"Read-only. Choose workers by description and task domain before comparing workload or allowance. Assign through the normal issue path; the choice stays with the manager.",
			"Runs and issues are counted separately: repeated runs on one issue add runs, not issues.",
			"finished_issues are issues with a completed run in the window whose status is now done or in_review.",
			"Allowance is matched from the runtime provider and shared by every agent on that account; a status other than available means the reading is unknown, neither full nor exhausted; an available reading at 0 remaining is exhausted; a stale reading at 0 says only what was left at read_at, so the current allowance is unknown.",
		},
	}
	shared := map[string]*DispatchSharedSource{}
	var sharedOrder []string
	for _, a := range agents {
		agentID := uuidToString(a.ID)
		if _, ok := allowed[agentID]; !ok {
			continue
		}
		item := DispatchAgent{
			AgentID:       agentID,
			Name:          a.Name,
			Description:   a.Description,
			Status:        a.Status,
			Model:         textToPtr(a.Model),
			MaxConcurrent: a.MaxConcurrentTasks,
		}
		provider := ""
		if a.RuntimeID.Valid {
			id := uuidToString(a.RuntimeID)
			item.RuntimeID = &id
			if rt, ok := runtimeByID[id]; ok {
				provider = rt.Provider
				item.RuntimeProvider = &rt.Provider
				item.RuntimeStatus = &rt.Status
			}
		}
		if s, ok := statsByAgent[agentID]; ok {
			item.Active.QueuedRuns = s.QueuedRuns
			item.Active.RunningRuns = s.RunningRuns
			item.Active.Issues = s.ActiveIssues
			item.Outcomes = DispatchOutcomes{
				CompletedRuns:   s.CompletedRuns,
				FailedRuns:      s.FailedRuns,
				CancelledRuns:   s.CancelledRuns,
				CompletedIssues: s.CompletedIssues,
				FailedIssues:    s.FailedIssues,
				FinishedIssues:  s.FinishedIssues,
				LastCompletedAt: timestampToPtr(s.LastCompletedAt),
				LastFailedAt:    timestampToPtr(s.LastFailedAt),
			}
		}
		item.Active.Runs = nonNilRuns(activeRuns[agentID])
		item.Outcomes.Recent = nonNilRuns(recentRuns[agentID])
		item.Allowance = DispatchAllowance{Basis: "runtime_provider", Sources: quota.AllowanceFor(provider)}
		for _, src := range item.Allowance.Sources {
			if src.Status == agentquota.AllowanceUnmapped {
				continue
			}
			key := src.Key()
			entry, ok := shared[key]
			if !ok {
				entry = &DispatchSharedSource{Key: key, Status: src.Status, ReadAt: src.ReadAt, Incomplete: src.Incomplete, Error: src.Error}
				shared[key] = entry
				sharedOrder = append(sharedOrder, key)
			}
			entry.AgentIDs = append(entry.AgentIDs, agentID)
		}
		view.Agents = append(view.Agents, item)
	}
	sort.Strings(sharedOrder)
	for _, key := range sharedOrder {
		view.Shared = append(view.Shared, *shared[key])
	}
	return view, nil
}

func dispatchRunFromRow(run db.ListWorkspaceAgentDispatchRunsRow, prefix string) DispatchRun {
	item := DispatchRun{
		TaskID:        uuidToString(run.ID),
		Status:        run.Status,
		Attempt:       run.Attempt,
		CreatedAt:     timestampToString(run.CreatedAt),
		StartedAt:     timestampToPtr(run.StartedAt),
		CompletedAt:   timestampToPtr(run.CompletedAt),
		FailureReason: textToPtr(run.FailureReason),
	}
	// Issue fields are set only when the issue resolved inside this
	// workspace; a run whose issue did not resolve shows none of them.
	if run.IssueID.Valid && run.IssueNumber.Valid {
		id := uuidToString(run.IssueID)
		item.IssueID = &id
		ident := prefix + "-" + strconv.Itoa(int(run.IssueNumber.Int32))
		item.IssueIdentifier = &ident
		item.IssueTitle = textToPtr(run.IssueTitle)
		category := run.IssueStatusCategory
		item.IssueStatusCategory = &category
	}
	return item
}

func nonNilRuns(runs []DispatchRun) []DispatchRun {
	if runs == nil {
		return []DispatchRun{}
	}
	return runs
}

type dispatchError string

func (e dispatchError) Error() string { return string(e) }

const errDispatchAccess = dispatchError("failed to resolve agent access")
