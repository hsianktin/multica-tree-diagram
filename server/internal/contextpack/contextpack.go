// Package contextpack selects the project consensus a proposition node run
// starts with (PRD REQ-602): the LEMMA entries it may reuse and the DEAD_END
// entries it must not retry.
//
// Selection is a pure function of the proposition tree, the candidate entries
// and optional similarity scores, so the server endpoint and its tests share
// one definition of "relevant to this node".
package contextpack

import (
	"sort"
)

const (
	TypeLemma   = "LEMMA"
	TypeDeadEnd = "DEAD_END"

	// DefaultLimit is the per-type cap REQ-602 sets for both LEMMA and DEAD_END.
	DefaultLimit = 5
	// MaxLimit bounds a caller-supplied cap.
	MaxLimit = 20
	// DefaultUnrelatedSimilarity is the cosine similarity an entry tied only to
	// other branches needs before it is injected. Below it, another branch's
	// conclusions are that branch's business.
	DefaultUnrelatedSimilarity = 0.8
)

// Relation says why an entry was selected for the node.
type Relation string

const (
	// RelationSelf: the entry's source or a cited node is the run's node.
	RelationSelf Relation = "self"
	// RelationAncestor: tied to a node on the path from the run's node to the root.
	RelationAncestor Relation = "ancestor"
	// RelationDescendant: tied to a node in the run's own subtree.
	RelationDescendant Relation = "descendant"
	// RelationProject: tied to no node, so it is project-wide consensus.
	RelationProject Relation = "project"
	// RelationSemantic: tied only to other branches, but semantically close
	// to the node's statement.
	RelationSemantic Relation = "semantic"
)

// rank orders relations: explicit ties to the node's own lineage outrank
// project-wide entries, which outrank similarity-only matches.
func (r Relation) rank() int {
	switch r {
	case RelationSelf:
		return 0
	case RelationAncestor:
		return 1
	case RelationDescendant:
		return 2
	case RelationProject:
		return 3
	default:
		return 4
	}
}

// Node is the part of a proposition node selection needs.
type Node struct {
	ID       string
	ParentID string // empty for the root
}

// Entry is a candidate consensus entity.
type Entry struct {
	ID           string
	Type         string
	Status       string
	SourceNodeID string // empty when the entry has no source node
	CitedNodeIDs []string
	// Similarity is the cosine similarity between the entry and the node's
	// statement; nil when either side has no embedding.
	Similarity *float64
	// CreatedAt orders ties; later entries win (newer conclusions first).
	CreatedAtUnixNano int64
}

// Selected is an entry chosen for injection, with the reason it was chosen.
type Selected struct {
	Entry
	Relation Relation
	// Distance is the number of tree edges between the run's node and the
	// closest node the entry is tied to; 0 for self, project and semantic.
	Distance int
}

// Link is a tree node's position relative to the run's node.
type Link struct {
	Relation Relation
	Distance int
}

// Options tune Select. Zero values take the defaults.
type Options struct {
	LemmaLimit          int
	DeadEndLimit        int
	UnrelatedSimilarity float64
}

func (o Options) normalized() Options {
	if o.LemmaLimit <= 0 {
		o.LemmaLimit = DefaultLimit
	}
	if o.LemmaLimit > MaxLimit {
		o.LemmaLimit = MaxLimit
	}
	if o.DeadEndLimit <= 0 {
		o.DeadEndLimit = DefaultLimit
	}
	if o.DeadEndLimit > MaxLimit {
		o.DeadEndLimit = MaxLimit
	}
	if o.UnrelatedSimilarity <= 0 {
		o.UnrelatedSimilarity = DefaultUnrelatedSimilarity
	}
	return o
}

// Eligible reports whether an entry of this type and status may be injected
// at all: a valid LEMMA, or a DEAD_END that has not itself been overturned.
// Stale and refuted entries never reach a new run.
func Eligible(entityType, status string) bool {
	switch entityType {
	case TypeLemma:
		return status == "valid"
	case TypeDeadEnd:
		return status == "valid" || status == "dead_end"
	default:
		return false
	}
}

// Lineage classifies every node of the tree relative to nodeID: the node
// itself, its ancestors, and its descendants, each with its distance in edges.
// Nodes absent from the result are on unrelated branches.
func Lineage(nodes []Node, nodeID string) map[string]Link {
	parent := make(map[string]string, len(nodes))
	children := make(map[string][]string, len(nodes))
	for _, n := range nodes {
		parent[n.ID] = n.ParentID
		if n.ParentID != "" {
			children[n.ParentID] = append(children[n.ParentID], n.ID)
		}
	}
	out := map[string]Link{nodeID: {Relation: RelationSelf}}
	// The tree has no cycles by construction, but a bound keeps a corrupt
	// parent chain from looping forever.
	for cur, steps := parent[nodeID], 1; cur != "" && steps <= len(nodes); cur, steps = parent[cur], steps+1 {
		if _, seen := out[cur]; seen {
			break
		}
		out[cur] = Link{Relation: RelationAncestor, Distance: steps}
	}
	type item struct {
		id       string
		distance int
	}
	var queue []item
	for _, c := range children[nodeID] {
		queue = append(queue, item{c, 1})
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if _, seen := out[cur.id]; seen {
			continue
		}
		out[cur.id] = Link{Relation: RelationDescendant, Distance: cur.distance}
		for _, c := range children[cur.id] {
			queue = append(queue, item{c, cur.distance + 1})
		}
	}
	return out
}

// classify returns the entry's relation to the node, and false when the entry
// belongs to unrelated branches and is not similar enough to cross over.
func classify(e Entry, lineage map[string]Link, unrelatedSimilarity float64) (Link, bool) {
	linked, found := false, false
	var best Link
	consider := func(id string) {
		if id == "" {
			return
		}
		linked = true
		l, ok := lineage[id]
		if !ok {
			return
		}
		if !found || l.Relation.rank() < best.Relation.rank() ||
			(l.Relation == best.Relation && l.Distance < best.Distance) {
			best, found = l, true
		}
	}
	consider(e.SourceNodeID)
	for _, id := range e.CitedNodeIDs {
		consider(id)
	}
	if found {
		return best, true
	}
	if !linked {
		return Link{Relation: RelationProject}, true
	}
	if e.Similarity != nil && *e.Similarity >= unrelatedSimilarity {
		return Link{Relation: RelationSemantic}, true
	}
	return Link{}, false
}

// Select picks the LEMMA and DEAD_END entries to inject into a run on nodeID.
// Within each type, entries rank by relation (self, ancestor, descendant,
// project, semantic), then by tree distance (nearer first), then by
// similarity when known, then newest first.
func Select(nodes []Node, entries []Entry, nodeID string, opts Options) (lemmas, deadEnds []Selected) {
	opts = opts.normalized()
	lineage := Lineage(nodes, nodeID)
	for _, e := range entries {
		if !Eligible(e.Type, e.Status) {
			continue
		}
		link, ok := classify(e, lineage, opts.UnrelatedSimilarity)
		if !ok {
			continue
		}
		s := Selected{Entry: e, Relation: link.Relation, Distance: link.Distance}
		if e.Type == TypeLemma {
			lemmas = append(lemmas, s)
		} else {
			deadEnds = append(deadEnds, s)
		}
	}
	return cut(lemmas, opts.LemmaLimit), cut(deadEnds, opts.DeadEndLimit)
}

func cut(items []Selected, limit int) []Selected {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if ra, rb := a.Relation.rank(), b.Relation.rank(); ra != rb {
			return ra < rb
		}
		if a.Distance != b.Distance {
			return a.Distance < b.Distance
		}
		sa, sb := similarityOrMin(a.Similarity), similarityOrMin(b.Similarity)
		if sa != sb {
			return sa > sb
		}
		if a.CreatedAtUnixNano != b.CreatedAtUnixNano {
			return a.CreatedAtUnixNano > b.CreatedAtUnixNano
		}
		return a.ID < b.ID
	})
	if len(items) > limit {
		items = items[:limit]
	}
	return items
}

func similarityOrMin(s *float64) float64 {
	if s == nil {
		return -2 // below any cosine similarity
	}
	return *s
}
