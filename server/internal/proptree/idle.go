package proptree

import (
	"slices"
	"time"
)

const (
	// IdleGrace is how long a node may rest between two pieces of work, and how
	// long the manager's own turn may take effect, before a reminder.
	IdleGrace = 15 * time.Minute

	minIdleRepeat = 2 * time.Hour
	maxIdleRepeat = 24 * time.Hour
)

// IdleNode is an open node nobody works on. Since is the last activity on it or
// on anything below it.
type IdleNode struct {
	ID    string
	Since time.Time
}

// IdleNodes lists the nodes to act on, longest idle first. A node that is idle
// only because of an idle branch is left out: the branch is what needs work. A
// root is always left out: it states the project's goal and stays open while its
// branches carry the work.
// states and issues are the result and an input of NodeWorkStates, and active
// holds the last activity recorded on each node itself.
func IdleNodes(nodes []Node, states map[string]string, issues map[string][]string, active map[string]time.Time) []IdleNode {
	parents := make(map[string]string, len(nodes))
	since := make(map[string]time.Time, len(nodes))
	for _, n := range nodes {
		parents[n.ID] = n.ParentID
	}
	idleBranch := make(map[string]bool)
	for _, n := range nodes {
		seen := map[string]bool{} // a malformed cyclic parent chain terminates
		for id := n.ID; id != "" && !seen[id]; id = parents[id] {
			seen[id] = true
			if active[n.ID].After(since[id]) {
				since[id] = active[n.ID]
			}
			if id != n.ID && states[n.ID] == WorkIdle {
				idleBranch[id] = true
			}
		}
	}
	var out []IdleNode
	for _, n := range nodes {
		if n.ParentID != "" && states[n.ID] == WorkIdle && (!idleBranch[n.ID] || slices.Contains(issues[n.ID], WorkIdle)) {
			out = append(out, IdleNode{ID: n.ID, Since: since[n.ID]})
		}
	}
	slices.SortStableFunc(out, func(a, b IdleNode) int { return a.Since.Compare(b.Since) })
	return out
}

// IdleReminderDue reports whether the manager should hear about these nodes
// now. A node counts once it has been idle for the grace period. One that was
// already reported is repeated after as long as it had been idle at that time,
// at least two hours and at most a day, so an ignored node keeps coming back
// without a stream of identical runs.
func IdleReminderDue(now, last time.Time, idle []IdleNode) bool {
	for _, n := range idle {
		reportable := n.Since.Add(IdleGrace)
		if now.Before(reportable) {
			continue
		}
		if reportable.After(last) || now.Sub(last) >= min(max(last.Sub(n.Since), minIdleRepeat), maxIdleRepeat) {
			return true
		}
	}
	return false
}
