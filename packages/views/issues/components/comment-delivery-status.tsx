"use client";

import { useMemo } from "react";
import { skipToken, useQuery } from "@tanstack/react-query";
import {
  CheckCircle2,
  CircleDashed,
  CircleSlash,
  Clock3,
  Loader2,
  TriangleAlert,
  type LucideIcon,
} from "lucide-react";
import {
  commentDeliveries,
  isNoteCommentContent,
  type CommentDelivery,
  type CommentDeliveryState,
} from "@multica/core/issues/comment-delivery";
import { parseMentions } from "@multica/core/issues/comment-trigger-outcomes";
import { issueKeys } from "@multica/core/issues/queries";
import type { TimelineEntry } from "@multica/core/types";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { useIssueRuns } from "../hooks/use-issue-runs";
import { BlockedTriggerChip, useTriggerTarget } from "./blocked-trigger-chip";

type IssuesT = ReturnType<typeof useT<"issues">>["t"];

function stateLabel(state: CommentDeliveryState, t: IssuesT): string {
  switch (state) {
    case "queued":
      return t(($) => $.comment.delivery_queued);
    case "coalesced":
      return t(($) => $.comment.delivery_coalesced);
    case "deferred":
      return t(($) => $.comment.delivery_deferred);
    case "running":
      return t(($) => $.comment.delivery_running);
    case "completed":
      return t(($) => $.comment.delivery_completed);
    case "failed":
      return t(($) => $.comment.delivery_failed);
    case "cancelled":
      return t(($) => $.comment.delivery_cancelled);
    case "not_triggered":
      return t(($) => $.comment.delivery_not_triggered);
    default:
      return t(($) => $.comment.delivery_unknown);
  }
}

const STATE_ICON: Partial<Record<CommentDeliveryState, LucideIcon>> = {
  queued: Clock3,
  coalesced: Clock3,
  deferred: Clock3,
  running: Loader2,
  completed: CheckCircle2,
  failed: TriangleAlert,
  cancelled: CircleSlash,
};

function DeliveryChip({ delivery, content }: { delivery: CommentDelivery; content: string }) {
  const { t } = useT("issues");
  const { name } = useTriggerTarget(delivery.targetType, delivery.targetId, content);
  const Icon = STATE_ICON[delivery.state] ?? CircleDashed;
  return (
    <span className="inline-flex h-6 min-w-0 max-w-full items-center gap-1.5 px-1.5 text-micro text-muted-foreground">
      <Icon
        aria-hidden
        className={cn("size-3 shrink-0", delivery.state === "running" && "animate-spin motion-reduce:animate-none")}
      />
      {name && <span className="truncate">{name}</span>}
      {name && <span className="shrink-0">·</span>}
      <span className="truncate">{stateLabel(delivery.state, t)}</span>
    </span>
  );
}

/**
 * What a saved comment set in motion. "Saved" and "an Agent started" are
 * separate facts, so this shows only what is recorded, and says so when nothing
 * is. The combining rules are tested in core/issues/comment-delivery.test.ts.
 */
export function CommentDeliveryStatus({
  issueId,
  entry,
  agentExpected,
}: {
  issueId: string;
  entry: TimelineEntry;
  /** An ordinary comment here would normally reach an Agent. */
  agentExpected: boolean;
}) {
  const { t } = useT("issues");
  const content = entry.content ?? "";
  const { tasks, isPending, isFetching } = useIssueRuns(issueId);
  // Written by the create and edit mutations; never fetched.
  const { data: savedHere } = useQuery<unknown>({
    queryKey: issueKeys.commentTriggerOutcomes(entry.id),
    queryFn: skipToken,
    staleTime: Infinity,
  });
  const outcomes = entry.trigger_outcomes ?? savedHere;
  const deliveries = useMemo(
    () => commentDeliveries(entry.id, outcomes, tasks),
    [entry.id, outcomes, tasks],
  );

  if (isNoteCommentContent(content)) return null;

  if (deliveries.length === 0) {
    const expected =
      agentExpected ||
      parseMentions(content).some(({ type }) => type === "agent" || type === "squad");
    // A comment saved a moment ago is still waiting for its run to be listed.
    if (!expected || isPending || (savedHere !== undefined && isFetching)) return null;
    return (
      <div className="mt-1 flex max-w-full items-center gap-1.5 px-1.5 text-micro text-muted-foreground">
        <CircleDashed aria-hidden className="size-3 shrink-0" />
        <span>{t(($) => $.comment.delivery_unknown)}</span>
      </div>
    );
  }

  return (
    <div data-testid="comment-delivery" className="mt-1 flex max-w-full flex-wrap items-center gap-1">
      {deliveries.map((delivery) =>
        delivery.state === "not_triggered" ? (
          <BlockedTriggerChip
            key={`${delivery.targetType}:${delivery.targetId}`}
            outcome={{
              target_type: delivery.targetType,
              target_id: delivery.targetId,
              reason_code: delivery.reasonCode,
            }}
            content={content}
            sent
          />
        ) : (
          <DeliveryChip
            key={`${delivery.targetType}:${delivery.targetId}`}
            delivery={delivery}
            content={content}
          />
        ),
      )}
    </div>
  );
}
