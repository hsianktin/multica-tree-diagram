import type { ProjectConsensus } from "@multica/core/api/schemas";
import { consensusDisplayEndpoints, fuzzyScore } from "./consensus-graph-model";

type Entity = ProjectConsensus["entities"][number];
type StoredEdge = ProjectConsensus["edges"][number];

/** Typed relations carry proof semantics; WIKILINK is navigation only. */
export const CONSENSUS_EDGE_KINDS = ["DEPENDS_ON", "DERIVES", "CONTRADICTS", "WIKILINK", "OTHER"] as const;
export type ConsensusEdgeKind = (typeof CONSENSUS_EDGE_KINDS)[number];

export interface ConsensusCanvasEdge {
  id: string;
  kind: ConsensusEdgeKind;
  /** Display direction: the arrow points from source to target. */
  source: string;
  target: string;
  /** Stored endpoints of a typed edge, which differ from display for DEPENDS_ON. */
  storedFrom: string;
  storedTo: string;
  /** Raw server type, kept for labels when the kind is OTHER. */
  label: string;
}

export function consensusEdgeKind(edgeType: string): ConsensusEdgeKind {
  switch (edgeType) {
    case "DEPENDS_ON":
    case "DERIVES":
    case "CONTRADICTS":
      return edgeType;
    default:
      // A newer server may add relation types; draw them neutrally rather than drop them.
      return "OTHER";
  }
}

/**
 * Merge stored typed edges and resolved wikilinks into one drawable list.
 * Only edges whose endpoints are both visible are kept, so a filter or a
 * local neighbourhood never draws a line into empty space. Self references
 * are not drawn: a loop on one node carries no navigational information.
 */
export function buildCanvasEdges(
  visibleIds: ReadonlySet<string>,
  edges: readonly StoredEdge[],
  links: readonly { from: string; to: string }[],
): ConsensusCanvasEdge[] {
  const result: ConsensusCanvasEdge[] = [];
  for (const edge of edges) {
    const { from, to } = consensusDisplayEndpoints(edge);
    if (from === to || !visibleIds.has(from) || !visibleIds.has(to)) continue;
    result.push({
      id: edge.id,
      kind: consensusEdgeKind(edge.edge_type),
      source: from,
      target: to,
      storedFrom: edge.from_entity_id,
      storedTo: edge.to_entity_id,
      label: edge.edge_type,
    });
  }
  const seen = new Set<string>();
  for (const link of links) {
    const id = `wikilink:${link.from}:${link.to}`;
    if (link.from === link.to || seen.has(id) || !visibleIds.has(link.from) || !visibleIds.has(link.to)) continue;
    seen.add(id);
    result.push({ id, kind: "WIKILINK", source: link.from, target: link.to, storedFrom: link.from, storedTo: link.to, label: "WIKILINK" });
  }
  return result;
}

/** Undirected adjacency: highlighting and neighbourhoods follow any relation. */
export function consensusAdjacency(edges: readonly ConsensusCanvasEdge[]) {
  const adjacency = new Map<string, Set<string>>();
  const add = (a: string, b: string) => {
    const set = adjacency.get(a);
    if (set) set.add(b);
    else adjacency.set(a, new Set([b]));
  };
  for (const edge of edges) {
    add(edge.source, edge.target);
    add(edge.target, edge.source);
  }
  return adjacency;
}

/** Entities within `depth` hops of `center`, by breadth-first search. Cycles terminate. */
export function localNeighborhood(edges: readonly ConsensusCanvasEdge[], center: string, depth: number) {
  const adjacency = consensusAdjacency(edges);
  const distance = new Map<string, number>([[center, 0]]);
  const queue = [center];
  for (let index = 0; index < queue.length; index += 1) {
    const id = queue[index]!;
    const hops = distance.get(id)!;
    if (hops >= depth) continue;
    for (const next of adjacency.get(id) ?? []) {
      if (distance.has(next)) continue;
      distance.set(next, hops + 1);
      queue.push(next);
    }
  }
  return distance;
}

/** Larger nodes for better-connected entities, as in Obsidian's graph. */
export function consensusNodeRadius(degree: number) {
  return 7 + Math.min(11, Math.sqrt(degree) * 3);
}

/**
 * Deterministic phyllotaxis seeds. Sorting by ID keeps the first frame the
 * same for every viewer and every reload of the same graph.
 */
export function consensusSeeds(entities: readonly Entity[], degree: ReadonlyMap<string, number>) {
  const sorted = [...entities].sort((a, b) => a.id.localeCompare(b.id));
  const golden = Math.PI * (3 - Math.sqrt(5));
  return sorted.map((entity, index) => {
    const r = 40 * Math.sqrt(index + 0.5);
    return {
      id: entity.id,
      x: r * Math.cos(index * golden),
      y: r * Math.sin(index * golden),
      radius: consensusNodeRadius(degree.get(entity.id) ?? 0),
    };
  });
}

/** Rank visible entities by title, ID and topic tags; a leading # searches tags only. */
export function searchConsensus(
  entities: readonly Entity[],
  tagsById: ReadonlyMap<string, readonly string[]>,
  query: string,
): string[] {
  const trimmed = query.trim();
  const tagOnly = trimmed.startsWith("#");
  const needle = tagOnly ? trimmed.slice(1) : trimmed;
  if (!needle) return [];
  return entities
    .map((entity) => {
      const tags = (tagsById.get(entity.id) ?? []).map((tag) => fuzzyScore(tag, needle));
      return {
        entity,
        score: tagOnly ? Math.max(0, ...tags) : Math.max(fuzzyScore(entity.title, needle), fuzzyScore(entity.id, needle) * 0.9, ...tags),
      };
    })
    .filter((entry) => entry.score > 0)
    .sort((a, b) => b.score - a.score || a.entity.title.localeCompare(b.entity.title) || a.entity.id.localeCompare(b.entity.id))
    .map((entry) => entry.entity.id);
}

/** Truncate a label by code point so surrogate pairs never split. */
export function truncateLabel(text: string, max = 28) {
  const chars = Array.from(text);
  return chars.length <= max ? text : `${chars.slice(0, max - 1).join("")}…`;
}
