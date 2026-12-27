package handler

import (
	"context"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type pinConversation struct {
	kind        string
	id          pgtype.UUID
	workspaceID pgtype.UUID
	projectID   pgtype.UUID // The conversation's current project, may be null.
	creatorID   pgtype.UUID // Chat only.
	userID      string
}

func (c pinConversation) projectScope() propositionScope {
	return propositionScope{workspaceID: c.workspaceID, projectID: c.projectID, userID: c.userID}
}

// loadPinConversation authorizes the caller for one conversation. The project
// always comes from the conversation row, never from the request.
func (h *Handler) loadPinConversation(w http.ResponseWriter, r *http.Request) (pinConversation, bool) {
	kind := chi.URLParam(r, "kind")
	if kind != "issue" && kind != "chat" {
		writeError(w, 404, "conversation not found")
		return pinConversation{}, false
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "conversationId"), "conversation id")
	if !ok {
		return pinConversation{}, false
	}
	workspaceID := h.resolveWorkspaceID(r)
	member, ok := h.requireWorkspaceMember(w, r, workspaceID, "conversation not found")
	if !ok {
		return pinConversation{}, false
	}
	conv := pinConversation{kind: kind, id: id, workspaceID: member.WorkspaceID, userID: uuidToString(member.UserID)}
	if kind == "issue" {
		issue, err := h.Queries.GetIssueInWorkspace(r.Context(), db.GetIssueInWorkspaceParams{ID: id, WorkspaceID: member.WorkspaceID})
		if err != nil {
			writeError(w, 404, "conversation not found")
			return conv, false
		}
		conv.projectID = issue.ProjectID
		// An agent task reaches only issues in its own project context.
		if !h.canBrowseProject(r, conv.projectScope()) {
			writeError(w, 404, "conversation not found")
			return conv, false
		}
		return conv, true
	}

	session, ok := h.gateOwnChatSession(w, r, conv.userID, workspaceID, uuidToString(id))
	if !ok {
		return conv, false
	}
	conv.projectID, conv.creatorID = session.ProjectID, session.CreatorID
	return conv, true
}

func (h *Handler) ListConversationFilePins(w http.ResponseWriter, r *http.Request) {
	conv, ok := h.loadPinConversation(w, r)
	if !ok {
		return
	}
	rows, err := h.Queries.ListConversationFilePins(r.Context(), db.ListConversationFilePinsParams{
		WorkspaceID: conv.workspaceID, ConversationType: conv.kind, ConversationID: conv.id, ProjectID: conv.projectID,
	})
	if err != nil {
		writeError(w, 500, "could not load pins")
		return
	}
	writeJSON(w, 200, rows)
}

func (h *Handler) DownloadConversationAttachment(w http.ResponseWriter, r *http.Request) {
	conv, ok := h.loadPinConversation(w, r)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, r.URL.Query().Get("attachment_id"), "attachment id")
	if !ok {
		return
	}
	att, err := h.Queries.GetConversationAttachment(r.Context(), db.GetConversationAttachmentParams{
		WorkspaceID: conv.workspaceID, ID: id, ConversationType: conv.kind, ConversationID: conv.id,
	})
	if err != nil {
		writeError(w, 404, "attachment unavailable")
		return
	}
	h.serveAttachmentBytes(w, r, att)
}

func (h *Handler) ChangeConversationFilePin(w http.ResponseWriter, r *http.Request) {
	conv, ok := h.loadPinConversation(w, r)
	if !ok {
		return
	}
	var in struct {
		Label        string `json:"label"`
		Path         string `json:"path"`
		AttachmentID string `json:"attachment_id"`
	}
	remove := r.Method == http.MethodDelete
	if remove {
		in.Label = r.URL.Query().Get("label")
	} else {
		if !decodePropositionBody(w, r, &in) {
			return
		}
		if (in.Path == "") == (in.AttachmentID == "") {
			writeError(w, 400, "provide exactly one path or attachment_id")
			return
		}
	}
	if strings.TrimSpace(in.Label) == "" || len(in.Label) > 1024 || strings.ContainsRune(in.Label, 0) {
		writeError(w, 400, "expected a label up to 1024 bytes")
		return
	}
	if remove {
		if err := h.Queries.DeleteConversationFilePin(r.Context(), db.DeleteConversationFilePinParams{
			WorkspaceID: conv.workspaceID, ConversationType: conv.kind, ConversationID: conv.id, Label: in.Label,
		}); err != nil {
			writeError(w, 500, "could not save pin")
			return
		}
	} else {
		pin := db.UpsertConversationFilePinParams{
			WorkspaceID: conv.workspaceID, ConversationType: conv.kind, ConversationID: conv.id, Label: in.Label, Path: in.Path,
		}
		if in.Path != "" {
			if !h.publishedFileExists(r.Context(), conv, in.Path) {
				writeError(w, 404, "file unavailable")
				return
			}
			pin.ProjectID = conv.projectID
		} else if pin.AttachmentID, ok = parseUUIDOrBadRequest(w, in.AttachmentID, "attachment id"); !ok {
			return
		}
		if !h.saveConversationFilePin(w, r, conv, pin) {
			return
		}
	}

	ws := uuidToString(conv.workspaceID)
	actor, id := h.resolveActor(r, conv.userID, ws)
	conversationID := uuidToString(conv.id)
	payload := map[string]any{"conversation_type": conv.kind, "conversation_id": conversationID}
	if conv.kind == "chat" {
		// Internal routing key; the realtime listener strips it.
		payload["recipient_id"] = uuidToString(conv.creatorID)
		h.publishChat(protocol.EventConversationFilePinsUpdated, ws, actor, id, conversationID, payload)
	} else {
		h.publish(protocol.EventConversationFilePinsUpdated, ws, actor, id, payload)
	}
	writeJSON(w, 200, map[string]string{"label": in.Label})
}

func (h *Handler) publishedFileExists(ctx context.Context, conv pinConversation, name string) bool {
	if !conv.projectID.Valid {
		return false
	}
	root, err := h.projectRoot(ctx, conv.projectScope())
	if err != nil {
		return false
	}
	defer root.Close()
	file, err := openPublishedFile(root, name)
	if err != nil {
		return false
	}
	defer file.Close()
	info, err := file.Stat()
	return err == nil && info.Mode().IsRegular()
}

// saveConversationFilePin writes under the locks that every deletion path
// conflicts with, in their order: workspace, project, conversation. Without
// them a pin could outlive its conversation, since the table has no foreign key.
func (h *Handler) saveConversationFilePin(w http.ResponseWriter, r *http.Request, conv pinConversation, pin db.UpsertConversationFilePinParams) bool {
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, 500, "could not save pin")
		return false
	}
	defer tx.Rollback(ctx)
	q := h.Queries.WithTx(tx)
	if _, err := q.LockWorkspaceForChatSessionCreate(ctx, conv.workspaceID); err != nil {
		writePropositionLookupError(w, err, "conversation not found")
		return false
	}
	if pin.ProjectID.Valid {
		if _, err := q.LockProjectForFilePin(ctx, db.LockProjectForFilePinParams{WorkspaceID: conv.workspaceID, ID: pin.ProjectID}); err != nil {
			writePropositionLookupError(w, err, "file unavailable")
			return false
		}
	}
	var project pgtype.UUID
	if conv.kind == "issue" {
		project, err = q.LockIssueForFilePin(ctx, db.LockIssueForFilePinParams{WorkspaceID: conv.workspaceID, ID: conv.id})
	} else {
		project, err = q.LockChatSessionForFilePin(ctx, db.LockChatSessionForFilePinParams{WorkspaceID: conv.workspaceID, ID: conv.id})
	}
	if err != nil {
		writePropositionLookupError(w, err, "conversation not found")
		return false
	}
	if project != conv.projectID {
		writeError(w, 409, "the conversation moved to another project; try again")
		return false
	}
	if pin.AttachmentID.Valid {
		if _, err := q.GetConversationAttachment(ctx, db.GetConversationAttachmentParams{
			WorkspaceID: conv.workspaceID, ID: pin.AttachmentID, ConversationType: conv.kind, ConversationID: conv.id,
		}); err != nil {
			writePropositionLookupError(w, err, "attachment unavailable")
			return false
		}
	}
	if q.UpsertConversationFilePin(ctx, pin) != nil || tx.Commit(ctx) != nil {
		writeError(w, 500, "could not save pin")
		return false
	}
	return true
}
