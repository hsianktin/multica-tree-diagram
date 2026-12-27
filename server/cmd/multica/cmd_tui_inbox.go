package main

import (
	"cmp"
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/multica-ai/multica/server/internal/cli"
)

// tuiInboxItem mirrors the workspace member inbox row returned by GET /api/inbox.
// Details is an open map because the server's jsonb payload grows per event type;
// the TUI only reads the documented string keys (comment_id, message_id,
// manager_project_id, error, original_prompt).
type tuiInboxItem struct {
	ID            string         `json:"id"`
	Workspace     string         `json:"workspace_id"`
	Type          string         `json:"type"`
	Severity      string         `json:"severity"`
	Issue         string         `json:"issue_id"`
	Title         string         `json:"title"`
	Body          string         `json:"body"`
	IssueStatus   string         `json:"issue_status"`
	IssuePriority string         `json:"issue_priority"`
	Read          bool           `json:"read"`
	Archived      bool           `json:"archived"`
	CreatedAt     string         `json:"created_at"`
	ActorType     string         `json:"actor_type"`
	ActorID       string         `json:"actor_id"`
	Details       map[string]any `json:"details"`
}

func (i tuiInboxItem) detail(key string) string {
	if i.Details == nil {
		return ""
	}
	if value, ok := i.Details[key].(string); ok {
		return value
	}
	return ""
}

// managerProject returns the project whose Main Agent conversation owns this
// notification. Mirror the web inbox's managerConversation(): only a new_comment
// item on an issue carrying details.manager_project_id routes to Main Agent.
func (i tuiInboxItem) managerProject() string {
	if i.Type != "new_comment" || i.Issue == "" {
		return ""
	}
	return i.detail("manager_project_id")
}

func tuiInboxTime(ts string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(ts))
	return t, err == nil
}

func tuiCompareInboxTime(a, b string) int {
	at, aok := tuiInboxTime(a)
	bt, bok := tuiInboxTime(b)
	if aok && bok {
		return bt.Compare(at) // newest first
	}
	return cmp.Compare(b, a)
}

func tuiOneLine(value string) string {
	return strings.Join(strings.FieldsFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
}

// tuiInboxRows filters to the selected workspace, collapses rows per issue like
// the web inbox (newest row wins, retaining the newest comment anchor), and
// returns aligned rows and surviving items so a selected row can open its full
// notification without a second lookup.
func tuiInboxRows(items []tuiInboxItem, workspace string) ([]tuiRow, []tuiInboxItem) {
	var filtered []tuiInboxItem
	for _, item := range items {
		if item.Archived || item.ID == "" {
			continue
		}
		if workspace != "" && item.Workspace != "" && item.Workspace != workspace {
			continue
		}
		filtered = append(filtered, item)
	}
	keys := make([]string, 0)
	groups := make(map[string][]tuiInboxItem)
	for _, item := range filtered {
		key := cmp.Or(item.Issue, item.ID)
		if _, ok := groups[key]; !ok {
			keys = append(keys, key)
		}
		groups[key] = append(groups[key], item)
	}
	merged := make([]tuiInboxItem, 0, len(keys))
	for _, key := range keys {
		group := groups[key]
		// Keep the server's ordering for equal timestamps (stable sort).
		slices.SortStableFunc(group, func(a, b tuiInboxItem) int {
			return tuiCompareInboxTime(a.CreatedAt, b.CreatedAt)
		})
		newest := group[0]
		anchor := newest.detail("comment_id")
		if anchor == "" {
			for _, item := range group[1:] {
				if anchor = item.detail("comment_id"); anchor != "" {
					break
				}
			}
		}
		if anchor != "" && newest.detail("comment_id") != anchor {
			details := make(map[string]any, len(newest.Details)+1)
			for k, v := range newest.Details {
				details[k] = v
			}
			details["comment_id"] = anchor
			newest.Details = details
		}
		merged = append(merged, newest)
	}
	slices.SortStableFunc(merged, func(a, b tuiInboxItem) int {
		return tuiCompareInboxTime(a.CreatedAt, b.CreatedAt)
	})
	rows := make([]tuiRow, 0, len(merged))
	for _, item := range merged {
		status := "read"
		if !item.Read {
			status = "unread"
		}
		label := cmp.Or(item.Type, "message")
		summary := cmp.Or(tuiOneLine(item.Title), tuiOneLine(item.Body), "(no title)")
		var detail []string
		if item.Severity != "" {
			detail = append(detail, item.Severity)
		}
		if who := tuiActorLabel(item.ActorType, item.ActorID); who != "" {
			detail = append(detail, "from "+who)
		}
		if item.CreatedAt != "" {
			detail = append(detail, relativeTimestamp(item.CreatedAt))
		}
		if item.Issue != "" {
			detail = append(detail, "issue "+shortID(item.Issue))
		}
		if item.managerProject() != "" {
			detail = append(detail, "Main Agent")
		}
		if body := tuiOneLine(item.Body); body != "" {
			runes := []rune(body)
			if len(runes) > 100 {
				body = string(runes[:99]) + "…"
			}
			detail = append(detail, body)
		}
		agent := ""
		if item.ActorType == "agent" {
			agent = item.ActorID
		}
		rows = append(rows, tuiRow{
			id:      item.ID,
			status:  status,
			label:   label,
			summary: summary,
			detail:  strings.Join(detail, "  ·  "),
			issue:   item.Issue,
			agent:   agent,
		})
	}
	return rows, merged
}

func tuiActorLabel(kind, id string) string {
	kind = strings.TrimSpace(kind)
	switch {
	case kind == "" && id == "":
		return ""
	case id == "":
		return kind
	case kind == "":
		return shortID(id)
	default:
		return kind + " " + shortID(id)
	}
}

func tuiInboxUnread(items []tuiInboxItem) int {
	count := 0
	for _, item := range items {
		if !item.Read {
			count++
		}
	}
	return count
}

type tuiReadReceipt struct {
	id  string
	err error
}

// markTUIInboxRead marks one member notification read using the same
// single-item endpoint as the web and mobile inboxes. The response must
// confirm the requested item in this workspace is now read before the TUI
// treats the write as successful.
func markTUIInboxRead(parent context.Context, c *cli.APIClient, id string) tuiReadReceipt {
	ctx, cancel := cli.APIContext(parent)
	defer cancel()
	var item tuiInboxItem
	path := "/api/inbox/" + url.PathEscape(id) + "/read"
	if err := c.PostJSON(ctx, path, map[string]any{}, &item); err != nil {
		return tuiReadReceipt{id: id, err: err}
	}
	if item.ID != id || item.Workspace != c.WorkspaceID || !item.Read {
		return tuiReadReceipt{id: id, err: errors.New("unexpected inbox receipt")}
	}
	return tuiReadReceipt{id: id}
}

// markInboxReadKey is the explicit mark-read action from the Inbox list or an
// opened notification context. Opening and refreshing never take this path.
func (m *tuiModel) markInboxReadKey() tuiAction {
	if p := m.detail; p != nil {
		if !p.fromInbox || p.inbox.ID == "" {
			return tuiNone
		}
		if p.inbox.Read {
			m.notice = "Already read"
			return tuiNone
		}
		if m.markingRead {
			m.notice = "Marking read…"
			return tuiNone
		}
		return tuiMarkRead
	}
	if m.page != tuiInbox {
		return tuiNone
	}
	id := m.selected(tuiInbox).id
	if id == "" {
		m.notice = "No notification selected"
		return tuiNone
	}
	var item tuiInboxItem
	found := false
	for _, candidate := range m.tuiData.inbox {
		if candidate.ID == id {
			item, found = candidate, true
			break
		}
	}
	if !found {
		m.notice = "Notification unavailable · r refresh"
		return tuiNone
	}
	if item.Read {
		m.notice = "Already read"
		return tuiNone
	}
	if m.markingRead {
		m.notice = "Marking read…"
		return tuiNone
	}
	return tuiMarkRead
}

func (m *tuiModel) readTargetID() string {
	if m.detail != nil && m.detail.fromInbox {
		return m.detail.inbox.ID
	}
	if m.page == tuiInbox {
		return m.selected(tuiInbox).id
	}
	return ""
}

// finishMarkRead updates the selected row and its opened context only after
// the server confirms the single-item write. A successful write triggers a
// dashboard refresh so later snapshots reflect the persisted server state.
func (m *tuiModel) finishMarkRead(result tuiReadReceipt) bool {
	if result.err != nil {
		message := "Mark read failed · " + cli.FormatError(result.err, false)
		if p := m.detail; p != nil && p.fromInbox && p.inbox.ID == result.id {
			p.feedback = message
			m.notice = ""
		} else {
			m.notice = message
		}
		return false
	}
	for i := range m.tuiData.inbox {
		if m.tuiData.inbox[i].ID == result.id {
			m.tuiData.inbox[i].Read = true
		}
	}
	for i := range m.pages[tuiInbox].rows {
		if m.pages[tuiInbox].rows[i].id == result.id {
			m.pages[tuiInbox].rows[i].status = "read"
		}
	}
	if p := m.detail; p != nil && p.fromInbox && p.inbox.ID == result.id {
		p.inbox.Read = true
		if p.data != nil {
			p.data.reader = tuiReaderCache{}
		}
		p.feedback = ""
	}
	m.notice = "Marked read"
	return true
}
