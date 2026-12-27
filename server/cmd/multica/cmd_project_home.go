package main

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

// project home: the whole project on one screen — the same digest the web
// Home tab shows, shaped for an agent to read before it starts work.

var projectHomeCmd = &cobra.Command{
	Use:   "home <id>",
	Short: "Show a project's overview: progress, active work, crew, brief and resources",
	Args:  exactArgs(1),
	RunE:  runProjectHome,
}

const (
	projectHomePageLimit = 100
	projectHomeMaxIssues = 10000
	projectHomeLaneLimit = 10
	projectHomeDays      = 30
)

// Lanes in reading order: what is moving, what waits on a reviewer, what is
// stuck, what comes next.
var projectHomeLanes = []string{"in_progress", "in_review", "blocked", "todo"}

var projectHomePriorityRank = map[string]int{"urgent": 0, "high": 1, "medium": 2, "low": 3, "none": 4}

type projectHomeIssue struct {
	Identifier string `json:"identifier"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	Priority   string `json:"priority"`
	Assignee   string `json:"assignee,omitempty"`
	UpdatedAt  string `json:"updated_at"`
}

type projectHomeCrew struct {
	Name         string  `json:"name"`
	Type         string  `json:"type"`
	Open         int     `json:"open"`
	Done         int     `json:"done"`
	AgentSeconds float64 `json:"agent_seconds,omitempty"`
	Runs         int     `json:"runs,omitempty"`
}

type projectHomeDigest struct {
	Project struct {
		ID          string `json:"id"`
		Title       string `json:"title"`
		Icon        string `json:"icon,omitempty"`
		Status      string `json:"status"`
		Priority    string `json:"priority"`
		Lead        string `json:"lead,omitempty"`
		StartDate   string `json:"start_date,omitempty"`
		DueDate     string `json:"due_date,omitempty"`
		Description string `json:"description,omitempty"`
	} `json:"project"`
	Progress struct {
		Done    int `json:"done"`
		Total   int `json:"total"`
		Percent int `json:"percent"`
	} `json:"progress"`
	Counts       map[string]int                `json:"counts"`
	Lanes        map[string][]projectHomeIssue `json:"lanes"`
	RecentlyDone []projectHomeIssue            `json:"recently_done"`
	Crew         []projectHomeCrew             `json:"crew"`
	AgentTime    struct {
		Days    int     `json:"days"`
		Seconds float64 `json:"seconds"`
		Runs    int     `json:"runs"`
		Failed  int     `json:"failed"`
	} `json:"agent_time"`
	Resources []string             `json:"resources"`
	Links     []projectHomeLinkSet `json:"links"`
}

type projectHomeLinkSet struct {
	Title string            `json:"title"`
	Items []projectHomeLink `json:"items"`
}

type projectHomeLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
	Note  string `json:"note,omitempty"`
}

func init() {
	projectCmd.AddCommand(projectHomeCmd)
	projectHomeCmd.Flags().String("output", "markdown", "Output format: markdown or json")
}

func issueCategory(issue map[string]any) string {
	if c := strVal(issue, "status_category"); c != "" {
		return c
	}
	return strVal(issue, "status")
}

func runProjectHome(cmd *cobra.Command, args []string) error {
	output, _ := cmd.Flags().GetString("output")
	if output != "markdown" && output != "json" {
		return fmt.Errorf("--output must be markdown or json")
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	projectRef, err := resolveProjectID(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve project: %w", err)
	}
	var project map[string]any
	if err := client.GetJSON(ctx, "/api/projects/"+projectRef.ID, &project); err != nil {
		return fmt.Errorf("get project: %w", err)
	}

	var issues []map[string]any
	for len(issues) < projectHomeMaxIssues {
		q := url.Values{}
		q.Set("project_id", projectRef.ID)
		q.Set("sort", "updated_at")
		q.Set("direction", "desc")
		q.Set("limit", fmt.Sprint(projectHomePageLimit))
		q.Set("offset", fmt.Sprint(len(issues)))
		var page struct {
			Issues []map[string]any `json:"issues"`
			Total  int              `json:"total"`
		}
		if err := client.GetJSON(ctx, "/api/issues?"+q.Encode(), &page); err != nil {
			return fmt.Errorf("list issues: %w", err)
		}
		issues = append(issues, page.Issues...)
		if len(page.Issues) == 0 || len(issues) >= page.Total {
			break
		}
	}

	var resources struct {
		Resources []map[string]any `json:"resources"`
	}
	if err := client.GetJSON(ctx, "/api/projects/"+projectRef.ID+"/resources", &resources); err != nil {
		return fmt.Errorf("list resources: %w", err)
	}

	// Agent time is context, not the point of the page: a server that does not
	// expose the dashboard rollup still gets a digest.
	var runtime []struct {
		AgentID      string  `json:"agent_id"`
		TotalSeconds float64 `json:"total_seconds"`
		TaskCount    int     `json:"task_count"`
		FailedCount  int     `json:"failed_count"`
	}
	rq := url.Values{}
	rq.Set("days", fmt.Sprint(projectHomeDays))
	rq.Set("project_id", projectRef.ID)
	if err := client.GetJSON(ctx, "/api/dashboard/agent-runtime?"+rq.Encode(), &runtime); err != nil {
		runtime = nil
	}

	actors := loadActorDisplayLookup(ctx, client)
	d := projectHomeDigest{Counts: map[string]int{}, Lanes: map[string][]projectHomeIssue{}}
	d.Project.ID = strVal(project, "id")
	d.Project.Title = strVal(project, "title")
	d.Project.Icon = strVal(project, "icon")
	d.Project.Status = strVal(project, "status")
	d.Project.Priority = strVal(project, "priority")
	d.Project.Lead = formatLead(project, actors)
	d.Project.StartDate = strVal(project, "start_date")
	d.Project.DueDate = strVal(project, "due_date")
	d.Project.Description = strings.TrimSpace(strVal(project, "description"))

	toItem := func(issue map[string]any) projectHomeIssue {
		item := projectHomeIssue{
			Identifier: strVal(issue, "identifier"),
			Title:      strVal(issue, "title"),
			Status:     strVal(issue, "status"),
			Priority:   strVal(issue, "priority"),
			UpdatedAt:  strVal(issue, "updated_at"),
		}
		if t, id := strVal(issue, "assignee_type"), strVal(issue, "assignee_id"); t != "" && id != "" {
			item.Assignee = actors.actor(t, id)
		}
		return item
	}

	crew := map[string]*projectHomeCrew{}
	crewOf := func(actorType, id string) *projectHomeCrew {
		key := actorType + ":" + id
		if c, ok := crew[key]; ok {
			return c
		}
		c := &projectHomeCrew{Name: actors.actor(actorType, id), Type: actorType}
		crew[key] = c
		return c
	}

	byLane := map[string][]map[string]any{}
	for _, issue := range issues {
		cat := issueCategory(issue)
		d.Counts[cat]++
		byLane[cat] = append(byLane[cat], issue)
		if t, id := strVal(issue, "assignee_type"), strVal(issue, "assignee_id"); t != "" && id != "" && cat != "cancelled" {
			if cat == "done" {
				crewOf(t, id).Done++
			} else {
				crewOf(t, id).Open++
			}
		}
	}
	sort.SliceStable(byLane["todo"], func(i, j int) bool {
		return projectHomePriorityRank[strVal(byLane["todo"][i], "priority")] < projectHomePriorityRank[strVal(byLane["todo"][j], "priority")]
	})
	for _, lane := range projectHomeLanes {
		items := []projectHomeIssue{}
		for _, issue := range byLane[lane] {
			items = append(items, toItem(issue))
		}
		d.Lanes[lane] = items
	}
	d.RecentlyDone = []projectHomeIssue{}
	for i, issue := range byLane["done"] {
		if i >= 5 {
			break
		}
		d.RecentlyDone = append(d.RecentlyDone, toItem(issue))
	}

	// Matches the server's project done_count: cancelled counts as closed.
	d.Progress.Done = d.Counts["done"] + d.Counts["cancelled"]
	d.Progress.Total = len(issues)
	if d.Progress.Total > 0 {
		d.Progress.Percent = (d.Progress.Done*200 + d.Progress.Total) / (2 * d.Progress.Total)
	}

	d.AgentTime.Days = projectHomeDays
	for _, r := range runtime {
		c := crewOf("agent", r.AgentID)
		c.AgentSeconds += r.TotalSeconds
		c.Runs += r.TaskCount
		d.AgentTime.Seconds += r.TotalSeconds
		d.AgentTime.Runs += r.TaskCount
		d.AgentTime.Failed += r.FailedCount
	}
	d.Crew = []projectHomeCrew{}
	for _, c := range crew {
		d.Crew = append(d.Crew, *c)
	}
	sort.Slice(d.Crew, func(i, j int) bool {
		a, b := d.Crew[i], d.Crew[j]
		if a.AgentSeconds != b.AgentSeconds {
			return a.AgentSeconds > b.AgentSeconds
		}
		if a.Open != b.Open {
			return a.Open > b.Open
		}
		return a.Name < b.Name
	})

	d.Resources = []string{}
	for _, r := range resources.Resources {
		line := strVal(r, "resource_type") + ": " + summarizeResourceRef(r["resource_ref"])
		if label := strVal(r, "label"); label != "" {
			line = label + " (" + line + ")"
		}
		d.Resources = append(d.Resources, line)
	}

	// Template link sections (installers, docs): context, not required.
	d.Links = []projectHomeLinkSet{}
	if _, home, err := loadProjectHomeSettings(ctx, client); err == nil {
		for _, section := range projectHomeLinkSections(home, projectRef.ID) {
			set := projectHomeLinkSet{Title: strVal(section, "title")}
			if set.Title == "" {
				set.Title = "links"
			}
			items, _ := section["items"].([]any)
			for _, item := range items {
				m, ok := item.(map[string]any)
				if !ok || strVal(m, "url") == "" {
					continue
				}
				set.Items = append(set.Items, projectHomeLink{Label: strVal(m, "label"), URL: strVal(m, "url"), Note: strVal(m, "note")})
			}
			if len(set.Items) > 0 {
				d.Links = append(d.Links, set)
			}
		}
	}

	if output == "json" {
		return cli.PrintJSON(os.Stdout, d)
	}
	writeProjectHomeMarkdown(os.Stdout, d)
	return nil
}

func formatAgentSeconds(s float64) string {
	if s < 3600 {
		return fmt.Sprintf("%.0fm", s/60)
	}
	return fmt.Sprintf("%.1fh", s/3600)
}

func writeProjectHomeMarkdown(w io.Writer, d projectHomeDigest) {
	title := d.Project.Title
	if d.Project.Icon != "" {
		title = d.Project.Icon + " " + title
	}
	fmt.Fprintf(w, "# %s\n\n", title)

	meta := []string{"status: " + d.Project.Status, "priority: " + d.Project.Priority}
	if d.Project.Lead != "" {
		meta = append(meta, "lead: "+d.Project.Lead)
	}
	if d.Project.StartDate != "" || d.Project.DueDate != "" {
		meta = append(meta, fmt.Sprintf("dates: %s → %s", orEllipsis(d.Project.StartDate), orEllipsis(d.Project.DueDate)))
	}
	meta = append(meta, fmt.Sprintf("progress: %d/%d (%d%%)", d.Progress.Done, d.Progress.Total, d.Progress.Percent))
	fmt.Fprintf(w, "%s\n", strings.Join(meta, " · "))

	var counts []string
	for _, cat := range []string{"done", "in_review", "in_progress", "blocked", "todo", "backlog", "cancelled"} {
		if n := d.Counts[cat]; n > 0 {
			counts = append(counts, fmt.Sprintf("%s %d", cat, n))
		}
	}
	if len(counts) > 0 {
		fmt.Fprintf(w, "%s\n", strings.Join(counts, " · "))
	}

	line := func(i projectHomeIssue) string {
		s := fmt.Sprintf("- %s %s", i.Identifier, i.Title)
		if i.Assignee != "" {
			s += " — " + i.Assignee
		}
		return s
	}
	for _, lane := range projectHomeLanes {
		items := d.Lanes[lane]
		if len(items) == 0 {
			continue
		}
		fmt.Fprintf(w, "\n## %s (%d)\n", lane, len(items))
		for i, item := range items {
			if i >= projectHomeLaneLimit {
				fmt.Fprintf(w, "- … %d more\n", len(items)-projectHomeLaneLimit)
				break
			}
			fmt.Fprintln(w, line(item))
		}
	}
	if len(d.RecentlyDone) > 0 {
		fmt.Fprintf(w, "\n## recently done\n")
		for _, item := range d.RecentlyDone {
			fmt.Fprintln(w, line(item))
		}
	}
	if len(d.Crew) > 0 {
		fmt.Fprintf(w, "\n## crew\n")
		for _, c := range d.Crew {
			parts := []string{}
			if c.Open > 0 {
				parts = append(parts, fmt.Sprintf("%d open", c.Open))
			}
			if c.Done > 0 {
				parts = append(parts, fmt.Sprintf("%d done", c.Done))
			}
			if c.AgentSeconds > 0 {
				parts = append(parts, fmt.Sprintf("%s / %d runs in %dd", formatAgentSeconds(c.AgentSeconds), c.Runs, d.AgentTime.Days))
			}
			fmt.Fprintf(w, "- %s: %s\n", c.Name, strings.Join(parts, ", "))
		}
	}
	if len(d.Resources) > 0 {
		fmt.Fprintf(w, "\n## resources\n")
		for _, r := range d.Resources {
			fmt.Fprintf(w, "- %s\n", r)
		}
	}
	for _, set := range d.Links {
		fmt.Fprintf(w, "\n## %s\n", set.Title)
		for _, l := range set.Items {
			if l.Note != "" {
				fmt.Fprintf(w, "- %s (%s): %s\n", l.Label, l.Note, l.URL)
			} else {
				fmt.Fprintf(w, "- %s: %s\n", l.Label, l.URL)
			}
		}
	}
	if d.Project.Description != "" {
		fmt.Fprintf(w, "\n## brief\n%s\n", d.Project.Description)
	}
}

func orEllipsis(s string) string {
	if s == "" {
		return "…"
	}
	return s
}
