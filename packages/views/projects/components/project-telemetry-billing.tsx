"use client";

import { useQuery } from "@tanstack/react-query";
import type { ProjectTelemetryBilling as Billing } from "@multica/core/api/project-telemetry-billing-schema";
import { projectTelemetryBillingOptions } from "@multica/core/projects/telemetry-billing";
import { Button } from "@multica/ui/components/ui/button";
import { Dialog, DialogContent, DialogHeader, DialogTitle, DialogTrigger } from "@multica/ui/components/ui/dialog";
import { Table, TableBody, TableCell, TableFooter, TableHead, TableHeader, TableRow } from "@multica/ui/components/ui/table";
import { useLocale, useT } from "../../i18n";

interface ProjectTelemetryProps {
  wsId: string;
  projectId: string;
}

type Usage = Billing["total"];
type Branch = Billing["branches"][number];
type T = ReturnType<typeof useT<"projects">>["t"];

function ratio(numerator: number, denominator: number): number | null {
  return denominator ? numerator / denominator : null;
}

function totalTokens(tokens: Usage["tokens"]): number {
  return tokens.input_tokens + tokens.cached_input_tokens + tokens.output_tokens;
}

function useBillingFormats() {
  const locale = useLocale();
  const { t } = useT("projects");
  const number = new Intl.NumberFormat(locale).format;
  const percentage = new Intl.NumberFormat(locale, { style: "percent", maximumFractionDigits: 1 }).format;
  const unavailable = t(($) => $.telemetry_billing.unavailable);
  return {
    number,
    rate: (value: number | null | undefined) => value == null ? unavailable : percentage(value),
  };
}

export function ProjectTelemetryHealth({ wsId, projectId }: ProjectTelemetryProps) {
  const { t } = useT("projects");
  const { number, rate } = useBillingFormats();
  const { data, isError } = useQuery(projectTelemetryBillingOptions(wsId, projectId));
  const health = data?.health;
  const unavailable = t(($) => $.telemetry_billing.unavailable);
  const bySource = data?.total.by_source;
  const hasEstimate = bySource?.apportioned || bySource?.unattributed;
  const entries = [
    { key: "slots", label: t(($) => $.telemetry_billing.slots), value: health ? number(health.occupied_slots) : unavailable },
    { key: "tokens", label: t(($) => $.telemetry_billing.tokens_24h), value: health ? number(health.tokens_24h) : unavailable },
    { key: "wait", label: t(($) => $.telemetry_billing.key_wait), value: rate(health?.queue_key_share) },
    { key: "cache", label: t(($) => $.telemetry_billing.cache_rate), value: rate(health?.prefix_cache_hit_rate) },
  ];
  return (
    <div className="min-w-0 max-w-full space-y-1">
      {/* One scrollable row on phones so the chips do not push the page down. */}
      <dl aria-label={t(($) => $.telemetry_billing.health)}
        className="flex gap-1.5 overflow-x-auto [scrollbar-width:none] md:flex-wrap md:overflow-visible">
        {entries.map(({ key, label, value }) => (
          <div key={key} className="inline-flex shrink-0 items-baseline gap-1.5 whitespace-nowrap rounded-full border bg-background px-2.5 py-1 text-caption">
            <dt className="text-muted-foreground">{label}</dt>
            <dd className="font-medium tabular-nums">
              {value}
              {key === "tokens" && hasEstimate && (
                <span className="ms-1 font-normal text-muted-foreground">
                  {t(($) => $.telemetry_billing.includes_estimates)}
                </span>
              )}
            </dd>
          </div>
        ))}
      </dl>
      {isError && !data && <p role="status" className="text-caption text-muted-foreground">{t(($) => $.telemetry_billing.error)}</p>}
    </div>
  );
}

function sourceLabel(t: T, source: string): string {
  switch (source) {
    case "provider": return t(($) => $.telemetry_billing.request_source);
    case "provider_turn": return t(($) => $.telemetry_billing.turn_source);
    case "apportioned": return t(($) => $.telemetry_billing.run_source);
    default: return t(($) => $.telemetry_billing.unknown_source);
  }
}

function branchStatus(t: T, status: string): string {
  switch (status) {
    case "pending":
    case "running":
    case "proved":
    case "refuted":
    case "pruned":
    case "stale":
      return t(($) => $.tree.status[status]);
    default:
      return status;
  }
}

function BillingUsageCells({ usage, direct }: { usage: Usage; direct?: Usage }) {
  const { t } = useT("projects");
  const { number, rate } = useBillingFormats();
  const { tokens } = usage;
  const sourceCounts = Object.entries(usage.by_source);
  return (
    <>
      <TableCell className="text-end tabular-nums">
        <div className="font-medium">{number(totalTokens(tokens))}</div>
        {direct && (
          <div className="text-caption text-muted-foreground">
            {t(($) => $.telemetry_billing.direct_tokens, { tokens: number(totalTokens(direct.tokens)) })}
          </div>
        )}
        {sourceCounts.map(([source, counts]) => (
          <div key={source} className="text-caption text-muted-foreground">
            {sourceLabel(t, source)} · {number(totalTokens(counts))}
          </div>
        ))}
      </TableCell>
      <TableCell className="text-end tabular-nums">
        {rate(ratio(tokens.cached_input_tokens, tokens.inference_tokens))}
        {tokens.inference_tokens > 0 && (
          <div className="text-caption text-muted-foreground">
            {number(tokens.cached_input_tokens)} / {number(tokens.inference_tokens)}
          </div>
        )}
      </TableCell>
      <TableCell className="text-end tabular-nums">{rate(ratio(usage.effective_ms, usage.wall_ms))}</TableCell>
      <TableCell className="text-end tabular-nums">{rate(ratio(usage.queue_key_ms, usage.wall_ms))}</TableCell>
    </>
  );
}

function PruningCell({ pruning }: { pruning: Branch["pruning"] }) {
  const { t } = useT("projects");
  const { number } = useBillingFormats();
  return (
    <TableCell className="text-end tabular-nums">
      {pruning.released_slots > 0 ? (
        <>
          <div>{t(($) => $.telemetry_billing.released_slots, { slots: number(pruning.released_slots) })}</div>
          {pruning.estimated_saved_tokens !== null && (
            <div>{t(($) => $.telemetry_billing.saved_tokens, { tokens: number(pruning.estimated_saved_tokens) })}</div>
          )}
        </>
      ) : t(($) => $.telemetry_billing.unavailable)}
    </TableCell>
  );
}

export function ProjectTelemetryBillingDialog(props: ProjectTelemetryProps) {
  const { t } = useT("projects");
  return (
    <Dialog>
      <DialogTrigger render={<Button variant="outline" size="sm" />}>
        {t(($) => $.telemetry_billing.details)}
      </DialogTrigger>
      <DialogContent className="max-h-[calc(100dvh-2rem)] min-w-0 overflow-y-auto sm:max-w-3xl">
        <DialogHeader>
          <DialogTitle>{t(($) => $.telemetry_billing.details)}</DialogTitle>
        </DialogHeader>
        <ProjectTelemetryBilling {...props} showBranches={false} />
      </DialogContent>
    </Dialog>
  );
}

export function ProjectTelemetryBilling({ wsId, projectId, showBranches = true }: ProjectTelemetryProps & { showBranches?: boolean }) {
  const { t } = useT("projects");
  const { number } = useBillingFormats();
  const { data, isPending, refetch } = useQuery(projectTelemetryBillingOptions(wsId, projectId));

  if (isPending) return <p role="status" className="p-4 text-muted-foreground">{t(($) => $.telemetry_billing.loading)}</p>;
  if (!data) return (
    <div className="space-y-2 p-4">
      <p role="alert">{t(($) => $.telemetry_billing.error)}</p>
      <Button variant="outline" size="sm" onClick={() => void refetch()}>{t(($) => $.tree.retry)}</Button>
    </div>
  );
  const unlinked = data.unlinked.wall_ms > 0 || Object.keys(data.unlinked.by_source).length > 0;
  const labelColumns = showBranches ? 3 : 1;
  return (
    <section className="min-w-0 space-y-2">
      <Table className="[&_td]:align-top">
        <caption className="pb-2 text-start text-caption text-muted-foreground">
          {t(($) => $.telemetry_billing.caption)}
        </caption>
        <TableHeader>
          <TableRow>
            <TableHead scope="col">{showBranches ? t(($) => $.telemetry_billing.branch) : t(($) => $.telemetry_billing.usage)}</TableHead>
            {showBranches && <>
              <TableHead scope="col">{t(($) => $.tree.inspector.status)}</TableHead>
              <TableHead scope="col" className="text-end">{t(($) => $.telemetry_billing.descendants)}</TableHead>
            </>}
            <TableHead scope="col" className="text-end">{showBranches ? t(($) => $.telemetry_billing.subtree_tokens) : t(($) => $.telemetry_billing.tokens)}</TableHead>
            <TableHead scope="col" className="text-end">{t(($) => $.telemetry_billing.cache_rate)}</TableHead>
            <TableHead scope="col" className="text-end">{t(($) => $.telemetry_billing.effective_share)}</TableHead>
            <TableHead scope="col" className="text-end">{t(($) => $.telemetry_billing.key_wait)}</TableHead>
            {showBranches && <TableHead scope="col" className="text-end">{t(($) => $.telemetry_billing.pruning)}</TableHead>}
          </TableRow>
        </TableHeader>
        <TableBody>
          {showBranches && data.branches.map((branch) => (
            <TableRow key={branch.node_id}>
              <th scope="row" className="p-2 text-start align-top">
                <div className="min-w-40 max-w-80 [overflow-wrap:anywhere]" style={{ paddingInlineStart: `${Math.min(branch.depth, 8) * 0.875}rem` }}>
                  <div className="font-medium">{branch.title}</div>
                  <code className="select-text text-caption font-normal text-muted-foreground">{branch.node_id}</code>
                  {branch.high_spend_no_progress && (
                    <div className="text-caption text-destructive">{t(($) => $.telemetry_billing.high_spend)}</div>
                  )}
                  {branch.abnormal_key_wait && (
                    <div className="text-caption text-destructive">{t(($) => $.telemetry_billing.abnormal_wait)}</div>
                  )}
                </div>
              </th>
              <TableCell>{branchStatus(t, branch.status)}</TableCell>
              <TableCell className="text-end tabular-nums">{number(branch.descendant_count)}</TableCell>
              <BillingUsageCells usage={branch.subtree} direct={branch.descendant_count ? branch.direct : undefined} />
              <PruningCell pruning={branch.pruning} />
            </TableRow>
          ))}
          {(!showBranches || unlinked) && (
            <TableRow>
              <th scope="row" colSpan={labelColumns} className="p-2 text-start align-top">
                {showBranches ? t(($) => $.telemetry_billing.unlinked) : t(($) => $.telemetry_billing.ordinary_runs)}
              </th>
              <BillingUsageCells usage={data.unlinked} />
              {showBranches && <TableCell />}
            </TableRow>
          )}
          {showBranches && !unlinked && data.branches.length === 0 && (
            <TableRow><TableCell colSpan={8}>{t(($) => $.telemetry_billing.empty)}</TableCell></TableRow>
          )}
        </TableBody>
        <TableFooter>
          <TableRow>
            <th scope="row" colSpan={labelColumns} className="p-2 text-start align-top">{t(($) => $.telemetry_billing.project_total)}</th>
            <BillingUsageCells usage={data.total} />
            {showBranches && <TableCell />}
          </TableRow>
        </TableFooter>
      </Table>
    </section>
  );
}
