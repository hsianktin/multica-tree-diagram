"use client";

import { memo, useState } from "react";
import { ArrowLeft, ArrowRight, MessageSquare, Network, X } from "lucide-react";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { useWorkspacePaths } from "@multica/core/paths";
import {
  coordinationGroup,
  type CoordinationConversation,
  type CoordinationExchange,
  type CoordinationOverview,
  type CoordinationSelection,
  type ProjectCoordination,
} from "@multica/core/projects/coordination";
import { AppLink } from "../../../navigation";
import { InlineMathText } from "../../../issues/components/inline-math-text";
import { ExchangeRow, Glyph, lookOf, sinceOf, useCoordinationText } from "./parts";

type Conversations = ReadonlyMap<string, CoordinationConversation>;

function Heading({ children, aside }: { children: React.ReactNode; aside?: React.ReactNode }) {
  return (
    <div className="mb-1.5 flex items-center justify-between gap-3">
      <h3 className="text-label font-medium text-muted-foreground">{children}</h3>
      {aside !== undefined && <span className="text-caption tabular-nums text-muted-foreground">{aside}</span>}
    </div>
  );
}

const LIST_LIMIT = 12;

function Capped({ rows }: { rows: React.ReactNode[] }) {
  const { t } = useCoordinationText();
  const [open, setOpen] = useState(false);
  if (open || rows.length <= LIST_LIMIT) return rows;
  return (
    <>
      {rows.slice(0, LIST_LIMIT)}
      <button type="button" onClick={() => setOpen(true)} className="min-h-8 text-label text-muted-foreground transition-colors hover:text-foreground pointer-coarse:min-h-10">
        {t(($) => $.home.show_all, { count: rows.length })}
      </button>
    </>
  );
}

/** What the picture shows, in words, so the picture is never the only way in. */
export const Overview = memo(function Overview({ data, overview, conversations, onSelect }: {
  data: ProjectCoordination;
  overview: CoordinationOverview;
  conversations: Conversations;
  onSelect: (s: CoordinationSelection) => void;
}) {
  const text = useCoordinationText();
  const { t } = text;
  const { stopped, waiting, waits, complete } = overview;
  const row = (e: CoordinationExchange) => (
    <ExchangeRow key={e.id} exchange={e} now={data.as_of} conversations={conversations} onClick={() => onSelect({ exchange: e.id })} />
  );
  return (
    <div className="space-y-6" data-coordination-overview>
      <section>
        <Heading aside={stopped.length || undefined}>{t(($) => $.coordination.where)}</Heading>
        <Capped rows={stopped.map(row)} />
        {!stopped.length && complete && <p className="text-body text-muted-foreground">{t(($) => $.coordination.none)}</p>}
        {!complete && <p role="status" className="mt-1 text-caption text-muted-foreground">{t(($) => $.coordination.incomplete)}</p>}
      </section>
      {waiting.length + waits.length > 0 && (
        <section>
          <Heading aside={waiting.length + waits.length}>{t(($) => $.coordination.waiting_for)}</Heading>
          <Capped rows={[...waiting.map(row), ...waits.map((w) => (
            <button key={w.id} type="button" onClick={() => onSelect({ conversation: w.issue_id })}
              className="-mx-2 flex min-h-9 w-[calc(100%+1rem)] items-center gap-3 rounded-lg px-2 py-1.5 text-left transition-colors hover:bg-surface-hover pointer-coarse:min-h-11">
              <span className="min-w-0 flex-1 truncate text-body"><InlineMathText>{text.title(conversations.get(w.issue_id))}</InlineMathText></span>
              <span className="shrink-0 text-caption tabular-nums text-muted-foreground">{text.wait(w.kind)} {text.duration(data.as_of - w.since)}</span>
            </button>
          ))]} />
        </section>
      )}
    </div>
  );
});

/** Both panels are memoized: a drag redraws the page on every frame, and rewriting math markup is expensive. */
export const Details = memo(function Details({ projectId, data, conversations, chain, selection, onSelect }: {
  projectId: string;
  data: ProjectCoordination;
  conversations: Conversations;
  chain: CoordinationExchange[];
  selection: CoordinationSelection;
  onSelect: (s: CoordinationSelection) => void;
}) {
  const text = useCoordinationText();
  const { t } = text;
  const paths = useWorkspacePaths();
  const now = data.as_of;
  const issueOf = (c?: CoordinationConversation) => (c && c.kind !== "member" ? paths.issueDetail(c.id) : undefined);
  const nodeLink = (c?: CoordinationConversation) => c?.kind === "node" && c.node_id && (
    <Button size="sm" variant="outline" className="pointer-coarse:h-10"
      render={<AppLink href={`${paths.projectDetail(projectId)}?view=tree&node=${encodeURIComponent(c.node_id)}`} />}>
      <Network />{t(($) => $.coordination.open_node)}
    </Button>
  );
  const close = (
    <Button variant="ghost" size="icon-sm" aria-label={t(($) => $.coordination.close)} title={t(($) => $.coordination.close)}
      className="-mr-1.5 shrink-0 text-muted-foreground pointer-coarse:size-10" onClick={() => onSelect({})}><X /></Button>
  );

  if (selection.conversation) {
    const c = conversations.get(selection.conversation);
    if (!c) return <Missing close={close} />;
    const mine = data.exchanges.filter((e) => e.from === c.id || e.to === c.id).reverse();
    const waits = data.waits.filter((w) => w.issue_id === c.id);
    const depends = c.depends_on.flatMap((id) => conversations.get(id) ?? []);
    const href = issueOf(c);
    return (
      <div data-details="conversation" className="space-y-5">
        <header className="flex items-start gap-2.5">
          <Glyph conversation={c} className="mt-1" />
          <div className="min-w-0 flex-1">
            <h2 className="text-title-sm font-semibold break-words"><InlineMathText>{text.title(c)}</InlineMathText></h2>
            <p className="text-caption text-muted-foreground">{[c.identifier, c.assignee && text.actor(c.assignee)].filter(Boolean).join(" · ")}</p>
          </div>
          {close}
        </header>
        {waits.map((w) => <p key={w.id} className="text-body text-muted-foreground">{text.wait(w.kind)} {text.duration(now - w.since)}</p>)}
        <div className="flex flex-wrap gap-2">
          {href && <Button size="sm" className="pointer-coarse:h-10" render={<AppLink href={href} />}><MessageSquare />{t(($) => $.coordination.open_conversation)}</Button>}
          {nodeLink(c)}
        </div>
        <section>
          <Heading aside={mine.length || undefined}>{t(($) => $.coordination.exchanges)}</Heading>
          <Capped key={c.id} rows={mine.map((e) => <ExchangeRow key={e.id} exchange={e} now={now} conversations={conversations} onClick={() => onSelect({ exchange: e.id })} />)} />
          {!mine.length && <p className="text-body text-muted-foreground">{t(($) => $.coordination.no_exchanges)}</p>}
        </section>
        {depends.length > 0 && (
          <section>
            <Heading>{t(($) => $.coordination.depends_on)}</Heading>
            {depends.map((d) => <p key={d.id} className="truncate py-0.5 text-body text-muted-foreground">{text.title(d)}</p>)}
          </section>
        )}
      </div>
    );
  }

  const e = data.exchanges.find((x) => x.id === selection.exchange);
  if (!e) return <Missing close={close} />;
  const [from, to] = [conversations.get(e.from), conversations.get(e.to)];
  const index = chain.findIndex((x) => x.id === e.id);
  // The message itself when it was a comment, else the conversation it opened.
  const href = e.comment ? `${paths.issueDetail(e.comment.issue_id)}#comment-${e.comment.id}` : issueOf(to) ?? issueOf(from);
  const look = lookOf(e);
  const explained = explanation(e);
  return (
    <div data-details="exchange" className="space-y-5">
      <header className="flex items-start gap-2">
        <div className="min-w-0 flex-1">
          <p className="text-caption text-muted-foreground">{text.kind(e)} · {text.actor(e.actor)} · <time dateTime={new Date(e.at).toISOString()}>{text.stamp(e.at, now)}</time></p>
          <h2 className="mt-0.5 text-title-sm font-semibold text-balance break-words">
            <InlineMathText>{text.title(from)}</InlineMathText>
            <span className="px-1.5 font-normal text-muted-foreground">→</span>
            <InlineMathText>{text.title(to)}</InlineMathText>
          </h2>
          <p className={cn("mt-1 text-label font-medium", look.text)}>
            {text.state(e)}{coordinationGroup(e) !== "rest" && ` ${text.duration(now - sinceOf(e))}`}
          </p>
        </div>
        {close}
      </header>
      {e.next_action && <blockquote className="border-l-2 border-surface-border pl-3 text-body break-words">{e.next_action}</blockquote>}
      <div className="flex flex-wrap gap-2">
        {href && <Button size="sm" className="pointer-coarse:h-10" render={<AppLink href={href} />}><MessageSquare />
          {e.comment ? t(($) => $.coordination.open_message) : t(($) => $.coordination.open_conversation)}</Button>}
        {nodeLink(to?.kind === "node" ? to : from)}
      </div>
      <section>
        <Heading>{t(($) => $.coordination.happened)}</Heading>
        <ol className="relative ml-[5px] space-y-2.5 border-l border-surface-border pl-4">
          {e.steps.map((s, i) => (
            <li key={i} className="relative flex items-baseline gap-3 text-body">
              <span className="absolute top-1.5 -left-[21px] size-2.5 rounded-full bg-foreground ring-3 ring-page-canvas" />
              <span className="min-w-0 flex-1">
                <StepName step={s.step} />
                {s.actor && <span className="text-muted-foreground"> · {text.actor(s.actor)}</span>}
              </span>
              {s.at && <time dateTime={new Date(s.at).toISOString()} className="shrink-0 text-caption tabular-nums text-muted-foreground">{text.stamp(s.at, now)}</time>}
            </li>
          ))}
          {explained && (
            <li className={cn("relative text-body", look.text)}>
              <span className="absolute top-1.5 -left-[21px] size-2.5 rounded-full border-2 border-current bg-page-canvas ring-3 ring-page-canvas" />
              {text.state(e)}
            </li>
          )}
        </ol>
        {explained && <p data-basis={e.basis} className="mt-3 text-caption text-muted-foreground">{t(($) => $.coordination.explain[explained])}</p>}
      </section>
      {chain.length > 1 && (
        <section>
          <Heading aside={
            <span className="flex items-center gap-1">
              <Button variant="ghost" size="icon-sm" className="pointer-coarse:size-10" aria-label={t(($) => $.coordination.previous)} disabled={index <= 0} onClick={() => onSelect({ exchange: chain[index - 1]!.id })}><ArrowLeft /></Button>
              <span>{index + 1}/{chain.length}</span>
              <Button variant="ghost" size="icon-sm" className="pointer-coarse:size-10" aria-label={t(($) => $.coordination.next)} disabled={index >= chain.length - 1} onClick={() => onSelect({ exchange: chain[index + 1]!.id })}><ArrowRight /></Button>
            </span>
          }>{t(($) => $.coordination.chain)}</Heading>
          <ol>
            {chain.map((x) => (
              <li key={x.id}>
                <button type="button" aria-current={x.id === e.id || undefined} onClick={() => onSelect({ exchange: x.id })}
                  className="-mx-2 flex w-[calc(100%+1rem)] items-baseline gap-3 rounded-lg px-2 py-1.5 text-left text-body transition-colors hover:bg-surface-hover aria-[current]:font-medium pointer-coarse:min-h-11">
                  <span className="min-w-0 flex-1">
                    <span className="block truncate">{text.kind(x)}</span>
                    <span className="block truncate text-caption font-normal text-muted-foreground">{text.title(conversations.get(x.from))} → {text.title(conversations.get(x.to))}</span>
                  </span>
                  <span className="shrink-0 text-caption font-normal tabular-nums text-muted-foreground">{text.stamp(x.at, now)}</span>
                </button>
              </li>
            ))}
          </ol>
        </section>
      )}
    </div>
  );
});

function Missing({ close }: { close: React.ReactNode }) {
  const { t } = useCoordinationText();
  return (
    <div data-details="missing" className="flex items-start gap-2">
      <p className="min-w-0 flex-1 text-body text-muted-foreground">{t(($) => $.coordination.missing)}</p>
      {close}
    </div>
  );
}

function StepName({ step }: { step: string }) {
  const { t } = useCoordinationText();
  switch (step) {
    case "sent": case "queued": case "read": case "run_completed": case "run_failed": case "run_cancelled": case "replied": case "decided": case "restarted":
      return t(($) => $.coordination.step[step]);
    default:
      return step;
  }
}

/** Which sentence says what the state rests on. Settled states need none. */
function explanation(e: CoordinationExchange) {
  switch (e.state) {
    case "undelivered": case "failed": case "cancelled": case "no_run": case "no_response": case "waiting_member": case "queued":
      return e.state;
    case "unknown":
      return e.reason === "restricted" || e.reason === "truncated" || e.reason === "no_receipt" ? e.reason : "unknown";
    case "note":
      return e.reason === "no_recipient" ? e.reason : null;
    default:
      return null;
  }
}
