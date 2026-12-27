package daemon

import (
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// The receipt records only the current bounded prompt window. Source IDs and
// content digests distinguish new or edited excerpts from previously seen ones.
type researchPromptReceipt struct {
	Project string            `json:"project"`
	Issue   string            `json:"issue"`
	Node    string            `json:"node"`
	Blocks  map[string]string `json:"blocks"`
}

type researchPromptDelta struct {
	previous map[string]string
	next     map[string]string
}

func (r *researchPromptDelta) changed(key, content string) bool {
	if r == nil || key == "" {
		return true
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	r.next[key] = digest
	return r.previous[key] != digest
}

func (r *researchPromptDelta) write(b *strings.Builder, key, content, cleared string) {
	if !r.changed(key, content) {
		return
	}
	if content == "" && r != nil && r.previous[key] != "" {
		content = cleared
	}
	b.WriteString(content)
}

func (r *researchPromptDelta) history(messages []protocol.PropositionHistoryMessage) []protocol.PropositionHistoryMessage {
	if r == nil {
		return messages
	}
	var fresh []protocol.PropositionHistoryMessage
	for _, m := range messages {
		if m.ID == "" || r.changed("message:"+m.ID, m.Role+"\x00"+m.Content) {
			fresh = append(fresh, m)
		}
	}
	return fresh
}

func researchSessionPrompt(task Task, provider string, opts []PromptOption, previous *researchPromptReceipt) (string, *researchPromptReceipt) {
	switch provider {
	case "codex", "hermes":
		// Both adapters select the resume prompt after their resume RPC.
	default:
		return "", nil
	}
	if len(task.propositionOpening) == 0 || !(taskIsMainQuestion(task) || task.NodeID != "" && taskIsNodeManager(task)) {
		return "", nil
	}
	next := &researchPromptReceipt{Project: task.ProjectID, Issue: task.IssueID, Node: task.NodeID, Blocks: make(map[string]string)}
	delta := &researchPromptDelta{next: next.Blocks}
	if !task.PriorSessionResumeUnavailable && previous != nil &&
		previous.Project == next.Project && previous.Issue == next.Issue && previous.Node == next.Node {
		delta.previous = previous.Blocks
	}

	prompt := BuildPrompt(task, provider, append(opts[:len(opts):len(opts)], func(o *promptOpts) {
		o.research = delta
	})...)
	// The history query returns at most 500 characters per ordinary message.
	// Match it by both stable message ID and excerpt. An opening intervention
	// with other formatting can safely reappear once as a history excerpt.
	for _, m := range task.propositionOpening {
		if m.ID != "" {
			content := []rune(m.Content)
			if len(content) > 500 {
				content = content[:500]
			}
			delta.changed("message:"+m.ID, m.Role+"\x00"+string(content))
		}
	}
	if delta.previous == nil {
		return "", next
	}
	return prompt, next
}
