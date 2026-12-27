import type { ProjectConsensus, PropositionTree } from "@multica/core/api/schemas";
import type { ConsensusFilter } from "@multica/core/projects";

type Entity = ProjectConsensus["entities"][number];
type TreeNode = Pick<PropositionTree["nodes"][number], "id" | "parent_node_id">;

export type ConsensusTagsById = ReadonlyMap<string, readonly string[]>;

export interface ConsensusOrganizationContext {
  /** Topic tags per consensus id, from the shared wikilinks model. */
  tagsById: ConsensusTagsById;
  treeNodes: readonly TreeNode[];
}

/** Same normalization as the wikilinks model: trimmed, NFC, lowercase, no `#`. */
export function normalizeTopic(topic: string): string {
  return topic.trim().replace(/^#+/, "").normalize("NFC").toLowerCase();
}

/** Splits the search box into required `#topic` tokens and plain words. */
export function parseConsensusQuery(text: string): { words: string[]; topics: string[] } {
  const words: string[] = [];
  const topics: string[] = [];
  for (const token of text.split(/\s+/)) {
    if (!token) continue;
    if (token.startsWith("#") && token.length > 1) topics.push(normalizeTopic(token));
    else words.push(token.normalize("NFC").toLowerCase());
  }
  return { words, topics };
}

/** Obsidian semantics: `#proof` also matches the nested `#proof/induction`. */
function hasTopic(tags: readonly string[], topic: string) {
  return tags.some((tag) => tag === topic || tag.startsWith(`${topic}/`));
}

/** Every node in the subtree rooted at each id, the roots included. Unknown roots match only themselves. */
export function branchSubtree(treeNodes: readonly TreeNode[], roots: readonly string[]): Set<string> {
  const children = new Map<string, string[]>();
  for (const node of treeNodes) {
    if (!node.parent_node_id) continue;
    const list = children.get(node.parent_node_id);
    if (list) list.push(node.id); else children.set(node.parent_node_id, [node.id]);
  }
  const members = new Set<string>();
  const stack = [...roots];
  while (stack.length) {
    const id = stack.pop()!;
    if (members.has(id)) continue;
    members.add(id);
    stack.push(...(children.get(id) ?? []));
  }
  return members;
}

export function isConsensusFilterActive(filter: ConsensusFilter): boolean {
  return Boolean(filter.text.trim() || filter.topics.length || filter.statuses.length || filter.types.length || filter.branches.length);
}

export function sameConsensusFilter(a: ConsensusFilter, b: ConsensusFilter): boolean {
  const same = (x: readonly string[], y: readonly string[]) => {
    if (x.length !== y.length) return false;
    const sortedY = [...y].sort();
    return [...x].sort().every((value, index) => value === sortedY[index]);
  };
  return a.text.trim() === b.text.trim() && same(a.topics, b.topics) && same(a.statuses, b.statuses)
    && same(a.types, b.types) && same(a.branches, b.branches);
}

/**
 * The ids of entities the filter keeps. Filtering only selects ids for display:
 * entities and edges are never copied or rewritten, so one finding can appear in
 * any number of topic and branch views.
 */
export function filterConsensusIds(
  entities: readonly Entity[],
  filter: ConsensusFilter,
  context: ConsensusOrganizationContext,
): Set<string> {
  const query = parseConsensusQuery(filter.text);
  const requiredTopics = query.topics;
  const anyTopics = filter.topics.map(normalizeTopic).filter(Boolean);
  const statuses = new Set(filter.statuses);
  const types = new Set(filter.types);
  const branch = filter.branches.length ? branchSubtree(context.treeNodes, filter.branches) : null;
  const visible = new Set<string>();
  for (const entity of entities) {
    if (types.size && !types.has(entity.entity_type)) continue;
    if (statuses.size && !statuses.has(entity.status)) continue;
    const tags = context.tagsById.get(entity.id) ?? [];
    if (anyTopics.length && !anyTopics.some((topic) => hasTopic(tags, topic))) continue;
    if (!requiredTopics.every((topic) => hasTopic(tags, topic))) continue;
    if (branch) {
      const sources = entity.source_node_id ? [entity.source_node_id, ...entity.cited_node_ids] : entity.cited_node_ids;
      if (!sources.some((id) => branch.has(id))) continue;
    }
    if (query.words.length) {
      const haystack = `${entity.title}\n${entity.summary}\n${entity.id}`.normalize("NFC").toLowerCase();
      if (!query.words.every((word) => haystack.includes(word))) continue;
    }
    visible.add(entity.id);
  }
  return visible;
}

/** Sorted, de-duplicated topics present in the project. */
export function consensusTopics(tagsById: ConsensusTagsById): string[] {
  const topics = new Set<string>();
  for (const tags of tagsById.values()) for (const tag of tags) topics.add(tag);
  return [...topics].sort((a, b) => a.localeCompare(b));
}

/** Filter references whose target no longer exists, so the UI can flag and remove them. */
export function missingConsensusReferences(
  filter: ConsensusFilter,
  available: { topics: readonly string[]; statuses: readonly string[]; treeNodeIds: ReadonlySet<string> },
) {
  const topics = new Set(available.topics);
  const statuses = new Set(available.statuses);
  return {
    topics: filter.topics.filter((topic) => ![...topics].some((tag) => tag === topic || tag.startsWith(`${topic}/`))),
    statuses: filter.statuses.filter((status) => !statuses.has(status)),
    branches: filter.branches.filter((id) => !available.treeNodeIds.has(id)),
  };
}

/**
 * Active topic filters that match only nested tags, such as `#proof` when the
 * project has `#proof/bycases` but no exact `#proof`. They resolve, so they are
 * not missing, but no listed chip represents them; the UI still has to show them
 * as removable.
 */
export function activeParentTopics(filter: ConsensusFilter, topics: readonly string[], missingTopics: readonly string[]): string[] {
  const listed = new Set([...topics, ...missingTopics]);
  return filter.topics.filter((topic) => !listed.has(topic));
}

/** Tree nodes in depth-first order with their depth, for an indented branch picker. */
export function treeOutline<T extends TreeNode & { title: string }>(treeNodes: readonly T[]): { node: T; depth: number }[] {
  const ids = new Set(treeNodes.map((node) => node.id));
  const children = new Map<string | null, T[]>();
  for (const node of treeNodes) {
    const parent = node.parent_node_id && ids.has(node.parent_node_id) ? node.parent_node_id : null;
    const list = children.get(parent);
    if (list) list.push(node); else children.set(parent, [node]);
  }
  const out: { node: T; depth: number }[] = [];
  const seen = new Set<string>();
  const walk = (parent: string | null, depth: number) => {
    for (const node of children.get(parent) ?? []) {
      if (seen.has(node.id)) continue;
      seen.add(node.id);
      out.push({ node, depth });
      walk(node.id, depth + 1);
    }
  };
  walk(null, 0);
  // Nodes stuck in a parent cycle have no root; list them flat rather than drop them.
  for (const node of treeNodes) if (!seen.has(node.id)) out.push({ node, depth: 0 });
  return out;
}
