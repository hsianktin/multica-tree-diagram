package proptree

import (
	"sort"
	"time"
)

// Active Front and AND critical paths (ISS-06).
//
// Live node. Tree runs count on open nodes only. Ordinary issue runs can
// also represent follow-up work on proved or refuted nodes. Either kind
// must be unfinished (queued through running) and have shown activity
// within the window: the run was created, claimed, or started, or it reported
// a heartbeat (progress or transcript), within Window of Now. A run that
// finished, or that stayed silent past the window, no longer makes its node
// live.
//
// Compute jobs. An unfinished compute job (queued or running) keeps the node
// of its owner issue live like an issue run does, even after the agent that
// submitted it has exited. Its activity is the daemon's latest report that
// still lists it as unfinished, so a job whose daemon stops reporting leaves
// the Front after the window. A node is live once however many runs and jobs
// work on it: Stats.Live and the Front count nodes, while LiveRuns lists every
// run and job.
//
// Active Front. The live nodes with no live descendant: the leading edge of
// every branch that is being worked on. They are listed in tree order (a
// depth-first walk with children by creation time, then id).
//
// Steps. A node contributes progress_total steps. A concluded node (proved or
// refuted) counts all of them as done; an open or stale node counts
// progress_done; a pruned node contributes nothing, since its branch left the
// plan. TotalDone and TotalSteps sum this over the tree, and a subtree's
// progress is the same sum over the subtree.
//
// Critical path. Under an AND gate every child must be proved, so the slowest
// active child holds the parent back: it is the gate's slow branch. A child is
// active when it is open and its subtree holds a live node; an idle child, with
// no live run anywhere below it, is not being worked on and is never marked,
// so a gate with no active child has no slow branch and a tree without live
// runs has no critical path. A slow branch is critical when the path from the root to
// it is critical too, so only one chain per AND nesting is marked: descending
// from the root, an AND edge stays on the path only through its slowest open
// child, and any other edge (OR, SUBSET, REFUTATION) passes the path through
// without marking its child. Two gates of the same open parent therefore each
// get their own slow branch, while the slow branches of a non-critical AND
// sibling stay unmarked. An open SUBSET below a closed node starts an
// independent path for its own gates.
//
// Slowest means the lowest subtree done/steps ratio; ties go to more
// remaining steps, then the older node, then the smaller id, so the choice is
// deterministic. A subtree with no steps counts as ratio zero.

// FrontNode is the part of a proposition node the Front computation needs.
type FrontNode struct {
	ID            string
	ParentID      string // empty for the root
	GateID        string // empty for the root
	Status        string
	ProgressDone  int64
	ProgressTotal int64
	CreatedAt     time.Time
}

// FrontGate is the part of a logic gate the Front computation needs.
type FrontGate struct {
	ID       string
	ParentID string
	Type     string
}

// RunActivity is one unfinished run bound to a node and its latest activity.
// A compute job is a RunActivity with JobID set; its TaskID is the run that
// submitted it, which may have finished.
type RunActivity struct {
	IssueRun     bool
	JobID        string
	AgentID      string
	NodeID       string
	TaskID       string
	TaskStatus   string
	LastActiveAt time.Time
}

// FrontInput is a project tree with its unfinished runs.
type FrontInput struct {
	Nodes  []FrontNode
	Gates  []FrontGate
	Runs   []RunActivity
	Now    time.Time
	Window time.Duration
}

// FrontEntry identifies a live run. The Front uses the freshest run per node.
type FrontEntry struct {
	AgentID string `json:"agent_id,omitempty"`
	NodeID  string `json:"node_id"`
	TaskID  string `json:"task_id"`
	// JobID is set when the entry is an unfinished compute job.
	JobID        string    `json:"job_id,omitempty"`
	RunStatus    string    `json:"run_status"`
	LastActiveAt time.Time `json:"last_active_at"`
	// ExpiresAt is when this run expires without another activity report.
	ExpiresAt time.Time `json:"expires_at"`
}

// FrontStats counts the tree for the Front HUD.
type FrontStats struct {
	Total      int   `json:"total"`
	Live       int   `json:"live"`
	Proved     int   `json:"proved"`
	Refuted    int   `json:"refuted"`
	Pruned     int   `json:"pruned"`
	TotalDone  int64 `json:"total_done"`
	TotalSteps int64 `json:"total_steps"`
}

// FrontSnapshot is the Front, the critical path, and the step totals.
type FrontSnapshot struct {
	// LiveRuns includes concurrently working agents and live ancestors behind the Front.
	LiveRuns        []FrontEntry `json:"live_runs"`
	Front           []FrontEntry `json:"front"`
	FrontNodeIDs    []string     `json:"front_node_ids"`
	CriticalNodeIDs []string     `json:"critical_node_ids"`
	Stats           FrontStats   `json:"stats"`

	// A worker can expire while its node or a descendant stays live.
	nextExpiry time.Time
}

// NextExpiry is the earliest time a live run expires, which is the next time
// the snapshot can change without a new write, or the zero time when nothing
// is live.
func (s FrontSnapshot) NextExpiry() time.Time {
	return s.nextExpiry
}

type progress struct{ done, steps int64 }

// slower reports whether a holds its AND gate back more than b.
func slower(a, b progress, an, bn *FrontNode) bool {
	// a.done/a.steps < b.done/b.steps, with an empty subtree at ratio zero.
	ad, as, bd, bs := a.done, a.steps, b.done, b.steps
	if as == 0 {
		ad, as = 0, 1
	}
	if bs == 0 {
		bd, bs = 0, 1
	}
	if l, r := ad*bs, bd*as; l != r {
		return l < r
	}
	if ar, br := a.steps-a.done, b.steps-b.done; ar != br {
		return ar > br
	}
	if !an.CreatedAt.Equal(bn.CreatedAt) {
		return an.CreatedAt.Before(bn.CreatedAt)
	}
	return an.ID < bn.ID
}

// nodeSteps is what one node contributes to the step totals.
func nodeSteps(n *FrontNode) progress {
	total := max(n.ProgressTotal, 0)
	switch n.Status {
	case StatusPruned:
		return progress{}
	case StatusProved, StatusRefuted:
		return progress{done: total, steps: total}
	}
	return progress{done: min(max(n.ProgressDone, 0), total), steps: total}
}

// ComputeFront derives the Active Front, the AND critical path, and the step
// totals of one project tree.
func ComputeFront(in FrontInput) FrontSnapshot {
	nodes := make(map[string]*FrontNode, len(in.Nodes))
	children := map[string][]*FrontNode{}
	var roots []*FrontNode
	for i := range in.Nodes {
		n := &in.Nodes[i]
		nodes[n.ID] = n
	}
	for i := range in.Nodes {
		n := &in.Nodes[i]
		if n.ParentID == "" || nodes[n.ParentID] == nil {
			roots = append(roots, n)
			continue
		}
		children[n.ParentID] = append(children[n.ParentID], n)
	}
	byAge := func(list []*FrontNode) {
		sort.Slice(list, func(i, j int) bool {
			if !list[i].CreatedAt.Equal(list[j].CreatedAt) {
				return list[i].CreatedAt.Before(list[j].CreatedAt)
			}
			return list[i].ID < list[j].ID
		})
	}
	byAge(roots)
	for _, list := range children {
		byAge(list)
	}
	gateType := make(map[string]string, len(in.Gates))
	for _, g := range in.Gates {
		gateType[g.ID] = g.Type
	}

	// The freshest live run of each node.
	cutoff := in.Now.Add(-in.Window)
	snap := FrontSnapshot{LiveRuns: []FrontEntry{}, Front: []FrontEntry{}, FrontNodeIDs: []string{}, CriticalNodeIDs: []string{}}
	liveRun := map[string]FrontEntry{}
	for _, r := range in.Runs {
		n := nodes[r.NodeID]
		if n == nil || r.LastActiveAt.Before(cutoff) {
			continue
		}
		if !IsOpen(n.Status) && !(r.IssueRun && IsConclusion(n.Status)) {
			continue
		}
		entry := FrontEntry{NodeID: r.NodeID, AgentID: r.AgentID, TaskID: r.TaskID, JobID: r.JobID, RunStatus: r.TaskStatus, LastActiveAt: r.LastActiveAt, ExpiresAt: r.LastActiveAt.Add(in.Window)}
		snap.LiveRuns = append(snap.LiveRuns, entry)
		if snap.nextExpiry.IsZero() || entry.ExpiresAt.Before(snap.nextExpiry) {
			snap.nextExpiry = entry.ExpiresAt
		}
		cur, seen := liveRun[r.NodeID]
		if !seen || r.LastActiveAt.After(cur.LastActiveAt) ||
			(r.LastActiveAt.Equal(cur.LastActiveAt) && r.TaskID+"/"+r.JobID < cur.TaskID+"/"+cur.JobID) {
			liveRun[r.NodeID] = entry
		}
	}

	snap.Stats.Total = len(in.Nodes)
	snap.Stats.Live = len(liveRun)
	// Post-order: subtree progress and whether a subtree holds a live node.
	sub := map[string]progress{}
	liveBelow := map[string]bool{}
	active := map[string]bool{} // the subtree holds a live node
	var measure func(n *FrontNode) (progress, bool)
	measure = func(n *FrontNode) (progress, bool) {
		p := nodeSteps(n)
		anyLive := false
		for _, c := range children[n.ID] {
			cp, cl := measure(c)
			p.done += cp.done
			p.steps += cp.steps
			anyLive = anyLive || cl
		}
		sub[n.ID] = p
		liveBelow[n.ID] = anyLive
		_, live := liveRun[n.ID]
		active[n.ID] = anyLive || live
		return p, anyLive || live
	}
	for _, r := range roots {
		p, _ := measure(r)
		snap.Stats.TotalDone += p.done
		snap.Stats.TotalSteps += p.steps
	}
	for i := range in.Nodes {
		switch in.Nodes[i].Status {
		case StatusProved:
			snap.Stats.Proved++
		case StatusRefuted:
			snap.Stats.Refuted++
		case StatusPruned:
			snap.Stats.Pruned++
		}
	}

	// Pre-order: the Front in tree order and the critical chain.
	var walk func(n *FrontNode, onPath bool)
	walk = func(n *FrontNode, onPath bool) {
		if run, live := liveRun[n.ID]; live && !liveBelow[n.ID] {
			snap.Front = append(snap.Front, run)
			snap.FrontNodeIDs = append(snap.FrontNodeIDs, n.ID)
		}
		open := IsOpen(n.Status)
		// The slowest active child under each AND gate of this node.
		slowest := map[string]*FrontNode{}
		if open && onPath {
			for _, c := range children[n.ID] {
				if gateType[c.GateID] != GateAnd || !IsOpen(c.Status) || !active[c.ID] {
					continue
				}
				if cur := slowest[c.GateID]; cur == nil || slower(sub[c.ID], sub[cur.ID], c, cur) {
					slowest[c.GateID] = c
				}
			}
		}
		for _, c := range children[n.ID] {
			childOnPath := !open && gateType[c.GateID] == GateSubset && IsOpen(c.Status)
			if open && onPath && IsOpen(c.Status) {
				if gateType[c.GateID] == GateAnd {
					childOnPath = slowest[c.GateID] == c
					if childOnPath {
						snap.CriticalNodeIDs = append(snap.CriticalNodeIDs, c.ID)
					}
				} else {
					childOnPath = true
				}
			}
			walk(c, childOnPath)
		}
	}
	for _, r := range roots {
		walk(r, true)
	}
	return snap
}
