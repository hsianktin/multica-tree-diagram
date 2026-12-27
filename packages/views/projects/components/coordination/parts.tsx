"use client";

import { useMemo } from "react";
import { Bot, FolderKanban, UserRound } from "lucide-react";
import { cn } from "@multica/ui/lib/utils";
import {
  coordinationGroup,
  type CoordinationActor,
  type CoordinationConversation,
  type CoordinationExchange,
  type CoordinationState,
} from "@multica/core/projects/coordination";
import { useDuration } from "../../../home/timeline";
import { useLocale, useT } from "../../../i18n";
import { InlineMathText } from "../../../issues/components/inline-math-text";
import { StatusIcon } from "../../../issues/components/status-icon";
import { plainTitle } from "../project-home-data";

export const EASE = "cubic-bezier(.22,1,.36,1)";
export const reducedMotion = () => typeof window.matchMedia === "function" && window.matchMedia("(prefers-reduced-motion: reduce)").matches;

// Red where something stopped, gray where it waits, blue while it is handled.
// Color never stands alone: every line and row also says its state in words.
const looks = {
  stopped: { text: "text-destructive", stroke: "stroke-destructive", fill: "fill-destructive" },
  waiting: { text: "text-muted-foreground", stroke: "stroke-muted-foreground", fill: "fill-muted-foreground" },
  active: { text: "text-info", stroke: "stroke-info", fill: "fill-info" },
  rest: { text: "text-muted-foreground", stroke: "stroke-muted-foreground/55", fill: "fill-muted-foreground/70" },
};
export const lookOf = (e: Pick<CoordinationExchange, "state">) => looks[coordinationGroup(e)];

/** The line ends halfway: a record says it never arrived or nothing followed. */
export const isLost = (e: Pick<CoordinationExchange, "state">) => e.state === "undelivered" || e.state === "no_run";
/** Solid where a record proves it, dashed for an inference or a gap. */
export const dashOf = (e: Pick<CoordinationExchange, "basis">) => (e.basis === "recorded" ? undefined : "5 4");
/** Worst first. */
const severity: CoordinationState[] = ["undelivered", "failed", "cancelled", "no_run", "no_response", "waiting_member", "queued", "working", "settling", "unknown", "answered", "note"];
export const bySeverity = (a: CoordinationExchange, b: CoordinationExchange) => severity.indexOf(a.state) - severity.indexOf(b.state) || a.at - b.at;

export const sinceOf = (e: CoordinationExchange) => e.state_since ?? e.at;

export function useCoordinationText() {
  const { t } = useT("projects");
  const locale = useLocale();
  const duration = useDuration();
  return useMemo(() => {
    const clock = new Intl.DateTimeFormat(locale, { hour: "2-digit", minute: "2-digit", hour12: false });
    const day = new Intl.DateTimeFormat(locale, { month: "numeric", day: "numeric" });
    const title = (c?: CoordinationConversation) =>
      !c ? "" : c.kind === "manager" ? t(($) => $.manager.button) : plainTitle(c.title) || c.identifier || c.id;
    const kind = (e: CoordinationExchange) => {
      switch (e.kind) {
        case "review": case "blocked": case "done": case "run_completed": case "run_failed": case "children_done": case "stalled":
        case "accept": case "request_changes": case "reassign": case "escalate": case "stop":
          return t(($) => $.coordination.kind[e.kind as "review"]);
        default:
          return e.type === "decision" || e.type === "message" || e.type === "dispatch"
            ? t(($) => $.coordination.kind[e.type as "message"])
            : t(($) => $.coordination.kind.request);
      }
    };
    return {
      t,
      duration,
      title,
      kind,
      day: (at: number) => day.format(at),
      clock: (at: number) => clock.format(at),
      stamp: (at: number, now: number) => (day.format(at) === day.format(now) ? "" : `${day.format(at)} `) + clock.format(at),
      state: (e: Pick<CoordinationExchange, "state">) => t(($) => $.coordination.state[e.state]),
      actor: (a: CoordinationActor) =>
        a.type === "system" ? t(($) => $.coordination.system) : a.type === "hidden" ? t(($) => $.coordination.hidden_actor) : a.name || a.id || a.type,
      wait: (k: string) =>
        k === "compute" || k === "local_directory" ? t(($) => $.coordination.wait[k]) : t(($) => $.coordination.wait.scheduled),
    };
  }, [t, locale, duration]);
}

/** Gray on purpose: color belongs to the coordination state here. */
export function Glyph({ conversation, className }: { conversation: CoordinationConversation; className?: string }) {
  const Icon = { manager: Bot, member: UserRound, external: FolderKanban, node: null, issue: null }[conversation.kind];
  if (Icon) return <Icon aria-hidden className={cn("size-4 shrink-0 text-muted-foreground", className)} />;
  if (conversation.kind === "node") {
    return <span aria-hidden className={cn("grid size-4 shrink-0 place-items-center", className)}><span className="size-2.5 rounded-full bg-muted-foreground" /></span>;
  }
  return <StatusIcon status={conversation.status ?? "todo"} className={cn("size-4 shrink-0 opacity-70 grayscale", className)} />;
}

export function ExchangeRow({ exchange, now, conversations, onClick }: {
  exchange: CoordinationExchange;
  now: number;
  conversations: ReadonlyMap<string, CoordinationConversation>;
  onClick: () => void;
}) {
  const text = useCoordinationText();
  const open = coordinationGroup(exchange) !== "rest";
  return (
    <button type="button" data-open-exchange={exchange.id} onClick={onClick}
      className="-mx-2 flex min-h-9 w-[calc(100%+1rem)] items-center gap-3 rounded-lg px-2 py-1.5 text-left transition-colors hover:bg-surface-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-coarse:min-h-11">
      <span className="min-w-0 flex-1 truncate text-body">
        <InlineMathText>{text.title(conversations.get(exchange.from))}</InlineMathText>
        <span className="px-1 text-muted-foreground">→</span>
        <InlineMathText>{text.title(conversations.get(exchange.to))}</InlineMathText>
      </span>
      <span className={cn("shrink-0 whitespace-nowrap text-caption tabular-nums", lookOf(exchange).text)}>
        {text.state(exchange)}{open && ` ${text.duration(now - sinceOf(exchange))}`}
      </span>
    </button>
  );
}
