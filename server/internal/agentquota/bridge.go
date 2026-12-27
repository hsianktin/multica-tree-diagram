package agentquota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const bridgeSource = "bridge"

// The public bridge is a small input contract, not a proxy for the API's
// response. Never echo credentials, human account names or upstream messages.
type bridgeAccount struct {
	Provider string         `json:"provider"`
	ReadAt   string         `json:"read_at"`
	Error    string         `json:"error"`
	Windows  []bridgeWindow `json:"windows"`
}

type bridgeWindow struct {
	Name      string   `json:"name"`
	Used      *float64 `json:"used"`
	Remaining *float64 `json:"remaining"`
	ResetsAt  string   `json:"resets_at"`
	Unlimited bool     `json:"unlimited"`
	Aside     bool     `json:"aside"`
	Text      *bool    `json:"text"`
}

var windowPeriod = regexp.MustCompile(`(?i)^(?:[1-9][0-9]{0,2} ?(?:m|h|d|w|minutes?|hours?|days?|weeks?|months?)|hourly|daily|weekly|monthly|yearly|day|week|month|total)$`)

func quotaProvider(raw string, index int) string {
	id := strings.ToLower(strings.TrimSpace(raw))
	switch id {
	case "", "claude", "codex", "copilot", "gemini", "opencode-go", "opencode-zen-free", "hermes", "pi", "openai", "anthropic", "deepseek", "mistral", "ollama":
		return id
	default:
		// A custom adapter might accidentally use an account identifier.
		return fmt.Sprintf("custom-%d", index+1)
	}
}

func windowLabel(raw string, index int) string {
	if windowPeriod.MatchString(raw) {
		return raw
	}
	switch raw {
	case "Image generation", "Other", "Premium requests", "Chat requests", "Completions", "On-demand":
		return raw
	}
	return fmt.Sprintf("Window %d", index+1)
}

func quotaTime(raw string) string {
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func (w bridgeWindow) normalize(i int) Window {
	out := Window{
		Name: windowLabel(w.Name, i), Unlimited: w.Unlimited, Aside: w.Aside, Text: w.Text,
		ResetsAt: optString(quotaTime(w.ResetsAt)),
	}
	switch {
	case w.Used != nil && w.Remaining != nil && (*w.Used < 0 || *w.Used > 100 || math.Abs(*w.Used+*w.Remaining-100) > 1e-6):
		// A contradictory reading is unknown, never exhausted.
	case w.Remaining != nil && *w.Remaining >= 0 && *w.Remaining <= 100:
		out.Remaining, out.Used = *w.Remaining, 100-*w.Remaining
		return out
	case w.Remaining == nil && w.Used != nil && *w.Used >= 0 && *w.Used <= 100:
		out.Used, out.Remaining = *w.Used, 100-*w.Used
		return out
	}
	out.RemainingMissing = true
	out.Display = optString("unknown")
	return out
}

func fetchBridge(ctx context.Context, endpoint, token string) ([]Account, error) {
	var payload struct {
		Accounts []bridgeAccount `json:"accounts"`
	}
	if err := readQuotaJSON(ctx, endpoint, token, &payload); err != nil {
		return nil, err
	}
	if payload.Accounts == nil {
		return nil, errors.New("quota bridge requires an accounts array")
	}
	accounts := make([]Account, 0, len(payload.Accounts))
	for i, raw := range payload.Accounts {
		id := quotaProvider(raw.Provider, i)
		if id == "" {
			return nil, errors.New("quota bridge requires a provider")
		}
		acc := Account{
			Provider: id, Name: id, Kind: "subscription", ReadAt: optString(quotaTime(raw.ReadAt)),
			Windows: make([]Window, 0, len(raw.Windows)),
		}
		if raw.Error != "" {
			acc.Error = "unavailable"
		}
		for j, w := range raw.Windows {
			acc.Windows = append(acc.Windows, w.normalize(j))
		}
		accounts = append(accounts, acc)
	}
	return accounts, nil
}

var quotaClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// Keep both HTTP adapters bounded and return only locally constructed errors.
// A transport error can include the endpoint URL and its query parameters.
func readQuotaJSON(ctx context.Context, endpoint, token string, dst any) error {
	ctx, cancel := context.WithTimeout(ctx, agentQuotaFetchLimit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil || req.URL.User != nil || req.URL.Hostname() == "" ||
		(req.URL.Scheme != "http" && req.URL.Scheme != "https") || req.URL.Fragment != "" {
		return errors.New("invalid quota endpoint")
	}
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := quotaClient.Do(req)
	if err != nil {
		return errors.New("quota service unreachable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("quota service returned %d", resp.StatusCode)
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit || json.Unmarshal(data, dst) != nil {
		return errors.New("quota service sent unreadable data")
	}
	return nil
}
