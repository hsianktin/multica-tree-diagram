package agentquota

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestFetchMagpieQuotasDropsIdentity(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/v1/magpie/quotas" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"object":"list","data":[
			{"provider":"claude","name":"Claude Code","kind":"subscription","plan":"pro","user":"someone@example.com",
			 "readAt":"2026-11-10T23:16:07-08:00",
			 "windows":[{"name":"5 hours","used":66,"remaining":34,"resetsAt":"2026-11-11T00:39:00-08:00"}]},
			{"provider":"private","name":"me@example.com","kind":"private","error":"private","readAt":"private",
			 "resets":{"until":"private","each":[{"until":"private"}]},
			 "windows":[{"name":"private","lane":"private","display":"private","holds":{"since":"private"}}]}
		]}`))
	}))
	defer srv.Close()

	accounts, err := Fetch(context.Background(), srv.URL+"/", "k-123")
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer k-123" {
		t.Fatalf("auth header = %q", gotAuth)
	}
	raw, _ := json.Marshal(accounts)
	if strings.Contains(string(raw), "@") || strings.Contains(string(raw), "private") {
		t.Fatalf("identity leaked: %s", raw)
	}
	if len(accounts) != 2 || accounts[0].Windows[0].Remaining != 34 || *accounts[0].Windows[0].ResetsAt == "" {
		t.Fatalf("unexpected accounts: %s", raw)
	}
	if accounts[1].Name != "custom-2" || accounts[1].Error != "unavailable" {
		t.Fatalf("unexpected second account: %+v", accounts[1])
	}
}

func TestFetchMagpieQuotasReportsStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	if _, err := Fetch(context.Background(), srv.URL, ""); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("err = %v", err)
	}
}

func TestFetchMagpieQuotasResetCreditsAndHolds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{
			"provider":"codex","name":"Codex","kind":"subscription","user":"someone@example.com",
			"lastServedAt":"2026-11-17T09:00:00Z",
			"resets":{"count":2,"until":"2026-11-30T00:00:00Z","each":[
				{"until":"2026-11-30T00:00:00Z","id":"private-credit-id"},
				{"until":"2026-12-01T00:00:00Z","id":"private-credit-id-2"}]},
			"windows":[
				{"name":"5 hours","holds":{"tokens":1240,"cost":0.012,"priced":true,"used":2.5,
					"since":"2026-11-17T08:00:00Z","prevAt":"2026-11-17T08:30:00Z",
					"routed":{"calls":3,"tokens":1200,"cacheRead":420,"cacheWrite":60,"cost":0.011}}},
				{"name":"Image generation","lane":"images","text":true,"display":"Unknown","holdsWhy":"none"},
				{"name":"Other","lane":"other","text":false}]
		}]}`))
	}))
	defer srv.Close()

	accounts, err := Fetch(context.Background(), srv.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(accounts)
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`[{
		"provider":"codex","name":"Codex","kind":"subscription","read_at":null,
		"last_served_at":"2026-11-17T09:00:00Z",
		"resets":{"count":2,"until":"2026-11-30T00:00:00Z","each":[
			{"until":"2026-11-30T00:00:00Z"},{"until":"2026-12-01T00:00:00Z"}]},
		"windows":[
			{"name":"5 hours","used":0,"remaining":0,"resets_at":null,
				"display":"unknown","remaining_missing":true,
				"holds":{"tokens":1240,"cost":0.012,"priced":true,"used":2.5,
					"since":"2026-11-17T08:00:00Z","prev_at":"2026-11-17T08:30:00Z",
					"routed":{"calls":3,"tokens":1200,"cache_read":420,"cache_write":60,"cost":0.011}}},
			{"name":"Image generation","used":0,"remaining":0,"resets_at":null,"lane":"images","text":true,
				"display":"Unknown","holds_why":"none","remaining_missing":true},
			{"name":"Other","used":0,"remaining":0,"resets_at":null,"lane":"other","text":false,
				"display":"unknown","remaining_missing":true}]
	}]`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected API shape: %s", raw)
	}
}

func serveQuotaBody(t *testing.T, body []byte) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// Synthetic subscriptions cover missing windows, plans, credits and costs.
func TestFetchGatewaySubscriptions(t *testing.T) {
	body, err := os.ReadFile("testdata/subscriptions.json")
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := Fetch(context.Background(), serveQuotaBody(t, body), "")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(accounts)
	for _, leak := range []string{"@", "user", "RateLimitResetCredit", "gh-login", "API key"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("%q leaked: %s", leak, raw)
		}
	}
	byProvider := map[string]Account{}
	var providers []string
	for _, a := range accounts {
		byProvider[a.Provider] = a
		providers = append(providers, a.Provider)
	}
	if want := []string{"claude", "codex", "copilot", "gemini", "opencode-zen-free", "opencode-go"}; !reflect.DeepEqual(providers, want) {
		t.Fatalf("providers = %v, want %v", providers, want)
	}

	codex := byProvider["codex"]
	if !codex.Last || byProvider["claude"].Last || byProvider["opencode-go"].Last {
		t.Fatalf("last should be set on codex alone: %s", raw)
	}
	week, img := codex.Windows[0], codex.Windows[1]
	if week.Aside || week.Holds == nil || week.Holds.BaseCost != 4 || week.Holds.BaseCost >= week.Holds.Cost {
		t.Fatalf("codex week holds: %+v", week.Holds)
	}
	if r := week.Holds.Routed; r == nil || r.BaseCost != 2 || r.BaseCost >= r.Cost || r.CacheWrite != 0 {
		t.Fatalf("codex routed: %+v", r)
	}
	if !img.Aside || img.Lane != "images" || img.Display == nil || *img.Display != "Unknown" {
		t.Fatalf("codex image window: %+v", img)
	}
	if codex.Resets == nil || codex.Resets.Count != 2 || len(codex.Resets.Each) != 2 {
		t.Fatalf("codex resets: %+v", codex.Resets)
	}

	copilot := byProvider["copilot"]
	if len(copilot.Windows) != 3 || copilot.Windows[0].Aside || !copilot.Windows[1].Aside ||
		!copilot.Windows[1].Unlimited || *copilot.Windows[0].Display != "0 / 1500" {
		t.Fatalf("copilot windows: %s", raw)
	}
	if h := copilot.Windows[0].Holds; h == nil || h.BaseCost != 0 || h.PrevAt == "" {
		t.Fatalf("copilot holds: %+v", h)
	}

	claude := byProvider["claude"]
	if claude.Windows[0].HoldsWhy != "low" || claude.Windows[0].Holds != nil || claude.Windows[0].ResetsAt != nil {
		t.Fatalf("claude 5h window: %+v", claude.Windows[0])
	}

	gemini := byProvider["gemini"]
	if gemini.Error == "" || len(gemini.Windows) != 0 || gemini.Windows == nil || gemini.ReadAt != nil {
		t.Fatalf("gemini: %+v", gemini)
	}
	zen := byProvider["opencode-zen-free"]
	if zen.Error != "" || zen.Windows == nil || len(zen.Windows) != 0 || zen.Plan != "OpenCode Zen Free" {
		t.Fatalf("opencode-zen-free: %+v", zen)
	}
	goPlan := byProvider["opencode-go"]
	if goPlan.Kind != "plan" || len(goPlan.Windows) != 3 || goPlan.Windows[2].Name != "Month" || goPlan.Windows[2].Remaining != 75 {
		t.Fatalf("opencode-go: %+v", goPlan)
	}

	// New fields are omitted, not zero-filled, where magpie does not send them.
	var wire []map[string]any
	_ = json.Unmarshal(raw, &wire)
	if _, ok := wire[0]["last"]; ok {
		t.Fatalf("last should be omitted when false: %v", wire[0])
	}
	if _, ok := wire[0]["windows"].([]any)[1].(map[string]any)["aside"]; ok {
		t.Fatalf("aside should be omitted when false")
	}
}

func TestFetchMagpieQuotasMalformed(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"not json", `<html>502 Bad Gateway</html>`},
		{"data is not a list", `{"data":{"provider":"codex"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Fetch(context.Background(), serveQuotaBody(t, []byte(tc.body)), "")
			if err == nil || !strings.Contains(err.Error(), "unreadable") {
				t.Fatalf("err = %v", err)
			}
		})
	}

	t.Run("one drifted account is dropped, the rest kept", func(t *testing.T) {
		accounts, err := Fetch(context.Background(), serveQuotaBody(t, []byte(`{"data":[
			{"provider":"claude","name":"Claude Code","kind":"subscription","windows":[{"name":"5 hours","used":"lots"}]},
			{"provider":"codex","name":"Codex","kind":"subscription","last":"yes","windows":[]},
			{"name":"no provider","windows":[]},
			"not an object",
			{"provider":"opencode-go","name":"OpenCode Go","kind":"plan","windows":[{"name":"Month","used":36,"remaining":64,"aside":false}]}
		]}`)), "")
		if err != nil {
			t.Fatal(err)
		}
		if len(accounts) != 1 || accounts[0].Provider != "opencode-go" || accounts[0].Windows[0].Remaining != 64 {
			t.Fatalf("accounts = %+v", accounts)
		}
	})

	t.Run("no data", func(t *testing.T) {
		accounts, err := Fetch(context.Background(), serveQuotaBody(t, []byte(`{"object":"list"}`)), "")
		if err != nil || accounts == nil || len(accounts) != 0 {
			t.Fatalf("accounts = %#v, err = %v", accounts, err)
		}
	})
}

func TestLoadAgentQuotaCachesAndKeepsLastGood(t *testing.T) {
	var cache agentQuotaCache
	calls := 0
	good := func(context.Context) (providerQuota, error) {
		calls++
		return providerQuota{accounts: []Account{{Provider: "codex", Windows: []Window{}}}}, nil
	}
	bad := func(context.Context) (providerQuota, error) {
		calls++
		return providerQuota{}, errors.New("magpie gateway unreachable")
	}
	t0 := time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC)

	if r := cache.load(context.Background(), t0, "magpie", "example", "", good); r.Error != "" || len(r.accounts) != 1 {
		t.Fatalf("first: %+v", r)
	}
	cache.load(context.Background(), t0.Add(30*time.Second), "magpie", "example", "", good)
	if calls != 1 {
		t.Fatalf("cache miss inside TTL, calls=%d", calls)
	}
	r := cache.load(context.Background(), t0.Add(2*time.Minute), "magpie", "example", "", bad)
	if calls != 2 || r.Error == "" || len(r.accounts) != 1 || r.FetchedAt == nil {
		t.Fatalf("stale fallback: calls=%d %+v", calls, r)
	}
}
