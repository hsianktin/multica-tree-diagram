package agentquota

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestQuotaBridgePrivacyAndDispatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.RequestURI() != "/snapshot?view=text" ||
			r.Header.Get("Authorization") != "Bearer private-token" || r.Header.Get("Accept") != "application/json" ||
			r.Header.Get("Cookie") != "" || r.Header.Get("X-Workspace-ID") != "" {
			t.Error("unexpected quota request")
		}
		_, _ = w.Write([]byte(`{"accounts":[
			{"provider":"CODEX","name":"private-account","plan":"private-plan","read_at":"2030-01-01T02:00:00+02:00",
			 "user":"private@example.invalid","windows":[
				{"name":"5h","used":37,"resets_at":"2030-01-01T05:00:00Z","holds":{"since":"private"}},
				{"name":"Weekly","remaining":56},
				{"name":"private-window","remaining":0,"aside":true},
				{"name":"1h","remaining":0,"text":false},
				{"name":"1d","remaining":0,"unlimited":true}]},
			{"provider":"private-user","read_at":"private-date","error":"private error",
			 "windows":[{"name":"private","resets_at":"private","display":"private"}]},
			{"provider":"claude","windows":[{"name":"day","remaining":0}]},
			{"provider":"pi","windows":[{"name":"month","used":0}]}
		]}`))
	}))
	defer srv.Close()
	var q quotaProviders
	got := q.load(t.Context(), time.Now(), Config{
		BridgeURL: srv.URL + "/snapshot?view=text", BridgeToken: "private-token",
		GatewayURL: srv.URL + "/unexpected", GatewayKey: "other",
	}, "")
	if !got.Configured || got.Source != bridgeSource || got.Error != "" ||
		!got.Providers[bridgeSource].Configured || len(got.Accounts) != 4 {
		t.Fatalf("invalid snapshot: %+v", got)
	}
	if _, ok := got.Providers["magpie"]; ok {
		t.Fatal("bridge should supersede legacy source")
	}
	encoded, err := json.Marshal(got)
	if err != nil || strings.Contains(string(encoded), "private") {
		t.Fatalf("unexpected snapshot field: %s, %v", encoded, err)
	}
	var decoded Response
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"codex", "claude", "pi", "opencode"} {
		if !reflect.DeepEqual(got.AllowanceFor(id), decoded.AllowanceFor(id)) {
			t.Errorf("wire dispatch mismatch for %s", id)
		}
	}
	a := got.Accounts[0]
	if a.ReadAt == nil || *a.ReadAt != "2030-01-01T00:00:00Z" ||
		a.Windows[0].Remaining != 63 || a.Windows[0].ResetsAt == nil || a.Windows[1].Used != 44 {
		t.Fatalf("unexpected account: %+v", a)
	}
	for id, want := range map[string]float64{"codex": 56, "claude": 0, "pi": 100} {
		src := got.AllowanceFor(id)[0]
		if src.Source != bridgeSource || src.Status != AllowanceAvailable || src.Tightest == nil || *src.Tightest.Remaining != want {
			t.Errorf("unexpected allowance for %s: %+v", id, src)
		}
	}
}

func TestQuotaBridgeUnknownWindows(t *testing.T) {
	for _, w := range []bridgeWindow{
		{}, {Used: pct(-1)}, {Used: pct(-1e-8), Remaining: pct(100)}, {Remaining: pct(101)}, {Used: pct(30), Remaining: pct(10)},
	} {
		win := w.normalize(0)
		if !win.RemainingMissing || win.Display == nil || *win.Display != "unknown" || tightestWindow([]Window{win}) != nil {
			t.Fatalf("unknown usage counted: %+v", win)
		}
	}
}

func TestQuotaBridgeRejectsMalformedAndRedirects(t *testing.T) {
	for _, body := range []string{"null", "{}", `{"accounts":null}`, `{"accounts":[{}]}`, `{"accounts":[]}{}`,
		`{"accounts":[]}` + strings.Repeat(" ", 1<<20)} {
		_, err := fetchBridge(t.Context(), serveQuotaBody(t, []byte(body)), "")
		if err == nil {
			t.Fatal("accepted invalid response")
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/start" {
			t.Error("followed redirect")
		}
		http.Redirect(w, r, "/private", http.StatusFound)
	}))
	defer srv.Close()
	for _, endpoint := range []string{srv.URL + "/start?secret=private", "http://%zz/private", "https://private@example.invalid"} {
		_, err := fetchBridge(t.Context(), endpoint, "private")
		if err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("unsafe error: %v", err)
		}
	}
}

func TestQuotaBridgeConfigIsolation(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			_, _ = w.Write([]byte(`{"accounts":[{"provider":"codex","windows":[{"used":50}]}]}`))
			return
		}
		http.Error(w, "private", http.StatusBadGateway)
	}))
	defer srv.Close()
	for _, field := range []string{"url", "token", "source"} {
		t.Run(field, func(t *testing.T) {
			calls.Store(0)
			var q quotaProviders
			at := time.Now()
			cfg := Config{BridgeURL: srv.URL, BridgeToken: "first"}
			load := func() Response { return q.load(context.Background(), at, cfg, "") }
			if len(load().Accounts) != 1 || len(load().Accounts) != 1 || calls.Load() != 1 {
				t.Fatal("failed to reuse current reading")
			}
			at = at.Add(agentQuotaCacheTTL)
			stale := load()
			if !stale.Providers[bridgeSource].Stale || stale.AllowanceFor("codex")[0].Status != AllowanceStale {
				t.Fatal("refresh failure must report stale")
			}
			switch field {
			case "url":
				cfg.BridgeURL += "/new"
			case "token":
				cfg.BridgeToken = "second"
			case "source":
				cfg = Config{GatewayURL: srv.URL, GatewayKey: "first"}
			}
			got := load()
			if len(got.Accounts) != 0 || got.Error == "" || strings.Contains(got.Error, "private") || calls.Load() != 3 {
				t.Fatalf("previous config leaked: %+v", got)
			}
		})
	}
}
