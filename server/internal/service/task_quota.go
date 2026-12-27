package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// TaskQuotaPools maps runtime bindings sharing one upstream credential to the
// same run budget. The daemon continues to own credentials and model routing.
type TaskQuotaPools struct {
	byRuntime      map[pgtype.UUID]*taskQuotaPool
	sharedRuntimes []pgtype.UUID
}

type taskQuotaPool struct {
	id       string
	slots    int64
	runtimes []pgtype.UUID
}

// ParseTaskQuotaPools reads operator-supplied pool IDs, concurrency limits and
// runtime UUIDs. Every API replica must use the same configuration.
func ParseTaskQuotaPools(raw string) (TaskQuotaPools, error) {
	var out TaskQuotaPools
	if strings.TrimSpace(raw) == "" {
		return out, nil
	}
	var config map[string]struct {
		Slots      int64    `json:"slots"`
		RuntimeIDs []string `json:"runtime_ids"`
	}
	if err := json.Unmarshal([]byte(raw), &config); err != nil || config == nil {
		return out, errors.New("expected an object of credential pools")
	}
	out.byRuntime = make(map[pgtype.UUID]*taskQuotaPool)
	for id, entry := range config {
		if strings.TrimSpace(id) == "" || entry.Slots <= 0 || len(entry.RuntimeIDs) == 0 {
			return TaskQuotaPools{}, errors.New("each pool needs an ID, a positive slot count, and runtime IDs")
		}
		pool := &taskQuotaPool{id: id, slots: entry.Slots}
		for _, rawID := range entry.RuntimeIDs {
			runtimeID, err := util.ParseUUID(rawID)
			if err != nil || runtimeID.Bytes == [16]byte{} {
				return TaskQuotaPools{}, errors.New("invalid runtime UUID in credential pool")
			}
			if out.byRuntime[runtimeID] != nil {
				return TaskQuotaPools{}, errors.New("a runtime can belong to only one credential pool")
			}
			out.byRuntime[runtimeID] = pool
			pool.runtimes = append(pool.runtimes, runtimeID)
		}
		if len(pool.runtimes) > 1 {
			out.sharedRuntimes = append(out.sharedRuntimes, pool.runtimes...)
		}
	}
	return out, nil
}

const taskQuotaPoolLimitWindow = 72 * time.Hour

// A positive poll is the signal that a daemon has local execution capacity.
// Allow two default 30s poll intervals plus jitter, without letting a daemon
// that stopped polling reserve shared slots indefinitely via heartbeats alone.
const taskQuotaPollLease = 65 * time.Second

type quotaClaimPoll struct {
	id          pgtype.UUID
	runtimeIDs  []pgtype.UUID
	treeCapable bool
}

func (s *TaskService) recordQuotaClaimPoll(ctx context.Context, runtimeIDs []pgtype.UUID, slots int, treeCapable bool) (quotaClaimPoll, error) {
	poll := quotaClaimPoll{treeCapable: treeCapable}
	if len(s.QuotaPools.sharedRuntimes) == 0 {
		return poll, nil
	}
	poll.id = dbid.NewV7()
	ids, err := s.Queries.RecordTaskQuotaClaimPoll(ctx, db.RecordTaskQuotaClaimPollParams{
		SharedRuntimeIds: s.QuotaPools.sharedRuntimes,
		RuntimeIds:       runtimeIDs,
		PollID:           poll.id,
		Slots:            int32(slots),
		TreeCapable:      treeCapable,
	})
	if err != nil {
		return quotaClaimPoll{}, fmt.Errorf("record task quota claim poll: %w", err)
	}
	poll.runtimeIDs = ids
	return poll, nil
}

var errQuotaClaimPollSuperseded = errors.New("quota claim poll superseded")

func (p quotaClaimPoll) lock(ctx context.Context, q *db.Queries) error {
	if len(p.runtimeIDs) == 0 {
		return nil
	}
	n, err := q.LockTaskQuotaClaimPoll(ctx, db.LockTaskQuotaClaimPollParams{
		RuntimeIds: p.runtimeIDs,
		PollID:     p.id,
	})
	if err != nil {
		return fmt.Errorf("lock task quota claim poll: %w", err)
	}
	if n != int64(len(p.runtimeIDs)) {
		return errQuotaClaimPollSuperseded
	}
	return nil
}

func (p quotaClaimPoll) consume(ctx context.Context, q *db.Queries, used int) error {
	if len(p.runtimeIDs) == 0 || used == 0 {
		return nil
	}
	if err := q.ConsumeTaskQuotaClaimPoll(ctx, db.ConsumeTaskQuotaClaimPollParams{
		RuntimeIds: p.runtimeIDs,
		PollID:     p.id,
		UsedSlots:  int32(used),
	}); err != nil {
		return fmt.Errorf("consume task quota claim poll: %w", err)
	}
	return nil
}

// Reclaimed deliveries already occupy provider slots, but still use local
// capacity in this poll. Commit the refreshed dispatch and its debit together.
func (s *TaskService) reclaimWithQuotaPoll(ctx context.Context, poll quotaClaimPoll, reclaim func(*db.Queries) (int, error)) error {
	if len(poll.runtimeIDs) == 0 {
		_, err := reclaim(s.Queries)
		return err
	}
	return s.runInTx(ctx, func(q *db.Queries) error {
		if err := poll.lock(ctx, q); err != nil {
			return err
		}
		used, err := reclaim(q)
		if err != nil {
			return err
		}
		return poll.consume(ctx, q, used)
	})
}

func (p *taskQuotaPool) availableSlots(ctx context.Context, q *db.Queries, runtimeID pgtype.UUID) (int64, error) {
	if err := q.LockTaskQuotaPool(ctx, p.id); err != nil {
		return 0, fmt.Errorf("lock task quota pool: %w", err)
	}
	depth, err := q.GetTaskQuotaPoolDepth(ctx, p.runtimes)
	if err != nil {
		return 0, fmt.Errorf("read task quota pool: %w", err)
	}
	if depth.Active >= p.slots {
		slog.Debug("task quota pool full", "runtime_id", runtimeID.String(), "queued", depth.Queued, "active", depth.Active, "slots", p.slots)
		return 0, nil
	}

	now := time.Now()
	limits, err := q.ListTaskQuotaPoolLimits(ctx, db.ListTaskQuotaPoolLimitsParams{
		RuntimeIds: p.runtimes,
		Since:      pgtype.Timestamptz{Time: now.Add(-taskQuotaPoolLimitWindow), Valid: true},
		Reasons: []string{
			string(taskfailure.ReasonAgentProviderCapacityOrRateLimit),
			string(taskfailure.ReasonAgentProviderQuotaLimit),
		},
	})
	if err != nil {
		return 0, fmt.Errorf("read task quota pool cooldown: %w", err)
	}
	var until time.Time
	for _, limit := range limits {
		reason, message := limit.FailureReason.String, limit.Error.String
		if !providerLimitRetryAllowed(reason, message) {
			continue
		}
		delay := retryDelayWithReset(reason, limit.Attempt, message, limit.CompletedAt.Time)
		// Keep per-task retry policy intact, including a first immediate
		// retry. A shared pool waits at least 5 seconds after a limit signal.
		delay = min(max(delay, 5*time.Second), taskQuotaPoolLimitWindow)
		expires := limit.CompletedAt.Time.Add(delay)
		if expires.After(until) {
			until = expires
		}
	}
	if now.Before(until) {
		slog.Debug("task quota pool cooling down", "runtime_id", runtimeID.String(), "queued", depth.Queued, "until", until)
		return 0, nil
	}
	return p.slots - depth.Active, nil
}

type quotaClaimScope struct {
	agentID       pgtype.UUID
	issueID       pgtype.UUID
	chatSessionID pgtype.UUID
}

type quotaClaimCapacityKey struct {
	pollID    pgtype.UUID
	daemonID  string
	runtimeID pgtype.UUID
}

// candidatePosition runs under the pool lock. It counts only work that could
// take a free slot, accounting for daemon, agent, and run-scope limits.
// A zero position means that this candidate cannot dispatch.
// Peer candidates are read-only, so they never acquire another agent's lock.
func (p *taskQuotaPool) candidatePosition(ctx context.Context, q *db.Queries, candidateID pgtype.UUID, isComputeOnly func(string) bool) (int64, error) {
	candidates, err := q.ListQueuedClaimCandidatesByRuntimes(ctx, db.ListQueuedClaimCandidatesByRuntimesParams{
		RuntimeIds:       p.runtimes,
		RuntimeStaleSecs: RuntimeClaimFreshnessSeconds,
		PollLeaseSecs:    taskQuotaPollLease.Seconds(),
	})
	if err != nil {
		return 0, fmt.Errorf("rank task quota pool: %w", err)
	}

	var position int64
	reserved := make(map[pgtype.UUID]int64)
	reservedLocal := make(map[quotaClaimCapacityKey]int32)
	scopes := make(map[quotaClaimScope]bool)
	for _, task := range candidates {
		daemonID := task.DaemonID.String
		budget := quotaClaimCapacityKey{pollID: task.QuotaClaimPollID}
		if !budget.pollID.Valid {
			// During registration grace, count one slot per daemon (or
			// per runtime for bindings with no known machine or poll).
			budget.daemonID = daemonID
			if daemonID == "" {
				budget.runtimeID = task.RuntimeID
			}
		}
		if reservedLocal[budget] >= task.QuotaClaimPollSlots || reserved[task.AgentID] >= task.AgentSlots ||
			(isComputeOnly != nil && isComputeOnly(daemonID)) {
			continue
		}
		issue := quotaClaimScope{agentID: task.AgentID, issueID: task.IssueID}
		chat := quotaClaimScope{agentID: task.AgentID, chatSessionID: task.ChatSessionID}
		quickCreate := !task.IssueID.Valid && !task.ChatSessionID.Valid && !task.AutopilotRunID.Valid
		if (task.IssueID.Valid && scopes[issue]) || ((task.ChatSessionID.Valid || quickCreate) && scopes[chat]) {
			continue
		}

		position++
		if task.ID == candidateID {
			return position, nil
		}
		reserved[task.AgentID]++
		reservedLocal[budget]++
		if task.IssueID.Valid {
			scopes[issue] = true
		}
		if task.ChatSessionID.Valid || quickCreate {
			scopes[chat] = true
		}
	}
	return 0, nil
}
