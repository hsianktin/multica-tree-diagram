package agentquota

import "strings"

// Allowance matching for the Project Manager dispatch view (DEMO1-2864).
//
// Quota readings are per subscription account, not per agent: every agent
// whose runtime uses the same provider draws on the same allowance. The
// dispatch view therefore reports each reading once (the shared Response) and
// gives every agent only the list of sources it draws on, each with an
// explicit status. A missing reading is never presented as a full allowance.

// Source status values. Unknown readings stay distinguishable from empty ones.
const (
	AllowanceAvailable    = "available"    // a reading exists and its fetch succeeded
	AllowanceStale        = "stale"        // the last good reading, served after a failed refresh
	AllowanceUnavailable  = "unavailable"  // the source or the account reported an error
	AllowanceMissing      = "missing"      // the source answered but has no account for this provider
	AllowanceUnknown      = "unknown"      // the account was read but no metered window carries a remaining value
	AllowanceUnconfigured = "unconfigured" // this server has no credentials for the source
	AllowanceUnmapped     = "unmapped"     // no known quota source for the runtime provider
)

// AllowanceWindow is one metered window of a reading. Remaining is the
// percent left, null when the source gave none; ResetsAt is null when the
// source reported no reset time.
type AllowanceWindow struct {
	Name      string   `json:"name"`
	Window    string   `json:"window,omitempty"`
	Remaining *float64 `json:"remaining"`
	ResetsAt  *string  `json:"resets_at"`
}

// AllowanceSource is one quota reading an agent draws on.
type AllowanceSource struct {
	// Source is the provider entry in Response.Providers (the bridge or a
	// separately read source such as "antigravity").
	Source string `json:"source"`
	// Account is the subscription provider ("claude", "codex", …); empty
	// for a source that is itself the account.
	Account string `json:"account,omitempty"`
	// Group is an Antigravity model group ("Gemini Models", …). Each group
	// has its own windows, so it is its own source.
	Group  string  `json:"group,omitempty"`
	Status string  `json:"status"`
	Error  string  `json:"error,omitempty"`
	ReadAt *string `json:"read_at"`
	// Tightest is the metered text window with the least left, nil when no
	// such window was read (unknown, not unlimited).
	Tightest *AllowanceWindow `json:"tightest"`
	// Windows lists every window of an Antigravity group as read, so the
	// five-hour and weekly limits stay apart.
	Windows []AllowanceWindow `json:"windows,omitempty"`
	// Incomplete marks a reading that lacks an expected window or value,
	// or carries values from an earlier reading; Error says which.
	Incomplete bool `json:"incomplete,omitempty"`
}

// Key names one reading for sharing purposes.
func (s AllowanceSource) Key() string {
	switch {
	case s.Account != "":
		return s.Source + ":" + s.Account
	case s.Group != "":
		return s.Source + ":" + s.Group
	}
	return s.Source
}

type sourceRef struct{ source, account string }

func (r Response) accountSource() string {
	if r.Source == bridgeSource {
		return bridgeSource
	}
	return "magpie"
}

// runtimeQuotaSources maps an agent runtime provider to the readings it
// consumes. The mapping is by provider only: an agent configured to route
// elsewhere is not visible to the server, so the view labels these as
// inferred from the runtime provider.
func (r Response) runtimeQuotaSources(runtimeProvider string) []sourceRef {
	source := r.accountSource()
	provider := strings.ToLower(strings.TrimSpace(runtimeProvider))
	if account := RuntimeAccountMappings()[provider]; account != "" {
		return []sourceRef{{source, account}}
	}
	switch provider {
	case "claude":
		return []sourceRef{{source, "claude"}}
	case "codex":
		return []sourceRef{{source, "codex"}}
	case "copilot":
		return []sourceRef{{source, "copilot"}}
	case "gemini":
		return []sourceRef{{source, "gemini"}}
	case "opencode":
		return []sourceRef{{source, "opencode-go"}, {source, "opencode-zen-free"}}
	case "antigravity", "agy":
		// Read separately from magpie (DEMO1-2865).
		return []sourceRef{{"antigravity", ""}}
	}
	if source == bridgeSource {
		for _, account := range r.Accounts {
			if account.Provider == provider {
				return []sourceRef{{source, account.Provider}}
			}
		}
	}
	return nil
}

// AllowanceFor resolves the quota readings an agent with the given runtime
// provider draws on. It always returns at least one entry so that an agent
// without any reading shows an explicit status instead of an empty list.
func (r Response) AllowanceFor(runtimeProvider string) []AllowanceSource {
	refs := r.runtimeQuotaSources(runtimeProvider)
	if len(refs) == 0 {
		return []AllowanceSource{{Source: "", Status: AllowanceUnmapped}}
	}
	out := make([]AllowanceSource, 0, len(refs))
	for _, ref := range refs {
		if ref.source == "antigravity" {
			out = append(out, r.resolveAntigravity()...)
			continue
		}
		out = append(out, r.resolveSource(ref))
	}
	return out
}

func (r Response) resolveSource(ref sourceRef) AllowanceSource {
	src := AllowanceSource{Source: ref.source, Account: ref.account}
	pq, ok := r.Providers[ref.source]
	if !ok || !pq.Configured {
		src.Status = AllowanceUnconfigured
		return src
	}
	src.ReadAt = pq.FetchedAt
	if ref.account == "" {
		// A source that is itself the account carries no per-account
		// windows here; report its fetch state only.
		switch {
		case pq.Stale:
			src.Status, src.Error = AllowanceStale, pq.Error
		case pq.Error != "":
			src.Status, src.Error = AllowanceUnavailable, pq.Error
		default:
			src.Status = AllowanceAvailable
		}
		return src
	}

	var acc *Account
	for i := range pq.accounts {
		if pq.accounts[i].Provider == ref.account {
			acc = &pq.accounts[i]
			break
		}
	}
	if acc == nil {
		if pq.Error != "" {
			src.Status, src.Error = AllowanceUnavailable, pq.Error
		} else {
			src.Status = AllowanceMissing
		}
		return src
	}
	if acc.ReadAt != nil {
		src.ReadAt = acc.ReadAt
	}
	src.Tightest = tightestWindow(acc.Windows)
	switch {
	case acc.Error != "":
		src.Status, src.Error = AllowanceUnavailable, acc.Error
	case pq.Error != "":
		// The account source served the previous good reading into a failed refresh.
		src.Status, src.Error = AllowanceStale, pq.Error
	case src.Tightest == nil:
		// An account with no windows, or only null, unlimited, aside or
		// non-text ones, says nothing about what is left: unknown, not
		// available and not exhausted.
		src.Status = AllowanceUnknown
	default:
		src.Status = AllowanceAvailable
	}
	return src
}

// tightestWindow follows the status bar's rule: ignore unlimited, unknown,
// aside and non-text windows and those without a remaining value, then take
// the one with the least left. A real 0 stays a candidate: it is exhausted.
func tightestWindow(windows []Window) *AllowanceWindow {
	var best *Window
	for i := range windows {
		w := &windows[i]
		if w.Unlimited || w.Aside || w.RemainingMissing {
			continue
		}
		if w.Display != nil && strings.EqualFold(strings.TrimSpace(*w.Display), "unknown") {
			continue
		}
		if (w.Text != nil && !*w.Text) || (w.Lane != "" && w.Lane != "text") {
			continue
		}
		if best == nil || w.Remaining < best.Remaining {
			best = w
		}
	}
	if best == nil {
		return nil
	}
	remaining := min(max(best.Remaining, 0), 100)
	return &AllowanceWindow{Name: best.Name, Remaining: &remaining, ResetsAt: best.ResetsAt}
}

// resolveAntigravity gives one source per agy model group. Without groups
// it gives a single source carrying the provider state, so a missing or
// failed reading is still explicit.
//
// Each group keeps its own time and gaps: a group the latest reading left
// out is carried with its earlier values and the time they were read, and
// is stale even when the rest of the reading is current. A group read in
// the latest reading is not made stale by another group's carried values.
func (r Response) resolveAntigravity() []AllowanceSource {
	pq, ok := r.Providers["antigravity"]
	base := AllowanceSource{Source: "antigravity"}
	if !ok || !pq.Configured {
		base.Status = AllowanceUnconfigured
		return []AllowanceSource{base}
	}
	base.ReadAt = pq.FetchedAt
	// When the provider error is only the list of group gaps, the reading
	// itself is current: each group then reports its own gap below.
	readingErr, readingStale := pq.Error, pq.Stale
	if pq.groupGapsOnly {
		readingErr, readingStale = "", false
	}
	status := AllowanceAvailable
	switch {
	case readingStale:
		status = AllowanceStale
	case readingErr != "":
		status = AllowanceUnavailable
	}
	if len(pq.Groups) == 0 {
		if status == AllowanceAvailable {
			status = AllowanceMissing
		}
		base.Status, base.Error = status, pq.Error
		return []AllowanceSource{base}
	}
	out := make([]AllowanceSource, 0, len(pq.Groups))
	for _, g := range pq.Groups {
		src := base
		src.Group, src.Status = g.Name, status
		if g.ReadAt != "" {
			readAt := g.ReadAt
			src.ReadAt = &readAt
		}
		if g.Stale && src.Status == AllowanceAvailable {
			src.Status = AllowanceStale
		}
		errs := []string{}
		if readingErr != "" {
			errs = append(errs, readingErr)
		}
		if gaps := antigravityGaps([]AntigravityGroup{g}); len(gaps) > 0 {
			src.Incomplete = true
			errs = append(errs, gaps...)
		}
		src.Error = strings.Join(errs, "; ")
		src.Windows = make([]AllowanceWindow, 0, len(g.Windows))
		for _, w := range g.Windows {
			aw := AllowanceWindow{Name: w.Name, Window: w.Window, Remaining: w.Remaining, ResetsAt: w.ResetsAt}
			src.Windows = append(src.Windows, aw)
			if aw.Remaining != nil && (src.Tightest == nil || *aw.Remaining < *src.Tightest.Remaining) {
				tight := aw
				src.Tightest = &tight
			}
		}
		if src.Tightest == nil && src.Status == AllowanceAvailable {
			src.Status = AllowanceUnknown
		}
		out = append(out, src)
	}
	return out
}
