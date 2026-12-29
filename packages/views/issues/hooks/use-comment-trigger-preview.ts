"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { issueKeys } from "@multica/core/issues/queries";
import { parseConversationMentions, parseMentions } from "@multica/core/issues/comment-trigger-outcomes";
import { isNoteCommentContent } from "@multica/core/issues/comment-delivery";
import type { CommentTriggerPreviewAgent, CommentTriggerOutcome } from "@multica/core/types";

const COMMENT_TRIGGER_PREVIEW_DEBOUNCE_MS = 300;

// `idle`: nothing to ask (empty or `/note` draft). Only `ready` may be read as
// "nobody will start" when both lists are empty.
export type CommentTriggerPreviewStatus = "idle" | "loading" | "error" | "ready";

export interface UseCommentTriggerPreviewResult {
  status: CommentTriggerPreviewStatus;
  scheduleError?: string;
  agents: CommentTriggerPreviewAgent[];
  // Explicit @agent / @squad mentions that will NOT trigger if posted as-is
  // (MUL-4525 §2), so the composer can warn before sending.
  blocked: CommentTriggerOutcome[];
}

export const isNoteCommentDraft = isNoteCommentContent;

export function commentTriggerPreviewSignature(content: string): string {
  if (!content.trim() || isNoteCommentDraft(content)) return "empty";

  const seen = new Set<string>();
  const tokens: string[] = [];
  const references = parseMentions(content).filter(({ type }) => type !== "issue");
  for (const { type, id } of [...references, ...parseConversationMentions(content)]) {
    const token = `${type}:${id}`;
    if (seen.has(token)) continue;
    seen.add(token);
    tokens.push(token);
  }

  const schedules = content.match(/#[+@][^\s]*|#\d{4}-[^\s]*/g) ?? [];
  return `nonempty|${tokens.join(",")}${schedules.length ? `|schedule:${schedules.join(",")}` : ""}`;
}

function queryKeyMatchesPreviewContext(
  queryKey: readonly unknown[] | undefined,
  issueId: string,
  parentId: string,
  editingCommentId: string,
) {
  if (!queryKey) return false;
  const prefix = issueKeys.commentTriggerPreview(issueId);
  return (
    prefix.every((part, index) => queryKey[index] === part) &&
    queryKey[prefix.length] === parentId &&
    queryKey[prefix.length + 1] === editingCommentId
  );
}

function useDebouncedSignature(signature: string) {
  const [debouncedSignature, setDebouncedSignature] = useState("empty");

  useEffect(() => {
    if (signature === "empty") {
      setDebouncedSignature("empty");
      return;
    }

    const timer = window.setTimeout(() => {
      setDebouncedSignature(signature);
    }, COMMENT_TRIGGER_PREVIEW_DEBOUNCE_MS);

    return () => window.clearTimeout(timer);
  }, [signature]);

  return debouncedSignature;
}

export function useCommentTriggerPreview({
  issueId,
  parentId,
  editingCommentId,
  content,
}: {
  issueId: string;
  parentId?: string;
  editingCommentId?: string;
  content: string;
}): UseCommentTriggerPreviewResult {
  const signature = useMemo(() => commentTriggerPreviewSignature(content), [content]);
  const debouncedSignature = useDebouncedSignature(signature);
  const contentRef = useRef(content);
  const parentKey = parentId ?? "";
  const editingKey = editingCommentId ?? "";

  useEffect(() => {
    contentRef.current = content;
  }, [content]);

  const previewQuery = useQuery({
    queryKey: [...issueKeys.commentTriggerPreview(issueId), parentKey, editingKey, debouncedSignature],
    queryFn: async () => {
      const preview = await api.previewCommentTriggers(issueId, contentRef.current, parentId, editingCommentId);
      // Fail rather than replace the last good answer with empty lists.
      if (preview.unavailable) throw new Error("comment trigger preview unavailable");
      return preview;
    },
    enabled: signature !== "empty" && debouncedSignature !== "empty",
    retry: false,
    // The answer depends on live queue state (pending-task dedup), not just
    // the mention set, so a cached result must revalidate when its signature
    // reappears — Infinity here once pinned a stale "nobody triggers"
    // snapshot taken while the agent was still queued.
    staleTime: 0,
    // Access can be granted from another window without an event reaching this one.
    refetchOnWindowFocus: true,
    // Keep the previous agent list only while the same composer context is
    // re-fetching. Crossing issue/parent/edit context must not display stale
    // chips from another composer.
    placeholderData: (previousData, previousQuery) =>
      queryKeyMatchesPreviewContext(previousQuery?.queryKey, issueId, parentKey, editingKey)
        ? keepPreviousData(previousData)
        : undefined,
  });

  if (signature === "empty") return { status: "idle", agents: [], blocked: [] };
  if (debouncedSignature === "empty") return { status: "loading", agents: [], blocked: [] };

  // The previous lists stay on screen while they are rechecked, and after a
  // failed recheck of the same draft. Any request in flight, including one for
  // a changed permission or queue, means they may no longer hold.
  const status = previewQuery.isFetching || previewQuery.isPending || signature !== debouncedSignature
    ? "loading"
    : previewQuery.isError
      ? "error"
      : "ready";

  return {
    status,
    agents: previewQuery.data?.agents ?? [],
    scheduleError: previewQuery.data?.schedule_error,
    blocked: previewQuery.data?.blocked ?? [],
  };
}
