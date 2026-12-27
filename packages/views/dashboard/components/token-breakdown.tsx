"use client";

import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { dashboardTokensOptions, type TokenRow, type TokenWindow } from "@multica/core/dashboard";
import { useWorkspaceId } from "@multica/core/hooks";
import { useT } from "../../i18n";

const dimensions = ["agent", "project", "issue", "detail"] as const;
type Dimension = typeof dimensions[number];
type Counts = Pick<TokenRow, "input_tokens" | "cache_read_tokens" | "output_tokens">;

function summarize(rows: TokenRow[], dimension: Dimension) {
  const groups = new Map<string, TokenRow>();
  const total = { input_tokens: 0, cache_read_tokens: 0, output_tokens: 0 };
  for (const row of rows) {
    const key = dimension === "detail"
      ? [row.agent_id, row.project_id, row.issue_id].join("/")
      : row[`${dimension}_id`];
    const group = groups.get(key);
    for (const target of group ? [total, group] : [total]) {
      target.input_tokens += row.input_tokens;
      target.cache_read_tokens += row.cache_read_tokens;
      target.output_tokens += row.output_tokens;
    }
    if (!group) groups.set(key, { ...row });
  }
  const volume = (row: Counts) => row.input_tokens + row.cache_read_tokens + row.output_tokens;
  return { total, entries: [...groups].sort((a, b) => volume(b[1]) - volume(a[1])) };
}

function Metrics({ counts }: { counts: Counts }) {
  const denominator = counts.input_tokens + counts.cache_read_tokens;
  return (
    <>
      <td>{counts.input_tokens.toLocaleString()}</td>
      <td>{denominator ? Math.floor(1000 * counts.cache_read_tokens / denominator) / 10 + "%" : "—"}</td>
      <td>{counts.output_tokens.toLocaleString()}</td>
    </>
  );
}

export function TokenBreakdown({ projectId = null, issueId = null }: {
  projectId?: string | null;
  issueId?: string | null;
}) {
  const { t } = useT("usage");
  const [period, setPeriod] = useState<TokenWindow>(issueId ? "all" : "7d");
  const [dimension, setDimension] = useState<Dimension>("agent");
  const query = useQuery(dashboardTokensOptions(useWorkspaceId(), period, projectId, issueId));
  const { entries, total } = useMemo(() => summarize(query.data ?? [], dimension), [query.data, dimension]);
  const labels = {
    agent: t(($) => $.tokens.agent),
    project: t(($) => $.tokens.project),
    issue: t(($) => $.tokens.issue),
    detail: t(($) => $.tokens.detail),
  };
  const columns = dimension === "detail" ? (["agent", "project", "issue"] as const) : [dimension];
  return (
    <section className="min-w-0 space-y-3 rounded-lg border bg-card p-4">
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="mr-auto font-medium">{t(($) => $.tokens.title)}</h3>
        {!issueId && (
          <select className="rounded-md border bg-background p-1 text-caption"
            aria-label={t(($) => $.dim.label)} value={dimension}
            onChange={(event) => setDimension(event.target.value as Dimension)}>
            {dimensions.map((key) => <option key={key} value={key}>{labels[key]}</option>)}
          </select>
        )}
        <div className="flex rounded-md border p-0.5 text-caption">
          {(["24h", "7d", "30d", "all"] as const).map((value) => (
            <button key={value} type="button" aria-pressed={period === value}
              className="rounded px-2 py-1 hover:bg-muted aria-pressed:bg-muted aria-pressed:font-semibold"
              onClick={() => setPeriod(value)}>
              {value === "all" ? t(($) => $.tokens.all) : value}
            </button>
          ))}
        </div>
      </div>
      {query.isPending ? <div role="status" className="h-12 animate-pulse rounded bg-muted" /> :
        query.isError ? <p role="alert">{t(($) => $.tokens.error)}</p> :
        !entries.length ? <p className="text-muted-foreground">{t(($) => $.tokens.empty)}</p> : (
          <>
            <div className={issueId ? "max-h-48 overflow-auto" : "max-h-[60vh] overflow-auto"}>
              <table className="w-full text-right text-caption tabular-nums [&_td]:p-2 [&_th]:p-2">
                <thead className="sticky top-0 whitespace-nowrap bg-card text-muted-foreground">
                  <tr>
                    {columns.map((key) => <th key={key} className="text-left">{labels[key]}</th>)}
                    <th>{t(($) => $.tokens.input)}</th>
                    <th>{t(($) => $.tokens.hit)}</th>
                    <th>{t(($) => $.tokens.output)}</th>
                  </tr>
                </thead>
                <tbody className="divide-y">
                  <tr className="font-semibold">
                    <th className="text-left" colSpan={columns.length}>{t(($) => $.tokens.total)}</th>
                    <Metrics counts={total} />
                  </tr>
                  {entries.map(([id, row]) => (
                    <tr key={id} className="hover:bg-muted">
                      {columns.map((key) => (
                        <td key={key} className="max-w-72 truncate text-left" title={row[key]}>
                          {row[key] || (key === "agent" ? t(($) => $.tokens.restricted) : "—")}
                        </td>
                      ))}
                      <Metrics counts={row} />
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            <p className="text-micro text-muted-foreground">{t(($) => $.tokens.hint)}</p>
          </>
        )}
    </section>
  );
}
