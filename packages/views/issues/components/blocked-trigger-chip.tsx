"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { TriangleAlert } from "lucide-react";
import { useAuthStore } from "@multica/core/auth";
import { mentionLabelsByTarget } from "@multica/core/issues/comment-trigger-outcomes";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { agentListOptions } from "@multica/core/workspace/queries";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { useT } from "../../i18n";
import { AppLink } from "../../navigation";
import { blockedReasonLabel, blockedShortReasonLabel } from "../blocked-trigger-copy";

/**
 * Names a target from what this user can already see: the mention they typed,
 * or their own Agent list. The server leaves names out of refusals, so a target
 * found in neither stays nameless.
 */
export function useTriggerTarget(targetType: string, targetId: string, content: string) {
  const workspace = useCurrentWorkspace();
  const { data: agents } = useQuery({
    ...agentListOptions(workspace?.id ?? ""),
    enabled: !!workspace?.id && targetType === "agent",
  });
  const agent = targetType === "agent" ? agents?.find((a) => a.id === targetId) : undefined;
  const typed = useMemo(
    () => mentionLabelsByTarget(content).get(`${targetType}:${targetId}`),
    [content, targetType, targetId],
  );
  return { name: typed ?? agent?.name, agent };
}

/** One refused target: who, why, and for a permission refusal, what to ask for. */
export function BlockedTriggerChip({
  outcome,
  content,
  sent = false,
}: {
  outcome: { target_type: string; target_id: string; reason_code: string };
  /** The draft or comment text, used only to recover a typed name. */
  content: string;
  /** The comment is already saved, so the copy says what happened. */
  sent?: boolean;
}) {
  const { t } = useT("issues");
  const paths = useWorkspacePaths();
  const userId = useAuthStore((s) => s.user?.id);
  const { name, agent } = useTriggerTarget(outcome.target_type, outcome.target_id, content);
  const denied = outcome.reason_code === "invocation_not_allowed";
  // The code alone also covers "no such target" (MUL-5548). An Agent in this
  // user's own list exists, which leaves permission.
  const reason = denied && agent
    ? t(($) => $.comment.trigger_blocked_short_no_permission)
    : blockedShortReasonLabel(outcome.reason_code, t);
  const isOwner = !!agent && !!userId && agent.owner_id === userId;

  return (
    <Popover>
      <PopoverTrigger
        render={
          <button
            type="button"
            className="inline-flex h-6 min-w-0 max-w-full animate-in fade-in cursor-pointer items-center gap-1.5 rounded-md px-1.5 text-micro font-medium text-destructive transition-colors hover:bg-muted aria-expanded:bg-muted"
            aria-label={
              sent
                ? [name, t(($) => $.comment.delivery_not_triggered), reason].filter(Boolean).join(" · ")
                : name
                  ? t(($) => $.comment.trigger_blocked_chip_aria, { name, reason })
                  : reason
            }
          />
        }
      >
        <TriangleAlert aria-hidden className="size-3 shrink-0" />
        <span className="flex min-w-0 items-center gap-1">
          {name && <span className="truncate">{name}</span>}
          {name && <span className="shrink-0">·</span>}
          {sent && <span className="shrink-0">{t(($) => $.comment.delivery_not_triggered)}</span>}
          {sent && <span className="shrink-0">·</span>}
          <span className="truncate">{reason}</span>
        </span>
      </PopoverTrigger>
      <PopoverContent align="start" side="top" className="w-72 max-w-[calc(100vw-2rem)] gap-2 p-3 text-caption">
        <p className="font-medium">
          {denied && agent
            ? t(($) => $.comment.trigger_blocked_no_permission)
            : blockedReasonLabel(outcome.reason_code, t)}
        </p>
        <p className="text-muted-foreground">
          {sent ? t(($) => $.comment.delivery_saved_only) : t(($) => $.comment.trigger_blocked_still_saves)}
        </p>
        {denied && (
          <p className="text-muted-foreground">
            {isOwner
              ? t(($) => $.comment.trigger_access_owner)
              : t(($) => $.comment.trigger_access_ask_owner)}
          </p>
        )}
        {denied && isOwner && (
          <AppLink
            href={`${paths.agentDetail(agent.id)}?view=access`}
            className="font-medium text-primary underline-offset-2 hover:underline"
          >
            {t(($) => $.comment.trigger_access_open)}
          </AppLink>
        )}
      </PopoverContent>
    </Popover>
  );
}
