"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { BadgeCheck, ChartLine, Download, Maximize2, Minimize2, Pin } from "lucide-react";
import type { ReportHeader, ReportSnapshot } from "@multica/core/api/schemas";
import { projectReportOptions, projectReportsOptions } from "@multica/core/projects/queries";
import { useProjectReportChange } from "@multica/core/projects/mutations";
import { Button } from "@multica/ui/components/ui/button";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { RichContent } from "../../rich-content";
import { downloadBlob } from "../../editor/utils/mermaid-export";
import { AppLink } from "../../navigation";

type Props = { wsId: string; projectId: string; treeNodeHref: (node: string) => string };
/**
 * A report addressed by link (`?report=status-3`). The reader shows exactly
 * that version, even after newer ones are saved, and says so when it does not
 * exist instead of falling back to another report. "invalid" is a malformed
 * parameter, which is treated as a miss for the same reason.
 */
type RequestedReport = { kind: Kind; version: number } | "invalid" | null;
type Kind = ReportHeader["kind"];
const reportKey = ({ kind, version }: Pick<ReportHeader, "kind" | "version">) => kind + version;
const selectClass = "h-8 rounded-md border bg-background px-2 text-label";

export function ProjectReports({ wsId, projectId, treeNodeHref, requested = null }: Props & { requested?: RequestedReport }) {
  const { t, i18n } = useT("projects");
  const timeline = useQuery(projectReportsOptions(wsId, projectId));
  const change = useProjectReportChange(wsId, projectId);
  const [selected, setSelectedState] = useState(() =>
    requested && requested !== "invalid" ? reportKey(requested) : "",
  );
  // Follow the linked report until the reader picks another one.
  const [following, setFollowing] = useState(requested !== null);
  const setSelected = (key: string) => {
    setFollowing(false);
    setSelectedState(key);
  };
  const [filter, setFilter] = useState<Kind | "all">("all");
  const [focus, setFocus] = useState(false);
  if (timeline.isPending) return <Skeleton className="m-4 flex-1" />;
  if (!timeline.data)
    return (
      <div role="alert" className="p-4">
        {t(($) => $.reports.error)}
        <Button variant="ghost" onClick={() => void timeline.refetch()}>
          {t(($) => $.tree.retry)}
        </Button>
      </div>
    );
  const { reports, schedule, root_status: root } = timeline.data;
  const visible = reports.filter((item) => filter === "all" || item.kind === filter);
  const final = reports.find((item) => item.kind === "final");
  const linked = visible.find((item) => reportKey(item) === selected);
  const current = following ? linked : linked ?? visible[0];
  const missingLink = following && !linked;
  const concluded = root === "proved" || root === "refuted" || root === "mixed";
  const generate = (kind: Kind) =>
    change.mutate(
      {
        kind,
        base_version: reports.find((item) => item.kind === kind)?.version ?? 0,
      },
      {
        onSuccess: () => {
          setFilter("all");
          setSelected("");
        },
      },
    );
  const date = (value: string) =>
    new Date(value).toLocaleString(i18n.language, { dateStyle: "medium", timeStyle: "short" });
  const label = (item: ReportHeader) =>
    t(($) => $.reports[item.kind]) + " " + (item.kind === "final" ? "v" : "S") + item.version;

  return (
    <section
      className="flex min-h-0 min-w-0 flex-1 flex-col gap-3 overflow-auto bg-muted/25 px-4 pb-4"
      aria-label={t(($) => $.reports.tab)}
    >
      {!focus && (
        <div className="shrink-0 rounded-xl border bg-background p-3">
          <div className="flex flex-wrap items-center gap-2">
            <h2 className="mr-auto text-body font-semibold">{t(($) => $.reports.timeline)}</h2>
            <select
              className={selectClass}
              aria-label={t(($) => $.reports.all)}
              value={filter}
              onChange={(event) => {
                setFilter(event.target.value as Kind | "all");
                setSelected("");
              }}
            >
              {(["all", "status", "final"] as const).map((value) => (
                <option key={value} value={value}>
                  {t(($) => $.reports[value])}
                </option>
              ))}
            </select>
            {!concluded && (
              <label className="flex items-center gap-2 text-label">
                {t(($) => $.reports.schedule)}
                <select
                  className={selectClass}
                  disabled={!root || change.isPending}
                  value={schedule.hours}
                  onChange={(event) => change.mutate({ hours: Number(event.target.value) })}
                >
                  <option value="0">{t(($) => $.reports.off)}</option>
                  <option value="1">{t(($) => $.reports.hour)}</option>
                  <option value="24">{t(($) => $.reports.day)}</option>
                  <option value="168">{t(($) => $.reports.week)}</option>
                </select>
              </label>
            )}
            <Button
              size="sm"
              variant="outline"
              onClick={() => generate("status")}
              disabled={!root || change.isPending}
            >
              <ChartLine />
              {t(($) => $.reports.generate)}
            </Button>
            {concluded && (
              <Button size="sm" onClick={() => generate("final")} disabled={change.isPending}>
                <BadgeCheck />
                {t(($) => $.reports.revise)}
              </Button>
            )}
          </div>
          {schedule.next_at && (
            <p className="mt-1 text-right text-caption text-muted-foreground">
              {t(($) => $.reports.next)} · {date(schedule.next_at)}
            </p>
          )}
          {change.isError && (
            <p role="alert" className="py-2 text-label text-destructive">
              {t(($) => $.reports.failed)}
            </p>
          )}
          {reports.length > 0 && (
            <div className="mt-3 flex items-center gap-3">
              {final && (
                <Button
                  variant="outline"
                  size="sm"
                  className="shrink-0 rounded-full"
                  onClick={() => {
                    setFilter("all");
                    setSelected(reportKey(final));
                  }}
                >
                  <Pin />
                  {t(($) => $.reports.latest, { version: final.version })}
                </Button>
              )}
              <div className="flex min-w-0 gap-2 overflow-x-auto p-1">
                {visible.map((item) => (
                  <Button
                    key={reportKey(item)}
                    variant="secondary"
                    aria-pressed={item === current}
                    className={cn("h-auto shrink-0 rounded-xl py-2", item === current && "ring-2 ring-primary")}
                    onClick={() => setSelected(reportKey(item))}
                  >
                    {item.kind === "final" ? <BadgeCheck className="text-info" /> : <ChartLine />}
                    <span className="flex flex-col items-start">
                      {label(item)}
                      <time className="text-caption font-normal text-muted-foreground" dateTime={item.created_at}>
                        {date(item.created_at)}
                      </time>
                    </span>
                  </Button>
                ))}
              </div>
            </div>
          )}
        </div>
      )}
      {current ? (
        <ReportReader
          key={reportKey(current)}
          wsId={wsId}
          projectId={projectId}
          treeNodeHref={treeNodeHref}
          item={current}
          label={label(current)}
          focus={focus}
          onFocus={() => setFocus(!focus)}
        />
      ) : missingLink ? (
        <p role="alert" className="m-auto max-w-lg p-8 text-center text-body text-muted-foreground">
          {t(($) => $.reports.not_found)}
        </p>
      ) : (
        <p className="m-auto max-w-lg p-8 text-center text-body text-muted-foreground">
          {!root ? t(($) => $.reports.no_root) : t(($) => $.reports.empty)}
        </p>
      )}
    </section>
  );
}

function reportChanges(current: ReportSnapshot, previous: ReportSnapshot) {
  const before = new Map([...previous.nodes, ...previous.consensus].map((row) => [row.id, row]));
  const changes: string[] = [];
  for (const row of [...current.nodes, ...current.consensus]) {
    const old = before.get(row.id);
    if (!old) changes.push("+ " + row.title);
    else if (JSON.stringify(row) !== JSON.stringify(old)) {
      const differences = [
        old.status !== row.status && old.status + " → " + row.status,
        old.title !== row.title && old.title + " → " + row.title,
        old.summary !== row.summary && (old.summary || "∅") + " → " + (row.summary || "∅"),
      ];
      if ("evidence" in row && "evidence" in old) {
        if (old.evidence !== row.evidence) differences.push((old.evidence || "∅") + " → " + (row.evidence || "∅"));
        if (old.done !== row.done || old.total !== row.total)
          differences.push(old.done + "/" + old.total + " → " + row.done + "/" + row.total);
        if (old.wait !== row.wait) differences.push((old.wait || "∅") + " → " + (row.wait || "∅"));
      }
      changes.push([row.title, ...differences].filter(Boolean).join(" · "));
    }
    before.delete(row.id);
  }
  return changes.concat(Array.from(before.values(), (row) => "− " + row.title));
}

function ReportReader({
  wsId,
  projectId,
  treeNodeHref,
  item,
  label,
  focus,
  onFocus,
}: Props & {
  item: ReportHeader;
  label: string;
  focus: boolean;
  onFocus: () => void;
}) {
  const { t, i18n } = useT("projects");
  const { data, isPending, refetch } = useQuery(projectReportOptions(wsId, projectId, item.kind, item.version));
  const [compare, setCompare] = useState(false);
  const previous = useQuery(projectReportOptions(wsId, projectId, item.kind, compare ? item.version - 1 : 0));
  if (isPending) return <Skeleton className="flex-1" />;
  if (!data)
    return (
      <div role="alert">
        {t(($) => $.reports.error)}
        <Button variant="ghost" onClick={() => void refetch()}>
          {t(($) => $.tree.retry)}
        </Button>
      </div>
    );
  const status = (value: string) =>
    value === "pending" ||
    value === "running" ||
    value === "proved" ||
    value === "refuted" ||
    value === "pruned" ||
    value === "stale"
      ? t(($) => $.tree.status[value])
      : value === "mixed" ? t(($) => $.reports.mixed) : value;
  const changes = previous.data ? reportChanges(data, previous.data) : [];
  const counts = Array.from(
    new Set(data.nodes.map((n) => n.status)),
    (state) => status(state) + " " + data.nodes.filter((n) => n.status === state).length,
  ).join(" · ");
  const nodes = data.nodes.map((n) => ({
    id: n.id,
    source: n.id,
    title: n.title,
    open: n.status !== "proved" && n.status !== "refuted" && n.status !== "pruned",
    meta: [n.relation, status(n.status), n.status === "running" && n.done + "/" + n.total, n.wait]
      .filter(Boolean)
      .join(" · "),
    text: [
      n.summary,
      n.evidence || ((n.status === "proved" || n.status === "refuted") && t(($) => $.reports.missing)),
    ]
      .filter(Boolean)
      .join("\n\n"),
  }));
  const sections = [
    { id: "findings", title: t(($) => $.reports.findings), rows: nodes.filter((n) => !n.open) },
    { id: "open", title: t(($) => $.reports.open), rows: nodes.filter((n) => n.open) },
    {
      id: "sources",
      title: t(($) => $.reports.sources),
      rows: data.consensus.map((c) => ({
        id: c.id,
        title: c.title,
        source: c.source,
        meta: c.type + " · " + c.status,
        text: c.summary,
      })),
    },
  ].filter((section) => section.rows.length);
  const download = () => {
    const markdown = [
      "# " + item.title,
      label + " · " + item.created_at,
      counts,
      ...sections.flatMap((section) => [
        "## " + section.title,
        ...section.rows.flatMap((row) => [
          "### " + row.title,
          row.meta,
          row.text,
          row.source
            ? "[" + row.source + "](" + new URL(treeNodeHref(row.source), window.location.href).href + ")"
            : row.id,
        ]),
      ]),
    ].join("\n\n");
    downloadBlob(
      new Blob([markdown], { type: "text/markdown;charset=utf-8" }),
      item.kind + "-" + item.version + ".md",
    );
  };
  return (
    <article className="@container/report min-h-64 flex-1 overflow-y-auto rounded-xl border bg-background px-5 py-4 [overflow-wrap:anywhere]">
      <div className="mx-auto max-w-5xl">
        <div className="flex flex-wrap items-center gap-2 text-label text-muted-foreground">
          <span className="rounded-full bg-muted px-2 py-1 font-medium text-foreground">
            {status(item.root_status)}
          </span>
          <span className="mr-auto">
            {label} · {t(($) => $.reports[item.trigger_kind])} ·{" "}
            {new Date(item.created_at).toLocaleString(i18n.language)}
          </span>
          <Button
            size="icon-sm"
            variant="ghost"
            aria-label={t(($) => $.reports.focus)}
            aria-pressed={focus}
            onClick={onFocus}
          >
            {focus ? <Minimize2 /> : <Maximize2 />}
          </Button>
          <Button size="sm" variant="outline" onClick={download}>
            <Download />
            {t(($) => $.reports.download)}
          </Button>
        </div>
        <h1 className="my-4 text-title font-semibold">{item.title}</h1>
        {item.version > 1 && (
          <details
            className="mb-5 rounded-lg bg-muted/60 px-3 py-2 text-label"
            onToggle={(event) => setCompare(event.currentTarget.open)}
          >
            <summary className="cursor-pointer">{t(($) => $.reports.compare)}</summary>
            {previous.isError ? (
              t(($) => $.reports.error)
            ) : previous.isPending ? (
              <Skeleton className="h-4" />
            ) : changes.length ? (
              <ul>
                {changes.map((line, i) => (
                  <li key={i}>{line}</li>
                ))}
              </ul>
            ) : (
              t(($) => $.reports.unchanged)
            )}
          </details>
        )}
        <div className="flex items-start gap-8">
          <div className="min-w-0 flex-1">
            <h2 className="font-semibold">{t(($) => $.reports.summary)}</h2>
            <p className="my-2 text-label text-muted-foreground">{counts}</p>
            {sections.map((section) => (
              <section key={section.id} id={"report-" + section.id} className="mt-6 space-y-4">
                <h2 className="border-b pb-2 font-semibold">{section.title}</h2>
                {section.rows.map((row) => (
                  <div className="space-y-1" key={row.id}>
                    <h3 className="font-medium">
                      {row.source ? (
                        <AppLink className="hover:underline" href={treeNodeHref(row.source)}>
                          {row.title}
                        </AppLink>
                      ) : (
                        row.title
                      )}
                    </h3>
                    <p className="text-caption text-muted-foreground">{row.meta}</p>
                    {row.text && <RichContent content={row.text} />}
                  </div>
                ))}
              </section>
            ))}
          </div>
          <nav
            aria-label={t(($) => $.reports.contents)}
            className="sticky top-2 hidden max-w-48 flex-col gap-3 text-label text-muted-foreground @[44rem]/report:flex"
          >
            <span className="font-medium text-foreground">{t(($) => $.reports.contents)}</span>
            {sections.map((section) => (
              <button
                key={section.id}
                className="text-left hover:underline"
                onClick={() => document.getElementById("report-" + section.id)?.scrollIntoView({ block: "start" })}
              >
                {section.title}
              </button>
            ))}
          </nav>
        </div>
      </div>
    </article>
  );
}
