package proptree

// Work states say what is happening to an open node or issue right now. They
// are separate from the scientific status: a node keeps the status "running"
// from its first run until its verdict, including while nobody works on it.
const (
	WorkRunning         = "running"
	WorkResourceWaiting = "resource_waiting"
	WorkQueued          = "queued"
	WorkIdle            = "idle"
	WorkReview          = "review"
	WorkBlocked         = "blocked"
	WorkPending         = "pending"
	WorkBacklog         = "backlog"
)

// IssueWorkState maps a canonical issue status to its work state. active
// reports an unfinished run or compute job on the issue or its sub-issues.
// Closed issues have no work state.
func IssueWorkState(status string, active bool) string {
	switch {
	case status == "done" || status == "cancelled":
		return ""
	case active:
		return WorkRunning
	}
	switch status {
	case "blocked":
		return WorkBlocked
	case "in_review":
		return WorkReview
	case "backlog":
		return WorkBacklog
	}
	return WorkIdle
}

// workAttention orders the states of a node without active work. An idle issue
// can be resumed at once, so it wins over one that waits on somebody else, and
// a node is blocked only when nothing else is open.
var workAttention = map[string]int{WorkPending: 1, WorkBlocked: 2, WorkReview: 3, WorkIdle: 4}

func mostActionable(states []string) string {
	best := ""
	for _, s := range states {
		if workAttention[s] > workAttention[best] {
			best = s
		}
	}
	return best
}

// NodeWorkStates derives the work state of every open node. issues lists the
// work states of the issues bound to each node, and live the nodes with an
// active run or compute job. Active work anywhere below a node keeps it
// running; otherwise its own open issues decide, then its open branches.
func NodeWorkStates(nodes []Node, issues map[string][]string, live map[string]bool) map[string]string {
	children := make(map[string][]Node)
	for _, n := range nodes {
		if n.ParentID != "" && n.ParentID != n.ID {
			children[n.ParentID] = append(children[n.ParentID], n)
		}
	}
	type result struct {
		active  bool
		waiting bool
		queued  bool
		state   string
	}
	memo := make(map[string]result, len(nodes))
	var visit func(n Node) result
	visit = func(n Node) result {
		if r, ok := memo[n.ID]; ok {
			return r
		}
		memo[n.ID] = result{} // a malformed cyclic parent chain terminates
		if n.Status == StatusPruned {
			return result{}
		}
		r := result{active: live[n.ID]}
		for _, s := range issues[n.ID] {
			r.active = r.active || s == WorkRunning
			r.waiting = r.waiting || s == WorkResourceWaiting
			r.queued = r.queued || s == WorkQueued
		}
		var branches []string
		for _, c := range children[n.ID] {
			child := visit(c)
			r.active = r.active || child.active
			r.waiting = r.waiting || child.waiting
			r.queued = r.queued || child.queued
			branches = append(branches, child.state)
		}
		if IsOpen(n.Status) {
			pending := n.Status == StatusPending
			r.state = mostActionable(issues[n.ID])
			if r.state == WorkIdle && pending {
				r.state = WorkPending // planned work nobody has started
			}
			if r.state == "" {
				r.state = mostActionable(branches)
			}
			switch {
			case r.active:
				r.state = WorkRunning
			case r.waiting:
				r.state = WorkResourceWaiting
			case r.queued:
				r.state = WorkQueued
			case pending && r.state == "":
				r.state = WorkPending
			case !pending && (r.state == "" || r.state == WorkPending):
				r.state = WorkIdle
			}
		}
		memo[n.ID] = r
		return r
	}
	out := make(map[string]string)
	for _, n := range nodes {
		if r := visit(n); r.state != "" {
			out[n.ID] = r.state
		}
	}
	return out
}
