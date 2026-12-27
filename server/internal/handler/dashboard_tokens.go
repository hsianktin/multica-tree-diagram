package handler

import (
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
)

type dashboardTokenRow struct {
	AgentID   string `json:"agent_id"`
	Agent     string `json:"agent"`
	ProjectID string `json:"project_id"`
	Project   string `json:"project"`
	IssueID   string `json:"issue_id"`
	Issue     string `json:"issue"`
	Input     int64  `json:"input_tokens"`
	Reads     int64  `json:"cache_read_tokens"`
	Output    int64  `json:"output_tokens"`
}

// GetDashboardTokens uses raw usage timestamps because hourly buckets lose
// both the issue and the partial hour at the start of a rolling window.
func (h *Handler) GetDashboardTokens(w http.ResponseWriter, r *http.Request) {
	ws := h.resolveWorkspaceID(r)
	member, ok := h.workspaceMember(w, r, ws)
	if !ok {
		return
	}
	project, ok := parseProjectIDParam(w, r)
	if !ok {
		return
	}
	var issue pgtype.UUID
	if id := r.URL.Query().Get("issue_id"); id != "" {
		var err error
		issue, err = util.ParseUUID(id)
		if err != nil {
			writeError(w, 400, "invalid issue_id")
			return
		}
	}
	hours, ok := map[string]int{"24h": 24, "7d": 168, "30d": 720, "all": 0}[r.URL.Query().Get("window")]
	if !ok {
		writeError(w, 400, "invalid window")
		return
	}
	restricted, ok := h.dashboardRestrictedAgents(w, r, ws, member.Role)
	if !ok {
		return
	}
	hidden := make([]string, 0, len(restricted))
	for id := range restricted {
		hidden = append(hidden, id)
	}
	now := dayWindowNow()
	var since *time.Time
	if hours > 0 {
		start := now.Add(-time.Duration(hours) * time.Hour)
		since = &start
	}
	rows, err := h.DB.Query(r.Context(), `
 SELECT CASE WHEN a.id::text = ANY($6::text[]) THEN $7::text ELSE a.id::text END,
 CASE WHEN a.id::text = ANY($6::text[]) THEN '' ELSE a.name END,
 COALESCE(p.id::text,''), COALESCE(p.title,''),
 COALESCE(i.id::text,''), COALESCE('#' || i.number || ' ' || i.title,''),
 SUM(u.input_tokens), SUM(u.cache_read_tokens), SUM(u.output_tokens)
 FROM task_usage u
 JOIN agent_task_queue q ON q.id=u.task_id
 JOIN agent a ON a.id=q.agent_id AND a.workspace_id=$1
 LEFT JOIN issue i ON i.id=q.issue_id AND i.workspace_id=$1
 LEFT JOIN project p ON p.id=i.project_id AND p.workspace_id=$1
 WHERE ($2::uuid IS NULL OR i.project_id=$2)
 AND ($3::uuid IS NULL OR i.id=$3)
 AND ($4::timestamptz IS NULL OR u.created_at >= $4) AND u.created_at <= $5
 GROUP BY 1,2,3,4,5,6`, parseUUID(ws), project, issue, since, now, hidden, restrictedAgentsRowID)
	if err != nil {
		writeError(w, 500, "failed to aggregate usage")
		return
	}
	defer rows.Close()
	result := []dashboardTokenRow{}
	for rows.Next() {
		var row dashboardTokenRow
		if err := rows.Scan(&row.AgentID, &row.Agent, &row.ProjectID, &row.Project, &row.IssueID, &row.Issue, &row.Input, &row.Reads, &row.Output); err != nil {
			writeError(w, 500, "failed to read usage")
			return
		}
		result = append(result, row)
	}
	if rows.Err() != nil {
		writeError(w, 500, "failed to read usage")
		return
	}
	writeJSON(w, 200, result)
}
