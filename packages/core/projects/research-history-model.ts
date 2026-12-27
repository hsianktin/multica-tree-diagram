import type { QueryClient, QueryKey } from "@tanstack/react-query";
import type { NodeMessage } from "../api/schemas";
import type { TimelineEntry } from "../types";
import type { HistoryPosition } from "../types/activity";

export const researchHistoryKeys = {
  research: (wsId: string, projectId: string, nodeId: string | null) =>
    ["projects", wsId, "research-history", projectId, nodeId] as const,
  issuePrefix: (wsId: string, issueId: string) =>
    ["issues", wsId, "research-history", issueId] as const,
  issue: (wsId: string, issueId: string | null, projectId: string, nodeId: string | null) =>
    ["issues", wsId, "research-history", issueId, projectId, nodeId] as const,
};

export function restartResearchHistory(client: QueryClient, queryKey: QueryKey) {
  const filters = { queryKey, predicate: (query: { queryKey: QueryKey }) => query.queryKey.at(-1) !== "older" };
  return client.cancelQueries(filters).then(() => client.invalidateQueries(filters));
}

export type ResearchHistoryRow =
  | { source: "research"; key: string; position: HistoryPosition; message: NodeMessage; pending?: "sending" | "failed" }
  | { source: "issue"; key: string; position: HistoryPosition; entry: TimelineEntry };

export interface ResearchHistoryPage {
  rows: ResearchHistoryRow[];
  nextCursor: string | null;
  floor: HistoryPosition | null;
}

export function researchMessageRow(message: NodeMessage): Extract<ResearchHistoryRow, { source: "research" }> {
  return { source: "research", key: `research:${message.id}`, message, position: { createdAt: message.created_at, id: message.id } };
}

export function researchIssueRow(entry: TimelineEntry): ResearchHistoryRow {
  return { source: "issue", key: `issue:${entry.type}:${entry.id}`, entry, position: { createdAt: entry.created_at, id: entry.id } };
}

function compareText(a: string, b: string) {
  return a < b ? -1 : a > b ? 1 : 0;
}

function subMillisecond(timestamp: string) {
  return (timestamp.match(/\.(\d+)/)?.[1] ?? "").padEnd(9, "0").slice(3);
}

function comparePosition(a: HistoryPosition, b: HistoryPosition) {
  return Date.parse(a.createdAt) - Date.parse(b.createdAt) ||
    compareText(subMillisecond(a.createdAt), subMillisecond(b.createdAt)) || compareText(a.id, b.id);
}

export function mergeResearchRows(...groups: readonly ResearchHistoryRow[][]) {
  const rows = new Map<string, ResearchHistoryRow>();
  for (const group of groups) {
    for (const row of group) {
      if (!rows.has(row.key)) rows.set(row.key, row);
    }
  }
  return [...rows.values()].sort((a, b) =>
    comparePosition(a.position, b.position) || compareText(a.key, b.key));
}

export const emptyResearchHistory: ResearchHistoryPage = { rows: [], nextCursor: null, floor: null };

export function projectResearchWindow(research?: ResearchHistoryPage, issue?: ResearchHistoryPage, pending: ResearchHistoryRow[] = []) {
  const a = research?.floor;
  const b = issue?.floor;
  const floor = a && b ? (comparePosition(a, b) >= 0 ? a : b) : a ?? b;
  const rows = mergeResearchRows(research?.rows ?? [], issue?.rows ?? [], pending);
  const visible = floor ? rows.filter(row => comparePosition(row.position, floor) >= 0) : rows;
  return {
    rows: research && issue ? visible : rows.filter(row => row.source === "research" && row.pending),
    bufferedCount: rows.length - visible.length,
    // Both streams at the same boundary may advance independently.
    loadResearch: !!a && (!b || comparePosition(a, b) >= 0),
    loadIssue: !!b && (!a || comparePosition(b, a) >= 0),
  };
}

export type ReadResearchHistory = (options: {
  before?: string;
  from?: string;
  signal: AbortSignal;
}) => Promise<ResearchHistoryPage>;

/** A refresh replays bounded pages down to the previously loaded cursor. */
export async function refreshResearchHistory(
  read: ReadResearchHistory,
  from: string | undefined,
  hasLoaded: boolean,
  signal: AbortSignal,
): Promise<ResearchHistoryPage> {
  let before: string | undefined;
  const groups: ResearchHistoryRow[][] = [];
  const visited = new Set<string>();
  for (;;) {
    signal.throwIfAborted();
    const page = await read({ before, from, signal });
    groups.push(page.rows);
    const cursor = page.nextCursor;
    if (!hasLoaded || !cursor || cursor === from) {
      return groups.length === 1 ? page : { ...page, rows: mergeResearchRows(...groups) };
    }
    if (visited.has(cursor)) throw new Error("Research history cursor did not advance");
    visited.add(cursor);
    before = cursor;
  }
}
