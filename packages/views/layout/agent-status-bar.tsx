"use client";

import { useEffect, useId, useMemo, useState } from "react";
import { Activity, Clock3 } from "lucide-react";
import { useQuery } from "@tanstack/react-query";
import { ActorAvatar } from "@multica/ui/components/common/actor-avatar";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { cn } from "@multica/ui/lib/utils";
import { computeListOptions } from "@multica/core/compute";
import { ComputeJobRow } from "../compute/compute-activity";
import { isActiveJob, sortJobs } from "../compute/compute-model";
import { useWorkspaceId } from "@multica/core/hooks";
import { agentQuotaOptions, agentTaskSnapshotOptions, agentWaitingEventsOptions } from "@multica/core/agents";
import { agentListOptions } from "@multica/core/workspace/queries";
import { runtimeListOptions } from "@multica/core/runtimes/queries";
import { issueDetailOptions } from "@multica/core/issues/queries";
import { useActorName } from "@multica/core/workspace/hooks";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import type { AgentQuotaResponse, AgentTask } from "@multica/core/types";
import {
  ANTIGRAVITY_QUOTA_KEY,
  STEPFUN_QUOTA_KEY,
  isQuotaVisible,
  readWorkspaceFeatures,
} from "@multica/core/workspace/features";
import { isResourceWait, ResourceWaitRows, WaitingDataNotice } from "../common/agent-waiting-events";
import { AgentAvatarStack } from "../agents/components/agent-avatar-stack";
import { AppLink } from "../navigation";
import { useLocale, useT } from "../i18n";
import {
  buildAgentStatusSummary,
  buildAntigravityRows,
  buildQuotaRows,
  quotaConsumption,
  costAllowance,
  formatCompactDuration,
  quotaProviderLabel,
  QUOTA_PROVIDER_LABELS,
  shortWindowName,
  type AntigravityGroupRow,
  type QuotaAccountRow,
  type QuotaLevel,
  type ActivePhase,
  type ActiveTaskRow,
  type RecentTaskRow,
} from "./agent-status-bar-model";

// Elapsed timers in the bar read in seconds for the first minute, so tick
// every second while something is running and every 30s otherwise (the
// offline bucket decays with wall-clock time even with no new data).
function useNow(fast: boolean): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const id = setInterval(() => setNow(Date.now()), fast ? 1000 : 30_000);
    return () => clearInterval(id);
  }, [fast]);
  return now;
}

const PHASE_DOT: Record<ActivePhase, string> = {
  running: "bg-brand motion-safe:animate-pulse",
  queued: "bg-amber-500",
  waiting: "bg-amber-500/60",
  deferred: "bg-muted-foreground/50",
};

const QUOTA_TEXT: Record<QuotaLevel, string> = {
  ok: "",
  low: "text-amber-600 dark:text-amber-400",
  out: "text-destructive",
};

const QUOTA_METER: Record<QuotaLevel, string> = {
  ok: "bg-emerald-500",
  low: "bg-amber-500",
  out: "bg-destructive",
};

function providerLabel(acc: QuotaAccountRow): string {
  return quotaProviderLabel(acc.provider, acc.name);
}

const TERMINAL_DOT: Record<string, string> = {
  completed: "bg-emerald-500",
  failed: "bg-destructive",
  cancelled: "bg-muted-foreground/50",
};

function QuotaMeter({ name, remaining, compact = false, muted = false }: {
  name: string;
  remaining: number;
  compact?: boolean;
  muted?: boolean;
}) {
  const { t } = useT("layout");
  const { used, percent, level } = quotaConsumption(remaining);
  const label = t(($) => $.agent_status.quota_used, { percent });
  return (
    <span className={cn("inline-flex min-w-0 items-center gap-1.5 tabular-nums",
      muted ? "text-muted-foreground" : QUOTA_TEXT[level])}>
      <span
        role="meter"
        aria-label={name}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={used}
        aria-valuetext={label}
        className={cn("overflow-hidden rounded-full bg-muted-foreground/15",
          compact ? "h-1 w-10" : "h-1.5 min-w-10 flex-1")}
      >
        <span className={cn("block h-full origin-left rounded-full motion-safe:transition-transform",
          muted ? "bg-muted-foreground/50" : QUOTA_METER[level])}
          style={{ transform: `scaleX(${used / 100})` }} />
      </span>
      <span className="shrink-0">{label}</span>
    </span>
  );
}

/**
 * Global agent status bar (DEMO1-1105). A slim strip pinned to the bottom of
 * every workspace page: what is running, what is waiting, what failed lately,
 * and which agents are unreachable. Click it for the task list with links.
 */
export function AgentStatusBar() {
  const { t } = useT("layout");
  const { t: chatT } = useT("chat");
  const indicatorsId = useId();
  const wsId = useWorkspaceId();
  const workspace = useCurrentWorkspace();
  const features = useMemo(
    () => readWorkspaceFeatures(workspace?.settings),
    [workspace?.settings],
  );
  // WS task events keep this fresh; the interval is the fallback for origins
  // the backend refuses a socket to, so the bar never silently freezes.
  const { data: snapshot } = useQuery({
    ...agentTaskSnapshotOptions(wsId),
    refetchInterval: 30_000,
  });
  const { data: events, isError: waitsError } = useQuery(agentWaitingEventsOptions(wsId));
  const resourceWaits = (events?.rows ?? []).filter((row) => isResourceWait(row) || row.source === "subscription" || row.source === "retry");
  const waitsIncomplete = waitsError || events?.partial;
  const waitCount = waitsError ? (resourceWaits.length ? `~${resourceWaits.length}` : "?")
    : events?.partial ? `${resourceWaits.length}+` : resourceWaits.length;
  const { data: compute } = useQuery(computeListOptions(wsId, { activeOnly: true }));
  const activeJobs = useMemo(() => sortJobs((compute?.jobs ?? []).filter(isActiveJob)), [compute]);
  const { data: agents } = useQuery(agentListOptions(wsId));
  const { data: runtimes } = useQuery(runtimeListOptions(wsId));
  const { data: quota } = useQuery(agentQuotaOptions(wsId));
  const [open, setOpen] = useState(false);

  const hasActive = !!snapshot?.some((task) => task.status === "running");
  const now = useNow(hasActive || open);

  const summary = useMemo(() => {
    if (!snapshot || !agents) return null;
    return buildAgentStatusSummary({
      snapshot,
      agents,
      runtimes: runtimes ?? [],
      now,
    });
  }, [snapshot, agents, runtimes, now]);

  if (!summary) {
    return (
      <div className="flex h-[calc(1.75rem+env(safe-area-inset-bottom))] shrink-0 items-center border-t border-surface-border px-3 pb-[env(safe-area-inset-bottom)] text-micro text-muted-foreground">
        {t(($) => $.agent_status.loading)}
      </div>
    );
  }

  const { running, pending, recentFailures, workingAgentIds, offlineAgentIds } = summary;
  const longest = running[0];
  const allQuotaRows = buildQuotaRows(quota, now);
  const quotaRows = allQuotaRows.filter((row) => isQuotaVisible(features, row.configKey));
  const meteredQuota = quotaRows.filter((row) => row.tightest && !row.error);
  const attentionQuota = meteredQuota.filter((row) => row.tightest!.level !== "ok");
  const resourceIds = new Set(resourceWaits.map((row) => row.id));
  const pendingRows = pending.filter((row) => !resourceIds.has(row.task.id));
  const waitingTasks = pendingRows.filter((row) => row.phase !== "deferred");
  const activeAgentIds = new Set([...running, ...waitingTasks].map((row) => row.task.agent_id));
  const offlineWithWork = runtimes ? offlineAgentIds.filter((id) => activeAgentIds.has(id)) : [];
  const allAccountsHidden =
    !!quota?.configured && allQuotaRows.length > 0 && quotaRows.length === 0;
  const stepfunVisible = !!quota?.providers?.stepfun?.configured && isQuotaVisible(features, STEPFUN_QUOTA_KEY);
  const antigravityVisible = !!quota?.providers?.antigravity?.configured && isQuotaVisible(features, ANTIGRAVITY_QUOTA_KEY);

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <button
            type="button"
            data-testid="agent-status-bar"
            aria-label={t(($) => $.agent_status.open_label)}
            aria-describedby={indicatorsId}
            className={cn(
              "@container flex w-full shrink-0 flex-wrap items-center gap-x-2 gap-y-1 border-t border-surface-border px-3",
              "min-h-[calc(1.75rem+env(safe-area-inset-bottom))] pt-1 pb-[calc(0.25rem+env(safe-area-inset-bottom))]",
              "text-left text-micro text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground",
              "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring/70",
            )}
          />
        }
      >
        <Activity className="size-3.5 shrink-0" aria-hidden="true" />
        {running.length > 0 && (
          <span className="inline-flex shrink-0 items-center gap-1.5 tabular-nums text-foreground">
            <span className="size-2 rounded-full bg-brand motion-safe:animate-pulse" />
            {t(($) => $.agent_status.running, { count: running.length })}
          </span>
        )}

        {waitingTasks.length > 0 && (
          <span className="inline-flex shrink-0 items-center gap-1 tabular-nums">
            <span className="size-1.5 rounded-full bg-amber-500" />
            {t(($) => $.agent_status.queued, { count: waitingTasks.length })}
          </span>
        )}

        {(resourceWaits.length > 0 || waitsIncomplete) && (
          <span className="inline-flex shrink-0 items-center gap-1 tabular-nums">
            <Clock3 className="size-3.5 shrink-0" aria-hidden />
            {chatT(($) => $.resource_wait.title)} · {waitCount}
          </span>
        )}
        {activeJobs.length > 0 && (
          <span className="shrink-0 font-medium text-foreground tabular-nums">
            {t(($) => $.nav.compute)} · {activeJobs.length}
          </span>
        )}

        {workingAgentIds.length > 0 && (
          <span className="hidden items-center gap-1.5 @2xl:inline-flex">
            <AgentAvatarStack agentIds={workingAgentIds} size="xs" max={5} />
            {longest && (
              <span className="tabular-nums">
                {t(($) => $.agent_status.longest, {
                  duration: formatCompactDuration(longest.elapsedMs),
                })}
              </span>
            )}
          </span>
        )}

        {/* Wrap individual indicators beside the task counts on narrow panes.
            On wider panes, keep the trailing group within the bar even if it wraps. */}
        <span id={indicatorsId} className="ml-auto contents max-w-full flex-wrap items-center justify-end gap-x-2 gap-y-1 @3xl:inline-flex">
          {attentionQuota.map((row) => {
            const w = row.tightest!;
            const name = `${providerLabel(row)} ${w.name}`;
            return (
              <span
                key={row.key}
                data-testid="agent-quota-chip"
                title={name}
                className="order-1 inline-flex max-w-full flex-wrap items-center gap-1 [overflow-wrap:anywhere] @3xl:order-none"
              >
                <span className="font-medium">{providerLabel(row)}</span>
                <span className="text-muted-foreground">{shortWindowName(w.name)}</span>
                <QuotaMeter name={name} remaining={w.remaining} compact muted={!!quota?.error} />
              </span>
            );
          })}
          {quota?.configured && !allAccountsHidden && quota.error && (
            <span className="order-1 inline-flex items-center gap-1 @3xl:order-none">
              {t(($) => $.agent_status.section_quota)} · {meteredQuota.length
                ? t(($) => $.agent_status.quota_stale)
                : t(($) => $.agent_status.quota_unavailable)}
            </span>
          )}
          {stepfunVisible && <StepFunQuotaChip provider={quota.providers?.stepfun} />}
          {antigravityVisible && <AntigravityQuotaChip provider={quota.providers?.antigravity} />}
          {recentFailures.length > 0 && (
            <span className="inline-flex items-center gap-1 text-destructive tabular-nums">
              <span className="size-1.5 rounded-full bg-destructive" />
              {t(($) => $.agent_status.failed_recent, { count: recentFailures.length })}
            </span>
          )}
          {offlineWithWork.length > 0 && (
            <span className="inline-flex items-center gap-1 tabular-nums">
              <span className="size-1.5 rounded-full bg-muted-foreground/50" />
              {t(($) => $.agent_status.offline, { count: offlineWithWork.length })}
            </span>
          )}
        </span>
      </PopoverTrigger>
      <PopoverContent
        side="top"
        align="start"
        sideOffset={6}
        className="max-h-[70svh] w-[min(28rem,calc(100vw-2rem))] gap-3 overflow-y-auto"
      >
        <StatusSection title={t(($) => $.agent_status.section_running, { count: running.length })}>
          {running.length === 0 ? (
            <Empty>{t(($) => $.agent_status.none_running)}</Empty>
          ) : (
            running.map((row) => <ActiveRow key={row.task.id} row={row} onNavigate={() => setOpen(false)} />)
          )}
        </StatusSection>
        {(resourceWaits.length > 0 || waitsIncomplete) && (
          <StatusSection title={`${chatT(($) => $.resource_wait.title)} (${waitCount})`}>
            <WaitingDataNotice error={waitsError} partial={events?.partial} />
            <ResourceWaitRows rows={resourceWaits} onNavigate={() => setOpen(false)} />
          </StatusSection>
        )}
        {pendingRows.length > 0 && (
          <StatusSection title={t(($) => $.agent_status.section_pending, { count: pendingRows.length })}>
            {pendingRows.map((row) => (
              <ActiveRow key={row.task.id} row={row} onNavigate={() => setOpen(false)} />
            ))}
          </StatusSection>
        )}
        {activeJobs.length > 0 && (
          <StatusSection title={t(($) => $.nav.compute)}>
            <ul className="divide-y">
              {activeJobs.map((job) => (
                <ComputeJobRow key={job.id} job={job} showProject onNavigate={() => setOpen(false)} />
              ))}
            </ul>
          </StatusSection>
        )}
        {summary.recent.length > 0 && (
          <StatusSection title={t(($) => $.agent_status.section_recent)}>
            {summary.recent.map((row) => (
              <RecentRow key={row.task.id} row={row} onNavigate={() => setOpen(false)} />
            ))}
          </StatusSection>
        )}
        {offlineAgentIds.length > 0 && (
          <OfflineSection agentIds={offlineAgentIds} onNavigate={() => setOpen(false)} />
        )}
        {quota?.configured && !allAccountsHidden && (
          <QuotaSection
            rows={quotaRows}
            error={quota.error}
            fetchedAgoMs={quota.fetched_at ? Math.max(0, now - Date.parse(quota.fetched_at)) : null}
          />
        )}
        {stepfunVisible && quota && (
          <StepFunQuotaChip provider={quota.providers?.stepfun} detail />
        )}
        {antigravityVisible && quota?.providers?.antigravity?.configured === true && (
          <AntigravityQuotaSection provider={quota.providers.antigravity} now={now} />
        )}
      </PopoverContent>
    </Popover>
  );
}

function StepFunQuotaChip({
  provider,
  detail = false,
}: {
  detail?: boolean;
  provider: NonNullable<AgentQuotaResponse["providers"]>["stepfun"];
}) {
  const { t } = useT("layout");
  const locale = useLocale();
  const number = new Intl.NumberFormat(locale, { maximumFractionDigits: 8 });
  const usage = provider?.usage;
  const currency = usage?.cost_currency ? ` ${usage.cost_currency}` : "";
  const allowance = costAllowance(usage);
  const stale = !!(provider?.stale || provider?.error);
  const amount = allowance && `${number.format(allowance.used)} / ${number.format(allowance.total)}${currency}`;
  const unavailable = provider?.error
    ? t(($) => $.agent_status.quota_unavailable)
    : t(($) => $.agent_status.quota_unknown);
  const low = allowance !== null && quotaConsumption(allowance.remaining).level !== "ok";
  if (!detail && !stale && !low) return null;

  const details = [];
  if (usage?.period_key) {
    const period = usage.period_key === "total" ? t(($) => $.agent_status.quota_period_total) : usage.period_key;
    details.push(t(($) => $.agent_status.quota_period, { period }));
  }
  if (usage?.total_calls !== undefined || usage?.success_calls !== undefined || usage?.failed_calls !== undefined) {
    details.push(t(($) => $.agent_status.quota_calls, {
      total: usage.total_calls === undefined ? "—" : number.format(usage.total_calls),
      success: usage.success_calls === undefined ? "—" : number.format(usage.success_calls),
      failed: usage.failed_calls === undefined ? "—" : number.format(usage.failed_calls),
    }));
  }
  if (amount) details.push(amount);

  return (
    <span
      className={cn(
        "max-w-full flex-wrap items-center gap-1 tabular-nums [overflow-wrap:anywhere]",
        detail ? "inline-flex px-1 text-caption" : "inline-flex",
      )}
      data-testid={detail ? "stepfun-quota-detail" : "stepfun-quota-chip"}
      title={details.join(" · ") || undefined}
    >
      <span className="font-medium">{QUOTA_PROVIDER_LABELS.stepfun}</span>
      {allowance && (detail || low) && (
        <>
          <QuotaMeter name={QUOTA_PROVIDER_LABELS.stepfun} remaining={allowance.remaining} compact={!detail} muted={stale} />
          {detail && <span className="text-muted-foreground">{amount}</span>}
        </>
      )}
      {!allowance && (usage?.unlimited ? t(($) => $.agent_status.quota_unlimited) : unavailable)}
      {stale && usage && t(($) => $.agent_status.quota_stale)}
    </span>
  );
}

type AntigravityProvider = NonNullable<AgentQuotaResponse["providers"]>["antigravity"];

// Antigravity (DEMO1-2865): one entry per model group, each with its own
// five-hour and weekly windows. A missing reading or reset time is shown as
// missing, never filled in.
function AntigravityQuotaChip({ provider }: { provider: AntigravityProvider }) {
  const { t } = useT("layout");
  const locale = useLocale();
  const dateFormat = new Intl.DateTimeFormat(locale, { dateStyle: "medium", timeStyle: "short" });
  const groups = buildAntigravityRows(provider);
  const stale = !!(provider?.stale || (provider?.error && !provider.incomplete));

  const details: string[] = [];
  for (const g of groups) {
    if (g.stale) details.push(`${g.label}: ${t(($) => $.agent_status.quota_group_stale)}`);
    for (const w of g.windows) {
      const usage = w.missing
        ? t(($) => $.agent_status.quota_not_reported)
        : w.remaining === null
          ? t(($) => $.agent_status.quota_unknown)
          : t(($) => $.agent_status.quota_used, { percent: quotaConsumption(w.remaining).percent });
      const reset = w.resetsAt === null
        ? t(($) => $.agent_status.quota_no_reset)
        : t(($) => $.agent_status.quota_resets_at, { date: dateFormat.format(w.resetsAt) });
      details.push(`${g.label} ${w.label}: ${usage} · ${reset}`);
    }
  }
  if (stale) details.push(t(($) => $.agent_status.quota_stale));

  const healthy = (group: AntigravityGroupRow) =>
    !group.stale && group.windows.length > 0 && group.windows.every((w) => w.level === "ok");
  const attentionGroups = groups.filter((group) => !healthy(group));
  if (attentionGroups.length === 0 && !stale && !provider?.incomplete && !provider?.error) return null;
  return (
    <span
      className="order-1 inline-flex max-w-full flex-wrap items-center gap-1 tabular-nums [overflow-wrap:anywhere] @3xl:order-none"
      data-testid="antigravity-quota-chip"
      data-stale={stale || undefined}
      title={details.join("\n") || undefined}
    >
      <span className="font-medium">{QUOTA_PROVIDER_LABELS.antigravity}</span>
      {groups.length === 0
        ? provider?.error
          ? t(($) => $.agent_status.quota_unavailable)
          : t(($) => $.agent_status.quota_no_windows)
        : attentionGroups.map((g) => (
            <span
              key={g.key}
              className="inline-flex max-w-full flex-wrap items-center gap-1"
              data-testid="antigravity-quota-group"
              data-stale={g.stale || undefined}
            >
              <span className="text-muted-foreground">{g.label}</span>
              {g.tightest && g.tightest.remaining !== null && g.tightest.level !== "ok" && (
                <>
                  <span>{g.tightest.label}</span>
                  <QuotaMeter name={`${g.label} ${g.tightest.label}`} remaining={g.tightest.remaining}
                    compact muted={stale || g.stale} />
                </>
              )}
              {g.windows.filter(w => w.remaining === null).map(w => (
                <span key={w.key} data-missing={w.missing || undefined}>{w.label} {w.missing ? "?" : "—"}</span>
              ))}
              {g.stale && !stale && t(($) => $.agent_status.quota_stale)}
            </span>
          ))}
      {stale && <span className="text-muted-foreground">({t(($) => $.agent_status.quota_stale)})</span>}
    </span>
  );
}

function AntigravityQuotaSection({ provider, now }: { provider: AntigravityProvider; now: number }) {
  const { t } = useT("layout");
  const locale = useLocale();
  const dateFormat = new Intl.DateTimeFormat(locale, { dateStyle: "medium", timeStyle: "short" });
  const groups = buildAntigravityRows(provider);
  const fetchedAt = provider?.fetched_at ? Date.parse(provider.fetched_at) : NaN;
  return (
    <StatusSection title={QUOTA_PROVIDER_LABELS.antigravity}>
      <div className="flex flex-col gap-2 px-1" data-testid="antigravity-quota-section">
        {groups.length === 0 ? (
          <p className="text-caption text-muted-foreground">{t(($) => $.agent_status.quota_no_windows)}</p>
        ) : (
          groups.map((g) => (
            <div key={g.key} className="flex flex-col gap-1" data-stale={g.stale || undefined}>
              <span className="text-caption font-medium">
                {g.name}
                {g.stale && (
                  <span className="font-normal text-muted-foreground">
                    {" · "}
                    {[
                      t(($) => $.agent_status.quota_group_stale),
                      g.readAt === null
                        ? null
                        : t(($) => $.agent_status.quota_read_ago, { duration: formatCompactDuration(Math.max(0, now - g.readAt)) }),
                    ].filter(Boolean).join(" · ")}
                  </span>
                )}
              </span>
              {g.windows.map((w) => (
                <div
                  key={w.key}
                  className="grid grid-cols-[minmax(0,6.5rem)_minmax(0,1fr)] items-center gap-x-2 text-caption"
                >
                  <span className="truncate text-muted-foreground" title={w.name}>{w.name}</span>
                  {w.remaining === null
                    ? <span className="text-muted-foreground">{w.missing
                      ? t(($) => $.agent_status.quota_not_reported)
                      : t(($) => $.agent_status.quota_unknown)}</span>
                    : <QuotaMeter name={`${g.label} ${w.label}`} remaining={w.remaining} muted={g.stale || provider?.stale} />}
                  <p className="col-span-full pb-0.5 text-micro text-muted-foreground">
                    {w.resetsAt === null
                      ? t(($) => $.agent_status.quota_no_reset)
                      : t(($) => $.agent_status.quota_resets_at, { date: dateFormat.format(w.resetsAt) })}
                  </p>
                </div>
              ))}
            </div>
          ))
        )}
        <p className="text-micro text-muted-foreground">
          {[
            Number.isFinite(fetchedAt)
              ? t(($) => $.agent_status.quota_read_ago, { duration: formatCompactDuration(Math.max(0, now - fetchedAt)) })
              : t(($) => $.agent_status.quota_not_read),
            provider?.stale === true ? t(($) => $.agent_status.quota_stale) : null,
            provider?.error && !provider.incomplete ? t(($) => $.agent_status.quota_unavailable) : null,
          ].filter(Boolean).join(" · ")}
        </p>
      </div>
    </StatusSection>
  );
}

function StatusSection({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <section className="flex flex-col gap-1">
      <h3 className="px-1 text-micro font-medium uppercase tracking-wide text-muted-foreground">
        {title}
      </h3>
      <div className="flex flex-col">{children}</div>
    </section>
  );
}

function Empty({ children }: { children: React.ReactNode }) {
  return <p className="px-1 py-1 text-caption text-muted-foreground">{children}</p>;
}

function AgentCell({ agentId }: { agentId: string }) {
  const { getActorName, getActorInitials, getActorAvatarUrl } = useActorName();
  return (
    <span className="inline-flex w-28 shrink-0 items-center gap-1.5">
      <ActorAvatar
        name={getActorName("agent", agentId)}
        initials={getActorInitials("agent", agentId)}
        avatarUrl={getActorAvatarUrl("agent", agentId) ?? undefined}
        isAgent
        size="xs"
      />
      <span className="truncate font-medium">{getActorName("agent", agentId)}</span>
    </span>
  );
}

/** What the task is working on: the linked issue, or its source kind. */
function TaskSubject({ task, onNavigate }: { task: AgentTask; onNavigate: () => void }) {
  const { t } = useT("layout");
  const wsId = useWorkspaceId();
  const paths = useWorkspacePaths();
  const { data: issue } = useQuery({
    ...issueDetailOptions(wsId, task.issue_id),
    enabled: !!task.issue_id,
    staleTime: 60_000,
  });

  if (task.issue_id) {
    return (
      <AppLink
        href={paths.issueDetail(task.issue_id)}
        onClick={onNavigate}
        className="min-w-0 flex-1 truncate hover:underline"
        title={issue ? `${issue.identifier} ${issue.title}` : undefined}
      >
        {issue ? (
          <>
            <span className="text-muted-foreground">{issue.identifier}</span> {issue.title}
          </>
        ) : (
          <span className="text-muted-foreground">{t(($) => $.agent_status.issue_loading)}</span>
        )}
      </AppLink>
    );
  }

  const label =
    task.kind === "chat" || task.chat_session_id
      ? t(($) => $.agent_status.kind_chat)
      : task.kind === "autopilot" || task.autopilot_run_id
        ? t(($) => $.agent_status.kind_autopilot)
        : t(($) => $.agent_status.kind_task);
  return (
    <span className="min-w-0 flex-1 truncate text-muted-foreground" title={task.trigger_summary}>
      {label}
      {task.trigger_summary ? ` · ${task.trigger_summary}` : ""}
    </span>
  );
}

function ActiveRow({ row, onNavigate }: { row: ActiveTaskRow; onNavigate: () => void }) {
  const { t } = useT("layout");
  const phaseLabel = {
    running: t(($) => $.agent_status.phase_running),
    queued: t(($) => $.agent_status.phase_queued),
    waiting: t(($) => $.agent_status.phase_waiting),
    deferred: t(($) => $.agent_status.phase_deferred),
  }[row.phase];
  return (
    <div className="flex items-center gap-2 rounded-md px-1 py-1 text-caption hover:bg-surface-hover">
      <span className={cn("size-2 shrink-0 rounded-full", PHASE_DOT[row.phase])} aria-hidden />
      <AgentCell agentId={row.task.agent_id} />
      <TaskSubject task={row.task} onNavigate={onNavigate} />
      <span className="shrink-0 tabular-nums text-muted-foreground" title={phaseLabel}>
        {row.phase === "running" ? formatCompactDuration(row.elapsedMs) : phaseLabel}
      </span>
    </div>
  );
}

function RecentRow({ row, onNavigate }: { row: RecentTaskRow; onNavigate: () => void }) {
  const { t } = useT("layout");
  const statusLabel =
    row.task.status === "failed"
      ? t(($) => $.agent_status.status_failed)
      : row.task.status === "cancelled"
        ? t(($) => $.agent_status.status_cancelled)
        : t(($) => $.agent_status.status_completed);
  return (
    <div className="flex items-center gap-2 rounded-md px-1 py-1 text-caption hover:bg-surface-hover">
      <span
        className={cn("size-2 shrink-0 rounded-full", TERMINAL_DOT[row.task.status] ?? "bg-muted-foreground/50")}
        aria-label={statusLabel}
      />
      <AgentCell agentId={row.task.agent_id} />
      <TaskSubject task={row.task} onNavigate={onNavigate} />
      <span className="shrink-0 tabular-nums text-muted-foreground" title={statusLabel}>
        {t(($) => $.agent_status.ago, { duration: formatCompactDuration(row.agoMs) })}
      </span>
    </div>
  );
}

function OfflineSection({ agentIds, onNavigate }: { agentIds: string[]; onNavigate: () => void }) {
  const { t } = useT("layout");
  const paths = useWorkspacePaths();
  const { getActorName } = useActorName();
  return (
    <StatusSection title={t(($) => $.agent_status.section_offline, { count: agentIds.length })}>
      <p className="px-1 text-caption text-muted-foreground">
        {agentIds.map((id, i) => (
          <span key={id}>
            {i > 0 && ", "}
            <AppLink href={paths.agentDetail(id)} onClick={onNavigate} className="hover:underline">
              {getActorName("agent", id)}
            </AppLink>
          </span>
        ))}
      </p>
    </StatusSection>
  );
}

function QuotaSection({
  rows,
  error,
  fetchedAgoMs,
}: {
  rows: QuotaAccountRow[];
  error?: string;
  fetchedAgoMs: number | null;
}) {
  const { t } = useT("layout");
  const locale = useLocale();
  const expiryFormat = new Intl.DateTimeFormat(locale, { dateStyle: "medium", timeStyle: "short" });
  const numberFormat = new Intl.NumberFormat(locale);
  const costFormat = new Intl.NumberFormat(locale, {
    style: "currency",
    currency: "USD",
    maximumSignificantDigits: 4,
  });
  return (
    <StatusSection title={t(($) => $.agent_status.section_quota)}>
      <div className="flex flex-col gap-2 px-1" data-testid="agent-quota-section">
        {rows.map((row) => (
          <div key={row.key} className="flex flex-col gap-1">
            <div className="flex min-w-0 items-baseline gap-1.5 text-caption">
              <span className="truncate font-medium">{providerLabel(row)}</span>
              {row.plan && row.plan !== providerLabel(row) && (
                <span className="truncate text-muted-foreground">{row.plan}</span>
              )}
              {row.last && (
                <span
                  className="ml-auto shrink-0 text-micro text-muted-foreground"
                  title={t(($) => $.agent_status.quota_last_served_hint)}
                  data-testid="agent-quota-last"
                >
                  {t(($) => $.agent_status.quota_last_served)}
                </span>
              )}
            </div>
            {row.resets && (
              <p className="text-caption text-muted-foreground">
                {t(($) => $.agent_status.quota_reset_credits, { count: row.resets.count })}
                {row.resets.count > 0 && row.resets.nextExpiry !== null && (
                  <> · {t(($) => $.agent_status.quota_credit_expiry, {
                    date: expiryFormat.format(row.resets.nextExpiry),
                  })}</>
                )}
              </p>
            )}
            {row.error ? (
              <p className="text-caption text-muted-foreground">{t(($) => $.agent_status.quota_unavailable)}</p>
            ) : row.windows.length === 0 ? (
              <p className="text-caption text-muted-foreground">{t(($) => $.agent_status.quota_no_windows)}</p>
            ) : (
              row.windows.map((w, wi) => (
                <div
                  key={`${wi}:${w.name}`}
                  className="grid grid-cols-[minmax(0,6.5rem)_minmax(0,1fr)] items-center gap-x-2 text-caption"
                  // Aside windows never stop the account: shown muted, not graded.
                  title={w.aside ? t(($) => $.agent_status.quota_aside_hint) : undefined}
                  data-aside={w.aside || undefined}
                >
                  <span className="truncate text-muted-foreground" title={w.name}>{w.name}</span>
                  {w.unknown || w.unlimited
                    ? <span className="text-muted-foreground">{w.unlimited
                      ? t(($) => $.agent_status.quota_unlimited)
                      : t(($) => $.agent_status.quota_unknown)}</span>
                    : <QuotaMeter name={`${providerLabel(row)} ${w.name}`} remaining={w.remaining} muted={w.aside || !!error} />}
                  {!w.unknown && !w.unlimited && w.resetsInMs !== null && (
                    <p className="col-span-full text-micro text-muted-foreground">
                      {t(($) => $.agent_status.quota_resets_in, { duration: formatCompactDuration(w.resetsInMs) })}
                    </p>
                  )}
                  {w.routed && (
                    <p className="col-span-full pb-0.5 text-micro tabular-nums text-muted-foreground">
                      {t(($) => $.agent_status.quota_routed, {
                        calls: numberFormat.format(w.routed.calls),
                        tokens: numberFormat.format(w.routed.tokens),
                        cost: costFormat.format(w.routed.cost),
                      })}
                      {typeof w.routed.base_cost === "number" &&
                        w.routed.base_cost > 0 &&
                        Math.abs(w.routed.base_cost - w.routed.cost) >= 0.005 && (
                          <> ({t(($) => $.agent_status.quota_routed_base, {
                            cost: costFormat.format(w.routed.base_cost),
                          })})</>
                        )}
                    </p>
                  )}
                </div>
              ))
            )}
          </div>
        ))}
        <p className="text-micro text-muted-foreground">
          {error
            ? rows.some(row => row.tightest) ? t(($) => $.agent_status.quota_stale) : t(($) => $.agent_status.quota_unavailable)
            : fetchedAgoMs !== null
              ? t(($) => $.agent_status.quota_read_ago, { duration: formatCompactDuration(fetchedAgoMs) })
              : null}
        </p>
      </div>
    </StatusSection>
  );
}
