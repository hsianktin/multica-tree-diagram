package agentquota

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLoadQuotaProviders(t *testing.T) {
	const magpieBody = `{"data":[{"provider":"codex","name":"Codex","kind":"subscription","windows":[{"name":"5 hours","used":66,"remaining":34}]}]}`
	magpieURL := serveQuotaBody(t, []byte(magpieBody))
	for _, tc := range []struct {
		name, body, key string
		status          int
		hang            bool
		wantError       string
	}{
		{name: "metered", key: "test-key", body: `{"data":{"usage_summary":{"total":5000,"used":0.0016,"cost_currency":"CNY","period_key":"total","unlimited":false,"total_calls":6,"success_calls":5,"failed_calls":1}}}`},
		{name: "unlimited", key: "test-key", body: `{"data":{"usage_summary":{"unlimited":true,"used":0,"cost_currency":"CNY","period_key":"total","total_calls":0}}}`},
		{name: "missing allowance", key: "test-key", body: `{"data":{"usage_summary":{"used":0,"unlimited":false}}}`},
		{name: "timeout", key: "test-key", hang: true, wantError: "timed out"},
		{name: "http error", key: "test-key", status: http.StatusBadGateway, wantError: "502"},
		{name: "missing key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stepFunStarted := make(chan struct{}, 1)
			stepFun := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				stepFunStarted <- struct{}{}
				if r.Method != http.MethodGet || r.URL.Path != "/desk/v2/open/cost" ||
					r.Header.Get("Authorization") != "Bearer test-key" {
					t.Error("wrong StepFun method, path or authorization")
				}
				if tc.hang {
					<-r.Context().Done()
					return
				}
				if tc.status != 0 {
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte("upstream details must not reach the client"))
					return
				}
				_, _ = w.Write([]byte(tc.body))
			}))
			defer stepFun.Close()

			var providers quotaProviders
			now := time.Now()
			got := providers.load(context.Background(), now, Config{GatewayURL: magpieURL, StepFunKey: tc.key}, stepFun.URL+"/desk/v2/open/cost")
			if !got.Configured || got.Source != "magpie" || got.Error != "" ||
				len(got.Accounts) != 1 || got.Accounts[0].Windows[0].Remaining != 34 {
				t.Fatalf("magpie result = %+v", got)
			}

			step := got.Providers["stepfun"]
			select {
			case <-stepFunStarted:
				if tc.key == "" {
					t.Fatal("StepFun was called without a key")
				}
			default:
				if tc.key != "" {
					t.Fatal("StepFun was not called")
				}
			}
			if step.Configured != (tc.key != "") {
				t.Fatalf("StepFun configuration = %+v", step)
			}
			if tc.wantError != "" {
				if step.Usage != nil || !strings.Contains(step.Error, tc.wantError) ||
					strings.Contains(step.Error, "upstream details") || strings.Contains(step.Error, tc.key) {
					t.Fatalf("StepFun failure = %+v", step)
				}
				// A failed StepFun refresh must not expire the successful magpie result.
				if !now.Add(agentQuotaCacheTTL).Equal(providers.accounts.expires) ||
					!now.Add(agentQuotaErrorTTL).Equal(providers.stepFun.expires) {
					t.Fatal("provider cache expiries are incorrect")
				}
				return
			}
			if step.Error != "" {
				t.Fatal(step.Error)
			}
			switch tc.name {
			case "metered":
				u := step.Usage
				if u == nil || u.Total == nil || *u.Total != 5000 || u.Remaining == nil ||
					*u.Remaining != 4999.9984 || u.Currency != "CNY" || u.Period != "total" ||
					u.TotalCalls == nil || *u.TotalCalls != 6 || u.SuccessCalls == nil ||
					*u.SuccessCalls != 5 || u.FailedCalls == nil || *u.FailedCalls != 1 {
					t.Fatalf("StepFun usage = %+v", u)
				}
			case "unlimited":
				if step.Usage == nil || !step.Usage.Unlimited || step.Usage.Total != nil ||
					step.Usage.Remaining != nil || step.Usage.TotalCalls == nil || *step.Usage.TotalCalls != 0 {
					t.Fatalf("StepFun unlimited = %+v", step)
				}
				raw, err := json.Marshal(step.Usage)
				if err != nil || strings.Contains(string(raw), `"total":`) ||
					strings.Contains(string(raw), `"remaining":`) {
					t.Fatalf("unlimited JSON = %s, err = %v", raw, err)
				}
			case "missing allowance":
				if step.Usage == nil || step.Usage.Remaining != nil || step.Usage.Total != nil {
					t.Fatalf("missing StepFun allowance = %+v", step)
				}
			case "missing key":
				if step.Usage != nil || step.FetchedAt != nil {
					t.Fatalf("unconfigured StepFun = %+v", step)
				}
			}
		})
	}
}

func TestLoadQuotaProvidersStartsStepFunAlongsideMagpie(t *testing.T) {
	stepFunStarted := make(chan struct{})
	magpie := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-stepFunStarted:
			_, _ = w.Write([]byte(`{"data":[]}`))
		case <-r.Context().Done():
		}
	}))
	defer magpie.Close()
	stepFun := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(stepFunStarted)
		_, _ = w.Write([]byte(`{"data":{"usage_summary":{"unlimited":true}}}`))
	}))
	defer stepFun.Close()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var providers quotaProviders
	got := providers.load(ctx, time.Now(), Config{GatewayURL: magpie.URL, StepFunKey: "test-key"}, stepFun.URL)
	if got.Error != "" || got.Providers["stepfun"].Error != "" {
		t.Fatalf("provider reads should run concurrently: %+v", got)
	}
}

func TestStepFunRetainsLastSuccessAcrossTimeouts(t *testing.T) {
	var timeout atomic.Bool
	stepFun := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if timeout.Load() {
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(`{"data":{"usage_summary":{"total":10,"used":2}}}`))
	}))
	defer stepFun.Close()

	var providers quotaProviders
	now := time.Now().UTC().Truncate(time.Second)
	load := func(at time.Time, fail bool) providerQuota {
		timeout.Store(fail)
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		return providers.load(ctx, at, Config{StepFunKey: "test-key"}, stepFun.URL).Providers["stepfun"]
	}
	ok := load(now, false)
	if !ok.Configured || ok.Error != "" || ok.Stale || ok.Usage == nil || ok.FetchedAt == nil {
		t.Fatalf("initial StepFun reading = %+v", ok)
	}
	at := now.Add(agentQuotaCacheTTL)
	for range 2 {
		stale := load(at, true)
		if !stale.Configured || !stale.Stale || !strings.Contains(stale.Error, "timed out") ||
			stale.Usage != ok.Usage || stale.FetchedAt != ok.FetchedAt {
			t.Fatalf("timed-out refresh did not preserve last reading: %+v", stale)
		}
		encoded, err := json.Marshal(stale)
		if err != nil || !strings.Contains(string(encoded), `"stale":true`) {
			t.Fatalf("stale JSON = %s, err = %v", encoded, err)
		}
		at = at.Add(agentQuotaErrorTTL)
	}
	recovered := load(at, false)
	if recovered.Stale || recovered.Error != "" || recovered.Usage == nil ||
		recovered.FetchedAt == nil || *recovered.FetchedAt != at.Format(time.RFC3339) {
		t.Fatalf("recovered StepFun reading = %+v", recovered)
	}
}
