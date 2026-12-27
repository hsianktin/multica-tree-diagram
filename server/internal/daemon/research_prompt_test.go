package daemon

import (
	"fmt"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func researchChatFixture(node bool) Task {
	task := Task{
		WorkspaceID: "workspace", AgentID: "manager", IssueID: "issue",
		ProjectID: "project", ProjectMode: "research",
		ResearchContext: &protocol.ResearchContext{
			Title: "Research log", Description: "The trial studied the blue cohort.",
			Comments: []protocol.ResearchComment{{ID: "earlier", Content: "A prior decision."}},
		},
	}
	if node {
		task.NodeID = "branch"
		task.ResearchContext.NodeManager = true
		task.ResearchContext.DirectIssue = true
		task.ResearchContext.ChatMemory = "Cohort labels are pseudonyms."
	} else {
		task.ProjectManager = &ProjectManagerData{ProjectID: task.ProjectID, ProjectTitle: "Trial"}
		task.ResearchContext.MainQuestion = true
	}
	return task
}

func TestResearchManagerChatPromptAcrossTenTurns(t *testing.T) {
	for _, provider := range []string{"codex", "hermes"} {
		for _, node := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/node=%t", provider, node), func(t *testing.T) {
				task := researchChatFixture(node)
				var receipt *researchPromptReceipt
				for seq := 1; seq <= 10; seq++ {
					current := protocol.PropositionHistoryMessage{ID: fmt.Sprintf("question-%d", seq), Role: "user", Content: fmt.Sprintf("What did detail %d mean?", seq)}
					task.propositionOpening = []protocol.PropositionHistoryMessage{current}
					if seq > 1 {
						task.PriorSessionID = "same-session"
					}
					if seq == 6 {
						task.PropositionHistory = append(task.PropositionHistory,
							protocol.PropositionHistoryMessage{ID: "outside", Role: "system", Content: "A child shared evidence from node #new."})
						task.ResearchContext.Comments[0].Content = "The earlier decision was revised."
					}
					if node && seq == 8 {
						task.ResearchContext.ChatMemory = ""
					}
					full := BuildPrompt(task, provider)
					warm, next := researchSessionPrompt(task, provider, nil, receipt)
					t.Logf("turn=%d full_bytes=%d resume_bytes=%d", seq, len(full), len(warm))
					if seq == 1 {
						if warm != "" || !strings.Contains(full, "Research log") {
							t.Fatal("initial turn must use full context")
						}
					} else {
						if !strings.Contains(warm, current.Content) || strings.Contains(warm, "Research log") ||
							strings.Contains(warm, "## Research result review") || strings.Contains(warm, fmt.Sprintf("question-%d ", seq-1)) ||
							len(warm) >= len(full) {
							t.Fatalf("bad resumed turn %d: %s", seq, warm)
						}
						if seq == 6 && (!strings.Contains(warm, "node #new") || !strings.Contains(warm, "decision was revised")) {
							t.Fatalf("missing new context: %s", warm)
						}
						if node && seq == 8 && !strings.Contains(warm, "shared node memory has been cleared") {
							t.Fatalf("missing memory removal: %s", warm)
						}
					}
					receipt = next
					task.PropositionHistory = []protocol.PropositionHistoryMessage{current}
				}

				task.PriorSessionResumeUnavailable = true
				if warm, _ := researchSessionPrompt(task, provider, nil, receipt); warm != "" {
					t.Fatal("a known continuity gap must force full context")
				}
				task.PriorSessionResumeUnavailable = false
				task.IssueID = "changed-binding"
				if warm, _ := researchSessionPrompt(task, provider, nil, receipt); warm != "" {
					t.Fatal("a receipt from a different chat must force full context")
				}
				if warm, _ := researchSessionPrompt(task, provider, nil, nil); warm != "" {
					t.Fatal("a session without a receipt must force full context")
				}
				if warm, next := researchSessionPrompt(task, "openclaw", nil, receipt); warm != "" || next != nil {
					t.Fatal("an unverified adapter must receive the full prompt")
				}
			})
		}
	}
}
