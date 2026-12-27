package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	projectManagerMemoryMaxBytes      = 64 << 10
	projectManagerAgentMemoryMaxBytes = 4 << 10
	projectManagerNoteMaxChars        = 500
)

// projectManagerActor is who is reading or writing manager memory: a human
// owner/admin, or the project's manager agent inside a run bound to this
// project.
type projectManagerActor struct {
	member    db.Member
	actorType string
	actorID   pgtype.UUID
}

// requireProjectManagerAdmin gates manager assignment and the human side of
// the memory editor: only a human owner/admin, never an agent token.
func (h *Handler) requireProjectManagerAdmin(w http.ResponseWriter, r *http.Request) (db.Member, bool) {
	workspaceID := h.resolveWorkspaceID(r)
	member, ok := h.requireWorkspaceRole(w, r, workspaceID, "project not found", "owner", "admin")
	if !ok {
		return db.Member{}, false
	}
	if actorType, _ := h.resolveActor(r, uuidToString(member.UserID), workspaceID); actorType != "member" {
		writeError(w, http.StatusForbidden, "project manager settings require a workspace owner or admin")
		return db.Member{}, false
	}
	return member, true
}

// requireProjectManagerMemoryAccess admits a human owner/admin, or the
// project's current manager agent when its task runs in a manager session of
// this same project. Managing project A grants nothing on project B, and the
// manager role grants nothing beyond its own project's memory.
func (h *Handler) requireProjectManagerMemoryAccess(w http.ResponseWriter, r *http.Request) (projectManagerActor, db.Project, bool) {
	workspaceID := h.resolveWorkspaceID(r)
	member, ok := h.requireWorkspaceMember(w, r, workspaceID, "project not found")
	if !ok {
		return projectManagerActor{}, db.Project{}, false
	}
	projectID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "project id")
	if !ok {
		return projectManagerActor{}, db.Project{}, false
	}
	ctx := r.Context()
	project, err := h.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{ID: projectID, WorkspaceID: member.WorkspaceID})
	if err != nil {
		h.writeProjectManagerError(w, err)
		return projectManagerActor{}, db.Project{}, false
	}
	actorType, actorID := h.resolveActor(r, uuidToString(member.UserID), workspaceID)
	if actorType == "member" {
		if !roleAllowed(member.Role, "owner", "admin") {
			writeError(w, http.StatusForbidden, "project manager memory requires a workspace owner or admin")
			return projectManagerActor{}, db.Project{}, false
		}
		return projectManagerActor{member: member, actorType: "member", actorID: member.UserID}, project, true
	}
	agentID, err := parseUUIDString(actorID)
	if err != nil || !project.ManagerAgentID.Valid || project.ManagerAgentID != agentID {
		writeError(w, http.StatusForbidden, "only this project's manager agent can access its memory")
		return projectManagerActor{}, db.Project{}, false
	}
	taskID, err := parseUUIDString(r.Header.Get("X-Task-ID"))
	if err != nil {
		writeError(w, http.StatusForbidden, "project manager memory requires a manager run for this project")
		return projectManagerActor{}, db.Project{}, false
	}
	task, err := h.Queries.GetAgentTask(ctx, taskID)
	if err != nil || task.AgentID != agentID || !task.IssueID.Valid || !project.ManagerIssueID.Valid || task.IssueID != project.ManagerIssueID {
		writeError(w, http.StatusForbidden, "project manager memory requires a manager run for this project")
		return projectManagerActor{}, db.Project{}, false
	}
	return projectManagerActor{member: member, actorType: "agent", actorID: agentID}, project, true
}

func parseUUIDString(s string) (pgtype.UUID, error) {
	var u pgtype.UUID
	if err := u.Scan(strings.TrimSpace(s)); err != nil || !u.Valid {
		return pgtype.UUID{}, errors.New("invalid uuid")
	}
	return u, nil
}

func decodeProjectManagerBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	// Bound the wire size separately from the decoded text quota; JSON can
	// represent a single byte as a six-byte escape.
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	if err := d.Decode(new(any)); err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
}

func (h *Handler) SetProjectManager(w http.ResponseWriter, r *http.Request) {
	member, ok := h.requireProjectManagerAdmin(w, r)
	if !ok {
		return
	}
	projectID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "project id")
	if !ok {
		return
	}
	var req struct {
		ManagerAgentID json.RawMessage `json:"manager_agent_id"`
	}
	if !decodeProjectManagerBody(w, r, &req) {
		return
	}
	var rawID *string
	if err := json.Unmarshal(req.ManagerAgentID, &rawID); err != nil {
		writeError(w, http.StatusBadRequest, "manager_agent_id must be an agent UUID or null")
		return
	}

	ctx := r.Context()
	lock := projectManagerWakeLock(projectID)
	lock.Lock()
	defer lock.Unlock()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		h.writeProjectManagerError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	locked, err := qtx.LockProjectForManagerChange(ctx, db.LockProjectForManagerChangeParams{ID: projectID, WorkspaceID: member.WorkspaceID})
	if err != nil {
		h.writeProjectManagerError(w, err)
		return
	}
	params := db.SetProjectManagerParams{
		ID: locked.ID, WorkspaceID: locked.WorkspaceID, ManagerIssueID: locked.ManagerIssueID,
	}
	userID, workspaceID := uuidToString(member.UserID), uuidToString(member.WorkspaceID)
	var managerAgentID pgtype.UUID
	if rawID != nil {
		agentID, ok := parseUUIDOrBadRequest(w, *rawID, "manager_agent_id")
		if !ok {
			return
		}
		agent, err := qtx.LockProjectManagerCandidate(ctx, db.LockProjectManagerCandidateParams{ID: agentID, WorkspaceID: locked.WorkspaceID})
		if err == nil && (agent.ArchivedAt.Valid || !h.canInvokeAgent(ctx, agent, "member", userID, userID, workspaceID)) {
			err = pgx.ErrNoRows
		}
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusBadRequest, "manager must be an active agent you can invoke in this workspace")
			return
		}
		if err != nil {
			h.writeProjectManagerError(w, err)
			return
		}
		params.ManagerAgentID = agent.ID
		managerAgentID = agent.ID
		// The assigner is accountable for the manager's automatic runs.
		params.ManagerAssignedBy = member.UserID
	}
	if rawID != nil && !params.ManagerIssueID.Valid {
		// A manager issue is product plumbing, not user-created work: it gets a
		// normal workspace number but is not refused by the visible-issue quota.
		number, err := service.AllocateIssueNumber(ctx, qtx, locked.WorkspaceID, service.IssueCountPolicy{})
		if err != nil {
			h.writeProjectManagerError(w, err)
			return
		}
		managerIssue, err := qtx.CreateIssue(ctx, db.CreateIssueParams{
			ID: dbid.NewV7(), WorkspaceID: locked.WorkspaceID,
			Title:       "Manage project: " + locked.Title,
			Description: pgtype.Text{String: "Persistent project-manager coordination log. This issue is hidden from normal project work views and opens from the project Manager panel.", Valid: true},
			Status:      "in_progress", Priority: "none",
			AssigneeType: pgtype.Text{String: "agent", Valid: true}, AssigneeID: managerAgentID,
			CreatorType: "member", CreatorID: member.UserID,
			Number: number, ProjectID: locked.ID,
		})
		if err != nil {
			h.writeProjectManagerError(w, err)
			return
		}
		params.ManagerIssueID = managerIssue.ID
	} else if params.ManagerIssueID.Valid {
		assigneeType := pgtype.Text{}
		status := "cancelled"
		if rawID != nil {
			assigneeType = pgtype.Text{String: "agent", Valid: true}
			status = "in_progress"
		}
		if _, err := qtx.SetProjectManagerIssueAssignee(ctx, db.SetProjectManagerIssueAssigneeParams{
			AssigneeType: assigneeType, AssigneeID: managerAgentID, Status: status,
			ID: params.ManagerIssueID, WorkspaceID: locked.WorkspaceID,
		}); err != nil {
			h.writeProjectManagerError(w, err)
			return
		}
	}
	updated, err := qtx.SetProjectManager(ctx, params)
	if err != nil {
		h.writeProjectManagerError(w, err)
		return
	}
	var cancelled []db.AgentTaskQueue
	if locked.ManagerIssueID.Valid && locked.ManagerAgentID != managerAgentID {
		cancelled, err = qtx.CancelAgentTasksByIssue(ctx, locked.ManagerIssueID)
		if err != nil {
			h.writeProjectManagerError(w, err)
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		h.writeProjectManagerError(w, err)
		return
	}
	h.TaskService.PublishIssueTaskCancellations(ctx, cancelled)
	h.publishProjectUpdated(ctx, updated, "member", userID)
	resp := projectToResponse(updated)
	resp.IssueCount, resp.DoneCount = h.loadProjectIssueStats(ctx, updated.ID)
	resp.ResourceCount = h.loadProjectResourceCount(ctx, updated.ID)
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) getProjectForManagerIssue(ctx context.Context, issue db.Issue) (db.Project, error) {
	if !issue.ProjectID.Valid {
		return db.Project{}, pgx.ErrNoRows
	}
	return h.Queries.GetProjectByManagerIssue(ctx, db.GetProjectByManagerIssueParams{
		WorkspaceID: issue.WorkspaceID, ProjectID: issue.ProjectID, ManagerIssueID: issue.ID,
	})
}

// Project settings own the manager issue lifecycle. Regular issue endpoints
// still serve the manager timeline, comments and run history.
func (h *Handler) allowIssueLifecycleChange(w http.ResponseWriter, r *http.Request, issue db.Issue) bool {
	_, err := h.getProjectForManagerIssue(r.Context(), issue)
	if errors.Is(err, pgx.ErrNoRows) {
		return true
	}
	if err != nil {
		h.writeProjectManagerError(w, err)
	} else {
		writeError(w, http.StatusConflict, "manage this issue from project settings")
	}
	return false
}

func (h *Handler) publishProjectUpdated(ctx context.Context, p db.Project, actorType, actorID string) {
	resp := projectToResponse(p)
	resp.IssueCount, resp.DoneCount = h.loadProjectIssueStats(ctx, p.ID)
	resp.ResourceCount = h.loadProjectResourceCount(ctx, p.ID)
	h.publish(protocol.EventProjectUpdated, uuidToString(p.WorkspaceID), actorType, actorID, map[string]any{"project": resp})
}

// ClearProjectManagerForArchivedAgent drops the assignment from every project
// an archived agent managed. Memory is kept; the projects show no manager.
func (h *Handler) ClearProjectManagerForArchivedAgent(ctx context.Context, workspaceID, agentID pgtype.UUID) {
	projects, err := h.Queries.ClearProjectManagerForAgent(ctx, db.ClearProjectManagerForAgentParams{WorkspaceID: workspaceID, ManagerAgentID: agentID})
	if err != nil {
		logProjectManagerError("clear archived project manager", err, "agent_id", uuidToString(agentID))
		return
	}
	for _, p := range projects {
		h.publishProjectUpdated(ctx, db.Project(p), "system", "")
	}
}

type projectManagerMemoryResponse struct {
	ProjectID  string  `json:"project_id"`
	Revision   int64   `json:"revision"`
	Body       string  `json:"body"`
	EditorType *string `json:"editor_type"`
	EditorID   *string `json:"editor_id"`
	Note       string  `json:"note"`
	CreatedAt  *string `json:"created_at"`
}

func projectManagerMemoryResponseFrom(row db.GetProjectManagerMemoryRow) projectManagerMemoryResponse {
	resp := projectManagerMemoryResponse{
		ProjectID: uuidToString(row.ProjectID), Revision: row.Revision, Body: row.Body,
		EditorID: uuidToPtr(row.EditorID), Note: row.Note,
	}
	if row.Revision > 0 {
		editorType := row.EditorType
		resp.EditorType = &editorType
	}
	if row.CreatedAt.Valid {
		createdAt := timestampToString(row.CreatedAt)
		resp.CreatedAt = &createdAt
	}
	return resp
}

func (h *Handler) GetProjectManagerMemory(w http.ResponseWriter, r *http.Request) {
	_, project, ok := h.requireProjectManagerMemoryAccess(w, r)
	if !ok {
		return
	}
	params := db.GetProjectManagerMemoryParams{ProjectID: project.ID, WorkspaceID: project.WorkspaceID}
	if raw, present := r.URL.Query()["revision"]; present {
		revision, ok := parsePositiveRevision(w, raw, "revision")
		if !ok {
			return
		}
		params.Revision = pgtype.Int8{Int64: revision, Valid: true}
	}
	row, err := h.Queries.GetProjectManagerMemory(r.Context(), params)
	if err != nil {
		h.writeProjectManagerError(w, err)
		return
	}
	if params.Revision.Valid && row.Revision == 0 {
		writeError(w, http.StatusNotFound, "project manager memory revision not found")
		return
	}
	writeJSON(w, http.StatusOK, projectManagerMemoryResponseFrom(row))
}

func parsePositiveRevision(w http.ResponseWriter, raw []string, name string) (int64, bool) {
	if len(raw) != 1 {
		writeError(w, http.StatusBadRequest, name+" must be a positive integer")
		return 0, false
	}
	revision, err := strconv.ParseInt(raw[0], 10, 64)
	if err != nil || revision <= 0 {
		writeError(w, http.StatusBadRequest, name+" must be a positive integer")
		return 0, false
	}
	return revision, true
}

type projectManagerRevisionResponse struct {
	Revision   int64  `json:"revision"`
	EditorType string `json:"editor_type"`
	EditorID   string `json:"editor_id"`
	Note       string `json:"note"`
	SizeBytes  int64  `json:"size_bytes"`
	CreatedAt  string `json:"created_at"`
}

// ListProjectManagerMemoryRevisions returns the audit trail newest first:
// who changed the memory, when, why (note) and how large it was.
func (h *Handler) ListProjectManagerMemoryRevisions(w http.ResponseWriter, r *http.Request) {
	_, project, ok := h.requireProjectManagerMemoryAccess(w, r)
	if !ok {
		return
	}
	limit := int32(50)
	if raw, present := r.URL.Query()["limit"]; present {
		n, ok := parsePositiveRevision(w, raw, "limit")
		if !ok {
			return
		}
		if n > 200 {
			n = 200
		}
		limit = int32(n)
	}
	params := db.ListProjectManagerMemoryRevisionsParams{
		WorkspaceID: project.WorkspaceID, ProjectID: project.ID, LimitCount: limit + 1,
	}
	if raw, present := r.URL.Query()["before"]; present {
		before, ok := parsePositiveRevision(w, raw, "before")
		if !ok {
			return
		}
		params.BeforeRevision = pgtype.Int8{Int64: before, Valid: true}
	}
	rows, err := h.Queries.ListProjectManagerMemoryRevisions(r.Context(), params)
	if err != nil {
		h.writeProjectManagerError(w, err)
		return
	}
	hasMore := len(rows) > int(limit)
	if hasMore {
		rows = rows[:limit]
	}
	out := make([]projectManagerRevisionResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, projectManagerRevisionResponse{
			Revision: row.Revision, EditorType: row.EditorType, EditorID: uuidToString(row.EditorID),
			Note: row.Note, SizeBytes: row.SizeBytes, CreatedAt: timestampToString(row.CreatedAt),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"revisions": out, "has_more": hasMore})
}

func (h *Handler) PutProjectManagerMemory(w http.ResponseWriter, r *http.Request) {
	actor, project, ok := h.requireProjectManagerMemoryAccess(w, r)
	if !ok {
		return
	}
	var req struct {
		ExpectedRevision *int64  `json:"expected_revision"`
		Body             *string `json:"body"`
		Note             *string `json:"note"`
	}
	if !decodeProjectManagerBody(w, r, &req) {
		return
	}
	if req.ExpectedRevision == nil || *req.ExpectedRevision < 0 {
		writeError(w, http.StatusBadRequest, "expected_revision must be a non-negative integer")
		return
	}
	if req.Body == nil || len(*req.Body) > projectManagerMemoryMaxBytes || strings.ContainsRune(*req.Body, 0) {
		writeError(w, http.StatusBadRequest, "body must be text of at most 64 KiB with no NUL characters")
		return
	}
	if actor.actorType == "agent" && len(*req.Body) > projectManagerAgentMemoryMaxBytes {
		writeError(w, http.StatusBadRequest, "compact manager memory to at most 4 KiB before saving")
		return
	}
	note := ""
	if req.Note != nil {
		note = strings.TrimSpace(*req.Note)
	}
	if utf8.RuneCountInString(note) > projectManagerNoteMaxChars || strings.ContainsRune(note, 0) {
		writeError(w, http.StatusBadRequest, "note must be at most 500 characters")
		return
	}
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		h.writeProjectManagerError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	locked, err := qtx.LockProjectForManagerChange(ctx, db.LockProjectForManagerChangeParams{ID: project.ID, WorkspaceID: project.WorkspaceID})
	if err != nil {
		h.writeProjectManagerError(w, err)
		return
	}
	// The manager may have been replaced between the access check and the lock.
	if actor.actorType == "agent" && locked.ManagerAgentID != actor.actorID {
		writeError(w, http.StatusForbidden, "only this project's manager agent can access its memory")
		return
	}
	current, err := qtx.GetProjectManagerMemory(ctx, db.GetProjectManagerMemoryParams{ProjectID: project.ID, WorkspaceID: project.WorkspaceID})
	if err != nil {
		h.writeProjectManagerError(w, err)
		return
	}
	if current.Revision != *req.ExpectedRevision {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":            "project manager memory changed; read the latest revision and retry",
			"current_revision": current.Revision,
		})
		return
	}
	row, err := qtx.AppendProjectManagerMemory(ctx, db.AppendProjectManagerMemoryParams{
		WorkspaceID: project.WorkspaceID, ProjectID: project.ID, Revision: current.Revision + 1,
		Body: *req.Body, EditorType: actor.actorType, EditorID: actor.actorID, Note: note,
	})
	if err != nil {
		h.writeProjectManagerError(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		h.writeProjectManagerError(w, err)
		return
	}
	editorType := row.EditorType
	createdAt := timestampToString(row.CreatedAt)
	resp := projectManagerMemoryResponse{
		ProjectID: uuidToString(row.ProjectID), Revision: row.Revision, Body: row.Body,
		EditorType: &editorType, EditorID: uuidToPtr(row.EditorID), Note: row.Note, CreatedAt: &createdAt,
	}
	h.publish(protocol.EventProjectManagerMemoryUpdated, uuidToString(project.WorkspaceID), actor.actorType, uuidToString(actor.actorID), map[string]any{
		"project_id": uuidToString(project.ID), "revision": row.Revision,
	})
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) writeProjectManagerError(w http.ResponseWriter, err error) {
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	logProjectManagerError("project manager request", err)
	writeError(w, http.StatusInternalServerError, "project manager operation failed")
}
