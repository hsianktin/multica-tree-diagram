"use client";

import { useEffect, useId, useMemo, useRef, useState } from "react";
import { toast } from "sonner";
import { ArrowUp, X } from "lucide-react";
import { api } from "@multica/core/api";
import { useFileUpload } from "@multica/core/hooks/use-file-upload";
import type { Attachment } from "@multica/core/types";
import { FileUploadButton } from "@multica/ui/components/common/file-upload-button";
import { useAuthStore } from "@multica/core/auth";
import { useSteerProject } from "@multica/core/projects/mutations";
import { useResearchHistory, type ResearchHistoryScope } from "@multica/core/projects/research-history";
import { useResearchDraftStore, useResearchSendStore } from "@multica/core/projects/research-draft-store";
import { createSafeId } from "@multica/core/utils";
import { Button } from "@multica/ui/components/ui/button";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useT } from "../../i18n";
import { RichContent } from "../../rich-content";

function useResearchSendKey(scope: ResearchHistoryScope) {
  const userId = useAuthStore((state) => state.user?.id);
  return { userId, key: JSON.stringify([userId, scope.workspaceId, scope.projectId, scope.nodeId]) };
}

function saveResearchDraft(key: string, content: string) {
  const { draft, setDraft } = useResearchDraftStore.getState();
  if ((draft.messages[key] ?? "") === content) return;
  const { [key]: _, ...remaining } = draft.messages;
  setDraft({ messages: content ? { ...remaining, [key]: content } : remaining });
}

function useResearchSender(scope: ResearchHistoryScope) {
  const { t } = useT("projects");
  const { key, userId } = useResearchSendKey(scope);
  const pending = useResearchSendStore((state) => state.sends[key]);
  const { mutateAsync: steer } = useSteerProject(scope.workspaceId, scope.projectId);

  async function send(onSend: () => void, draft?: { content: string; attachments: Attachment[] }) {
    const { sends, setSend } = useResearchSendStore.getState();
    const previous = sends[key];
    if (!userId || previous?.status === "sending" || (draft && previous)) return;
    const message = !draft ? previous?.message : {
      id: createSafeId(),
      workspace_id: scope.workspaceId,
      project_id: scope.projectId,
      node_id: scope.nodeId,
      actor_user_id: userId,
      source_node_id: null,
      role: "user",
      tag: "",
      content: draft.content,
      attachments: draft.attachments.length ? draft.attachments : undefined,
      synced_to_main: false,
      created_at: new Date().toISOString(),
    };
    if (!message || !isValidContent(message.content, !!message.attachments?.length)) return;
    setSend(key, { message, status: "sending" });
    onSend();
    try {
      const { manager_delivery: delivery } = await steer({ nodeId: scope.nodeId, messageId: message.id, content: message.content, attachmentIds: message.attachments?.map((attachment) => attachment.id) });
      setSend(key, undefined);
      if (delivery) {
        const notice = scope.nodeId
          ? t(($) => $.tree.conversation.node_delivery[delivery])
          : t(($) => $.tree.conversation.delivery[delivery]);
        if (delivery === "unassigned") toast.info(notice);
        else toast.success(notice);
      }
    } catch (error) {
      setSend(key, { message, status: "failed", error: error instanceof Error ? error.message : undefined });
    }
  }

  return { key, pending, send, dismiss: () => useResearchSendStore.getState().setSend(key, undefined) };
}

export function useUnlinkedResearchHistory(scope: ResearchHistoryScope): ReturnType<typeof useResearchHistory> {
  const { key } = useResearchSendKey(scope);
  const pending = useResearchSendStore((state) => state.sends[key]);
  const pendingRows = useMemo(() => pending ? [pending] : undefined, [pending]);
  const history = useResearchHistory(scope, pendingRows);
  const saved = history.research.history.data?.rows;
  useEffect(() => {
    const { sends, setSend } = useResearchSendStore.getState();
    const current = sends[key];
    if (current?.status === "failed" && saved?.some((row) => row.position.id === current.message.id)) {
      setSend(key, undefined);
    }
  }, [pending, key, saved]);
  return history;
}

function isValidContent(content: string, hasAttachments: boolean) {
  return (!!content || hasAttachments) && new TextEncoder().encode(content).length <= 64 * 1024 && !content.includes("\0");
}


export function ResearchChatInput({ scope, target, onSend, autoFocus, onFocused }: { scope: ResearchHistoryScope; target?: string; onSend: () => void; autoFocus?: boolean; onFocused?: () => void }) {
  const { t } = useT("projects");
  const { t: editor } = useT("editor");
  const { key, pending, send } = useResearchSender(scope);
  const saved = useResearchDraftStore((state) => state.draft.messages[key] ?? "");
  const [edit, setEdit] = useState<string>();
  const draft = edit ?? saved;
  const draftEdit = useRef<string | undefined>(undefined);
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useEffect(() => {
    function flush() {
      clearTimeout(timer.current);
      if (draftEdit.current !== undefined) saveResearchDraft(key, draftEdit.current);
    }
    window.addEventListener("pagehide", flush);
    return () => {
      window.removeEventListener("pagehide", flush);
      flush();
    };
  }, [key]);
  function setDraft(content: string) {
    draftEdit.current = content;
    setEdit(content);
    clearTimeout(timer.current);
    timer.current = setTimeout(() => saveResearchDraft(key, content), 250);
  }

  const [attachments, setAttachments] = useState<Attachment[]>([]);
  const activeUploads = useRef(0);
  const { uploading, uploadWithToast } = useFileUpload(api, (error, file) => {
    toast.error(editor(($) => $.upload.failed, { filename: file.name, reason: error.message }));
  });
  async function upload(file: File) {
    activeUploads.current++;
    try {
      const attachment = await uploadWithToast(file);
      if (attachment) setAttachments((current) => [...current, attachment]);
    } finally {
      activeUploads.current--;
    }
  }
  const id = useId();
  const [preview, setPreview] = useState(false);
  const content = draft.trim();
  const canSend = isValidContent(content, attachments.length > 0);
  const invalid = !!content && !canSend;
  return (
    <form data-testid="research-comment-composer" onSubmit={(event) => {
      event.preventDefault();
      if (uploading || activeUploads.current > 0) return;
      void send(() => {
        setDraft("");
        saveResearchDraft(key, "");
        setAttachments([]);
        setPreview(false);
        onSend();
      }, { content, attachments });
    }}>
      <div className="rounded-lg border border-surface-border bg-surface p-2 focus-within:border-brand">
        <div className="flex items-center justify-between gap-2">
          <label htmlFor={id} className="truncate px-1 text-caption font-medium">
            {target ? t(($) => $.tree.conversation.node_target, { title: target }) : t(($) => $.tree.conversation.main_target)}
          </label>
          {content && <Button type="button" size="sm" variant="ghost" aria-pressed={preview} onClick={() => setPreview(!preview)}>
            {preview ? t(($) => $.home.edit) : t(($) => $.tree.inspector.preview)}
          </Button>}
        </div>
        <div className="flex items-end gap-2">
          {preview && <div className="max-h-40 min-w-0 flex-1 overflow-auto p-2"><RichContent density="compact" content={draft} /></div>}
          <Textarea
            hidden={preview}
            autoFocus={autoFocus}
            onFocus={onFocused}
            id={id}
            value={draft}
            rows={2}
            className="min-h-12 max-h-28 resize-none border-0 px-1 focus-visible:ring-0 dark:bg-transparent"
            placeholder={t(($) => $.tree.conversation.placeholder)}
            aria-invalid={invalid || undefined}
            aria-describedby={invalid ? `${id}-error` : undefined}
            onChange={(event) => setDraft(event.currentTarget.value)}
            onKeyDown={(event) => {
              if (event.key === "Enter" && (event.ctrlKey || event.metaKey) && !event.nativeEvent.isComposing) {
                event.preventDefault();
                event.currentTarget.form?.requestSubmit();
              }
            }}
          />
          <FileUploadButton onSelect={(file) => void upload(file)} disabled={!!pending} multiple />
          <Button type="submit" size="icon" className="rounded-full" aria-label={t(($) => $.tree.conversation.send)} disabled={!canSend || uploading || !!pending}>
            <ArrowUp />
          </Button>
        </div>
        {uploading && <p role="status" className="px-1 text-caption">{editor(($) => $.upload.in_progress)}</p>}
        {attachments.length > 0 && (
          <ul className="mt-2 flex flex-wrap gap-2">
            {attachments.map((attachment) => (
              <li key={attachment.id} className="flex max-w-full items-center gap-1 rounded border px-2 text-caption">
                <span className="truncate">{attachment.filename}</span>
                <Button type="button" variant="ghost" size="icon-xs"
                  aria-label={`${editor(($) => $.attachment.remove)} ${attachment.filename}`}
                  onClick={() => setAttachments((current) => current.filter((file) => file.id !== attachment.id))}>
                  <X />
                </Button>
              </li>
            ))}
          </ul>
        )}
      </div>
      {invalid && <p id={`${id}-error`} className="mt-1 text-caption text-destructive">{t(($) => $.tree.conversation.invalid_content)}</p>}
    </form>
  );
}

export function ResearchSendStatus({ scope, onSend }: { scope: ResearchHistoryScope; onSend: () => void }) {
  const { t } = useT("projects");
  const { pending, send, dismiss } = useResearchSender(scope);
  if (!pending) return null;
  if (pending.status === "sending") {
    return <p role="status" className="mt-1 text-caption text-muted-foreground">{t(($) => $.tree.conversation.sending)}</p>;
  }
  return (
    <div className="mt-1 flex flex-wrap items-center gap-2 text-caption text-destructive" role="alert">
      {pending.error ?? t(($) => $.tree.conversation.send_error)}
      <Button size="sm" variant="outline" onClick={() => void send(onSend)}>{t(($) => $.tree.retry)}</Button>
      <Button size="sm" variant="ghost" onClick={dismiss}>{t(($) => $.tree.conversation.dismiss)}</Button>
    </div>
  );
}
