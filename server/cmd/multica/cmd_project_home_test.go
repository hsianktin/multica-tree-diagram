package main

import (
	"strings"
	"testing"
)

func TestWriteProjectHomeMarkdown(t *testing.T) {
	d := projectHomeDigest{Counts: map[string]int{"done": 1, "in_progress": 1, "cancelled": 1}, Lanes: map[string][]projectHomeIssue{}}
	d.Project.Title = "Launch"
	d.Project.Icon = "🚀"
	d.Project.Status = "in_progress"
	d.Project.Priority = "high"
	d.Project.Description = "Ship it."
	d.Progress.Done, d.Progress.Total, d.Progress.Percent = 1, 2, 50
	d.AgentTime.Days = 30
	d.Lanes["in_progress"] = []projectHomeIssue{{Identifier: "LP-1", Title: "Build", Assignee: "agent:bot"}}
	for i := 0; i < projectHomeLaneLimit+2; i++ {
		d.Lanes["todo"] = append(d.Lanes["todo"], projectHomeIssue{Identifier: "LP-T", Title: "Later"})
	}
	d.Links = []projectHomeLinkSet{{Title: "Download", Items: []projectHomeLink{{Label: "Windows", URL: "https://x/Setup.exe", Note: "x64"}}}}
	d.Crew = []projectHomeCrew{{Name: "agent:bot", Type: "agent", Open: 1, AgentSeconds: 5400, Runs: 3}}

	var b strings.Builder
	writeProjectHomeMarkdown(&b, d)
	out := b.String()

	for _, want := range []string{
		"# 🚀 Launch\n",
		"status: in_progress · priority: high · progress: 1/2 (50%)",
		"done 1 · in_progress 1 · cancelled 1",
		"## in_progress (1)\n- LP-1 Build — agent:bot\n",
		"## todo (12)\n",
		"- … 2 more\n",
		"- agent:bot: 1 open, 1.5h / 3 runs in 30d\n",
		"## Download\n- Windows (x64): https://x/Setup.exe\n",
		"## brief\nShip it.\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("markdown missing %q\n---\n%s", want, out)
		}
	}
	if strings.Contains(out, "## blocked") || strings.Contains(out, "## resources") {
		t.Errorf("empty sections should be omitted\n---\n%s", out)
	}
}

func TestProjectHomeLinkSections(t *testing.T) {
	home := map[string]any{
		"root": map[string]any{"sections": []any{
			map[string]any{"type": "hero"},
			map[string]any{"type": "links", "id": "docs", "title": "Docs"},
			map[string]any{"type": "links", "id": "status", "title": "Status"},
		}},
		"projects": map[string]any{
			"p1": map[string]any{
				"hide": []any{"status"},
				"add":  []any{map[string]any{"type": "links", "id": "downloads", "title": "Download"}},
			},
		},
	}
	var titles []string
	for _, s := range projectHomeLinkSections(home, "p1") {
		titles = append(titles, s["title"].(string))
	}
	if strings.Join(titles, ",") != "Docs,Download" {
		t.Fatalf("p1 link sections = %v", titles)
	}
	if got := len(projectHomeLinkSections(home, "p2")); got != 2 {
		t.Fatalf("p2 should see both shared link sections, got %d", got)
	}
}
