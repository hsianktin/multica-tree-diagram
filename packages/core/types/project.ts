export type ProjectStatus = "planned" | "in_progress" | "paused" | "completed" | "cancelled";

export type ProjectPriority = "urgent" | "high" | "medium" | "low" | "none";

export type ProjectMode = "development" | "research";

export interface Project {
  id: string;
  workspace_id: string;
  title: string;
  description: string | null;
  icon: string | null;
  status: ProjectStatus;
  priority: ProjectPriority;
  mode?: ProjectMode;
  lead_type: "member" | "agent" | null;
  lead_id: string | null;
  /** Absent when reading from a server that predates project manager settings. */
  manager_agent_id?: string | null;
  /** Hidden issue that owns the manager's persistent run context and log. */
  manager_issue_id?: string | null;
  default_node_manager_agent_id?: string | null;
  // Calendar days ("YYYY-MM-DD"), no time-of-day or timezone — same contract as
  // issue.start_date / issue.due_date.
  start_date: string | null;
  due_date: string | null;
  created_at: string;
  updated_at: string;
  issue_count: number;
  done_count: number;
  resource_count: number;
  mode_mapping?: Array<{ action: string; title?: string; issue?: string; node?: string; target?: string; reason?: string }>;
}

export interface CreateProjectRequest {
  title: string;
  description?: string;
  icon?: string;
  status?: ProjectStatus;
  priority?: ProjectPriority;
  mode?: ProjectMode;
  lead_type?: "member" | "agent";
  lead_id?: string;
  start_date?: string;
  due_date?: string;
  // Resources to attach in the same transaction as the project. Server returns
  // 4xx (and rolls back) if any one is invalid or duplicate.
  resources?: CreateProjectResourceRequest[];
}

export interface UpdateProjectRequest {
  default_node_manager_agent_id?: string | null;
  title?: string;
  description?: string | null;
  icon?: string | null;
  status?: ProjectStatus;
  priority?: ProjectPriority;
  mode?: ProjectMode;
  lead_type?: "member" | "agent" | null;
  lead_id?: string | null;
  // Omit the key to leave the date untouched; send null (or "") to clear it.
  start_date?: string | null;
  due_date?: string | null;
}

export interface ListProjectsResponse {
  projects: Project[];
  total: number;
}

// ProjectResource is a typed pointer from a project to an external resource.
// The resource_ref shape depends on resource_type. New types add a case in
// validateAndNormalizeResourceRef on the server and a renderer in the UI.
//
// Known types (UI must default-case unknown server-side additions):
//   - github_repo: cloud-side git checkout, ref = { url, ref?, default_branch_hint? }
//   - local_directory: agent execution on a specific daemon,
//     ref = { local_path, daemon_id, label?, execution_mode? }
//   - link: docs, a dashboard, a running service…, ref = { url, kind?, note? }
//   - note: standing text every agent in the project reads, ref = { text }
//   - host: a machine agents may use, ref = { host, user?, workdir?, note? }
export type ProjectResourceType =
  | "github_repo"
  | "local_directory"
  | "link"
  | "note"
  | "host";

export interface LinkResourceRef {
  url: string;
  /** Free hint: docs, dashboard, design, service, download… */
  kind?: string;
  note?: string;
}

export interface NoteResourceRef {
  text: string;
}

export interface HostResourceRef {
  /** ssh alias, hostname or address — never credentials. */
  host: string;
  user?: string;
  workdir?: string;
  note?: string;
}

export interface GithubRepoResourceRef {
  url: string;
  ref?: string;
  default_branch_hint?: string;
}

/**
 * How tasks sharing one local directory are executed.
 *
 * - `in_place`: the agent works directly in the user's directory and tasks run
 *   one at a time — a second task waits in `waiting_local_directory`. Edits
 *   land in the user's working copy.
 * - `worktree`: each task gets its own git worktree of that repo inside the
 *   runtime's workspace, so tasks run concurrently and deliver their work as an
 *   `agent/<agent>/<task>` branch instead of touching the working copy.
 *
 * Absent means `in_place`: resources created before the mode existed keep their
 * original behavior, so this is optional rather than defaulted on the server.
 */
export type LocalDirectoryExecutionMode = "in_place" | "worktree";

export interface LocalDirectoryResourceRef {
  local_path: string;
  daemon_id: string;
  label?: string;
  execution_mode?: LocalDirectoryExecutionMode;
}

export type ProjectResourceRef =
  | GithubRepoResourceRef
  | LocalDirectoryResourceRef
  | LinkResourceRef
  | NoteResourceRef
  | HostResourceRef
  | Record<string, unknown>;

export interface ProjectResource {
  id: string;
  project_id: string;
  workspace_id: string;
  resource_type: ProjectResourceType;
  resource_ref: ProjectResourceRef;
  label: string | null;
  position: number;
  created_at: string;
  created_by: string | null;
}

export interface CreateProjectResourceRequest {
  resource_type: ProjectResourceType;
  resource_ref: ProjectResourceRef;
  label?: string;
  position?: number;
}

// resource_type is immutable server-side; partial-update payload mirrors that.
// Sending only the field(s) you want to change is fine — the server merges
// the request body with the existing row, including resource_ref shortcuts.
export interface UpdateProjectResourceRequest {
  resource_ref?: ProjectResourceRef;
  label?: string | null;
  position?: number;
}

export interface ListProjectResourcesResponse {
  resources: ProjectResource[];
  total: number;
}

/** One revision of a project's manager memory (the latest when revision is omitted). */
export interface ProjectManagerMemory {
  project_id: string;
  /** 0 means the memory has never been written. */
  revision: number;
  body: string;
  editor_type: "member" | "agent" | null;
  editor_id: string | null;
  note: string;
  created_at: string | null;
}

export interface ProjectManagerMemoryRevision {
  revision: number;
  editor_type: "member" | "agent";
  editor_id: string;
  note: string;
  size_bytes: number;
  created_at: string;
}

export interface ListProjectManagerMemoryRevisionsResponse {
  revisions: ProjectManagerMemoryRevision[];
  has_more: boolean;
}
