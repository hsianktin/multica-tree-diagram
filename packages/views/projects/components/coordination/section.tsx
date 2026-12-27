"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { useAuthStore } from "@multica/core/auth";
import { coordinationOverview, type CoordinationSelection } from "@multica/core/projects/coordination";
import { projectCoordinationOptions } from "@multica/core/projects/queries";
import { ExchangeRow, useCoordinationText } from "./parts";

/**
 * Project Home: one sentence and at most three rows. It is absent only when
 * the records prove that nothing is stopped or waiting.
 */
export function CoordinationSection({ wsId, projectId, onOpen }: {
  wsId: string;
  projectId: string;
  onOpen: (selection?: CoordinationSelection) => void;
}) {
  const { t } = useCoordinationText();
  const memberId = useAuthStore((s) => s.user?.id) ?? "";
  const { data, isError, refetch } = useQuery(projectCoordinationOptions(wsId, projectId, memberId, "24h"));
  const overview = useMemo(() => data && coordinationOverview(data), [data]);
  const conversations = useMemo(() => new Map(data?.conversations.map((c) => [c.id, c])), [data]);

  if (!data || !overview) {
    if (!isError) return null;
    return (
      <section data-coordination-home="error" className="flex flex-wrap items-center gap-x-3 text-body text-muted-foreground">
        <p role="status">{t(($) => $.coordination.unreadable)}</p>
        <button type="button" onClick={() => void refetch()} className="min-h-8 text-label text-foreground hover:underline pointer-coarse:min-h-10">
          {t(($) => $.tree.retry)}
        </button>
      </section>
    );
  }
  const { stopped, waiting, waits, complete } = overview;
  const pending = waiting.length + waits.length;
  if (!stopped.length && !pending && complete && !isError) return null;
  return (
    <section data-coordination-home="ready">
      <div className="mb-1 flex flex-wrap items-baseline gap-x-2">
        {/* "Nothing stopped" is a claim, so it needs complete records. */}
        <h2 className="text-title-sm font-semibold">
          {stopped.length ? t(($) => $.coordination.stopped, { count: stopped.length })
            : complete ? t(($) => $.coordination.stopped_none) : t(($) => $.coordination.menu)}
        </h2>
        {pending > 0 && <span className="text-body text-muted-foreground">{t(($) => $.coordination.waiting, { count: pending })}</span>}
        <button type="button" onClick={() => onOpen()}
          className="ml-auto min-h-8 text-label text-muted-foreground transition-colors hover:text-foreground pointer-coarse:min-h-10">
          {t(($) => $.coordination.open)}
        </button>
      </div>
      {stopped.slice(0, 3).map((e) => (
        <ExchangeRow key={e.id} exchange={e} now={data.as_of} conversations={conversations} onClick={() => onOpen({ exchange: e.id })} />
      ))}
      {(isError || !complete) && (
        <p role="status" className="mt-1 text-caption text-muted-foreground">
          {isError ? t(($) => $.coordination.stale) : t(($) => $.coordination.incomplete)}
        </p>
      )}
    </section>
  );
}
