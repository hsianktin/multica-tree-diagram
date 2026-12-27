package protocol

// ContextPackEntry is one consensus entity injected into a node run.
type ContextPackEntry struct {
	ID           string   `json:"id"`
	Type         string   `json:"type"` // LEMMA or DEAD_END
	Title        string   `json:"title"`
	Summary      string   `json:"summary"`
	Status       string   `json:"status"`
	SourceNodeID string   `json:"source_node_id,omitempty"`
	Relation     string   `json:"relation"` // self, ancestor, descendant, project, semantic
	Similarity   *float64 `json:"similarity,omitempty"`
}

// ContextPack is the consensus a proposition node run starts with (ISS-11,
// PRD REQ-602). NodeID is empty when the task is not linked to a node; the
// lists are then empty and nothing is injected.
type ContextPack struct {
	ProjectID string `json:"project_id,omitempty"`
	NodeID    string `json:"node_id,omitempty"`
	NodeTitle string `json:"node_title,omitempty"`
	TaskID    string `json:"task_id,omitempty"`
	// Semantic reports whether similarity scores were available. Without
	// them, selection uses only explicit node links and project-wide entries.
	Semantic  bool               `json:"semantic"`
	Lemmas    []ContextPackEntry `json:"lemmas"`
	DeadEnds  []ContextPackEntry `json:"dead_ends"`
	EntityIDs []string           `json:"entity_ids"`
}
