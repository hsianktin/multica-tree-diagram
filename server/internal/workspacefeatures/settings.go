// Package workspacefeatures reads the workspace settings bag owned by the web
// Settings → Features tab. Workspace settings is free-form JSONB, so every
// reader here is deliberately tolerant: unknown or malformed values fall back
// to the server default instead of breaking API requests.
package workspacefeatures

import (
	"encoding/json"
	"math"
	"strings"
	"time"
)

const (
	DefaultResearchFrontWindowMinutes = 15
	MaxResearchFrontWindowMinutes     = 24 * 60
)

type ProjectFiles struct {
	// Folders maps a project id to a folder relative to
	// MULTICA_PROJECT_FILES_ROOT. Missing entries use workspace/project.
	Folders map[string]string `json:"folders"`
}

type StatusBar struct {
	HiddenQuota []string `json:"hidden_quota"`
}

type Research struct {
	ChatHistoryLimit   *int64 `json:"chat_history_limit"`
	DefaultProjectMode string `json:"default_project_mode"`
	FrontWindowMinutes *int   `json:"front_window_minutes"`
	PersonalDaemonID   string `json:"personal_daemon_id"`
}

type Settings struct {
	ProjectFiles ProjectFiles `json:"project_files"`
	StatusBar    StatusBar    `json:"status_bar"`
	Research     Research     `json:"research"`
}

func Read(raw []byte) Settings {
	var s Settings
	if len(raw) == 0 {
		return s
	}
	var root struct {
		Features json.RawMessage `json:"features"`
	}
	if json.Unmarshal(raw, &root) != nil || len(root.Features) == 0 {
		return s
	}
	_ = json.Unmarshal(root.Features, &s)
	return s
}

// NormalizeProjectFilesFolder applies the same publication rules as the file
// browser. Empty is not a valid explicit folder; callers use that to mean the
// default mount. Hidden segments, node_modules, backslashes, absolute paths
// and traversal are rejected.
func NormalizeProjectFilesFolder(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "/") || strings.ContainsAny(raw, "\\\x00") {
		return "", false
	}
	parts := strings.Split(raw, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || strings.HasPrefix(part, ".") || strings.EqualFold(part, "node_modules") {
			return "", false
		}
	}
	return strings.Join(parts, "/"), true
}

// ProjectFilesFolder returns a validated folder for projectID, or "" when the
// workspace has no explicit valid override and the default mount applies.
func (s Settings) ProjectFilesFolder(projectID string) string {
	folder, ok := NormalizeProjectFilesFolder(s.ProjectFiles.Folders[projectID])
	if !ok {
		return ""
	}
	return folder
}

func (s Settings) DefaultProjectMode() string {
	if s.Research.DefaultProjectMode == "research" {
		return "research"
	}
	return "development"
}

// ResearchFrontWindow returns the workspace's Active Front activity window,
// falling back to fallback when unset or invalid.
func (s Settings) ResearchFrontWindow(fallback time.Duration) time.Duration {
	if s.Research.FrontWindowMinutes == nil {
		return fallback
	}
	minutes := *s.Research.FrontWindowMinutes
	if minutes < 1 || minutes > MaxResearchFrontWindowMinutes {
		return fallback
	}
	return time.Duration(minutes) * time.Minute
}

// ResearchPersonalDaemonID returns the workspace override for the daemon that
// may run research nodes without a human originator, if any.
func (s Settings) ResearchPersonalDaemonID() string {
	return strings.TrimSpace(s.Research.PersonalDaemonID)
}

// ResearchChatHistoryLimit returns the workspace override for direct Research
// chat excerpts. Zero is an explicit opt-out.
func (s Settings) ResearchChatHistoryLimit(fallback int32) int32 {
	limit := s.Research.ChatHistoryLimit
	if limit == nil || *limit < 0 || *limit > math.MaxInt32 {
		return fallback
	}
	return int32(*limit)
}
