package execenv

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestResearchTreeBrief(t *testing.T) {
	for name, ctx := range map[string]TaskContextForEnv{
		"chat":      {ChatSessionID: "chat"},
		"main":      {IssueID: "manager", IsMainQuestion: true},
		"issue":     {IssueID: "issue"},
		"node":      {IssueID: "issue", NodeID: "node"},
		"manager":   {IssueID: "manager", IsProjectManager: true},
		"autopilot": {AutopilotRunID: "auto"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx.ProjectID = "project-1"
			ctx.ProjectMode = "research"
			brief := composeRuntimeContext("codex", ctx).Render()
			guide := AgentGuide("research", ctx.ProjectID)
			for _, startup := range []string{brief, buildMetaSkillContentSlim("pi", ctx)} {
				if !strings.Contains(startup, "multica guide research project-1") || !strings.Contains(startup, "active_jobs") || strings.Contains(startup, "multica project tree create") || strings.Contains(startup, "multica project reports schedule") {
					t.Error("expected safety and discovery, no mutation recipes")
				}
			}
			for _, command := range []string{"list", "create", "branch", "run", "messages", "sync", "conclude", "reopen", "summary"} {
				if strings.Count(guide, "multica project tree "+command+" project-1") != 1 {
					t.Errorf("expected one %s example with the active project", command)
				}
			}
			for _, op := range []string{"list", "get", "search", "create"} {
				if !strings.Contains(guide, "multica project consensus "+op+" project-1") {
					t.Errorf("missing consensus %s guidance", op)
				}
			}
			for _, op := range []string{"reports list", "reports get", "reports create", "reports schedule", "files list", "files download", "files save", "files attach"} {
				if strings.Count(guide, "multica project "+op+" project-1") != 1 {
					t.Errorf("missing or duplicated %s guidance", op)
				}
			}
			if !strings.Contains(guide, "--relation SUBSET") || !strings.Contains(guide, "--evidence") || !strings.Contains(brief, "next authorized step") || !strings.Contains(brief, "incomplete proof leaves the question open") {
				t.Error("missing continuation and evidence rules")
			}
			if strings.Contains(brief, "multica issue create --title") || strings.Contains(brief, "## Sub-issue Creation") {
				t.Error("Research brief directed new work to standalone issues")
			}
			for _, mode := range []string{"development", "", "unknown"} {
				ctx.ProjectMode = mode
				dev := composeRuntimeContext("codex", ctx).Render()
				if mode == "development" && !strings.Contains(dev, "multica project files list project-1") {
					t.Error("missing Development Files")
				}
				if strings.Contains(dev, "multica project tree") || strings.Contains(dev, "multica project reports") {
					t.Errorf("tree commands leaked into %q", mode)
				}
			}
		})
	}
	for _, id := range []string{"", "invalid id"} {
		if ProjectCLIGuidance(id, "research") != "" {
			t.Errorf("rendered commands without a safe project ID: %q", id)
		}
	}
}

func TestProjectContextTellsAgentsToKeepTheProjectHomeCurrent(t *testing.T) {
	var b strings.Builder
	writeProjectContext(&b, TaskContextForEnv{ProjectID: "11111111-2222-4333-8444-555555555555", ProjectTitle: "multica"})
	out := b.String()
	if strings.Contains(out, "multica project home link add") || !strings.Contains(out, "multica guide project 11111111-2222-4333-8444-555555555555") || !strings.Contains(out, "update the Home in the same turn") {
		t.Fatal("expected only the Home policy and guide pointer at startup")
	}
	out += AgentGuide("project", "11111111-2222-4333-8444-555555555555")
	for _, want := range []string{
		"### Project Home",
		"`multica project home 11111111-2222-4333-8444-555555555555`",
		"multica project home link add 11111111-2222-4333-8444-555555555555 --section downloads",
		"multica project home brief 11111111-2222-4333-8444-555555555555 --file ./brief.md",
		"multica project home cover 11111111-2222-4333-8444-555555555555",
		"multica project resource add 11111111-2222-4333-8444-555555555555 --type link",
		"multica project resource list|update|remove 11111111-2222-4333-8444-555555555555",
		"update the Home in the same turn",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("brief missing %q\n---\n%s", want, out)
		}
	}
}

func TestProjectHomeBlockNeedsAProject(t *testing.T) {
	var b strings.Builder
	writeProjectContext(&b, TaskContextForEnv{ProjectResources: []ProjectResourceForEnv{{ResourceType: "github_repo"}}})
	if strings.Contains(b.String(), "### Project Home") {
		t.Fatalf("no project id, no Home block:\n%s", b.String())
	}
	b.Reset()
	writeProjectHome(&b, "not a token; rm -rf", nil)
	if b.Len() != 0 {
		t.Fatalf("unsafe id must not be rendered: %q", b.String())
	}
}

func TestProjectContextListsHomeLinks(t *testing.T) {
	var b strings.Builder
	writeProjectContext(&b, TaskContextForEnv{
		ProjectID: "11111111-2222-4333-8444-555555555555",
		ProjectHomeLinks: []ProjectHomeLinkSectionForEnv{{
			ID:    "downloads",
			Title: "Download Multica desktop 0.1.5",
			Items: []ProjectHomeLinkForEnv{
				{Label: "Linux AppImage", URL: "https://example.test/Multica-0.1.5.AppImage", Note: "x86_64"},
				{URL: "https://example.test/Multica-0.1.5-win.zip"},
			},
		}},
	})
	out := b.String()
	for _, want := range []string{
		"The Home links to",
		"- Download Multica desktop 0.1.5 (section `downloads`):",
		"  - Linux AppImage: https://example.test/Multica-0.1.5.AppImage (x86_64)",
		"  - https://example.test/Multica-0.1.5-win.zip: https://example.test/Multica-0.1.5-win.zip",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("brief missing %q\n---\n%s", want, out)
		}
	}
	b.Reset()
	writeProjectContext(&b, TaskContextForEnv{ProjectID: "11111111-2222-4333-8444-555555555555"})
	if strings.Contains(b.String(), "The Home links to") {
		t.Fatalf("no links, no list:\n%s", b.String())
	}
}

func TestProjectContextRendersLinkNoteAndHostResources(t *testing.T) {
	long := "Run the bridge before editing TODO.md.\n\n" + strings.Repeat("Details. ", 100)
	var b strings.Builder
	writeProjectContext(&b, TaskContextForEnv{
		ProjectID: "p1",
		ProjectResources: []ProjectResourceForEnv{
			{ID: "r1", ResourceType: "link", Label: "Grafana", ResourceRef: []byte(`{"url":"https://grafana.test/d/x","kind":"dashboard","note":"p99 latency"}`)},
			{ID: "r2", ResourceType: "note", Label: "Deploy rule", ResourceRef: []byte(`{"text":"Never push to GitHub."}`)},
			{ID: "r3", ResourceType: "note", ResourceRef: []byte(`{"text":` + jsonString(long) + `}`)},
			{ID: "r4", ResourceType: "host", Label: "build box", ResourceRef: []byte(`{"host":"demo1","user":"xt","workdir":"/mnt/storage/x","note":"62 GB RAM"}`)},
		},
	})
	out := b.String()
	for _, want := range []string{
		"- **Link (dashboard)**: https://grafana.test/d/x — Grafana. p99 latency",
		"- **Deploy rule**: Never push to GitHub.",
		"- **Note** (note, ",
		"resource `r3` in `.multica/project/resources.json`): Run the bridge before editing TODO.md.",
		"- **Host**: `ssh xt@demo1`, work in `/mnt/storage/x` — build box. 62 GB RAM",
		"Notes are standing instructions",
		"Hosts are machines this project may use",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("brief missing %q\n---\n%s", want, out)
		}
	}
	if strings.Contains(out, "Details. Details.") {
		t.Errorf("a long note must not be inlined:\n%s", out)
	}
}

func jsonString(s string) string {
	data, _ := json.Marshal(s)
	return string(data)
}

func TestManagerRuntimeBriefUsesOnlyIdentityAndCoordinationRules(t *testing.T) {
	brief := buildMetaSkillContentSlim("pi", TaskContextForEnv{
		IsProjectManager:   true,
		AgentInstructions:  "manager identity canary",
		WorkspaceContext:   strings.Repeat("workspace canary ", 1000),
		ProjectDescription: strings.Repeat("project canary ", 1000),
		ProjectID:          "project",
		ProjectTitle:       "project title canary",
	})
	if !strings.Contains(brief, "manager identity canary") || !strings.Contains(brief, "--content-file") {
		t.Fatal("manager runtime brief lost identity or comment delivery instructions")
	}
	if len(brief) > 2048 || strings.Contains(brief, "workspace canary") || strings.Contains(brief, "project title canary") {
		t.Fatalf("manager runtime brief loaded unrelated context: %d bytes", len(brief))
	}
}

func TestDevelopmentParentContinuation(t *testing.T) {
	brief := composeRuntimeContext("codex", TaskContextForEnv{IssueID: "parent", ProjectID: "dev", ProjectMode: "development"}).Render()
	for _, want := range []string{"verify its evidence", "next authorized step", "multica issue runs <id>", "Keep the parent open", "who can unblock", "when it enters review or reaches done"} {
		if !strings.Contains(brief, want) {
			t.Errorf("missing parent instruction %q", want)
		}
	}
}

func TestResearchIssueHistoryIsOnDemand(t *testing.T) {
	for _, mode := range []string{"research", "development"} {
		ctx := TaskContextForEnv{IssueID: "issue", ProjectID: "project", ProjectMode: mode}
		for _, brief := range []string{composeRuntimeContext("codex", ctx).Render(), buildMetaSkillContentSlim("pi", ctx)} {
			if strings.Contains(brief, "always run the scan") != (mode == "development") ||
				strings.Contains(brief, "Expand only relevant history") != (mode == "research") {
				t.Fatalf("wrong %s history policy in %s", mode, brief)
			}
		}
	}
}

func TestProgressiveBriefKeepsPolicyAndDefersRecipes(t *testing.T) {
	for _, mode := range []string{"development", "research"} {
		for _, chat := range []bool{false, true} {
			ctx := TaskContextForEnv{ProjectMode: mode, ProjectID: "11111111-2222-4333-8444-555555555555", ProjectDescription: "Preserve this project policy."}
			budget := 15000
			if chat {
				ctx.ChatSessionID = "chat"
				budget = 6000
			} else {
				ctx.IssueID = "issue"
			}
			brief := buildMetaSkillContent("codex", ctx)
			size := len([]rune(brief))
			t.Logf("mode=%s chat=%v chars=%d", mode, chat, size)
			if size > budget || !strings.Contains(brief, ctx.ProjectDescription) || !strings.Contains(brief, "multica guide project") || strings.Contains(brief, "--artifact-root") || strings.Contains(brief, "multica project home cover") {
				t.Errorf("unexpected %s brief (chat=%v, %d characters)", mode, chat, size)
			}
			if chat && strings.Contains(brief, "multica issue assign <id>") {
				t.Error("chat leaked issue command catalog")
			}
		}
	}
}
