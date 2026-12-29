package agentquota

import (
	"encoding/json"
	"testing"
	"time"
)

func strp(s string) *string { return &s }
func boolp(b bool) *bool    { return &b }

func dispatchFixture() Response {
	read := strp("2026-12-14T10:00:00Z")
	return Response{Providers: map[string]providerQuota{
		"magpie": {Configured: true, FetchedAt: read, accounts: []Account{
			{Provider: "claude", ReadAt: read, Windows: []Window{
				{Name: "5 hours", Remaining: 62, ResetsAt: strp("2026-12-14T12:00:00Z")},
				{Name: "7 days", Remaining: 18, ResetsAt: strp("2026-12-18T00:00:00Z")},
				{Name: "extra usage", Remaining: 0, Aside: true},
				{Name: "image", Remaining: 1, Lane: "image"},
				{Name: "voice", Remaining: 2, Text: boolp(false)},
				{Name: "monthly", Remaining: 5, Display: strp("unknown")},
				{Name: "opus", Remaining: 3, Unlimited: true},
			}},
			{Provider: "codex", Error: "signed out", Windows: []Window{}},
			{Provider: "opencode-go", Windows: []Window{{Name: "5 hours", Remaining: 40}}},
		}},
		"antigravity": {Configured: true, Error: "agy usage timed out", Stale: true, FetchedAt: read},
	}}
}

func TestAllowanceForResolvesEachStatus(t *testing.T) {
	q := dispatchFixture()
	cases := []struct {
		provider string
		want     []string // key=status per source
	}{
		{"claude", []string{"magpie:claude=available"}},
		{"codex", []string{"magpie:codex=unavailable"}},
		{"copilot", []string{"magpie:copilot=missing"}},
		{"opencode", []string{"magpie:opencode-go=available", "magpie:opencode-zen-free=missing"}},
		{"antigravity", []string{"antigravity=stale"}},
		{"hermes", []string{"=unmapped"}},
		{"", []string{"=unmapped"}},
	}
	for _, tc := range cases {
		got := q.AllowanceFor(tc.provider)
		if len(got) != len(tc.want) {
			t.Fatalf("%s: %d sources %+v, want %v", tc.provider, len(got), got, tc.want)
		}
		for i, src := range got {
			if s := src.Key() + "=" + src.Status; s != tc.want[i] {
				t.Errorf("%s[%d] = %s, want %s", tc.provider, i, s, tc.want[i])
			}
		}
	}
}

// The tightest window follows the status bar: aside, non-text, unknown and
// unlimited windows never limit the agent; reset times pass through.
func TestAllowanceTightestWindow(t *testing.T) {
	src := dispatchFixture().AllowanceFor("claude")[0]
	if src.Tightest == nil || src.Tightest.Name != "7 days" || *src.Tightest.Remaining != 18 {
		t.Fatalf("tightest = %+v, want 7 days at 18", src.Tightest)
	}
	if src.Tightest.ResetsAt == nil || *src.Tightest.ResetsAt != "2026-12-18T00:00:00Z" {
		t.Fatalf("reset time lost: %+v", src.Tightest)
	}
	if codex := dispatchFixture().AllowanceFor("codex")[0]; codex.Tightest != nil || codex.Error != "signed out" {
		t.Fatalf("an account with no windows must have no tightest window: %+v", codex)
	}
}

func TestAllowanceUnconfiguredAndFailedSources(t *testing.T) {
	if got := (Response{}).AllowanceFor("claude")[0]; got.Status != AllowanceUnconfigured || got.Tightest != nil {
		t.Fatalf("no magpie: %+v", got)
	}
	if got := (Response{}).AllowanceFor("antigravity")[0]; got.Status != AllowanceUnconfigured {
		t.Fatalf("no agy source: %+v", got)
	}
	down := Response{Providers: map[string]providerQuota{
		"magpie": {Configured: true, Error: "magpie gateway unreachable"},
	}}
	if got := down.AllowanceFor("claude")[0]; got.Status != AllowanceUnavailable || got.Error == "" {
		t.Fatalf("gateway down with no prior reading: %+v", got)
	}
	// Magpie carried the previous reading into a failed refresh.
	carried := dispatchFixture()
	m := carried.Providers["magpie"]
	m.Error = "magpie gateway returned 502"
	carried.Providers["magpie"] = m
	if got := carried.AllowanceFor("claude")[0]; got.Status != AllowanceStale || got.Tightest == nil {
		t.Fatalf("carried reading: %+v", got)
	}
}

func pct(f float64) *float64 { return &f }

// agy readings reach the dispatch view as one source per model group with
// its five-hour and weekly windows kept apart; a null reset stays null and
// a null remaining never wins the tightest window.
func TestAllowanceAntigravityGroups(t *testing.T) {
	read := strp("2026-12-15T01:00:00Z")
	groups := []AntigravityGroup{
		{Name: "Gemini Models", Windows: []AntigravityWindow{
			{Name: "5 hours", Window: "5h", Remaining: pct(80), ResetsAt: strp("2026-12-15T05:00:00Z")},
			{Name: "Weekly", Window: "weekly", Remaining: pct(35), ResetsAt: nil},
		}},
		{Name: "Claude and GPT Models", Windows: []AntigravityWindow{
			{Name: "5 hours", Window: "5h", Remaining: nil},
			{Name: "Weekly", Window: "weekly", Remaining: pct(90), ResetsAt: strp("2026-12-20T00:00:00Z")},
		}},
	}
	q := Response{Providers: map[string]providerQuota{
		"antigravity": {Configured: true, FetchedAt: read, Groups: groups},
	}}
	got := q.AllowanceFor("antigravity")
	if len(got) != 2 || got[0].Key() != "antigravity:Gemini Models" || got[1].Key() != "antigravity:Claude and GPT Models" {
		t.Fatalf("sources = %+v", got)
	}
	gem := got[0]
	if gem.Status != AllowanceAvailable || len(gem.Windows) != 2 || gem.Windows[0].Window != "5h" || gem.Windows[1].Window != "weekly" {
		t.Fatalf("gemini = %+v", gem)
	}
	if gem.Tightest == nil || gem.Tightest.Window != "weekly" || gem.Tightest.ResetsAt != nil {
		t.Fatalf("gemini tightest = %+v, want weekly with null reset", gem.Tightest)
	}
	if cg := got[1]; cg.Tightest == nil || *cg.Tightest.Remaining != 90 || cg.Windows[0].Remaining != nil {
		t.Fatalf("null remaining must stay null and not win: %+v", cg)
	}

	// A failed refresh keeps the groups, marked stale.
	q.Providers["antigravity"] = providerQuota{Configured: true, FetchedAt: read, Groups: groups, Stale: true, Error: "agy usage timed out"}
	for _, src := range q.AllowanceFor("antigravity") {
		if src.Status != AllowanceStale || src.Error == "" || len(src.Windows) != 2 {
			t.Fatalf("stale group = %+v", src)
		}
	}
	// Reporting daemon present but nothing read yet.
	q.Providers["antigravity"] = providerQuota{Configured: true, Error: "agy usage has not been read yet"}
	if got := q.AllowanceFor("antigravity"); len(got) != 1 || got[0].Status != AllowanceUnavailable || got[0].Group != "" {
		t.Fatalf("no groups yet = %+v", got)
	}
}

// DEMO1-2864 review: a null or omitted magpie remaining, and an account with
// no usable metered window, are unknown; a genuine 0 stays an exhausted
// available reading and 62 stays 62. Decoding must keep the difference.
func TestAllowanceMissingRemainingIsUnknown(t *testing.T) {
	url := serveQuotaBody(t, []byte(`{"data":[
		{"provider":"claude","windows":[{"name":"5 hours","remaining":null}]},
		{"provider":"copilot","windows":[{"name":"month"}]},
		{"provider":"codex","windows":[{"name":"5 hours","remaining":0}]},
		{"provider":"gemini","windows":[{"name":"week","remaining":62}]},
		{"provider":"opencode-go","windows":[]}
	]}`))
	accounts, err := Fetch(t.Context(), url, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range accounts[:2] {
		w := a.Windows[0]
		if !w.RemainingMissing || w.Display == nil || *w.Display != "unknown" {
			t.Errorf("%s: missing remaining not preserved: %+v", a.Provider, w)
		}
	}
	if w := accounts[2].Windows[0]; w.RemainingMissing || w.Remaining != 0 {
		t.Errorf("codex real zero changed: %+v", w)
	}
	q := Response{Providers: map[string]providerQuota{"magpie": {Configured: true, accounts: accounts}}}
	for provider, want := range map[string]string{"claude": "unknown", "copilot": "unknown", "codex": "available", "gemini": "available", "opencode": "unknown"} {
		src := q.AllowanceFor(provider)[0]
		if src.Status != want {
			t.Errorf("%s status = %s, want %s", provider, src.Status, want)
		}
		switch provider {
		case "codex", "gemini":
			wantPct := map[string]float64{"codex": 0, "gemini": 62}[provider]
			if src.Tightest == nil || src.Tightest.Remaining == nil || *src.Tightest.Remaining != wantPct {
				t.Errorf("%s tightest = %+v, want %v", provider, src.Tightest, wantPct)
			}
		default:
			if src.Tightest != nil {
				t.Errorf("%s tightest = %+v, want nil", provider, src.Tightest)
			}
		}
	}
}

// The HTTP response carries magpie accounts at the top level; decoding it
// into Response must keep AllowanceFor working the same way as in-process.
func TestResponseUnmarshalWireMatchesInProcessAllowance(t *testing.T) {
	read := strp("2026-12-14T10:00:00Z")
	accounts := []Account{
		{Provider: "claude", ReadAt: read, Windows: []Window{
			{Name: "5 hours", Remaining: 62, ResetsAt: strp("2026-12-14T12:00:00Z")},
			{Name: "7 days", Remaining: 18, ResetsAt: strp("2026-12-18T00:00:00Z")},
		}},
		{Provider: "codex", Error: "signed out", Windows: []Window{}},
	}
	want := Response{
		Configured: true, Source: "magpie", FetchedAt: read,
		Accounts: accounts,
		Providers: map[string]providerQuota{
			"magpie": {Configured: true, FetchedAt: read, accounts: accounts},
		},
	}
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Response
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"claude", "codex", "copilot", "hermes"} {
		a, b := want.AllowanceFor(provider), decoded.AllowanceFor(provider)
		if len(a) != len(b) || a[0].Status != b[0].Status || a[0].Error != b[0].Error {
			t.Fatalf("%s: process %+v wire %+v", provider, a, b)
		}
		if (a[0].Tightest == nil) != (b[0].Tightest == nil) {
			t.Fatalf("%s tightest: process %+v wire %+v", provider, a[0].Tightest, b[0].Tightest)
		}
		if a[0].Tightest != nil && (*a[0].Tightest.Remaining != *b[0].Tightest.Remaining || a[0].Tightest.Name != b[0].Tightest.Name) {
			t.Fatalf("%s tightest: process %+v wire %+v", provider, a[0].Tightest, b[0].Tightest)
		}
	}
}

// The antigravity wire shape cannot carry groupGapsOnly directly, but a fresh
// incomplete reading whose only error is the gap list must still decode as a
// current reading with per-group gaps rather than as an unavailable source.
func TestResponseUnmarshalWirePreservesAntigravityGapStatus(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	readAt := now.Format(time.RFC3339)
	reading := &AntigravityReading{ReadAt: readAt, Groups: []AntigravityGroup{
		{Name: "Gemini Models", Windows: []AntigravityWindow{
			{ID: "5h", Name: "5 hours", Window: "5h", Remaining: pct(80)},
			{ID: "weekly", Name: "Weekly", Window: "weekly", Remaining: pct(35), Missing: true},
		}},
		{Name: "Claude and GPT Models", Windows: []AntigravityWindow{
			{ID: "5h", Name: "5 hours", Window: "5h", Remaining: pct(90)},
			{ID: "weekly", Name: "Weekly", Window: "weekly", Remaining: pct(60)},
		}},
	}}
	want := Response{}
	SetAntigravity(&want, reading, now, now)
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Response
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	before, after := want.AllowanceFor("antigravity"), decoded.AllowanceFor("antigravity")
	if len(before) != len(after) || len(before) != 2 {
		t.Fatalf("sources before=%+v after=%+v", before, after)
	}
	for i := range before {
		a, b := before[i], after[i]
		if a.Status != b.Status || a.Incomplete != b.Incomplete || a.Error != b.Error || a.Group != b.Group {
			t.Fatalf("source %d in-process %+v wire %+v", i, a, b)
		}
		if a.Tightest != nil != (b.Tightest != nil) {
			t.Fatalf("source %d tightest in-process %+v wire %+v", i, a.Tightest, b.Tightest)
		}
		if a.Incomplete && b.Status == AllowanceUnavailable {
			t.Fatalf("source %d gap reading became unavailable: %+v", i, b)
		}
	}
}

func TestRuntimeQuotaAccountMapping(t *testing.T) {
	t.Setenv("MULTICA_RUNTIME_QUOTA_ACCOUNTS", `{"freehand":"custom-2"}`)
	q := dispatchFixture()
	source := q.Providers["magpie"]
	source.accounts = append(source.accounts, Account{Provider: "custom-2", Windows: []Window{{Name: "5 hours", Remaining: 0}, {Name: "7 days", Remaining: 100}, {Name: "Month", Remaining: 83}}})
	q.Providers["magpie"] = source
	got := q.AllowanceFor("freehand")
	if len(got) != 1 || got[0].Account != "custom-2" || got[0].Tightest == nil || *got[0].Tightest.Remaining != 0 || RuntimeResourceKey("freehand") != "quota:custom-2" {
		t.Fatalf("mapped allowance: %+v", got)
	}
}
