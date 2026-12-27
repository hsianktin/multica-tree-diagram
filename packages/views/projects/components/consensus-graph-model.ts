import type { ConsensusEntity as ConsensusEntityRecord, ProjectConsensus } from "@multica/core/api/schemas";
import type { PropositionTree } from "@multica/core/api/schemas";

type ConsensusEntity = ConsensusEntityRecord;

export const CONSENSUS_TYPES = ["ASSUMPTION", "LEMMA", "DEAD_END", "ARTIFACT"] as const;
export type ConsensusType = (typeof CONSENSUS_TYPES)[number];

export interface ProjectSearchTarget {
  kind: "node" | "consensus";
  id: string;
  projectId: string;
  title: string;
  keywords: string[];
  href: string;
}

export function projectSearchTargets(
  projectId: string,
  projectPath: string,
  tree?: Pick<PropositionTree, "nodes">,
  graph?: ProjectConsensus,
): ProjectSearchTarget[] {
  const targets: ProjectSearchTarget[] = (tree?.nodes ?? []).map((node) => ({
    kind: "node",
    id: node.id,
    projectId,
    title: node.title,
    keywords: [node.id, node.relation_type, node.status, node.summary, node.wait_tag],
    href: `${projectPath}?view=tree&node=${encodeURIComponent(node.id)}`,
  }));
  for (const entity of graph?.entities ?? []) {
    targets.push({
      kind: "consensus",
      id: entity.id,
      projectId,
      title: entity.title,
      keywords: [entity.id, entity.entity_type, entity.status, entity.summary],
      href: `${projectPath}?view=consensus&entity=${encodeURIComponent(entity.id)}`,
    });
  }
  return targets;
}

/** Subsequence matching tolerates omissions and transpositions while staying cheap. */
export function fuzzyScore(text: string, query: string): number {
  const haystack = text.toLocaleLowerCase();
  const needle = query.trim().toLocaleLowerCase();
  if (!needle) return 1;
  if (haystack === needle) return 1000;
  const direct = haystack.indexOf(needle);
  // Offset must not turn a real substring into a negative score on accepted
  // 32 KiB summaries. Keep direct matches ahead of fuzzy matches while
  // rewarding earlier occurrences without an unbounded penalty.
  if (direct >= 0) return 400 + 100 / (1 + direct / 100);
  let index = 0;
  let gaps = 0;
  let previous = -1;
  for (const char of needle) {
    const found = haystack.indexOf(char, index);
    if (found < 0) return 0;
    if (previous >= 0) gaps += found - previous - 1;
    previous = found;
    index = found + 1;
  }
  // Logarithmic penalties stay positive and distinguish match quality even
  // when a supported subsequence spans a maximum-length summary.
  return 100 - 2 * Math.log1p(gaps) - 2 * Math.log1p(Math.abs(haystack.length - needle.length));
}

export function rankProjectTargets(targets: ProjectSearchTarget[], query: string, limit = 20) {
  const normalized = query.trim();
  if (!normalized) return [];
  return targets
    .map((target) => ({
      target,
      score: Math.max(
        fuzzyScore(target.id, normalized),
        fuzzyScore(target.title, normalized),
        ...target.keywords.map((keyword) => fuzzyScore(keyword, normalized)),
      ),
    }))
    .filter((entry) => entry.score > 0)
    .sort((a, b) => b.score - a.score || a.target.title.localeCompare(b.target.title) || a.target.id.localeCompare(b.target.id))
    .slice(0, limit)
    .map((entry) => entry.target);
}

/**
 * Splits ranked targets so Consensus can trail every other search result.
 * Both parts keep the order they had in the ranked list.
 */
export function partitionProjectTargets(targets: ProjectSearchTarget[]) {
  const nodes: ProjectSearchTarget[] = [];
  const consensus: ProjectSearchTarget[] = [];
  for (const target of targets) (target.kind === "consensus" ? consensus : nodes).push(target);
  return { nodes, consensus };
}

export interface LayeredConsensus {
  layers: ConsensusEntity[][];
  positions: Map<string, { x: number; y: number }>;
  edges: {
    edge: ProjectConsensus["edges"][number];
    from: { x: number; y: number };
    to: { x: number; y: number };
    storedFrom: string;
    storedTo: string;
  }[];
}

/**
 * Consensus storage points DEPENDS_ON from the dependent to its prerequisite;
 * DERIVES and CONTRADICTS retain their stored source-to-target direction.
 * Keeping both directions explicit prevents the SVG from implying that a
 * lemma is upstream of the assumption it depends on.
 */
export function consensusDisplayEndpoints(edge: ProjectConsensus["edges"][number]) {
  return edge.edge_type === "DEPENDS_ON"
    ? { from: edge.to_entity_id, to: edge.from_entity_id }
    : { from: edge.from_entity_id, to: edge.to_entity_id };
}

/** Longest-path layering for the dependency DAG; cycles share the root layer. */
export function layoutConsensus(graph: ProjectConsensus, filteredIds?: Set<string>): LayeredConsensus {
  const entities = graph.entities.filter((entity) => !filteredIds || filteredIds.has(entity.id));
  const ids = new Set(entities.map((entity) => entity.id));
  const displayedEdges = graph.edges.flatMap((edge) => {
    const endpoints = consensusDisplayEndpoints(edge);
    return ids.has(endpoints.from) && ids.has(endpoints.to)
      ? [{ edge, ...endpoints, storedFrom: edge.from_entity_id, storedTo: edge.to_entity_id }]
      : [];
  });
  const incoming = new Map(entities.map((entity) => [entity.id, 0]));
  for (const edge of displayedEdges) {
    incoming.set(edge.to, (incoming.get(edge.to) ?? 0) + 1);
  }
  const depth = new Map(entities.map((entity) => [entity.id, 0]));
  const queue = entities.filter((entity) => incoming.get(entity.id) === 0).map((entity) => entity.id);
  const visited = new Set(queue);
  for (let index = 0; index < queue.length; index++) {
    const id = queue[index];
    for (const edge of displayedEdges) {
      if (edge.from !== id) continue;
      depth.set(edge.to, Math.max(depth.get(edge.to) ?? 0, (depth.get(id) ?? 0) + 1));
      const count = (incoming.get(edge.to) ?? 1) - 1;
      incoming.set(edge.to, count);
      if (count === 0 && !visited.has(edge.to)) {
        visited.add(edge.to);
        queue.push(edge.to);
      }
    }
  }
  const layers: ConsensusEntity[][] = [];
  for (const entity of entities) {
    const layer = Math.min(depth.get(entity.id) ?? 0, Math.max(0, entities.length - 1));
    (layers[layer] ??= []).push(entity);
  }
  for (const layer of layers) layer.sort((a, b) => a.title.localeCompare(b.title) || a.id.localeCompare(b.id));
  const positions = new Map<string, { x: number; y: number }>();
  layers.forEach((layer, index) => layer.forEach((entity, row) => {
    positions.set(entity.id, { x: index * 250 + 40, y: row * 100 + 40 });
  }));
  const edges = displayedEdges.flatMap(({ edge, from, to, storedFrom, storedTo }) => {
    const fromPosition = positions.get(from);
    const toPosition = positions.get(to);
    return fromPosition && toPosition
      ? [{ edge, from: fromPosition, to: toPosition, storedFrom, storedTo }]
      : [];
  });
  return { layers, positions, edges };
}
