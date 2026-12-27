package main

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/multica-ai/multica/server/internal/cli"
)

type tuiProject struct {
	ID, Title, Mode, Status string
}

func tuiProjects(ctx context.Context, client *cli.APIClient) ([]tuiProject, error) {
	var result struct{ Projects []tuiProject }
	err := client.GetJSON(ctx, "/api/projects?workspace_id="+url.QueryEscape(client.WorkspaceID), &result)
	return result.Projects, err
}

func tuiFindProject(projects []tuiProject, ref string) (tuiProject, error) {
	prefix, err := normalizeUUIDPrefix(ref)
	var match tuiProject
	for _, p := range projects {
		matchesID := err == nil && strings.HasPrefix(compactUUID(p.ID), prefix)
		if !matchesID && !strings.EqualFold(p.Title, ref) {
			continue
		}
		if match.ID != "" {
			return tuiProject{}, fmt.Errorf("ambiguous project %q, use its full ID", ref)
		}
		match = p
	}
	if match.ID == "" {
		return tuiProject{}, fmt.Errorf("project %q not found in this workspace", ref)
	}
	return match, nil
}

func tuiProjectRows(projects []tuiProject, issues []tuiIssue, issueErr error) []tuiRow {
	type counts struct{ open, active, blocked int }
	byID := make(map[string]counts)
	for _, i := range issues {
		c := byID[i.Project]
		c.open++
		switch cmp.Or(i.Category, i.Status) {
		case "in_progress":
			c.active++
		case "blocked":
			c.blocked++
		}
		byID[i.Project] = c
	}
	rows := make([]tuiRow, 0, len(projects))
	for _, p := range projects {
		c := byID[p.ID]
		summary := fmt.Sprintf("%d open  %d in progress  %d blocked", c.open, c.active, c.blocked)
		if issueErr != nil {
			summary = "Issue counts unavailable"
		}
		rows = append(rows, tuiRow{id: p.ID, label: p.Title, status: p.Mode, summary: summary,
			detail: fmt.Sprintf("%s  ·  %s  ·  %s", p.Title, p.Status, shortID(p.ID))})
	}
	return rows
}

type tuiNode struct {
	ID, Title, Status, Summary string
	Parent                     string `json:"parent_node_id"`
	Issue                      string `json:"issue_id"`
	Relation                   string `json:"relation_type"`
	Front                      bool   `json:"is_active_front"`
	Wait                       string `json:"wait_tag"`
}

// Rows are in preorder for j/k and paging. Give leaves every other line
// and center each parent between its outer children.
func tuiTreeRows(nodes []tuiNode, titles map[string]string) []tuiRow {
	children := make(map[string][]tuiNode)
	known := make(map[string]bool)
	for _, n := range nodes {
		known[n.ID] = true
		children[n.Parent] = append(children[n.Parent], n)
	}
	seen := make(map[string]bool)
	rows := make([]tuiRow, 0, len(nodes))
	y := 0
	var visit func(tuiNode, int)
	visit = func(n tuiNode, parent int) {
		if n.ID == "" || seen[n.ID] {
			return
		}
		seen[n.ID] = true
		index := len(rows)
		v := &tuiVertex{node: n, parent: parent, first: -1, last: -1}
		if parent >= 0 {
			p := rows[parent].graph
			v.depth = p.depth + 1
			if p.first < 0 {
				p.first = index
			}
			p.last = index
		}
		relation := n.Relation
		if n.Front {
			relation += " ●"
		}
		detail := cmp.Or(titles[n.Issue], shortID(n.Issue), shortID(n.ID))
		if n.Wait != "" {
			detail += "  ·  " + n.Wait
		}
		if n.Summary != "" {
			detail += "  ·  " + n.Summary
		}
		rows = append(rows, tuiRow{id: n.ID, status: n.Status, label: relation, summary: n.Title, detail: detail, issue: n.Issue, graph: v})
		for _, child := range children[n.ID] {
			visit(child, index)
		}
		if v.first < 0 {
			v.y = y
			y += 2
		} else {
			v.y = (rows[v.first].graph.y + rows[v.last].graph.y) / 2
		}
	}
	for _, n := range nodes {
		if n.Parent == "" || !known[n.Parent] {
			visit(n, -1)
		}
	}
	// Malformed cycles have no root. Break the first back edge.
	for _, n := range nodes {
		visit(n, -1)
	}
	return rows
}
