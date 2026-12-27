package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/agentquota"
)

const agyUsageFixture = `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[` +
	`{"name":"Gemini Models","buckets":[{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.25,"reset_time":"2026-12-15T05:11:40Z"}]},` +
	`{"name":"Claude and GPT models","buckets":[{"id":"3p-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":1}]}]}}}`

func TestAntigravityUsageRefresh(t *testing.T) {
	now := time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC)
	var calls []string
	result := []byte(agyUsageFixture)
	var runErr error
	u := antigravityUsage{run: func(_ context.Context, path string) ([]byte, error) {
		calls = append(calls, path)
		return result, runErr
	}}

	if u.latest() != nil {
		t.Fatal("no reading before the first refresh")
	}
	u.refresh(context.Background(), "/fake/agy", now)
	r := u.latest()
	if r == nil || r.Error != "" || r.ReadAt != "2026-12-15T01:00:00Z" || len(r.Groups) != 2 {
		t.Fatalf("first reading: %+v", r)
	}

	// A failed refresh keeps the last good groups and their read time.
	runErr = errors.New("agy usage timed out")
	u.refresh(context.Background(), "/fake/agy", now.Add(time.Minute))
	r = u.latest()
	if r.Error != "agy usage timed out" || r.ReadAt != "2026-12-15T01:00:00Z" || len(r.Groups) != 2 {
		t.Fatalf("failed refresh: %+v", r)
	}

	// Output that does not parse is a failure too.
	runErr, result = nil, []byte("not json")
	u.refresh(context.Background(), "/fake/agy", now.Add(2*time.Minute))
	if r = u.latest(); !strings.Contains(r.Error, "unreadable") || len(r.Groups) != 2 {
		t.Fatalf("unreadable refresh: %+v", r)
	}

	// agy disappearing drops the reading instead of serving it as current.
	u.refresh(context.Background(), "", now.Add(3*time.Minute))
	if u.latest() != nil {
		t.Fatal("reading kept after agy went away")
	}
	if len(calls) != 3 {
		t.Fatalf("agy run %d times, want 3 (never with an empty path)", len(calls))
	}
}

const (
	agyTwoGroups = `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[` +
		`{"name":"Gemini Models","buckets":[{"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.5,"reset_time":"2026-12-20T07:08:58Z"},` +
		`{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0,"reset_time":"2026-12-15T05:11:40Z"}]},` +
		`{"name":"Claude and GPT models","buckets":[{"id":"3p-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":1},` +
		`{"id":"3p-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":1}]}]}}}`
	agyEmptyBuckets = `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[]}]}}}`
	agyLone5h       = `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[` +
		`{"name":"Gemini Models","buckets":[{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":1}]}]}}}`
)

// The reviewer's scenario (DEMO1-2865): a good two-group reading, then agy
// answers with groups that carry no windows. What the status bar and
// dispatch see comes from SetAntigravity over the daemon's reading.
func TestAntigravityUsageMissingData(t *testing.T) {
	t0 := time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC)
	out := agyEmptyBuckets
	u := antigravityUsage{run: func(context.Context, string) ([]byte, error) { return []byte(out), nil }}
	served := func(at time.Time) map[string]any {
		t.Helper()
		resp := agentquota.Response{}
		agentquota.SetAntigravity(&resp, u.latest(), at, at)
		raw, _ := json.Marshal(resp.Providers["antigravity"])
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}

	t.Run("first read without windows is unavailable", func(t *testing.T) {
		u.refresh(context.Background(), "/fake/agy", t0.Add(-time.Minute))
		m := served(t0.Add(-time.Minute))
		if m["configured"] != true || m["fetched_at"] != nil || m["groups"] != nil || !strings.Contains(m["error"].(string), "no quota windows") {
			t.Fatalf("first read: %v", m)
		}
	})

	t.Run("good then empty keeps the good reading, stale", func(t *testing.T) {
		out = agyTwoGroups
		u.refresh(context.Background(), "/fake/agy", t0)
		if m := served(t0); m["error"] != nil || m["stale"] != nil || m["fetched_at"] != "2026-12-15T01:00:00Z" {
			t.Fatalf("good reading: %v", m)
		}
		out = agyEmptyBuckets
		u.refresh(context.Background(), "/fake/agy", t0.Add(time.Minute))
		m := served(t0.Add(time.Minute))
		if m["stale"] != true || m["fetched_at"] != "2026-12-15T01:00:00Z" || !strings.Contains(m["error"].(string), "no quota windows") {
			t.Fatalf("empty refresh must keep 01:00 marked stale: %v", m)
		}
		groups := m["groups"].([]any)
		if len(groups) != 2 {
			t.Fatalf("both good groups must survive: %v", groups)
		}
		// The real zero in the good reading is still a zero.
		g5h := groups[0].(map[string]any)["windows"].([]any)[1].(map[string]any)
		if g5h["window"] != "5h" || g5h["remaining"] != 0.0 || g5h["resets_at"] != "2026-12-15T05:11:40Z" {
			t.Fatalf("zero or reset lost: %v", g5h)
		}
	})

	t.Run("partial groups mark the gaps", func(t *testing.T) {
		out = agyLone5h
		u.refresh(context.Background(), "/fake/agy", t0.Add(2*time.Minute))
		m := served(t0.Add(2 * time.Minute))
		if m["fetched_at"] != "2026-12-15T01:02:00Z" || m["incomplete"] != true || m["stale"] != true {
			t.Fatalf("partial reading: %v", m)
		}
		errText := m["error"].(string)
		if !strings.Contains(errText, "Gemini Models: no weekly window reported") || !strings.Contains(errText, "Claude and GPT models has no value in the latest reading") {
			t.Fatalf("gaps not named: %q", errText)
		}
		groups := m["groups"].([]any)
		gemini := groups[0].(map[string]any)
		ws := gemini["windows"].([]any)
		if len(ws) != 2 || ws[0].(map[string]any)["remaining"] != 100.0 || ws[1].(map[string]any)["window"] != "weekly" ||
			ws[1].(map[string]any)["missing"] != true || ws[1].(map[string]any)["remaining"] != nil {
			t.Fatalf("lone 5h must keep its value and mark weekly missing: %v", ws)
		}
		third := groups[1].(map[string]any)
		if third["stale"] != true || third["read_at"] != "2026-12-15T01:00:00Z" {
			t.Fatalf("left-out group must be carried stale from 01:00: %v", third)
		}
	})

	t.Run("recovery clears the stale state", func(t *testing.T) {
		out = agyTwoGroups
		u.refresh(context.Background(), "/fake/agy", t0.Add(3*time.Minute))
		m := served(t0.Add(3 * time.Minute))
		if m["fetched_at"] != "2026-12-15T01:03:00Z" || m["error"] != nil || m["stale"] != nil || m["incomplete"] != nil {
			t.Fatalf("recovery: %v", m)
		}
		for _, g := range m["groups"].([]any) {
			if g.(map[string]any)["stale"] != nil {
				t.Fatalf("recovered group still stale: %v", g)
			}
		}
	})
}

func TestRunAgyUsageWithFakeExecutable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fake")
	}
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ok := write("agy-ok", `[ "$1 $2" = "usage --json" ] || exit 9
echo 'signed in as someone@example.com' >&2
cat <<'JSON'
`+agyUsageFixture+`
JSON
`)
	out, err := runAgyUsage(context.Background(), ok)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if strings.Contains(string(out), "@") || !strings.Contains(string(out), "Gemini Models") {
		t.Fatalf("stdout only, without stderr: %q", out)
	}

	fail := write("agy-fail", "echo 'token for someone@example.com expired' >&2\nexit 3\n")
	if _, err := runAgyUsage(context.Background(), fail); err == nil || err.Error() != "agy usage exited with status 3" {
		t.Fatalf("failure: %v", err)
	}

	slow := write("agy-slow", "exec sleep 5\n")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := runAgyUsage(ctx, slow); err == nil || err.Error() != "agy usage timed out" {
		t.Fatalf("timeout: %v", err)
	}

	if _, err := runAgyUsage(context.Background(), filepath.Join(dir, "missing")); err == nil || err.Error() != "agy usage could not be started" {
		t.Fatalf("missing: %v", err)
	}
}

// agyMixed builds a reading where Gemini has both windows (a real 0 with a
// reset time) and the Claude/GPT group, named by agy, carries otherBuckets.
func agyMixed(otherBuckets string, claudeFirst bool) string {
	gemini := `{"name":"Gemini Models","buckets":[{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0,"reset_time":"2026-12-15T05:11:40Z"},{"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.5}]}`
	other := `{"name":"Claude and GPT models","buckets":` + otherBuckets + `}`
	groups := gemini + "," + other
	if claudeFirst {
		groups = other + "," + gemini
	}
	return `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[` + groups + `]}}}`
}

// A named group without values must stay visible next to a sibling with
// data: on a first read (or after a daemon restart) as explicitly unknown,
// later as the previous good values marked stale with their own time.
func TestAntigravityUsageMixedGroups(t *testing.T) {
	const good = `[{"id":"3p-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0,"reset_time":"2026-12-15T06:00:00Z"},{"id":"3p-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.8}]`
	t0 := time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC)
	served := func(t *testing.T, u *antigravityUsage, at time.Time) map[string]any {
		t.Helper()
		resp := agentquota.Response{}
		agentquota.SetAntigravity(&resp, u.latest(), at, at)
		raw, _ := json.Marshal(resp.Providers["antigravity"])
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	group := func(t *testing.T, m map[string]any, name string) map[string]any {
		t.Helper()
		for _, g := range m["groups"].([]any) {
			if g.(map[string]any)["name"] == name {
				return g.(map[string]any)
			}
		}
		t.Fatalf("group %q missing from %v", name, m)
		return nil
	}
	window := func(g map[string]any, key string) map[string]any {
		for _, w := range g["windows"].([]any) {
			if w.(map[string]any)["window"] == key {
				return w.(map[string]any)
			}
		}
		return nil
	}
	checkGemini := func(t *testing.T, m map[string]any) {
		t.Helper()
		g := group(t, m, "Gemini Models")
		w5, wk := window(g, "5h"), window(g, "weekly")
		if g["stale"] != nil || w5["remaining"] != 0.0 || w5["resets_at"] != "2026-12-15T05:11:40Z" || w5["missing"] != nil ||
			wk["remaining"] != 50.0 || wk["resets_at"] != nil {
			t.Fatalf("Gemini must keep its real zero, reset time and null reset: %v", g)
		}
	}

	for _, variant := range []struct{ name, buckets string }{
		{"empty buckets", `[]`},
		{"null and omitted values", `[{"window":"5h","remaining_fraction":null},{"window":"weekly"}]`},
	} {
		for _, claudeFirst := range []bool{false, true} {
			name := variant.name + "/gemini first"
			if claudeFirst {
				name = variant.name + "/claude first"
			}
			t.Run(name, func(t *testing.T) {
				out := agyMixed(variant.buckets, claudeFirst)
				u := &antigravityUsage{run: func(context.Context, string) ([]byte, error) { return []byte(out), nil }}

				// First read: the named group stays, every window unknown.
				u.refresh(context.Background(), "/fake/agy", t0)
				m := served(t, u, t0)
				if m["fetched_at"] != "2026-12-15T01:00:00Z" || m["incomplete"] != true || m["stale"] != nil ||
					!strings.Contains(m["error"].(string), "Claude and GPT models: no window values reported") {
					t.Fatalf("first read must flag the gap: %v", m)
				}
				if len(m["groups"].([]any)) != 2 {
					t.Fatalf("both named groups must be served: %v", m["groups"])
				}
				checkGemini(t, m)
				other := group(t, m, "Claude and GPT models")
				for _, key := range []string{"5h", "weekly"} {
					w := window(other, key)
					if w == nil || w["missing"] != true || w["remaining"] != nil {
						t.Fatalf("%s must be marked missing, never 0: %v", key, other)
					}
				}

				// A good reading, then the same gap: the good values are kept,
				// marked stale with their own read time.
				out = agyMixed(good, claudeFirst)
				u.refresh(context.Background(), "/fake/agy", t0.Add(time.Minute))
				if m := served(t, u, t0.Add(time.Minute)); m["error"] != nil || m["incomplete"] != nil || m["stale"] != nil {
					t.Fatalf("complete reading: %v", m)
				}
				out = agyMixed(variant.buckets, claudeFirst)
				u.refresh(context.Background(), "/fake/agy", t0.Add(2*time.Minute))
				m = served(t, u, t0.Add(2*time.Minute))
				if m["fetched_at"] != "2026-12-15T01:02:00Z" || m["incomplete"] != true || m["stale"] != true ||
					!strings.Contains(m["error"].(string), "Claude and GPT models has no value in the latest reading") {
					t.Fatalf("stale carry must be explicit: %v", m)
				}
				checkGemini(t, m)
				other = group(t, m, "Claude and GPT models")
				if w := window(other, "5h"); other["stale"] != true || other["read_at"] != "2026-12-15T01:01:00Z" ||
					w["remaining"] != 0.0 || w["resets_at"] != "2026-12-15T06:00:00Z" || window(other, "weekly")["remaining"] != 80.0 {
					t.Fatalf("prior good group must be carried with its 01:01 values: %v", other)
				}
				names := []string{}
				for _, g := range m["groups"].([]any) {
					names = append(names, g.(map[string]any)["name"].(string))
				}
				if want := (claudeFirst && names[0] == "Claude and GPT models") || (!claudeFirst && names[0] == "Gemini Models"); !want {
					t.Fatalf("agy's group order must be kept: %v", names)
				}

				// A daemon restart loses the earlier reading: back to unknown,
				// not to silence.
				restarted := &antigravityUsage{run: u.run}
				restarted.refresh(context.Background(), "/fake/agy", t0.Add(3*time.Minute))
				m = served(t, restarted, t0.Add(3*time.Minute))
				if other := group(t, m, "Claude and GPT models"); other["stale"] != nil || window(other, "5h")["missing"] != true || m["incomplete"] != true {
					t.Fatalf("after restart the group must be explicitly unknown: %v", m)
				}

				// Past the carry window the old values give way to unknown.
				u.refresh(context.Background(), "/fake/agy", t0.Add(25*time.Hour))
				m = served(t, u, t0.Add(25*time.Hour))
				if other := group(t, m, "Claude and GPT models"); other["stale"] != nil || window(other, "weekly")["missing"] != true {
					t.Fatalf("a day-old group must not be carried: %v", other)
				}

				// Recovery clears every flag.
				out = agyMixed(good, claudeFirst)
				u.refresh(context.Background(), "/fake/agy", t0.Add(26*time.Hour))
				m = served(t, u, t0.Add(26*time.Hour))
				if m["error"] != nil || m["incomplete"] != nil || m["stale"] != nil || group(t, m, "Claude and GPT models")["stale"] != nil {
					t.Fatalf("recovery: %v", m)
				}
			})
		}
	}

	t.Run("every group empty still fails the refresh", func(t *testing.T) {
		out := agyMixed(`[]`, false)
		out = strings.Replace(out, `"remaining_fraction":0,`, ``, 1)
		out = strings.Replace(out, `"remaining_fraction":0.5`, `"remaining_fraction":null`, 1)
		u := &antigravityUsage{run: func(context.Context, string) ([]byte, error) { return []byte(out), nil }}
		u.refresh(context.Background(), "/fake/agy", t0)
		if m := served(t, u, t0); m["groups"] != nil || m["fetched_at"] != nil || !strings.Contains(m["error"].(string), "no quota windows") {
			t.Fatalf("all-empty reading must stay a failure: %v", m)
		}
	})
}
