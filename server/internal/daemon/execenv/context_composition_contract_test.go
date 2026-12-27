package execenv

import (
	"strings"
	"testing"
)

// TestContextCompositionIsolatesAgentsOnOneProject is the first executable
// contract for the layered-composition migration. Both agents must see the
// same owner-scoped workspace/project facts, while agent-owned instructions
// and capability names remain isolated. Keep this test at the pure renderer
// boundary: provider delivery tests separately pin CLAUDE.md/AGENTS.md and
// inline-system-prompt behavior.
func TestContextCompositionIsolatesAgentsOnOneProject(t *testing.T) {
	common := TaskContextForEnv{
		IssueID:            "issue-1",
		WorkspaceContext:   "WORKSPACE_POLICY_CANARY",
		ProjectID:          "project-1",
		ProjectTitle:       "Shared Project",
		ProjectDescription: "PROJECT_FACT_CANARY",
	}

	alpha := common
	alpha.AgentID = "agent-alpha"
	alpha.AgentName = "Alpha"
	alpha.AgentInstructions = "ALPHA_IDENTITY_CANARY"
	alpha.AgentSkills = []SkillContextForEnv{{
		Name:    "Alpha Research",
		Content: "---\nname: alpha-research\ndescription: alpha only\n---\n",
	}}

	beta := common
	beta.AgentID = "agent-beta"
	beta.AgentName = "Beta"
	beta.AgentInstructions = "BETA_IDENTITY_CANARY"
	beta.AgentSkills = []SkillContextForEnv{{
		Name:    "Beta Review",
		Content: "---\nname: beta-review\ndescription: beta only\n---\n",
	}}

	alphaBrief := buildMetaSkillContent("codex", alpha)
	betaBrief := buildMetaSkillContent("codex", beta)

	for name, brief := range map[string]string{"alpha": alphaBrief, "beta": betaBrief} {
		for _, shared := range []string{"WORKSPACE_POLICY_CANARY", "PROJECT_FACT_CANARY", "Shared Project"} {
			if !strings.Contains(brief, shared) {
				t.Errorf("%s brief missing shared project/workspace fact %q", name, shared)
			}
		}
	}

	assertAgentScopedContext(t, "alpha", alphaBrief,
		[]string{"ALPHA_IDENTITY_CANARY", "alpha-research"},
		[]string{"BETA_IDENTITY_CANARY", "beta-review"},
	)
	assertAgentScopedContext(t, "beta", betaBrief,
		[]string{"BETA_IDENTITY_CANARY", "beta-review"},
		[]string{"ALPHA_IDENTITY_CANARY", "alpha-research"},
	)

	// Skill bodies are provider-native, progressively disclosed artifacts.
	// The runtime brief may index an invocable slug, but must not duplicate the
	// skill's description/body into every prompt.
	for name, brief := range map[string]string{"alpha": alphaBrief, "beta": betaBrief} {
		for _, leakedBody := range []string{"alpha only", "beta only"} {
			if strings.Contains(brief, leakedBody) {
				t.Errorf("%s brief copied skill body %q instead of indexing its slug", name, leakedBody)
			}
		}
	}
}

func assertAgentScopedContext(t *testing.T, name, brief string, present, absent []string) {
	t.Helper()
	for _, want := range present {
		if !strings.Contains(brief, want) {
			t.Errorf("%s brief missing its agent-scoped value %q", name, want)
		}
	}
	for _, forbidden := range absent {
		if strings.Contains(brief, forbidden) {
			t.Errorf("%s brief leaked another agent's value %q", name, forbidden)
		}
	}
}
