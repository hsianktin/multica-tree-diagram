package handler

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/testutil"
)

type fakeChannelGen struct {
	out    string
	err    error
	prompt string
	calls  int
}

func (f *fakeChannelGen) Enabled() bool { return true }
func (f *fakeChannelGen) GenerateText(_ context.Context, _, system, _ string) (string, error) {
	f.calls++
	f.prompt = system
	return f.out, f.err
}

func TestDominantLanguage(t *testing.T) {
	cases := map[string]string{
		"把 demo1 的磁盘清理一下，别动 /mnt/storage":                                                 "Chinese",
		"Please clean up the disk on demo1":                                               "English",
		"<!-- td:board=x --> ## Project rule\nThis project maintains local changes only.": "English",
		"ok": "",
		"好":  "Chinese",
	}
	for in, want := range cases {
		if got := dominantLanguage(in); got != want {
			t.Errorf("dominantLanguage(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTranslateInboundGuards(t *testing.T) {
	ctx := context.Background()
	src := "把 `make test` 跑 3 遍，结果发到 https://x.io/r"

	gen := &fakeChannelGen{out: "Run `make test` 3 times and post the results to https://x.io/r."}
	out, ok, _ := translateInbound(ctx, gen, "", src, "English")
	if !ok || !strings.Contains(out, "3 times") {
		t.Fatalf("good translation rejected: %q %v", out, ok)
	}
	if !strings.Contains(gen.prompt, "English") || !strings.Contains(gen.prompt, "academic and concise") {
		t.Errorf("prompt should ask for academic, concise English: %q", gen.prompt)
	}

	for name, bad := range map[string]string{
		"number": "Run `make test` three times and post to https://x.io/r.",
		"code":   "Run make test 3 times and post to https://x.io/r.",
		"link":   "Run `make test` 3 times and post the results.",
	} {
		if _, ok, why := translateInbound(ctx, &fakeChannelGen{out: bad}, "", src, "English"); ok {
			t.Errorf("%s change must be rejected (%s)", name, why)
		}
	}
	if _, ok, _ := translateInbound(ctx, &fakeChannelGen{err: errors.New("down")}, "", src, "English"); ok {
		t.Error("model error must fall back")
	}
	same := &fakeChannelGen{out: "x"}
	if _, ok, why := translateInbound(ctx, same, "", "Please rerun the tests.", "English"); ok || same.calls != 0 || why != "same language" {
		t.Errorf("same-language text must not call the model: ok=%v calls=%d why=%q", ok, same.calls, why)
	}
}

func TestFormatTranslatedReplyKeepsOriginal(t *testing.T) {
	got := formatTranslatedReply("Rerun the tests.", "再跑一遍测试\n顺便看日志", "Chinese")
	for _, want := range []string{"Rerun the tests.", "Translated from Chinese", "> 再跑一遍测试", "> 顺便看日志"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
}

// A Chinese quote-reply on an issue without a project (default English) is
// posted as the English translation with the original underneath.
func TestRouteQuotedReplyTranslatesIntoProjectLanguage(t *testing.T) {
	ctx := context.Background()
	var agentID string
	if err := testPool.QueryRow(ctx, `SELECT id FROM agent WHERE workspace_id = $1 AND name = 'Handler Test Agent'`,
		testWorkspaceID).Scan(&agentID); err != nil {
		t.Fatal(err)
	}
	issueID := dbfx.Issue(t, "translated quoted reply", testutil.Cols{"assignee_type": "agent", "assignee_id": agentID})
	final := dbfx.Comment(t, issueID, "Done.", testutil.Cols{"author_type": "agent", "author_id": agentID})
	instID := dbfx.Insert(t, "channel_installation", testutil.Cols{
		"workspace_id": testWorkspaceID, "agent_id": agentID, "channel_type": "feishu",
		"installer_user_id": testUserID, "config": testutil.Raw(`'{"app_id":"cli_test_translated_reply"}'::jsonb`),
	})
	dbfx.InsertNoID(t, "channel_task_notification", testutil.Cols{
		"installation_id": instID, "channel_type": "feishu", "channel_message_id": "om_translate_test",
		"workspace_id": testWorkspaceID, "task_id": testutil.Raw("gen_random_uuid()"), "issue_id": issueID,
		"agent_id": agentID, "comment_id": final, "recipient_user_id": testUserID,
	}, "installation_id = $1", instID)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)
	dbfx.Cleanup(t, `DELETE FROM comment WHERE issue_id = $1`, issueID)

	prev, prevLang := testHandler.ChannelTranslator, testHandler.ChannelInboundDefaultLanguage
	testHandler.ChannelTranslator = &fakeChannelGen{out: "Please also update the documentation for version 2."}
	testHandler.ChannelInboundDefaultLanguage = "English"
	t.Cleanup(func() { testHandler.ChannelTranslator, testHandler.ChannelInboundDefaultLanguage = prev, prevLang })

	handled, notice, err := testHandler.RouteQuotedReply(ctx, engine.QuotedReplyRequest{
		InstallationID: parseUUID(instID), WorkspaceID: parseUUID(testWorkspaceID), ChannelType: "feishu",
		QuotedMessageID: "om_translate_test", SenderUserID: parseUUID(testUserID), Text: "顺便把第 2 版的文档也更新一下",
	})
	if err != nil || !handled || !strings.Contains(notice, "Translating into English") {
		t.Fatalf("handled=%v notice=%q err=%v", handled, notice, err)
	}
	testHandler.channelReplies.Wait()

	var content string
	if err := testPool.QueryRow(ctx, `SELECT content FROM comment WHERE issue_id = $1 AND id <> $2`, issueID, final).
		Scan(&content); err != nil {
		t.Fatalf("translated comment not posted: %v", err)
	}
	for _, want := range []string{"mention://agent/" + agentID, "Please also update the documentation for version 2.",
		"Translated from Chinese", "> 顺便把第 2 版的文档也更新一下"} {
		if !strings.Contains(content, want) {
			t.Errorf("comment missing %q:\n%s", want, content)
		}
	}
}
