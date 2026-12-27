"use client";

import { useEffect, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { Bot, History, MessageSquare, Pencil, UserMinus } from "lucide-react";
import type { Project } from "@multica/core/types";
import { ApiError } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { agentListOptions, memberListOptions } from "@multica/core/workspace/queries";
import { useActorName } from "@multica/core/workspace/hooks";
import {
  projectManagerMemoryOptions,
  projectManagerRevisionsOptions,
} from "@multica/core/projects/queries";
import {
  useSaveProjectManagerMemory,
  useSetProjectManager,
} from "@multica/core/projects/mutations";
import { cn } from "@multica/ui/lib/utils";
import { Button } from "@multica/ui/components/ui/button";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { Input } from "@multica/ui/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { ActorAvatar } from "../../common/actor-avatar";
import { ReadonlyContent } from "../../editor";
import { useT } from "../../i18n";
import { useTimeAgo } from "../../i18n/use-time-ago";
import { matchesPinyin } from "../../editor/extensions/pinyin-match";

const MEMORY_MAX_BYTES = 64 * 1024;

/** Owners and admins manage the project manager; other members only see it. */
function useIsWorkspaceAdmin(wsId: string): boolean {
  const userId = useAuthStore((s) => s.user?.id);
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  return useMemo(() => {
    const role = members.find((m) => m.user_id === userId)?.role;
    return role === "owner" || role === "admin";
  }, [members, userId]);
}

export function ProjectManagerMemoryButton({ wsId, projectId }: { wsId: string; projectId: string }) {
  const { t } = useT("projects");
  const isAdmin = useIsWorkspaceAdmin(wsId);
  const [memoryOpen, setMemoryOpen] = useState(false);

  if (!isAdmin) return null;

  return (
    <>
      <Button variant="outline" size="sm" onClick={() => setMemoryOpen(true)}>
        <History className="size-3.5" />
        {t(($) => $.manager.memory_title)}
      </Button>
      <MemoryDialog wsId={wsId} projectId={projectId} open={memoryOpen} onOpenChange={setMemoryOpen} />
    </>
  );
}

/**
 * The value cell of the Manager property row: the current manager agent, and
 * for owners/admins a searchable picker to assign, replace or remove it, the
 * same interaction as the Lead row.
 */
export function ProjectManagerProperty({ wsId, project, onOpenManager }: { wsId: string; project: Project; onOpenManager: () => void }) {
  const { t } = useT("projects");
  const isAdmin = useIsWorkspaceAdmin(wsId);
  return (
    <span className="inline-flex min-w-0 items-center gap-1">
      <ManagerPicker wsId={wsId} project={project} editable={isAdmin} />
      {project.manager_issue_id && (
        <button type="button" className="rounded p-1 text-muted-foreground hover:bg-accent hover:text-foreground" onClick={onOpenManager} aria-label={t(($) => $.manager.open_log)}>
          <MessageSquare className="size-3.5" />
        </button>
      )}
    </span>
  );
}

function ManagerPicker({ wsId, project, editable }: { wsId: string; project: Project; editable: boolean }) {
  const { t } = useT("projects");
  const { getActorName } = useActorName();
  const { data: agents = [] } = useQuery(agentListOptions(wsId));
  const setManager = useSetProjectManager();
  const [pickerOpen, setPickerOpen] = useState(false);
  const [filter, setFilter] = useState("");
  const managerId = project.manager_agent_id ?? null;
  const candidates = useMemo(
    () => agents.filter((a) => !a.archived_at && (!filter || matchesPinyin(a.name, filter))),
    [agents, filter],
  );

  const choose = (agentId: string | null) => {
    setPickerOpen(false);
    setFilter("");
    setManager.mutate(
      { projectId: project.id, managerAgentId: agentId },
      {
        onSuccess: () => toast.success(agentId ? t(($) => $.manager.assigned) : t(($) => $.manager.cleared)),
        onError: (err) => toast.error(err instanceof Error ? err.message : t(($) => $.manager.assign_failed)),
      },
    );
  };

  const current = managerId ? (
    <>
      <ActorAvatar actorType="agent" actorId={managerId} size="sm" enableHoverCard showStatusDot />
      <span className="truncate">{getActorName("agent", managerId)}</span>
    </>
  ) : (
    <span className="text-muted-foreground">{t(($) => $.manager.none)}</span>
  );

  return (
    <>
      {!editable ? (
        <span className="inline-flex min-w-0 items-center gap-1.5 text-caption">{current}</span>
      ) : (
        <Popover open={pickerOpen} onOpenChange={(v) => { setPickerOpen(v); if (!v) setFilter(""); }}>
          <PopoverTrigger
            render={
              <button
                type="button"
                disabled={setManager.isPending}
                aria-label={t(($) => $.manager.change)}
                className="inline-flex min-w-0 items-center gap-1.5 text-caption hover:text-foreground transition-colors"
              >
                {current}
              </button>
            }
          />
          <PopoverContent align="start" className="w-52 p-0">
            <div className="px-2 py-1.5 border-b">
              <input
                type="text"
                value={filter}
                onChange={(e) => setFilter(e.target.value)}
                placeholder={t(($) => $.manager.search_placeholder)}
                className="w-full bg-transparent text-body placeholder:text-muted-foreground outline-none"
              />
            </div>
            <div className="p-1 max-h-60 overflow-y-auto">
              {managerId && (
                <button
                  type="button"
                  onClick={() => choose(null)}
                  className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-body hover:bg-accent transition-colors"
                >
                  <UserMinus className="h-3.5 w-3.5 text-muted-foreground" />
                  <span className="text-muted-foreground">{t(($) => $.manager.remove)}</span>
                </button>
              )}
              {candidates.map((a) => (
                <button
                  type="button"
                  key={a.id}
                  onClick={() => choose(a.id)}
                  className={cn(
                    "flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-body hover:bg-accent transition-colors",
                    a.id === managerId && "font-medium",
                  )}
                >
                  <ActorAvatar actorType="agent" actorId={a.id} size="sm" showStatusDot />
                  <span className="truncate">{a.name}</span>
                </button>
              ))}
              {candidates.length === 0 && (
                <div className="px-2 py-3 text-center text-body text-muted-foreground">{t(($) => $.lead.no_results)}</div>
              )}
            </div>
            {!managerId && (
              <p className="border-t px-3 py-2 text-caption text-muted-foreground">{t(($) => $.manager.empty_hint)}</p>
            )}
          </PopoverContent>
        </Popover>
      )}
    </>
  );
}

function EditorLabel({ type, id }: { type: "member" | "agent" | null; id: string | null }) {
  const { getActorName } = useActorName();
  if (!type || !id) return null;
  return (
    <span className="inline-flex min-w-0 items-center gap-1">
      <ActorAvatar actorType={type} actorId={id} size="xs" />
      <span className="truncate">{getActorName(type, id)}</span>
    </span>
  );
}

function MemoryDialog({
  wsId,
  projectId,
  open,
  onOpenChange,
}: {
  wsId: string;
  projectId: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("projects");
  const timeAgo = useTimeAgo();
  const [viewRevision, setViewRevision] = useState<number | null>(null);
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState("");
  const [note, setNote] = useState("");
  const [baseRevision, setBaseRevision] = useState(0);
  const [conflict, setConflict] = useState(false);
  const latest = useQuery({ ...projectManagerMemoryOptions(wsId, projectId), enabled: open });
  const historical = useQuery({
    ...projectManagerMemoryOptions(wsId, projectId, viewRevision ?? undefined),
    enabled: open && viewRevision !== null,
  });
  const revisions = useQuery({ ...projectManagerRevisionsOptions(wsId, projectId), enabled: open });
  const save = useSaveProjectManagerMemory();

  useEffect(() => {
    if (!open) {
      setEditing(false);
      setViewRevision(null);
      setConflict(false);
    }
  }, [open]);

  const shown = viewRevision !== null ? historical.data : latest.data;
  const draftBytes = useMemo(() => new TextEncoder().encode(draft).length, [draft]);

  const startEdit = () => {
    setDraft(latest.data?.body ?? "");
    setBaseRevision(latest.data?.revision ?? 0);
    setNote("");
    setConflict(false);
    setViewRevision(null);
    setEditing(true);
  };

  const submit = () => {
    save.mutate(
      { projectId, expected_revision: baseRevision, body: draft, note: note.trim() || undefined },
      {
        onSuccess: () => {
          setEditing(false);
          toast.success(t(($) => $.manager.saved));
        },
        onError: (err) => {
          if (err instanceof ApiError && err.status === 409) {
            setConflict(true);
            return;
          }
          toast.error(err instanceof Error ? err.message : t(($) => $.manager.save_failed));
        },
      },
    );
  };

  // Keep the draft and rebase it on the latest revision; the user merges by hand.
  const rebase = async () => {
    const fresh = await latest.refetch();
    setBaseRevision(fresh.data?.revision ?? 0);
    setConflict(false);
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-4xl">
        <DialogHeader>
          <DialogTitle>{t(($) => $.manager.memory_title)}</DialogTitle>
          <DialogDescription>{t(($) => $.manager.memory_description)}</DialogDescription>
        </DialogHeader>
        <div className="flex min-h-0 flex-col gap-4 sm:flex-row">
          <div className="flex min-w-0 flex-1 flex-col gap-2">
            {editing ? (
              <>
                {conflict && (
                  <div className="rounded-md border border-destructive/40 bg-destructive/5 px-3 py-2 text-caption">
                    <p>{t(($) => $.manager.conflict)}</p>
                    <Button variant="outline" size="sm" className="mt-2" onClick={rebase}>
                      {t(($) => $.manager.conflict_rebase)}
                    </Button>
                    {latest.data && (
                      <details className="mt-2">
                        <summary className="cursor-pointer text-muted-foreground">
                          {t(($) => $.manager.conflict_show_latest, { revision: latest.data.revision })}
                        </summary>
                        <pre className="mt-1 max-h-40 overflow-auto whitespace-pre-wrap text-caption">{latest.data.body}</pre>
                      </details>
                    )}
                  </div>
                )}
                <Textarea
                  value={draft}
                  onChange={(e) => setDraft(e.target.value)}
                  aria-label={t(($) => $.manager.memory_title)}
                  className="min-h-[50vh] font-mono text-caption"
                />
                <div className="flex flex-wrap items-center gap-2">
                  <Input
                    value={note}
                    maxLength={500}
                    onChange={(e) => setNote(e.target.value)}
                    placeholder={t(($) => $.manager.note_placeholder)}
                    className="min-w-0 flex-1"
                  />
                  <span className={cn("text-caption tabular-nums", draftBytes > MEMORY_MAX_BYTES ? "text-destructive" : "text-muted-foreground")}>
                    {t(($) => $.manager.size, { used: Math.ceil(draftBytes / 1024) })}
                  </span>
                  <Button variant="ghost" size="sm" onClick={() => setEditing(false)}>
                    {t(($) => $.manager.cancel)}
                  </Button>
                  <Button size="sm" disabled={save.isPending || conflict || draftBytes > MEMORY_MAX_BYTES} onClick={submit}>
                    {t(($) => $.manager.save)}
                  </Button>
                </div>
              </>
            ) : (
              <>
                <div className="flex flex-wrap items-center gap-2 text-caption text-muted-foreground">
                  {shown && shown.revision > 0 ? (
                    <>
                      <span className="tabular-nums">{t(($) => $.manager.revision, { revision: shown.revision })}</span>
                      <EditorLabel type={shown.editor_type} id={shown.editor_id} />
                      {shown.created_at && <span>{timeAgo(shown.created_at)}</span>}
                      {shown.note && <span className="truncate">— {shown.note}</span>}
                    </>
                  ) : (
                    <span>{t(($) => $.manager.memory_empty)}</span>
                  )}
                  <span className="ml-auto flex gap-2">
                    {viewRevision !== null && (
                      <Button variant="ghost" size="sm" onClick={() => setViewRevision(null)}>
                        {t(($) => $.manager.back_to_latest)}
                      </Button>
                    )}
                    <Button variant="outline" size="sm" onClick={startEdit}>
                      <Pencil className="size-3.5" />
                      {t(($) => $.manager.edit)}
                    </Button>
                  </span>
                </div>
                <div className="max-h-[60vh] min-h-40 overflow-y-auto rounded-md border px-4 py-3">
                  {shown && shown.body ? (
                    <ReadonlyContent content={shown.body} />
                  ) : (
                    <p className="text-body text-muted-foreground">{t(($) => $.manager.memory_empty_body)}</p>
                  )}
                </div>
              </>
            )}
          </div>
          <div className="w-full shrink-0 sm:w-60">
            <div className="mb-2 flex items-center gap-1.5 text-caption font-medium">
              <History className="size-3.5" />
              {t(($) => $.manager.history)}
            </div>
            <div className="max-h-[60vh] space-y-0.5 overflow-y-auto">
              {(revisions.data?.revisions ?? []).map((r) => {
                const active = (viewRevision ?? latest.data?.revision) === r.revision && !editing;
                return (
                  <button
                    type="button"
                    key={r.revision}
                    disabled={editing}
                    onClick={() => setViewRevision(r.revision === latest.data?.revision ? null : r.revision)}
                    className={cn(
                      "flex w-full flex-col gap-0.5 rounded-md px-2 py-1.5 text-left text-caption transition-colors hover:bg-accent disabled:opacity-50",
                      active && "bg-accent font-medium",
                    )}
                  >
                    <span className="flex items-center gap-1.5">
                      <span className="tabular-nums">#{r.revision}</span>
                      {r.editor_type === "agent" && <Bot className="size-3 text-muted-foreground" />}
                      <EditorLabel type={r.editor_type} id={r.editor_id} />
                    </span>
                    <span className="text-muted-foreground">{timeAgo(r.created_at)}</span>
                    {r.note && <span className="line-clamp-2 text-muted-foreground">{r.note}</span>}
                  </button>
                );
              })}
              {revisions.data && revisions.data.revisions.length === 0 && (
                <p className="px-2 text-caption text-muted-foreground">{t(($) => $.manager.history_empty)}</p>
              )}
            </div>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}
