package util

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// InputSchedule is an explicit suffix on an agent mention, e.g. @Agent #+5h.
// Absolute timestamps include their UTC offset so browser/server zones agree.
type InputSchedule struct {
	AgentID, Token string
	RunAt          time.Time
}

var scheduledMentionRE = regexp.MustCompile(`\[@?[^\n]+?\]\(mention://agent/([0-9a-fA-F-]+)\)[ \t\r\n]+(#[+@][^\s]*|#\d{4}-[^\s]*)`)

// DispatchText excludes code and quotations from dispatch directives. The
// stored Markdown is unchanged; examples must never become agent commands.
func DispatchText(content string) string {
	var lines []string
	fence := ""
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			marker := trimmed[:3]
			if fence == "" {
				fence = marker
			} else if fence == marker {
				fence = ""
			}
			continue
		}
		if fence != "" || strings.HasPrefix(trimmed, ">") {
			continue
		}
		var out strings.Builder
		inline := false
		for _, r := range line {
			if r == '`' {
				inline = !inline
				out.WriteRune(' ')
				continue
			}
			if inline {
				out.WriteRune(' ')
			} else {
				out.WriteRune(r)
			}
		}
		lines = append(lines, out.String())
	}
	return strings.Join(lines, "\n")
}

var inputScheduleTokenRE = regexp.MustCompile(`#[+@][^\s]*|#\d{4}-[^\s]*`)

func ParseInputSchedules(content string, base time.Time) (map[string]InputSchedule, error) {
	clean := DispatchText(content)
	matches := scheduledMentionRE.FindAllStringSubmatch(clean, -1)
	if len(inputScheduleTokenRE.FindAllString(clean, -1)) > len(matches) {
		return nil, fmt.Errorf("put each schedule immediately after an agent mention (for example @Agent #+5h)")
	}
	result := map[string]InputSchedule{}
	for _, match := range matches {
		id := strings.ToLower(match[1])
		token := match[2]
		if _, err := ParseUUID(id); err != nil {
			return nil, fmt.Errorf("invalid scheduled agent mention")
		}
		var at time.Time
		var err error
		if strings.HasPrefix(token, "#+") {
			raw := strings.TrimPrefix(token, "#+")
			var delay time.Duration
			if strings.HasSuffix(raw, "d") {
				delay, err = time.ParseDuration(strings.TrimSuffix(raw, "d") + "h")
				if delay > 365*24*time.Hour/24 {
					err = fmt.Errorf("delay too large")
				}
				delay *= 24
			} else {
				delay, err = time.ParseDuration(raw)
			}
			if err == nil && (delay <= 0 || delay > 365*24*time.Hour) {
				err = fmt.Errorf("delay must be between zero and one year")
			}
			at = base.Add(delay)
		} else {
			at, err = time.Parse(time.RFC3339, strings.TrimPrefix(strings.TrimPrefix(token, "#"), "@"))
		}
		if err != nil {
			return nil, fmt.Errorf("invalid schedule %s: use #+5h or #2026-11-01T09:00:00-08:00", token)
		}
		if previous, ok := result[id]; ok && previous.Token != token {
			return nil, fmt.Errorf("use one schedule per agent")
		}
		result[id] = InputSchedule{AgentID: id, Token: token, RunAt: at.UTC()}
	}
	return result, nil
}

func ValidateInputScheduleTimes(schedules map[string]InputSchedule, now time.Time) error {
	for _, schedule := range schedules {
		if !schedule.RunAt.After(now) {
			return fmt.Errorf("scheduled time must be in the future")
		}
	}
	return nil
}
