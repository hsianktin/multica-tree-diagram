package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

func TestBuildIssuePromptDirectsProjectManagerMemoryCompaction(t *testing.T) {
	task := Task{
		IssueID: "manager-issue", TriggerCommentID: "run-notice", TriggerAuthorType: "system",
		TriggerCommentContent: "<!-- multica:project-manager-event -->\n- Top-level issue completed for lemma A",
		ProjectManager: &ProjectManagerData{
			ProjectID: "11111111-1111-1111-1111-111111111111", ProjectTitle: "Energy bound",
		},
	}
	prompt := BuildPrompt(task, "codex")
	for _, want := range []string{
		"## Project manager role",
		"multica project manager memory get 11111111-1111-1111-1111-111111111111",
		"--expected-revision <revision>",
		"Keep it within 4 KiB",
		"Compact oversized memory when you read it",
		"skip the memory read and write",
		"Automatic notices report top-level Development issues ready for review or completed",
		"> <!-- multica:project-manager-event -->",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "Read the triggering conversation first") || strings.Contains(prompt, "Start by running") {
		t.Fatal("manager prompt should use the current notice and fetch source context selectively")
	}
	if plain := BuildPrompt(Task{ChatSessionID: "chat", ChatMessage: "hi", ProjectManager: task.ProjectManager}, "codex"); strings.Contains(plain, "Project manager role") {
		t.Fatalf("ordinary chat got the manager brief")
	}
}

func TestProjectManagerActivationPolicyChannels(t *testing.T) {
	const heading = "## Project Manager activation policy"
	const markedComment = "<!-- multica:project-manager-event -->\nA worker run completed."
	pm := &ProjectManagerData{ProjectID: "project", ProjectTitle: "Project title canary"}
	for _, tc := range []struct {
		name string
		task Task
		want int
	}{
		{"manual", Task{IssueID: "manager-issue", ProjectManager: pm, TriggerCommentContent: "Review progress"}, 1},
		{"worker completion", Task{IssueID: "manager-issue", ProjectManager: pm, TriggerCommentContent: markedComment}, 1},
		{"failure", Task{IssueID: "manager-issue", ProjectManager: pm, TriggerCommentContent: "Agent run failed"}, 1},
		{"resumed", Task{IssueID: "manager-issue", ProjectManager: pm, PriorSessionID: "previous"}, 1},
		{"fresh fallback", Task{IssueID: "manager-issue", ProjectManager: pm, PriorSessionResumeUnavailable: true}, 1},
		{"ordinary issue with marker", Task{IssueID: "work-issue", TriggerCommentContent: markedComment}, 0},
		{"ordinary chat", Task{ChatSessionID: "chat", ChatMessage: markedComment}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.task.AgentID = "same-agent"
			for _, provider := range []string{"pi", "codebuddy", "codex", "traecli"} {
				isManager := taskIsProjectManager(tc.task)
				if got := strings.Count(BuildPrompt(tc.task, provider), heading); got != 0 {
					t.Fatalf("%s persisted policy in turn prompt", provider)
				}
				dir := t.TempDir()
				ctx := execenv.TaskContextForEnv{IssueID: tc.task.IssueID, ChatSessionID: tc.task.ChatSessionID,
					IsProjectManager: isManager, ProviderInlineBrief: providerNeedsInlineSystemPrompt(provider)}
				native := execenv.ProjectManagerSystemPrompt(provider, isManager)
				// Inject twice in the same workdir, as for a resume/fresh retry.
				for range 2 {
					inline, err := execenv.InjectRuntimeConfig(dir, provider, ctx)
					if err != nil || strings.Contains(inline, heading) {
						t.Fatalf("%s inline fallback must not carry policy: %v", provider, err)
					}
				}
				file := "AGENTS.md"
				if provider == "codebuddy" {
					file = "CODEBUDDY.md"
				}
				brief, err := os.ReadFile(filepath.Join(dir, file))
				if err != nil {
					t.Fatal(err)
				}
				wantNative := 0
				if provider == "pi" || provider == "codebuddy" {
					wantNative = tc.want
				}
				if gotNative, gotFile := strings.Count(native, heading), strings.Count(string(brief), heading); gotNative != wantNative || gotFile != tc.want-wantNative {
					t.Fatalf("%s policy copies: native=%d file=%d, want native=%d file=%d", provider, gotNative, gotFile, wantNative, tc.want-wantNative)
				}
				if trigger := tc.task.TriggerCommentContent; strings.Contains(native, pm.ProjectTitle) || (trigger != "" && strings.Contains(native, trigger)) {
					t.Fatalf("%s attached dynamic state to static policy", provider)
				}
				if tc.want > wantNative {
					ctx.IsProjectManager = false
					if _, err := execenv.InjectRuntimeConfig(dir, provider, ctx); err != nil {
						t.Fatal(err)
					}
					ordinary, err := os.ReadFile(filepath.Join(dir, file))
					if err != nil || strings.Contains(string(ordinary), heading) {
						t.Fatalf("%s retained policy on ordinary workdir reuse: %v", provider, err)
					}
				}
			}
		})
	}
}
