package handler

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
)

type timelineKind int

const (
	timelineKindComment timelineKind = iota
	timelineKindActivity
)

// timelinePosition is the (created_at, id) key of the oldest row a page held.
type timelinePosition struct {
	At time.Time `json:"t"`
	ID string    `json:"i"`

	uuid pgtype.UUID
}

type historyPosition struct {
	CreatedAt time.Time `json:"created_at"`
	ID        string    `json:"id"`
}

func (p timelinePosition) historyPosition() *historyPosition {
	return &historyPosition{CreatedAt: p.At, ID: p.ID}
}

// timelineCursor is the opaque pagination cursor. Comments and activities are
// windowed separately, so each carries its own position; a missing one means
// that kind has no older rows.
type timelineCursor struct {
	Comment  *timelinePosition `json:"c,omitempty"`
	Activity *timelinePosition `json:"a,omitempty"`
}

// timelineBound is one side of a keyset window in query-parameter form.
type timelineBound struct {
	at pgtype.Timestamptz
	id pgtype.UUID
}

func (c timelineCursor) encode() string {
	// Marshalling timestamps read from the database and strings cannot fail.
	raw, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// parseTimelineCursor returns nil for an absent cursor. A malformed one is an
// error rather than "start over", which would make a client page forever.
func parseTimelineCursor(raw string) (*timelineCursor, error) {
	if raw == "" {
		return nil, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, err
	}
	var c timelineCursor
	if err := json.Unmarshal(decoded, &c); err != nil {
		return nil, err
	}
	if c.Comment == nil && c.Activity == nil {
		return nil, errors.New("timeline cursor has no position")
	}
	for _, p := range []*timelinePosition{c.Comment, c.Activity} {
		if p == nil {
			continue
		}
		if p.uuid, err = util.ParseUUID(p.ID); err != nil {
			return nil, err
		}
	}
	return &c, nil
}

func (c *timelineCursor) position(kind timelineKind) *timelinePosition {
	if c == nil {
		return nil
	}
	if kind == timelineKindComment {
		return c.Comment
	}
	return c.Activity
}

// upper is the exclusive newest edge of the window: the position, or open.
func (c *timelineCursor) upper(kind timelineKind) timelineBound {
	return c.bound(kind, pgtype.Infinity)
}

// lower is the inclusive oldest edge of the window: the position, or open.
func (c *timelineCursor) lower(kind timelineKind) timelineBound {
	return c.bound(kind, pgtype.NegativeInfinity)
}

func (c *timelineCursor) bound(kind timelineKind, open pgtype.InfinityModifier) timelineBound {
	if p := c.position(kind); p != nil {
		return timelineBound{at: pgtype.Timestamptz{Time: p.At, Valid: true}, id: p.uuid}
	}
	return timelineBound{
		at: pgtype.Timestamptz{InfinityModifier: open, Valid: true},
		id: pgtype.UUID{Valid: true},
	}
}
