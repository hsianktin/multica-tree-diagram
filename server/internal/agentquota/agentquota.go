package agentquota

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"
)

// Account sources use the same status bar and dispatch model. Operators
// configure the public bridge or the legacy gateway explicitly.
const agentQuotaFetchLimit = 5 * time.Second

type Window struct {
	Name      string  `json:"name"`
	Used      float64 `json:"used"`
	Remaining float64 `json:"remaining"`
	ResetsAt  *string `json:"resets_at"`
	Display   *string `json:"display,omitempty"`
	Unlimited bool    `json:"unlimited,omitempty"`
	Lane      string  `json:"lane,omitempty"`
	Text      *bool   `json:"text,omitempty"`
	Holds     *Holds  `json:"holds,omitempty"`
	HoldsWhy  string  `json:"holds_why,omitempty"`
	// Aside marks a window the account keeps working past once it is used
	// up (on-demand spending, image generation, unlimited lanes): magpie's
	// own alerts and routing ignore it, and so does the status bar's
	// tightest-window rule.
	Aside bool `json:"aside,omitempty"`
	// RemainingMissing is true when magpie sent no remaining value (null or
	// omitted). Remaining is then 0 only because the wire field is a number
	// for installed clients; Display is "unknown", which every status bar
	// already leaves out of the tightest window. A missing reading must never
	// be read as an exhausted one (DEMO1-2864).
	RemainingMissing bool `json:"remaining_missing,omitempty"`
}

// Holds is magpie's ledger of what went through the account in a window.
// Cost is at the effective price of each call's service tier (Fast and
// priority tiers bill above standard); BaseCost is the same calls at the
// standard tier, sent only when the two differ.
type Holds struct {
	Tokens   int64        `json:"tokens"`
	Cost     float64      `json:"cost"`
	BaseCost float64      `json:"base_cost,omitempty"`
	Priced   bool         `json:"priced"`
	Used     float64      `json:"used"`
	Since    string       `json:"since,omitempty"`
	PrevAt   string       `json:"prev_at,omitempty"`
	Routed   *RoutedUsage `json:"routed,omitempty"`
}

type RoutedUsage struct {
	Calls      int64   `json:"calls"`
	Tokens     int64   `json:"tokens"`
	CacheRead  int64   `json:"cache_read"`
	CacheWrite int64   `json:"cache_write"`
	Cost       float64 `json:"cost"`
	BaseCost   float64 `json:"base_cost,omitempty"`
}

type ResetCredits struct {
	Count int           `json:"count"`
	Until string        `json:"until,omitempty"`
	Each  []ResetCredit `json:"each,omitempty"`
}

type ResetCredit struct {
	Until string `json:"until"`
}

type Account struct {
	Provider     string  `json:"provider"`
	Name         string  `json:"name"`
	Kind         string  `json:"kind"`
	Plan         string  `json:"plan,omitempty"`
	Error        string  `json:"error,omitempty"`
	ReadAt       *string `json:"read_at"`
	LastServedAt *string `json:"last_served_at,omitempty"`
	// Last is true on the one account that answered the gateway's latest
	// request, across every provider.
	Last    bool          `json:"last,omitempty"`
	Resets  *ResetCredits `json:"resets,omitempty"`
	Windows []Window      `json:"windows"`
}

type Response struct {
	Configured bool                     `json:"configured"`
	Source     string                   `json:"source"`
	FetchedAt  *string                  `json:"fetched_at"`
	Error      string                   `json:"error,omitempty"`
	Accounts   []Account                `json:"accounts"`
	Providers  map[string]providerQuota `json:"providers"`
}

// UnmarshalJSON keeps a wire response equivalent to the in-process Response.
// Reattach the top-level accounts to the corresponding provider so dispatch
// resolves the same allowances before and after a JSON round trip.
func (r *Response) UnmarshalJSON(data []byte) error {
	type wire Response
	var decoded wire
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*r = Response(decoded)
	if r.Providers == nil && !r.Configured && len(r.Accounts) == 0 && r.Error == "" && r.FetchedAt == nil {
		return nil
	}
	if r.Providers == nil {
		r.Providers = make(map[string]providerQuota)
	}
	source := r.accountSource()
	pq, ok := r.Providers[source]
	if ok || r.Configured || len(r.Accounts) > 0 || r.Error != "" || r.FetchedAt != nil {
		if !ok {
			pq = providerQuota{Configured: r.Configured, FetchedAt: r.FetchedAt, Error: r.Error}
		}
		pq.accounts = r.Accounts
		r.Providers[source] = pq
	}
	// An antigravity reading whose only error is missing windows is still a
	// current reading; the in-process status keeps that distinction in an
	// unexported field. Its wire shape is unambiguous: groups present,
	// incomplete, not stale, yet carrying the gap description as Error.
	if agy, ok := r.Providers["antigravity"]; ok && agy.Incomplete && !agy.Stale && len(agy.Groups) > 0 && agy.Error != "" {
		agy.groupGapsOnly = true
		r.Providers["antigravity"] = agy
	}
	return nil
}

// Wire shape of the gateway payload; only the fields we pass on.
type magpieQuotaWindow struct {
	Name      string       `json:"name"`
	Used      float64      `json:"used"`
	Remaining *float64     `json:"remaining"` // nil: null or omitted, unknown
	ResetsAt  string       `json:"resetsAt"`
	Display   string       `json:"display"`
	Unlimited bool         `json:"unlimited"`
	Lane      string       `json:"lane"`
	Text      *bool        `json:"text"`
	Holds     *magpieHolds `json:"holds"`
	HoldsWhy  string       `json:"holdsWhy"`
	Aside     bool         `json:"aside"`
}

type magpieHolds struct {
	Tokens   int64              `json:"tokens"`
	Cost     float64            `json:"cost"`
	BaseCost float64            `json:"baseCost"`
	Priced   bool               `json:"priced"`
	Used     float64            `json:"used"`
	Since    string             `json:"since"`
	PrevAt   string             `json:"prevAt"`
	Routed   *magpieRoutedUsage `json:"routed"`
}

type magpieRoutedUsage struct {
	Calls      int64   `json:"calls"`
	Tokens     int64   `json:"tokens"`
	CacheRead  int64   `json:"cacheRead"`
	CacheWrite int64   `json:"cacheWrite"`
	Cost       float64 `json:"cost"`
	BaseCost   float64 `json:"baseCost"`
}

type magpieQuotaAccount struct {
	Provider     string `json:"provider"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	Plan         string `json:"plan"`
	Error        string `json:"error"`
	ReadAt       string `json:"readAt"`
	LastServedAt string `json:"lastServedAt"`
	Last         bool   `json:"last"`
	// Credit IDs are upstream identifiers. The UI only needs counts and dates.
	Resets  *ResetCredits       `json:"resets"`
	Windows []magpieQuotaWindow `json:"windows"`
}

// Accounts stay raw until conversion so one account whose shape drifted is
// dropped on its own instead of blanking every other provider's quota.
type magpieQuotaPayload struct {
	Data []json.RawMessage `json:"data"`
}

func optString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// The legacy gateway includes free text and account details. Keep only
// recognized labels and numeric usage displays, as for the public bridge.
func quotaLabel(value string, allowed ...string) string {
	for _, label := range allowed {
		if strings.EqualFold(value, label) {
			return value
		}
	}
	return ""
}

var numericQuota = regexp.MustCompile(`(?i)^(?:unknown|unlimited|[0-9]{1,9}(?:[.][0-9]{1,4})?(?:%| ?/ ?[0-9]{1,9}))$`)

func convertMagpieQuotas(p magpieQuotaPayload) []Account {
	out := make([]Account, 0, len(p.Data))
	for _, raw := range p.Data {
		var a magpieQuotaAccount
		if err := json.Unmarshal(raw, &a); err != nil || a.Provider == "" {
			continue
		}
		id := quotaProvider(a.Provider, len(out))
		if id == "" {
			continue
		}
		acc := Account{
			Provider:     id,
			Name:         quotaLabel(a.Name, id, "Claude Code", "OpenCode Go", "OpenCode Zen Free", "GitHub Copilot"),
			Kind:         quotaLabel(a.Kind, "subscription", "plan"),
			Plan:         quotaLabel(a.Plan, "pro", "max", "plus", "free", "team", "OpenCode Zen Free", "OpenCode Go"),
			ReadAt:       optString(quotaTime(a.ReadAt)),
			LastServedAt: optString(quotaTime(a.LastServedAt)),
			Last:         a.Last,
			Resets:       a.Resets,
			Windows:      make([]Window, 0, len(a.Windows)),
		}
		if acc.Name == "" {
			acc.Name = id
		}
		if a.Error != "" {
			acc.Error = "unavailable"
		}
		if acc.Resets != nil {
			acc.Resets.Until = quotaTime(acc.Resets.Until)
			for i, reset := range acc.Resets.Each {
				acc.Resets.Each[i].Until = quotaTime(reset.Until)
			}
		}
		for i, w := range a.Windows {
			win := Window{
				Name:      windowLabel(w.Name, i),
				Used:      w.Used,
				ResetsAt:  optString(quotaTime(w.ResetsAt)),
				Unlimited: w.Unlimited,
				Lane:      quotaLabel(w.Lane, "images", "other", "text", "chat", "completions"),
				Text:      w.Text,
				Holds:     convertHolds(w.Holds),
				HoldsWhy:  quotaLabel(w.HoldsWhy, "none", "low"),
				Aside:     w.Aside,
			}
			if numericQuota.MatchString(w.Display) {
				win.Display = &w.Display
			}
			if w.Remaining != nil {
				win.Remaining = *w.Remaining
			} else {
				win.RemainingMissing = true
				if win.Display == nil {
					unknown := "unknown"
					win.Display = &unknown
				}
			}
			acc.Windows = append(acc.Windows, win)
		}
		out = append(out, acc)
	}
	return out
}

func convertHolds(h *magpieHolds) *Holds {
	if h == nil {
		return nil
	}
	out := &Holds{
		Tokens: h.Tokens, Cost: h.Cost, BaseCost: h.BaseCost, Priced: h.Priced,
		Used: h.Used, Since: quotaTime(h.Since), PrevAt: quotaTime(h.PrevAt),
	}
	if h.Routed != nil {
		out.Routed = &RoutedUsage{
			Calls: h.Routed.Calls, Tokens: h.Routed.Tokens,
			CacheRead: h.Routed.CacheRead, CacheWrite: h.Routed.CacheWrite,
			Cost: h.Routed.Cost, BaseCost: h.Routed.BaseCost,
		}
	}
	return out
}

func Fetch(ctx context.Context, baseURL, key string) ([]Account, error) {
	var payload magpieQuotaPayload
	if err := readQuotaJSON(ctx, strings.TrimRight(baseURL, "/")+"/v1/magpie/quotas", key, &payload); err != nil {
		return nil, err
	}
	return convertMagpieQuotas(payload), nil
}
