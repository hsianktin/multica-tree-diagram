package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/proptree"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type reportTimeline struct {
	Reports    []db.ListProjectReportsRow     `json:"reports"`
	Schedule   db.GetProjectReportScheduleRow `json:"schedule"`
	RootStatus string                         `json:"root_status"`
}

// ProjectReports returns lightweight metadata. A reader only fetches the
// selected version and, on request, its predecessor.
func (h *Handler) ProjectReports(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	var input struct {
		Kind  string `json:"kind"`
		Hours *int32 `json:"hours"`
		Base  *int32 `json:"base_version"`
	}
	write := r.Method != http.MethodGet
	if write && !decodePropositionBody(w, r, &input) {
		return
	}
	tx, q, ok := h.beginPropositionTx(w, r, scope, write)
	if !ok {
		return
	}
	ctx := r.Context()
	defer tx.Rollback(ctx)
	ws, id := scope.workspaceID, scope.projectID
	root, err := q.GetReportRootStatus(ctx, db.GetReportRootStatusParams{WorkspaceID: ws, ProjectID: id})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writePropositionError(w, err)
		return
	}
	schedule := db.ClearProjectReportScheduleParams{WorkspaceID: ws, ProjectID: id}
	list := db.ListProjectReportsParams{WorkspaceID: ws, ProjectID: id}
	if r.Method == http.MethodPut {
		if input.Hours == nil {
			writeError(w, 400, "hours required")
			return
		}
		switch *input.Hours {
		case 0:
			err = q.ClearProjectReportSchedule(ctx, schedule)
		case 1, 24, 168:
			if !proptree.IsOpen(root) {
				writeError(w, 409, "a schedule requires an open root")
				return
			}
			err = q.SetProjectReportSchedule(ctx, db.SetProjectReportScheduleParams{WorkspaceID: ws, ProjectID: id, CadenceHours: *input.Hours})
		default:
			writeError(w, 400, "invalid report interval")
			return
		}
		if err != nil {
			writePropositionError(w, err)
			return
		}
	}
	if r.Method == http.MethodPost {
		if (input.Kind != "status" && input.Kind != "final") || input.Base == nil || *input.Base < 0 {
			writeError(w, 400, "kind and base_version required")
			return
		}
		if root == "" || (input.Kind == "final" && !(proptree.IsConclusion(root) || root == "mixed")) {
			writeError(w, 409, "a final report requires a verdict on every root")
			return
		}
		version, err := q.SaveProjectReport(ctx, db.SaveProjectReportParams{WorkspaceID: ws, ProjectID: id, Kind: input.Kind, TriggerKind: "manual"})
		if err != nil {
			writePropositionError(w, err)
			return
		}
		// A retry or concurrent writer cannot append a second copy of a version.
		if version-1 != *input.Base {
			writeError(w, 409, "report version changed")
			return
		}
	}
	reports, err := q.ListProjectReports(ctx, list)
	if err != nil {
		writePropositionError(w, err)
		return
	}
	settings, err := q.GetProjectReportSchedule(ctx, db.GetProjectReportScheduleParams{WorkspaceID: ws, ProjectID: id})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writePropositionError(w, err)
		return
	}
	if commitPropositionTx(w, r, tx) {
		writeJSON(w, 200, reportTimeline{reports, settings, root})
	}
}

func (h *Handler) GetProjectReport(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	version, err := strconv.ParseInt(chi.URLParam(r, "version"), 10, 32)
	if err != nil || version <= 0 {
		writeError(w, 400, "invalid version")
		return
	}
	row, err := h.Queries.GetProjectReport(r.Context(), db.GetProjectReportParams{
		WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, Kind: chi.URLParam(r, "kind"), Version: int32(version)})
	if err != nil {
		writePropositionLookupError(w, err, "report not found")
		return
	}
	writeJSON(w, 200, json.RawMessage(row.Snapshot))
}

// SweepProjectReports runs even with all clients closed. The project lock
// serializes schedule changes, competing servers, deletion and final verdicts.
func (h *Handler) SweepProjectReports(ctx context.Context) error {
	due, err := h.Queries.ListDueProjectReports(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, item := range due {
		if err := h.captureDueReport(ctx, item); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (h *Handler) captureDueReport(ctx context.Context, item db.ListDueProjectReportsRow) error {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := h.Queries.WithTx(tx)
	mode, err := q.LockProjectForTreeWrite(ctx, db.LockProjectForTreeWriteParams{WorkspaceID: item.WorkspaceID, ID: item.ProjectID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil || mode != "research" {
		return err
	}
	count, err := q.AdvanceProjectReportSchedule(ctx, db.AdvanceProjectReportScheduleParams(item))
	if err != nil || count == 0 {
		return err
	}
	_, err = q.SaveProjectReport(ctx, db.SaveProjectReportParams{WorkspaceID: item.WorkspaceID, ProjectID: item.ProjectID, Kind: "status", TriggerKind: "scheduled"})
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
