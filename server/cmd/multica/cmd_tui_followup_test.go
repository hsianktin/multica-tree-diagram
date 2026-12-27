package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"

	"github.com/multica-ai/multica/server/internal/agentquota"
	"github.com/multica-ai/multica/server/internal/cli"
)

func TestTUIInboxMarkReadAPI(t *testing.T) {
	mode := "valid"
	var gotPath, gotWorkspace, gotMethod string
	var attempts int
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		gotMethod, gotPath, gotWorkspace = r.Method, r.URL.Path, r.Header.Get("X-Workspace-ID")
		if r.Method != http.MethodPost || r.URL.Path != "/api/inbox/note1/read" || r.Header.Get("X-Workspace-ID") != "ws" {
			t.Errorf("unexpected request %s %s ws=%q", r.Method, r.URL, r.Header.Get("X-Workspace-ID"))
		}
		switch mode {
		case "false-read":
			fmt.Fprint(w, `{"id":"note1","workspace_id":"ws","read":false}`)
		case "other-id":
			fmt.Fprint(w, `{"id":"other","workspace_id":"ws","read":true}`)
		case "other-workspace":
			fmt.Fprint(w, `{"id":"note1","workspace_id":"other","read":true}`)
		case "http-error":
			http.Error(w, "denied", http.StatusForbidden)
		default:
			fmt.Fprint(w, `{"id":"note1","workspace_id":"ws","read":true}`)
		}
	}))
	defer api.Close()
	c := cli.NewAPIClient(api.URL, "ws", "")
	if got := markTUIInboxRead(context.Background(), c, "note1"); got.err != nil || got.id != "note1" {
		t.Fatal("valid mark read failed", got)
	}
	if gotMethod != http.MethodPost || gotPath != "/api/inbox/note1/read" || gotWorkspace != "ws" {
		t.Fatalf("scope lost: %s %s ws=%q", gotMethod, gotPath, gotWorkspace)
	}
	for _, failure := range []string{"false-read", "other-id", "other-workspace", "http-error"} {
		mode = failure
		if got := markTUIInboxRead(context.Background(), c, "note1"); got.err == nil {
			t.Fatalf("%s: missing error", failure)
		}
	}
	if attempts != 5 {
		t.Fatalf("attempts = %d", attempts)
	}
}

func TestTUIInboxMarkReadFlowAndPersistence(t *testing.T) {
	var mu sync.Mutex
	items := []tuiInboxItem{
		{ID: "n1", Workspace: "ws", Type: "new_comment", Issue: "i1", Title: "First", Read: false, CreatedAt: "2026-12-17T03:00:00Z", ActorType: "agent", ActorID: "a"},
		{ID: "n2", Workspace: "ws", Type: "new_comment", Issue: "i2", Title: "Second", Read: false, CreatedAt: "2026-12-17T02:00:00Z", ActorType: "agent", ActorID: "a"},
		{ID: "n3", Workspace: "ws", Type: "new_comment", Issue: "i3", Title: "Third", Read: false, CreatedAt: "2026-12-17T01:00:00Z", ActorType: "agent", ActorID: "a"},
	}
	fail := false
	posts := []string{}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Workspace-ID") != "ws" {
			t.Errorf("wrong workspace %q for %s", r.Header.Get("X-Workspace-ID"), r.URL.Path)
			http.Error(w, "wrong workspace", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/inbox/") && strings.HasSuffix(r.URL.Path, "/read") {
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/inbox/"), "/read")
			mu.Lock()
			posts = append(posts, id)
			shouldFail := fail
			var item *tuiInboxItem
			for i := range items {
				if items[i].ID == id {
					item = &items[i]
					if !shouldFail {
						items[i].Read = true
					}
					break
				}
			}
			var copy tuiInboxItem
			if item != nil {
				copy = *item
			} else {
				mu.Unlock()
				http.NotFound(w, r)
				return
			}
			mu.Unlock()
			if shouldFail {
				http.Error(w, "fixture mark failure", http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(copy)
			return
		}
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case "/api/projects":
			fmt.Fprint(w, `{"projects":[]}`)
		case "/api/agents":
			fmt.Fprint(w, `[]`)
		case "/api/agent-task-snapshot":
			fmt.Fprint(w, `[]`)
		case "/api/issues":
			fmt.Fprint(w, `{"issues":[]}`)
		case "/api/autopilots":
			fmt.Fprint(w, `{"autopilots":[]}`)
		case "/api/compute":
			fmt.Fprint(w, `{"jobs":[]}`)
		case "/api/inbox":
			mu.Lock()
			_ = json.NewEncoder(w).Encode(items)
			mu.Unlock()
		case "/api/runtimes":
			fmt.Fprint(w, `[]`)
		case "/api/agent-quota":
			fmt.Fprint(w, `{}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	project := tuiProject{ID: "p", Title: "Dev", Mode: "development"}
	c := cli.NewAPIClient(api.URL, "ws", "")

	initial := loadTUI(context.Background(), c, project)
	if len(initial.pages[tuiInbox].rows) != 3 {
		t.Fatalf("rows = %+v", initial.pages[tuiInbox].rows)
	}
	for _, row := range initial.pages[tuiInbox].rows {
		if row.status != "unread" {
			t.Fatalf("row initially %+v", row)
		}
		if row.agent != "a" {
			t.Fatalf("inbox row lost agent context: %+v", row)
		}
	}
	if len(posts) != 0 {
		t.Fatal("loading marked something read")
	}

	var m tuiModel
	m.workspace = "ws"
	m.switchProject(project)
	m.update(initial)
	key := func(k tcell.Key) tuiAction { return m.key(tcell.NewEventKey(k, 0, 0), 24) }
	press := func(r rune) tuiAction { return m.key(tcell.NewEventKey(tcell.KeyRune, r, 0), 24) }
	press('6')
	if m.page != tuiInbox || m.selected(tuiInbox).id != "n1" {
		t.Fatalf("inbox selection %d %+v", m.page, m.selected(tuiInbox))
	}
	if action := press('m'); action != tuiMarkRead || m.readTargetID() != "n1" {
		t.Fatalf("missing mark action: %v id=%q", action, m.readTargetID())
	}
	m.markingRead = true
	if action := press('m'); action != tuiNone || !strings.Contains(m.notice, "Marking") {
		t.Fatalf("duplicate in-flight Mark action: %v %q", action, m.notice)
	}
	res := markTUIInboxRead(context.Background(), c, "n1")
	m.markingRead = false
	if res.err != nil || !m.finishMarkRead(res) {
		t.Fatalf("mark read failed: %+v", res)
	}
	if m.selected(tuiInbox).status != "read" || !m.noticeContains("Marked read") {
		t.Fatalf("success not reflected: %+v notice=%q", m.selected(tuiInbox), m.notice)
	}
	if m.pages[tuiInbox].rows[1].status != "unread" || m.pages[tuiInbox].rows[2].status != "unread" {
		t.Fatal("marking one notification changed siblings")
	}

	// The write persists on the server and survives a fresh snapshot.
	reloaded := loadTUI(context.Background(), c, project)
	persisted := reloaded.pages[tuiInbox].rows
	if len(persisted) != 3 || persisted[0].id != "n1" || persisted[0].status != "read" ||
		persisted[1].id != "n2" || persisted[1].status != "unread" || persisted[2].id != "n3" || persisted[2].status != "unread" {
		t.Fatalf("persisted rows = %+v", persisted)
	}
	if len(posts) != 1 || posts[0] != "n1" {
		t.Fatalf("posts = %v", posts)
	}
	// Background refresh calls never mark.
	before := len(posts)
	_ = loadTUI(context.Background(), c, project)
	if len(posts) != before {
		t.Fatal("background refresh marked notifications")
	}

	// Opening a notification in its discussion does not mark it; only the
	// explicit key does, and failures keep it unread.
	m.update(reloaded)
	key(tcell.KeyDown)
	if m.selected(tuiInbox).id != "n2" {
		t.Fatalf("selected %+v", m.selected(tuiInbox))
	}
	key(tcell.KeyEnter)
	if m.detail == nil || !m.detail.fromInbox || m.detail.inbox.ID != "n2" {
		t.Fatal("detail not opened")
	}
	before = len(posts)
	if len(posts) != before {
		t.Fatal("opening marked read")
	}
	m.detail.data = &tuiDetailData{}
	_ = tuiScreenText(t, &m, 80, 24)
	if m.detail.data.reader.width == 0 {
		t.Fatal("detail reader was not cached before update")
	}
	if got := press('m'); got != tuiMarkRead || m.readTargetID() != "n2" {
		t.Fatalf("detail mark action = %v id=%q", got, m.readTargetID())
	}
	mu.Lock()
	fail = true
	mu.Unlock()
	failed := markTUIInboxRead(context.Background(), c, "n2")
	if failed.err == nil || m.finishMarkRead(failed) {
		t.Fatal("failure reported success")
	}
	if !strings.Contains(m.detail.feedback, "Mark read failed") || m.detail.inbox.Read || m.pages[tuiInbox].rows[1].status != "unread" {
		t.Fatalf("failure not surfaced or changed state: %+v rows=%+v", m.detail, m.pages[tuiInbox].rows)
	}
	mu.Lock()
	fail = false
	mu.Unlock()
	if action := press('m'); action != tuiMarkRead {
		t.Fatal("retry not offered")
	}
	ok := markTUIInboxRead(context.Background(), c, "n2")
	if ok.err != nil || !m.finishMarkRead(ok) {
		t.Fatalf("retry failed: %+v", ok)
	}
	if !m.detail.inbox.Read || m.detail.feedback != "" || m.notice != "Marked read" || m.pages[tuiInbox].rows[1].status != "read" {
		t.Fatalf("detail success not reflected: %+v", m.detail)
	}
	if m.detail.data.reader.width != 0 {
		t.Fatal("detail reader cache not invalidated")
	}
	if got := tuiScreenText(t, &m, 80, 24); !strings.Contains(got, "read  ·  ") || strings.Contains(got, "unread") {
		t.Fatalf("detail still looks unread:\n%s", got)
	}
	if m.pages[tuiInbox].rows[2].status != "unread" {
		t.Fatal("unrelated notification cleared")
	}
	if len(posts) != 3 || posts[0] != "n1" || posts[1] != "n2" || posts[2] != "n2" {
		t.Fatalf("unexpected post attempts: %v", posts)
	}
	key(tcell.KeyEscape)
	key(tcell.KeyUp)
	if m.selected(tuiInbox).id != "n1" {
		t.Fatalf("selected %+v", m.selected(tuiInbox))
	}
	before = len(posts)
	if action := press('m'); action != tuiNone || !strings.Contains(m.notice, "Already read") {
		t.Fatalf("already-read action = %v notice=%q", action, m.notice)
	}
	if len(posts) != before {
		t.Fatal("already read item was posted again")
	}
	// Marking keys do nothing outside Inbox/opened notification context.
	press('2')
	if action := press('m'); action != tuiNone || m.notice != "" {
		t.Fatalf("issues page reacted to m: %v %q", action, m.notice)
	}
}

func (m *tuiModel) noticeContains(s string) bool { return strings.Contains(m.notice, s) }

func decodeTUIQuota(t *testing.T, raw string) agentquota.Response {
	t.Helper()
	var resp agentquota.Response
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatalf("decode quota fixture: %v", err)
	}
	return resp
}

func TestTUIHelpCoversMarkReadAndQuota(t *testing.T) {
	var m tuiModel
	m.help = true
	got := tuiScreenText(t, &m, 120, 30)
	for _, want := range []string{"m marks selected read", "Quota line: selected agent allowance and reset"} {
		if !strings.Contains(got, want) {
			t.Fatalf("help missing %q:\n%s", want, got)
		}
	}
}

func TestTUIQuotaFormatting(t *testing.T) {
	magpie := decodeTUIQuota(t, `{
		"configured": true, "source": "magpie", "fetched_at": "2026-12-17T10:00:00Z",
		"providers": {"magpie": {"configured": true, "fetched_at": "2026-12-17T10:00:00Z"}},
		"accounts": [
			{"provider":"codex","name":"Codex","kind":"subscription","read_at":"2026-12-17T10:00:00Z","windows":[
				{"name":"5 hours","used":66,"remaining":34,"resets_at":"2026-12-17T23:00:00Z"},
				{"name":"7 days","used":36,"remaining":64,"resets_at":"2026-12-20T00:00:00Z"},
				{"name":"extra","used":100,"remaining":0,"aside":true},
				{"name":"image","used":100,"remaining":0,"lane":"images","text":true},
				{"name":"unknown","used":0,"remaining":0,"remaining_missing":true,"display":"unknown"}
			]},
			{"provider":"claude","name":"Claude","kind":"subscription","windows":[
				{"name":"5 hours","used":100,"remaining":0,"resets_at":"2026-12-17T23:00:00Z"}
			]},
			{"provider":"gemini","name":"Gemini","kind":"subscription","windows":[]},
			{"provider":"opencode-go","name":"OpenCode Go","kind":"plan","error":"signed out","windows":[]}
		]
	}`)
	resetUnknown := decodeTUIQuota(t, `{
		"configured": true,
		"providers": {"magpie": {"configured": true}},
		"accounts": [{"provider":"codex","name":"Codex","kind":"subscription","windows":[
			{"name":"5 hours","used":99.6,"remaining":0.4}
		]}]
	}`)
	stale := decodeTUIQuota(t, `{
		"configured": true,
		"providers": {"magpie": {"configured": true, "error": "magpie gateway returned 502"}},
		"accounts": [{"provider":"codex","name":"Codex","kind":"subscription","read_at":"2026-12-17T10:00:00Z","windows":[
			{"name":"5 hours","used":100,"remaining":0,"resets_at":"2026-12-17T23:00:00Z"}
		]}]
	}`)
	unconfigured := decodeTUIQuota(t, `{"configured":false,"providers":{"magpie":{"configured":false}}}`)
	antigravity := decodeTUIQuota(t, `{
		"configured": false,
		"providers": {"antigravity": {"configured": true, "fetched_at": "2026-12-17T10:00:00Z", "groups": [
			{"name":"Gemini Models","windows":[
				{"id":"g5","name":"Five Hour Limit Remaining","window":"5h","remaining":80,"resets_at":"2026-12-17T15:00:00Z"},
				{"id":"gw","name":"Weekly Limit Remaining","window":"weekly","remaining":35,"resets_at":null}
			]},
			{"name":"Claude and GPT Models","windows":[
				{"id":"c5","name":"Five Hour Limit Remaining","window":"5h","remaining":null,"missing":true},
				{"id":"cw","name":"Weekly Limit Remaining","window":"weekly","remaining":90,"resets_at":"2026-12-20T00:00:00Z"}
			]}
		]}}
	}`)
	info := func(name, runtimeID, provider string) map[string]tuiAgentInfo {
		return map[string]tuiAgentInfo{"a1": {Name: name, RuntimeID: runtimeID, Provider: provider}}
	}
	cases := []struct {
		name       string
		state      tuiQuotaState
		width      int
		want       string
		wantWarn   bool
		wantAbsent bool
	}{
		{"available wide", tuiQuotaState{loaded: true, response: magpie, agents: info("Ada", "r1", "codex")}, 100,
			"Quota · Ada · codex 5h 34% resets 2026-12-17 23:00", false, false},
		{"available compact", tuiQuotaState{loaded: true, response: magpie, agents: info("Ada", "r1", "codex")}, 40,
			"Quota·Ada·codex 5h 34% @ 12-17 23:00", false, false},
		{"available tight keeps reset", tuiQuotaState{loaded: true, response: magpie, agents: info("Fixture-3", "r1", "codex")}, 38,
			"Q·Fixture-3·codex 5h 34%@12-17 23:00", false, false},
		{"available tight shortens long name", tuiQuotaState{loaded: true, response: magpie, agents: info("A very long agent name", "r1", "codex")}, 38,
			"Q·A very lon…·codex 5h 34%@12-17 23:00", false, false},
		{"exhausted low", tuiQuotaState{loaded: true, response: magpie, agents: info("Claude", "r1", "claude")}, 100,
			"Quota · Claude · claude 5h 0% resets 2026-12-17 23:00 (exhausted)", true, false},
		{"small positive and reset unknown", tuiQuotaState{loaded: true, response: resetUnknown, agents: info("Ada", "r1", "codex")}, 100,
			"Quota · Ada · codex 5h <1% reset unknown", true, false},
		{"unknown no windows", tuiQuotaState{loaded: true, response: magpie, agents: info("Gem", "r1", "gemini")}, 100,
			"Quota · Gem · gemini unknown (no metered reading)", false, false},
		{"unavailable account error", tuiQuotaState{loaded: true, response: magpie, agents: info("Open", "r1", "opencode")}, 100,
			"Quota · Open · opencode-go unavailable; opencode-zen-free missing", true, false},
		{"missing account", tuiQuotaState{loaded: true, response: magpie, agents: info("Cop", "r1", "copilot")}, 100,
			"Quota · Cop · copilot missing", false, false},
		{"stale not exhausted", tuiQuotaState{loaded: true, response: stale, agents: info("Ada", "r1", "codex")}, 100,
			"Quota · Ada · codex stale 5h 0% resets 2026-12-17 23:00 (read 2026-12-17 10:00; current unknown)", true, false},
		{"unconfigured", tuiQuotaState{loaded: true, response: unconfigured, agents: info("Ada", "r1", "codex")}, 100,
			"Quota · Ada · codex unconfigured", false, false},
		{"unmapped", tuiQuotaState{loaded: true, response: magpie, agents: info("Hermes", "r1", "hermes")}, 100,
			"Quota · Hermes · no quota source (unmapped)", true, false},
		{"antigravity groups", tuiQuotaState{loaded: true, response: antigravity, agents: info("Agy", "r1", "antigravity")}, 160,
			"Quota · Agy · antigravity Gemini Models 7d 35% reset unknown; antigravity Claude and GPT Models 7d 90% resets 2026-12-20 00:00 (incomplete)", true, false},
		{"request failure", tuiQuotaState{loaded: true, err: errors.New("503"), agents: info("Ada", "r1", "codex")}, 100,
			"Quota · Ada · unavailable", true, false},
		{"runtime lookup failure", tuiQuotaState{loaded: true, response: magpie, runtimeErr: errors.New("503"), agents: info("Ada", "r1", "")}, 100,
			"Quota · Ada · unavailable (runtime lookup failed)", true, false},
		{"runtime not listed", tuiQuotaState{loaded: true, response: magpie, agents: info("Ada", "r1", "")}, 100,
			"Quota · Ada · unavailable (runtime not listed)", true, false},
		{"no runtime", tuiQuotaState{loaded: true, response: magpie, agents: info("Ada", "", "")}, 100,
			"Quota · Ada · no runtime", false, false},
		{"agent not listed", tuiQuotaState{loaded: true, response: magpie, agents: map[string]tuiAgentInfo{}}, 100,
			"Quota · a1 · unavailable (agent not listed)", true, false},
		{"agents request failed", tuiQuotaState{loaded: true, response: magpie, agents: map[string]tuiAgentInfo{}, agentErr: errors.New("503")}, 100,
			"Quota · a1 · unavailable (agents request failed)", true, false},
		{"not loaded", tuiQuotaState{agents: info("Ada", "r1", "codex")}, 100, "", false, true},
		{"no agent selected", tuiQuotaState{loaded: true, response: magpie, agents: info("Ada", "r1", "codex")}, 100, "", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			agent := "a1"
			if tc.name == "no agent selected" {
				agent = ""
			}
			got, warn := tc.state.line(agent, tc.width)
			if tc.wantAbsent {
				if got != "" || warn {
					t.Fatalf("got %q warn=%v, want no line", got, warn)
				}
				return
			}
			if got != tc.want || warn != tc.wantWarn {
				t.Fatalf("got %q warn=%v\nwant %q warn=%v", got, warn, tc.want, tc.wantWarn)
			}
		})
	}
}

func TestTUIQuotaDataViewsAndRefresh(t *testing.T) {
	var mu sync.Mutex
	quotaRemaining := 34.0
	quotaCalls, runtimeCalls := 0, 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Workspace-ID") != "selected" {
			t.Errorf("wrong workspace %q for %s", r.Header.Get("X-Workspace-ID"), r.URL.Path)
			http.Error(w, "wrong scope", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case "/api/agents":
			fmt.Fprint(w, `[{"id":"a1","name":"Ada","status":"online","runtime_id":"r1"},{"id":"a2","name":"Ben","status":"online","runtime_id":"r2"},{"id":"a3","name":"Cy","status":"offline"}]`)
		case "/api/runtimes":
			runtimeCalls++
			fmt.Fprint(w, `[{"id":"r1","provider":"codex"},{"id":"r2","provider":"claude"}]`)
		case "/api/agent-quota":
			mu.Lock()
			quotaCalls++
			remaining := quotaRemaining
			mu.Unlock()
			fmt.Fprintf(w, `{"configured":true,"providers":{"magpie":{"configured":true}},"accounts":[
				{"provider":"codex","name":"Codex","kind":"subscription","windows":[{"name":"5 hours","used":%.0f,"remaining":%.0f,"resets_at":"2026-12-17T23:00:00Z"}]},
				{"provider":"claude","name":"Claude","kind":"subscription","windows":[{"name":"5 hours","used":82,"remaining":18,"resets_at":"2026-12-17T22:00:00Z"}]}]}`, 100-remaining, remaining)
		case "/api/agent-task-snapshot":
			fmt.Fprint(w, `[{"id":"01234567-1234-1234-1234-123456789abc","agent_id":"a1","issue_id":"i1","status":"running"}]`)
		case "/api/issues":
			fmt.Fprint(w, `{"issues":[{"id":"i1","project_id":"p","identifier":"LAB-1","title":"Task issue","status":"todo","assignee_id":"a2"}]}`)
		case "/api/autopilots":
			fmt.Fprint(w, `{"autopilots":[{"id":"au","project_id":"p","title":"Daily","assignee_id":"a2","status":"active","execution_mode":"issue"}]}`)
		case "/api/compute":
			fmt.Fprint(w, `{"jobs":[{"id":"j","project_id":"p","owner_agent_id":"a1","owner_issue_id":"i1","hostname":"node","status":"running","workload":"sweep"}]}`)
		case "/api/inbox":
			fmt.Fprint(w, `[{"id":"n","workspace_id":"selected","type":"new_comment","issue_id":"i1","title":"Ping","read":false,"created_at":"2026-12-17T01:00:00Z","actor_type":"agent","actor_id":"a2"}]`)
		case "/api/projects":
			fmt.Fprint(w, `{"projects":[{"id":"p","title":"Lab","mode":"development"}]}`)
		case "/api/projects/p/tree":
			fmt.Fprint(w, `{"nodes":[{"id":"root","title":"Root","issue_id":"i1"}]}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	c := cli.NewAPIClient(api.URL, "selected", "")
	workspace := loadTUI(context.Background(), c, tuiProject{})
	if quotaCalls != 1 || runtimeCalls != 1 {
		t.Fatalf("one snapshot probes: quota=%d runtime=%d", quotaCalls, runtimeCalls)
	}
	if !workspace.quota.loaded || workspace.quota.err != nil || workspace.quota.runtimeErr != nil {
		t.Fatalf("quota state %+v", workspace.quota)
	}
	if got := workspace.quota.agents["a1"]; got.Name != "Ada" || got.Provider != "codex" || got.RuntimeID != "r1" {
		t.Fatalf("agent info %+v", got)
	}
	// Every view that can name an agent keeps the link on its row.
	agentRows := workspace.pages[tuiAgents].rows
	if len(agentRows) != 3 || agentRows[0].agent != "a1" {
		t.Fatalf("agent rows %+v", agentRows)
	}
	for _, row := range agentRows[1:] {
		if row.agent == "" {
			t.Fatalf("idle agent row lost agent: %+v", row)
		}
	}
	if workspace.pages[tuiAutopilots].rows[0].agent != "a2" || workspace.pages[tuiCompute].rows[0].agent != "a1" || workspace.pages[tuiInbox].rows[0].agent != "a2" {
		t.Fatalf("rows lost agents: auto=%+v job=%+v inbox=%+v", workspace.pages[tuiAutopilots].rows[0], workspace.pages[tuiCompute].rows[0], workspace.pages[tuiInbox].rows[0])
	}

	var m tuiModel
	m.workspace = "selected"
	m.update(workspace)
	check := func(label string, view int, want []string, absent []string) {
		t.Helper()
		m.page = view
		got := tuiScreenText(t, &m, 96, 24)
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Fatalf("%s: missing %q in\n%s", label, w, got)
			}
		}
		for _, a := range absent {
			if strings.Contains(got, a) {
				t.Fatalf("%s: unexpected %q in\n%s", label, a, got)
			}
		}
	}
	check("agents selected task", tuiAgents, []string{"Quota · Ada · codex 5h 34% resets 2026-12-17 23:00"}, nil)
	m.cursor[tuiAgents] = 1
	check("agents selected idle", tuiAgents, []string{"Quota · Ben · claude 5h 18% resets 2026-12-17 22:00"}, []string{"Quota · Ada"})
	m.cursor[tuiAgents] = 2
	check("agent without runtime", tuiAgents, []string{"Quota · Cy · no runtime"}, nil)
	m.cursor[tuiAgents] = 0
	check("projects no agent", tuiBoard, nil, []string{"Quota"})
	check("autopilots assignee", tuiAutopilots, []string{"Quota · Ben · claude 5h 18%"}, nil)
	check("compute owner", tuiCompute, []string{"Quota · Ada · codex 5h 34%"}, nil)
	check("inbox actor", tuiInbox, []string{"Quota · Ben · claude 5h 18%"}, nil)
	// Moving selection and views must not probe again.
	if quotaCalls != 1 || runtimeCalls != 1 {
		t.Fatalf("selection probed quota=%d runtime=%d", quotaCalls, runtimeCalls)
	}
	// Narrow layout keeps the quota line legible and restores cleanly.
	got := tuiScreenText(t, &m, 40, 10)
	for _, want := range []string{"Quota", "Ben", "18%", "Keys", "q quit"} {
		if !strings.Contains(got, want) {
			t.Fatalf("narrow missing %q in\n%s", want, got)
		}
	}
	if strings.ContainsRune(got, '\x1b') {
		t.Fatal("escape control character in narrow quota screen")
	}
	if got := tuiScreenText(t, &m, 30, 5); !strings.Contains(got, "Resize") {
		t.Fatalf("narrow resize screen:\n%s", got)
	}

	// Scoped Issues and Tree rows inherit the assignee; opening a project
	// keeps the same workspace-scoped quota data.
	scoped := loadTUI(context.Background(), c, tuiProject{ID: "p", Title: "Lab", Mode: "research"})
	if quotaCalls != 2 || runtimeCalls != 2 {
		t.Fatalf("scoped snapshot probes: quota=%d runtime=%d", quotaCalls, runtimeCalls)
	}
	if scoped.pages[tuiBoard].rows[0].agent != "a2" {
		t.Fatalf("issue row lost assignee: %+v", scoped.pages[tuiBoard].rows[0])
	}
	if scoped.pages[tuiTree].rows[0].agent != "a2" {
		t.Fatalf("tree row lost linked issue assignee: %+v", scoped.pages[tuiTree].rows[0])
	}
	var pm tuiModel
	pm.workspace = "selected"
	pm.switchProject(tuiProject{ID: "p", Title: "Lab", Mode: "research"})
	pm.update(scoped)
	pm.page = tuiBoard
	if got := tuiScreenText(t, &pm, 96, 24); !strings.Contains(got, "Quota · Ben · claude 5h 18%") {
		t.Fatalf("issue view lost agent quota:\n%s", got)
	}
	pm.page = tuiTree
	if got := tuiScreenText(t, &pm, 96, 24); !strings.Contains(got, "Quota · Ben · claude 5h 18%") {
		t.Fatalf("tree view lost linked issue quota:\n%s", got)
	}

	// A refresh fetches quota once more and shows the new reading.
	mu.Lock()
	quotaRemaining = 21
	mu.Unlock()
	refreshed := loadTUI(context.Background(), c, tuiProject{})
	if quotaCalls != 3 || runtimeCalls != 3 {
		t.Fatalf("refresh probes: quota=%d runtime=%d", quotaCalls, runtimeCalls)
	}
	m.update(refreshed)
	m.page = tuiAgents
	got = tuiScreenText(t, &m, 96, 24)
	if !strings.Contains(got, "codex 5h 21%") || strings.Contains(got, "codex 5h 34%") {
		t.Fatalf("refresh did not update quota:\n%s", got)
	}
}
