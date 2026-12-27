package main

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/uniseg"

	"github.com/multica-ai/multica/server/internal/cli"
)

type tuiMessage struct {
	ID, Role, Content string
	Workspace         string `json:"workspace_id"`
	Project           string `json:"project_id"`
	Node              string `json:"node_id"`
}

type tuiPanel struct {
	node                       tuiNode
	manager, review, sending   bool
	draft, messageID, feedback string
	data                       *tuiPanelData
	offset, limit              int
	issueLine, chatLine        int
	follow, landed             bool
}

type tuiPanelData struct {
	issue, conversation string
	hasMessages         bool
	reader              tuiReaderCache
}

func loadTUIPanel(parent context.Context, c *cli.APIClient, project string, n tuiNode) *tuiPanelData {
	ctx, cancel := cli.APIContext(parent)
	defer cancel()
	d := &tuiPanelData{issue: "No linked issue"}
	var wg sync.WaitGroup
	if n.Issue != "" {
		wg.Go(func() {
			var i struct {
				tuiIssue
				Workspace   string `json:"workspace_id"`
				Description string
			}
			if err := c.GetJSON(ctx, "/api/issues/"+url.PathEscape(n.Issue), &i); err != nil {
				d.issue = "Issue unavailable · " + cli.FormatError(err, false)
			} else if i.ID != n.Issue || i.Project != project || i.Workspace != c.WorkspaceID {
				d.issue = "Issue unavailable · unexpected response"
			} else {
				d.issue = fmt.Sprintf("%s  ·  %s  ·  %s\n%s", i.Identifier, i.Status, i.Title, i.Description)
			}
		})
	}
	path := "/api/projects/" + url.PathEscape(project) + "/messages"
	if n.ID != "" {
		path += "?node_id=" + url.QueryEscape(n.ID)
	}
	var messages []tuiMessage
	if err := c.GetJSON(ctx, path, &messages); err != nil {
		d.conversation = "Conversation unavailable · " + cli.FormatError(err, false)
	} else {
		d.hasMessages = len(messages) > 0
		var b strings.Builder
		for _, msg := range messages {
			if msg.Workspace != c.WorkspaceID || msg.Project != project || msg.Node != n.ID {
				b.Reset()
				d.hasMessages = false
				b.WriteString("Conversation unavailable · unexpected response")
				break
			}
			fmt.Fprintf(&b, "%s  ·  %s\n\n", msg.Role, msg.Content)
		}
		d.conversation = cmp.Or(strings.TrimSpace(b.String()), "No messages yet")
	}
	wg.Wait()
	return d
}

func (m *tuiModel) panelKey(e *tcell.EventKey, height int) tuiAction {
	p := m.panel
	switch e.Key() {
	case tcell.KeyEscape:
		m.panel = nil
	case tcell.KeyTab:
		p.landed, p.follow = true, false
		switch {
		case p.offset < p.issueLine:
			p.offset = p.issueLine
		case p.offset < p.chatLine:
			p.offset = p.chatLine
		default:
			p.offset = 0
		}
	case tcell.KeyUp, tcell.KeyDown, tcell.KeyPgUp, tcell.KeyPgDn, tcell.KeyHome, tcell.KeyEnd:
		p.landed = true
		p.scroll(e.Key(), height)
	case tcell.KeyRune:
		switch e.Rune() {
		case 'M':
			return m.navigate(e, height)
		case 'r':
			return tuiRefresh
		case 'i':
			if m.selected(tuiTree).id == p.node.ID {
				m.panel = nil
				return m.navigate(e, height)
			}
		}
	}
	return tuiNone
}

func (p *tuiPanel) scroll(k tcell.Key, height int) {
	switch k {
	case tcell.KeyUp:
		p.offset--
	case tcell.KeyDown:
		p.offset++
	case tcell.KeyPgUp:
		p.offset -= max(1, height-6)
	case tcell.KeyPgDn:
		p.offset += max(1, height-6)
	case tcell.KeyHome:
		p.offset = 0
	case tcell.KeyEnd:
		p.offset = p.limit
	}
	p.offset = max(0, min(p.limit, p.offset))
	p.follow = p.offset == p.limit && k != tcell.KeyHome
}

// Keep each grapheme intact, including double-width text, across a resize.
func tuiWrap(text string, width int) []string {
	var lines []string
	for line := range strings.SplitSeq(text, "\n") {
		start, cells := 0, 0
		space, atSpace := 0, 0
		g := uniseg.NewGraphemes(line)
		for g.Next() {
			if cells+g.Width() > width {
				end, _ := g.Positions()
				// Prefer a nearby word boundary without wasting most of a
				// line before an unbroken URL, formula or CJK passage.
				if space > start && atSpace >= width/2 {
					end = space
					cells -= atSpace
				} else {
					cells = 0
				}
				lines = append(lines, line[start:end])
				start = end
			}
			cells += g.Width()
			if g.Str() == " " {
				_, space = g.Positions()
				atSpace = cells
			}
		}
		lines = append(lines, line[start:])
	}
	return lines
}

func (p *tuiPanel) readLines(w int) tuiReaderCache {
	if p.data != nil && p.data.reader.width == w && len(p.data.reader.sections) == 2 {
		return p.data.reader
	}
	issue, messages := "Loading…", "Loading…"
	if p.data != nil {
		issue, messages = p.data.issue, p.data.conversation
	}
	lines := tuiReadLines(cmp.Or(p.node.Summary, "No summary yet"), w-2)
	lines = append(lines, tuiReadLine{})
	issueLine := len(lines)
	lines = append(lines, tuiReadLines("Linked issue", w-2)...)
	lines = append(lines, tuiReadLines(issue, w-2)...)
	lines = append(lines, tuiReadLine{})
	chatLine := len(lines)
	lines = append(lines, tuiReadLines("Node conversation", w-2)...)
	lines = append(lines, tuiReadLines(messages, w-2)...)
	reader := tuiReaderCache{width: w, lines: lines, sections: []int{issueLine, chatLine}}
	if p.data != nil {
		p.data.reader = reader
	}
	return reader
}

func (m *tuiModel) drawPanel(s tcell.Screen, w, h int) {
	p := m.panel
	if p.manager {
		m.drawManager(s, w, h)
		return
	}
	plain := tcell.StyleDefault
	bold := plain.Bold(true)
	accent := bold.Foreground(tcell.ColorTeal)
	line := func(y int, text string, style tcell.Style) { tuiText(s, 1, y, w-2, text, style) }
	line(1, "Node  ·  "+p.node.Title, bold)
	line(2, p.node.Status+"  ·  "+p.node.Relation+"  ·  "+p.node.ID, accent)
	if p.data != nil && !p.landed {
		p.landed, p.follow = true, p.data.hasMessages
	}
	reader := p.readLines(w)
	lines := reader.lines
	p.issueLine, p.chatLine = reader.sections[0], reader.sections[1]
	tuiDrawReader(s, lines, w, h-5, &p.offset, &p.limit, p.follow)
	p.issueLine = min(p.limit, p.issueLine)
	p.chatLine = min(p.limit, p.chatLine)
	hint := fmt.Sprintf("%d/%d  n/N page  ↑↓ scroll  i issue  M Manager", p.offset+1, p.limit+1)
	if m.selected(tuiTree).id != p.node.ID {
		hint = "Node unavailable · r refresh"
	}
	line(h-2, hint, accent)
	line(h-1, "Esc tree  Tab section  End latest  r refresh", bold)
}
