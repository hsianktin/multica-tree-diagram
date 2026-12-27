import { ArrowUpRight, BellOff, ChevronDown } from "lucide-react";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { AppLink } from "../navigation";
import type { ProjectWork } from "./model";
import { Fold } from "./motion";
import { columns, useLabels } from "./timeline";

type Shared = {
  projects: ProjectWork[];
  hidden: (p: ProjectWork) => boolean;
  ago: (time: number) => string;
};

// Same columns as a timeline row. The track holds the gap since the last recorded progress.
export function StaleProjects({ projects, hidden, ago, hide }: Shared & { hide: (p: ProjectWork) => void }) {
  const paths = useWorkspacePaths();
  const label = useLabels();
  const { t } = useT("workspace");
  return (
    <Fold open={projects.some((p) => !hidden(p))}>
      <section className="pt-8" aria-label={t(($) => $.home.stale)}>
        <div className="flex flex-wrap items-baseline gap-x-3 pb-1 pl-2">
          <h2 className="font-semibold">{t(($) => $.home.stale)}</h2>
          <p className="text-caption text-muted-foreground">{t(($) => $.home.staleHint)}</p>
        </div>
        <ul>
          {projects.map((p) => {
            const last = p.last_progress;
            if (!last) return null;
            return (
              <li key={p.id} data-stale-id={p.id}>
                <Fold open={!hidden(p)}>
                  <div className={cn(columns, "rounded-lg py-1 pl-2 transition-colors hover:bg-muted/50 focus-within:bg-muted/50")}>
                    <AppLink
                      data-home-focus={"stale:" + p.id}
                      href={
                        last.kind === "node"
                          ? paths.projectDetail(p.id) + "?view=chat&node=" + encodeURIComponent(last.id)
                          : paths.issueDetail(last.identifier || last.id)
                      }
                      className="flex min-h-11 min-w-0 flex-col justify-center rounded pr-2 pl-7"
                    >
                      <span className="truncate font-medium" title={p.title}>
                        {p.title}
                      </span>
                      <span className="truncate text-caption text-muted-foreground" title={last.title}>
                        {[last.identifier, last.title, label(last.status)].filter(Boolean).join(" · ")}
                      </span>
                    </AppLink>
                    <div className="col-span-2 row-start-2 mx-3 flex h-7 items-center gap-3 pl-4 text-caption text-muted-foreground @min-[690px]:col-span-1 @min-[690px]:row-start-auto @min-[690px]:h-9 @min-[690px]:pl-0">
                      <span className="hidden flex-1 border-t border-dashed @min-[690px]:block" />
                      <time dateTime={last.at}>
                        {t(($) => $.home.lastProgress, { when: ago(Date.parse(last.at)) })}
                      </time>
                      <span className="flex-1 border-t border-dashed" />
                    </div>
                    <span className="hidden text-right text-caption text-muted-foreground @min-[690px]:block">
                      {p.mode === "research"
                        ? t(($) => $.home.openNodes, { n: p.open })
                        : t(($) => $.home.openTasks, { n: p.open })}
                    </span>
                    <Button
                      variant="ghost"
                      size="icon"
                      className="size-10 text-muted-foreground"
                      aria-label={t(($) => $.home.hide) + " · " + p.title}
                      title={t(($) => $.home.hide)}
                      onClick={() => hide(p)}
                    >
                      <BellOff className="size-4" />
                    </Button>
                  </div>
                </Fold>
              </li>
            );
          })}
        </ul>
      </section>
    </Fold>
  );
}

// Absence from the window is all the page knows here, so that is all it says.
export function QuietProjects({
  projects,
  hidden,
  ago,
  open,
  toggle,
  show,
}: Shared & { open: boolean; toggle: (anchor: HTMLElement) => void; show: (p: ProjectWork) => void }) {
  const paths = useWorkspacePaths();
  const { t } = useT("workspace");
  if (!projects.length) return null;
  return (
    <section className="pt-6">
      <button
        type="button"
        data-home-rest
        aria-expanded={open}
        className="flex min-h-10 w-full items-center gap-2 rounded text-left text-caption text-muted-foreground hover:bg-muted/50"
        onClick={(e) => toggle(e.currentTarget)}
      >
        <ChevronDown className={cn("size-4 shrink-0 motion-safe:transition-transform", !open && "-rotate-90")} />
        <span className="font-medium text-foreground">{t(($) => $.home.rest, { n: projects.length })}</span>
        <span className="truncate">{t(($) => $.home.restHint)}</span>
      </button>
      <Fold open={open}>
        <ul className="pl-6">
          {projects.map((p) => (
            <li key={p.id} className="flex items-center gap-2">
              <AppLink
                data-home-focus={"rest:" + p.id}
                href={paths.projectDetail(p.id)}
                className="flex min-h-10 min-w-0 flex-1 items-center gap-3 rounded px-2 hover:bg-muted/50"
              >
                <span className="truncate">{p.title}</span>
                <span className="shrink-0 text-caption tabular-nums text-muted-foreground">
                  {p.completed}/{p.total} {p.mode === "research" ? t(($) => $.home.nodes) : t(($) => $.home.tasks)}
                </span>
                {p.rows.some((row) => row.needs_me) && (
                  <span className="shrink-0 text-caption">
                    {t(($) => $.home.stillMine, { n: p.rows.filter((row) => row.needs_me).length })}
                  </span>
                )}
                <span className="ml-auto flex shrink-0 items-center gap-2 text-caption text-muted-foreground">
                  {Number.isFinite(p.pulse.last) && ago(p.pulse.last)}
                  <ArrowUpRight className="size-4" />
                </span>
              </AppLink>
              {hidden(p) && (
                <Button variant="ghost" size="sm" onClick={() => show(p)}>
                  {t(($) => $.home.show)}
                </Button>
              )}
            </li>
          ))}
        </ul>
      </Fold>
    </section>
  );
}
