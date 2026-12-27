package protocol

// PropositionHistoryMessage is an excerpt from the conversation bound to a
// claimed project manager or proposition node run.
type PropositionHistoryMessage struct {
	ID      string `json:"id,omitempty"`
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ResearchContext is a read-only view of the other surface at claim time.
// LinkedNodeID never confers a node binding or a delivery receipt.
type ResearchContext struct {
	DirectIssue  bool                        `json:"direct_issue,omitempty"`
	ChatMemory   string                      `json:"chat_memory,omitempty"`
	NodeManager  bool                        `json:"node_manager,omitempty"`
	LinkedNodeID string                      `json:"linked_node_id,omitempty"`
	History      []PropositionHistoryMessage `json:"history,omitempty"`
	MainQuestion bool                        `json:"main_question,omitempty"`
	Title        string                      `json:"title,omitempty"`
	Description  string                      `json:"description,omitempty"`
	Comments     []ResearchComment           `json:"comments,omitempty"`
}

type ResearchComment struct {
	ID         string `json:"id"`
	ParentID   string `json:"parent_id,omitempty"`
	AuthorType string `json:"author_type"`
	AuthorID   string `json:"author_id"`
	Content    string `json:"content"`
}

// NodeChatMemoryKey keeps a relinked issue from supplying the previous
// node's note. Main Agent uses its revisioned project memory instead.
func NodeChatMemoryKey(nodeID string) string {
	return "research.chat." + nodeID
}
