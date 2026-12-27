package lark

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type fakeCompletionTranslator struct {
	enabled bool
	result  string
	err     error
	calls   int
	system  string
	user    string
}

func (f *fakeCompletionTranslator) Enabled() bool { return f.enabled }
func (f *fakeCompletionTranslator) GenerateText(_ context.Context, _, system, user string) (string, error) {
	f.calls++
	f.system, f.user = system, user
	return f.result, f.err
}

func completionFixture(t *testing.T) (*Patcher, *fakePatcherQueries, *fakeAPIClient, events.Event) {
	t.Helper()
	taskID := uuidFromString(t, "11111111-1111-4111-8111-111111111111")
	agentID := uuidFromString(t, "22222222-2222-4222-8222-222222222222")
	issueID := uuidFromString(t, "33333333-3333-4333-8333-333333333333")
	workspaceID := uuidFromString(t, "44444444-4444-4444-8444-444444444444")
	memberID := uuidFromString(t, "55555555-5555-4555-8555-555555555555")
	installationID := uuidFromString(t, "66666666-6666-4666-8666-666666666666")
	q := &fakePatcherQueries{
		task: db.AgentTaskQueue{
			ID: taskID, AgentID: agentID, IssueID: issueID,
			OriginatorUserID: memberID,
		},
		issue: db.Issue{
			ID: issueID, WorkspaceID: workspaceID, Number: 1104,
			Title: "Ship completion notices", CreatorType: "member", CreatorID: memberID,
		},
		agent: db.Agent{ID: agentID, Name: "codex-demo1"},
		memberAgentBinding: db.ChannelUserBinding{
			InstallationID: installationID, WorkspaceID: workspaceID,
			MulticaUserID: memberID, ChannelType: channelTypeFeishu,
			ChannelUserID: "ou_member",
		},
		installation: Installation{
			ID: installationID, WorkspaceID: workspaceID, AgentID: agentID,
			AppID: "cli_agent", Status: string(InstallationActive), Region: string(RegionFeishu),
		},
	}
	api := &fakeAPIClient{}
	p := NewPatcher(q, fakeCredentials{secret: "secret"}, api, PatcherConfig{})
	e := events.Event{
		Type: protocol.EventTaskCompleted, TaskID: uuidString(taskID),
		WorkspaceID: uuidString(workspaceID), Payload: map[string]any{"task_id": uuidString(taskID)},
	}
	return p, q, api, e
}

func TestCompletionNotificationUsesCompletedAgentsBot(t *testing.T) {
	p, q, api, e := completionFixture(t)
	if err := p.sendCompletionNotification(context.Background(), e); err != nil {
		t.Fatalf("sendCompletionNotification: %v", err)
	}
	if len(api.openIDTextSent) != 1 {
		t.Fatalf("proactive sends = %d, want 1", len(api.openIDTextSent))
	}
	got := api.openIDTextSent[0]
	if got.OpenID != "ou_member" {
		t.Errorf("open_id = %q, want ou_member", got.OpenID)
	}
	if got.InstallationID.AppID != q.installation.AppID {
		t.Errorf("app_id = %q, want completed agent app %q", got.InstallationID.AppID, q.installation.AppID)
	}
	for _, want := range []string{"codex-demo1", "#1104", "Quote this message"} {
		if !strings.Contains(got.Text, want) {
			t.Errorf("notification %q missing %q", got.Text, want)
		}
	}
}

func TestCompletionNotificationTranslationAndFailOpen(t *testing.T) {
	p, _, api, e := completionFixture(t)
	translator := &fakeCompletionTranslator{enabled: true, result: "翻译后的通知"}
	p.cfg.CompletionTranslator = translator
	p.cfg.CompletionTranslationPrompt = "Translate to concise Chinese."
	if err := p.sendCompletionNotification(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	if got := api.openIDTextSent[0].Text; got != "翻译后的通知" {
		t.Fatalf("translated text = %q", got)
	}

	api.openIDTextSent = nil
	translator.err = errors.New("model unavailable")
	translator.result = ""
	if err := p.sendCompletionNotification(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	if got := api.openIDTextSent[0].Text; !strings.Contains(got, "#1104") {
		t.Fatalf("failed translation did not fall back: %q", got)
	}
}

func TestCompletionNotificationSkipsChatTasks(t *testing.T) {
	p, q, api, e := completionFixture(t)
	q.task.ChatSessionID = pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	if err := p.sendCompletionNotification(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	if len(api.openIDTextSent) != 0 {
		t.Fatalf("chat task produced %d duplicate completion sends", len(api.openIDTextSent))
	}
}

type fakeNotificationStore struct {
	commentID pgtype.UUID
	report    string
	prefix    string
	slug      string
	recorded  []TaskNotification
}

func (f *fakeNotificationStore) FinalAgentComment(context.Context, pgtype.UUID) (pgtype.UUID, string, error) {
	return f.commentID, f.report, nil
}
func (f *fakeNotificationStore) WorkspaceRef(context.Context, pgtype.UUID) (string, string, error) {
	return f.prefix, f.slug, nil
}
func (f *fakeNotificationStore) RecordNotification(_ context.Context, n TaskNotification) error {
	f.recorded = append(f.recorded, n)
	return nil
}

// Any agent's issue task notifies, through whichever bot the member is bound
// to; the reply route is keyed by the notice's message id and names the
// agent that finished, not the bot's own agent.
func TestCompletionNotificationAnyAgentThroughWorkspaceBot(t *testing.T) {
	p, q, api, e := completionFixture(t)
	q.installation.AgentID = uuidFromString(t, "77777777-7777-4777-8777-777777777777") // the bot belongs to another agent
	store := &fakeNotificationStore{
		commentID: uuidFromString(t, "88888888-8888-4888-8888-888888888888"),
		report:    "Fixed it. Tests pass. Thanks [@Example](mention://member/abc).",
		prefix:    "DEMO1", slug: "demo1",
	}
	p.cfg.Notifications = store
	p.cfg.NotificationLinkBase = "https://multica.example/"
	if err := p.sendCompletionNotification(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	if len(api.openIDTextSent) != 1 {
		t.Fatalf("sends = %d, want 1", len(api.openIDTextSent))
	}
	text := api.openIDTextSent[0].Text
	for _, want := range []string{"codex-demo1", "DEMO1-1104", "https://multica.example/demo1/issues/DEMO1-1104",
		"Fixed it. Tests pass.", "@Example", "Quote this message to reply to codex-demo1"} {
		if !strings.Contains(text, want) {
			t.Errorf("notice missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "mention://") {
		t.Errorf("mention links must be flattened in chat: %s", text)
	}
	if len(store.recorded) != 1 {
		t.Fatalf("recorded = %d, want 1", len(store.recorded))
	}
	rec := store.recorded[0]
	if rec.ChannelMessageID != "om_proactive" || rec.AgentID != q.task.AgentID || rec.CommentID != store.commentID ||
		rec.IssueID != q.issue.ID || rec.RecipientUserID != q.task.OriginatorUserID {
		t.Errorf("route recorded wrongly: %+v", rec)
	}
}

func TestCompletionNotificationFailedTask(t *testing.T) {
	p, _, api, e := completionFixture(t)
	e.Type = protocol.EventTaskFailed
	e.Payload = map[string]any{"task_id": e.TaskID, "error": "runtime offline"}
	if err := p.sendCompletionNotification(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	if got := api.openIDTextSent[0].Text; !strings.Contains(got, "failed") || !strings.Contains(got, "runtime offline") {
		t.Fatalf("failure notice wrong: %s", got)
	}
}

func TestCompletionNotificationSkipsPendingRetry(t *testing.T) {
	p, _, api, e := completionFixture(t)
	e.Type = protocol.EventTaskFailed
	e.Payload = map[string]any{"task_id": e.TaskID, "retry_pending": true}
	p.handleCompletionNotification(e) // returns before spawning a send
	if len(api.openIDTextSent) != 0 {
		t.Fatalf("a failure that will be retried must not notify")
	}
}

func TestCompletionTranslationThatDropsLinkIsRejected(t *testing.T) {
	p, _, api, e := completionFixture(t)
	p.cfg.Notifications = &fakeNotificationStore{prefix: "DEMO1", slug: "demo1"}
	p.cfg.NotificationLinkBase = "https://multica.example"
	p.cfg.CompletionTranslator = &fakeCompletionTranslator{enabled: true, result: "完成了，没有链接"}
	p.cfg.CompletionTranslationPrompt = "Translate to Chinese."
	if err := p.sendCompletionNotification(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	if got := api.openIDTextSent[0].Text; !strings.Contains(got, "https://multica.example/demo1/issues/DEMO1-1104") {
		t.Fatalf("translation without the link must fall back to the original: %s", got)
	}
}

func longReport() string {
	var b strings.Builder
	for i := 1; i <= 60; i++ {
		fmt.Fprintf(&b, "Finding %d: the variance estimate for seed %d is stable.\n\n", i, i)
	}
	b.WriteString("FINAL-CONCLUSION: ship it.")
	return b.String()
}

// A long report is condensed by the model from the whole text, not from a
// pre-cut excerpt, so its conclusions at the end are not lost.
func TestCompletionLongReportIsCondensedFromFullText(t *testing.T) {
	p, _, api, e := completionFixture(t)
	p.cfg.Notifications = &fakeNotificationStore{report: longReport(), prefix: "DEMO1", slug: "demo1"}
	p.cfg.NotificationLinkBase = "https://multica.example"
	tr := &fakeCompletionTranslator{enabled: true,
		result: "结论：ship it 喵。完整报告见 https://multica.example/demo1/issues/DEMO1-1104"}
	p.cfg.CompletionTranslator, p.cfg.CompletionTranslationPrompt = tr, "简洁中文"
	if err := p.sendCompletionNotification(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tr.system, "condense") {
		t.Errorf("long report should ask the model to condense")
	}
	if !strings.Contains(tr.user, "FINAL-CONCLUSION") {
		t.Errorf("the model must see the end of the report, not a 1800-rune excerpt")
	}
	if got := api.openIDTextSent[0].Text; !strings.Contains(got, "ship it 喵") {
		t.Errorf("condensed notice not sent: %s", got)
	}
}

// When the model fails on a long report, the fallback is a clearly marked
// excerpt cut at a paragraph boundary, never a silent mid-sentence cut.
func TestCompletionLongReportFallbackIsMarkedExcerpt(t *testing.T) {
	p, _, api, e := completionFixture(t)
	p.cfg.Notifications = &fakeNotificationStore{report: longReport(), prefix: "DEMO1", slug: "demo1"}
	p.cfg.CompletionTranslator = &fakeCompletionTranslator{enabled: true, err: context.DeadlineExceeded}
	p.cfg.CompletionTranslationPrompt = "简洁中文"
	if err := p.sendCompletionNotification(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	got := api.openIDTextSent[0].Text
	if !strings.Contains(got, "only the beginning is shown") || !strings.Contains(got, "Quote this message") {
		t.Fatalf("fallback must say it is an excerpt and keep the reply hint: %s", got)
	}
	if strings.Contains(got, "is stab …") || strings.Contains(got, "seed 5 is st\n") {
		t.Errorf("excerpt cut mid-sentence: %s", got)
	}
}

func TestClipAtBoundary(t *testing.T) {
	if got := clipAtBoundary("短文本", 10); got != "短文本" {
		t.Errorf("short text changed: %q", got)
	}
	got := clipAtBoundary("第一段结论。\n\n第二段很长很长很长很长很长很长", 14)
	if got != "第一段结论。" {
		t.Errorf("should cut at the paragraph break: %q", got)
	}
}
