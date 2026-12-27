package workspacefeatures

import (
	"testing"
	"time"
)

func TestReadMalformedSettingsFallBack(t *testing.T) {
	for _, raw := range []string{"", "null", "[]", `{"features":null}`, `{"features":"x"}`, `{"features":{"research":"bad"}}`} {
		s := Read([]byte(raw))
		if got := s.DefaultProjectMode(); got != "development" {
			t.Fatalf("Read(%q).DefaultProjectMode = %q", raw, got)
		}
		if got := s.ResearchFrontWindow(15 * time.Minute); got != 15*time.Minute {
			t.Fatalf("Read(%q).ResearchFrontWindow = %s", raw, got)
		}
		if got := s.ProjectFilesFolder("p1"); got != "" {
			t.Fatalf("Read(%q).ProjectFilesFolder = %q", raw, got)
		}
	}
}

func TestReadFeatureSettings(t *testing.T) {
	s := Read([]byte(`{
		"features": {
			"project_files": {"folders": {"p1": "papers/2026", "p2": "../escape", "p3": "/abs", "p4": "a\\b", "p5": "node_modules/x", "p6": ".git/x", "p7": "ok/."}},
			"status_bar": {"hidden_quota": ["quota:stepfun"]},
			"research": {"default_project_mode": "research", "front_window_minutes": 45, "personal_daemon_id": "  daemon-1  "}
		}
	}`))
	if got := s.ProjectFilesFolder("p1"); got != "papers/2026" {
		t.Fatalf("ProjectFilesFolder(p1) = %q", got)
	}
	for _, id := range []string{"p2", "p3", "p4", "p5", "p6", "p7", "missing"} {
		if got := s.ProjectFilesFolder(id); got != "" {
			t.Fatalf("ProjectFilesFolder(%s) = %q, want empty", id, got)
		}
	}
	if got := s.DefaultProjectMode(); got != "research" {
		t.Fatalf("DefaultProjectMode = %q", got)
	}
	if got := s.ResearchFrontWindow(time.Hour); got != 45*time.Minute {
		t.Fatalf("ResearchFrontWindow = %s", got)
	}
	if got := s.ResearchPersonalDaemonID(); got != "daemon-1" {
		t.Fatalf("ResearchPersonalDaemonID = %q", got)
	}
}

func TestResearchFrontWindowValidation(t *testing.T) {
	for _, minutes := range []int{0, -5, MaxResearchFrontWindowMinutes + 1} {
		s := Settings{Research: Research{FrontWindowMinutes: &minutes}}
		if got := s.ResearchFrontWindow(15 * time.Minute); got != 15*time.Minute {
			t.Fatalf("minutes %d accepted: got %s", minutes, got)
		}
	}
	max := MaxResearchFrontWindowMinutes
	s := Settings{Research: Research{FrontWindowMinutes: &max}}
	if got := s.ResearchFrontWindow(time.Minute); got != 24*time.Hour {
		t.Fatalf("max window = %s", got)
	}
}
