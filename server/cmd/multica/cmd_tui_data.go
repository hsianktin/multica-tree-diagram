package main

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/multica-ai/multica/server/internal/agentquota"
	"github.com/multica-ai/multica/server/internal/cli"
)

const (
	tuiAgents = iota
	tuiBoard  // Projects in the workspace, open issues inside a project.
	tuiAutopilots
	tuiStats
	tuiCompute
	tuiInbox
	tuiTree
	tuiPageCount
)

type tuiRow struct {
	graph                              *tuiVertex
	id, status, label, summary, detail string
	issue                              string
	agent                              string // Agent whose allowance this row is about, when known.
	task                               string // Only set for a running task, never an agent or issue ID.
}

type tuiPage struct {
	rows    []tuiRow
	warning string
}

type tuiData struct {
	pages    [tuiPageCount]tuiPage
	inbox    []tuiInboxItem // Aligned with pages[tuiInbox].rows after deduplication.
	overview string
	quota    tuiQuotaState
}

type tuiJob struct {
	computeListJob
	Project      string `json:"project_id"`
	ProjectTitle string `json:"project_title"`
	IssueTitle   string `json:"issue_title"`
}

type tuiAgent struct {
	ID, Name, Status, Model string
	Runtime                 string `json:"runtime_mode"`
	RuntimeID               string `json:"runtime_id"`
}
type tuiTask struct {
	ID, Status string
	Agent      string `json:"agent_id"`
	Issue      string `json:"issue_id"`
	Key        string `json:"issue_identifier"`
	Started    string `json:"started_at"`
}
type tuiIssue struct {
	Project                                 string `json:"project_id"`
	ID, Identifier, Status, Priority, Title string
	Category                                string `json:"status_category"`
	Assignee                                string `json:"assignee_id"`
	Due                                     string `json:"due_date"`
}
type tuiAutopilot struct {
	Project           string `json:"project_id"`
	ID, Title, Status string
	Mode              string `json:"execution_mode"`
	Assignee          string `json:"assignee_id"`
	Next              string `json:"next_run_at"`
	Last              string `json:"last_run_at"`
}

// Request a single snapshot per resource, independent of the project count.
// Each endpoint can fail independently, including on workspaces without compute.
func loadTUI(parent context.Context, client *cli.APIClient, project tuiProject) tuiData {
	ctx, cancel := cli.APIContext(parent)
	defer cancel()
	var agents []tuiAgent
	var tasks []tuiTask
	var board struct{ Issues []tuiIssue }
	var schedules struct{ Autopilots []tuiAutopilot }
	var compute struct{ Jobs []tuiJob }
	var projects []tuiProject
	var tree struct{ Nodes []tuiNode }
	var inbox []tuiInboxItem
	var quota agentquota.Response
	var runtimes []tuiRuntime
	var projectErr, treeErr, quotaErr, runtimeErr error
	scope := "?workspace_id=" + url.QueryEscape(client.WorkspaceID)
	var wg sync.WaitGroup
	scoped := project.ID != ""
	issuesPath := "/api/issues" + scope + "&open_only=true"
	computePath := "/api/compute"
	if scoped {
		filter := "project_id=" + url.QueryEscape(project.ID)
		issuesPath += "&" + filter
		computePath += "?" + filter
		if project.Mode == "research" {
			wg.Go(func() { treeErr = client.GetJSON(ctx, "/api/projects/"+url.PathEscape(project.ID)+"/tree", &tree) })
		}
	} else {
		wg.Go(func() { projects, projectErr = tuiProjects(ctx, client) })
	}
	var agentErr, taskErr, issueErr, autoErr, jobErr, inboxErr error
	wg.Go(func() { agentErr = client.GetJSON(ctx, "/api/agents"+scope, &agents) })
	wg.Go(func() { taskErr = client.GetJSON(ctx, "/api/agent-task-snapshot", &tasks) })
	wg.Go(func() { issueErr = client.GetJSON(ctx, issuesPath, &board) })
	wg.Go(func() { autoErr = client.GetJSON(ctx, "/api/autopilots", &schedules) })
	wg.Go(func() { jobErr = client.GetJSON(ctx, computePath, &compute) })
	wg.Go(func() { inboxErr = client.GetJSON(ctx, "/api/inbox", &inbox) })
	// One quota and runtime snapshot per dashboard refresh; selection changes
	// reuse it, and the server caches the provider reads it proxies.
	wg.Go(func() { quotaErr = client.GetJSON(ctx, "/api/agent-quota", &quota) })
	wg.Go(func() { runtimeErr = client.GetJSON(ctx, "/api/runtimes", &runtimes) })
	wg.Wait()

	if scoped {
		board.Issues = slices.DeleteFunc(board.Issues, func(i tuiIssue) bool { return i.Project != project.ID })
		schedules.Autopilots = slices.DeleteFunc(schedules.Autopilots, func(a tuiAutopilot) bool { return a.Project != project.ID })
	}
	var data tuiData
	runtimeProvider := make(map[string]string, len(runtimes))
	if runtimeErr == nil {
		for _, rt := range runtimes {
			if rt.ID != "" {
				runtimeProvider[rt.ID] = rt.Provider
			}
		}
	}
	agentInfos := make(map[string]tuiAgentInfo, len(agents))
	if agentErr == nil {
		for _, a := range agents {
			info := tuiAgentInfo{Name: cmp.Or(a.Name, shortID(a.ID)), RuntimeID: a.RuntimeID}
			if a.RuntimeID != "" && runtimeErr == nil {
				info.Provider = runtimeProvider[a.RuntimeID]
			}
			agentInfos[a.ID] = info
		}
	}
	data.quota = tuiQuotaState{
		loaded: true, response: quota, err: quotaErr,
		agents: agentInfos, agentErr: agentErr, runtimeErr: runtimeErr,
	}
	stats := &data.pages[tuiStats]
	var totals []string
	addStat := func(name string, err error, count int, summary, detail string) {
		if err != nil {
			stats.rows = append(stats.rows, tuiRow{id: name, label: name, status: "unavailable", summary: "Request failed", detail: cli.FormatError(err, false)})
			totals = append(totals, name+" ?")
			return
		}
		stats.rows = append(stats.rows, tuiRow{id: name, label: name, status: fmt.Sprint(count), summary: summary, detail: detail})
		totals = append(totals, fmt.Sprintf("%s %d", name, count))
	}
	agentsPage := &data.pages[tuiAgents]
	names := make(map[string]string)
	agentName := func(id string) string { return cmp.Or(names[id], shortID(id), "unassigned") }
	offline := 0
	if agentErr != nil {
		agents = nil
		agentsPage.warning = "Agents: " + cli.FormatError(agentErr, false)
	}
	for _, a := range agents {
		names[a.ID] = a.Name
		if a.Status == "offline" {
			offline++
		}
	}
	if !scoped {
		addStat("Agents", agentErr, len(agents), fmt.Sprintf("%d offline", offline), "Visible agents, excluding archived agents")
		addStat("Projects", projectErr, len(projects), "Workspace projects", "Enter a project to see its issues and runs")
	}

	issuesPage := &data.pages[tuiBoard]
	titles := make(map[string]string)
	counts := make(map[string]int)
	if issueErr != nil {
		board.Issues = nil
		issuesPage.warning = "Issues: " + cli.FormatError(issueErr, false)
		if scoped {
			taskErr = issueErr
		}
	}
	if !scoped {
		if projectErr != nil {
			issuesPage.warning = cli.FormatError(projectErr, false)
		} else {
			issuesPage.rows = tuiProjectRows(projects, board.Issues, issueErr)
		}
	}
	// Keep urgent work above the backlog and preserve the server's manual
	// ordering within each status, including custom statuses.
	rank := map[string]int{"in_progress": 0, "blocked": 1, "in_review": 2, "todo": 3, "backlog": 4}
	if scoped {
		slices.SortStableFunc(board.Issues, func(a, b tuiIssue) int {
			return cmp.Or(cmp.Compare(rank[cmp.Or(a.Category, a.Status)], rank[cmp.Or(b.Category, b.Status)]), cmp.Compare(a.Status, b.Status))
		})
	}
	for _, i := range board.Issues {
		counts[cmp.Or(i.Category, i.Status)]++
		titles[i.ID] = i.Identifier + " " + i.Title
		if !scoped {
			continue
		}
		issuesPage.rows = append(issuesPage.rows, tuiRow{id: i.ID, status: i.Status, label: i.Identifier, summary: i.Title,
			agent:  i.Assignee,
			detail: fmt.Sprintf("%s priority  ·  %s  ·  due %s", i.Priority, agentName(i.Assignee), cmp.Or(i.Due, "—"))})
	}

	if project.Mode == "research" {
		if treeErr != nil {
			data.pages[tuiTree].warning = cli.FormatError(treeErr, false)
		} else {
			issueAgent := make(map[string]string, len(board.Issues))
			for _, i := range board.Issues {
				issueAgent[i.ID] = i.Assignee
			}
			treeRows := tuiTreeRows(tree.Nodes, titles)
			for i := range treeRows {
				treeRows[i].agent = issueAgent[treeRows[i].issue]
			}
			data.pages[tuiTree].rows = treeRows
		}
		addStat("Nodes", treeErr, len(tree.Nodes), "Research tree", "● marks the active front")
	}
	busy := map[string]bool{}
	running, waiting := 0, 0
	if taskErr != nil {
		tasks = nil
		agentsPage.warning = "Tasks: " + cli.FormatError(taskErr, false)
	}
	for _, t := range tasks {
		if _, ok := titles[t.Issue]; scoped && !ok {
			continue
		}
		row := tuiRow{issue: t.Issue, agent: t.Agent, id: "task/" + t.ID, status: t.Status, label: agentName(t.Agent), summary: cmp.Or(titles[t.Issue], t.Key, shortID(t.Issue), "Task "+shortID(t.ID)), detail: "Task " + t.ID}
		switch t.Status {
		case "running":
			running++
			row.task = t.ID
			row.detail += "  ·  started " + relativeTimestamp(t.Started)
		case "queued", "dispatched", "waiting_local_directory":
			waiting++
		default:
			continue // Snapshot also contains the last outcome of each agent.
		}
		busy[t.Agent] = true
		agentsPage.rows = append(agentsPage.rows, row)
	}
	slices.SortStableFunc(agentsPage.rows, func(a, b tuiRow) int {
		if (a.task == "") != (b.task == "") {
			if a.task != "" {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.label, b.label)
	})
	for _, a := range agents {
		if !scoped && !busy[a.ID] {
			agentsPage.rows = append(agentsPage.rows, tuiRow{id: "agent/" + a.ID, agent: a.ID, status: a.Status, label: a.Name, summary: strings.TrimSpace(a.Runtime + "  " + a.Model), detail: "Agent " + a.ID})
		}
	}
	addStat("Tasks", taskErr, running+waiting, fmt.Sprintf("%d running  ·  %d waiting", running, waiting), "Waiting includes queued, dispatched and directory waits")
	addStat("Open", issueErr, len(board.Issues), fmt.Sprintf("%d in progress  ·  %d blocked  ·  %d in review", counts["in_progress"], counts["blocked"], counts["in_review"]),
		fmt.Sprintf("%d todo  ·  %d backlog  ·  grouped by status category", counts["todo"], counts["backlog"]))

	autoPage := &data.pages[tuiAutopilots]
	if autoErr != nil {
		autoPage.warning = cli.FormatError(autoErr, false)
		schedules.Autopilots = nil
	}
	active := 0
	for _, a := range schedules.Autopilots {
		if a.Status == "active" {
			active++
		}
		autoPage.rows = append(autoPage.rows, tuiRow{id: a.ID, agent: a.Assignee, status: a.Status, label: agentName(a.Assignee), summary: a.Title,
			detail: fmt.Sprintf("%s  ·  next %s  ·  last %s  ·  %s", a.Mode, relativeTimestamp(a.Next), relativeTimestamp(a.Last), shortID(a.ID))})
	}
	addStat("Autopilots", autoErr, len(schedules.Autopilots), fmt.Sprintf("%d active", active), "Active schedules and other trigger modes")

	jobsPage := &data.pages[tuiCompute]
	if jobErr != nil {
		jobsPage.warning = cli.FormatError(jobErr, false)
		compute.Jobs = nil
	}
	running, waiting = 0, 0
	activeJob := func(j tuiJob) int {
		switch j.Status {
		case "running":
			return 0
		case "queued":
			return 1
		default:
			return 2
		}
	}
	slices.SortStableFunc(compute.Jobs, func(a, b tuiJob) int { return cmp.Compare(activeJob(a), activeJob(b)) })
	for _, j := range compute.Jobs {
		if scoped && j.Project != project.ID {
			continue
		}
		if j.Status == "running" {
			running++
		} else if j.Status == "queued" {
			waiting++
		}
		progress, eta, trend, cpu, rss, status, agent := j.display()
		owner := cmp.Or(titles[j.OwnerIssueID], j.IssueTitle, shortID(j.OwnerIssueID))
		if !scoped && j.ProjectTitle != "" {
			owner = j.ProjectTitle + "  " + owner
		}
		jobsPage.rows = append(jobsPage.rows, tuiRow{issue: j.OwnerIssueID, agent: j.OwnerAgentID, id: j.ID, status: status, label: j.Hostname,
			summary: fmt.Sprintf("%s  %s  %s  %s", progress, shortID(j.ID), j.Workload, owner),
			detail:  fmt.Sprintf("ETA %s  ·  %s  ·  CPU %s  ·  RSS %s  ·  %s  ·  %s", eta, trend, cpu, rss, j.Class, agent)})
	}
	addStat("Jobs", jobErr, len(jobsPage.rows), fmt.Sprintf("%d running  ·  %d queued", running, waiting), "Compute jobs reported by workspace hosts")

	// The inbox endpoint is recipient-scoped by the caller's workspace header.
	// It is a workspace view even when a project is open, so it is never
	// filtered by the selected project.
	inboxPage := &data.pages[tuiInbox]
	unread := 0
	if inboxErr != nil {
		inboxPage.warning = "Inbox: " + cli.FormatError(inboxErr, false)
	} else {
		inboxRows, items := tuiInboxRows(inbox, client.WorkspaceID)
		data.inbox = items
		inboxPage.rows = inboxRows
		for _, row := range inboxRows {
			if row.status == "unread" {
				unread++
			}
		}
	}
	addStat("Inbox", inboxErr, len(inboxPage.rows), fmt.Sprintf("%d unread", unread), "Incoming agent messages and workspace notifications")
	data.overview = strings.Join(totals, "   ")
	return data
}
