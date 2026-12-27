package main

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"

	"github.com/multica-ai/multica/server/internal/cli"
)

type tuiNewIssue struct {
	project            tuiProject
	title, description string
	field              int // 0 title, 1 description
	review, sending    bool
	feedback           string
	offset, limit      int
	follow             bool
}

type tuiCreateReceipt struct {
	id, identifier, title string
	err                   error
}

func createTUIIssue(parent context.Context, c *cli.APIClient, projectID, title, description string) tuiCreateReceipt {
	ctx, cancel := cli.APIContext(parent)
	defer cancel()
	body := map[string]any{"title": title, "project_id": projectID}
	if description != "" {
		body["description"] = description
	}
	var issue tuiIssueDetail
	if err := c.PostJSON(ctx, "/api/issues", body, &issue); err != nil {
		return tuiCreateReceipt{err: err}
	}
	if issue.ID == "" || issue.Project != projectID || issue.Workspace != c.WorkspaceID {
		return tuiCreateReceipt{err: errors.New("unexpected issue receipt")}
	}
	return tuiCreateReceipt{id: issue.ID, identifier: cmp.Or(issue.Identifier, shortID(issue.ID)), title: cmp.Or(issue.Title, title)}
}

func (p *tuiNewIssue) finishCreate(result tuiCreateReceipt) bool {
	p.sending = false
	if result.err != nil {
		p.feedback = "Create failed · " + cli.FormatError(result.err, false)
		return false
	}
	return true
}

func (m *tuiModel) newIssueKey(e *tcell.EventKey, height int) tuiAction {
	p := m.newIssue
	if p == nil {
		return tuiNone
	}
	if p.sending {
		return tuiNone
	}
	k, r := e.Key(), e.Rune()
	if p.review {
		switch k {
		case tcell.KeyEscape:
			p.review, p.feedback, p.follow = false, "", true
		case tcell.KeyCtrlY:
			p.feedback, p.sending = "", true
			return tuiCreateIssue
		case tcell.KeyUp, tcell.KeyDown, tcell.KeyPgUp, tcell.KeyPgDn, tcell.KeyHome, tcell.KeyEnd:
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
		return tuiNone
	}
	switch k {
	case tcell.KeyEscape:
		m.newIssue = nil
	case tcell.KeyTab:
		p.field = 1 - p.field
		p.feedback = ""
		if p.field == 0 {
			p.follow, p.offset = false, 0
		} else {
			p.follow = true
		}
	case tcell.KeyEnter:
		if p.field == 0 {
			if strings.TrimSpace(p.title) == "" {
				p.feedback = "Title is required"
				break
			}
			p.field = 1
			p.feedback = ""
			p.follow = true
			break
		}
		p.description += "\n"
		p.feedback = ""
	case tcell.KeyCtrlJ:
		if p.field == 1 {
			p.description += "\n"
			p.feedback = ""
		}
	case tcell.KeyCtrlY:
		if strings.TrimSpace(p.title) == "" {
			p.feedback = "Title is required"
			break
		}
		if len(p.title)+len(p.description) > 64<<10 {
			p.feedback = "Issue text exceeds 64 KiB"
			break
		}
		p.review, p.feedback, p.follow, p.offset = true, "", false, 0
	case tcell.KeyCtrlU:
		if p.field == 0 {
			p.title = ""
		} else {
			p.description = ""
		}
		p.feedback = ""
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		if p.field == 0 && p.title != "" {
			_, size := utf8.DecodeLastRuneInString(p.title)
			p.title = p.title[:len(p.title)-size]
			p.feedback = ""
		} else if p.field == 1 && p.description != "" {
			_, size := utf8.DecodeLastRuneInString(p.description)
			p.description = p.description[:len(p.description)-size]
			p.feedback = ""
		}
	case tcell.KeyRune:
		if p.field == 1 && r == '\n' {
			p.description += "\n"
			p.feedback = ""
		} else if unicode.IsPrint(r) {
			if p.field == 0 {
				p.title += string(r)
			} else {
				p.description += string(r)
			}
			p.feedback = ""
		}
	}
	return tuiNone
}

func (m *tuiModel) drawNewIssue(s tcell.Screen, w, h int) {
	p := m.newIssue
	plain := tcell.StyleDefault
	bold := plain.Bold(true)
	accent := bold.Foreground(tcell.ColorTeal)
	warn := bold.Foreground(tcell.ColorOrange)
	line := func(y int, text string, style tcell.Style) { tuiText(s, 1, y, w-2, text, style) }
	dest := p.project.Title + "  ·  " + shortID(p.project.ID)
	if p.review {
		line(1, "Create issue → "+dest, accent)
		line(2, "Review  ·  destination shown above  ·  nothing created until Ctrl-Y", bold)
		var lines []string
		text := "Project: " + dest + "\nTitle\n" + p.title + "\n\nDescription\n" + cmp.Or(p.description, "(none)")
		for _, raw := range strings.Split(text, "\n") {
			lines = append(lines, tuiWrap(raw, w-2)...)
		}
		tuiDrawScrollBody(s, lines, w, h-5, &p.offset, &p.limit, &p.follow)
		status, style := "Review new issue  ·  Ctrl-Y creates in "+p.project.Title, accent
		switch {
		case p.sending:
			status, style = "Creating issue in "+p.project.Title+"…", bold
		case p.feedback != "":
			status, style = p.feedback, warn
		case m.notice != "":
			status, style = m.notice, bold
		}
		line(h-2, status, style)
		if p.sending {
			line(h-1, "Keys  Creating issue…", bold)
		} else {
			line(h-1, "Keys  "+tuiFitKeys(w-8, "Ctrl-Y create", "Esc edit"), bold)
		}
		return
	}
	line(1, "New issue → "+dest, accent)
	hint := "Title (required)  ·  Enter description  ·  Tab description  ·  Ctrl-Y review  ·  Esc cancel"
	if p.field == 1 {
		hint = "Description (optional)  ·  Enter/Ctrl-J newline  ·  Tab title  ·  Ctrl-Y review  ·  Esc cancel"
	}
	line(2, hint, bold)
	var lines []string
	add := func(text string) {
		for _, raw := range strings.Split(text, "\n") {
			lines = append(lines, tuiWrap(raw, w-2)...)
		}
	}
	if p.field == 0 {
		add("Title (required)  ◂ editing")
		add("  " + p.title + "▏")
	} else {
		add("Title (required)")
		add("  " + p.title)
	}
	add("")
	if p.field == 1 {
		add("Description (optional)  ◂ editing")
		add("  " + p.description + "▏")
	} else {
		add("Description (optional)")
		add("  " + p.description)
	}
	tuiDrawScrollBody(s, lines, w, h-5, &p.offset, &p.limit, &p.follow)
	status, style := "Destination: "+p.project.Title+"  ·  draft stays on errors", accent
	if p.feedback != "" {
		status, style = p.feedback, warn
	}
	line(h-2, status, style)
	line(h-1, "Keys  "+tuiFitKeys(w-8, "Ctrl-Y review", "Esc cancel", "Tab field", "Ctrl-U clear"), bold)
}
