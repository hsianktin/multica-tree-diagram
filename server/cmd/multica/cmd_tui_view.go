package main

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
)

const tuiChrome = 8

// tuiListRows is the number of dashboard rows between the header and the
// bottom status bars, including the dedicated quota status line.
func tuiListRows(h int) int { return max(1, h-tuiChrome-1) }

type tuiView struct{ name, label, summary, empty string }

var tuiViews = [tuiPageCount]tuiView{
	tuiAgents:     {"Agents", "Agent", "Task or runtime", "No agents or active tasks"},
	tuiBoard:      {"Issues", "Issue", "Open issues by status", "No open issues"},
	tuiAutopilots: {"Autopilots", "Assignee", "Autopilot", "No autopilots"},
	tuiStats:      {"Stats", "Resource", "Workspace statistics", "No workspace data"},
	tuiCompute:    {"Compute", "Host", "Progress / job / workload / issue", "No compute jobs"},
	tuiInbox:      {"Inbox", "Type", "Incoming agent message", "No inbox messages"},
	tuiTree:       {"Tree", "Relation", "Research question  ·  ● active front", "No research nodes"},
}

// Clip by terminal cells, including wide glyphs. Never interpret control
// characters in server-provided titles or errors as terminal commands.
func tuiText(s tcell.Screen, x, y, width int, text string, style tcell.Style) {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
	end := x + width
	for x < end && text != "" {
		rest, w := s.Put(x, y, text, style)
		if w == 0 {
			break
		}
		if x+w > end || x+w == end && rest != "" {
			s.PutStrStyled(x, y, "…", style)
			if x+1 < end {
				s.PutStrStyled(x+1, y, " ", style)
			}
			break
		}
		x += w
		text = rest
	}
}

func tuiCompactInterval(d time.Duration) string {
	switch {
	case d > 0 && d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d > 0 && d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	case d > 0 && d%time.Second == 0:
		return fmt.Sprintf("%ds", d/time.Second)
	default:
		return d.String()
	}
}

func (m *tuiModel) drawHelp(s tcell.Screen, w, h int, line func(int, string, tcell.Style), bold tcell.Style) {
	lines := []string{
		"Scope: profile / workspace in the top bar; the open project appears when selected",
		"Tab, Shift-Tab, ← → switch views · 1–6 direct (research: 6 Tree, 7 Inbox)",
		"/ find project · Enter open · Esc return to Projects or quit",
		"↑ ↓ j k select · g G first/last · r refresh · q quit",
		"Inbox: Enter opens context · m marks selected read · c comment",
		"Issues: Enter details & discussion · t active run · n new issue (development)",
		"Readers: n page down · N page up · Home top · End follow latest",
		"Details: Tab sections · ↑↓ scroll · c comment · t active run · Esc back",
		"Comment: type · Ctrl-J newline · Ctrl-U clear · Enter review",
		"Review: Ctrl-Y posts/creates · Esc edits · errors keep the draft",
		"New issue: Title Enter→Description · Tab field · Ctrl-Y review · Esc cancel",
		"Tree: ← parent → child ↑↓ siblings · Enter inspect · M Manager · i issue",
		"Manager: type · Enter review · Ctrl-Y send · Esc edit/discard · Ctrl-R refresh",
		"Agents: select running task · Enter attach · w watch read-only",
		"Attach: tmux prefix + d detach · messages /quit or Ctrl-D · watch Ctrl-C",
		"Quota line: selected agent allowance and reset; stale or unknown is marked",
		"Destinations are shown before Ctrl-Y; Esc cancels without writing",
	}
	line(3, "Keyboard help  ·  ? or Esc closes  ·  ↑↓ PgUp/PgDn scroll", bold)
	visible := max(1, h-4)
	offset := min(m.helpOffset, max(0, len(lines)-visible))
	m.helpOffset = offset
	for i := 0; i < visible && offset+i < len(lines); i++ {
		line(4+i, lines[offset+i], tcell.StyleDefault)
	}
}

func (m *tuiModel) draw(s tcell.Screen) {
	w, h := s.Size()
	s.Clear()
	defer s.Show()
	plain := tcell.StyleDefault
	accent := plain.Foreground(tcell.ColorTeal).Bold(true)
	bold := plain.Bold(true)
	selected := plain.Reverse(true).Bold(true)
	warn := plain.Foreground(tcell.ColorOrange).Bold(true)
	line := func(y int, text string, style tcell.Style) { tuiText(s, 1, y, w-2, text, style) }
	if w < 40 || h < tuiChrome+2 {
		if h > 0 {
			tuiText(s, 0, 0, w, "Resize to 40×10  ·  q quit", bold)
		}
		return
	}
	state := "Refreshing..."
	compact := w < 64
	if !m.loading {
		auto := "manual"
		if m.interval > 0 {
			auto = tuiCompactInterval(m.interval)
		}
		state = m.updated.Format("15:04:05") + " " + auto
	} else if compact {
		state = "Refreshing…"
	}
	views := tuiViews
	scoped := m.project.ID != ""
	if scoped {
		views[tuiAgents] = tuiView{"Runs", "Agent", "Active tasks on open issues", "No active runs on open issues"}
		views[tuiStats].summary = "Project statistics"
	} else {
		views[tuiBoard] = tuiView{"Projects", "Project", "Issue activity", "No projects"}
	}
	view := views[m.page]
	order := m.pageOrder()
	// Top status bar: current view, selected profile/workspace/project scope,
	// and refresh state. Compact separators keep narrow terminals readable.
	sep := " · "
	if compact {
		sep = "·"
	}
	scope := m.workspace
	if scoped {
		if compact {
			scope = m.project.Title + sep + m.workspace
		} else {
			scope = m.project.Title + sep + m.project.Mode + sep + m.workspace
		}
	}
	title := "MULTICA" + sep + view.name + sep + scope
	if compact {
		title = view.name + sep + scope
	}
	stateWidth := utf8.RuneCountInString(state)
	tuiText(s, 1, 0, max(1, w-stateWidth-3), title, bold)
	tuiText(s, w-stateWidth-1, 0, stateWidth, state, accent)
	if !m.help && m.panel != nil {
		m.drawPanel(s, w, h)
		return
	}
	if !m.help && m.detail != nil {
		m.drawDetail(s, w, h)
		return
	}
	if !m.help && m.newIssue != nil {
		m.drawNewIssue(s, w, h)
		return
	}
	count := len(order)
	tabWidth := 1
	for _, page := range order {
		tabWidth += len(views[page].name) + 5
	}
	if w >= tabWidth {
		x := 1
		for slot, page := range order {
			style := plain
			if page == m.page {
				style = selected
			}
			tab := fmt.Sprintf(" %d %s ", slot+1, views[page].name)
			tuiText(s, x, 1, len(tab), tab, style)
			x += len(tab) + 1
		}
	} else {
		line(1, fmt.Sprintf("%d / %d   %s    Tab switch", m.pageSlot(m.page)+1, count, view.name), selected)
	}
	if m.searching {
		line(2, "Find project / "+m.query+"▏", accent)
		view.empty = "No matching projects"
	} else {
		line(2, m.overview, accent)
	}
	if m.help {
		m.drawHelp(s, w, h, line, bold)
		return
	}
	p := m.pages[m.page]
	index := m.cursor[m.page]
	statusWidth := min(16, w/4)
	labelWidth := min(22, w/4)
	columns := func(y int, status, label, summary string, style tcell.Style) {
		tuiText(s, 2, y, statusWidth-1, status, style)
		tuiText(s, 2+statusWidth, y, labelWidth-1, label, style)
		tuiText(s, 2+statusWidth+labelWidth, y, w-3-statusWidth-labelWidth, summary, style)
	}
	heading := "Status"
	if m.page == tuiBoard && !scoped {
		heading = "Mode"
		labelWidth = min(34, w/3)
		statusWidth = min(13, w/4)
	} else if m.page == tuiCompute {
		labelWidth = min(14, w/4)
	} else if m.page == tuiBoard {
		labelWidth = min(15, w/4)
	} else if m.page == tuiInbox {
		heading = "Read"
		labelWidth = min(22, w/4)
	}
	if m.page == tuiStats {
		heading = "Count"
	}
	selectedRow := m.selected(m.page)
	quotaText, quotaWarn := m.tuiData.quota.line(selectedRow.agent, w-2)
	if m.page == tuiTree && len(p.rows) > 0 {
		drawTUIGraph(s, p.rows, index, w, h, accent, selected, warn)
	} else {
		columns(3, heading, view.label, view.summary, bold)
		n := tuiListRows(h)
		start := max(0, min(index-n/2, len(p.rows)-n))
		for i := start; i < min(start+n, len(p.rows)); i++ {
			row := p.rows[i]
			style := plain
			y := 4 + i - start
			if i == index {
				style = selected
				line(y, strings.Repeat(" ", w-2), selected)
				s.PutStrStyled(1, y, "›", selected)
			} else {
				switch row.status {
				case "running", "active", "online", "unread":
					style = accent
				case "failed", "offline", "blocked", "unavailable":
					style = warn
				}
			}
			columns(y, row.status, row.label, row.summary, style)
		}
	}
	if quotaText != "" {
		style := plain
		if quotaWarn {
			style = warn
		}
		line(h-5, quotaText, style)
	}
	if len(p.rows) == 0 {
		switch {
		case m.updated.IsZero():
			line(4, "Loading…", plain)
		case p.warning != "":
			line(4, "Request failed  ·  r to retry", warn)
		default:
			line(4, view.empty, plain)
		}
	} else {
		row := p.rows[index]
		line(h-4, fmt.Sprintf("%d/%d  %s  ·  %s  ·  %s", index+1, len(p.rows), row.status, row.label, row.summary), bold)
		line(h-3, row.detail, plain)
	}
	switch {
	case m.notice != "":
		line(h-2, m.notice, bold)
	case p.warning != "":
		line(h-2, p.warning, warn)
	case m.page == tuiBoard && !scoped:
		line(h-2, "/ find project  ·  Enter open", accent)
	case m.page == tuiBoard && scoped && m.project.Mode == "development":
		line(h-2, "Enter details & discussion  ·  n new issue  ·  t active run", accent)
	case m.page == tuiBoard && scoped:
		line(h-2, "Enter details & discussion  ·  t active run", accent)
	case m.page == tuiInbox:
		line(h-2, "Workspace inbox  ·  Enter opens conversation  ·  m marks selected read", accent)
	case m.page == tuiTree:
		line(h-2, "Enter inspect  M Manager  i issue  ↑↓ siblings  ←→ parent/child", accent)
	case scoped && m.page == tuiCompute:
		line(h-2, "Enter go to linked open issue  ·  t active run", accent)
	case m.selected(m.page).task != "":
		line(h-2, "Enter attach  ·  w watch read-only", accent)
	}
	var keys []string
	switch {
	case m.searching:
		keys = []string{"Esc cancel", "↑↓ select", "Enter open", "? help"}
	case m.page == tuiTree:
		keys = []string{"Enter inspect", "M Manager", "i issue", "? help", "q quit", "Esc projects", "r refresh", "Tab view"}
	case m.page == tuiInbox:
		keys = []string{"Enter open", "m read", "q quit", "? help", "Tab view", "r refresh", "↑↓ select"}
	case m.page == tuiBoard && scoped && m.project.Mode == "development":
		keys = []string{"Enter details", "n new issue", "? help", "q quit", "t run", "Esc projects", "r refresh", "Tab view"}
	case m.page == tuiBoard && scoped:
		keys = []string{"Enter details", "? help", "q quit", "t run", "Esc projects", "r refresh", "Tab view"}
	case m.page == tuiBoard && !scoped:
		keys = []string{"/ find", "Enter open", "? help", "q quit", "Tab view", "r refresh", "↑↓ select"}
	case m.selected(m.page).task != "":
		keys = []string{"Enter attach", "w watch", "? help", "q quit", "Esc projects", "r refresh", "Tab view"}
	default:
		keys = []string{"Tab view", "↑↓ select", "? help", "q quit", "Esc projects", "r refresh"}
	}
	line(h-1, "Keys  "+tuiFitKeys(max(1, w-8), keys...), bold)
}
