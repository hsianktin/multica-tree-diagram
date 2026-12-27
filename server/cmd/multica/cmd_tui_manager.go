package main

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/cli"
)

type tuiReceipt struct {
	delivery string
	err      error
}

func sendTUIManager(parent context.Context, c *cli.APIClient, project, id, content string) tuiReceipt {
	ctx, cancel := cli.APIContext(parent)
	defer cancel()
	// Omitting node_id targets the shared Manager thread. The node is a
	// reference in the text, never the routing destination.
	body := map[string]string{"message_id": id, "content": content}
	var msg struct {
		tuiMessage
		Delivery string `json:"manager_delivery"`
	}
	if err := c.PostJSON(ctx, "/api/projects/"+url.PathEscape(project)+"/steer", body, &msg); err != nil {
		return tuiReceipt{err: err}
	}
	if msg.ID != id || msg.Workspace != c.WorkspaceID || msg.Project != project || msg.Node != "" {
		return tuiReceipt{err: errors.New("unexpected Manager receipt")}
	}
	return tuiReceipt{delivery: msg.Delivery}
}

func (p *tuiPanel) content() string {
	return "[Node " + p.node.ID + "] " + strings.Join(strings.Fields(p.node.Title), " ") + "\n" + p.draft
}

func (p *tuiPanel) finishSend(result tuiReceipt) {
	p.review, p.sending, p.follow = false, false, true
	if result.err != nil {
		p.feedback = "Send unconfirmed · " + cli.FormatError(result.err, false)
		return
	}
	p.draft, p.messageID = "", ""
	switch result.delivery {
	case "queued", "steered":
		p.feedback = "Manager " + result.delivery
	case "unassigned":
		p.feedback = "Saved · no Manager assigned"
	default:
		p.feedback = "Saved · delivery unknown"
	}
}

func (m *tuiModel) managerKey(e *tcell.EventKey, height int) tuiAction {
	p := m.panel
	if p.sending {
		return tuiNone
	}
	k := e.Key()
	switch k {
	case tcell.KeyEscape:
		if p.review {
			p.review = false
			p.follow = true
		} else {
			m.panel = nil
		}
	case tcell.KeyCtrlR:
		return tuiRefresh
	case tcell.KeyUp, tcell.KeyDown, tcell.KeyPgUp, tcell.KeyPgDn, tcell.KeyHome, tcell.KeyEnd:
		p.scroll(k, height)
	case tcell.KeyCtrlY:
		if p.review && m.selected(tuiTree).id == p.node.ID {
			// Retry the same text with the same server idempotency key.
			if p.messageID == "" {
				p.messageID = uuid.NewString()
			}
			p.sending = true
			return tuiSend
		}
	case tcell.KeyEnter:
		if !p.review && strings.TrimSpace(p.draft) != "" {
			if len(p.content()) > 64<<10 {
				p.feedback = "Message exceeds 64 KiB"
				break
			}
			p.review, p.follow, p.offset = true, false, 0
		}
	default:
		if p.review {
			return tuiNone
		}
		before := p.draft
		switch k {
		case tcell.KeyRune:
			if unicode.IsPrint(e.Rune()) {
				p.draft += string(e.Rune())
			}
		case tcell.KeyBackspace, tcell.KeyBackspace2:
			_, size := utf8.DecodeLastRuneInString(p.draft)
			p.draft = p.draft[:len(p.draft)-size]
		case tcell.KeyCtrlU:
			p.draft = ""
		}
		if before != p.draft {
			p.feedback, p.messageID = "", ""
		}
	}
	return tuiNone
}

func (m *tuiModel) drawManager(s tcell.Screen, w, h int) {
	p := m.panel
	bold := tcell.StyleDefault.Bold(true)
	accent := bold.Foreground(tcell.ColorTeal)
	warn := bold.Foreground(tcell.ColorOrange)
	line := func(y int, text string, style tcell.Style) { tuiText(s, 1, y, w-2, text, style) }
	line(1, "To Manager · shared project thread", accent)
	line(2, "May start Manager or steer workers", warn)
	available := m.selected(tuiTree).id == p.node.ID
	if p.review {
		tuiDrawScrollBody(s, tuiWrap(p.content(), w-2), w, h-5, &p.offset, &p.limit, &p.follow)
		line(h-2, "Review message  ·  ↑↓ scroll", accent)
		switch {
		case p.sending:
			line(h-1, "Sending…", bold)
		case !available:
			line(h-1, "Node unavailable · Esc edit", warn)
		default:
			line(h-1, "Ctrl-Y send   Esc edit", bold)
		}
		return
	}
	history := []tuiReadLine{{text: "Loading…"}}
	// Typing into the draft should not reflow an entire project history.
	if d := p.data; d != nil {
		if d.reader.width != w || d.reader.sections != nil {
			d.reader.sections = nil
			d.reader.lines = tuiReadLines(d.conversation, w-2)
			d.reader.width = w
		}
		history = d.reader.lines
	}
	draft := tuiWrap("> "+p.draft+"▏", w-2)
	count := min(len(draft), max(1, (h-7)/2))
	tuiDrawReader(s, history, w, h-6-count, &p.offset, &p.limit, p.follow)
	line(h-3-count, "Node "+shortID(p.node.ID)+" · "+p.node.Title, accent)
	for i, text := range draft[len(draft)-count:] {
		line(h-2-count+i, text, bold)
	}
	switch {
	case !available:
		line(h-2, "Node unavailable · Ctrl-R refresh", warn)
	case p.feedback != "":
		line(h-2, p.feedback, bold)
	default:
		line(h-2, "↑↓ history  Ctrl-R refresh  Ctrl-U clear", accent)
	}
	line(h-1, "Enter review  Esc discard & exit", bold)
}
