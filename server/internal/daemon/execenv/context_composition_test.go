package execenv

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestContextCompositionManifestIsRedactedAndDeterministic(t *testing.T) {
	ctx := TaskContextForEnv{
		AgentID:            "agent-alpha",
		AgentName:          "Alpha",
		AgentInstructions:  "SECRET_AGENT_INSTRUCTION",
		WorkspaceContext:   "SECRET_WORKSPACE_POLICY",
		ProjectID:          "project-1",
		ProjectTitle:       "Shared project",
		ProjectDescription: "SECRET_PROJECT_FACT",
		AgentSkills: []SkillContextForEnv{{
			Name:    "Research Skill",
			Content: "---\nname: research-skill\ndescription: SECRET_SKILL_BODY\n---\nSECRET_SKILL_BODY",
		}},
		MCPServerNames:      []string{"zotero", "papers", "papers", ""},
		PriorSessionResumed: true,
	}

	first := composeRuntimeContext("codex", ctx)
	second := composeRuntimeContext("codex", ctx)
	firstJSON, err := first.ManifestJSON()
	if err != nil {
		t.Fatal(err)
	}
	secondJSON, err := second.ManifestJSON()
	if err != nil {
		t.Fatal(err)
	}
	if string(firstJSON) != string(secondJSON) {
		t.Fatal("identical inputs produced different manifests")
	}
	for _, secret := range []string{"SECRET_AGENT_INSTRUCTION", "SECRET_WORKSPACE_POLICY", "SECRET_PROJECT_FACT", "SECRET_SKILL_BODY"} {
		if strings.Contains(string(firstJSON), secret) {
			t.Errorf("manifest leaked source body %q", secret)
		}
	}
	if !strings.Contains(string(firstJSON), `"skills": [`) || !strings.Contains(string(firstJSON), `"research-skill"`) {
		t.Errorf("manifest lost bound skill name: %s", firstJSON)
	}
	if !strings.Contains(string(firstJSON), `"mcp_servers": [`) || !strings.Contains(string(firstJSON), `"papers"`) || !strings.Contains(string(firstJSON), `"zotero"`) {
		t.Errorf("manifest lost redacted MCP inventory: %s", firstJSON)
	}
	if strings.Count(string(firstJSON), `"papers"`) != 1 {
		t.Errorf("manifest did not deduplicate MCP names: %s", firstJSON)
	}
}

func TestContextCompositionPreservesProviderBriefAndRecordsDeliveryDifference(t *testing.T) {
	ctx := TaskContextForEnv{IssueID: "issue-1", AgentID: "agent-1", AgentName: "Agent"}
	claude := composeRuntimeContext("claude", ctx)
	codex := composeRuntimeContext("codex", ctx)

	if got, want := claude.Render(), buildMetaSkillContentSlim("claude", ctx); got != want {
		t.Fatal("typed composer changed the established Claude brief")
	}
	if got, want := codex.Render(), buildMetaSkillContentSlim("codex", ctx); got != want {
		t.Fatal("typed composer changed the established Codex brief")
	}
	if claude.Manifest().Layers[0].Delivery == codex.Manifest().Layers[0].Delivery {
		t.Fatalf("provider delivery paths collapsed: claude=%q codex=%q", claude.Manifest().Layers[0].Delivery, codex.Manifest().Layers[0].Delivery)
	}
}

func TestContextCompositionRecordsInlineProviderDelivery(t *testing.T) {
	ctx := TaskContextForEnv{ProviderInlineBrief: true}
	got := composeRuntimeContext("openclaw", ctx).Manifest().Layers[0].Delivery
	if got != "native_file:AGENTS.md+inline_system_prompt" {
		t.Fatalf("inline provider delivery = %q", got)
	}
}

func TestContextCompositionDeduplicatesOnlySameOwnedSource(t *testing.T) {
	c := newContextComposer("codex")
	render := func(b *strings.Builder) { b.WriteString("same body") }
	c.add(layerRuntimeContract, "source-a", "platform", 20, false, render)
	c.add(layerRuntimeContract, "source-a", "platform", 20, false, render)
	c.add(layerRuntimeContract, "source-b", "platform", 20, false, render)
	if got := len(c.layers); got != 2 {
		t.Fatalf("layer count = %d, want 2 (duplicate same source removed, different provenance retained)", got)
	}
}

func TestContextCompositionBoundsSingleLayerWithoutSplittingUTF8(t *testing.T) {
	c := newContextComposer("codex")
	c.add(layerAgentIdentity, "agent:large", "agent", 40, true, func(b *strings.Builder) {
		b.WriteString(strings.Repeat("界", maxContextLayerBytes))
	})
	if got := len(c.layers[0].Body); got > maxContextLayerBytes {
		t.Fatalf("bounded layer = %d bytes, max = %d", got, maxContextLayerBytes)
	}
	if !strings.Contains(c.layers[0].Body, "layer truncated at size limit") {
		t.Fatal("bounded layer has no explicit truncation marker")
	}
}

func TestContextCompositionSessionStateChangesManifestNotStableBrief(t *testing.T) {
	base := TaskContextForEnv{IssueID: "issue-1", AgentID: "agent-1", AgentName: "Agent"}
	resumed := base
	resumed.PriorSessionResumed = true
	if composeRuntimeContext("codex", base).Render() != composeRuntimeContext("codex", resumed).Render() {
		t.Fatal("session reuse changed the stable provider brief")
	}
	if composeRuntimeContext("codex", base).Manifest().Capabilities.SessionResume {
		t.Fatal("cold manifest reported a resumed session")
	}
	if !composeRuntimeContext("codex", resumed).Manifest().Capabilities.SessionResume {
		t.Fatal("resumed manifest lost continuation state")
	}
}

func TestInjectRuntimeConfigWritesInspectableCompositionManifest(t *testing.T) {
	dir := t.TempDir()
	if _, err := InjectRuntimeConfig(dir, "codex", TaskContextForEnv{AgentID: "agent-1", AgentName: "Agent"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, ContextCompositionManifestRelPath))
	if err != nil {
		t.Fatal(err)
	}
	var manifest ContextCompositionManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatalf("manifest is not valid JSON: %v", err)
	}
	if manifest.Provider != "codex" || manifest.TotalBytes == 0 || len(manifest.Layers) == 0 {
		t.Fatalf("incomplete manifest: %+v", manifest)
	}
}

func TestInjectRuntimeConfigPreservesForeignCompositionManifest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ContextCompositionManifestRelPath)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	const foreign = `{"managed_by":"repository","note":"hands off"}`
	if err := os.WriteFile(path, []byte(foreign), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := InjectRuntimeConfig(dir, "codex", TaskContextForEnv{AgentID: "agent-1"}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != foreign {
		t.Fatalf("foreign manifest was overwritten: %s", got)
	}
}
