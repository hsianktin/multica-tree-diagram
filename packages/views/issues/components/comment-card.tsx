"use client";

import { memo, useCallback, useEffect, useRef, useState } from "react";
import { CheckCircle2, ChevronRight, CornerDownRight, Flag, ListChevronsDownUp, Copy, Loader2, MessageSquarePlus, MoreHorizontal, Pencil, Reply, RotateCcw, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@multica/ui/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
} from "@multica/ui/components/ui/dropdown-menu";
import { Tooltip, TooltipTrigger, TooltipContent } from "@multica/ui/components/ui/tooltip";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { ActorAvatar } from "../../common/actor-avatar";
import { ReactionBar } from "@multica/ui/components/common/reaction-bar";
import { cn } from "@multica/ui/lib/utils";
import { copyText } from "@multica/ui/lib/clipboard";
import { useActorName } from "@multica/core/workspace/hooks";
import { useTimeAgo } from "../../i18n";
import { type ContentEditorRef, ReadonlyContent, useFileDropZone, FileDropOverlay, Attachment as AttachmentRenderer, AttachmentDownloadProvider, useUploadGate, useComposerSubmit } from "../../editor";
import { useCommentUploads } from "./use-comment-uploads";
import { FileUploadButton } from "@multica/ui/components/common/file-upload-button";
import { api, dispatchReasonCode, errorCode } from "@multica/core/api";
import { commentPreview } from "./thread-minimap";
import { CommentTriggerChips } from "./comment-trigger-chips";
import { CommentDeliveryStatus } from "./comment-delivery-status";
import { useCommentTriggerPreview } from "../hooks/use-comment-trigger-preview";
import { CommentArrivals, fadeBeforeDelete } from "./comment-fade";
import { CommentEditor } from "./comment-editor";
import type { TimelineEntry, Attachment } from "@multica/core/types";
import { contentReferencesAttachment } from "@multica/core/types";
import { selectStandaloneAttachments } from "@multica/core/attachments/image-sequence";
import { useCommentCollapseStore, useCommentDraftStore, type ReplyTarget } from "@multica/core/issues/stores";
import { useT } from "../../i18n";
import { RevisionConflictCompare } from "./revision-conflict-compare";

const highlightedCommentBackgroundClass =
  "bg-[color-mix(in_srgb,var(--card)_95%,var(--brand)_5%)]";
// ---------------------------------------------------------------------------
// Shared delete confirmation dialog
// ---------------------------------------------------------------------------

function DeleteCommentDialog({
  open,
  onOpenChange,
  onConfirm,
  hasReplies,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onConfirm: () => void;
  hasReplies?: boolean;
}) {
  const { t } = useT("issues");
  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t(($) => $.comment.delete_title)}</AlertDialogTitle>
          <AlertDialogDescription>
            {hasReplies
              ? t(($) => $.comment.delete_desc_with_replies)
              : t(($) => $.comment.delete_desc)}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>{t(($) => $.comment.cancel_action)}</AlertDialogCancel>
          <AlertDialogAction variant="destructive" onClick={onConfirm}>
            {t(($) => $.comment.delete_action)}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

// ---------------------------------------------------------------------------
// Standalone attachment list — renders attachments not already in the markdown
// ---------------------------------------------------------------------------

export function AttachmentList({
  attachments,
  content,
  className,
  onRemove,
}: {
  attachments?: Attachment[];
  content?: string;
  className?: string;
  onRemove?: (attachmentId: string) => void;
}) {
  if (!attachments?.length) return null;
  // Skip attachments whose URL (stable or legacy) is already referenced in the
  // markdown content, and duplicates of the same file that are referenced.
  // Shared with the image-sequence builder (MUL-5752) so the cards rendered
  // here and the images the viewer pages through can't disagree.
  const standalone = selectStandaloneAttachments(content, attachments);
  if (!standalone.length) return null;

  return (
    <AttachmentDownloadProvider attachments={attachments}>
      <div className={cn("flex flex-col gap-1", className)}>
        {standalone.map((a) => (
          <AttachmentRenderer
            key={a.id}
            attachment={{ kind: "record", attachment: a }}
            editable={!!onRemove}
            onDelete={onRemove ? () => onRemove(a.id) : undefined}
          />
        ))}
      </div>
    </AttachmentDownloadProvider>
  );
}

function collectActiveAttachmentIds(
  content: string,
  attachments: Attachment[],
  retainedStandaloneIds?: Set<string> | null,
): string[] {
  const ids = new Set<string>();
  for (const attachment of attachments) {
    if (contentReferencesAttachment(content, attachment)) ids.add(attachment.id);
  }
  for (const id of retainedStandaloneIds ?? []) ids.add(id);
  return [...ids];
}

function sameIdSet(a: string[], b: string[]): boolean {
  if (a.length !== b.length) return false;
  const set = new Set(a);
  return b.every((id) => set.has(id));
}

function initialStandaloneAttachmentIds(entry: TimelineEntry): Set<string> {
  const content = entry.content ?? "";
  return new Set(
    (entry.attachments ?? [])
      .filter((attachment) => !contentReferencesAttachment(content, attachment))
      .map((attachment) => attachment.id),
  );
}

function retryableAgentFailureComment(entry: TimelineEntry): entry is TimelineEntry & { source_task_id: string } {
  return (
    entry.actor_type === "agent" &&
    entry.comment_type === "system" &&
    typeof entry.source_task_id === "string" &&
    entry.source_task_id.length > 0
  );
}

function TaskCommentRetryButton({
  issueId,
  taskId,
  className,
}: {
  issueId: string;
  taskId: string;
  className?: string;
}) {
  const { t } = useT("issues");
  const [retrying, setRetrying] = useState(false);

  const handleRetry = async () => {
    if (retrying) return;
    setRetrying(true);
    try {
      await api.rerunIssue(issueId, taskId);
    } catch (e) {
      // Rerun re-checks the operator's invoke permission (MUL-4525); a
      // structured 403 is a permission block, not a transient failure.
      toast.error(
        dispatchReasonCode(e) === "invocation_not_allowed"
          ? t(($) => $.execution_log.retry_blocked)
          : e instanceof Error
            ? e.message
            : t(($) => $.execution_log.retry_failed),
      );
    } finally {
      setRetrying(false);
    }
  };

  return (
    <div className={cn("flex", className)}>
      <Button
        type="button"
        size="sm"
        variant="outline"
        onClick={handleRetry}
        disabled={retrying}
        aria-label={t(($) => $.execution_log.retry_task_aria)}
      >
        {retrying ? (
          <Loader2 className="h-3.5 w-3.5 animate-spin" />
        ) : (
          <RotateCcw className="h-3.5 w-3.5" />
        )}
        {t(($) => $.execution_log.retry_task_tooltip)}
      </Button>
    </div>
  );
}

// ---------------------------------------------------------------------------
// Shared edit-attachment state hook
// ---------------------------------------------------------------------------

function useEditAttachmentState(
  issueId: string,
  entry: TimelineEntry,
  onEdit: (commentId: string, content: string, attachmentIds: string[], suppressAgentIds?: string[], contentBase?: string) => Promise<void>,
) {
  const { t } = useT("issues");
  const { t: tEditor } = useT("editor");
  const [editing, setEditing] = useState(false);
  const [initialValue, setInitialValue] = useState(entry.content ?? "");
  const [initialContentBase, setInitialContentBase] = useState(entry.content ?? "");
  const [revisionConflict, setRevisionConflict] = useState(false);
  const editorRef = useRef<ContentEditorRef>(null);
  // Saving mid-upload would persist the edit without the file the user just
  // pasted in — same failure as posting a new comment.
  const uploadGate = useUploadGate(editorRef);
  const cancelledRef = useRef(false);
  const [content, setContent] = useState(entry.content ?? "");
  const [suppressedAgentIds, setSuppressedAgentIds] = useState<Set<string>>(() => new Set());
  // Uploads for this edit session (MUL-5181) — coordinator-owned, persisted in
  // the draft store keyed by the edit draft so scroll-out/close no longer drops
  // an in-flight upload.
  const draftKey = `edit:${issueId}:${entry.id}` as const;
  // `gate` widens the editor gate with coordinator-owned placeholders — see
  // CommentInput.
  const { uploads, attachments: pendingAttachments, handleUpload, removeUpload, gate } =
    useCommentUploads(draftKey, { issueId }, uploadGate, editorRef);
  const [retainedStandaloneIds, setRetainedStandaloneIds] = useState<Set<string> | null>(null);
  const triggerPreview = useCommentTriggerPreview({
    issueId,
    parentId: entry.parent_id ?? undefined,
    editingCommentId: entry.id,
    content: editing ? content : "",
  });

  const editorAttachments = pendingAttachments.length > 0
    ? [...(entry.attachments ?? []), ...pendingAttachments]
    : entry.attachments;

  useEffect(() => {
    setSuppressedAgentIds(new Set());
  }, [issueId, entry.id, entry.parent_id]);
  useEffect(() => {
    if (revisionConflict) setInitialContentBase(entry.content ?? "");
  }, [entry.content, revisionConflict]);

  const { isDragOver, dropZoneProps } = useFileDropZone({
    onDrop: (files) => files.forEach((f) => editorRef.current?.uploadFile(f)),
    enabled: editing,
  });

  const getDraft = useCommentDraftStore.getState().getDraft;
  const setDraft = useCommentDraftStore((s) => s.setDraft);
  const clearDraft = useCommentDraftStore((s) => s.clearDraft);

  useEffect(() => {
    // Keep skip choices until a recheck confirms who the draft would start.
    if (triggerPreview.status === "loading" || triggerPreview.status === "error") return;
    const visible = new Set(triggerPreview.agents.map((agent) => agent.id));
    setSuppressedAgentIds((prev) => {
      const next = new Set([...prev].filter((id) => visible.has(id)));
      return next.size === prev.size ? prev : next;
    });
  }, [triggerPreview.agents, triggerPreview.status]);

  const toggleSuppressedAgent = useCallback((agentId: string) => {
    setSuppressedAgentIds((prev) => {
      const next = new Set(prev);
      if (next.has(agentId)) next.delete(agentId);
      else next.add(agentId);
      return next;
    });
  }, []);

  const standaloneEditAttachments = (entry.attachments ?? []).filter((a) =>
    retainedStandaloneIds?.has(a.id),
  );

  const resetState = () => {
    setEditing(false);
    setRevisionConflict(false);
    setContent(entry.content ?? "");
    setSuppressedAgentIds(new Set());
    setRetainedStandaloneIds(null);
    // clearDraft drops both the edit text and its pending attachments.
    clearDraft(draftKey);
  };

  const startEdit = () => {
    cancelledRef.current = false;
    const draft = getDraft(draftKey) ?? entry.content ?? "";
    setInitialValue(draft);
    setInitialContentBase(entry.content ?? "");
    setContent(draft);
    setRetainedStandaloneIds(initialStandaloneAttachmentIds(entry));
    setEditing(true);
  };

  const cancelEdit = () => {
    cancelledRef.current = true;
    resetState();
  };

  /**
   * Discard the local draft and continue from the version the server holds.
   * Local-only — the server already stores this content, so nothing is written.
   * The editor is dirty (that is why the conflict exists), so `adoptContent` is
   * the only channel that lands: a plain `defaultValue` change is mount-only.
   */
  const adoptServerVersion = () => {
    const serverContent = entry.content ?? "";
    editorRef.current?.adoptContent(serverContent);
    setContent(serverContent);
    setDraft(draftKey, serverContent);
    setInitialContentBase(serverContent);
    setRevisionConflict(false);
  };

  // Await-then-render save (MUL-5181): shared submit contract, with the edit-
  // only concerns folded into onSubmit — the cancel-race guard, the no-op
  // short-circuit, and the failure toast. The hook owns the empty guard,
  // upload re-check, single-flight, and lock/spin via `submitting`.
  // Stale-submit guard (MUL-5181 P0) — see CommentInput. The edit hook lives
  // in CommentRow, so "unmounted" here means the issue detail closed.
  const editMountedRef = useRef(true);
  useEffect(() => {
    editMountedRef.current = true;
    return () => {
      editMountedRef.current = false;
    };
  }, []);
  const submittedEntryRef = useRef<unknown>(null);

  const { submitting: saving, submit: saveEdit } = useComposerSubmit({
    editorRef,
    uploadGate: gate,
    onSubmit: async (trimmed) => {
      // A save racing a just-pressed Cancel must never reach the server.
      if (cancelledRef.current) return false;
      // Flush pending debounce before snapshotting — see CommentInput.
      const pendingMd = editorRef.current?.flushPendingUpdate?.();
      if (pendingMd != null) setDraft(draftKey, pendingMd);
      submittedEntryRef.current = useCommentDraftStore.getState().drafts[draftKey];
      const activeIds = collectActiveAttachmentIds(
        trimmed,
        [...(entry.attachments ?? []), ...pendingAttachments],
        // Body-referenced + retained-standalone only (MUL-5181): an upload the
        // user removed from the body is really unbound. Close-surviving
        // uploads are written back into the body by the settle handler.
        retainedStandaloneIds,
      );
      const attachmentsChanged = !sameIdSet(activeIds, (entry.attachments ?? []).map((a) => a.id));
      // Nothing changed — close the editor without a write. Accepted, so
      // onAccepted resets the edit state.
      if (trimmed === (entry.content ?? "").trim() && !attachmentsChanged) {
        return true;
      }
      const suppressAgentIds = [...suppressedAgentIds];
      try {
        await onEdit(
          entry.id,
          trimmed,
          activeIds,
          suppressAgentIds.length > 0 ? suppressAgentIds : undefined,
          initialContentBase,
        );
        setRevisionConflict(false);
        return true;
      } catch (err) {
        if (errorCode(err) === "revision_conflict") {
          setRevisionConflict(true);
        }
        toast.error(
          errorCode(err) === "revision_conflict"
            ? t(($) => $.revision.conflict)
            : err instanceof Error && err.message
            ? err.message
            : t(($) => $.comment.update_failed),
        );
        return false;
      }
    },
    onAccepted: () => {
      // Success may only consume the entry it submitted: edits made during the
      // save survive, and the editor then STAYS in edit mode on them.
      const lateMd = editorRef.current?.flushPendingUpdate?.();
      if (lateMd != null) setDraft(draftKey, lateMd);
      const store = useCommentDraftStore.getState();
      const live = store.drafts[draftKey];
      const untouched = live === undefined || live === submittedEntryRef.current;
      if (!editMountedRef.current) {
        if (untouched) store.clearDraft(draftKey);
        return;
      }
      if (!untouched) return;
      resetState();
    },
  });

  return {
    editing,
    saving,
    uploading: gate.uploading,
    onUploadingChange: gate.onUploadingChange,
    uploadingLabel: tEditor(($) => $.upload.in_progress),
    editorRef,
    editorAttachments,
    handleUpload,
    uploads,
    removeUpload,
    isDragOver,
    dropZoneProps,
    triggerPreview,
    content,
    suppressedAgentIds,
    toggleSuppressedAgent,
    draftKey,
    setDraft,
    setContent,
    clearDraft,
    initialValue,
    standaloneEditAttachments,
    retainedStandaloneIds,
    setRetainedStandaloneIds,
    startEdit,
    cancelEdit,
    saveEdit,
    revisionConflict,
    adoptServerVersion,
  };
}

function CommentRevisionConflict({
  serverContent,
  localContent,
  onKeepLocal,
  onUseServer,
  saving,
}: {
  serverContent: string;
  localContent: string;
  onKeepLocal: () => void;
  onUseServer: () => void;
  saving?: boolean;
}) {
  const { t } = useT("issues");
  return (
    <RevisionConflictCompare
      className="mt-2"
      title={t(($) => $.revision.compare_comment)}
      serverLabel={t(($) => $.revision.server_version)}
      localLabel={t(($) => $.revision.local_version)}
      serverValue={serverContent}
      localValue={localContent}
      serverAction={(
        <Button
          type="button"
          size="sm"
          variant="outline"
          onClick={onUseServer}
        >
          {t(($) => $.revision.use_server)}
        </Button>
      )}
      localAction={(
        <Button
          type="button"
          size="sm"
          variant="outline"
          disabled={saving}
          onClick={onKeepLocal}
        >
          {t(($) => $.revision.keep_local)}
        </Button>
      )}
    />
  );
}

// ---------------------------------------------------------------------------
// CommentMessage: one comment as a message in the issue conversation
// ---------------------------------------------------------------------------

export interface CommentMessageProps {
  issueId: string;
  entry: TimelineEntry;
  /** The message this one replies to, quoted above the body. */
  parent?: TimelineEntry;
  hasReplies?: boolean;
  /** True when this message resolves its thread (shows the green badge). */
  isResolution?: boolean;
  /** True while a deep link or a jump points at this message. */
  isHighlighted?: boolean;
  currentUserId?: string;
  /**
   * True when the current user is a workspace owner/admin and can therefore
   * moderate comments authored by anyone, as the backend already allows.
   */
  canModerate?: boolean;
  /** True when the issue belongs to an Agent or squad, so an ordinary comment
   *  is expected to reach one. */
  agentAssigned?: boolean;
  /** Set on the first message of an expanded resolved thread. */
  collapseRootId?: string;
  onCollapseThread?: (rootId: string) => void;
  /** Scroll to another message, loading history when it is not on screen. */
  onJumpToComment: (commentId: string) => void;
  onReply: (target: ReplyTarget) => void;
  onEdit: (commentId: string, content: string, attachmentIds: string[], suppressAgentIds?: string[], contentBase?: string) => Promise<void>;
  onDelete: (commentId: string) => void;
  onToggleReaction: (commentId: string, emoji: string) => void;
  onCreateSubIssue?: (commentId: string) => void;
  onPublishMilestone?: (commentId: string) => Promise<void>;
  onResolveToggle?: (commentId: string, resolved: boolean) => void;
}

function CommentMessageImpl({
  issueId,
  entry,
  parent,
  hasReplies,
  isResolution = false,
  isHighlighted = false,
  currentUserId,
  canModerate = false,
  agentAssigned = false,
  collapseRootId,
  onCollapseThread,
  onJumpToComment,
  onReply,
  onEdit,
  onDelete,
  onToggleReaction,
  onCreateSubIssue,
  onPublishMilestone,
  onResolveToggle,
}: CommentMessageProps) {
  const { t } = useT("issues");
  const timeAgo = useTimeAgo();
  const { getActorName } = useActorName();
  const folded = useCommentCollapseStore((s) => s.isCollapsed(issueId, entry.id));
  const toggleCollapse = useCommentCollapseStore((s) => s.toggle);
  const toggleFold = () => toggleCollapse(issueId, entry.id);

  const edit = useEditAttachmentState(issueId, entry, onEdit);

  const isOwn = entry.actor_type === "member" && entry.actor_id === currentUserId;
  const canEditEntry = isOwn || (canModerate && entry.actor_type === "member");
  const canDeleteEntry = isOwn || canModerate;
  const messageRef = useRef<HTMLDivElement>(null);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [publishing, setPublishing] = useState(false);

  async function publishMilestone() {
    if (!onPublishMilestone || publishing) return;
    setPublishing(true);
    const notice = toast.loading(t(($) => $.comment.publishing_milestone));
    try {
      await onPublishMilestone(entry.id);
      toast.success(t(($) => $.comment.milestone_published), { id: notice });
    } catch {
      toast.error(t(($) => $.comment.milestone_failed), { id: notice });
    } finally {
      setPublishing(false);
    }
  }

  const bodyRef = useRef<HTMLDivElement>(null);

  // People write on the right, agents and the system on the left.
  const fromMember = entry.actor_type === "member";
  const bubble = fromMember && !edit.editing;

  return (
    <div
      ref={messageRef}
      data-message-role={fromMember ? "user" : "agent"}
      className={cn(
        "group/message flex min-w-0 flex-col rounded-lg transition-colors duration-700 [overflow-wrap:anywhere]",
        fromMember && "items-end",
        isHighlighted && highlightedCommentBackgroundClass,
      )}
    >
      {collapseRootId && onCollapseThread && (
        <Button
          type="button"
          size="sm"
          variant="ghost"
          className="mb-1 self-start text-muted-foreground"
          onClick={() => onCollapseThread(collapseRootId)}
        >
          <ListChevronsDownUp aria-hidden />
          {t(($) => $.comment.resolve.collapse_thread_action)}
        </Button>
      )}
      <div className="mb-1 flex max-w-full items-center gap-2">
        <ActorAvatar actorType={entry.actor_type} actorId={entry.actor_id} size="sm" enableHoverCard showStatusDot />
        <span className="min-w-0 cursor-pointer truncate text-body font-medium">
          {getActorName(entry.actor_type, entry.actor_id)}
        </span>
        <Tooltip>
          <TooltipTrigger
            render={
              <span className="shrink-0 text-caption text-muted-foreground cursor-default">
                {timeAgo(entry.created_at)}
              </span>
            }
          />
          <TooltipContent side="top">
            {new Date(entry.created_at).toLocaleString()}
          </TooltipContent>
        </Tooltip>
        {isResolution && (
          <span className="shrink-0 text-caption font-medium text-success">
            {t(($) => $.comment.resolve.resolution_badge)}
          </span>
        )}
        <div className="flex shrink-0 items-center">
          <DropdownMenu>
            <DropdownMenuTrigger
              render={
                <Button
                  variant="ghost"
                  size="icon-xs"
                  className="text-muted-foreground"
                  aria-label={t(($) => $.comment.more_actions)}
                >
                  <MoreHorizontal className="h-4 w-4" aria-hidden />
                </Button>
              }
            />
            <DropdownMenuContent align="end">
              <DropdownMenuItem onClick={() => {
                void copyText(entry.content ?? "").then((ok) => {
                  if (ok) toast.success(t(($) => $.comment.copied_toast));
                });
              }}>
                <Copy className="h-3.5 w-3.5" />
                {t(($) => $.comment.copy_action)}
              </DropdownMenuItem>
              <DropdownMenuItem onClick={toggleFold}>
                <ListChevronsDownUp className="h-3.5 w-3.5" />
                {t(($) => $.comment.resolve.collapse)}
              </DropdownMenuItem>
              {onCreateSubIssue && entry.comment_type === "comment" && (
                <DropdownMenuItem onClick={() => onCreateSubIssue(entry.id)}>
                  <MessageSquarePlus className="h-3.5 w-3.5" aria-hidden />
                  {t(($) => $.source_context.create_action)}
                </DropdownMenuItem>
              )}
              {onPublishMilestone && (entry.comment_type === "comment" || entry.comment_type === "progress_update") && (
                <DropdownMenuItem disabled={publishing} onClick={publishMilestone}>
                  <Flag className="h-3.5 w-3.5" aria-hidden />
                  {t(($) => $.comment.publish_milestone)}
                </DropdownMenuItem>
              )}
              {onResolveToggle && (
                <>
                  <DropdownMenuSeparator />
                  {isResolution || (!entry.parent_id && entry.resolved_at) ? (
                    <DropdownMenuItem onClick={() => onResolveToggle(entry.id, false)}>
                      <RotateCcw className="h-3.5 w-3.5" />
                      {entry.parent_id
                        ? t(($) => $.comment.resolve.unresolve_action)
                        : t(($) => $.comment.resolve.unresolve_thread_action)}
                    </DropdownMenuItem>
                  ) : (
                    <DropdownMenuItem onClick={() => onResolveToggle(entry.id, true)}>
                      <CheckCircle2 className="h-3.5 w-3.5" />
                      {entry.parent_id ? t(($) => $.comment.resolve.resolve_with_comment_action) : t(($) => $.comment.resolve.resolve_thread_action)}
                    </DropdownMenuItem>
                  )}
                </>
              )}
              {(canEditEntry || canDeleteEntry) && (
                <>
                  <DropdownMenuSeparator />
                  {canEditEntry && (
                    <DropdownMenuItem onClick={edit.startEdit}>
                      <Pencil className="h-3.5 w-3.5" />
                      {t(($) => $.comment.edit_action)}
                    </DropdownMenuItem>
                  )}
                  {canEditEntry && canDeleteEntry && <DropdownMenuSeparator />}
                  {canDeleteEntry && (
                    <DropdownMenuItem onClick={() => setConfirmDelete(true)} variant="destructive">
                      <Trash2 className="h-3.5 w-3.5" />
                      {t(($) => $.comment.delete_action)}
                    </DropdownMenuItem>
                  )}
                </>
              )}
            </DropdownMenuContent>
          </DropdownMenu>
          <DeleteCommentDialog
            open={confirmDelete}
            onOpenChange={setConfirmDelete}
            onConfirm={() => void fadeBeforeDelete(messageRef.current, () => onDelete(entry.id))}
            hasReplies={hasReplies}
          />
        </div>
      </div>

      {parent && (
        <button
          type="button"
          onClick={() => onJumpToComment(parent.id)}
          className="mb-1 flex max-w-full items-center gap-1 text-left text-caption text-muted-foreground transition-colors hover:text-foreground"
        >
          <CornerDownRight aria-hidden className="size-3 shrink-0" />
          <span className="truncate">
            {getActorName(parent.actor_type, parent.actor_id)} · {commentPreview(parent.content ?? "").title || "…"}
          </span>
        </button>
      )}

      {edit.editing ? (
        <div
          {...edit.dropZoneProps}
          className="relative w-full rounded-lg border bg-card p-3"
          onKeyDown={(e) => { if (e.key === "Escape") edit.cancelEdit(); }}
        >
          <div className="text-body leading-relaxed">
            <CommentEditor
              ref={edit.editorRef}
              defaultValue={edit.initialValue}
              placeholder={t(($) => $.comment.edit_placeholder)}
              onUpdate={(md) => {
                edit.setContent(md);
                if (md.trim().length > 0) edit.setDraft(edit.draftKey, md);
                else edit.clearDraft(edit.draftKey);
              }}
              onSubmit={edit.saveEdit}
              onUploadFile={edit.handleUpload}
              onUploadingChange={edit.onUploadingChange}
              debounceMs={100}
              currentIssueId={issueId}
              attachments={edit.editorAttachments}
            />
          </div>
          {edit.revisionConflict ? (
            <CommentRevisionConflict
              serverContent={entry.content ?? ""}
              localContent={edit.content}
              onKeepLocal={() => void edit.saveEdit()}
              onUseServer={edit.adoptServerVersion}
              saving={edit.saving}
            />
          ) : null}
          {edit.standaloneEditAttachments.length > 0 && (
            <AttachmentList
              attachments={edit.standaloneEditAttachments}
              className="mt-2 max-w-full"
              onRemove={(attachmentId) =>
                edit.setRetainedStandaloneIds((ids) => {
                  const next = new Set(ids ?? []);
                  next.delete(attachmentId);
                  return next;
                })
              }
            />
          )}
          <div className="flex items-center justify-between gap-2 mt-2">
            <div className="min-w-0 flex-1">
              <CommentTriggerChips
                status={edit.triggerPreview.status}
                agents={edit.triggerPreview.agents}
                scheduleError={edit.triggerPreview.scheduleError}
                blocked={edit.triggerPreview.blocked}
                draftContent={edit.content}
                suppressedAgentIds={edit.suppressedAgentIds}
                onToggle={edit.toggleSuppressedAgent}
              />
            </div>
            <div className="flex shrink-0 items-center gap-2">
              <FileUploadButton
                size="sm"
                multiple
                onSelect={(file) => edit.editorRef.current?.uploadFile(file)}
              />
              <Button size="sm" variant="ghost" onClick={edit.cancelEdit} disabled={edit.saving}>{t(($) => $.comment.cancel_edit)}</Button>
              <Button
                size="sm"
                variant="outline"
                onClick={edit.saveEdit}
                disabled={edit.saving || edit.uploading}
                aria-disabled={edit.uploading || undefined}
                aria-busy={edit.uploading || undefined}
              >
                {edit.saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                {edit.uploading ? edit.uploadingLabel : t(($) => $.comment.save_action)}
              </Button>
            </div>
          </div>
          {edit.isDragOver && <FileDropOverlay />}
        </div>
      ) : folded ? (
        <button
          type="button"
          aria-expanded={false}
          onClick={toggleFold}
          className="flex max-w-full items-center gap-1.5 rounded-md bg-muted/45 px-3 py-1.5 text-left text-body text-muted-foreground transition-colors hover:bg-muted"
        >
          <ChevronRight aria-hidden className="size-3.5 shrink-0" />
          <span className="truncate">{commentPreview(entry.content ?? "").title || "…"}</span>
        </button>
      ) : (
        <>
          <div
            className={cn(
              "min-w-0 text-body leading-relaxed text-foreground",
              bubble ? "max-w-[85%] rounded-2xl bg-muted px-3.5 py-2" : "w-full",
            )}
          >
            <div ref={bodyRef}>
              <ReadonlyContent content={entry.content ?? ""} attachments={entry.attachments} />
            </div>
            <AttachmentList attachments={entry.attachments} content={entry.content} className="mt-1.5" />
          </div>
          {isOwn && (entry.comment_type ?? "comment") === "comment" && (
            <CommentDeliveryStatus
              issueId={issueId}
              entry={entry}
              agentExpected={agentAssigned || parent?.actor_type === "agent"}
            />
          )}
          {retryableAgentFailureComment(entry) && (
            <TaskCommentRetryButton
              issueId={issueId}
              taskId={entry.source_task_id}
              className="mt-2"
            />
          )}
          <div className="mt-1 flex max-w-full flex-wrap items-center gap-1">
            <ReactionBar
              reactions={entry.reactions ?? []}
              currentUserId={currentUserId}
              onToggle={(emoji) => onToggleReaction(entry.id, emoji)}
              getActorName={getActorName}
            />
            <Button
              type="button"
              size="xs"
              variant="ghost"
              className="text-muted-foreground"
              // Keep a mouse selection intact until click reads it.
              onMouseDown={(event) => { if (event.button === 0) event.preventDefault(); }}
              onClick={() => {
                const body = bodyRef.current;
                const selection = window.getSelection();
                const excerpt = selection && !selection.isCollapsed &&
                  body?.contains(selection.anchorNode) && body.contains(selection.focusNode)
                  ? selection.toString().trim() : "";
                if (excerpt) selection?.removeAllRanges();
                onReply({
                  parentId: entry.id,
                  author: getActorName(entry.actor_type, entry.actor_id),
                  text: excerpt || body?.innerText?.trim() || entry.content || "…",
                  isExcerpt: !!excerpt,
                });
              }}
            >
              <Reply aria-hidden />
              {t(($) => $.reply.action)}
            </Button>
          </div>
        </>
      )}
    </div>
  );
}

// Memoized so a long conversation does not re-render every message on each
// realtime event. The parent keeps every callback and entry reference stable.
export const CommentMessage = Object.assign(memo(CommentMessageImpl), { Arrivals: CommentArrivals });
