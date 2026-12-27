package handler

import (
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// The attachment owns only this locator. No blob is uploaded or deleted.
const projectFilePrefix = "project-file://"

func (h *Handler) AttachProjectFile(w http.ResponseWriter, r *http.Request) {
	scope, _, ok := h.loadProjectScope(w, r)
	if !ok {
		return
	}
	var in struct {
		Path  string `json:"path"`
		Issue string `json:"issue"`
	}
	if !decodePropositionBody(w, r, &in) {
		return
	}
	if !h.canBrowseProject(r, scope) {
		writeError(w, 404, "file unavailable")
		return
	}
	issue, ok := h.loadIssueForUser(w, r, strings.TrimSpace(in.Issue))
	if !ok {
		return
	}
	if issue.ProjectID != scope.projectID {
		writeError(w, 404, "issue not in this project")
		return
	}
	root, err := h.projectRoot(r.Context(), scope)
	if err != nil {
		writeError(w, 404, "file unavailable")
		return
	}
	defer root.Close()
	file, err := openPublishedFile(root, in.Path)
	if err != nil {
		writeError(w, 404, "file unavailable")
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		writeError(w, 404, "file unavailable")
		return
	}
	contentType := mime.TypeByExtension(strings.ToLower(path.Ext(info.Name())))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	ws := uuidToString(scope.workspaceID)
	actor, id := h.resolveActor(r, scope.userID, ws)
	ref := projectFilePrefix + scope.projectID.String() + "/" + url.PathEscape(in.Path)
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, 500, "could not link file")
		return
	}
	defer tx.Rollback(ctx)
	q := h.Queries.WithTx(tx)
	locked, err := q.LockIssueForDescriptionUpdate(ctx, db.LockIssueForDescriptionUpdateParams{ID: issue.ID, WorkspaceID: scope.workspaceID})
	if err != nil || locked.ProjectID != scope.projectID {
		writeError(w, 409, "issue changed")
		return
	}
	existing, err := q.ListAttachmentsByIssue(ctx, db.ListAttachmentsByIssueParams{IssueID: issue.ID, WorkspaceID: scope.workspaceID})
	if err != nil {
		writeError(w, 500, "could not read attachments")
		return
	}
	for _, a := range existing {
		if a.Url == ref && !a.CommentID.Valid {
			writeJSON(w, 200, h.attachmentToResponse(a, attachmentURLModeStable))
			return
		}
	}
	att, err := q.CreateAttachment(ctx, db.CreateAttachmentParams{
		ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, WorkspaceID: scope.workspaceID, IssueID: issue.ID, UploaderType: actor, UploaderID: parseUUID(id),
		Filename: info.Name(), Url: ref, ContentType: contentType, SizeBytes: info.Size(),
	})
	if err != nil || tx.Commit(ctx) != nil {
		writeError(w, 500, "could not link file")
		return
	}
	h.publish(protocol.EventIssueAttachmentsChanged, ws, actor, id, map[string]any{"issue_id": uuidToString(issue.ID), "issue_revision": att.IssueRevision})
	writeJSON(w, 200, h.attachmentToResponse(att.Attachment(), attachmentURLModeStable))
}

// Re-resolve the issue and original path on each read. An issue moved out of
// this project must never carry its old directory access into the new project.
func (h *Handler) linkedProjectFile(r *http.Request, att db.Attachment) (*os.File, error) {
	raw, encoded, ok := strings.Cut(strings.TrimPrefix(att.Url, projectFilePrefix), "/")
	project, err := util.ParseUUID(raw)
	if !ok || err != nil || !att.IssueID.Valid {
		return nil, os.ErrNotExist
	}
	scope := propositionScope{workspaceID: att.WorkspaceID, projectID: project}
	issue, err := h.Queries.GetIssueInWorkspace(r.Context(), db.GetIssueInWorkspaceParams{ID: att.IssueID, WorkspaceID: att.WorkspaceID})
	if err != nil || issue.ProjectID != project || !h.canBrowseProject(r, scope) {
		return nil, os.ErrNotExist
	}
	name, err := url.PathUnescape(encoded)
	if err != nil || name == "" {
		return nil, os.ErrNotExist
	}
	root, err := h.projectRoot(r.Context(), scope)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return openPublishedFile(root, name)
}

func (h *Handler) serveLinkedFile(w http.ResponseWriter, r *http.Request, att db.Attachment, download bool) {
	f, err := h.linkedProjectFile(r, att)
	if err != nil {
		writeError(w, 404, "linked file unavailable")
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		writeError(w, 404, "linked file unavailable")
		return
	}
	h.setAttachmentPreviewSecurityHeaders(w)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", att.ContentType)
	kind := "attachment"
	if !download && (att.ContentType == "application/pdf" || strings.HasPrefix(att.ContentType, "image/") && att.ContentType != "image/svg+xml") {
		kind = "inline"
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType(kind, map[string]string{"filename": att.Filename}))
	http.ServeContent(w, r, att.Filename, info.ModTime(), f)
}

func (h *Handler) openAttachmentPreview(r *http.Request, att db.Attachment) (io.ReadCloser, error) {
	if strings.HasPrefix(att.Url, projectFilePrefix) {
		return h.linkedProjectFile(r, att)
	}
	return h.Storage.GetReader(r.Context(), h.Storage.KeyFromURL(att.Url))
}
