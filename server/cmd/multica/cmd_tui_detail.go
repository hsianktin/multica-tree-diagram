package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"

	"github.com/multica-ai/multica/server/internal/cli"
)

type tuiIssueComment struct {
	ID         string `json:"id"`
	IssueID    string `json:"issue_id"`
	AuthorType string `json:"author_type"`
	AuthorID   string `json:"author_id"`
	Content    string `json:"content"`
	Type       string `json:"type"`
	ParentID   string `json:"parent_id"`
	CreatedAt  string `json:"created_at"`
}

type tuiIssueDetail struct {
	ID          string `json:"id"`
	Workspace   string `json:"workspace_id"`
	Project     string `json:"project_id"`
	Identifier  string `json:"identifier"`
	Title       string `json:"title"`
	Status      string `json:"status"`
	Priority    string `json:"priority"`
	Description string `json:"description"`
	Assignee    string `json:"assignee_id"`
	Start       string `json:"start_date"`
	Due         string `json:"due_date"`
	CreatedAt   string `json:"created_at"`
}

type tuiDetailData struct {
	dest                     string
	issue                    string
	discussion               string
	manager                  string
	managerLabel             string
	hasComments, hasMessages bool
	reader                   tuiReaderCache
}

// tuiDetail is the full-screen overlay for an issue's details and discussion,
// also used to open an inbox notification in its conversation context.
type tuiDetail struct {
	issueID         string
	expectedProject string
	fromInbox       bool
	inbox           tuiInboxItem
	fallbackDest    string

	data              *tuiDetailData
	composing, review bool
	sending           bool
	draft, feedback   string
	offset, limit     int
	follow, landed    bool
	sections          []int
	section           int
}

func (p *tuiDetail) capturing() bool {
	return p.composing || p.review || p.sending
}

func (p *tuiDetail) destination() string {
	if p.data != nil && p.data.dest != "" {
		return p.data.dest
	}
	if p.fallbackDest != "" {
		return p.fallbackDest
	}
	if p.issueID != "" {
		return "issue " + shortID(p.issueID)
	}
	if p.fromInbox {
		return cmp.Or(p.inbox.Title, "notification "+shortID(p.inbox.ID))
	}
	return "issue"
}

func (p *tuiDetail) scroll(k tcell.Key, height int) {
	step := max(1, height-6)
	switch k {
	case tcell.KeyUp:
		p.offset--
	case tcell.KeyDown:
		p.offset++
	case tcell.KeyPgUp:
		p.offset -= step
	case tcell.KeyPgDn:
		p.offset += step
	case tcell.KeyHome:
		p.offset = 0
	case tcell.KeyEnd:
		p.offset = p.limit
	}
	p.offset = max(0, min(p.limit, p.offset))
	p.follow = p.offset == p.limit && k != tcell.KeyHome
}

func (p *tuiDetail) nextSection() {
	if len(p.sections) == 0 {
		return
	}
	if p.section < 0 || p.section >= len(p.sections) {
		p.section = 0
	} else {
		p.section = (p.section + 1) % len(p.sections)
	}
	p.offset = p.sections[p.section]
	p.follow = false
}

func tuiShortTime(ts string) string {
	if ts == "" {
		return ""
	}
	if len(ts) >= 16 {
		return strings.Replace(ts[:16], "T", " ", 1)
	}
	return ts
}

func tuiRenderIssue(i tuiIssueDetail) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  ·  %s  ·  priority %s\n", cmp.Or(i.Identifier, shortID(i.ID)), cmp.Or(i.Status, "unknown"), cmp.Or(i.Priority, "none"))
	b.WriteString(i.Title)
	b.WriteByte('\n')
	var meta []string
	if i.Assignee != "" {
		meta = append(meta, "assignee "+shortID(i.Assignee))
	}
	if i.Start != "" {
		meta = append(meta, "start "+i.Start)
	}
	if i.Due != "" {
		meta = append(meta, "due "+i.Due)
	}
	if i.ID != "" {
		meta = append(meta, "id "+shortID(i.ID))
	}
	if len(meta) > 0 {
		b.WriteString(strings.Join(meta, "  ·  ") + "\n")
	}
	b.WriteString("Description\n")
	if strings.TrimSpace(i.Description) == "" {
		b.WriteString("(no description)")
	} else {
		b.WriteString(i.Description)
	}
	return strings.TrimRight(b.String(), "\n")
}

func tuiRenderDiscussion(comments []tuiIssueComment, anchor string) string {
	if len(comments) == 0 {
		if anchor != "" {
			return "No comments yet · notified comment " + shortID(anchor) + " not found"
		}
		return "No comments yet"
	}
	var b strings.Builder
	found := false
	for _, c := range comments {
		marker := "  "
		if anchor != "" && c.ID == anchor {
			marker = "▶ "
			found = true
		}
		who := cmp.Or(tuiActorLabel(c.AuthorType, c.AuthorID), "unknown")
		reply := ""
		if c.ParentID != "" {
			reply = "  ·  reply to " + shortID(c.ParentID)
		}
		when := ""
		if t := tuiShortTime(c.CreatedAt); t != "" {
			when = "  ·  " + t
		}
		fmt.Fprintf(&b, "%s%s%s%s\n%s\n\n", marker, who, reply, when, c.Content)
	}
	if anchor != "" && !found {
		fmt.Fprintf(&b, "Notified comment %s is not in the current discussion\n", shortID(anchor))
	}
	return strings.TrimRight(b.String(), "\n")
}

func tuiRenderManager(msgs []tuiMessage, anchor string) string {
	if len(msgs) == 0 {
		if anchor != "" {
			return "No messages yet · notified message " + shortID(anchor) + " not found"
		}
		return "No messages yet"
	}
	var b strings.Builder
	found := false
	for _, msg := range msgs {
		marker := "  "
		if anchor != "" && msg.ID == anchor {
			marker = "▶ "
			found = true
		}
		role := cmp.Or(msg.Role, "message")
		fmt.Fprintf(&b, "%s%s\n%s\n\n", marker, role, msg.Content)
	}
	if anchor != "" && !found {
		fmt.Fprintf(&b, "Notified message %s is not in the current Main Agent thread\n", shortID(anchor))
	}
	return strings.TrimRight(b.String(), "\n")
}

// loadTUIDetail reads an issue and its complete discussion, and for a Manager
// inbox notification also the project's main (node_id null) conversation. The
// mapping mirrors the web inbox: a new_comment item carrying
// details.manager_project_id opens Main Agent history, while details.comment_id
// anchors the issue discussion and details.message_id anchors that thread.
func loadTUIDetail(parent context.Context, c *cli.APIClient, issueID string, inbox tuiInboxItem, fromInbox bool, expectedProject string) *tuiDetailData {
	ctx, cancel := cli.APIContext(parent)
	defer cancel()
	d := &tuiDetailData{}
	commentAnchor, messageAnchor := "", ""
	if fromInbox {
		commentAnchor = inbox.detail("comment_id")
		messageAnchor = inbox.detail("message_id")
	}
	managerProject := ""
	if fromInbox {
		managerProject = inbox.managerProject()
	}
	var wg sync.WaitGroup
	if issueID != "" {
		wg.Go(func() {
			var issue tuiIssueDetail
			if err := c.GetJSON(ctx, "/api/issues/"+url.PathEscape(issueID), &issue); err != nil {
				d.issue = "Issue unavailable · " + cli.FormatError(err, false)
				return
			}
			if issue.ID != issueID || issue.Workspace != c.WorkspaceID || (expectedProject != "" && issue.Project != expectedProject) {
				d.issue = "Issue unavailable · unexpected response"
				return
			}
			d.dest = cmp.Or(issue.Identifier, shortID(issue.ID))
			if issue.Title != "" {
				d.dest += " · " + issue.Title
			}
			d.issue = tuiRenderIssue(issue)
		})
		wg.Go(func() {
			var comments []tuiIssueComment
			if err := c.GetJSON(ctx, "/api/issues/"+url.PathEscape(issueID)+"/comments", &comments); err != nil {
				d.discussion = "Discussion unavailable · " + cli.FormatError(err, false)
				return
			}
			for _, comment := range comments {
				if comment.IssueID != issueID {
					d.discussion = "Discussion unavailable · unexpected response"
					return
				}
			}
			d.hasComments = len(comments) > 0
			d.discussion = tuiRenderDiscussion(comments, commentAnchor)
		})
	}
	if managerProject != "" {
		wg.Go(func() {
			var messages []tuiMessage
			path := "/api/projects/" + url.PathEscape(managerProject) + "/messages"
			if err := c.GetJSON(ctx, path, &messages); err != nil {
				d.manager = "Main Agent conversation unavailable · " + cli.FormatError(err, false)
				return
			}
			for _, msg := range messages {
				if msg.Workspace != c.WorkspaceID || msg.Project != managerProject || msg.Node != "" {
					d.manager = "Main Agent conversation unavailable · unexpected response"
					return
				}
			}
			d.hasMessages = len(messages) > 0
			d.manager = tuiRenderManager(messages, messageAnchor)
			d.managerLabel = "Main Agent conversation  ·  project " + shortID(managerProject)
		})
	}
	wg.Wait()
	return d
}

func tuiInboxMessageText(p *tuiDetail) string {
	item := p.inbox
	var lines []string
	lines = append(lines, "Notification")
	lines = append(lines, "Title: "+cmp.Or(tuiOneLine(item.Title), "(no title)"))
	read := "read"
	if !item.Read {
		read = "unread"
	}
	meta := []string{read}
	if item.Severity != "" {
		meta = append(meta, "severity "+item.Severity)
	}
	if who := tuiActorLabel(item.ActorType, item.ActorID); who != "" {
		meta = append(meta, "from "+who)
	}
	if t := tuiShortTime(item.CreatedAt); t != "" {
		meta = append(meta, t)
	}
	if item.IssueStatus != "" {
		meta = append(meta, "issue status "+item.IssueStatus)
	}
	lines = append(lines, strings.Join(meta, "  ·  "))
	if item.Body != "" {
		lines = append(lines, "", "Body", item.Body)
	}
	if e := item.detail("error"); e != "" {
		lines = append(lines, "", "Error", e)
	}
	if prompt := item.detail("original_prompt"); prompt != "" {
		lines = append(lines, "", "Original prompt", prompt)
	}
	switch {
	case item.Issue == "":
		lines = append(lines, "", "Conversation context: notification only (no linked issue)")
	case item.managerProject() != "":
		lines = append(lines, "", "Conversation context: Main Agent conversation · project "+shortID(item.managerProject()))
	default:
		lines = append(lines, "", "Conversation context: linked issue discussion")
	}
	return strings.Join(lines, "\n")
}

type tuiCommentReceipt struct {
	err error
}

func postTUIComment(parent context.Context, c *cli.APIClient, issueID, content string) tuiCommentReceipt {
	ctx, cancel := cli.APIContext(parent)
	defer cancel()
	var resp struct {
		ID      string `json:"id"`
		IssueID string `json:"issue_id"`
		Content string `json:"content"`
		Type    string `json:"type"`
	}
	if err := c.PostJSON(ctx, "/api/issues/"+url.PathEscape(issueID)+"/comments", map[string]string{"content": content}, &resp); err != nil {
		return tuiCommentReceipt{err: err}
	}
	if resp.ID == "" || resp.IssueID != issueID {
		return tuiCommentReceipt{err: errors.New("unexpected comment receipt")}
	}
	return tuiCommentReceipt{}
}

func (p *tuiDetail) finishComment(result tuiCommentReceipt) bool {
	p.sending = false
	if result.err != nil {
		p.feedback = "Post failed · " + cli.FormatError(result.err, false)
		return false
	}
	p.draft, p.composing, p.review, p.feedback = "", false, false, ""
	p.data, p.landed, p.offset, p.follow = nil, true, 0, true
	return true
}

func (m *tuiModel) detailKey(e *tcell.EventKey, height int) tuiAction {
	p := m.detail
	if p == nil {
		return tuiNone
	}
	k, r := e.Key(), e.Rune()
	if p.sending {
		return tuiNone
	}
	if p.review {
		switch k {
		case tcell.KeyEscape:
			p.review = false
			p.follow = true
			p.feedback = ""
		case tcell.KeyCtrlY:
			if strings.TrimSpace(p.draft) == "" {
				p.feedback = "Write a comment first"
				break
			}
			p.feedback = ""
			p.sending = true
			return tuiSendComment
		case tcell.KeyUp, tcell.KeyDown, tcell.KeyPgUp, tcell.KeyPgDn, tcell.KeyHome, tcell.KeyEnd:
			p.scroll(k, height)
		}
		return tuiNone
	}
	if p.composing {
		switch k {
		case tcell.KeyEscape:
			p.composing, p.draft, p.feedback = false, "", ""
			p.offset, p.follow = 0, false
		case tcell.KeyEnter:
			if strings.TrimSpace(p.draft) == "" {
				p.feedback = "Write a comment first"
				break
			}
			if len(p.draft) > 64<<10 {
				p.feedback = "Comment exceeds 64 KiB"
				break
			}
			p.review, p.follow, p.offset, p.feedback = true, false, 0, ""
		case tcell.KeyCtrlJ:
			p.draft += "\n"
			p.feedback = ""
		case tcell.KeyCtrlU:
			p.draft, p.feedback = "", ""
		case tcell.KeyBackspace, tcell.KeyBackspace2:
			if p.draft != "" {
				_, size := utf8.DecodeLastRuneInString(p.draft)
				p.draft = p.draft[:len(p.draft)-size]
				p.feedback = ""
			}
		case tcell.KeyRune:
			if unicode.IsPrint(r) || r == '\n' {
				p.draft += string(r)
				p.feedback = ""
			}
		}
		return tuiNone
	}
	switch k {
	case tcell.KeyEscape:
		m.detail = nil
	case tcell.KeyTab:
		p.landed = true
		p.nextSection()
	case tcell.KeyUp, tcell.KeyDown, tcell.KeyPgUp, tcell.KeyPgDn, tcell.KeyHome, tcell.KeyEnd:
		p.landed = true
		p.scroll(k, height)
		p.section = 0
		for i, start := range p.sections {
			if start <= p.offset {
				p.section = i
			}
		}
	case tcell.KeyRune:
		switch r {
		case 'c':
			if p.issueID == "" {
				p.feedback = "Notification has no linked issue"
				break
			}
			p.composing, p.review, p.draft, p.feedback = true, false, "", ""
			p.follow, p.offset = true, 0
		case 'm':
			return m.markInboxReadKey()
		case 'r':
			return tuiRefresh
		case 't':
			if p.issueID == "" {
				p.feedback = "Notification has no linked issue"
				break
			}
			if m.jumpToTask(p.issueID) {
				m.detail = nil
			} else {
				p.feedback = "No active run for this issue"
			}
		}
	}
	return tuiNone
}

func tuiDrawScrollBody(s tcell.Screen, lines []string, w, size int, offset, limit *int, follow *bool) {
	*limit = max(0, len(lines)-size)
	if *follow {
		*offset = *limit
	}
	*offset = max(0, min(*offset, *limit))
	for i := 0; i < size; i++ {
		index := *offset + i
		if index >= len(lines) {
			break
		}
		text := lines[index]
		tuiText(s, 1, 3+i, w-2, text, tcell.StyleDefault)
	}
}

func (p *tuiDetail) readLines(w int) ([]tuiReadLine, []int) {
	if p.data != nil && p.data.reader.width == w {
		return p.data.reader.lines, p.data.reader.sections
	}
	var body []tuiReadLine
	var sections []int
	add := func(text string) {
		sections = append(sections, len(body))
		body = append(body, tuiReadLines(strings.TrimRight(text, "\n"), w-2)...)
		body = append(body, tuiReadLine{})
	}
	if p.fromInbox {
		add(tuiInboxMessageText(p))
	}
	if p.issueID != "" {
		issueText := "Loading…"
		discussion := "Loading…"
		if p.data != nil {
			issueText = p.data.issue
			discussion = p.data.discussion
		}
		add("Issue\n" + issueText)
		discussionLabel := "Discussion"
		if p.fromInbox && p.inbox.detail("comment_id") != "" {
			discussionLabel += "  ·  ▶ marks the notified comment"
		}
		add(discussionLabel + "\n" + discussion)
	}
	if p.data != nil && p.data.manager != "" {
		label := cmp.Or(p.data.managerLabel, "Main Agent conversation")
		if p.fromInbox && p.inbox.detail("message_id") != "" {
			label += "  ·  ▶ marks the notified message"
		}
		add(label + "\n" + p.data.manager)
	}
	if p.data != nil {
		p.data.reader = tuiReaderCache{width: w, lines: body, sections: sections}
	}
	return body, sections
}

func (m *tuiModel) drawDetail(s tcell.Screen, w, h int) {
	p := m.detail
	plain := tcell.StyleDefault
	bold := plain.Bold(true)
	accent := bold.Foreground(tcell.ColorTeal)
	warn := bold.Foreground(tcell.ColorOrange)
	line := func(y int, text string, style tcell.Style) { tuiText(s, 1, y, w-2, text, style) }
	if p.composing || p.review {
		m.drawDetailComposer(s, w, h)
		return
	}
	heading := "Issue details"
	if p.fromInbox {
		heading = "Inbox message  ·  " + cmp.Or(p.inbox.Type, "notification")
	}
	line(1, heading, bold)
	sub := "Destination: " + p.destination()
	if p.fromInbox {
		read := "read"
		if !p.inbox.Read {
			read = "unread"
		}
		sub = fmt.Sprintf("%s  ·  %s  ·  Destination: %s", read, cmp.Or(p.inbox.Severity, "info"), p.destination())
	}
	line(2, sub, accent)

	body, sections := p.readLines(w)
	p.sections = sections
	if p.section >= len(p.sections) {
		p.section = max(0, len(p.sections)-1)
	}
	if p.data != nil && !p.landed {
		p.landed = true
		p.follow = p.data.hasComments || p.data.hasMessages
		if p.follow {
			p.section = len(sections) - 1
		}
		if p.fromInbox {
			for i, text := range body {
				if strings.HasPrefix(strings.TrimLeft(text.text, " "), "▶") {
					p.offset = max(0, i-min(3, h-7))
					p.follow = false
					break
				}
			}
		}
	}
	tuiDrawReader(s, body, w, h-5, &p.offset, &p.limit, p.follow)
	switch {
	case p.feedback != "":
		line(h-2, p.feedback, warn)
	case m.notice != "":
		line(h-2, m.notice, bold)
	case p.fromInbox && p.issueID != "":
		line(h-2, "n/N page  ·  ▶ notified message  ·  m mark read  ·  Tab sections  ·  c comment  ·  ↑↓ scroll", accent)
	case p.fromInbox:
		line(h-2, "n/N page  ·  ▶ notified message  ·  m mark read  ·  Tab sections  ·  ↑↓ scroll", accent)
	default:
		line(h-2, "n/N page  ·  Tab sections  ·  ↑↓ scroll  ·  c comment  ·  t active run", accent)
	}
	var keys []string
	switch {
	case p.fromInbox && p.issueID != "":
		keys = []string{"c comment", "m read", "? help", "q quit", "Esc back", "t run", "Tab sections", "↑↓ scroll", "r refresh"}
	case p.fromInbox:
		keys = []string{"m read", "? help", "q quit", "Esc back", "↑↓ scroll"}
	case p.issueID != "":
		keys = []string{"c comment", "? help", "q quit", "Esc back", "t run", "Tab sections", "↑↓ scroll", "r refresh"}
	default:
		keys = []string{"? help", "q quit", "Esc back", "↑↓ scroll"}
	}
	line(h-1, "Keys  "+tuiFitKeys(w-8, keys...), bold)
}

func (m *tuiModel) drawDetailComposer(s tcell.Screen, w, h int) {
	p := m.detail
	plain := tcell.StyleDefault
	bold := plain.Bold(true)
	accent := bold.Foreground(tcell.ColorTeal)
	warn := bold.Foreground(tcell.ColorOrange)
	line := func(y int, text string, style tcell.Style) { tuiText(s, 1, y, w-2, text, style) }
	dest := p.destination()
	if p.review {
		line(1, "Post comment → "+dest, accent)
		line(2, "Review  ·  destination shown above  ·  nothing posted until Ctrl-Y", bold)
		tuiDrawScrollBody(s, tuiWrap(p.draft, w-2), w, h-5, &p.offset, &p.limit, &p.follow)
		status := "Review comment  ·  Ctrl-Y posts to the destination above"
		style := accent
		switch {
		case p.sending:
			status, style = "Posting comment to "+dest+"…", bold
		case p.feedback != "":
			status, style = p.feedback, warn
		case m.notice != "":
			status, style = m.notice, bold
		}
		line(h-2, status, style)
		if p.sending {
			line(h-1, "Keys  Posting comment…", bold)
		} else {
			line(h-1, "Keys  "+tuiFitKeys(w-8, "Ctrl-Y post", "Esc edit"), bold)
		}
		return
	}
	line(1, "Comment → "+dest, accent)
	line(2, "Compose comment  ·  Ctrl-J newline  ·  Ctrl-U clear", bold)
	body := tuiWrap("> "+p.draft+"▏", w-2)
	tuiDrawScrollBody(s, body, w, h-5, &p.offset, &p.limit, &p.follow)
	status := "Draft stays on errors  ·  Esc discards and closes"
	style := accent
	if p.feedback != "" {
		status, style = p.feedback, warn
	}
	line(h-2, status, style)
	line(h-1, "Keys  "+tuiFitKeys(w-8, "Enter review", "Esc cancel", "Ctrl-U clear"), bold)
}

// tuiFitKeys keeps the highest-priority keys that fit, preserving order and
// never truncating a single key mid-glyph (tuiText clips only if width < key).
func tuiFitKeys(width int, keys ...string) string {
	out := ""
	for _, key := range keys {
		candidate := key
		if out != "" {
			candidate = out + "  " + key
		}
		if utf8.RuneCountInString(candidate) <= width || out == "" {
			out = candidate
		}
	}
	return out
}
