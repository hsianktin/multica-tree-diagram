// Package proptree evaluates the logic gates of a proposition tree.
//
// A node's children are grouped by gate: one gate per (parent, gate type). The
// gate types and their effect on the parent are
//
//	OR          any child proved            → parent proved
//	            every child refuted         → gate refuted (this route failed)
//	AND         every child proved          → parent proved
//	            any child refuted           → gate refuted (this route failed)
//	REFUTATION  any child proved            → parent refuted
//	            every child refuted         → gate refuted (no effect on parent)
//	SUBSET      independent exploration: tracks branch outcomes without
//	            concluding the parent or inheriting pruning from it
//
// A parent with several gates has several independent routes. It is proved
// when one AND/OR route is satisfied, refuted when a REFUTATION gate is
// satisfied, and also refuted when it has AND/OR routes and every one of them
// has failed. Only AND/OR gates with at least one child count as routes: an
// empty gate neither keeps its parent open nor fails it. A satisfied
// REFUTATION gate outranks a satisfied proof route; in the live system the
// first conclusion wins anyway, because it prunes the rest.
//
// When a node concludes (proved or refuted), still-open logical descendants
// (pending or running) are pruned. Pruning stops at every SUBSET edge. When an AND route fails but
// its parent stays open through another route, the open siblings on that
// route are pruned too. Concluded nodes propagate upward until the root or a
// node that stays open.
//
// The package is pure: callers load the tree, call Propagate, and persist the
// returned changes.
package proptree

import "sort"

// Node statuses.
const (
	StatusPending = "pending"
	StatusRunning = "running"
	StatusProved  = "proved"
	StatusRefuted = "refuted"
	StatusPruned  = "pruned"
	StatusStale   = "stale"
)

// Gate types.
const (
	GateAnd        = "AND"
	GateOr         = "OR"
	GateSubset     = "SUBSET"
	GateRefutation = "REFUTATION"
)

// Gate statuses.
const (
	GatePending   = "pending"
	GateSatisfied = "satisfied"
	GateRefuted   = "refuted"
)

// Node is the part of a proposition node the evaluator needs.
type Node struct {
	ID       string
	ParentID string // empty for the root
	GateID   string // empty for the root
	Status   string
}

// Gate is the part of a logic gate the evaluator needs.
type Gate struct {
	ID       string
	ParentID string
	Type     string
	Status   string
}

// NodeChange is a status change the evaluator decided.
type NodeChange struct {
	NodeID string
	Status string
}

// GateChange is a gate whose status changed, with the nodes it affected.
type GateChange struct {
	GateID string
	Status string
	// PropagatedNodeIDs are nodes concluded as a consequence of this gate
	// (its parent, when the gate decided it).
	PropagatedNodeIDs []string
	// PrunedNodeIDs are open nodes pruned because of this gate's evaluation.
	PrunedNodeIDs []string
}

// Outcome lists every change in the order it was decided.
type Outcome struct {
	Nodes  []NodeChange
	Gates  []GateChange
	Pruned []string
}

// IsOpen reports whether a node can still be concluded or pruned.
func IsOpen(status string) bool { return status == StatusPending || status == StatusRunning }

// IsConclusion reports whether status is a verdict a node can be given.
func IsConclusion(status string) bool { return status == StatusProved || status == StatusRefuted }

type tree struct {
	nodes        map[string]*Node
	gates        map[string]*Gate
	gatesOf      map[string][]*Gate
	childrenOf   map[string][]*Node // by parent node
	gateChildren map[string][]*Node // by gate
}

func newTree(nodes []Node, gates []Gate) *tree {
	t := &tree{
		nodes: map[string]*Node{}, gates: map[string]*Gate{},
		gatesOf: map[string][]*Gate{}, childrenOf: map[string][]*Node{}, gateChildren: map[string][]*Node{},
	}
	for i := range nodes {
		n := nodes[i]
		t.nodes[n.ID] = &n
	}
	for i := range gates {
		g := gates[i]
		t.gates[g.ID] = &g
		t.gatesOf[g.ParentID] = append(t.gatesOf[g.ParentID], &g)
	}
	for i := range nodes {
		n := t.nodes[nodes[i].ID]
		if n.ParentID != "" {
			t.childrenOf[n.ParentID] = append(t.childrenOf[n.ParentID], n)
		}
		if n.GateID != "" {
			t.gateChildren[n.GateID] = append(t.gateChildren[n.GateID], n)
		}
	}
	return t
}

// GateStatus derives a gate's status from its children's statuses.
func GateStatus(gateType string, children []string) string {
	if len(children) == 0 {
		return GatePending
	}
	proved, refuted := 0, 0
	for _, s := range children {
		switch s {
		case StatusProved:
			proved++
		case StatusRefuted:
			refuted++
		}
	}
	switch gateType {
	case GateOr, GateRefutation:
		if proved > 0 {
			return GateSatisfied
		}
		if refuted == len(children) {
			return GateRefuted
		}
	case GateAnd, GateSubset:
		if refuted > 0 {
			return GateRefuted
		}
		if proved == len(children) {
			return GateSatisfied
		}
	}
	return GatePending
}

func (t *tree) gateStatus(g *Gate) string {
	children := t.gateChildren[g.ID]
	statuses := make([]string, len(children))
	for i, c := range children {
		statuses[i] = c.Status
	}
	return GateStatus(g.Type, statuses)
}

// Route is one gate of a parent as its children currently stand.
type Route struct {
	Type    string
	Status  string
	Members int // number of children on the gate
}

// Verdict decides an open parent's conclusion from its gates, or "".
//
// Only AND/OR gates with at least one child are proof routes. A gate whose
// last child was moved, merged or demoted away carries no work, so it can
// neither keep the parent open nor fail it; a parent left with no proof
// routes stays undecided.
func Verdict(routes []Route) string {
	viable, failed := 0, 0
	proved := false
	for _, g := range routes {
		switch g.Type {
		case GateRefutation:
			if g.Status == GateSatisfied {
				return StatusRefuted
			}
		case GateAnd, GateOr:
			if g.Members == 0 {
				continue
			}
			viable++
			switch g.Status {
			case GateSatisfied:
				proved = true
			case GateRefuted:
				failed++
			}
		}
	}
	if proved {
		return StatusProved
	}
	if viable > 0 && failed == viable {
		return StatusRefuted
	}
	return ""
}

// verdict decides an open parent's conclusion from its gates, or "".
func (t *tree) verdict(parentID string) string {
	gates := t.gatesOf[parentID]
	routes := make([]Route, len(gates))
	for i, g := range gates {
		routes[i] = Route{Type: g.Type, Status: g.Status, Members: len(t.gateChildren[g.ID])}
	}
	return Verdict(routes)
}

type evaluator struct {
	*tree
	out        Outcome
	gateOrder  []*GateChange
	gateRecord map[string]*GateChange
}

func (e *evaluator) record(g *Gate) *GateChange {
	if rec, ok := e.gateRecord[g.ID]; ok {
		return rec
	}
	rec := &GateChange{GateID: g.ID, Status: g.Status}
	e.gateOrder = append(e.gateOrder, rec)
	e.gateRecord[g.ID] = rec
	return rec
}

// prune marks open nodes reachable from roots without crossing SUBSET edges.
func (e *evaluator) prune(roots []*Node, cause *GateChange) {
	stack := append([]*Node(nil), roots...)
	for len(stack) > 0 {
		n := stack[0]
		stack = stack[1:]
		if g := e.gates[n.GateID]; g != nil && g.Type == GateSubset {
			continue
		}
		if IsOpen(n.Status) {
			n.Status = StatusPruned
			e.out.Nodes = append(e.out.Nodes, NodeChange{NodeID: n.ID, Status: StatusPruned})
			e.out.Pruned = append(e.out.Pruned, n.ID)
			if cause != nil {
				cause.PrunedNodeIDs = append(cause.PrunedNodeIDs, n.ID)
			}
		}
		stack = append(stack, e.childrenOf[n.ID]...)
	}
}

// Propagate applies the conclusion already recorded on each node in concluded
// (its Status must be proved or refuted in nodes) and returns every further
// change. The concluded nodes themselves are not listed in Outcome.Nodes.
func Propagate(nodes []Node, gates []Gate, concluded ...string) Outcome {
	e := &evaluator{tree: newTree(nodes, gates), gateRecord: map[string]*GateChange{}}
	// A stored gate status can lag its current membership: a branch added to
	// a failed OR route reopens it. Verdicts must read the gates as their
	// children stand now, so re-derive every gate before propagating.
	e.refreshGates()
	queue := append([]string(nil), concluded...)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		n := e.nodes[id]
		if n == nil || !IsConclusion(n.Status) {
			continue
		}
		// Prune the redundant logical descendants.
		e.prune(e.childrenOf[n.ID], nil)

		g := e.gates[n.GateID]
		if g == nil || g.Type == GateSubset {
			continue
		}
		before := g.Status
		g.Status = e.gateStatus(g)
		var rec *GateChange
		if g.Status != before {
			rec = e.record(g)
			rec.Status = g.Status
		}
		parent := e.nodes[g.ParentID]
		if parent == nil || !IsOpen(parent.Status) {
			continue
		}
		if v := e.verdict(parent.ID); v != "" {
			if rec == nil {
				rec = e.record(g)
			}
			parent.Status = v
			e.out.Nodes = append(e.out.Nodes, NodeChange{NodeID: parent.ID, Status: v})
			rec.PropagatedNodeIDs = append(rec.PropagatedNodeIDs, parent.ID)
			// Prune the parent's open subtree now so the pruning is
			// attributed to the gate that decided it.
			e.prune(e.childrenOf[parent.ID], rec)
			queue = append(queue, parent.ID)
			continue
		}
		if g.Type == GateAnd && g.Status == GateRefuted {
			// This route failed but the parent stays open through another
			// one: the open siblings on this route are redundant. The
			// gate's transition may already be recorded (refreshGates saw
			// it first), so attribute the pruning to that same record.
			for _, c := range e.gateChildren[g.ID] {
				if IsOpen(c.Status) {
					e.prune(e.gateChildren[g.ID], e.record(g))
					break
				}
			}
		}
	}
	// Re-derive every gate again so badges of gates touched only by pruning
	// end up consistent.
	e.refreshGates()
	for _, rec := range e.gateOrder {
		e.out.Gates = append(e.out.Gates, *rec)
	}
	return e.out
}

// refreshGates re-derives every gate's status from its children, in a
// deterministic order, and records each one that changed.
func (e *evaluator) refreshGates() {
	ids := make([]string, 0, len(e.gates))
	for id := range e.gates {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		g := e.gates[id]
		if s := e.gateStatus(g); s != g.Status {
			g.Status = s
			e.record(g).Status = s
		}
	}
}

// AcceptsBranch reports whether a gate whose current children have the given
// statuses can take a new child. A failed AND route stays failed whatever is
// added to it, so a new child there could only start work nothing would use.
// Every other route either reopens (a refuted OR or REFUTATION gate gets a
// fresh alternative) or is informational (SUBSET).
func AcceptsBranch(gateType string, children []string) bool {
	return gateType != GateAnd || GateStatus(gateType, children) != GateRefuted
}
