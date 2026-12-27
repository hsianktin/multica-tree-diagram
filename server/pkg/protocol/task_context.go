package protocol

// TaskContextSnapshot contains the editable guidance for one running task.
// ProjectID is empty when the task has no applicable project. Repository,
// resource, and capability setup remain fixed for the duration of a run.
type TaskContextSnapshot struct {
	WorkspaceID     string `json:"workspace_id"`
	WorkspacePolicy string `json:"workspace_policy"`
	ProjectID       string `json:"project_id"`
	ProjectMode     string `json:"project_mode,omitempty"`
	ProjectBrief    string `json:"project_brief"`
}
