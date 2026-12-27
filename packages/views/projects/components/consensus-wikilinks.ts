import type { ConsensusEntity, ProjectConsensus } from "@multica/core/api/schemas";
import remarkCjkFriendly from "remark-cjk-friendly/parseOnly";
import remarkGfm from "remark-gfm";
import remarkMath from "remark-math";
import remarkParse from "remark-parse";
import { unified } from "unified";
import { SKIP, visit } from "unist-util-visit";

// Match RichContent's syntax, but read the original source offsets so escaped
// brackets stay escaped and rendering never reserializes the author's Markdown.
const parser = unified().use(remarkParse).use(remarkMath)
  .use(remarkGfm, { singleTilde: false }).use(remarkCjkFriendly);

function normalize(text: string) {
  return text.trim().normalize("NFC").toLowerCase();
}

function targetsFor(entities: ConsensusEntity[]) {
  const byId = new Map<string, ConsensusEntity>();
  const byTitle = new Map<string, ConsensusEntity | null>();
  for (const entity of entities) {
    byId.set(normalize(entity.id), entity);
    const title = normalize(entity.title);
    byTitle.set(title, byTitle.has(title) ? null : entity);
  }
  return (target: string) => {
    const key = normalize(target);
    if (key.startsWith("id:")) return byId.get(key.slice(3).trim());
    if (/^[a-f0-9]{8}-(?:[a-f0-9]{4}-){3}[a-f0-9]{12}$/.test(key)) return byId.get(key);
    return byTitle.get(key);
  };
}

interface Reference {
  start: number;
  end: number;
  label: string;
  // null denotes a title collision, undefined a missing target.
  target: ConsensusEntity | null | undefined;
}

function readSummary(source: string, resolve: ReturnType<typeof targetsFor>) {
  const references: Reference[] = [];
  const tags = new Set<string>();
  if (!source.includes("[[") && !source.includes("#")) return { references, tags };

  let protectedHtml = 0;
  visit(parser.parse(source), (node) => {
    if (node.type === "link" || node.type === "linkReference") return SKIP;
    if (node.type === "html") {
      if (/^<(a|code|pre)\b[^>]*>$/i.test(node.value)) protectedHtml++;
      if (/^<\/(a|code|pre)>/i.test(node.value) && protectedHtml) protectedHtml--;
    }
    if (protectedHtml || node.type !== "text") return;
    const offset = node.position?.start.offset;
    if (offset === undefined) return;
    const text = source.slice(offset, node.position?.end.offset);
    // Consume an entire reference before scanning for topics in plain prose.
    const tokens = /\[\[([^[\]|\r\n]+)(?:\|([^[\]\r\n]*))?\]\]|(?<![\p{L}\p{N}_/#&])#([\p{L}\p{M}\p{N}_]+(?:[/-][\p{L}\p{M}\p{N}_]+)*)/gu;
    for (const match of text.matchAll(tokens)) {
      const start = offset + match.index;
      let before = start;
      while (source[before - 1] === "\\") before--;
      // Leave Obsidian embeds alone. Turning ![[...]] into ![...](...)
      // would load an image from the project route.
      if ((start - before) % 2 || (match[1] && source[start - 1] === "!")) continue;
      const [raw, title, alias, tag] = match;
      if (tag) {
        if (!/^\d+$/.test(tag)) tags.add(normalize(tag));
      } else if (title?.trim()) {
        const target = resolve(title);
        references.push({ start, end: start + raw.length, target, label: alias?.trim() || target?.title || title.trim() });
      }
    }
    return undefined;
  });
  return { references, tags };
}

export function buildConsensusWikilinks(entities: ProjectConsensus["entities"]) {
  const links: { from: string; to: string }[] = [];
  const tagsById = new Map<string, string[]>();
  const scopes = new Map<string, ConsensusEntity[]>();
  for (const entity of entities) {
    const key = JSON.stringify([entity.workspace_id, entity.project_id]);
    const group = scopes.get(key) ?? [];
    group.push(entity);
    scopes.set(key, group);
  }
  for (const group of scopes.values()) {
    const resolve = targetsFor(group);
    for (const entity of group) {
      const { references, tags } = readSummary(entity.summary, resolve);
      tagsById.set(entity.id, [...tags]);
      const seen = new Set<string>();
      for (const { target } of references) {
        if (!target || seen.has(target.id)) continue;
        seen.add(target.id);
        links.push({ from: entity.id, to: target.id });
      }
    }
  }
  return { links, tagsById };
}

// A title can itself contain Markdown or HTML. Character references keep
// punctuation literal even in a link label, without changing its visible text.
function literal(text: string) {
  return text.replace(/[^\p{L}\p{M}\p{N} ]/gu, (char) => `&#${char.codePointAt(0)};`);
}

export function consensusSummaryMarkdown(
  entity: ConsensusEntity,
  entities: ConsensusEntity[],
  href: (id: string) => string,
  warnings: { missing: string; ambiguous: string },
) {
  const scope = entities.filter((item) => item.workspace_id === entity.workspace_id && item.project_id === entity.project_id);
  const { references } = readSummary(entity.summary, targetsFor(scope));
  let result = "";
  let cursor = 0;
  for (const { start, end, target, label } of references) {
    result += entity.summary.slice(cursor, start);
    result += target
      ? `[${literal(label)}](${href(target.id)})`
      : `${literal(entity.summary.slice(start, end))} (${target === null ? warnings.ambiguous : warnings.missing})`;
    cursor = end;
  }
  return result + entity.summary.slice(cursor);
}
