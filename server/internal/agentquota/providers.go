package agentquota

import (
	"context"
	"crypto/sha256"
	"sync"
	"time"
)

const (
	agentQuotaCacheTTL = 60 * time.Second
	agentQuotaErrorTTL = 15 * time.Second
)

type providerQuota struct {
	Configured bool       `json:"configured"`
	FetchedAt  *string    `json:"fetched_at"`
	Error      string     `json:"error,omitempty"`
	Stale      bool       `json:"stale,omitempty"`
	Usage      *costQuota `json:"usage,omitempty"`
	// Groups carries the Antigravity model groups (DEMO1-2865).
	Groups []AntigravityGroup `json:"groups,omitempty"`
	// Incomplete marks an Antigravity reading that lacks an expected window
	// or a model group; Error then names what is missing.
	Incomplete bool `json:"incomplete,omitempty"`

	// groupGapsOnly distinguishes a current Antigravity reading with
	// per-group gaps from a failure that affects the entire reading.
	groupGapsOnly bool

	// Accounts stay in the original top-level response.
	accounts []Account
}

type agentQuotaCache struct {
	mu      sync.Mutex
	key     [sha256.Size]byte
	value   *providerQuota
	expires time.Time
}

type quotaProviders struct {
	accounts, stepFun agentQuotaCache
}

var quotas quotaProviders

// Config controls server-wide quota sources. An explicit bridge supersedes
// the legacy account gateway, including while the bridge is unavailable.
type Config struct {
	BridgeURL, BridgeToken string
	GatewayURL, GatewayKey string
	StepFunKey             string
}

func Load(ctx context.Context, now time.Time, cfg Config) Response {
	return quotas.load(ctx, now, cfg, stepFunCostURL)
}

func (q *quotaProviders) load(ctx context.Context, now time.Time, cfg Config, stepFunURL string) Response {
	source, endpoint, key, fetch := "magpie", cfg.GatewayURL, cfg.GatewayKey, Fetch
	if cfg.BridgeURL != "" {
		source, endpoint, key, fetch = bridgeSource, cfg.BridgeURL, cfg.BridgeToken, fetchBridge
	}
	var accounts, step providerQuota
	var wg sync.WaitGroup
	if endpoint != "" {
		wg.Go(func() {
			accounts = q.accounts.load(ctx, now, source, endpoint, key, func(ctx context.Context) (providerQuota, error) {
				rows, err := fetch(ctx, endpoint, key)
				return providerQuota{accounts: rows}, err
			})
		})
	}
	if cfg.StepFunKey != "" {
		wg.Go(func() {
			step = q.stepFun.load(ctx, now, "stepfun", stepFunURL, cfg.StepFunKey, func(ctx context.Context) (providerQuota, error) {
				usage, err := fetchStepFun(ctx, stepFunURL, cfg.StepFunKey)
				return providerQuota{Usage: usage}, err
			})
		})
	}
	wg.Wait()

	resp := Response{
		Configured: accounts.Configured,
		FetchedAt:  accounts.FetchedAt,
		Error:      accounts.Error,
		Accounts:   accounts.accounts,
		Providers:  map[string]providerQuota{source: accounts, "stepfun": step},
	}
	if accounts.Configured {
		resp.Source = source
	}
	if resp.Accounts == nil {
		resp.Accounts = []Account{}
	}
	return resp
}

// Cache errors briefly. The account source carries the previous good reading into the
// first failed refresh. StepFun keeps serving that reading until a refresh succeeds.
func (c *agentQuotaCache) load(ctx context.Context, now time.Time, source, endpoint, token string, fetch func(context.Context) (providerQuota, error)) providerQuota {
	c.mu.Lock()
	defer c.mu.Unlock()
	// A URL or credential change must never inherit data from the old source,
	// including during an error. Keep one bounded cache entry per reader.
	key := sha256.Sum256([]byte(source + "\x00" + endpoint + "\x00" + token))
	if c.key != key {
		c.key, c.value = key, nil
	}
	if c.value != nil && now.Before(c.expires) {
		return *c.value
	}
	resp, err := fetch(ctx)
	ttl := agentQuotaCacheTTL
	if err != nil {
		if c.value != nil && (c.value.Error == "" || (source == "stepfun" && c.value.Stale)) {
			resp = *c.value
			resp.Stale = true
		}
		resp.Error = err.Error()
		ttl = agentQuotaErrorTTL
	} else {
		resp.FetchedAt = optString(now.UTC().Format(time.RFC3339))
	}
	resp.Configured = true
	c.value = &resp
	c.expires = now.Add(ttl)
	return resp
}
