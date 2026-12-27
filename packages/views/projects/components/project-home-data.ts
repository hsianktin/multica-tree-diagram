"use client";

import { useCallback, useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import type { Issue, IssueStatusCategory, Project } from "@multica/core/types";
import { projectHomeIssuesOptions } from "@multica/core/issues/queries";
import { issueStatusCategory, statusCategoryOfKey } from "@multica/core/issues";
import { PRIORITY_ORDER } from "@multica/core/issues/config";
import { dashboardAgentRunTimeOptions, dashboardRunTimeDailyOptions } from "@multica/core/dashboard";
import { useCurrentWorkspace } from "@multica/core/paths";
import { readProjectHomeSettings, resolveProjectHome } from "@multica/core/projects/home-template";
import { useActorName } from "@multica/core/workspace/hooks";

export const RHYTHM_DAYS = 30;

export const LANES: IssueStatusCategory[] = ["in_progress", "in_review", "blocked", "todo"];

// Left to right reads as "how far along": finished work first, idle last.
export const SPECTRUM: { category: IssueStatusCategory; className: string }[] = [
  { category: "done", className: "bg-info" },
  { category: "in_review", className: "bg-success" },
  { category: "in_progress", className: "bg-warning" },
  { category: "blocked", className: "bg-destructive" },
  { category: "todo", className: "bg-muted-foreground/45" },
  { category: "backlog", className: "bg-muted-foreground/20" },
  { category: "cancelled", className: "bg-muted-foreground/10" },
];

export function categoryOf(issue: Issue): IssueStatusCategory {
  return issueStatusCategory(issue) ?? statusCategoryOfKey(issue.status);
}

function byPriority(a: Issue, b: Issue) {
  return PRIORITY_ORDER.indexOf(a.priority) - PRIORITY_ORDER.indexOf(b.priority) || a.position - b.position;
}

export function formatDuration(seconds: number) {
  if (seconds < 3600) return `${Math.round(seconds / 60)}m`;
  return `${(seconds / 3600).toFixed(seconds < 36000 ? 1 : 0)}h`;
}

/**
 * First prose paragraph of a description, stripped of Markdown marks. Skips
 * headings, tables, code, HTML comments and `**Key:** value` lines, which
 * are metadata rather than a sentence about the project.
 */
export function lede(description: string | null) {
  if (!description) return null;
  const para = description
    .split(/\n\s*\n/)
    .map((p) => p.trim())
    .find(
      (p) =>
        p &&
        !/^(#|\||```|<!--|[-*] |\d+\. )/.test(p) &&
        !/^\*\*[^*\n]+:\*\*/.test(p),
    );
  return para ? para.replace(/[*_`]/g, "").replace(/\[([^\]]+)\]\([^)]*\)/g, "$1") : null;
}

/** An issue title as plain text: no `**bold**`, `` `code` `` or link syntax. */
export function plainTitle(title: string) {
  return title.replace(/\*\*|__|`/g, "").replace(/\[([^\]]+)\]\([^)]*\)/g, "$1").trim();
}

/** True when a project has chosen an icon (📁 is the app's placeholder). */
export function hasOwnIcon(icon: string | null | undefined) {
  return !!icon && icon !== "📁";
}

/** The description without HTML comments (sync markers such as `<!-- td:board=x -->`). */
export function visibleMarkdown(markdown: string | null) {
  return (markdown ?? "").replace(/<!--[\s\S]*?-->\s*/g, "").trim();
}

/** The shared root template plus this project's override, resolved. */
export function useProjectHomeTemplate(projectId: string) {
  const workspace = useCurrentWorkspace();
  const settings = useMemo(() => readProjectHomeSettings(workspace?.settings), [workspace?.settings]);
  const resolved = useMemo(
    () => resolveProjectHome(settings.root, settings.projects[projectId]),
    [settings, projectId],
  );
  return { workspace, settings, resolved };
}

/**
 * Everything a Home renders, derived from one issue list plus the project's
 * agent run rollups, so counts, lanes, crew and activity can never disagree.
 */
export function useProjectHomeData(project: Project, wsId: string) {
  const { getActorName } = useActorName();
  const tz = useMemo(() => Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC", []);

  const { data: issues = [], isLoading } = useQuery(projectHomeIssuesOptions(wsId, project.id));
  const { data: runDaily = [] } = useQuery(dashboardRunTimeDailyOptions(wsId, RHYTHM_DAYS, project.id, tz));
  const { data: runByAgent = [] } = useQuery(dashboardAgentRunTimeOptions(wsId, RHYTHM_DAYS, project.id, tz));

  const model = useMemo(() => {
    const groups = new Map<IssueStatusCategory, Issue[]>();
    for (const issue of issues) {
      const cat = categoryOf(issue);
      const list = groups.get(cat);
      if (list) list.push(issue);
      else groups.set(cat, [issue]);
    }
    const count = (c: IssueStatusCategory) => groups.get(c)?.length ?? 0;
    // Same definition the server uses for a project's done_count (and the
    // projects list, sidebar and gallery): cancelled is closed.
    const counted = issues.length;
    const done = count("done") + count("cancelled");

    const people = new Map<string, { type: string; id: string; open: number; done: number; seconds: number; runs: number }>();
    const person = (type: string, id: string) => {
      const key = `${type}:${id}`;
      let p = people.get(key);
      if (!p) {
        p = { type, id, open: 0, done: 0, seconds: 0, runs: 0 };
        people.set(key, p);
      }
      return p;
    };
    for (const issue of issues) {
      if (!issue.assignee_type || !issue.assignee_id) continue;
      const cat = categoryOf(issue);
      if (cat === "cancelled") continue;
      const p = person(issue.assignee_type, issue.assignee_id);
      if (cat === "done") p.done += 1;
      else p.open += 1;
    }
    for (const row of runByAgent) {
      const p = person("agent", row.agent_id);
      p.seconds += row.total_seconds;
      p.runs += row.task_count;
    }

    return {
      groups,
      count,
      total: issues.length,
      counted,
      done,
      pct: counted > 0 ? Math.round((done / counted) * 100) : 0,
      lanes: LANES.filter((c) => c !== "blocked" || count(c) > 0).map((c) => ({
        category: c,
        issues: [...(groups.get(c) ?? [])].sort(c === "todo" ? byPriority : () => 0),
      })),
      shipped: (groups.get("done") ?? []).slice(0, 5),
      crew: [...people.values()].sort((a, b) => b.seconds - a.seconds || b.open - a.open || b.done - a.done),
    };
  }, [issues, runByAgent]);

  const rhythm = useMemo(() => {
    const byDate = new Map(runDaily.map((d) => [d.date, d]));
    const days: { date: string; seconds: number; failed: number; runs: number }[] = [];
    const today = new Date();
    for (let i = RHYTHM_DAYS - 1; i >= 0; i--) {
      const d = new Date(today);
      d.setDate(today.getDate() - i);
      const key = d.toLocaleDateString("en-CA", { timeZone: tz });
      const row = byDate.get(key);
      days.push({ date: key, seconds: row?.total_seconds ?? 0, failed: row?.failed_count ?? 0, runs: row?.task_count ?? 0 });
    }
    const max = Math.max(1, ...days.map((d) => d.seconds));
    const seconds = days.reduce((s, d) => s + d.seconds, 0);
    const runs = days.reduce((s, d) => s + d.runs, 0);
    const failed = days.reduce((s, d) => s + d.failed, 0);
    return { days, max, seconds, runs, failed };
  }, [runDaily, tz]);

  const leadName = project.lead_type && project.lead_id ? getActorName(project.lead_type, project.lead_id) : null;

  /** The digest an agent reads; same shape as `multica project home`. */
  const buildMarkdown = useCallback(
    (labels: { status: (key: string) => string; shipped: string; brief: string }) => {
      const line = (i: Issue) => {
        const who = i.assignee_type && i.assignee_id ? ` — ${getActorName(i.assignee_type, i.assignee_id)}` : "";
        return `- ${i.identifier} ${i.title} [${i.status}]${who}`;
      };
      const parts = [
        `# ${project.icon ? `${project.icon} ` : ""}${project.title}`,
        [
          `status: ${project.status}`,
          `priority: ${project.priority}`,
          leadName && `lead: ${leadName}`,
          (project.start_date || project.due_date) && `dates: ${project.start_date ?? "…"} → ${project.due_date ?? "…"}`,
          `progress: ${model.done}/${model.counted} (${model.pct}%)`,
        ].filter(Boolean).join(" · "),
        ...model.lanes
          .filter((lane) => lane.issues.length > 0)
          .map((lane) => `## ${labels.status(lane.category)} (${lane.issues.length})\n${lane.issues.map(line).join("\n")}`),
        model.shipped.length > 0 && `## ${labels.shipped}\n${model.shipped.map(line).join("\n")}`,
        project.description && `## ${labels.brief}\n${project.description.trim()}`,
      ].filter(Boolean);
      return parts.join("\n\n") + "\n";
    },
    [getActorName, leadName, model, project],
  );

  return { issues, isLoading, model, rhythm, leadName, buildMarkdown };
}

export type ProjectHomeData = ReturnType<typeof useProjectHomeData>;
