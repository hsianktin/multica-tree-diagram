package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/rivo/uniseg"

	"github.com/multica-ai/multica/server/internal/agentquota"
)

// tuiRuntime carries only the runtime identity needed to map an agent to the
// provider whose allowance it draws on. The TUI never asks a provider directly:
// it reads the same /api/agent-quota response as the web status bar, once per
// dashboard snapshot, and applies the server's own AllowanceFor semantics.
type tuiRuntime struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
}

type tuiAgentInfo struct {
	Name      string
	RuntimeID string
	Provider  string
}

type tuiQuotaState struct {
	loaded     bool
	response   agentquota.Response
	err        error
	agents     map[string]tuiAgentInfo
	agentErr   error
	runtimeErr error
}

// tuiQuotaLine returns the compact quota status line for one agent and whether
// it should be rendered with the warning style. An empty agent or a snapshot
// loaded before quota support produces no line.
func (q tuiQuotaState) line(agentID string, width int) (string, bool) {
	if !q.loaded || agentID == "" {
		return "", false
	}
	info, known := q.agents[agentID]
	name := info.Name
	if name == "" {
		name = shortID(agentID)
	}
	var wide, compact, tight string
	warn := false
	set := func(text string, w bool) {
		wide, compact, tight = text, text, text
		warn = w
	}
	switch {
	case q.err != nil:
		set("unavailable", true)
	case !known && q.agentErr != nil:
		set("unavailable (agents request failed)", true)
	case !known:
		set("unavailable (agent not listed)", true)
	case info.RuntimeID == "":
		set("no runtime", false)
	case q.runtimeErr != nil:
		set("unavailable (runtime lookup failed)", true)
	case info.Provider == "":
		set("unavailable (runtime not listed)", true)
	default:
		sources := q.response.AllowanceFor(info.Provider)
		if len(sources) == 0 {
			set("unknown", false)
			break
		}
		var wideParts, compactParts, tightParts []string
		for _, source := range sources {
			w, sourceWarn := tuiQuotaSourceText(source, false, false)
			c, _ := tuiQuotaSourceText(source, true, false)
			t, _ := tuiQuotaSourceText(source, true, true)
			wideParts = append(wideParts, w)
			compactParts = append(compactParts, c)
			tightParts = append(tightParts, t)
			warn = warn || sourceWarn
		}
		wide = strings.Join(wideParts, "; ")
		compact = strings.Join(compactParts, "; ")
		tight = strings.Join(tightParts, "; ")
	}
	return tuiQuotaLine(name, wide, compact, tight, width, warn)
}

// tuiQuotaLine fits the agent, allowance and reset into the available width:
// wide when it fits, compact with short dates when narrow, then a tighter form
// that keeps the full reset time, shortening only the agent name if a line
// still would not fit.
func tuiQuotaLine(name, wide, compact, tight string, width int, warn bool) (string, bool) {
	join := func(prefix, sep, tail string) string { return prefix + sep + name + sep + tail }
	wideLine := join("Quota", " · ", wide)
	compactLine := join("Quota", "·", compact)
	tightLine := join("Q", "·", tight)
	if width >= 64 && uniseg.StringWidth(wideLine) <= width {
		return wideLine, warn
	}
	if uniseg.StringWidth(compactLine) <= width {
		return compactLine, warn
	}
	if uniseg.StringWidth(tightLine) <= width {
		return tightLine, warn
	}
	avail := width - uniseg.StringWidth("Q·") - uniseg.StringWidth("·") - uniseg.StringWidth(tight)
	if avail >= 2 && uniseg.StringWidth(name) > avail {
		name = tuiTruncateWidth(name, avail)
		tightLine = join("Q", "·", tight)
		if uniseg.StringWidth(tightLine) <= width {
			return tightLine, warn
		}
	}
	return compactLine, warn
}

func tuiTruncateWidth(text string, width int) string {
	if width <= 0 {
		return ""
	}
	if uniseg.StringWidth(text) <= width {
		return text
	}
	if width == 1 {
		return "…"
	}
	var b strings.Builder
	used := 0
	g := uniseg.NewGraphemes(text)
	for g.Next() {
		w := uniseg.StringWidth(g.Str())
		if used+w > width-1 {
			break
		}
		b.WriteString(g.Str())
		used += w
	}
	b.WriteString("…")
	return b.String()
}

func tuiQuotaSourceText(s agentquota.AllowanceSource, compact, tight bool) (string, bool) {
	if s.Status == agentquota.AllowanceUnmapped {
		return "no quota source (unmapped)", true
	}
	label := s.Source
	if s.Account != "" {
		label = s.Account
	} else if s.Group != "" {
		label = s.Source + " " + s.Group
	}
	if label == "" {
		label = "quota"
	}
	if s.Tightest != nil && s.Tightest.Remaining != nil && (s.Status == agentquota.AllowanceAvailable || s.Status == agentquota.AllowanceStale) {
		remaining := *s.Tightest.Remaining
		percent := fmt.Sprintf("%.0f%%", remaining)
		if remaining > 0 && remaining < 1 {
			percent = "<1%"
		}
		window := tuiQuotaWindowLabel(s.Tightest)
		var b strings.Builder
		if s.Status == agentquota.AllowanceStale {
			fmt.Fprintf(&b, "%s stale %s %s", label, window, percent)
		} else {
			fmt.Fprintf(&b, "%s %s %s", label, window, percent)
		}
		if s.Tightest.ResetsAt != nil && strings.TrimSpace(*s.Tightest.ResetsAt) != "" {
			switch {
			case tight:
				b.WriteString("@" + tuiQuotaTime(*s.Tightest.ResetsAt, true))
			case compact:
				b.WriteString(" @ " + tuiQuotaTime(*s.Tightest.ResetsAt, true))
			default:
				b.WriteString(" resets " + tuiQuotaTime(*s.Tightest.ResetsAt, false))
			}
		} else {
			b.WriteString(" reset unknown")
		}
		warn := remaining < 20
		if s.Status == agentquota.AllowanceStale {
			if s.ReadAt != nil && strings.TrimSpace(*s.ReadAt) != "" {
				fmt.Fprintf(&b, " (read %s; current unknown)", tuiQuotaTime(*s.ReadAt, compact))
			} else {
				b.WriteString(" (current unknown)")
			}
			warn = true
		} else if remaining <= 0 {
			b.WriteString(" (exhausted)")
			warn = true
		}
		if s.Incomplete {
			b.WriteString(" (incomplete)")
			warn = true
		}
		return b.String(), warn
	}
	if s.Status == agentquota.AllowanceUnknown || s.Status == agentquota.AllowanceAvailable {
		return label + " unknown (no metered reading)", false
	}
	if s.Status == agentquota.AllowanceStale {
		return label + " stale (current unknown)", true
	}
	return label + " " + s.Status, s.Status == agentquota.AllowanceUnavailable
}

func tuiQuotaWindowLabel(w *agentquota.AllowanceWindow) string {
	switch w.Window {
	case "5h":
		return "5h"
	case "weekly":
		return "7d"
	case "":
		return tuiShortQuotaWindow(w.Name)
	default:
		return w.Window
	}
}

func tuiShortQuotaWindow(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "window"
	}
	fields := strings.Fields(name)
	if len(fields) == 2 {
		if n, err := strconv.Atoi(fields[0]); err == nil {
			switch strings.ToLower(fields[1]) {
			case "hour", "hours", "hr", "hrs":
				return fmt.Sprintf("%dh", n)
			case "day", "days":
				return fmt.Sprintf("%dd", n)
			case "minute", "minutes", "min", "mins":
				return fmt.Sprintf("%dm", n)
			}
		}
	}
	return strings.ReplaceAll(name, " · ", " ")
}

func tuiQuotaTime(ts string, compact bool) string {
	trimmed := strings.TrimSpace(ts)
	if t, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		if compact {
			return t.Format("01-02 15:04")
		}
		return t.Format("2006-01-02 15:04")
	}
	return trimmed
}
