package service

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// NoticeKind names the event a decision notice reports.
type NoticeKind string

const (
	NoticeReview       NoticeKind = "review"
	NoticeBlocked      NoticeKind = "blocked"
	NoticeDone         NoticeKind = "done"
	NoticeRunEnded     NoticeKind = "run_completed"
	NoticeRunFailed    NoticeKind = "run_failed"
	NoticeChildrenDone NoticeKind = "children_done"
	NoticeStalled      NoticeKind = "stalled"

	// Assignment kinds open a worker's run instead of waking a manager.
	NoticeAssigned    NoticeKind = "assigned"
	NoticeHandoff     NoticeKind = "handoff"
	NoticeReassigned  NoticeKind = "reassigned"
	NoticeReactivated NoticeKind = "reactivated"
)

// NoticeRole is the position the recipient acts from for this notice.
type NoticeRole string

const (
	NoticeRoleMain   NoticeRole = "main-agent"
	NoticeRoleNode   NoticeRole = "node-manager"
	NoticeRoleWorker NoticeRole = "worker"
)

// Notice decisions. A notice takes exactly one.
const (
	DecisionAccept         = "accept"
	DecisionRequestChanges = "request_changes"
	DecisionReassign       = "reassign"
	DecisionEscalate       = "escalate"
	DecisionStop           = "stop"
)

// maxDecisionPacketBytes keeps a whole notice under the 4 KiB excerpt a
// manager claim embeds, so the required response is never the part cut off.
const maxDecisionPacketBytes = 3400

// EscalationContact is an optional server-side override. Never interpolate
// a configured member name or identifier into an agent prompt.
func EscalationContact() string {
	return strings.TrimSpace(os.Getenv("MULTICA_ESCALATION_CONTACT"))
}

// AcceptanceItem is one stated criterion. Checked mirrors the issue's own
// checkbox: it is the author's claim, not verification.
type AcceptanceItem struct {
	Text    string
	Checked bool
}

// NoticeRun is the run evidence a packet cites.
type NoticeRun struct {
	ID, AgentName, Status, FailureReason string
	At                                   time.Time
}

func (r NoticeRun) active() bool {
	switch r.Status {
	case "queued", "dispatched", "running", "waiting_local_directory":
		return true
	}
	return false
}

// DecisionPacket is everything a notice tells its recipient. It is rendered
// from committed rows only, so the same inputs always give the same text.
type DecisionPacket struct {
	NoticeID string
	Kind     NoticeKind
	Role     NoticeRole

	IssueID, IssueRef, Status string
	ParentGoal, IssueGoal     string
	Deliverable               string
	Acceptance                []AcceptanceItem
	Owner                     string
	OwnerIsAgent              bool
	Handoff                   string // who receives the recipient's result

	Runs          []NoticeRun // newest first
	EvidenceID    string      // newest agent or member reply
	EvidenceBy    string
	EvidenceAt    time.Time
	EvidenceText  string // omitted on Research deliveries
	ChildrenDone  int
	ChildrenTotal int
	OpenChildren  []string
	PreviousOwner string
}

var (
	noticeHeading  = regexp.MustCompile(`^\s{0,3}(?:#{1,6}\s+(.+?)\s*#*|\*\*([^*]+)\*\*[:：]?)\s*$`)
	noticeListItem = regexp.MustCompile(`^\s*(?:[-*+]|\d+[.)、])\s+(?:\[([ xX])\]\s+)?(.+)$`)
	inlineCriteria = regexp.MustCompile(`(?i)(?:完成判据|验收标准|acceptance criteria|done when)\s*[:：]\s*(.+)`)
)

func headingIs(heading string, names ...string) bool {
	h := strings.ToLower(strings.Trim(heading, " :："))
	for _, n := range names {
		if h == n || strings.HasPrefix(h, n+" ") || strings.HasPrefix(h, n+"（") || strings.HasPrefix(h, n+"(") {
			return true
		}
	}
	return false
}

// issueSection returns the lines under the first heading that matches a name.
func issueSection(description string, names ...string) []string {
	var out []string
	in, fenced := false, false
	for _, line := range strings.Split(description, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
		}
		if m := noticeHeading.FindStringSubmatch(line); m != nil && !fenced {
			if in {
				break
			}
			in = headingIs(m[1]+m[2], names...)
			continue
		}
		// Issues written as plain text title a section with a bare line.
		if bare := strings.ToLower(strings.TrimRight(strings.TrimSpace(line), ":：")); !in && !fenced && slices.Contains(names, bare) {
			in = true
			continue
		}
		if in {
			out = append(out, line)
		}
	}
	return out
}

func firstProse(lines []string) string {
	for _, line := range lines {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "<!--") || strings.HasPrefix(s, "```") {
			continue
		}
		if m := noticeListItem.FindStringSubmatch(line); m != nil {
			s = m[2]
		}
		return s
	}
	return ""
}

// ParseIssueGoal reads the stated goal, or the first line of prose.
func ParseIssueGoal(description string) string {
	if s := firstProse(issueSection(description, "goal", "goals", "objective", "目标", "问题")); s != "" {
		return s
	}
	return firstProse(strings.Split(description, "\n"))
}

// ParseIssueDeliverable reads the stated deliverable, if any.
func ParseIssueDeliverable(description string) string {
	return firstProse(issueSection(description, "deliverable", "deliverables", "output", "交付物", "交付"))
}

// ParseAcceptance reads the stated criteria. Nothing is invented: an issue
// without criteria returns none, and the packet reports that as missing.
func ParseAcceptance(description string) []AcceptanceItem {
	var items []AcceptanceItem
	lines := issueSection(description, "acceptance", "acceptance criteria", "definition of done", "done when", "done criteria", "plan and acceptance", "验收", "验收标准", "完成判据")
	if len(lines) == 0 && !inlineCriteria.MatchString(description) {
		// A requirements list is the closest thing to criteria that is left.
		lines = issueSection(description, "requirements", "要求")
	}
	for _, line := range lines {
		if m := noticeListItem.FindStringSubmatch(line); m != nil {
			items = append(items, AcceptanceItem{Text: m[2], Checked: strings.EqualFold(m[1], "x")})
		}
	}
	if len(items) == 0 {
		if s := firstProse(lines); s != "" {
			items = append(items, AcceptanceItem{Text: s})
		}
	}
	if len(items) == 0 {
		if m := inlineCriteria.FindStringSubmatch(description); m != nil {
			items = append(items, AcceptanceItem{Text: m[1]})
		}
	}
	return items
}

// noticeText makes stored text safe to quote in a platform comment: one line,
// no live mention links, no HTML comments that could forge a dedupe marker.
func noticeText(s string, maxBytes int) string {
	s = strings.Join(strings.Fields(s), " ")
	s = strings.ReplaceAll(s, "](mention://", "] (mention-stripped://")
	s = strings.ReplaceAll(s, "<!--", "‹!--")
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return strings.TrimSpace(s[:end]) + "…"
}

func (p DecisionPacket) missingEvidence() []string {
	var out []string
	if len(p.Acceptance) == 0 {
		out = append(out, "the issue states no acceptance criteria; name the ones you apply")
	}
	open := 0
	for _, a := range p.Acceptance {
		if !a.Checked {
			open++
		}
	}
	if open > 0 {
		out = append(out, fmt.Sprintf("%d of %d criteria have no recorded confirmation", open, len(p.Acceptance)))
	}
	if p.EvidenceID == "" {
		out = append(out, "no reply records a result")
	}
	completed := false
	for _, r := range p.Runs {
		completed = completed || r.Status == "completed"
	}
	if !completed {
		out = append(out, "no completed run")
	}
	return out
}

// consistency states whether the run result and the issue status agree.
func (p DecisionPacket) consistency() string {
	active := 0
	for _, r := range p.Runs {
		if r.active() {
			active++
		}
	}
	switch p.Kind {
	case NoticeRunEnded:
		return fmt.Sprintf("the run completed but the issue is still `%s`, so they disagree. Either a delivery was not recorded or work remains.", p.Status)
	case NoticeRunFailed:
		return fmt.Sprintf("the run failed and no retry is pending while the issue is `%s`. Work remains.", p.Status)
	case NoticeStalled:
		return fmt.Sprintf("the issue is `%s` with no run making progress. Work remains.", p.Status)
	}
	if active > 0 && (p.Kind == NoticeReview || p.Kind == NoticeDone || p.Kind == NoticeBlocked) {
		return fmt.Sprintf("the issue is `%s` while %d run(s) are still active. Check them before you decide.", p.Status, active)
	}
	return ""
}

func (p DecisionPacket) runLine() string {
	if len(p.Runs) == 0 {
		return "no runs on this issue"
	}
	var active []string
	latest := ""
	for _, r := range p.Runs {
		if r.active() {
			active = append(active, fmt.Sprintf("`%s` %s", r.ID, r.Status))
		} else if latest == "" {
			latest = fmt.Sprintf("latest finished `%s` %s", r.ID, r.Status)
			if r.AgentName != "" {
				latest += " by " + noticeText(r.AgentName, 60)
			}
			if r.FailureReason != "" {
				latest += " (" + noticeText(r.FailureReason, 60) + ")"
			}
			latest += " at " + r.At.UTC().Format(time.RFC3339)
		}
	}
	state := "none queued or running"
	if len(active) > 0 {
		if len(active) > 2 {
			active = append(active[:2], fmt.Sprintf("%d more", len(active)-2))
		}
		state = "active " + strings.Join(active, ", ")
	}
	if latest == "" {
		return state
	}
	return latest + "; " + state
}

// Render writes the packet in full, then narrows quoted text until it fits.
func (p DecisionPacket) Render() string {
	out := ""
	for _, width := range []int{320, 200, 120, 80, 48} {
		out = p.render(width)
		if len(out) <= maxDecisionPacketBytes {
			break
		}
	}
	return out
}

func (p DecisionPacket) render(width int) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	or := func(s, fallback string) string {
		if s = noticeText(s, width); s == "" {
			return fallback
		}
		return s
	}

	line("**Decision packet** · notice `%s` · `%s` · your role: `%s`", p.NoticeID, p.Kind, p.Role)
	line("- Parent goal: %s", or(p.ParentGoal, "none recorded"))
	line("- Issue goal/deliverable: %s", or(p.IssueGoal, "not stated"))
	if p.Deliverable != "" {
		line("- Stated deliverable: %s", noticeText(p.Deliverable, width))
	}
	line("- Current status: `%s`", p.Status)
	line("- Responsible owner: %s", or(p.Owner, "unassigned"))
	if p.PreviousOwner != "" {
		line("- Previous owner: %s", noticeText(p.PreviousOwner, width))
	}
	if p.EvidenceID != "" {
		line("- Recent evidence: reply `%s` by %s at %s", p.EvidenceID, noticeText(p.EvidenceBy, 140), p.EvidenceAt.UTC().Format(time.RFC3339))
		if p.EvidenceText != "" {
			line("  > %s", noticeText(p.EvidenceText, width))
		}
	} else {
		line("- Recent evidence: none recorded in the thread")
	}
	line("- Runs: %s", p.runLine())
	if c := p.consistency(); c != "" {
		line("- Status and run: %s", c)
	}
	if p.ChildrenTotal > 0 {
		s := fmt.Sprintf("- Sub-issues: %d of %d finished", p.ChildrenDone, p.ChildrenTotal)
		if len(p.OpenChildren) > 0 {
			shown := p.OpenChildren
			if len(shown) > 3 {
				shown = shown[:3]
			}
			names := make([]string, len(shown))
			for i, c := range shown {
				names[i] = noticeText(c, width/3)
			}
			s += "; open: " + strings.Join(names, "; ")
		}
		line("%s", s)
	}
	if len(p.Acceptance) == 0 {
		line("- Acceptance matrix: empty")
	} else {
		line("- Acceptance matrix: a mark copies the issue's own checkbox. It is not verification.")
	}
	const maxItems = 6
	for i, a := range p.Acceptance {
		if i == maxItems {
			line("  - %d more in the issue", len(p.Acceptance)-maxItems)
			break
		}
		mark := " "
		if a.Checked {
			mark = "x"
		}
		line("  %d. [%s] %s", i+1, mark, noticeText(a.Text, width*2/3))
	}
	if missing := p.missingEvidence(); len(missing) > 0 {
		line("- Missing evidence: %s", strings.Join(missing, "; "))
	}

	if p.Role == NoticeRoleWorker {
		p.renderWorker(line)
	} else {
		p.renderManager(line)
	}
	line("Context: reply in this issue's existing thread and do not open a second one. Load older discussion only when you need it: `multica issue comment list %s --roots-only --summary --recent 30 --compact --output json`.", p.IssueID)
	return strings.TrimSpace(b.String())
}

func (p DecisionPacket) renderManager(line func(string, ...any)) {
	line("")
	line("**Required response**")
	line("1. Restate the parent goal and this issue's goal. Check each criterion against evidence, and judge whether the result advances the parent goal.")
	line("2. Choose one: `accept`, `request_changes`, `reassign`, `escalate` or `stop`. Then record it, which also restarts the owner when work remains:")
	line("   `multica issue notice decide %s --decision <choice> --rationale \"<criteria and evidence>\" --next-action \"<one action>\" [--to <agent>] [--recover-by 4h]`", p.NoticeID)
	switch p.Kind {
	case NoticeBlocked, NoticeRunFailed, NoticeStalled:
		if p.OwnerIsAgent {
			line("3. Recovery: the owner is an agent, so clear the blocker yourself, resume it with `request_changes`, or `reassign`.")
		} else {
			line("3. Recovery: clear the blocker yourself, or `reassign` to an agent that can.")
		}
		line("   Use `escalate` only when a person must act (approval, credentials, budget, external access). It needs `--human-reason` and `--recover-by`, and notifies the configured contact or issue originator.")
	default:
		line("3. Next action: if work remains, use `request_changes` or `reassign` with the exact task list. `escalate` needs `--human-reason` and `--recover-by`, and notifies the configured contact or issue originator.")
	}
	line("4. Reactivation is done only when the command reports a queued or running task ID. A saved mention is not a run.")
	line("Your result goes to: %s", noticeText(p.Handoff, 120))
}

func (p DecisionPacket) renderWorker(line func(string, ...any)) {
	line("")
	line("**Required response**")
	switch p.Kind {
	case NoticeHandoff:
		line("This work was handed to you with a note. Continue from the evidence above and keep to the note's scope.")
	case NoticeReassigned:
		line("This work was reassigned to you. Check what the previous owner finished before you redo any of it.")
	case NoticeReactivated:
		line("You worked on this issue before. Finish what is still open and leave completed work alone.")
	}
	line("1. Restate the parent goal and this issue's goal, then finish the open criteria.")
	line("2. Report each criterion with its evidence, what is missing, whether the result advances the parent goal, and one next action with its owner.")
	line("3. Set `in_review` when delivered. If blocked, try to recover first, then set `blocked` and name the blocker, who can clear it and by when.")
	line("You may carry out and report this issue. You may not accept your own work or reassign it.")
	line("Your result goes to: %s", noticeText(p.Handoff, 120))
}
