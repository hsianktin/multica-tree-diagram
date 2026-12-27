package agentquota

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestParseAntigravityUsageFixture(t *testing.T) {
	out, err := os.ReadFile("testdata/agy_usage.json")
	if err != nil {
		t.Fatal(err)
	}
	groups, err := ParseAntigravityUsage(out)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	got, _ := json.Marshal(groups)
	want := `[{"name":"Gemini Models","windows":[` +
		`{"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining":74.5,"resets_at":"2030-01-07T00:00:00Z"},` +
		`{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining":100,"resets_at":"2030-01-01T05:00:00Z"}]},` +
		`{"name":"Claude and GPT models","windows":[` +
		`{"id":"3p-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining":100,"resets_at":null},` +
		`{"id":"3p-5h","name":"Five Hour Limit Remaining","window":"5h","remaining":100,"resets_at":null}]}]`
	if string(got) != want {
		t.Fatalf("groups:\n got %s\nwant %s", got, want)
	}
	// agy's free-text descriptions never leave the parser.
	if strings.Contains(string(got), "Models within") || strings.Contains(string(got), "refresh in") {
		t.Fatalf("description leaked: %s", got)
	}
}

func TestParseAntigravityUsageRejectsAndCleans(t *testing.T) {
	for _, tc := range []struct{ name, body, wantErr string }{
		{"not json", `agy: not signed in`, "unreadable"},
		{"failed status", `{"status":"ERROR","command":{"data":{"groups":[]}}}`, "reported ERROR"},
		{"status with text", `{"status":"failed for someone@example.com"}`, "reported an error"},
		{"no data", `{"status":"SUCCESS","command":{"name":"usage"}}`, "no quota data"},
		{"no groups", `{"status":"SUCCESS","command":{"data":{"groups":[]}}}`, "no model groups"},
		{"empty buckets", `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[]}]}}}`, "no quota windows"},
		{"buckets without values", `{"status":"SUCCESS","command":{"data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"g","name":"Weekly","window":"weekly","reset_time":"2026-12-20T07:08:58Z"}]}]}}}`, "no quota windows"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseAntigravityUsage([]byte(tc.body))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
			if strings.Contains(err.Error(), "@") {
				t.Fatalf("error carries an address: %v", err)
			}
		})
	}

	groups, err := ParseAntigravityUsage([]byte(`{"status":"SUCCESS","command":{"data":{"groups":[` +
		`{"name":"someone@example.com","buckets":[{"id":"x","name":"Weekly","window":"weekly","remaining_fraction":0.5}]},` +
		`{"name":"Gemini Models","buckets":[{"id":"a","name":"Weekly","window":"weekly","remaining_fraction":1.7,"reset_time":"soon"},{"id":"b","name":"Five","window":"5h","remaining_fraction":0.5}]}]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || groups[0].Name != "Gemini Models" {
		t.Fatalf("a group named by an address must be dropped: %+v", groups)
	}
	weekly := groups[0].Windows[0]
	if weekly.Remaining != nil || weekly.ResetsAt != nil || !weekly.Missing {
		t.Fatalf("out-of-range fraction or bad reset must read as missing: %+v", weekly)
	}
}

// A group that reports only one of its windows keeps that value and marks
// the other missing; a real zero is a value, not a gap.
func TestParseAntigravityUsagePartialWindows(t *testing.T) {
	groups, err := ParseAntigravityUsage([]byte(`{"status":"SUCCESS","command":{"data":{"groups":[` +
		`{"name":"Gemini Models","buckets":[{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":1}]},` +
		`{"name":"Claude and GPT models","buckets":[{"id":"3p-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0,"reset_time":"2026-12-20T07:08:58Z"},` +
		`{"id":"3p-5h","name":"Five Hour Limit Remaining","window":"5h","reset_time":"2026-12-15T05:11:40Z"}]}]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(groups)
	want := `[{"name":"Gemini Models","windows":[` +
		`{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining":100,"resets_at":null},` +
		`{"id":"","name":"Weekly Limit Remaining","window":"weekly","remaining":null,"resets_at":null,"missing":true}]},` +
		`{"name":"Claude and GPT models","windows":[` +
		`{"id":"3p-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining":0,"resets_at":"2026-12-20T07:08:58Z"},` +
		`{"id":"3p-5h","name":"Five Hour Limit Remaining","window":"5h","remaining":null,"resets_at":"2026-12-15T05:11:40Z","missing":true}]}]`
	if string(got) != want {
		t.Fatalf("groups:\n got %s\nwant %s", got, want)
	}
}

func TestMergeAntigravityGroups(t *testing.T) {
	now := time.Date(2026, 12, 15, 1, 1, 0, 0, time.UTC)
	gemini := AntigravityGroup{Name: "Gemini Models", Windows: []AntigravityWindow{{Window: "5h", Remaining: new(50.0)}}}
	third := AntigravityGroup{Name: "Claude and GPT models", Windows: []AntigravityWindow{{Window: "5h", Remaining: new(80.0)}}}
	prevAt := "2026-12-15T01:00:00Z"

	got := MergeAntigravityGroups([]AntigravityGroup{gemini}, []AntigravityGroup{gemini, third}, prevAt, now)
	if len(got) != 2 || got[0].Stale || !got[1].Stale || got[1].ReadAt != prevAt || *got[1].Windows[0].Remaining != 80 {
		t.Fatalf("left-out group must be carried stale with its read time: %+v", got)
	}
	// A carried group keeps its own read time across further readings.
	again := MergeAntigravityGroups([]AntigravityGroup{gemini}, got, "2026-12-15T01:01:00Z", now.Add(time.Minute))
	if len(again) != 2 || again[1].ReadAt != prevAt {
		t.Fatalf("carried read time lost: %+v", again)
	}
	// After a day it is dropped.
	if late := MergeAntigravityGroups([]AntigravityGroup{gemini}, got, prevAt, now.Add(AntigravityGroupCarryFor+time.Minute)); len(late) != 1 {
		t.Fatalf("carried group kept too long: %+v", late)
	}
	// When it comes back, the fresh reading replaces it.
	back := MergeAntigravityGroups([]AntigravityGroup{gemini, third}, got, prevAt, now)
	if len(back) != 2 || back[1].Stale || back[1].ReadAt != "" {
		t.Fatalf("recovered group must be fresh: %+v", back)
	}
}

func TestSetAntigravityIncomplete(t *testing.T) {
	now := time.Date(2026, 12, 15, 1, 1, 0, 0, time.UTC)
	fresh := now.Format(time.RFC3339)
	partial := []AntigravityGroup{{Name: "Gemini Models", Windows: []AntigravityWindow{
		{Window: "5h", Remaining: new(100.0)},
		{Window: "weekly", Name: "Weekly Limit Remaining", Missing: true},
	}}}
	resp := Response{}
	SetAntigravity(&resp, &AntigravityReading{ReadAt: fresh, Groups: partial}, now, now)
	got := resp.Providers["antigravity"]
	if !got.Configured || got.Stale || !got.Incomplete || got.Error != "Gemini Models: no weekly window reported" || len(got.Groups) != 1 {
		t.Fatalf("missing window must be reported: %+v", got)
	}

	carried := append(partial[:1:1], AntigravityGroup{Name: "Claude and GPT models", Stale: true, ReadAt: "2026-12-15T01:00:00Z",
		Windows: []AntigravityWindow{{Window: "5h", Remaining: new(100.0)}, {Window: "weekly", Remaining: new(100.0)}}})
	SetAntigravity(&resp, &AntigravityReading{ReadAt: fresh, Groups: carried}, now, now)
	got = resp.Providers["antigravity"]
	if !got.Stale || !got.Incomplete || !strings.Contains(got.Error, "Claude and GPT models has no value in the latest reading") {
		t.Fatalf("carried group must make the provider stale: %+v", got)
	}

	// A reading whose groups hold no value is no reading at all, even if a
	// daemon sends one.
	empty := []AntigravityGroup{{Name: "Gemini Models", Windows: []AntigravityWindow{}}}
	SetAntigravity(&resp, &AntigravityReading{ReadAt: fresh, Groups: empty}, now, now)
	got = resp.Providers["antigravity"]
	if got.Groups != nil || got.FetchedAt != nil || got.Error == "" {
		t.Fatalf("empty groups must read as unavailable: %+v", got)
	}
}

func TestSetAntigravityStates(t *testing.T) {
	now := time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC)
	groups := []AntigravityGroup{{Name: "Gemini Models", Windows: []AntigravityWindow{
		{ID: "g", Window: "5h", Remaining: new(40.0)}, {ID: "w", Window: "weekly", Remaining: new(0.0)},
	}}}
	fresh := now.Add(-time.Minute).Format(time.RFC3339)
	for _, tc := range []struct {
		name       string
		reading    *AntigravityReading
		reportedAt time.Time
		configured bool
		stale      bool
		groups     bool
		wantErr    string
	}{
		{name: "no daemon reports agy", reading: nil, configured: false},
		{name: "fresh", reading: &AntigravityReading{ReadAt: fresh, Groups: groups}, reportedAt: now, configured: true, groups: true},
		{name: "failed refresh keeps last reading", reading: &AntigravityReading{ReadAt: fresh, Groups: groups, Error: "agy usage timed out"}, reportedAt: now, configured: true, stale: true, groups: true, wantErr: "timed out"},
		{name: "never read", reading: &AntigravityReading{Error: "agy usage exited with status 1"}, reportedAt: now, configured: true, wantErr: "status 1"},
		{name: "old reading", reading: &AntigravityReading{ReadAt: now.Add(-time.Hour).Format(time.RFC3339), Groups: groups}, reportedAt: now, configured: true, stale: true, groups: true, wantErr: "not been refreshed"},
		{name: "daemon went quiet", reading: &AntigravityReading{ReadAt: fresh, Groups: groups}, reportedAt: now.Add(-5 * time.Minute), configured: true, stale: true, groups: true, wantErr: "stopped reporting"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := Response{Providers: map[string]providerQuota{
				"magpie":  {Configured: true, accounts: []Account{{Provider: "codex"}}},
				"stepfun": {Configured: true, Usage: &costQuota{Currency: "CNY"}},
			}}
			SetAntigravity(&resp, tc.reading, tc.reportedAt, now)
			got := resp.Providers["antigravity"]
			if got.Configured != tc.configured || got.Stale != tc.stale || (len(got.Groups) > 0) != tc.groups {
				t.Fatalf("got %+v", got)
			}
			if tc.wantErr == "" && got.Error != "" || !strings.Contains(got.Error, tc.wantErr) {
				t.Fatalf("error = %q, want %q", got.Error, tc.wantErr)
			}
			if tc.groups != (got.FetchedAt != nil) {
				t.Fatalf("fetched_at = %v with groups=%v", got.FetchedAt, tc.groups)
			}
			// The other providers are untouched and carry no Antigravity data.
			if m := resp.Providers["magpie"]; !m.Configured || len(m.accounts) != 1 || m.Groups != nil {
				t.Fatalf("magpie changed: %+v", m)
			}
			if s := resp.Providers["stepfun"]; s.Usage == nil || s.Groups != nil {
				t.Fatalf("stepfun changed: %+v", s)
			}
			raw, _ := json.Marshal(resp.Providers)
			if !strings.Contains(string(raw), `"antigravity":{"configured":`) {
				t.Fatalf("antigravity missing from providers: %s", raw)
			}
		})
	}
}

func TestSetAntigravityOnLoadResponse(t *testing.T) {
	var q quotaProviders
	resp := q.load(t.Context(), time.Now(), Config{}, "")
	SetAntigravity(&resp, nil, time.Time{}, time.Now())
	raw, _ := json.Marshal(resp)
	if !strings.Contains(string(raw), `"antigravity":{"configured":false,"fetched_at":null}`) {
		t.Fatalf("unconfigured antigravity must be explicit: %s", raw)
	}
}

// The server applies the parser's rule to whatever a daemon sends: a group
// whose windows carry no value, without the missing flag, is still served as
// unknown and flags the provider incomplete.
func TestSetAntigravityNormalizesValuelessGroup(t *testing.T) {
	now := time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC)
	full := 100.0
	reading := &AntigravityReading{ReadAt: now.Format(time.RFC3339), Groups: []AntigravityGroup{
		{Name: "Claude and GPT models", Windows: []AntigravityWindow{{Name: "Five Hour Limit Remaining", Window: "5h"}}},
		{Name: "Gemini Models", Windows: []AntigravityWindow{
			{Name: "Five Hour Limit Remaining", Window: "5h", Remaining: &full},
			{Name: "Weekly Limit Remaining", Window: "weekly", Remaining: &full},
		}},
	}}
	var resp Response
	SetAntigravity(&resp, reading, now, now)
	p := resp.Providers["antigravity"]
	if len(p.Groups) != 2 || !p.Incomplete || p.Stale || !strings.Contains(p.Error, "Claude and GPT models: no window values reported") {
		t.Fatalf("valueless group must be served and flagged: %+v", p)
	}
	other := p.Groups[0]
	if len(other.Windows) != 2 || !other.Windows[0].Missing || !other.Windows[1].Missing || other.Windows[1].Window != "weekly" {
		t.Fatalf("both windows must be missing: %+v", other.Windows)
	}
	// The stored reading is shared between requests and must not change.
	if len(reading.Groups[0].Windows) != 1 || reading.Groups[0].Windows[0].Missing {
		t.Fatalf("stored reading was edited: %+v", reading.Groups[0])
	}
}

func TestAntigravitySmallBalanceIsNotExhausted(t *testing.T) {
	groups, err := ParseAntigravityUsage([]byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"5h","remaining_fraction":0.0004},{"window":"weekly","remaining_fraction":0}]}]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	windows := groups[0].Windows
	if got := windows[0].Remaining; got == nil || *got != 0.04 {
		t.Errorf("5h remaining = %v, want 0.04 percent", windows[0])
	}
	if got := windows[1].Remaining; got == nil || *got != 0 {
		t.Errorf("weekly remaining = %v, want zero", windows[1])
	}
}
