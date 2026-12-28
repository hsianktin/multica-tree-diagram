package handler

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/cachemeter"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (h *Handler) ReportTaskCacheObservation(w http.ResponseWriter, r *http.Request) {
	task, workspaceID, ok := h.requireDaemonTaskAccessWithWorkspace(w, r, chi.URLParam(r, "taskId"))
	if !ok {
		return
	}
	var observation cachemeter.Observation
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&observation); err != nil ||
		observation.Validate() != nil || !task.StartedAt.Valid || !observation.ValidLiveWindow(task.StartedAt.Time, time.Now()) {
		writeError(w, http.StatusBadRequest, "invalid cache observation")
		return
	}
	// Re-encode the typed measurement so no incidental transcript fields enter
	// the database. Reports may arrive after a task's terminal transition.
	payload, err := json.Marshal(observation)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid cache observation")
		return
	}
	written, err := h.Queries.UpsertTaskCacheObservation(r.Context(), db.UpsertTaskCacheObservationParams{
		TaskID: task.ID, WorkspaceID: parseUUID(workspaceID), Observation: payload, Source: "live",
	})
	if err != nil {
		slog.Warn("store cache observation failed", "task_id", chi.URLParam(r, "taskId"), "error", err)
		writeError(w, http.StatusInternalServerError, "failed to store cache observation")
		return
	}
	if written > 0 && h.Bus != nil {
		h.queueCacheRefresh(workspaceID)
		h.publish(protocol.EventCacheUpdated, workspaceID, "system", "", map[string]any{})
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
