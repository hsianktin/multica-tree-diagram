package main

import (
	"context"
	"errors"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// The manager conversation combines issue comments and Main Agent messages.
// Both producers publish after commit. Use the persisted source for the body,
// authorship and recipient, never the issue's subscriber or mention lists.
func registerResearchManagerInbox(bus *events.Bus, queries *db.Queries) {
	deliver := func(e events.Event) {
		if e.ActorType != "agent" {
			return
		}
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		var params db.CreateResearchManagerInboxItemParams
		var key string
		switch source := payload["comment"].(type) {
		case handler.CommentResponse:
			if source.AuthorType != "agent" || source.SourceTaskID == nil {
				return
			}
			params.CommentID = parseUUID(source.ID)
			key = "comment:" + source.ID
		case map[string]any:
			// A synthesized issue comment and a steered Main reply can
			// represent one completion. Both use the same run identity.
			id, _ := source["id"].(string)
			if id == "" || e.TaskID == "" || source["type"] != "comment" {
				return
			}
			params.CommentID = parseUUID(id)
			key = "completion:" + e.TaskID
		default:
			message, ok := payload["message"].(db.NodeMessage)
			if !ok || message.Role != "agent" || message.NodeID.Valid || message.SourceNodeID.Valid || e.TaskID == "" {
				return
			}
			taskID, err := util.ParseUUID(e.TaskID)
			if err != nil {
				return
			}
			params.TaskID, params.ProjectID, params.MessageID = taskID, message.ProjectID, message.ID
			key = "message:" + message.ProjectID.String() + ":" + message.ID.String()
			if message.Tag == "run_reply" {
				key = "completion:" + e.TaskID
			}
		}
		params.WorkspaceID = parseUUID(e.WorkspaceID)
		params.AgentID = parseUUID(e.ActorID)
		// The primary key makes concurrent event replay a no-op even after
		// the recipient has read or archived the original notification.
		params.ID = pgtype.UUID{Valid: true, Bytes: uuid.NewSHA1(params.WorkspaceID.Bytes, []byte("manager-inbox:"+key))}
		item, err := queries.CreateResearchManagerInboxItem(context.Background(), params)
		if errors.Is(err, pgx.ErrNoRows) {
			return
		}
		if err != nil {
			slog.Error("create research manager inbox notification", "error", err, "source", key)
			return
		}
		bus.Publish(events.Event{
			Type: protocol.EventInboxNew, WorkspaceID: e.WorkspaceID, ActorType: e.ActorType, ActorID: e.ActorID,
			Payload: map[string]any{"item": inboxItemToResponse(item)},
		})
	}
	bus.Subscribe(protocol.EventNodeMessageCreated, deliver)
	bus.Subscribe(protocol.EventCommentCreated, deliver)
}
