package handler

import (
	"net/http"
	"strings"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (h *Handler) filePinScope(w http.ResponseWriter, r *http.Request) (propositionScope, string, bool) {
	scope, mode, ok := h.loadProjectScope(w, r)
	if ok && !h.canBrowseProject(r, scope) {
		writeError(w, 404, "project not found")
		return scope, mode, false
	}
	return scope, mode, ok
}

// ListProjectFilePins returns no pins by default, so installed clients that
// still ask for project-wide pins show none. ?legacy=true reads the preserved
// rows; adding one to a conversation is an explicit PUT on that conversation.
func (h *Handler) ListProjectFilePins(w http.ResponseWriter, r *http.Request) {
	scope, _, ok := h.filePinScope(w, r)
	if !ok {
		return
	}
	if r.URL.Query().Get("legacy") != "true" {
		writeJSON(w, 200, []struct{}{})
		return
	}
	rows, err := h.Queries.ListLegacyProjectFilePins(r.Context(), db.ListLegacyProjectFilePinsParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID})
	if err != nil {
		writeError(w, 500, "could not load pins")
		return
	}
	writeJSON(w, 200, rows)
}

func (h *Handler) RejectProjectFilePinChange(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.filePinScope(w, r); !ok {
		return
	}
	writeError(w, http.StatusGone, "project-wide pins were replaced by conversation pins; use /api/conversations/{issue|chat}/{id}/pins, and read old pins with GET ?legacy=true")
}

// Use the authenticated proxy even for signed storage. The dock needs a
// same-origin response to read the bytes and construct its preview blob.
func (h *Handler) DownloadProjectAttachment(w http.ResponseWriter, r *http.Request) {
	scope, _, ok := h.filePinScope(w, r)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, r.URL.Query().Get("attachment_id"), "attachment id")
	if !ok {
		return
	}
	att, err := h.Queries.GetProjectFileAttachment(r.Context(), db.GetProjectFileAttachmentParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID, ID: id})
	if err != nil {
		writeError(w, 404, "attachment unavailable")
		return
	}
	h.serveAttachmentBytes(w, r, att)
}

func (h *Handler) serveAttachmentBytes(w http.ResponseWriter, r *http.Request, att db.Attachment) {
	if strings.HasPrefix(att.Url, projectFilePrefix) {
		h.serveLinkedFile(w, r, att, true)
		return
	}
	if h.Storage == nil {
		writeError(w, 503, "storage unavailable")
		return
	}
	h.proxyAttachmentDownload(w, r, att, h.Storage.KeyFromURL(att.Url), true)
}
