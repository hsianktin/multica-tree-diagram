package handler

import (
	"cmp"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/issuestatus"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const maxWorkspaceProgressSegments = 10000

type workspaceProgress struct {
	AsOf          time.Time          `json:"as_of"`
	Projects      []*progressProject `json:"projects"`
	Mentions      []progressMention  `json:"mentions"`
	Truncated     bool               `json:"truncated"`
	WaitsComplete bool               `json:"waits_complete"`
}

type progressExecution struct {
	At   time.Time `json:"at"`
	Kind string    `json:"kind"`
	progressIssue
}

type progressProject struct {
	Status       string             `json:"status"`
	Open         int                `json:"open"`
	LastProgress *progressExecution `json:"last_progress,omitempty"`
	ID           string             `json:"id"`
	Title        string             `json:"title"`
	Mode         string             `json:"mode"`
	Total        int                `json:"total"`
	Completed    int                `json:"completed"`
	Rows         []*progressRow     `json:"rows"`
}

type progressIssue struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Identifier string `json:"identifier,omitempty"`
	Status     string `json:"status"`
}

type progressRow struct {
	progressIssue
	Kind             string              `json:"kind"`
	Attention        string              `json:"attention,omitempty"`
	RelatedAttention string              `json:"related_attention,omitempty"`
	NeedsMe          bool                `json:"needs_me"`
	Active           bool                `json:"active"`
	Completed        bool                `json:"completed"`
	Visible          bool                `json:"visible"`
	Issues           []progressIssue     `json:"issues"`
	Segments         []progressSegment   `json:"segments"`
	Waits            []AgentWaitingEvent `json:"waits,omitempty"`
	hasJob           bool
}

// progressMention is one open issue where the viewer was named and has not answered.
type progressMention struct {
	progressIssue
	ProjectID string    `json:"project_id,omitempty"`
	CommentID string    `json:"comment_id,omitempty"`
	Author    string    `json:"author,omitempty"`
	At        time.Time `json:"at"`
}

type progressSegment struct {
	ID      string     `json:"id"`
	IssueID string     `json:"issue_id"`
	Kind    string     `json:"kind"`
	Status  string     `json:"status"`
	Start   time.Time  `json:"start"`
	End     *time.Time `json:"end,omitempty"`
	Label   string     `json:"label,omitempty"`
}

// WorkspaceProgress is a read-only projection. Never mark anything read,
// subscribe the viewer or expose a chat session, transcript or run result.
func (h *Handler) WorkspaceProgress(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	workspaceID := h.resolveWorkspaceID(r)
	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return
	}
	ws := parseUUID(workspaceID)
	var taskScope db.AgentTaskQueue
	if r.Header.Get("X-Actor-Source") == "task_token" {
		_, _, taskScope, ok = h.eventActor(w, r)
		if !ok {
			return
		}
	}
	var project pgtype.UUID
	if id := r.URL.Query().Get("project_id"); id != "" {
		project, ok = parseUUIDOrBadRequest(w, id, "project_id")
		if !ok {
			return
		}
	}
	var window time.Duration
	switch r.URL.Query().Get("window") {
	case "", "24h":
		window = 24 * time.Hour
	case "3d":
		window = 3 * 24 * time.Hour
	case "7d":
		window = 7 * 24 * time.Hour
	default:
		writeError(w, http.StatusBadRequest, "window must be 24h, 3d or 7d")
		return
	}
	asOf := time.Now().UTC()
	projects, err := h.Queries.WorkspaceProgressProjects(ctx, db.WorkspaceProgressProjectsParams{WorkspaceID: ws, ProjectID: project})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load projects")
		return
	}
	if project.Valid && len(projects) == 0 {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	// Scope visibility to the signed-in viewer, even on requests carrying
	// agent attribution. Never place inaccessible runs in the event budget.
	allowed, ok := h.accessibleAgentIDs(ctx, workspaceID, "member", uuidToString(member.UserID), member.Role)
	if !ok {
		writeError(w, http.StatusInternalServerError, "failed to check agent access")
		return
	}
	agents := make([]pgtype.UUID, 0, len(allowed))
	for id := range allowed {
		agents = append(agents, parseUUID(id))
	}
	nodes, err := h.Queries.WorkspaceProgressNodes(ctx, db.WorkspaceProgressNodesParams{WorkspaceID: ws, ProjectID: project})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load research nodes")
		return
	}
	issues, err := h.Queries.WorkspaceProgressIssues(ctx, db.WorkspaceProgressIssuesParams{WorkspaceID: ws, ProjectID: project, AllowedAgents: agents})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load project issues")
		return
	}
	events, err := h.Queries.WorkspaceProgressSegments(ctx, db.WorkspaceProgressSegmentsParams{
		WorkspaceID: ws, ProjectID: project, AllowedAgents: agents,
		Since: pgtype.Timestamptz{Time: asOf.Add(-window), Valid: true}, MaxEvents: maxWorkspaceProgressSegments + 1,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load workspace events")
		return
	}
	mentions, err := h.Queries.WorkspaceProgressMentions(ctx, db.WorkspaceProgressMentionsParams{WorkspaceID: ws, MemberID: member.UserID, ProjectID: project,
		MentionPattern: "%](mention://member/" + uuidToString(member.UserID) + ")%"})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load mentions")
		return
	}
	_, jobs := h.computeStore().snapshot(workspaceID)
	since := asOf.Add(-window)
	waits, waitErr := h.readAgentWaitingEvents(ctx, h.DB, ws, member.UserID, taskScope, allowed, asOf, &since, project)
	progress := buildWorkspaceProgress(asOf, h.getIssuePrefix(ctx, ws), projects, nodes, issues, events, jobs, waits, mentions)
	progress.WaitsComplete = waitErr == nil && !taskScope.ID.Valid
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, progress)
}

func buildWorkspaceProgress(asOf time.Time, prefix string, projects []db.WorkspaceProgressProjectsRow,
	nodes []db.WorkspaceProgressNodesRow, issues []db.WorkspaceProgressIssuesRow, events []db.WorkspaceProgressSegmentsRow, jobs []ComputeJob, waits []AgentWaitingEvent, mentions []db.WorkspaceProgressMentionsRow) workspaceProgress {
	out := workspaceProgress{AsOf: asOf, Mentions: make([]progressMention, 0, len(mentions)), Projects: make([]*progressProject, 0, len(projects))}
	groups := make(map[pgtype.UUID]*progressProject, len(projects))
	for _, p := range projects {
		group := &progressProject{ID: uuidToString(p.ID), Title: p.Title, Mode: p.Mode, Status: p.Status, Rows: []*progressRow{}}
		groups[p.ID] = group
		out.Projects = append(out.Projects, group)
	}

	nodeRows := make(map[pgtype.UUID]*progressRow, len(nodes))
	for _, n := range nodes {
		group := groups[n.ProjectID]
		if group == nil {
			continue
		}
		row := &progressRow{
			progressIssue: progressIssue{ID: uuidToString(n.ID), Title: n.Title, Status: n.Status},
			Kind:          "node", Completed: n.Status == "proved" || n.Status == "refuted",
			Issues: []progressIssue{}, Segments: []progressSegment{},
		}
		group.Rows = append(group.Rows, row)
		nodeRows[n.ID] = row
	}

	jobOwners := make(map[string]bool, len(jobs))
	for _, job := range jobs {
		jobOwners[job.OwnerIssueID] = true
	}
	byID := make(map[pgtype.UUID]db.WorkspaceProgressIssuesRow, len(issues))
	for _, i := range issues {
		byID[i.ID] = i
	}
	roots := make(map[pgtype.UUID]pgtype.UUID)
	issueRows := make(map[pgtype.UUID]*progressRow, len(issues))
	summary := func(i db.WorkspaceProgressIssuesRow) progressIssue {
		return progressIssue{ID: uuidToString(i.ID), Title: i.Title, Identifier: prefix + "-" + strconv.Itoa(int(i.Number)), Status: i.Status}
	}
	for _, i := range issues {
		group := groups[i.ProjectID]
		if group == nil {
			continue
		}
		row := nodeRows[i.NodeID]
		if row == nil {
			id := i.ID
			if group.Mode == "development" {
				id = progressRoot(i, byID, roots)
			}
			row = issueRows[id]
			if row == nil {
				root := summary(byID[id])
				row = &progressRow{progressIssue: root, Kind: "issue", Completed: root.Status == issuestatus.Done,
					Issues: []progressIssue{}, Segments: []progressSegment{}}
				group.Rows = append(group.Rows, row)
				issueRows[id] = row
			}
		}
		issueRows[i.ID] = row
		// Link to the same root or research node even when the row itself
		// will be filtered out of the requested window.
		if i.RunAt.Valid && (group.LastProgress == nil || i.RunAt.Time.After(group.LastProgress.At)) {
			group.LastProgress = &progressExecution{At: i.RunAt.Time, Kind: row.Kind, progressIssue: row.progressIssue}
			group.LastProgress.Status = i.RunStatus
		}
		item := summary(i)
		row.Issues = append(row.Issues, item)
		row.hasJob = row.hasJob || jobOwners[item.ID]
		row.Active = row.Active || item.Status == issuestatus.InProgress
		if item.Status == issuestatus.Blocked || item.Status == issuestatus.InReview {
			// The root's workflow status and a research node's verdict have
			// their own identity. A related issue can require attention without
			// changing either of them.
			if row.Kind == "issue" && row.ID == item.ID {
				row.Attention = item.Status
			} else if row.RelatedAttention == "" || item.Status == issuestatus.Blocked {
				row.RelatedAttention = item.Status
			}
		}
	}
	if len(events) > maxWorkspaceProgressSegments {
		out.Truncated = true
		events = events[:maxWorkspaceProgressSegments]
	}
	for _, e := range events {
		row := issueRows[e.IssueID]
		if row == nil {
			continue
		}
		segment := progressSegment{ID: uuidToString(e.ID), IssueID: uuidToString(e.IssueID),
			Kind: e.Kind, Status: e.Status, Start: e.StartedAt.Time, Label: e.Label}
		if e.CompletedAt.Valid {
			segment.End = &e.CompletedAt.Time
		} else if e.Kind == "run" {
			row.Active = true
		}
		row.Segments = append(row.Segments, segment)
	}
	for _, m := range mentions {
		// The manager's conversation and issues without a project have no row.
		if row := issueRows[m.IssueID]; row != nil {
			row.NeedsMe = true
		}
		out.Mentions = append(out.Mentions, progressMention{
			progressIssue: progressIssue{ID: uuidToString(m.IssueID), Title: m.Title, Identifier: prefix + "-" + strconv.Itoa(int(m.Number)), Status: m.Status},
			ProjectID:     uuidToString(m.ProjectID), CommentID: uuidToString(m.CommentID), Author: m.Author, At: m.CreatedAt.Time,
		})
	}
	// Newest request first.
	slices.SortFunc(out.Mentions, func(a, b progressMention) int {
		return cmp.Or(b.At.Compare(a.At), cmp.Compare(a.ID, b.ID))
	})
	for _, wait := range waits {
		if row := issueRows[parseUUID(wait.IssueID)]; row != nil {
			row.Waits = append(row.Waits, wait)
		}
	}
	for _, p := range out.Projects {
		shown := p.Rows[:0]
		for _, row := range p.Rows {
			// Count all roots before filtering. Standalone research issues
			// remain navigable but never change the scientific denominator.
			if p.Mode == "development" || row.Kind == "node" {
				p.Total++
				if row.Completed {
					p.Completed++
				} else if row.Status != issuestatus.Cancelled {
					p.Open++
				}
			}
			row.Visible = row.Active || row.Attention != "" || row.RelatedAttention != "" || len(row.Segments) > 0 || len(row.Waits) > 0 || len(row.Issues) == 0
			// Clients join the independently refreshed compute snapshot by
			// issue ID. Only they know whether a job overlaps the time window.
			if row.Visible || row.hasJob {
				shown = append(shown, row)
			}
		}
		p.Rows = shown
	}
	return out
}

// Memoize each walk to keep long chains linear. A legacy cycle has no root,
// so use its lowest issue number, independent of where we enter the cycle.
func progressRoot(i db.WorkspaceProgressIssuesRow, issues map[pgtype.UUID]db.WorkspaceProgressIssuesRow, roots map[pgtype.UUID]pgtype.UUID) pgtype.UUID {
	seen := map[pgtype.UUID]int{}
	var path []pgtype.UUID
	root := i.ID
	for {
		if id, ok := roots[i.ID]; ok {
			root = id
			break
		}
		if start, ok := seen[i.ID]; ok {
			for _, id := range path[start:] {
				if issues[id].Number < issues[root].Number {
					root = id
				}
			}
			break
		}
		seen[i.ID] = len(path)
		path = append(path, i.ID)
		root = i.ID
		parent, ok := issues[i.ParentIssueID]
		if !ok || parent.ProjectID != i.ProjectID {
			break
		}
		i = parent
	}
	for _, id := range path {
		roots[id] = root
	}
	return root
}
