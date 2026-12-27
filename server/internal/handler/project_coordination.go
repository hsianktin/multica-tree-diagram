package handler

import (
	"cmp"
	"context"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	// coordinationGrace is how long a hand-off may stay quiet before it counts
	// as stopped. Research projects use the same threshold for idle nodes.
	coordinationGrace = 15 * time.Minute
	// coordinationOpenWindow bounds how far back unresolved requests are read,
	// whatever window the viewer picked for finished ones.
	coordinationOpenWindow = 30 * 24 * time.Hour

	maxCoordinationNotices = 400
	maxCoordinationEvents  = 300
	maxCoordinationRuns    = 2000
	maxCoordinationText    = 280
)

// States of an exchange. The first five need attention.
const (
	coordUndelivered = "undelivered" // no run received it and none will
	coordFailed      = "failed"      // the run that read it failed
	coordCancelled   = "cancelled"   // the run that read it was cancelled
	coordNoRun       = "no_run"      // a decision asked for work and no run started
	coordNoResponse  = "no_response" // inferred: read, the run ended, nothing recorded since
	coordMember      = "waiting_member"
	coordQueued      = "queued"
	coordWorking     = "working"
	coordSettling    = "settling" // the reading run ended moments ago
	coordAnswered    = "answered"
	coordNote        = "note"    // asks for nothing
	coordUnknown     = "unknown" // the record is incomplete, hidden or truncated
)

type projectCoordination struct {
	AsOf   time.Time `json:"as_of"`
	Window string    `json:"window"`
	Since  time.Time `json:"since"`
	// OpenSince bounds unresolved requests, which ignore the window.
	OpenSince time.Time `json:"open_since"`
	// LedgerSince is when delivery records begin. Nothing older can be judged.
	LedgerSince *time.Time `json:"ledger_since"`
	Mode        string     `json:"mode"`
	// Truncated: a row cap was reached. Restricted: a request involves an agent
	// the viewer cannot see. Either one means that absence proves nothing.
	Truncated          bool                    `json:"truncated"`
	Restricted         bool                    `json:"restricted"`
	Summary            coordinationSummary     `json:"summary"`
	TotalConversations int                     `json:"total_conversations"`
	Conversations      []*coordConversation    `json:"conversations"`
	Exchanges          []*coordinationExchange `json:"exchanges"`
	Runs               []coordinationRun       `json:"runs"`
	Waits              []coordinationWait      `json:"waits"`
}

type coordinationSummary struct {
	Attention int `json:"attention"`
	Waiting   int `json:"waiting"`
	Working   int `json:"working"`
	Unknown   int `json:"unknown"`
}

type coordActor struct {
	Type string `json:"type"` // system, agent, squad, member or hidden
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
}

type coordConversation struct {
	ID         string      `json:"id"`   // issue ID, or member:<user ID>
	Kind       string      `json:"kind"` // manager, node, issue, external or member
	NodeID     string      `json:"node_id,omitempty"`
	Title      string      `json:"title"`
	Identifier string      `json:"identifier,omitempty"`
	Status     string      `json:"status,omitempty"`
	ParentID   string      `json:"parent_id,omitempty"`
	Assignee   *coordActor `json:"assignee,omitempty"`
	OpenedAt   *time.Time  `json:"opened_at,omitempty"`
	// DependsOn is static structure. It never means that anyone wrote anything.
	DependsOn []string `json:"depends_on"`
}

type coordinationStep struct {
	Step    string      `json:"step"` // sent, queued, read, run_completed, run_failed, run_cancelled, replied, decided or restarted
	At      *time.Time  `json:"at"`
	Actor   *coordActor `json:"actor,omitempty"`
	IssueID string      `json:"issue_id,omitempty"`
	RunID   string      `json:"run_id,omitempty"`
}

type coordComment struct {
	IssueID string `json:"issue_id"`
	ID      string `json:"id"`
}

type coordinationExchange struct {
	ID       string `json:"id"`
	Type     string `json:"type"` // request, decision, message or dispatch
	Kind     string `json:"kind"` // notice kind, or the decision
	NoticeID string `json:"notice_id,omitempty"`
	From     string `json:"from"`
	To       string `json:"to"`

	At    time.Time  `json:"at"`
	Actor coordActor `json:"actor"`

	State string `json:"state"`
	// StateSince is the last recorded event behind the state.
	StateSince *time.Time `json:"state_since"`
	// Basis is recorded, inferred or incomplete.
	Basis  string `json:"basis"`
	Reason string `json:"reason,omitempty"`

	// CauseID is a recorded cause, never a guess from timing.
	CauseID    string             `json:"cause_id,omitempty"`
	Comment    *coordComment      `json:"comment,omitempty"`
	NextAction string             `json:"next_action,omitempty"`
	Steps      []coordinationStep `json:"steps"`
}

type coordinationRun struct {
	ID      string     `json:"id"`
	IssueID string     `json:"issue_id"`
	Status  string     `json:"status"`
	Start   time.Time  `json:"start"`
	End     *time.Time `json:"end,omitempty"`
}

type coordinationWait struct {
	ID      string `json:"id"`
	IssueID string `json:"issue_id"`
	// Kind is local_directory, compute or scheduled.
	Kind  string     `json:"kind"`
	Since time.Time  `json:"since"`
	Until *time.Time `json:"until,omitempty"`
}

type coordState struct {
	state, basis, reason string
	since                pgtype.Timestamptz
}

func recorded(state string, since pgtype.Timestamptz) coordState {
	return coordState{state: state, basis: "recorded", since: since}
}
func answered(reason string, since pgtype.Timestamptz) coordState {
	return coordState{state: coordAnswered, basis: "recorded", reason: reason, since: since}
}
func incomplete(reason string) coordState {
	return coordState{state: coordUnknown, basis: "incomplete", reason: reason}
}

// coordinationRequestState judges a request for a decision. hidden means that
// an agent on the receiving side is not visible to the viewer.
func coordinationRequestState(n db.ListProjectCoordinationNoticesRow, now time.Time, hidden, truncated bool) coordState {
	switch {
	case n.DecidedAt.Valid:
		return answered("decision", n.DecidedAt)
	case n.SupersededAt.Valid:
		return answered("later_decision", n.SupersededAt)
	case n.SubjectClosedAt.Valid:
		return answered("subject_closed", n.SubjectClosedAt)
	case n.RecipientClosed:
		return answered("recipient_closed", pgtype.Timestamptz{})
	case hidden:
		return incomplete("restricted")
	case !n.RecipientAgentID.Valid && !n.AckID.Valid:
		return coordState{state: coordNote, basis: "recorded", reason: "no_recipient", since: n.CreatedAt}
	case !n.CommentID.Valid:
		return incomplete("no_receipt")
	}
	if n.PendingID.Valid && n.PendingID != n.AckID {
		if n.PendingStatus == "dispatched" || n.PendingStatus == "running" {
			return recorded(coordWorking, n.PendingAt)
		}
		return recorded(coordQueued, n.PendingAt)
	}
	if !n.AckID.Valid {
		if now.Sub(n.CreatedAt.Time) < coordinationGrace {
			return recorded(coordQueued, n.CreatedAt)
		}
		return recorded(coordUndelivered, n.CreatedAt)
	}
	switch n.AckStatus {
	case "completed", "failed", "cancelled":
	case "queued", "deferred", "waiting_local_directory":
		return recorded(coordQueued, n.AckAt)
	default:
		return recorded(coordWorking, n.AckAt)
	}
	if n.ReplyID.Valid {
		return answered("reply", n.ReplyAt)
	}
	if !n.AckCompletedAt.Valid {
		return incomplete("no_receipt")
	}
	switch n.AckStatus {
	case "failed":
		return recorded(coordFailed, n.AckCompletedAt)
	case "cancelled":
		return recorded(coordCancelled, n.AckCompletedAt)
	}
	if now.Sub(n.AckCompletedAt.Time) < coordinationGrace {
		return recorded(coordSettling, n.AckCompletedAt)
	}
	if truncated {
		return incomplete("truncated")
	}
	return coordState{state: coordNoResponse, basis: "inferred", since: n.AckCompletedAt}
}

func coordinationNeedsRun(n db.ListProjectCoordinationNoticesRow) bool {
	return (n.Decision.String == service.DecisionRequestChanges || n.Decision.String == service.DecisionReassign) && n.NextOwnerType.String != "member"
}

// coordinationDecisionState judges what a recorded decision led to.
func coordinationDecisionState(n db.ListProjectCoordinationNoticesRow, now time.Time, hidden bool) coordState {
	closed := n.SubjectClosedAt.Valid && n.SubjectClosedAt.Time.After(n.DecidedAt.Time)
	switch {
	case coordinationNeedsRun(n):
		if hidden {
			return incomplete("restricted")
		}
		if n.SuccessorID.Valid {
			if n.SuccessorStartedAt.Valid {
				return answered("run", n.SuccessorStartedAt)
			}
			switch n.SuccessorStatus {
			case "completed", "failed", "cancelled": // ended without ever starting
			case "running":
				return answered("run", n.SuccessorCreatedAt)
			default:
				return recorded(coordQueued, n.SuccessorCreatedAt)
			}
		}
		if n.FollowupAt.Valid {
			return answered("later_request", n.FollowupAt)
		}
		if closed {
			return answered("subject_closed", n.SubjectClosedAt)
		}
		if now.Sub(n.DecidedAt.Time) < coordinationGrace {
			return recorded(coordQueued, n.DecidedAt)
		}
		return recorded(coordNoRun, n.DecidedAt)
	case n.NextOwnerType.String == "member" && n.NextOwnerID.Valid && n.Decision.String != service.DecisionAccept && n.Decision.String != service.DecisionStop:
		if n.OwnerReplyAt.Valid {
			return answered("reply", n.OwnerReplyAt)
		}
		if n.FollowupAt.Valid {
			return answered("later_request", n.FollowupAt)
		}
		if closed {
			return answered("subject_closed", n.SubjectClosedAt)
		}
		return recorded(coordMember, n.DecidedAt)
	}
	return recorded(coordNote, n.DecidedAt)
}

// GetProjectCoordination is a read-only projection of who asked whom for what
// in one project and where that stopped. It never wakes, marks or changes
// anything, and returns no comment, chat or transcript text.
func (h *Handler) GetProjectCoordination(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	workspaceID := h.resolveWorkspaceID(r)
	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return
	}
	projectID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "project id")
	if !ok {
		return
	}
	window, span := r.URL.Query().Get("window"), 24*time.Hour
	switch window {
	case "", "24h":
		window = "24h"
	case "3d":
		span *= 3
	case "7d":
		span *= 7
	default:
		writeError(w, http.StatusBadRequest, "window must be 24h, 3d or 7d")
		return
	}
	ws := parseUUID(workspaceID)
	project, err := h.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{ID: projectID, WorkspaceID: ws})
	if err == pgx.ErrNoRows {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load project")
		return
	}
	// Visibility follows the signed-in viewer, even on requests that carry
	// agent attribution, as on the workspace timeline.
	allowed, ok := h.accessibleAgentIDs(ctx, workspaceID, "member", uuidToString(member.UserID), member.Role)
	if !ok {
		writeError(w, http.StatusInternalServerError, "failed to check agent access")
		return
	}
	out, err := h.buildProjectCoordination(ctx, project, allowed, time.Now().UTC(), window, span)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load project coordination")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, out)
}

type coordinationBuilder struct {
	project db.Project
	allowed map[string]struct{}
	agents  map[pgtype.UUID]string
	members map[pgtype.UUID]string
	out     *projectCoordination
	issues  map[pgtype.UUID]bool // issues at either end of an exchange or in a wait
	people  map[pgtype.UUID]bool
}

func (b *coordinationBuilder) visible(id pgtype.UUID) bool {
	_, ok := b.allowed[uuidToString(id)]
	return ok
}

func (b *coordinationBuilder) actor(kind string, id pgtype.UUID) coordActor {
	switch kind {
	case "agent":
		if !b.visible(id) {
			return coordActor{Type: "hidden"}
		}
		return coordActor{Type: kind, ID: uuidToString(id), Name: b.agents[id]}
	case "member":
		return coordActor{Type: kind, ID: uuidToString(id), Name: b.members[id]}
	case "squad":
		return coordActor{Type: kind, ID: uuidToString(id)}
	}
	return coordActor{Type: "system"}
}

func coordTime(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	at := t.Time.UTC()
	return &at
}

func (h *Handler) buildProjectCoordination(ctx context.Context, project db.Project, allowed map[string]struct{}, now time.Time, window string, span time.Duration) (*projectCoordination, error) {
	ws, since, openSince := project.WorkspaceID, now.Add(-span), now.Add(-coordinationOpenWindow)
	at := func(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }
	out := &projectCoordination{
		AsOf: now, Window: window, Since: since, OpenSince: openSince, Mode: project.Mode,
		Conversations: []*coordConversation{}, Exchanges: []*coordinationExchange{}, Runs: []coordinationRun{}, Waits: []coordinationWait{},
	}
	b := &coordinationBuilder{project: project, allowed: allowed, out: out,
		agents: map[pgtype.UUID]string{}, members: map[pgtype.UUID]string{}, issues: map[pgtype.UUID]bool{}, people: map[pgtype.UUID]bool{}}
	visible := make([]pgtype.UUID, 0, len(allowed))
	for id := range allowed {
		visible = append(visible, parseUUID(id))
	}

	scope, err := h.Queries.GetProjectCoordinationScope(ctx, db.GetProjectCoordinationScopeParams{WorkspaceID: ws, ProjectID: project.ID})
	if err != nil {
		return nil, err
	}
	out.TotalConversations, out.LedgerSince = int(scope.Conversations), coordTime(scope.LedgerSince)
	agents, err := h.Queries.ListAllAgents(ctx, ws)
	if err != nil {
		return nil, err
	}
	for _, a := range agents {
		b.agents[a.ID] = a.Name
	}
	members, err := h.Queries.ListMembersWithUser(ctx, ws)
	if err != nil {
		return nil, err
	}
	for _, m := range members {
		b.members[m.UserID] = m.UserName
	}

	notices, err := h.Queries.ListProjectCoordinationNotices(ctx, db.ListProjectCoordinationNoticesParams{
		WorkspaceID: ws, ProjectID: project.ID, OpenSince: at(openSince), Since: at(since), MaxRows: maxCoordinationNotices + 1,
	})
	if err != nil {
		return nil, err
	}
	noticesCut := len(notices) > maxCoordinationNotices
	if noticesCut {
		out.Truncated, notices = true, notices[:maxCoordinationNotices]
	}
	// The first comment a reading run wrote back is the answer to its request.
	replies := map[pgtype.UUID]string{}
	for _, n := range notices {
		b.addNotice(n, now, noticesCut)
		if n.ReplyID.Valid {
			replies[n.ReplyID] = "notice:" + uuidToString(n.ID)
		}
	}

	messages, err := h.Queries.ListProjectCoordinationMessages(ctx, db.ListProjectCoordinationMessagesParams{
		WorkspaceID: ws, ProjectID: project.ID, Since: at(since), AllowedAgents: visible, MaxRows: maxCoordinationEvents + 1,
	})
	if err != nil {
		return nil, err
	}
	if len(messages) > maxCoordinationEvents {
		out.Truncated, messages = true, messages[:maxCoordinationEvents]
	}
	for _, m := range messages {
		actor := b.actor("agent", m.AgentID)
		b.add(&coordinationExchange{
			ID: "message:" + uuidToString(m.ID), Type: "message", Kind: "comment", At: m.CreatedAt.Time.UTC(), Actor: actor, CauseID: replies[m.ID],
			State: coordNote, StateSince: coordTime(m.CreatedAt), Basis: "recorded",
			Comment: &coordComment{IssueID: uuidToString(m.IssueID), ID: uuidToString(m.ID)},
			Steps:   []coordinationStep{{Step: "sent", At: coordTime(m.CreatedAt), Actor: &actor, IssueID: uuidToString(m.SourceIssueID), RunID: uuidToString(m.TaskID)}},
		}, m.SourceIssueID, m.IssueID)
	}

	delegations, err := h.Queries.ListProjectCoordinationDelegations(ctx, db.ListProjectCoordinationDelegationsParams{
		WorkspaceID: ws, ProjectID: project.ID, Since: at(since), AllowedAgents: visible, MaxRows: maxCoordinationEvents + 1,
	})
	if err != nil {
		return nil, err
	}
	if len(delegations) > maxCoordinationEvents {
		out.Truncated, delegations = true, delegations[:maxCoordinationEvents]
	}
	for _, d := range delegations {
		from, to := b.actor("agent", d.SourceAgentID), b.actor("agent", d.AgentID)
		steps := []coordinationStep{{Step: "sent", At: coordTime(d.CreatedAt), Actor: &from, IssueID: uuidToString(d.SourceIssueID)}}
		b.add(&coordinationExchange{
			ID: "dispatch:" + uuidToString(d.ID), Type: "dispatch", Kind: "assignment", At: d.CreatedAt.Time.UTC(), Actor: from,
			State: coordNote, StateSince: coordTime(d.CreatedAt), Basis: "recorded",
			Steps: appendRunSteps(steps, "read", d.ID, d.IssueID, d.Status, d.DispatchedAt, d.CompletedAt, to),
		}, d.SourceIssueID, d.IssueID)
	}

	waits, err := h.Queries.ListProjectCoordinationWaits(ctx, db.ListProjectCoordinationWaitsParams{
		WorkspaceID: ws, ProjectID: project.ID, AllowedAgents: visible, MaxRows: maxCoordinationEvents + 1,
	})
	if err != nil {
		return nil, err
	}
	if len(waits) > maxCoordinationEvents {
		out.Truncated, waits = true, waits[:maxCoordinationEvents]
	}
	for _, t := range waits {
		wait := coordinationWait{ID: uuidToString(t.ID), IssueID: uuidToString(t.IssueID), Kind: "local_directory", Since: t.CreatedAt.Time.UTC()}
		if t.Status == "deferred" {
			wait.Kind, wait.Until = "scheduled", coordTime(t.FireAt)
		} else if t.DispatchedAt.Valid {
			wait.Since = t.DispatchedAt.Time.UTC()
		}
		out.Waits = append(out.Waits, wait)
		b.issues[t.IssueID] = true
	}
	if err := h.addComputeWaits(ctx, b); err != nil {
		return nil, err
	}

	if err := h.addConversations(ctx, b); err != nil {
		return nil, err
	}
	ids := make([]pgtype.UUID, 0, len(out.Conversations))
	for _, c := range out.Conversations {
		if c.Kind != "member" && c.Kind != "external" {
			ids = append(ids, parseUUID(c.ID))
		}
	}
	runs, err := h.Queries.ListProjectCoordinationRuns(ctx, db.ListProjectCoordinationRunsParams{
		IssueIds: ids, AllowedAgents: visible, Since: at(since), MaxRows: maxCoordinationRuns + 1,
	})
	if err != nil {
		return nil, err
	}
	if len(runs) > maxCoordinationRuns {
		out.Truncated, runs = true, runs[:maxCoordinationRuns]
	}
	for _, t := range runs {
		out.Runs = append(out.Runs, coordinationRun{ID: uuidToString(t.ID), IssueID: uuidToString(t.IssueID), Status: t.Status, Start: t.StartedAt.Time.UTC(), End: coordTime(t.CompletedAt)})
	}

	slices.SortStableFunc(out.Exchanges, func(a, b *coordinationExchange) int {
		return cmp.Or(a.At.Compare(b.At), strings.Compare(a.ID, b.ID))
	})
	for _, e := range out.Exchanges {
		switch e.State {
		case coordUndelivered, coordFailed, coordCancelled, coordNoRun, coordNoResponse:
			out.Summary.Attention++
		case coordMember:
			out.Summary.Waiting++
		case coordQueued:
			// A queue that moves is not news.
			if e.StateSince != nil && now.Sub(*e.StateSince) >= coordinationGrace {
				out.Summary.Waiting++
			}
		case coordWorking:
			out.Summary.Working++
		case coordUnknown:
			out.Summary.Unknown++
		}
	}
	out.Summary.Waiting += len(out.Waits)
	return out, nil
}

func (b *coordinationBuilder) add(e *coordinationExchange, from, to pgtype.UUID) {
	e.From, e.To = uuidToString(from), uuidToString(to)
	b.issues[from], b.issues[to] = true, true
	b.out.Exchanges = append(b.out.Exchanges, e)
}

func appendRunSteps(steps []coordinationStep, first string, run, issue pgtype.UUID, status string, start, end pgtype.Timestamptz, actor coordActor) []coordinationStep {
	step := coordinationStep{Actor: &actor, IssueID: uuidToString(issue), RunID: uuidToString(run)}
	if start.Valid {
		step.Step, step.At = first, coordTime(start)
		steps = append(steps, step)
	}
	if end.Valid && (status == "completed" || status == "failed" || status == "cancelled") {
		step.Step, step.At = "run_"+status, coordTime(end)
		steps = append(steps, step)
	}
	return steps
}

func (e *coordinationExchange) setState(s coordState) {
	e.State, e.Basis, e.Reason, e.StateSince = s.state, s.basis, s.reason, coordTime(s.since)
}

// addNotice turns one ledger row into the request and, once decided, the
// decision that went back the other way.
func (b *coordinationBuilder) addNotice(n db.ListProjectCoordinationNoticesRow, now time.Time, truncated bool) {
	id, subject, recipient := uuidToString(n.ID), uuidToString(n.IssueID), uuidToString(n.RecipientIssueID)
	hidden := n.RecipientAgentID.Valid && !b.visible(n.RecipientAgentID) || n.AckAgentID.Valid && !b.visible(n.AckAgentID)
	system := coordActor{Type: "system"}
	request := &coordinationExchange{
		ID: "notice:" + id, Type: "request", Kind: n.Kind, NoticeID: id, At: n.CreatedAt.Time.UTC(), Actor: system,
		Steps: []coordinationStep{{Step: "sent", At: coordTime(n.CreatedAt), Actor: &system, IssueID: subject}},
	}
	if n.CommentID.Valid {
		request.Comment = &coordComment{IssueID: recipient, ID: uuidToString(n.CommentID)}
	}
	request.setState(coordinationRequestState(n, now, hidden, truncated))
	if hidden {
		b.out.Restricted = true
	} else {
		if n.AckID.Valid {
			request.Steps = appendRunSteps(request.Steps, "read", n.AckID, n.RecipientIssueID, n.AckStatus, n.AckAt, n.AckCompletedAt, b.actor("agent", n.AckAgentID))
		} else if n.PendingID.Valid {
			reader := b.actor("agent", n.RecipientAgentID)
			request.Steps = append(request.Steps, coordinationStep{Step: "queued", At: coordTime(n.PendingAt), Actor: &reader, IssueID: recipient, RunID: uuidToString(n.PendingID)})
		}
		if n.ReplyID.Valid {
			reader := b.actor("agent", n.AckAgentID)
			request.Steps = append(request.Steps, coordinationStep{Step: "replied", At: coordTime(n.ReplyAt), Actor: &reader, IssueID: uuidToString(n.ReplyIssueID), RunID: uuidToString(n.AckID)})
		}
	}
	decider := b.actor(n.DecidedByType.String, n.DecidedByID)
	if n.DecidedAt.Valid {
		request.Steps = append(request.Steps, coordinationStep{Step: "decided", At: coordTime(n.DecidedAt), Actor: &decider, IssueID: recipient})
	}
	// A run records its decision before it ends, so the steps need sorting.
	slices.SortStableFunc(request.Steps, compareCoordinationSteps)
	b.add(request, n.IssueID, n.RecipientIssueID)
	if !n.DecidedAt.Valid {
		return
	}

	ownerHidden := n.NextOwnerType.String == "agent" && !b.visible(n.NextOwnerID) || n.SuccessorAgentID.Valid && !b.visible(n.SuccessorAgentID)
	decision := &coordinationExchange{
		ID: "decision:" + id, Type: "decision", Kind: n.Decision.String, NoticeID: id, CauseID: request.ID, At: n.DecidedAt.Time.UTC(), Actor: decider,
		Comment: request.Comment,
		Steps:   []coordinationStep{{Step: "decided", At: coordTime(n.DecidedAt), Actor: &decider, IssueID: recipient}},
	}
	if n.ActionID.Valid {
		decision.Comment = &coordComment{IssueID: subject, ID: uuidToString(n.ActionID)}
	}
	decision.setState(coordinationDecisionState(n, now, ownerHidden))
	if hidden || ownerHidden {
		b.out.Restricted = true
	} else {
		decision.NextAction = truncateCoordinationText(n.NextAction.String)
	}
	if n.SuccessorID.Valid && !ownerHidden {
		owner := b.actor("agent", n.SuccessorAgentID)
		step, when := "queued", n.SuccessorCreatedAt
		if n.SuccessorStartedAt.Valid {
			step, when = "restarted", n.SuccessorStartedAt
		}
		decision.Steps = append(decision.Steps, coordinationStep{Step: step, At: coordTime(when), Actor: &owner, IssueID: subject, RunID: uuidToString(n.SuccessorID)})
	}
	if n.OwnerReplyID.Valid {
		owner := b.actor("member", n.NextOwnerID)
		decision.Steps = append(decision.Steps, coordinationStep{Step: "replied", At: coordTime(n.OwnerReplyAt), Actor: &owner, IssueID: uuidToString(n.OwnerReplyIssueID)})
	}
	b.add(decision, n.RecipientIssueID, n.IssueID)
	if n.NextOwnerType.String == "member" && n.NextOwnerID.Valid && decision.State != coordNote {
		decision.To = "member:" + uuidToString(n.NextOwnerID)
		b.people[n.NextOwnerID] = true
	}
}

func compareCoordinationSteps(a, b coordinationStep) int {
	if a.At == nil || b.At == nil {
		return 0
	}
	return a.At.Compare(*b.At)
}

func truncateCoordinationText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxCoordinationText {
		return string(r[:maxCoordinationText-1]) + "…"
	}
	return s
}

// addComputeWaits adds jobs that wait for a host. A running job is work, not a wait.
func (h *Handler) addComputeWaits(ctx context.Context, b *coordinationBuilder) error {
	_, jobs := h.computeStore().snapshot(uuidToString(b.project.WorkspaceID))
	owners := map[string][]coordinationWait{}
	var ids []pgtype.UUID
	for _, job := range jobs {
		if _, ok := b.allowed[job.OwnerAgentID]; !ok || job.Status != "queued" {
			continue
		}
		since, err := time.Parse(time.RFC3339Nano, job.CreatedAt)
		if err != nil {
			continue
		}
		issue, err := util.ParseUUID(job.OwnerIssueID)
		if err != nil {
			continue
		}
		key := uuidToString(issue)
		if owners[key] == nil {
			ids = append(ids, issue)
		}
		owners[key] = append(owners[key], coordinationWait{ID: job.ID, IssueID: key, Kind: "compute", Since: since.UTC()})
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := h.Queries.ListProjectCoordinationIssues(ctx, db.ListProjectCoordinationIssuesParams{WorkspaceID: b.project.WorkspaceID, ProjectID: b.project.ID, IssueIds: ids})
	if err != nil {
		return err
	}
	for _, i := range rows {
		if waits := owners[uuidToString(i.ID)]; i.ProjectID == b.project.ID && len(waits) > 0 {
			remaining := maxCoordinationEvents - len(b.out.Waits)
			if len(waits) > remaining {
				b.out.Truncated, waits = true, waits[:remaining]
			}
			if len(waits) > 0 {
				b.out.Waits = append(b.out.Waits, waits...)
				b.issues[i.ID] = true
			}
		}
	}
	return nil
}

// Same references as the issue graph reads from depends_on metadata.
var coordinationReference = regexp.MustCompile(`(?i)[A-Z][A-Z0-9]*-\d+|[0-9a-f]{8}-[0-9a-f]{4}-[1-9a-f][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}`)

// addConversations resolves every referenced issue, its ancestors, and in
// Research the issues of its node's ancestors.
func (h *Handler) addConversations(ctx context.Context, b *coordinationBuilder) error {
	nodes := map[pgtype.UUID]db.ListProjectCoordinationNodesRow{}
	if b.project.Mode == "research" {
		rows, err := h.Queries.ListProjectCoordinationNodes(ctx, db.ListProjectCoordinationNodesParams{WorkspaceID: b.project.WorkspaceID, ProjectID: b.project.ID})
		if err != nil {
			return err
		}
		for _, n := range rows {
			nodes[n.ID] = n
		}
	}
	if len(b.issues) > 0 && b.project.ManagerIssueID.Valid {
		b.issues[b.project.ManagerIssueID] = true
	}
	// The nearest ancestor node that has a conversation of its own.
	parentIssue := func(id pgtype.UUID) pgtype.UUID {
		for seen := 0; seen <= len(nodes); seen++ {
			n, ok := nodes[nodes[id].ParentNodeID]
			if !ok {
				break
			}
			if n.IssueID.Valid {
				return n.IssueID
			}
			id = n.ID
		}
		return pgtype.UUID{}
	}
	var issues []db.ListProjectCoordinationIssuesRow
	for {
		ids := make([]pgtype.UUID, 0, len(b.issues))
		for id := range b.issues {
			ids = append(ids, id)
		}
		var err error
		issues, err = h.Queries.ListProjectCoordinationIssues(ctx, db.ListProjectCoordinationIssuesParams{WorkspaceID: b.project.WorkspaceID, ProjectID: b.project.ID, IssueIds: ids})
		if err != nil {
			return err
		}
		grew := false
		for _, i := range issues {
			b.issues[i.ID] = true
			if i.NodeID.Valid {
				if up := parentIssue(i.NodeID); up.Valid && !b.issues[up] {
					b.issues[up], grew = true, true
				}
			}
		}
		if !grew {
			break
		}
	}

	prefix := h.getIssuePrefix(ctx, b.project.WorkspaceID)
	byRef := map[string]string{}
	for _, i := range issues {
		id := uuidToString(i.ID)
		byRef[strings.ToUpper(id)], byRef[strings.ToUpper(prefix+"-"+strconv.Itoa(int(i.Number)))] = id, id
	}
	for _, i := range issues {
		c := &coordConversation{
			ID: uuidToString(i.ID), Kind: "issue", Title: i.Title, Identifier: prefix + "-" + strconv.Itoa(int(i.Number)),
			Status: i.Status, OpenedAt: coordTime(i.CreatedAt), DependsOn: []string{},
		}
		switch {
		case i.ID == b.project.ManagerIssueID:
			c.Kind = "manager"
		case i.ProjectID != b.project.ID:
			c.Kind = "external"
		case i.NodeID.Valid:
			c.NodeID = uuidToString(i.NodeID)
			if i.Binding == "direct" {
				c.Kind, c.Title, c.Status = "node", nodes[i.NodeID].Title, nodes[i.NodeID].Status
			}
		}
		if c.Kind != "external" && c.Kind != "manager" {
			parent := i.ParentIssueID
			if c.Kind == "node" {
				parent = parentIssue(i.NodeID)
			}
			if b.issues[parent] {
				c.ParentID = uuidToString(parent)
			}
			for _, ref := range coordinationReference.FindAllString(i.DependsOn, 20) {
				if id := byRef[strings.ToUpper(ref)]; id != "" && id != c.ID && !slices.Contains(c.DependsOn, id) {
					c.DependsOn = append(c.DependsOn, id)
				}
			}
		}
		if i.AssigneeType.Valid && i.AssigneeID.Valid {
			if a := b.actor(i.AssigneeType.String, i.AssigneeID); a.Type != "hidden" {
				c.Assignee = &a
			}
		}
		b.out.Conversations = append(b.out.Conversations, c)
	}
	people := make([]*coordConversation, 0, len(b.people))
	for id := range b.people {
		people = append(people, &coordConversation{ID: "member:" + uuidToString(id), Kind: "member", Title: b.members[id], DependsOn: []string{}})
	}
	slices.SortFunc(people, func(a, b *coordConversation) int { return strings.Compare(a.ID, b.ID) })
	b.out.Conversations = append(b.out.Conversations, people...)
	return nil
}
