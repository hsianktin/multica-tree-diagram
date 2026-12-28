"use client";

import { useEffect, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { issueDetailOptions } from "@multica/core/issues/queries";
import { agentListOptions } from "@multica/core/workspace/queries";
import { chatSessionOptions } from "@multica/core/chat/queries";
import {
  cachePredictionOptions,
  cacheSessionCells,
  predictCacheAt,
  type CacheModelPosterior,
  type CacheSessionPrediction,
} from "@multica/core/cache-prediction";
import { AppLink } from "../navigation";
import { PageHeader } from "../layout/page-header";
import { useT } from "../i18n";
import type enLayout from "../locales/en/layout.json";

const modelKey = (path: CacheSessionPrediction["path"]) =>
  JSON.stringify([path.provider, path.model]);
const sessionKey = (row: CacheSessionPrediction) =>
  JSON.stringify([row.agent_id, row.issue, row.chat, row.session]);
const percentFormatter = new Intl.NumberFormat(undefined, {
  style: "percent",
  maximumFractionDigits: 1,
});
export function pct(value: number) {
  if (value > 0 && value < 0.001) return "<" + percentFormatter.format(0.001);
  if (value < 1 && value > 0.999) return ">" + percentFormatter.format(0.999);
  return percentFormatter.format(value);
}

function sortSessions(rows: CacheSessionPrediction[]) {
  const timestamp = (row: CacheSessionPrediction) => {
    const parsed = Date.parse(row.last_request_at ?? "");
    return Number.isFinite(parsed) ? parsed : Number.NEGATIVE_INFINITY;
  };
  return [...rows].sort((a, b) => {
    const running =
      Number(b.status === "running") - Number(a.status === "running");
    if (running) return running;
    const ta = timestamp(a),
      tb = timestamp(b);
    if (ta !== tb) return tb - ta;
    const ka = sessionKey(a),
      kb = sessionKey(b);
    return ka < kb ? -1 : ka > kb ? 1 : 0;
  });
}

function useAgentNames(wsId: string) {
  const { data } = useQuery(agentListOptions(wsId));
  return useMemo(
    () => new Map(data?.map((agent) => [agent.id, agent.name])),
    [data],
  );
}
const duration = (seconds: number) =>
  seconds < 60
    ? `${Math.round(seconds)}s`
    : seconds < 3600
      ? `${Math.round(seconds / 60)}m`
      : `${(seconds / 3600).toFixed(1)}h`;
function gapLabel(bounds: number[], index: number) {
  if (index === 0) return "< " + duration(bounds[0] ?? 0);
  if (index >= bounds.length) return "≥ " + duration(bounds[index - 1] ?? 0);
  return duration(bounds[index - 1]!) + "–" + duration(bounds[index]!);
}
const control =
  "rounded-md border bg-background px-2 py-1.5 text-body focus-visible:ring-2 focus-visible:ring-ring";

function useCopy() {
  const { t } = useT("layout");
  return (key: keyof typeof enLayout.cache) => t(($) => $.cache[key]);
}

function statusLabel(status: string, tr: ReturnType<typeof useCopy>) {
  switch (status) {
    case "more_likely_reusable":
      return tr("likely_reusable");
    case "more_likely_expired":
      return tr("likely_expired");
    case "running":
      return tr("running");
    case "fresh_session":
      return tr("fresh_session");
    case "session_missing":
      return tr("session_missing");
    case "compacted":
      return tr("compacted");
    default:
      return tr("unknown");
  }
}

function liveStatus(row: CacheSessionPrediction, now: number) {
  if (!row.prediction || !row.last_request_at) return row.status;
  const seconds = Math.max(1, (now - Date.parse(row.last_request_at)) / 1000);
  return seconds <= row.prediction.midpoint_seconds[1]
    ? "more_likely_reusable"
    : "more_likely_expired";
}

function useNow() {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 10_000);
    return () => window.clearInterval(timer);
  }, []);
  return now;
}

function Forecast({
  session,
  model,
  now,
}: {
  session: CacheSessionPrediction;
  model?: CacheModelPosterior;
  now: number;
}) {
  const tr = useCopy();
  const cells = useMemo(
    () =>
      model && session.prediction
        ? cacheSessionCells(model, session)
        : undefined,
    [model, session],
  );
  const estimate = useMemo(
    () => (model && cells ? predictCacheAt(model, session, now, cells) : null),
    [model, session, now, cells],
  );
  const state = estimate?.status ?? session.status;
  const midpoint =
    estimate && session.last_request_at
      ? new Date(
          Date.parse(session.last_request_at) +
            estimate.midpoint_seconds[1] * 1000,
        )
      : null;
  const midpointText =
    midpoint && Number.isFinite(midpoint.getTime())
      ? midpoint.toLocaleString()
      : tr("outside_date_range");
  return (
    <div className="min-w-0 space-y-1">
      <p className="font-medium">
        {statusLabel(state, tr)}{" "}
        {estimate && `· ${tr("confidence")} ${pct(estimate.confidence)}`}
      </p>
      {estimate ? (
        <>
          <p>
            {tr("reuse")} {pct(estimate.p)} · {tr("interval")}{" "}
            {pct(estimate.lower)} – {pct(estimate.upper)}
          </p>
          <p>
            {tr("threshold")} {midpointText}
          </p>
          <p className="text-muted-foreground">
            {model?.prior_dominant || model?.prior_only
              ? tr("prior_dominated")
              : tr("model_observations")}{" "}
            · {model?.samples ?? 0} {tr("samples")} ·{" "}
            {session.local_evidence?.length ?? 0} {tr("session_observations")}
            {estimate.outside_range ? tr("extrapolated") : ""}
          </p>
        </>
      ) : (
        <p className="text-muted-foreground">{tr("reuse_unknown")}</p>
      )}
    </div>
  );
}

export function CacheIndicator({
  issue,
  session,
}: {
  issue?: string;
  session?: string;
}) {
  const wsId = useWorkspaceId();
  const tr = useCopy();
  const { data } = useQuery(cachePredictionOptions(wsId, { issue, session }));
  const now = useNow();
  const agentNames = useAgentNames(wsId);
  const sorted = useMemo(
    () => sortSessions(data?.sessions ?? []),
    [data?.sessions],
  );
  const paths = useWorkspacePaths();
  const [open, setOpen] = useState(false);
  const summary = `${tr("cache")} · ${data?.sessions.length === 1 ? statusLabel(liveStatus(data.sessions[0]!, now), tr) : data?.sessions.length ? tr("details") : tr("unknown")}`;
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <button
            type="button"
            className="min-w-0 max-w-[45%] truncate rounded-full border px-2 py-1 text-caption focus-visible:ring-2 focus-visible:ring-ring"
            title={summary}
            aria-label={summary}
          />
        }
      >
        {summary}
      </PopoverTrigger>
      <PopoverContent
        align="end"
        className="max-h-80 w-80 max-w-[calc(100vw-2rem)] overflow-auto text-caption"
      >
        <p className="text-muted-foreground">{tr("prediction_notice")}</p>
        {!data?.sessions.length && <p>{tr("unknown")}</p>}
        {open &&
          sorted.slice(0, 10).map((row) => (
            <div key={sessionKey(row)} className="space-y-1">
              <p className="break-all">
                {row.path.model || tr("unknown_model")} ·{" "}
                {agentNames.get(row.agent_id) || row.agent_id}
              </p>
              <Forecast
                session={row}
                model={data?.models.find(
                  (m) => modelKey(m.path) === modelKey(row.path),
                )}
                now={now}
              />
            </div>
          ))}
        {(data?.sessions.length ?? 0) > 10 && (
          <AppLink className="underline" href={paths.cache()}>
            {tr("view_sessions")}
          </AppLink>
        )}
      </PopoverContent>
    </Popover>
  );
}

function ConversationLink({ row }: { row: CacheSessionPrediction }) {
  const wsId = useWorkspaceId();
  const paths = useWorkspacePaths();
  const tr = useCopy();
  const issue = useQuery({
    ...issueDetailOptions(wsId, row.issue),
    enabled: !!row.issue,
  });
  const chat = useQuery(chatSessionOptions(wsId, row.chat));
  if (!row.issue && !row.chat)
    return <p className="break-all">{row.session}</p>;
  const label = row.issue
    ? [issue.data?.identifier ?? row.issue, issue.data?.title]
        .filter(Boolean)
        .join(" · ")
    : chat.data?.title || row.chat;
  return (
    <AppLink
      className="block underline truncate"
      href={
        row.issue ? paths.issueDetail(row.issue) : paths.chatSession(row.chat)
      }
      title={label}
    >
      {row.issue ? tr("issue") : tr("chat")} {label}
    </AppLink>
  );
}

function Sessions({
  rows,
  models,
}: {
  rows: CacheSessionPrediction[];
  models: CacheModelPosterior[];
}) {
  const tr = useCopy();
  const agentNames = useAgentNames(useWorkspaceId());
  const sorted = useMemo(() => sortSessions(rows), [rows]);
  const now = useNow();
  const [model, setModel] = useState("");
  const [status, setStatus] = useState("");
  const [page, setPage] = useState(0);
  const modelMap = useMemo(
    () => new Map(models.map((m) => [modelKey(m.path), m])),
    [models],
  );
  const filtered = useMemo(
    () =>
      sorted.filter(
        (row) =>
          (!model || modelKey(row.path) === model) &&
          (!status || liveStatus(row, now) === status),
      ),
    [sorted, model, status, now],
  );
  const current = Math.min(
    page,
    Math.max(0, Math.ceil(filtered.length / 10) - 1),
  );
  return (
    <section className="space-y-4">
      <div className="flex flex-wrap items-center gap-2">
        <select
          aria-label={tr("model")}
          className={control + " max-w-full"}
          value={model}
          onChange={(e) => {
            setModel(e.target.value);
            setPage(0);
          }}
        >
          <option value="">{tr("all_models")}</option>
          {rows.some((row) => !row.path.model) && (
            <option value={modelKey({ provider: "", model: "" })}>
              {tr("unknown_model")}
            </option>
          )}
          {models.map((m) => (
            <option key={modelKey(m.path)} value={modelKey(m.path)}>
              {m.path.provider} / {m.path.model}
            </option>
          ))}
        </select>
        <select
          aria-label={tr("state")}
          className={control}
          value={status}
          onChange={(e) => {
            setStatus(e.target.value);
            setPage(0);
          }}
        >
          <option value="">{tr("all_states")}</option>
          {Array.from(
            new Set([
              ...sorted.map((r) => liveStatus(r, now)),
              ...(status ? [status] : []),
            ]),
          ).map((s) => (
            <option key={s} value={s}>
              {statusLabel(s, tr)}
            </option>
          ))}
        </select>
      </div>
      {!filtered.length && (
        <p className="text-muted-foreground">{tr("no_sessions")}</p>
      )}
      <ul className={filtered.length ? "rounded-lg border divide-y" : ""}>
        {filtered.slice(current * 10, current * 10 + 10).map((row) => (
          <li
            key={sessionKey(row)}
            className="grid gap-2 p-3 md:grid-cols-[minmax(0,1fr)_minmax(0,2fr)] text-caption"
          >
            <div className="min-w-0 space-y-1">
              <p className="font-medium break-all">
                {row.path.provider} {row.path.model || tr("unknown_model")} ·{" "}
                {agentNames.get(row.agent_id) || row.agent_id}
              </p>
              <ConversationLink row={row} />
              <p className="text-muted-foreground">
                {tr("idle")}{" "}
                {row.last_request_at
                  ? duration(
                      Math.max(
                        0,
                        (now - Date.parse(row.last_request_at)) / 1000,
                      ),
                    )
                  : tr("unknown")}
              </p>
            </div>
            <Forecast
              session={row}
              model={modelMap.get(modelKey(row.path))}
              now={now}
            />
          </li>
        ))}
      </ul>
      <div className="flex items-center justify-between gap-2 text-caption">
        <button
          className={control + " disabled:opacity-50"}
          disabled={current === 0}
          onClick={() => setPage(current - 1)}
        >
          {tr("previous")}
        </button>
        <span>
          {filtered.length ? current * 10 + 1 : 0}–
          {Math.min(filtered.length, current * 10 + 10)} / {filtered.length}
        </span>
        <button
          className={control + " disabled:opacity-50"}
          disabled={(current + 1) * 10 >= filtered.length}
          onClick={() => setPage(current + 1)}
        >
          {tr("next")}
        </button>
      </div>
    </section>
  );
}

function ModelCard({
  model,
  accuracy,
  bounds,
}: {
  model: CacheModelPosterior;
  accuracy: boolean;
  bounds: number[];
}) {
  const tr = useCopy();
  const curve = model.curve;
  const scale = (seconds: number) => Math.log(Math.max(1, seconds));
  const min = scale(curve[0]?.seconds ?? 1);
  const span = Math.max(1, scale(curve.at(-1)?.seconds ?? 1) - min);
  const xy = (seconds: number, probability: number) =>
    `${20 + (260 * (scale(seconds) - min)) / span},${110 - 100 * probability}`;
  const calibration = model.calibration;
  return (
    <article className="min-w-0 rounded-lg border p-4 space-y-3 text-caption">
      <h2 className="font-semibold text-body break-all">
        {model.path.provider} / {model.path.model}
      </h2>
      {accuracy ? (
        calibration?.n ? (
          <>
            <p>
              {tr("online_scores")} {calibration.n} · Brier{" "}
              {calibration.brier.toFixed(3)} · {tr("baseline")}{" "}
              {calibration.baseline_brier.toFixed(3)}
            </p>
            <svg
              viewBox="0 0 300 140"
              className="w-full max-w-md text-foreground"
              role="img"
              aria-label={tr("observed_vs_predicted")}
            >
              <path
                d="M20 110 L 280 10"
                stroke="currentColor"
                strokeDasharray="4 4"
                opacity=".45"
                fill="none"
              />
              {calibration.p_bins.map(
                ([n, p, hits], i) =>
                  n > 0 && (
                    <circle
                      key={i}
                      cx={20 + (260 * p) / n}
                      cy={110 - (100 * hits) / n}
                      r="4"
                      fill="currentColor"
                    >
                      <title>
                        {pct(p / n)} → {pct(hits / n)} ({n})
                      </title>
                    </circle>
                  ),
              )}
              <text x="20" y="130" fill="currentColor">
                0%
              </text>
              <text x="250" y="130" fill="currentColor">
                100%
              </text>
            </svg>
            <p className="text-muted-foreground">{tr("calibration_legend")}</p>
            <table className="w-full text-left">
              <thead>
                <tr>
                  <th>{tr("prediction")}</th>
                  <th>{tr("actual")}</th>
                  <th>N</th>
                </tr>
              </thead>
              <tbody>
                {calibration.p_bins.map(
                  ([n, p, hits], i) =>
                    n > 0 && (
                      <tr key={i}>
                        <td>{pct(p / n)}</td>
                        <td>{pct(hits / n)}</td>
                        <td>{n}</td>
                      </tr>
                    ),
                )}
              </tbody>
            </table>
            <h3 className="font-medium">{tr("daily_error")}</h3>
            {calibration.daily?.length ? (
              <div className="space-y-1">
                {calibration.daily.map((day) => (
                  <div key={day.day} className="flex items-center gap-2">
                    <span>{day.day}</span>
                    <div className="flex-1 h-2 rounded bg-muted">
                      <div
                        className="h-full rounded bg-foreground"
                        style={{ width: `${day.brier * 100}%` }}
                      />
                    </div>
                    <span>
                      {day.brier.toFixed(3)} ({day.n})
                    </span>
                  </div>
                ))}
              </div>
            ) : (
              <p>{tr("no_daily_data")}</p>
            )}
          </>
        ) : (
          <p>{tr("no_online_scores")}</p>
        )
      ) : (
        <>
          <p>
            {model.samples} {tr("observations")} ·{" "}
            {model.prior_dominant || model.prior_only
              ? tr("prior_dominated")
              : tr("observed_model")}
          </p>
          <svg
            viewBox="0 0 300 140"
            className="w-full max-w-md text-foreground"
            role="img"
            aria-label={tr("curve_label")}
          >
            <polygon
              points={[
                ...curve.map((p) => xy(p.seconds, p.upper)),
                ...curve
                  .slice()
                  .reverse()
                  .map((p) => xy(p.seconds, p.lower)),
              ].join(" ")}
              fill="currentColor"
              opacity=".15"
            />
            <polyline
              points={curve.map((p) => xy(p.seconds, p.p)).join(" ")}
              fill="none"
              stroke="currentColor"
              strokeWidth="2"
            />
            {model.measured_gap_bins.map(([n, h], i) => {
              if (!n || !curve.length) return null;
              const left = bounds[i - 1] ?? curve[0]!.seconds,
                right = bounds[i] ?? curve.at(-1)!.seconds;
              const seconds = Math.sqrt(Math.max(1, left) * Math.max(1, right));
              const [cx, cy] = xy(seconds, h / n).split(",");
              return (
                <circle
                  key={i}
                  cx={cx}
                  cy={cy}
                  r="3"
                  fill="var(--background)"
                  stroke="currentColor"
                >
                  <title>
                    {duration(left)}–{duration(right)}: {h}/{n}
                  </title>
                </circle>
              );
            })}
            <text x="0" y="10" fill="currentColor">
              100%
            </text>
            <text x="0" y="115" fill="currentColor">
              0%
            </text>
            {curve.length > 0 && (
              <>
                <text x="20" y="130" fill="currentColor">
                  {duration(curve[0]!.seconds)}
                </text>
                <text x="245" y="130" fill="currentColor">
                  {duration(curve.at(-1)!.seconds)}
                </text>
              </>
            )}
          </svg>
          <p className="text-muted-foreground">{tr("curve_legend")}</p>
          <p className="font-medium">{tr("measured_gaps")}</p>
          <div className="flex flex-wrap gap-1">
            {model.measured_gap_bins.map(([n, h], i) => (
              <span className="rounded border px-2 py-1" key={i}>
                {gapLabel(bounds, i)}: {h}/{n}
              </span>
            ))}
          </div>
          <p className="font-medium">{tr("ratio_distribution")}</p>
          <div className="overflow-x-auto">
            <table className="w-full">
              <thead>
                <tr>
                  <th>{tr("gap")}</th>
                  {Array.from({ length: 10 }, (_, i) => (
                    <th key={i} className="font-normal">
                      {i * 10}%
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {model.measured_ratio_bins.map((row, i) => (
                  <tr key={i}>
                    <th scope="row" className="whitespace-nowrap font-normal">
                      {gapLabel(bounds, i)}
                    </th>
                    {row.map((n, j) => (
                      <td
                        key={j}
                        className="border p-1 text-center"
                        style={{
                          backgroundColor: `color-mix(in srgb, currentColor ${n ? Math.min(22, 5 + Math.log1p(n) * 3) : 0}%, transparent)`,
                        }}
                      >
                        {n}
                      </td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </>
      )}
    </article>
  );
}

function ModelComparison({ models }: { models: CacheModelPosterior[] }) {
  const tr = useCopy();
  const gaps = useMemo(
    () =>
      [
        ...new Set(
          models.flatMap((model) => model.curve.map((point) => point.seconds)),
        ),
      ].sort((a, b) => a - b),
    [models],
  );
  if (!gaps.length) return null;
  return (
    <section className="rounded-lg border p-4 space-y-2 text-caption">
      <h2 className="text-body font-semibold">{tr("model_comparison")}</h2>
      <p className="text-muted-foreground">{tr("comparison_legend")}</p>
      <div
        className="overflow-x-auto"
        tabIndex={0}
        aria-label={tr("model_comparison")}
      >
        <table className="w-full text-left">
          <thead>
            <tr>
              <th className="min-w-32 p-1">{tr("model")}</th>
              {gaps.map((gap) => (
                <th key={gap} className="whitespace-nowrap p-1 text-center">
                  {duration(gap)}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {models.map((model) => (
              <tr key={modelKey(model.path)}>
                <th scope="row" className="max-w-56 break-all p-1 font-normal">
                  {model.path.provider} / {model.path.model}
                </th>
                {gaps.map((gap) => {
                  const point = model.curve.find(
                    (point) => point.seconds === gap,
                  );
                  if (!point)
                    return (
                      <td key={gap} className="border p-1 text-center">
                        {tr("unknown")}
                      </td>
                    );
                  const qualifier =
                    model.prior_dominant || model.prior_only
                      ? tr("prior_dominated")
                      : point.outside_range
                        ? tr("extrapolated")
                        : "";
                  return (
                    <td
                      key={gap}
                      className="border p-1 text-center whitespace-nowrap"
                      title={`${tr("interval")} ${pct(point.lower)}–${pct(point.upper)} ${qualifier}`}
                      style={{
                        backgroundColor: `color-mix(in srgb, currentColor ${Math.round(point.p * 24)}%, transparent)`,
                      }}
                    >
                      {pct(point.p)}
                      {point.outside_range ||
                      model.prior_dominant ||
                      model.prior_only
                        ? "*"
                        : ""}
                    </td>
                  );
                })}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}

export function CachePage() {
  const wsId = useWorkspaceId();
  const tr = useCopy();
  const [tab, setTab] = useState<"sessions" | "models" | "accuracy">(
    "sessions",
  );
  const { data, isLoading, isError } = useQuery(cachePredictionOptions(wsId));
  return (
    <div className="flex flex-1 min-h-0 flex-col">
      <PageHeader>
        <h1 className="text-body font-semibold">{tr("title")}</h1>
      </PageHeader>
      <main className="overflow-auto flex-1 px-4 pt-4 pb-chat-launcher sm:px-6 sm:pt-6 space-y-4">
        <p className="text-caption text-muted-foreground">
          {tr("description")}
        </p>
        <nav aria-label={tr("views")} className="flex gap-2 flex-wrap">
          {(["sessions", "models", "accuracy"] as const).map((key, i) => (
            <button
              key={key}
              className={
                control + (tab === key ? " font-semibold bg-muted" : "")
              }
              aria-pressed={tab === key}
              onClick={() => setTab(key)}
            >
              {[tr("sessions"), tr("models"), tr("accuracy")][i]}
            </button>
          ))}
        </nav>
        {isLoading ? (
          <p>{tr("loading")}</p>
        ) : isError || !data?.as_of ? (
          <p role="alert">{tr("unavailable")}</p>
        ) : (
          <>
            <p className="text-caption text-muted-foreground">
              {tr("updated")} {new Date(data.as_of).toLocaleString()}
            </p>
            {tab === "models" && <ModelComparison models={data.models} />}
            {tab === "sessions" ? (
              <Sessions rows={data.sessions} models={data.models} />
            ) : (
              <div className="grid gap-3 lg:grid-cols-2">
                {data.models.map((model) => (
                  <ModelCard
                    key={modelKey(model.path)}
                    model={model}
                    accuracy={tab === "accuracy"}
                    bounds={data.measured_gap_bounds_seconds}
                  />
                ))}
                {!data.models.length && <p>{tr("no_data")}</p>}
              </div>
            )}
          </>
        )}
      </main>
    </div>
  );
}
