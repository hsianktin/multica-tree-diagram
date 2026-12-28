import type { ReactNode } from "react";
import { AtSign, ChevronDown, Cpu, Clock3 } from "lucide-react";
import type { ComputeJob } from "@multica/core/compute";
import { useQuery } from "@tanstack/react-query";
import { agentWaitingEventsOptions } from "@multica/core/agents";
import { useWorkspaceId } from "@multica/core/hooks";
import { isResourceWait, ResourceWaitRows, WaitingDataNotice } from "../common/agent-waiting-events";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { formatDuration, useActivityNow } from "../agents/components/agent-activity-hover-content";
import { statusLabel } from "../compute/compute-labels";
import { jobPercent } from "../compute/compute-model";
import { useT } from "../i18n";
import { AppLink } from "../navigation";
import { Fold } from "./motion";
import type { MentionItem, RunningTask } from "./model";

const previewSize = 3;

type Controls = {
  toggles: Set<string>;
  toggle: (id: string, anchor?: HTMLElement) => void;
};

export function LiveActivity({
  runs,
  jobs,
  ...controls
}: Controls & { runs: RunningTask[]; jobs: ComputeJob[] }) {
  const { t } = useT("workspace");
  const { t: runtimes } = useT("runtimes");
  if (!runs.length && !jobs.length) return null;
  return (
    <div className={cn("mb-4 grid items-start gap-3", runs.length > 0 && jobs.length > 0 && "@min-[690px]:grid-cols-2")}>
      {runs.length > 0 && (
        <ActivityPanel id="runs" title={t(($) => $.home.runningTasks)} items={runs} {...controls}>
          {(items) => <RunList runs={items} />}
        </ActivityPanel>
      )}
      {jobs.length > 0 && (
        <ActivityPanel id="jobs" title={runtimes(($) => $.compute.title)} items={jobs} {...controls}>
          {(items) => <JobList jobs={items} />}
        </ActivityPanel>
      )}
    </div>
  );
}

// Everything here waits for the viewer, so a row opens the message that named them.
export function MentionList({ mentions, ago, ...controls }: Controls & { mentions: MentionItem[]; ago: (time: number) => string }) {
  const paths = useWorkspacePaths();
  const { t } = useT("workspace");
  if (!mentions.length) return null;
  return (
    <div className="mb-3">
      <ActivityPanel id="mentions" title={t(($) => $.home.mine)} items={mentions} {...controls}>
        {(items) => (
          <ul>
            {items.map((m) => (
              <ActivityLink
                key={m.id}
                focus={"mention:" + m.id}
                href={paths.issueDetail(m.identifier || m.id) + (m.comment_id ? "#comment-" + encodeURIComponent(m.comment_id) : "")}
                source={t(($) => $.home.mentionedBy, { name: m.author || "—" })}
                project={m.project}
                title={m.title}
                identifier={m.identifier}
              >
                <time dateTime={m.at}>{ago(Date.parse(m.at))}</time>
              </ActivityLink>
            ))}
          </ul>
        )}
      </ActivityPanel>
    </div>
  );
}

export function HomeResourceWaits({ project, ...controls }: Controls & { project?: string }) {
  const wsId = useWorkspaceId();
  const { data, isError } = useQuery(agentWaitingEventsOptions(wsId));
  const { t } = useT("chat");
  const rows = (data?.rows ?? []).filter((row) => isResourceWait(row) && (!project || row.project_id === project));
  const times = rows.flatMap((row) => {
    const at = Date.parse(row.since ?? "");
    return Number.isFinite(at) ? [at] : [];
  });
  const oldest = times.length ? Math.min(...times) : undefined;
  const longest = oldest === undefined ? "" : formatDuration(new Date(oldest).toISOString(), Date.now());
  if (!rows.length && !isError && !data?.partial) return null;
  return (
    <div className="mb-4 space-y-1">
      {rows.length > 0 && (
        <ActivityPanel id="waits" title={t(($) => $.resource_wait.title)} items={rows}
          summary={longest ? t(($) => $.resource_wait.longest, { duration: longest }) : undefined}
          defaultFolded {...controls}>
          {(items) => <ResourceWaitRows rows={items} />}
        </ActivityPanel>
      )}
      <WaitingDataNotice error={isError} partial={data?.partial} />
    </div>
  );
}

function ActivityPanel<T>({
  id,
  title,
  items,
  summary,
  defaultFolded = false,
  children,
  toggles,
  toggle,
}: Controls & {
  id: "mentions" | "runs" | "jobs" | "waits";
  title: string;
  items: T[];
  summary?: string;
  defaultFolded?: boolean;
  children: (items: T[]) => ReactNode;
}) {
  const { t } = useT("workspace");
  const folded = defaultFolded ? !toggles.has(id) : toggles.has(id);
  const more = "more:" + id;
  const all = toggles.has(more);
  return (
    <section aria-label={title} className="@container min-w-0 rounded-lg bg-muted/45 px-2 py-1">
      <button
        type="button"
        className="flex min-h-9 w-full items-center gap-2 rounded px-1 text-caption font-medium hover:bg-muted"
        aria-expanded={!folded}
        onClick={(e) => toggle(id, folded ? undefined : e.currentTarget)}
      >
        {id === "mentions" ? <AtSign className="size-4 text-warning" /> : id === "runs" ? <span className="size-2 rounded-full bg-info" /> : id === "waits" ? <Clock3 className="size-4 text-muted-foreground" /> : <Cpu className="size-4 text-info" />}
        {title}
        <span className="rounded-full bg-background px-1.5 tabular-nums text-muted-foreground">
          {items.length}
        </span>
        {summary && <span className="text-muted-foreground truncate font-normal">{summary}</span>}
        <ChevronDown
          className={cn(
            "ml-auto size-4 text-muted-foreground motion-safe:transition-transform",
            folded && "-rotate-90",
          )}
        />
      </button>
      <Fold open={!folded}>
        {children(items.slice(0, previewSize))}
        {items.length > previewSize && (
          <>
            <Fold open={all}>{children(items.slice(previewSize))}</Fold>
            <Button
              variant="ghost"
              size="sm"
              aria-expanded={all}
              onClick={(e) => toggle(more, all ? e.currentTarget : undefined)}
            >
              {all ? t(($) => $.home.less) : t(($) => $.home.showMore, { n: items.length - previewSize })}
            </Button>
          </>
        )}
      </Fold>
    </section>
  );
}

// Use the same 44px minimum in both layouts so a finished job doesn't shift
// the timeline as the adjacent task rows switch from two lines to one.
function ActivityLink({
  focus,
  href,
  source,
  project,
  title,
  identifier,
  children,
}: {
  focus: string;
  href: string;
  source: string;
  project?: string;
  title: string;
  identifier?: string;
  children: ReactNode;
}) {
  return (
    <li>
      <AppLink
        data-home-focus={focus}
        href={href}
        title={[source, project, identifier, title].filter(Boolean).join(" · ")}
        className="grid min-h-11 grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 rounded-md px-1 py-0.5 hover:bg-muted focus-visible:ring-2 @min-[690px]:grid-cols-[minmax(0,2fr)_minmax(0,3fr)_auto]"
      >
        <span className="flex min-w-0 items-center gap-2 text-caption">
          <span className="max-w-[60%] shrink-0 truncate font-medium text-info">{source}</span>
          <span className="truncate text-muted-foreground">{project}</span>
        </span>
        <span className="col-span-2 row-start-2 flex min-w-0 items-baseline gap-2 @min-[690px]:col-span-1 @min-[690px]:col-start-2 @min-[690px]:row-start-1">
          <span className="truncate">{title}</span>
          {identifier && <span className="max-w-[45%] shrink-0 truncate text-caption text-muted-foreground">{identifier}</span>}
        </span>
        <span className="col-start-2 row-start-1 text-right text-caption tabular-nums text-muted-foreground @min-[690px]:col-start-3 @min-[690px]:min-w-20">
          {children}
        </span>
      </AppLink>
    </li>
  );
}

// Only the visible task rows tick, independently of the timeline and Compute.
function RunList({ runs }: { runs: RunningTask[] }) {
  const paths = useWorkspacePaths();
  const now = useActivityNow();
  const { t } = useT("issues");
  return (
    <ul>
      {runs.map(({ id, agent, project, issue, start }) => (
        <ActivityLink
          key={id}
          focus={"run:" + id}
          href={paths.issueDetail(issue.identifier || issue.id)}
          source={agent || t(($) => $.agent_live.fallback_name)}
          project={project}
          title={issue.title}
          identifier={issue.identifier}
        >
          <time dateTime={start}>{formatDuration(start, now)}</time>
        </ActivityLink>
      ))}
    </ul>
  );
}

function JobList({ jobs }: { jobs: ComputeJob[] }) {
  const paths = useWorkspacePaths();
  const { t } = useT("runtimes");
  return (
    <ul>
      {jobs.map((job) => {
        const percent = job.status === "running" && !job.cancel_pending ? jobPercent(job) : undefined;
        return (
          <ActivityLink
            key={job.id}
            focus={"job:" + job.id}
            href={paths.computeJob(job.id)}
            source={job.hostname || job.owner_agent_name || job.id.slice(0, 8)}
            project={job.project_title}
            title={job.issue_title || job.node_title || job.workload}
            identifier={job.workload && (job.issue_title || job.node_title) ? job.workload : job.id.slice(0, 8)}
          >
            {percent === undefined ? (
              job.cancel_pending ? t(($) => $.compute.cancelling) : statusLabel(t, job.status)
            ) : (
              <span className="flex items-center justify-end gap-2">
                <span className="h-1 w-12 overflow-hidden rounded-full bg-muted-foreground/20">
                  <span className="block h-full rounded-full bg-info" style={{ width: percent + "%" }} />
                </span>
                {percent.toFixed(0)}%
              </span>
            )}
          </ActivityLink>
        );
      })}
    </ul>
  );
}
