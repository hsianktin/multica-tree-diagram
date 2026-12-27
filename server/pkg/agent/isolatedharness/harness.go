// Package isolatedharness provides a side-effect-free execution harness for
// validating role separation, execution gates and replay enforcement before a
// provider rollout.
package isolatedharness

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
)

// AdmissionFunc adapts the isolated gate to the production dispatch seam.
// It is intentionally side-effect free and returns the gate's auditable error.
func (h *Harness) AdmissionFunc() func(context.Context, string, string, string, string) error {
	return func(_ context.Context, eventID, issueID, agentID, kind string) error {
		h.mu.Lock()
		role := h.roles[key(issueID, agentID)]
		h.mu.Unlock()
		if role == "" {
			// Existing package callers construct worker fixtures directly. Keep
			// that path valid while production registrations take precedence.
			role = RoleWorker
		}
		result := h.Handle(Event{ID: eventID, IssueID: issueID, AgentID: agentID, Role: role, Kind: kind})
		return result.Error
	}
}

type Role string

const (
	RoleMainAgent   Role = "main-agent"
	RoleNodeManager Role = "node-manager"
	RoleWorker      Role = "worker"
)

type RoleSpec struct {
	SystemPrompt, OutputSchema, ContextNamespace string
}

// Config is deliberately independent from production projects and notification
// routes. Provider is a label only so the harness never starts a real provider.
type Config struct {
	Provider, Runtime, Project, NotificationNamespace string
	Roles                                             map[Role]RoleSpec
}

func SimulatorConfig() Config {
	return Config{
		Provider:              "simulator",
		Runtime:               "isolated",
		Project:               "isolated-harness",
		NotificationNamespace: "isolated-harness",
		Roles: map[Role]RoleSpec{
			RoleMainAgent:   {"Review the node and issue goals, assess whether the claimed purpose was achieved and whether the result advances the overall goal, then coordinate the next action.", "decision,rationale,evidence,goal_review,issue_goal,outcome_assessment,overall_impact,next_action,recipient,blocker_owner,can_resolve,user_notification", "isolated/main-agent"},
			RoleNodeManager: {"Review the node and issue goals, assess whether the claimed purpose was achieved and whether the result advances the overall goal, then decide and hand off the next action. For blockers identify the responsible owner and resolve agent-owned work yourself or assign it to that agent. Treat a user as responsible only after checking that agent recovery is impossible, then use the workspace escalation route.", "decision,rationale,evidence,goal_review,issue_goal,outcome_assessment,overall_impact,next_action,recipient,blocker_owner,can_resolve,user_notification", "isolated/node-manager"},
			RoleWorker:      {"Execute exactly one issue, report its result, and state whether its issue goal and the parent node goal were achieved and how the result affects the overall goal.", "decision,rationale,evidence,goal_review,issue_goal,outcome_assessment,overall_impact,next_action,recipient,blocker_owner,can_resolve,user_notification", "isolated/worker"},
		},
	}
}

type DecisionPacket struct {
	Decision, Rationale, Evidence, GoalReview, IssueGoal, OutcomeAssessment, OverallImpact string
	NextAction, Recipient, BlockerOwner, CanResolve, UserNotification                      string
}

func (p DecisionPacket) Valid() bool {
	return strings.TrimSpace(p.Decision) != "" &&
		strings.TrimSpace(p.Rationale) != "" &&
		strings.TrimSpace(p.Evidence) != "" &&
		strings.TrimSpace(p.GoalReview) != "" &&
		strings.TrimSpace(p.IssueGoal) != "" &&
		strings.TrimSpace(p.OutcomeAssessment) != "" &&
		strings.TrimSpace(p.OverallImpact) != "" &&
		strings.TrimSpace(p.NextAction) != "" &&
		strings.TrimSpace(p.Recipient) != "" &&
		strings.TrimSpace(p.BlockerOwner) != "" &&
		strings.TrimSpace(p.CanResolve) != "" &&
		strings.TrimSpace(p.UserNotification) != ""
}

// Event is one delivery or decision attempt. ThreadID is optional; when a
// caller asks for a non-canonical thread the gate records a violation and
// merges the event into the canonical (issue, agent, role) thread.
type Event struct {
	ID, IssueID, AgentID string
	Role                 Role
	Kind                 string
	ThreadID             string
	Packet               DecisionPacket
}

// NodeSpec is the required contract for every root and child reasoning node.
// A node has one scalar goal (not a list), one deliverable, one acceptance
// condition, one dependency declaration, and one stop condition.
type NodeSpec struct {
	Goal          string
	Deliverable   string
	Acceptance    string
	Dependency    string
	StopCondition string
}

func (s NodeSpec) Missing() []string {
	var missing []string
	for name, value := range map[string]string{
		"goal": s.Goal, "deliverable": s.Deliverable, "acceptance": s.Acceptance,
		"dependency": s.Dependency, "stop_condition": s.StopCondition,
	} {
		if strings.TrimSpace(value) == "" {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	return missing
}

// Node is one macro-level reasoning-tree objective. A node may own many
// concrete issues; each issue belongs to exactly one node. A node also has at
// most one parent and at most one successor.
type Node struct {
	ID, ParentID  string
	Goal          string
	Deliverable   string
	Acceptance    string
	Dependency    string
	StopCondition string
	IssueIDs      map[string]bool
	SuccessorID   string
}

type Binding struct {
	ThreadID, ContextID string
	Role                Role
	NodeID, IssueID     string
	AgentID             string
}

// Registration is the controlled startup contract for production-wired
// replay. IDs come from the real issue/tree records, while the harness keeps
// its own in-memory audit state and never writes those records.
type Registration struct {
	NodeID, ParentNodeID string
	Node                 NodeSpec
	IssueID, AgentID     string
	Role                 Role
}

type Run struct {
	ID      string
	Binding Binding
	Active  bool
}

// Violation is an auditable rejection or coalescing decision made by a gate.
type Violation struct {
	EventID, IssueID, AgentID, Kind, Code, Message string
}

type Result struct {
	Binding                        Binding
	Run                            Run
	Duplicate, Coalesced, Rejected bool
	Violations                     []Violation
	Error                          error
}

type ReplayReport struct {
	Events, Bindings, Threads, Runs           int
	Duplicates, Coalesced, Rejected, Accepted int
	Violations                                []Violation
}

type Harness struct {
	mu              sync.Mutex
	config          Config
	bindings        map[string]Binding
	nodes           map[string]Node
	issueNodes      map[string]string
	roles           map[string]Role // issue + agent -> isolated role
	runs            map[string]Run  // keyed by issue ID: one active run per issue
	events          map[string]Result
	blocked         map[string]bool
	acceptDecisions map[string]string
	sequence        uint64
	runsStarted     int
	acceptedCount   int
}

func New(config Config) (*Harness, error) {
	if config.Provider == "" || config.Runtime == "" || config.Project == "" {
		return nil, errors.New("isolated provider, runtime, and project are required")
	}
	if len(config.Roles) != 3 {
		return nil, errors.New("all three isolated roles are required")
	}
	for _, role := range []Role{RoleMainAgent, RoleNodeManager, RoleWorker} {
		spec, ok := config.Roles[role]
		if !ok || spec.SystemPrompt == "" || spec.OutputSchema == "" || spec.ContextNamespace == "" {
			return nil, fmt.Errorf("isolated role %q requires prompt, schema, and namespace", role)
		}
	}
	return &Harness{
		config:          config,
		bindings:        map[string]Binding{},
		nodes:           map[string]Node{},
		issueNodes:      map[string]string{},
		roles:           map[string]Role{},
		runs:            map[string]Run{},
		events:          map[string]Result{},
		blocked:         map[string]bool{},
		acceptDecisions: map[string]string{},
	}, nil
}

// Register adds one real node/issue/agent mapping. NodeID may already exist so
// callers can register many issues against one node.
func (h *Harness) Register(r Registration) error {
	if r.NodeID == "" || r.IssueID == "" || r.AgentID == "" || r.Role == "" {
		return errors.New("node, issue, agent, and role are required")
	}
	if _, ok := h.nodes[r.NodeID]; !ok {
		if err := h.RegisterNode(r.NodeID, r.ParentNodeID, r.Node); err != nil {
			return err
		}
	}
	if err := h.BindIssueToNode(r.NodeID, r.IssueID); err != nil {
		return err
	}
	if _, ok := h.config.Roles[r.Role]; !ok {
		return fmt.Errorf("unknown isolated role %q", r.Role)
	}
	h.mu.Lock()
	h.roles[key(r.IssueID, r.AgentID)] = r.Role
	h.mu.Unlock()
	return nil
}

// LoadRegistrations reads a JSON array used by isolated startup. This explicit
// file gate prevents accidental production coupling and makes the replay input
// reproducible.
func (h *Harness) LoadRegistrations(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read isolated registrations: %w", err)
	}
	var registrations []Registration
	if err := json.Unmarshal(b, &registrations); err != nil {
		return fmt.Errorf("decode isolated registrations: %w", err)
	}
	for _, r := range registrations {
		if err := h.Register(r); err != nil {
			return err
		}
	}
	return h.ValidateTree()
}

func key(issue, agent string, role ...Role) string {
	k := issue + "\x00" + agent
	if len(role) > 0 {
		k += "\x00" + string(role[0])
	}
	return k
}

func stable(prefix, value string) string {
	h := sha256.Sum256([]byte(prefix + "\x00" + value))
	return prefix + "-" + hex.EncodeToString(h[:8])
}

// RegisterNode creates a root (parentID == "") or child reasoning node. Every
// node must satisfy the full single-goal contract up front; a reasoning tree
// has exactly one root. Children must reference an existing parent, so no
// orphan or recycled parent can be introduced later.
func (h *Harness) RegisterNode(id, parentID string, spec NodeSpec) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if strings.TrimSpace(id) == "" {
		return errors.New("node id is required")
	}
	if _, exists := h.nodes[id]; exists {
		return fmt.Errorf("node %q already registered", id)
	}
	if missing := spec.Missing(); len(missing) > 0 {
		return fmt.Errorf("node %q missing required fields: %s", id, strings.Join(missing, ", "))
	}
	if parentID == "" {
		if n, ok := h.rootNodeLocked(); ok {
			return fmt.Errorf("tree already has root %q; refusing second root %q", n, id)
		}
	} else {
		if parentID == id {
			return fmt.Errorf("node %q cannot be its own parent", id)
		}
		if _, ok := h.nodes[parentID]; !ok {
			return fmt.Errorf("parent node %q must exist before child %q (orphan rejected)", parentID, id)
		}
	}
	h.nodes[id] = Node{
		ID: id, ParentID: parentID,
		Goal: spec.Goal, Deliverable: spec.Deliverable, Acceptance: spec.Acceptance,
		Dependency: spec.Dependency, StopCondition: spec.StopCondition,
		IssueIDs: map[string]bool{},
	}
	return nil
}

func (h *Harness) rootNodeLocked() (string, bool) {
	for id, n := range h.nodes {
		if n.ParentID == "" {
			return id, true
		}
	}
	return "", false
}

// BindIssueToNode binds a concrete issue to a macro-level node. A node may own
// many issues, while each issue belongs to exactly one node.
func (h *Harness) BindIssueToNode(nodeID, issueID string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	n, ok := h.nodes[nodeID]
	if !ok {
		return errors.New("node must be registered before binding an issue")
	}
	if strings.TrimSpace(issueID) == "" {
		return errors.New("issue id is required")
	}
	if prior, ok := h.issueNodes[issueID]; ok {
		if prior == nodeID {
			return nil
		}
		return fmt.Errorf("issue %q already belongs to node %q; exactly one node is allowed", issueID, prior)
	}
	if n.IssueIDs == nil {
		n.IssueIDs = map[string]bool{}
	}
	n.IssueIDs[issueID] = true
	h.nodes[nodeID] = n
	h.issueNodes[issueID] = nodeID
	return nil
}

// SetSuccessor sets the single forward successor edge between two nodes. It
// rejects self edges, cycles, alternate successors, and two nodes claiming the
// same successor.
func (h *Harness) SetSuccessor(fromNodeID, toNodeID string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	from, ok := h.nodes[fromNodeID]
	if !ok {
		return fmt.Errorf("successor source node %q is not registered", fromNodeID)
	}
	if _, ok := h.nodes[toNodeID]; !ok {
		return fmt.Errorf("successor target node %q is not registered", toNodeID)
	}
	if fromNodeID == toNodeID {
		return errors.New("node cannot be its own successor")
	}
	if from.SuccessorID == toNodeID {
		return nil
	}
	if from.SuccessorID != "" {
		return fmt.Errorf("node %q already has successor %q; duplicate successor %q rejected", fromNodeID, from.SuccessorID, toNodeID)
	}
	for id, n := range h.nodes {
		if id != fromNodeID && n.SuccessorID == toNodeID {
			return fmt.Errorf("node %q already has predecessor %q; duplicate successor edge rejected", toNodeID, id)
		}
	}
	for cur := toNodeID; cur != ""; {
		if cur == fromNodeID {
			return fmt.Errorf("successor edge %s -> %s creates a cycle", fromNodeID, toNodeID)
		}
		cur = h.nodes[cur].SuccessorID
	}
	from.SuccessorID = toNodeID
	h.nodes[fromNodeID] = from
	return nil
}

// ValidateTree checks the structural invariants used by the audit gate.
func (h *Harness) ValidateTree() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.nodes) == 0 {
		return errors.New("tree has no nodes")
	}
	roots := 0
	for id, n := range h.nodes {
		if n.ParentID == "" {
			roots++
			continue
		}
		if _, ok := h.nodes[n.ParentID]; !ok {
			return fmt.Errorf("node %q is an orphan: parent %q missing", id, n.ParentID)
		}
	}
	if roots != 1 {
		return fmt.Errorf("tree must have exactly one root, got %d", roots)
	}
	if missing := h.missingNodeFieldsLocked(); len(missing) > 0 {
		return fmt.Errorf("nodes missing contract fields: %s", strings.Join(missing, ", "))
	}
	for issue, nodeID := range h.issueNodes {
		n, ok := h.nodes[nodeID]
		if !ok || !n.IssueIDs[issue] {
			return fmt.Errorf("issue %q has inconsistent node binding %q", issue, nodeID)
		}
	}
	for nodeID, n := range h.nodes {
		for issue := range n.IssueIDs {
			if mapped, ok := h.issueNodes[issue]; !ok || mapped != nodeID {
				return fmt.Errorf("node %q claims issue %q but issue maps to %q", nodeID, issue, mapped)
			}
		}
	}
	seenTargets := map[string]string{}
	for id, n := range h.nodes {
		if n.SuccessorID == "" {
			continue
		}
		if _, ok := h.nodes[n.SuccessorID]; !ok {
			return fmt.Errorf("node %q successor %q missing", id, n.SuccessorID)
		}
		if prior, ok := seenTargets[n.SuccessorID]; ok {
			return fmt.Errorf("duplicate successor %q from %q and %q", n.SuccessorID, prior, id)
		}
		seenTargets[n.SuccessorID] = id
	}
	return nil
}

func (h *Harness) missingNodeFieldsLocked() []string {
	var missing []string
	for id, n := range h.nodes {
		spec := NodeSpec{Goal: n.Goal, Deliverable: n.Deliverable, Acceptance: n.Acceptance, Dependency: n.Dependency, StopCondition: n.StopCondition}
		if fields := spec.Missing(); len(fields) > 0 {
			missing = append(missing, id+":"+strings.Join(fields, "+"))
		}
	}
	sort.Strings(missing)
	return missing
}

// CanonicalRecipient returns the only recipient a node manager may hand off
// to: main-agent for the root, or the canonical parent node manager otherwise.
func (h *Harness) CanonicalRecipient(nodeID string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.canonicalRecipientLocked(nodeID)
}

func (h *Harness) canonicalRecipientLocked(nodeID string) (string, error) {
	n, ok := h.nodes[nodeID]
	if !ok {
		return "", fmt.Errorf("node %q is not registered", nodeID)
	}
	if n.ParentID == "" {
		return "main-agent", nil
	}
	return "node-manager:" + n.ParentID, nil
}

func (h *Harness) binding(issue, agent string, role Role) Binding {
	k := key(issue, agent, role)
	if b, ok := h.bindings[k]; ok {
		return b
	}
	spec := h.config.Roles[role]
	namespace := spec.ContextNamespace + "\x00" + k
	b := Binding{
		ThreadID:  stable("thread", namespace),
		ContextID: stable("context", namespace),
		Role:      role,
		NodeID:    h.issueNodes[issue],
		IssueID:   issue,
		AgentID:   agent,
	}
	h.bindings[k] = b
	return b
}

func isResolution(kind string) bool {
	switch kind {
	case "resume", "recovery", "reassign", "blocked":
		return true
	}
	return false
}

func requiresPacket(kind string) bool {
	switch kind {
	case "result", "review", "accept", "complete", "resume", "recovery", "reassign", "blocked":
		return true
	}
	return false
}

func isAcceptDecision(e Event) bool {
	if e.Kind == "accept" {
		return true
	}
	if e.Kind != "review" {
		return false
	}
	d := strings.ToLower(strings.TrimSpace(e.Packet.Decision))
	return d == "accept" || strings.HasPrefix(d, "accept_") || strings.HasPrefix(d, "accept ") || strings.HasPrefix(d, "accept+")
}

func (h *Harness) violation(e Event, code, message string) Violation {
	return Violation{
		EventID: e.ID,
		IssueID: e.IssueID,
		AgentID: e.AgentID,
		Kind:    e.Kind,
		Code:    code,
		Message: message,
	}
}

func (h *Harness) reject(e Event, binding Binding, violations []Violation, code, message string) Result {
	violations = append(violations, h.violation(e, code, message))
	r := Result{
		Binding:    binding,
		Coalesced:  len(violations) > 1,
		Rejected:   true,
		Violations: violations,
		Error:      errors.New(message),
	}
	h.events[e.ID] = r
	return r
}

// Handle applies all execution gates to one event. It never starts a real
// provider and never mutates production state.
func (h *Harness) Handle(e Event) Result {
	h.mu.Lock()
	defer h.mu.Unlock()

	if e.ID == "" || e.IssueID == "" || e.AgentID == "" || e.Role == "" {
		msg := "event id, issue id, agent id, and role are required"
		r := Result{Rejected: true, Error: errors.New(msg)}
		if e.ID != "" {
			h.events[e.ID] = r
		}
		return r
	}
	if _, ok := h.config.Roles[e.Role]; !ok {
		return h.reject(e, Binding{}, nil, "invalid_role", fmt.Sprintf("unknown isolated role %q", e.Role))
	}

	// Duplicate notification delivery: return the first outcome and blend it
	// into the canonical event instead of creating another run or thread.
	if prior, ok := h.events[e.ID]; ok {
		prior.Duplicate = true
		prior.Coalesced = true
		prior.Violations = append(append([]Violation{}, prior.Violations...),
			h.violation(e, "duplicate_event", "duplicate event delivery coalesced into canonical record"))
		h.events[e.ID] = prior
		return prior
	}

	nodeID, bound := h.issueNodes[e.IssueID]
	if !bound {
		return h.reject(e, Binding{}, nil, "orphan_issue",
			fmt.Sprintf("issue %q has no backing reasoning node; orphan work rejected", e.IssueID))
	}
	b := h.binding(e.IssueID, e.AgentID, e.Role)
	var violations []Violation
	coalesced := false

	// A caller asking for another thread is merged into the canonical one.
	if e.ThreadID != "" && e.ThreadID != b.ThreadID {
		violations = append(violations, h.violation(e, "duplicate_thread",
			fmt.Sprintf("requested thread %s merged into canonical thread %s", e.ThreadID, b.ThreadID)))
		coalesced = true
	}

	// Mandatory structured handoff validation for settlement/decision events.
	if requiresPacket(e.Kind) && !e.Packet.Valid() {
		return h.reject(e, b, violations, "invalid_handoff",
			"decision packet requires decision, rationale, evidence, next_action, and recipient")
	}

	// A node manager may only hand off to its canonical parent manager (or to
	// main-agent when it manages the root node).
	if e.Role == RoleNodeManager && requiresPacket(e.Kind) {
		canonical, err := h.canonicalRecipientLocked(nodeID)
		if err != nil {
			return h.reject(e, b, violations, "orphan_issue", err.Error())
		}
		if strings.TrimSpace(e.Packet.Recipient) != canonical {
			return h.reject(e, b, violations, "noncanonical_handoff",
				fmt.Sprintf("node manager for %s may only hand off to %s, got %s", nodeID, canonical, e.Packet.Recipient))
		}
	}

	// Blocked-aware dispatch freeze: only explicit resume/reassign/blocked
	// decisions may pass until the issue leaves the blocked state.
	if h.blocked[e.IssueID] && !isResolution(e.Kind) {
		return h.reject(e, b, violations, "dispatch_while_blocked",
			"issue is blocked; explicit resume, reassign, or blocked decision required")
	}

	switch e.Kind {
	case "blocked":
		h.blocked[e.IssueID] = true
		if run, ok := h.runs[e.IssueID]; ok {
			run.Active = false
			h.runs[e.IssueID] = run
		}
		r := Result{
			Binding:    b,
			Coalesced:  coalesced,
			Violations: violations,
		}
		h.events[e.ID] = r
		return r

	case "resume", "recovery", "reassign":
		h.blocked[e.IssueID] = false
		r := Result{
			Binding:    b,
			Coalesced:  coalesced,
			Violations: violations,
		}
		h.events[e.ID] = r
		return r
	}

	// Duplicate settlement (accept) is rejected even when a fresh notification
	// ID delivers it: the issue has already been accepted.
	if isAcceptDecision(e) {
		decision := strings.ToLower(strings.TrimSpace(e.Packet.Decision))
		if _, ok := h.acceptDecisions[e.IssueID]; ok {
			return h.reject(e, b, violations, "duplicate_accept",
				"duplicate accept decision rejected; issue already accepted")
		}
		h.acceptDecisions[e.IssueID] = decision
		h.acceptedCount++
	}

	// Same issue single active run. The same canonical binding reuses its
	// active run; a different binding is rejected rather than run concurrently.
	if run, ok := h.runs[e.IssueID]; ok && run.Active {
		if run.Binding.IssueID == b.IssueID && run.Binding.AgentID == b.AgentID && run.Binding.Role == b.Role {
			r := Result{
				Binding:    b,
				Run:        run,
				Coalesced:  coalesced,
				Violations: violations,
			}
			h.events[e.ID] = r
			return r
		}
		return h.reject(e, b, violations, "concurrent_run",
			fmt.Sprintf("issue already has active run %s for %s/%s; refusing another binding", run.ID, run.Binding.Role, run.Binding.AgentID))
	}

	h.sequence++
	h.runsStarted++
	run := Run{
		ID:      fmt.Sprintf("run-%d", h.sequence),
		Binding: b,
		Active:  true,
	}
	h.runs[e.IssueID] = run
	r := Result{
		Binding:    b,
		Run:        run,
		Coalesced:  coalesced,
		Violations: violations,
	}
	h.events[e.ID] = r
	return r
}

func (h *Harness) ValidateHandoff(p DecisionPacket) error {
	if !p.Valid() {
		return errors.New("decision packet requires decision, rationale, evidence, next_action, and recipient")
	}
	return nil
}

func (h *Harness) ActiveRun(issue, agent string) (Run, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r, ok := h.runs[issue]
	if !ok || !r.Active || r.Binding.AgentID != agent {
		return Run{}, false
	}
	return r, true
}

func (h *Harness) Binding(issue, agent string) (Binding, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	b, ok := h.bindings[key(issue, agent, RoleWorker)]
	return b, ok
}

func (h *Harness) BindingForRole(issue, agent string, role Role) (Binding, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	b, ok := h.bindings[key(issue, agent, role)]
	return b, ok
}

// Replay processes a failure fixture and returns an auditable report with all
// gate violations instead of stopping at the first rejection.
func (h *Harness) Replay(events []Event) (ReplayReport, error) {
	report := ReplayReport{Events: len(events)}
	for _, e := range events {
		r := h.Handle(e)
		if r.Duplicate {
			report.Duplicates++
		}
		if r.Coalesced {
			report.Coalesced++
		}
		if r.Rejected {
			report.Rejected++
		}
		report.Violations = append(report.Violations, r.Violations...)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	report.Bindings = len(h.bindings)
	threads := map[string]bool{}
	for _, b := range h.bindings {
		threads[b.ThreadID] = true
	}
	report.Threads = len(threads)
	report.Runs = h.runsStarted
	report.Accepted = h.acceptedCount
	return report, nil
}
