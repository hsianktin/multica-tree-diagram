package agentquota

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// Antigravity quota (DEMO1-2865).
//
// The agy CLI reads the signed-in account's limits with `agy usage --json`.
// Within each model group (Gemini models; Claude and GPT models) the models
// share a five-hour and a weekly window. Only the daemon on the machine where
// agy is signed in can run it, so the daemon reads it and sends it with its
// compute report; the server keeps it apart from magpie and StepFun under
// providers.antigravity.
//
// Only group and window names, the remaining fraction and the reset time
// are passed on. agy's descriptions and anything else it prints are dropped.

const (
	// AntigravityStaleAfter is how old a successful reading may be before
	// it is reported as stale.
	AntigravityStaleAfter = 10 * time.Minute
	// antigravityReportStaleAfter is how long the reporting daemon may stay
	// silent before its last reading is reported as stale.
	antigravityReportStaleAfter = 2 * time.Minute
	// AntigravityGroupCarryFor is how long a model group that a later
	// reading left out is still shown, marked stale, from its last reading.
	AntigravityGroupCarryFor = 24 * time.Hour
)

// antigravityExpectedWindows are the windows agy reports for every model
// group. A group that lacks one has it marked missing rather than dropped.
var antigravityExpectedWindows = []struct{ key, name string }{
	{"5h", "Five Hour Limit Remaining"},
	{"weekly", "Weekly Limit Remaining"},
}

// AntigravityWindow is one limit of a model group.
type AntigravityWindow struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Window is agy's window key: "5h" or "weekly" today.
	Window string `json:"window"`
	// Remaining is the percent left (0–100), null when agy gave none.
	Remaining *float64 `json:"remaining"`
	// ResetsAt is null when agy reports no reset time for the window.
	ResetsAt *string `json:"resets_at"`
	// Missing marks an expected window that the reading did not report
	// with a value: its remaining percent is unknown, not zero.
	Missing bool `json:"missing,omitempty"`
}

// AntigravityGroup is one set of models sharing a five-hour and a weekly limit.
type AntigravityGroup struct {
	Name    string              `json:"name"`
	Windows []AntigravityWindow `json:"windows"`
	// ReadAt is when this group was last read. It is set on a group that
	// the latest reading left out, which keeps its earlier values.
	ReadAt string `json:"read_at,omitempty"`
	// Stale marks a group carried over from an earlier reading.
	Stale bool `json:"stale,omitempty"`
}

// usable reports whether the group has at least one window with a value.
func (g AntigravityGroup) usable() bool {
	for _, w := range g.Windows {
		if w.Remaining != nil && !w.Missing {
			return true
		}
	}
	return false
}

// missingWindows names the expected windows the group has no value for.
func (g AntigravityGroup) missingWindows() []string {
	var out []string
	for _, w := range g.Windows {
		if w.Missing {
			out = append(out, w.Window)
		}
	}
	return out
}

// AntigravityReading is what the daemon sends. ReadAt is the last successful
// read; Error is set when the latest attempt failed, in which case Groups
// still carry the last successful reading.
type AntigravityReading struct {
	ReadAt string             `json:"read_at,omitempty"`
	Error  string             `json:"error,omitempty"`
	Groups []AntigravityGroup `json:"groups"`
}

type agyUsageOutput struct {
	Status  string `json:"status"`
	Command *struct {
		Name string `json:"name"`
		Data *struct {
			Groups []struct {
				Name    string `json:"name"`
				Buckets []struct {
					ID                string   `json:"id"`
					Name              string   `json:"name"`
					Window            string   `json:"window"`
					RemainingFraction *float64 `json:"remaining_fraction"`
					ResetTime         string   `json:"reset_time"`
				} `json:"buckets"`
			} `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

// ParseAntigravityUsage reads the output of `agy usage --json`.
//
// A reading must carry at least one window with a value; otherwise it is an
// error, so the caller keeps its last good reading instead of publishing an
// empty one as current. Every group agy names is kept, even one with no
// value at all: its expected windows are marked missing, so a sibling
// group's data never hides it. A group that lacks one of the expected
// windows keeps the windows it has and gets the other one marked missing.
func ParseAntigravityUsage(out []byte) ([]AntigravityGroup, error) {
	var payload agyUsageOutput
	if err := json.Unmarshal(out, &payload); err != nil {
		return nil, errors.New("agy usage sent unreadable output")
	}
	if payload.Status != "" && !strings.EqualFold(payload.Status, "SUCCESS") {
		return nil, fmt.Errorf("agy usage reported %s", quotaToken(payload.Status))
	}
	if payload.Command == nil || payload.Command.Data == nil {
		return nil, errors.New("agy usage sent no quota data")
	}
	groups := make([]AntigravityGroup, 0, len(payload.Command.Data.Groups))
	usable := false
	for _, g := range payload.Command.Data.Groups {
		name := sanitizeQuotaText(strings.TrimSpace(g.Name), "")
		if name == "" {
			continue
		}
		group := AntigravityGroup{Name: name, Windows: make([]AntigravityWindow, 0, len(g.Buckets))}
		for _, b := range g.Buckets {
			w := AntigravityWindow{
				ID:     sanitizeQuotaText(strings.TrimSpace(b.ID), ""),
				Name:   sanitizeQuotaText(strings.TrimSpace(b.Name), "window"),
				Window: sanitizeQuotaText(strings.TrimSpace(b.Window), ""),
			}
			if w.Window == "" && w.Name == "" {
				continue
			}
			if f := b.RemainingFraction; f != nil && !math.IsNaN(*f) && *f >= 0 && *f <= 1 {
				pct := math.Round(*f*1000) / 10
				// Dispatch treats exactly zero as exhausted. Keep the original
				// percentage when rounding would erase a positive balance.
				if pct == 0 && *f > 0 {
					pct = *f * 100
				}
				w.Remaining = &pct
			}
			if t, err := time.Parse(time.RFC3339, strings.TrimSpace(b.ResetTime)); err == nil {
				w.ResetsAt = optString(t.UTC().Format(time.RFC3339))
			}
			group.Windows = append(group.Windows, w)
		}
		markMissingWindows(&group)
		groups = append(groups, group)
		usable = usable || group.usable()
	}
	if len(groups) == 0 {
		return nil, errors.New("agy usage reported no model groups")
	}
	if !usable {
		return nil, errors.New("agy usage reported no quota windows")
	}
	return groups, nil
}

// markMissingWindows flags each expected window the group has no value for.
// A bucket that came without a value is flagged in place, keeping its reset
// time; a window agy left out entirely is added as a missing placeholder.
func markMissingWindows(g *AntigravityGroup) {
	for _, want := range antigravityExpectedWindows {
		found := false
		for i := range g.Windows {
			w := &g.Windows[i]
			if w.Window != want.key {
				continue
			}
			found = true
			if w.Remaining == nil {
				w.Missing = true
			}
		}
		if !found {
			g.Windows = append(g.Windows, AntigravityWindow{Name: want.name, Window: want.key, Missing: true})
		}
	}
}

// MergeAntigravityGroups combines a new successful reading with the previous
// one. A group the previous reading had with values is kept, marked stale
// with the time it was last read, for up to AntigravityGroupCarryFor, when
// the new reading leaves it out or names it without any value. Otherwise a
// group named without any value stays in place with its windows missing.
// prevReadAt is when the previous reading was taken.
func MergeAntigravityGroups(groups, prev []AntigravityGroup, prevReadAt string, now time.Time) []AntigravityGroup {
	carried := func(name string) (AntigravityGroup, bool) {
		for _, old := range prev {
			if old.Name != name || !old.usable() {
				continue
			}
			readAt := old.ReadAt
			if readAt == "" {
				readAt = prevReadAt
			}
			t, err := time.Parse(time.RFC3339, readAt)
			if err != nil || now.Sub(t) > AntigravityGroupCarryFor {
				return AntigravityGroup{}, false
			}
			old.ReadAt, old.Stale = readAt, true
			return old, true
		}
		return AntigravityGroup{}, false
	}
	out := make([]AntigravityGroup, 0, len(groups)+len(prev))
	seen := make(map[string]bool, len(groups))
	for _, g := range groups {
		seen[g.Name] = true
		if !g.usable() {
			if old, ok := carried(g.Name); ok {
				g = old
			}
		}
		out = append(out, g)
	}
	for _, old := range prev {
		if seen[old.Name] {
			continue
		}
		seen[old.Name] = true
		if g, ok := carried(old.Name); ok {
			out = append(out, g)
		}
	}
	return out
}

// quotaToken keeps a short status word from agy and nothing else.
func quotaToken(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 32 {
		return "an error"
	}
	for _, r := range s {
		if !(r == '_' || r == '-' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
			return "an error"
		}
	}
	return s
}

// SetAntigravity puts the latest Antigravity reading into resp as its own
// provider. reading is nil when no daemon has reported one; reportedAt is
// when the daemon that sent it last reported.
func SetAntigravity(resp *Response, reading *AntigravityReading, reportedAt, now time.Time) {
	if resp.Providers == nil {
		resp.Providers = map[string]providerQuota{}
	}
	resp.Providers["antigravity"] = antigravityStatus(reading, reportedAt, now)
}

func antigravityStatus(reading *AntigravityReading, reportedAt, now time.Time) providerQuota {
	if reading == nil {
		return providerQuota{}
	}
	out := providerQuota{Configured: true, Error: reading.Error}
	// Apply the parser's rule to whatever a daemon sent: an expected window
	// without a value is missing. Copy, since the stored reading is shared.
	groups := make([]AntigravityGroup, len(reading.Groups))
	usable := false
	for i, g := range reading.Groups {
		g.Windows = append([]AntigravityWindow(nil), g.Windows...)
		markMissingWindows(&g)
		groups[i] = g
		usable = usable || g.usable()
	}
	var readAt time.Time
	if t, err := time.Parse(time.RFC3339, reading.ReadAt); err == nil && usable {
		readAt = t
		out.FetchedAt = optString(t.UTC().Format(time.RFC3339))
		out.Groups = groups
	}
	if out.Groups == nil {
		if out.Error == "" {
			out.Error = "agy usage has not been read yet"
		}
		return out
	}
	switch {
	case now.Sub(reportedAt) > antigravityReportStaleAfter:
		out.Stale = true
		if out.Error == "" {
			out.Error = "the agy host stopped reporting"
		}
	case now.Sub(readAt) > AntigravityStaleAfter:
		out.Stale = true
		if out.Error == "" {
			out.Error = "agy usage has not been refreshed"
		}
	case out.Error != "":
		out.Stale = true
	}
	// A fresh reading can still lack a window or a whole group. Say which,
	// so neither the status bar nor dispatch reads it as complete.
	if gaps := antigravityGaps(out.Groups); len(gaps) > 0 {
		out.Incomplete = true
		for _, g := range out.Groups {
			out.Stale = out.Stale || g.Stale
		}
		if out.Error == "" {
			out.groupGapsOnly = true
			out.Error = strings.Join(gaps, "; ")
		}
	}
	return out
}

func antigravityGaps(groups []AntigravityGroup) []string {
	var gaps []string
	for _, g := range groups {
		if g.Stale {
			gaps = append(gaps, fmt.Sprintf("%s has no value in the latest reading; showing the reading from %s", g.Name, g.ReadAt))
			continue
		}
		if !g.usable() {
			gaps = append(gaps, fmt.Sprintf("%s: no window values reported", g.Name))
			continue
		}
		if missing := g.missingWindows(); len(missing) > 0 {
			gaps = append(gaps, fmt.Sprintf("%s: no %s window reported", g.Name, strings.Join(missing, " or ")))
		}
	}
	return gaps
}

// sanitizeQuotaText keeps provider-facing labels but never an address: a
// label that carries an email is replaced by the provider id.
func sanitizeQuotaText(s, fallback string) string {
	if strings.Contains(s, "@") {
		return fallback
	}
	return s
}
