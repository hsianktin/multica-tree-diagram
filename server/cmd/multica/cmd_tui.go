package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/gdamore/tcell/v2"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/multica-ai/multica/server/internal/cli"
)

var tuiCmd = &cobra.Command{
	Use:   "tui",
	Short: "Browse projects and attach to running tasks",
	Long:  "Open the interactive workspace dashboard in a terminal (use ssh -t over SSH).\nUse / to find a project, Enter to open and Esc to return. Use Tab to switch views, r to refresh, ? for help and q to quit.\nInbox lists incoming agent messages and notifications; Enter opens one in its conversation context (issue discussion or Main Agent thread), and m marks only the selected notification read on the server. The status line shows the selected agent's remaining quota and reset time when available.\nOn Issues press Enter for full details and discussion, c to comment, n to create an issue in a development project, and t for its active run.\nIn Tree use arrows to navigate, Enter to inspect and M to message the Manager.\nOn a running task press Enter to attach or w to watch read-only.",
	Args:  exactArgs(0),
	RunE:  runTUI,
}

func init() {
	tuiCmd.Flags().String("project", "", "Open a project by title, ID or ID prefix")
	tuiCmd.Flags().Duration("refresh", 15*time.Second, "Refresh interval (minimum 1s, 0 disables automatic refresh)")
}

func runTUI(cmd *cobra.Command, _ []string) error {
	interval, _ := cmd.Flags().GetDuration("refresh")
	if interval != 0 && interval < time.Second {
		return errors.New("--refresh must be 0 or at least 1s")
	}
	for _, f := range []*os.File{os.Stdin, os.Stdout} {
		if !term.IsTerminal(int(f.Fd())) {
			return errors.New("multica tui needs an interactive terminal (use ssh -t)")
		}
	}
	if _, err := requireWorkspaceID(cmd); err != nil {
		return err
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	profile := resolveProfile(cmd)
	model := tuiModel{workspace: cmp.Or(profile, "default") + " / " + shortID(client.WorkspaceID), interval: interval, page: tuiBoard}
	if ref, _ := cmd.Flags().GetString("project"); ref != "" {
		ctx, cancel := cli.APIContext(cmd.Context())
		projects, err := tuiProjects(ctx, client)
		cancel()
		if err != nil {
			return err
		}
		project, err := tuiFindProject(projects, ref)
		if err != nil {
			return err
		}
		model.switchProject(project)
	}
	screen, err := tcell.NewScreen()
	if err != nil {
		return fmt.Errorf("open dashboard terminal: %w", err)
	}
	ctx, cancel := signal.NotifyContext(cmd.Context(), syscall.SIGHUP, syscall.SIGTERM)
	defer cancel()
	if err := screen.Init(); err != nil {
		return fmt.Errorf("initialize dashboard terminal: %w", err)
	}
	defer screen.Fini()
	screen.EnablePaste()
	return model.run(ctx, screen, client, func(task string, watch bool) error {
		// A child owns stdin for the entire attach. Its message scanner cannot
		// consume dashboard keys after detach, even if the task ends mid-line.
		child := exec.CommandContext(ctx, exe, tuiAttachArgs(client, profile, task, watch)...)
		child.Stdin, child.Stdout, child.Stderr = os.Stdin, os.Stdout, os.Stderr
		// Ctrl-C belongs to task attach, including read-only message detach.
		interrupts := make(chan os.Signal, 1)
		signal.Notify(interrupts, os.Interrupt)
		defer signal.Stop(interrupts)
		err := child.Run()
		var exit *exec.ExitError
		if watch && errors.As(err, &exit) && !exit.Exited() {
			select {
			case <-interrupts:
				return nil
			default:
			}
		}
		return err
	})
}

func tuiAttachArgs(client *cli.APIClient, profile, task string, watch bool) []string {
	args := []string{"task", "attach", task, "--workspace-id", client.WorkspaceID, "--server-url", client.BaseURL}
	if profile != "" {
		args = append(args, "--profile", profile)
	}
	if watch {
		args = append(args, "--read-only")
	}
	return args
}

type tuiModel struct {
	tuiData
	project       tuiProject
	panel         *tuiPanel
	detail        *tuiDetail
	newIssue      *tuiNewIssue
	searching     bool
	query         string
	projects      []tuiRow
	workspace     string
	interval      time.Duration
	updated       time.Time
	page          int
	cursor        [tuiPageCount]int
	restoreID     [tuiPageCount]string
	help, loading bool
	markingRead   bool
	helpOffset    int
	notice        string
}

// pageOrder maps keyboard tab slots (1..N) to views. The established numbering
// is preserved: workspace and development projects have 1..5 then Inbox (6);
// research projects keep Tree at 6 and append Inbox at 7.
func (m *tuiModel) pageOrder() []int {
	if m.project.Mode == "research" {
		return []int{tuiAgents, tuiBoard, tuiAutopilots, tuiStats, tuiCompute, tuiTree, tuiInbox}
	}
	return []int{tuiAgents, tuiBoard, tuiAutopilots, tuiStats, tuiCompute, tuiInbox}
}

func (m *tuiModel) pageCount() int { return len(m.pageOrder()) }

func (m *tuiModel) pageSlot(page int) int {
	for slot, candidate := range m.pageOrder() {
		if candidate == page {
			return slot
		}
	}
	return 0
}

func (m *tuiModel) switchProject(project tuiProject) {
	// Discard all actionable rows before loading the new scope.
	previous := m.project.ID
	*m = tuiModel{workspace: m.workspace, interval: m.interval, project: project, page: tuiBoard}
	if project.ID == "" {
		m.restoreID[tuiBoard] = previous
	} else if project.Mode == "research" {
		m.page = tuiTree
	}
}

func (m *tuiModel) matches() []tuiRow {
	if m.query == "" {
		return m.projects
	}
	var rows []tuiRow
	query := strings.ToLower(m.query)
	for _, r := range m.projects {
		if strings.Contains(strings.ToLower(r.label), query) || strings.HasPrefix(r.id, query) {
			rows = append(rows, r)
		}
	}
	return rows
}

func (m *tuiModel) selected(page int) tuiRow {
	rows := m.pages[page].rows
	if len(rows) == 0 {
		return tuiRow{}
	}
	return rows[m.cursor[page]]
}

func (m *tuiModel) update(next tuiData) {
	if m.project.ID == "" {
		m.projects = next.pages[tuiBoard].rows
		next.pages[tuiBoard].rows = m.matches()
	}
	for page, p := range next.pages {
		id := cmp.Or(m.restoreID[page], m.selected(page).id)
		i := slices.IndexFunc(p.rows, func(r tuiRow) bool { return r.id == id })
		m.restoreID[page] = ""
		if i < 0 {
			// Remember the ID through a failed refresh without keeping a
			// stale task actionable while its status is unknown.
			if p.warning != "" {
				m.restoreID[page] = id
			}
			i = max(0, min(m.cursor[page], len(p.rows)-1))
		}
		m.cursor[page] = i
	}
	if p := m.detail; p != nil && p.fromInbox && p.inbox.ID != "" {
		for _, item := range next.inbox {
			if item.ID != p.inbox.ID {
				continue
			}
			if item.Read != p.inbox.Read {
				p.inbox.Read = item.Read
				if p.data != nil {
					p.data.reader = tuiReaderCache{}
				}
			}
			break
		}
	}
	m.tuiData = next
	if p := m.panel; p != nil && !p.manager {
		if row := m.selected(tuiTree); row.id == p.node.ID {
			if row.issue != p.node.Issue {
				updated := *p
				updated.data = nil
				m.panel = &updated
				p = m.panel
			}
			p.node = row.graph.node
		}
	}
	m.updated = time.Now()
	m.loading = false
}

type tuiAction int

const (
	tuiNone tuiAction = iota
	tuiQuit
	tuiRefresh
	tuiSwitch
	tuiAttach
	tuiWatch
	tuiSend
	tuiSendComment
	tuiCreateIssue
	tuiMarkRead
)

func (m *tuiModel) key(e *tcell.EventKey, height int) tuiAction {
	r := e.Rune()
	k := e.Key()
	m.notice = ""
	if m.panel != nil && m.panel.manager && k != tcell.KeyCtrlC {
		return m.managerKey(e, height)
	}
	if m.detail != nil && m.detail.capturing() && k != tcell.KeyCtrlC {
		return m.detailKey(e, height)
	}
	if m.newIssue != nil && k != tcell.KeyCtrlC {
		return m.newIssueKey(e, height)
	}
	if m.searching && k != tcell.KeyCtrlC {
		switch {
		case k == tcell.KeyEscape:
			m.searching = false
			m.query = ""
		case k == tcell.KeyBackspace || k == tcell.KeyBackspace2:
			if chars := []rune(m.query); len(chars) > 0 {
				m.query = string(chars[:len(chars)-1])
			}
		case k == tcell.KeyRune && unicode.IsPrint(r):
			m.query += string(r)
		case k == tcell.KeyEnter || k == tcell.KeyUp || k == tcell.KeyDown:
			return m.navigate(e, height)
		default:
			return tuiNone
		}
		m.pages[tuiBoard].rows = m.matches()
		m.cursor[tuiBoard] = 0
		m.restoreID[tuiBoard] = ""
		return tuiNone
	}
	if k == tcell.KeyCtrlC || r == 'q' {
		return tuiQuit
	}
	if r == '?' || m.help && k == tcell.KeyEscape {
		m.help = !m.help
		m.helpOffset = 0
		return tuiNone
	}
	// Editors, search and Manager typing have already handled literal n/N.
	if (m.help || m.detail != nil || m.panel != nil) && k == tcell.KeyRune && (r == 'n' || r == 'N') {
		k = tcell.KeyPgDn
		if r == 'N' {
			k = tcell.KeyPgUp
		}
		e = tcell.NewEventKey(k, 0, 0)
	}
	if m.help {
		step := max(1, height-6)
		switch k {
		case tcell.KeyUp:
			m.helpOffset--
		case tcell.KeyDown:
			m.helpOffset++
		case tcell.KeyPgUp:
			m.helpOffset -= step
		case tcell.KeyPgDn:
			m.helpOffset += step
		case tcell.KeyHome:
			m.helpOffset = 0
		case tcell.KeyEnd:
			m.helpOffset = 1 << 20
		}
		m.helpOffset = max(0, m.helpOffset)
		return tuiNone
	}
	if m.detail != nil {
		return m.detailKey(e, height)
	}
	if m.panel != nil {
		return m.panelKey(e, height)
	}
	return m.navigate(e, height)
}

func (m *tuiModel) navigate(e *tcell.EventKey, height int) tuiAction {
	r, k := e.Rune(), e.Key()
	order := m.pageOrder()
	count := len(order)
	row := m.selected(m.page)
	last := max(0, len(m.pages[m.page].rows)-1)
	index := &m.cursor[m.page]
	before := *index
	switch {
	case k == tcell.KeyEscape && m.project.ID != "":
		m.switchProject(tuiProject{})
		return tuiSwitch
	case k == tcell.KeyEscape && m.page != tuiBoard:
		m.page = tuiBoard
	case k == tcell.KeyEscape:
		return tuiQuit
	case r == '/' && m.project.ID == "":
		m.page = tuiBoard
		m.searching = true
	case r >= '1' && r <= '9' && int(r-'0') <= count:
		m.page = order[int(r-'0')-1]
	case m.page == tuiTree && (k == tcell.KeyLeft || k == tcell.KeyRight || k == tcell.KeyDown || k == tcell.KeyUp):
		if row.graph != nil {
			*index = tuiNeighbor(m.pages[tuiTree].rows, *index, k)
		}
	case r == 'n':
		switch {
		case m.project.ID == "":
			m.notice = "Open a development project to create an issue"
		case m.project.Mode != "development":
			m.notice = "Select a development project to create issues"
		default:
			m.newIssue = &tuiNewIssue{project: m.project}
		}
	case k == tcell.KeyLeft || k == tcell.KeyBacktab || r == 'h':
		m.page = order[(m.pageSlot(m.page)+count-1)%count]
	case k == tcell.KeyRight || k == tcell.KeyTab || r == 'l':
		m.page = order[(m.pageSlot(m.page)+1)%count]
	case k == tcell.KeyUp || r == 'k':
		*index = max(0, *index-1)
	case k == tcell.KeyDown || r == 'j':
		*index = min(last, *index+1)
	case k == tcell.KeyHome || r == 'g':
		*index = 0
	case k == tcell.KeyEnd || r == 'G':
		*index = last
	case k == tcell.KeyPgUp:
		*index = max(0, *index-tuiListRows(height))
	case k == tcell.KeyPgDn:
		*index = min(last, *index+tuiListRows(height))
	case r == 'r':
		return tuiRefresh
	case k == tcell.KeyEnter && m.page == tuiBoard && m.project.ID == "":
		if row.id != "" {
			m.switchProject(tuiProject{ID: row.id, Title: row.label, Mode: row.status})
			return tuiSwitch
		}
	case k == tcell.KeyEnter && m.page == tuiBoard && m.project.ID != "":
		if row.id != "" {
			dest := cmp.Or(row.label, shortID(row.id))
			if row.summary != "" {
				dest += " · " + row.summary
			}
			m.detail = &tuiDetail{issueID: row.id, expectedProject: m.project.ID, fallbackDest: dest}
		}
	case k == tcell.KeyEnter && m.page == tuiInbox:
		m.openInboxMessage(row.id)
	case r == 'm' && m.page == tuiInbox:
		return m.markInboxReadKey()
	case r == 'M' && m.page == tuiTree:
		if row.graph != nil && (m.panel == nil || m.panel.node.ID == row.id) {
			m.panel = &tuiPanel{node: row.graph.node, manager: true, follow: true}
		}
	case k == tcell.KeyEnter && m.page == tuiTree:
		if row.graph != nil {
			m.panel = &tuiPanel{node: row.graph.node}
		}
	case r == 'i' && m.page == tuiTree:
		if !m.selectLinkedIssue(row.issue) {
			m.notice = "No linked open issue"
		}
	case k == tcell.KeyEnter && m.page == tuiCompute && m.project.ID != "":
		if !m.selectLinkedIssue(row.issue) {
			m.notice = "No linked open issue"
		}
	case r == 't' && m.project.ID != "" && (m.page == tuiBoard || m.page == tuiCompute):
		issueID := row.id
		if m.page == tuiCompute {
			issueID = row.issue
		}
		if !m.jumpToTask(issueID) {
			m.notice = "No active run for this issue"
		}
	case k == tcell.KeyEnter || r == 'w':
		if !uuidRegexp.MatchString(m.selected(m.page).task) {
			m.notice = "Select a running task in view 1"
			break
		}
		if r == 'w' {
			return tuiWatch
		}
		return tuiAttach
	}
	if *index != before {
		m.restoreID[m.page] = ""
	}
	return tuiNone
}

func (m *tuiModel) selectLinkedIssue(issueID string) bool {
	if issueID == "" {
		return false
	}
	for i, candidate := range m.pages[tuiBoard].rows {
		if candidate.id == issueID {
			m.page = tuiBoard
			m.cursor[tuiBoard] = i
			m.restoreID[tuiBoard] = ""
			return true
		}
	}
	return false
}

func (m *tuiModel) jumpToTask(issueID string) bool {
	if issueID == "" {
		return false
	}
	for i, candidate := range m.pages[tuiAgents].rows {
		if candidate.task != "" && candidate.issue == issueID {
			m.page = tuiAgents
			m.cursor[tuiAgents] = i
			m.restoreID[tuiAgents] = ""
			return true
		}
	}
	return false
}

func (m *tuiModel) openInboxMessage(id string) {
	for _, item := range m.tuiData.inbox {
		if item.ID != id {
			continue
		}
		fallback := cmp.Or(tuiOneLine(item.Title), "notification "+shortID(item.ID))
		if item.Issue != "" {
			fallback = "issue " + shortID(item.Issue)
		}
		m.detail = &tuiDetail{issueID: item.Issue, fromInbox: true, inbox: item, fallbackDest: fallback}
		return
	}
	m.notice = "Message unavailable · r refresh"
}
func (m *tuiModel) run(ctx context.Context, s tcell.Screen, client *cli.APIClient, attach func(string, bool) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	events := make(chan tcell.Event)
	go s.ChannelEvents(events, ctx.Done())
	var ticks <-chan time.Time
	if m.interval > 0 {
		ticker := time.NewTicker(m.interval)
		defer ticker.Stop()
		ticks = ticker.C
	}
	// Never overlap periodic and manual loads. Discard a pre-attach result
	// before taking a fresh snapshot on return. A refresh requested while a
	// load is running (for example after a successful comment or issue create)
	// runs once the current snapshot completes.
	var result chan tuiData
	var stopLoad context.CancelFunc
	refreshAgain := false
	refresh := func() {
		if m.loading {
			refreshAgain = true
			return
		}
		refreshAgain = false
		m.loading = true
		result = make(chan tuiData, 1)
		var loadCtx context.Context
		loadCtx, stopLoad = context.WithCancel(ctx)
		project := m.project
		go func(out chan tuiData) { out <- loadTUI(loadCtx, client, project) }(result)
	}
	// Keep panel reads independent of the dashboard snapshot. Replacing
	// the channel on close prevents a late reply from crossing conversations.
	var receipt chan tuiReceipt
	var panel *tuiPanel
	var details chan *tuiPanelData
	var stopPanel context.CancelFunc
	readPanel := func() {
		if panel != m.panel {
			if stopPanel != nil {
				stopPanel()
			}
			panel = m.panel
			details = nil
		}
		if panel == nil || details != nil || panel.sending {
			return
		}
		var request context.Context
		request, stopPanel = context.WithCancel(ctx)
		details = make(chan *tuiPanelData, 1)
		project, node := m.project.ID, panel.node
		if panel.manager {
			node = tuiNode{}
		}
		go func(out chan *tuiPanelData) { out <- loadTUIPanel(request, client, project, node) }(details)
	}
	// Detail overlays (issue discussion or an opened inbox message) load
	// independently of the dashboard snapshot and of the tree panel.
	var detailPanel *tuiDetail
	var detailResp chan *tuiDetailData
	var stopDetail context.CancelFunc
	readDetail := func(force bool) {
		if m.detail != detailPanel {
			if stopDetail != nil {
				stopDetail()
			}
			detailPanel = m.detail
			detailResp = nil
		}
		if m.detail == nil || detailResp != nil || m.detail.sending || (!force && m.detail.data != nil) {
			return
		}
		var request context.Context
		request, stopDetail = context.WithCancel(ctx)
		detailResp = make(chan *tuiDetailData, 1)
		p := m.detail
		issueID, inbox, fromInbox, expected := p.issueID, p.inbox, p.fromInbox, p.expectedProject
		go func(out chan *tuiDetailData) {
			out <- loadTUIDetail(request, client, issueID, inbox, fromInbox, expected)
		}(detailResp)
	}
	var commentReceipt chan tuiCommentReceipt
	var issueReceipt chan tuiCreateReceipt
	var readReceipt chan tuiReadReceipt
	pasting := false
	refresh()
	for {
		if panel != m.panel {
			readPanel()
		}
		readDetail(false)
		m.draw(s)
		select {
		case <-ctx.Done():
			return nil
		case <-ticks:
			refresh()
		case data := <-result:
			stopLoad()
			m.update(data)
			readPanel()
			if refreshAgain {
				refreshAgain = false
				refresh()
			}
		case sent := <-receipt:
			receipt = nil
			if panel != nil {
				panel.finishSend(sent)
				readPanel()
			}
		case res := <-readReceipt:
			readReceipt = nil
			m.markingRead = false
			if m.finishMarkRead(res) {
				refresh()
			}
		case res := <-commentReceipt:
			commentReceipt = nil
			if p := m.detail; p != nil {
				if p.finishComment(res) {
					m.notice = "Comment posted to " + p.destination()
					refresh()
				}
			}
		case res := <-issueReceipt:
			issueReceipt = nil
			if p := m.newIssue; p != nil && p.finishCreate(res) {
				m.newIssue = nil
				m.page = tuiBoard
				m.restoreID[tuiBoard] = res.id
				m.notice = "Created " + res.identifier + " · " + res.title
				refresh()
			}
		case d := <-details:
			stopPanel()
			details = nil
			if panel != nil {
				panel.data = d
			}
		case d := <-detailResp:
			stopDetail()
			detailResp = nil
			if m.detail != nil && m.detail == detailPanel {
				m.detail.data = d
			}
		case ev, ok := <-events:
			if !ok {
				return nil
			}
			switch e := ev.(type) {
			case *tcell.EventError:
				return e
			case *tcell.EventResize:
				s.Sync()
			case *tcell.EventPaste:
				pasting = e.Start()
			case *tcell.EventKey:
				width, height := s.Size()
				if pasting {
					textInput := m.searching ||
						(m.panel != nil && m.panel.manager) ||
						(m.detail != nil && m.detail.composing && !m.detail.review) ||
						(m.newIssue != nil && !m.newIssue.review)
					if !textInput {
						continue
					}
					if e.Key() == tcell.KeyEnter || e.Key() == tcell.KeyCtrlJ {
						multiline := (m.newIssue != nil && !m.newIssue.review && m.newIssue.field == 1) ||
							(m.detail != nil && m.detail.composing && !m.detail.review)
						if multiline {
							e = tcell.NewEventKey(tcell.KeyRune, '\n', 0)
						} else {
							e = tcell.NewEventKey(tcell.KeyRune, ' ', 0)
						}
					}
					if e.Key() != tcell.KeyRune {
						continue
					}
				}
				if (m.panel != nil || m.detail != nil || m.newIssue != nil) && (width < 40 || height < tuiChrome+2) && e.Key() != tcell.KeyCtrlC && e.Key() != tcell.KeyEscape {
					continue
				}
				action := m.key(e, height)
				switch action {
				case tuiQuit:
					return nil
				case tuiSwitch:
					stopLoad() // A late response goes to the old buffered channel.
					refreshAgain = false
					refresh()
				case tuiRefresh:
					refresh()
					if m.detail != nil && !m.detail.sending {
						if stopDetail != nil {
							stopDetail()
						}
						detailResp = nil
						readDetail(true)
					}
				case tuiSend:
					stopPanel()
					details = nil
					receipt = make(chan tuiReceipt, 1)
					project, id, body := m.project.ID, panel.messageID, panel.content()
					go func(out chan tuiReceipt) { out <- sendTUIManager(ctx, client, project, id, body) }(receipt)
				case tuiSendComment:
					if stopDetail != nil {
						stopDetail()
					}
					detailResp = nil
					detailPanel = m.detail
					if p := m.detail; p != nil {
						commentReceipt = make(chan tuiCommentReceipt, 1)
						issueID, body := p.issueID, p.draft
						go func(out chan tuiCommentReceipt) { out <- postTUIComment(ctx, client, issueID, body) }(commentReceipt)
					}
				case tuiMarkRead:
					if readReceipt == nil {
						if id := m.readTargetID(); id != "" {
							m.markingRead = true
							m.notice = "Marking read…"
							if p := m.detail; p != nil && p.fromInbox && p.inbox.ID == id {
								p.feedback = ""
							}
							readReceipt = make(chan tuiReadReceipt, 1)
							go func(out chan tuiReadReceipt) { out <- markTUIInboxRead(ctx, client, id) }(readReceipt)
						}
					}
				case tuiCreateIssue:
					if p := m.newIssue; p != nil {
						issueReceipt = make(chan tuiCreateReceipt, 1)
						projectID, title, description := p.project.ID, p.title, p.description
						go func(out chan tuiCreateReceipt) {
							out <- createTUIIssue(ctx, client, projectID, title, description)
						}(issueReceipt)
					}
				case tuiAttach, tuiWatch:
					if width < 40 || height < tuiChrome+2 {
						continue
					}
					stopLoad()
					if err := s.Suspend(); err != nil {
						return fmt.Errorf("release terminal: %w", err)
					}
					err := attach(m.selected(m.page).task, action == tuiWatch)
					if resumeErr := s.Resume(); resumeErr != nil {
						return fmt.Errorf("restore dashboard: %w", resumeErr)
					}
					if err != nil {
						m.notice = "Attach failed: " + err.Error()
					} else {
						m.notice = "Returned from task attach"
					}
					m.loading = false
					refresh()
				}
			}
		}
	}
}
