"use client";

import { useState } from "react";
import { Link2, Pencil, Server, StickyNote, Trash2 } from "lucide-react";
import type {
  CreateProjectResourceRequest,
  HostResourceRef,
  LinkResourceRef,
  NoteResourceRef,
  ProjectResource,
  UpdateProjectResourceRequest,
} from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import { useT } from "../../i18n";

// Resources that are not code: links (docs, dashboards, services), notes
// (standing instructions every agent in the project reads) and hosts
// (machines agents may use). Agents see all three in their task brief.

export type ResourceKind = "link" | "note" | "host";

export function isLinkRef(
  r: ProjectResource,
): r is ProjectResource & { resource_ref: LinkResourceRef } {
  return r.resource_type === "link";
}

export function isNoteRef(
  r: ProjectResource,
): r is ProjectResource & { resource_ref: NoteResourceRef } {
  return r.resource_type === "note";
}

export function isHostRef(
  r: ProjectResource,
): r is ProjectResource & { resource_ref: HostResourceRef } {
  return r.resource_type === "host";
}

/** `user@host`, or the bare host. */
export function hostTarget(ref: HostResourceRef): string {
  return ref.user ? `${ref.user}@${ref.host}` : ref.host;
}

/** First line of a note, for a one-line row. */
export function noteTitle(r: ProjectResource & { resource_ref: NoteResourceRef }): string {
  if (r.label) return r.label;
  const first = (r.resource_ref.text ?? "").trim().split("\n")[0] ?? "";
  return first.length > 80 ? `${first.slice(0, 80)}…` : first;
}

function linkDisplay(r: ProjectResource & { resource_ref: LinkResourceRef }): string {
  if (r.label) return r.label;
  try {
    const u = new URL(r.resource_ref.url);
    return `${u.host}${u.pathname === "/" ? "" : u.pathname}`;
  } catch {
    return r.resource_ref.url;
  }
}

function RemoveButton({ onRemove }: { onRemove: () => void }) {
  const { t } = useT("projects");
  return (
    <button
      type="button"
      onClick={onRemove}
      className="opacity-0 group-hover:opacity-100 focus-visible:opacity-100 transition-opacity rounded-sm p-0.5 hover:bg-accent"
      title={t(($) => $.resources.remove_tooltip)}
    >
      <Trash2 className="size-3 text-muted-foreground" />
    </button>
  );
}

function EditButton({
  resource,
  onUpdate,
}: {
  resource: ProjectResource;
  onUpdate: (data: UpdateProjectResourceRequest) => Promise<boolean>;
}) {
  const { t } = useT("projects");
  const [open, setOpen] = useState(false);
  const kind = resource.resource_type as ResourceKind;
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <button
            type="button"
            className="opacity-0 group-hover:opacity-100 focus-visible:opacity-100 data-[popup-open]:opacity-100 transition-opacity rounded-sm p-0.5 hover:bg-accent"
            title={t(($) => $.resources.kind_edit_tooltip)}
          >
            <Pencil className="size-3 text-muted-foreground" />
          </button>
        }
      />
      <PopoverContent align="end" className="w-80 p-2">
        <KindResourceForm
          kind={kind}
          initial={resource}
          onSubmit={async (req) => {
            // Label goes as "" when emptied so the server clears it.
            const ok = await onUpdate({ resource_ref: req.resource_ref, label: req.label ?? "" });
            if (ok) setOpen(false);
            return ok;
          }}
        />
      </PopoverContent>
    </Popover>
  );
}

export function KindResourceRow({
  resource,
  onRemove,
  onUpdate,
}: {
  resource: ProjectResource;
  onRemove: () => void;
  onUpdate: (data: UpdateProjectResourceRequest) => Promise<boolean>;
}) {
  const editButton = <EditButton resource={resource} onUpdate={onUpdate} />;
  if (isLinkRef(resource)) {
    const ref = resource.resource_ref;
    const tooltip = [ref.url, ref.kind, ref.note].filter(Boolean).join("\n");
    return (
      <div className="flex items-center gap-2 text-caption group">
        <Link2 className="size-3.5 text-muted-foreground shrink-0" />
        <Tooltip>
          <TooltipTrigger
            render={
              <a
                href={ref.url}
                target="_blank"
                rel="noopener noreferrer"
                className="truncate flex-1 hover:underline"
              >
                {linkDisplay(resource)}
              </a>
            }
          />
          <TooltipContent side="top" className="whitespace-pre-line">
            {tooltip}
          </TooltipContent>
        </Tooltip>
        {ref.kind && (
          <span className="shrink-0 text-micro text-muted-foreground">{ref.kind}</span>
        )}
        {editButton}
        <RemoveButton onRemove={onRemove} />
      </div>
    );
  }

  if (isNoteRef(resource)) {
    return (
      <div className="flex items-center gap-2 text-caption group">
        <StickyNote className="size-3.5 text-muted-foreground shrink-0" />
        <Tooltip>
          <TooltipTrigger
            render={<span className="truncate flex-1">{noteTitle(resource)}</span>}
          />
          <TooltipContent
            side="top"
            className="max-w-80 max-h-64 overflow-y-auto whitespace-pre-wrap text-left"
          >
            {resource.resource_ref.text}
          </TooltipContent>
        </Tooltip>
        {editButton}
        <RemoveButton onRemove={onRemove} />
      </div>
    );
  }

  if (isHostRef(resource)) {
    const ref = resource.resource_ref;
    const tooltip = [
      `ssh ${hostTarget(ref)}`,
      ref.workdir ? ref.workdir : null,
      ref.note ? ref.note : null,
    ]
      .filter(Boolean)
      .join("\n");
    return (
      <div className="flex items-center gap-2 text-caption group">
        <Server className="size-3.5 text-muted-foreground shrink-0" />
        <Tooltip>
          <TooltipTrigger
            render={
              <span className="truncate flex-1">
                {resource.label || hostTarget(ref)}
              </span>
            }
          />
          <TooltipContent side="top" className="whitespace-pre-line font-mono">
            {tooltip}
          </TooltipContent>
        </Tooltip>
        {editButton}
        <RemoveButton onRemove={onRemove} />
      </div>
    );
  }

  return null;
}

const inputClass =
  "h-7 w-full rounded-md border bg-transparent px-2 text-caption outline-none placeholder:text-muted-foreground focus-visible:ring-1 focus-visible:ring-ring";

/**
 * Add form for one non-code resource kind. Builds the create request; the
 * server normalises and validates it, and its error message is what the caller
 * shows when the save fails.
 */
/** Form field values for a stored resource, for editing it. */
function initialFields(r: ProjectResource | undefined) {
  const empty = { label: r?.label ?? "", primary: "", secondary: "", note: "" };
  if (!r) return empty;
  if (isLinkRef(r)) {
    const ref = r.resource_ref;
    return { ...empty, primary: ref.url ?? "", secondary: ref.kind ?? "", note: ref.note ?? "" };
  }
  if (isNoteRef(r)) return { ...empty, primary: r.resource_ref.text ?? "" };
  if (isHostRef(r)) {
    const ref = r.resource_ref;
    return { ...empty, primary: hostTarget(ref), secondary: ref.workdir ?? "", note: ref.note ?? "" };
  }
  return empty;
}

export function KindResourceForm({
  kind,
  initial,
  onSubmit,
}: {
  kind: ResourceKind;
  /** Set when editing: the form starts from this resource and saves over it. */
  initial?: ProjectResource;
  onSubmit: (req: CreateProjectResourceRequest) => Promise<boolean>;
}) {
  const { t } = useT("projects");
  const start = initialFields(initial);
  const [label, setLabel] = useState(start.label);
  const [primary, setPrimary] = useState(start.primary);
  const [secondary, setSecondary] = useState(start.secondary);
  const [note, setNote] = useState(start.note);
  const [submitting, setSubmitting] = useState(false);

  const build = (): CreateProjectResourceRequest | null => {
    const main = primary.trim();
    if (!main) return null;
    const optional = (v: string) => (v.trim() ? v.trim() : undefined);
    const base = { label: optional(label) };
    switch (kind) {
      case "link":
        return {
          ...base,
          resource_type: "link",
          resource_ref: { url: main, kind: optional(secondary), note: optional(note) },
        };
      case "note":
        return { ...base, resource_type: "note", resource_ref: { text: main } };
      case "host": {
        const [user, host] = main.includes("@") ? main.split("@", 2) : [undefined, main];
        return {
          ...base,
          resource_type: "host",
          resource_ref: {
            host: host ?? main,
            user: optional(user ?? ""),
            workdir: optional(secondary),
            note: optional(note),
          },
        };
      }
    }
  };

  const handle = async (e: React.FormEvent) => {
    e.preventDefault();
    const req = build();
    if (!req) return;
    setSubmitting(true);
    try {
      if ((await onSubmit(req)) && !initial) {
        setLabel("");
        setPrimary("");
        setSecondary("");
        setNote("");
      }
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <form onSubmit={handle} className="space-y-1.5">
      {kind === "note" ? (
        <>
          <input
            value={label}
            onChange={(e) => setLabel(e.target.value)}
            placeholder={t(($) => $.resources.kind_note_title_placeholder)}
            aria-label={t(($) => $.resources.kind_note_title_placeholder)}
            className={inputClass}
          />
          <textarea
            value={primary}
            onChange={(e) => setPrimary(e.target.value)}
            placeholder={t(($) => $.resources.kind_note_text_placeholder)}
            aria-label={t(($) => $.resources.kind_note_text_placeholder)}
            rows={5}
            className="w-full resize-y rounded-md border bg-transparent px-2 py-1 text-caption outline-none placeholder:text-muted-foreground focus-visible:ring-1 focus-visible:ring-ring"
          />
        </>
      ) : (
        <>
          <input
            value={primary}
            onChange={(e) => setPrimary(e.target.value)}
            placeholder={
              kind === "link"
                ? t(($) => $.resources.kind_link_url_placeholder)
                : t(($) => $.resources.kind_host_placeholder)
            }
            aria-label={
              kind === "link"
                ? t(($) => $.resources.kind_link_url_placeholder)
                : t(($) => $.resources.kind_host_placeholder)
            }
            className={inputClass}
          />
          <div className="flex gap-1.5">
            <input
              value={label}
              onChange={(e) => setLabel(e.target.value)}
              placeholder={t(($) => $.resources.kind_label_placeholder)}
              aria-label={t(($) => $.resources.kind_label_placeholder)}
              className={inputClass}
            />
            <input
              value={secondary}
              onChange={(e) => setSecondary(e.target.value)}
              placeholder={
                kind === "link"
                  ? t(($) => $.resources.kind_link_kind_placeholder)
                  : t(($) => $.resources.kind_host_workdir_placeholder)
              }
              aria-label={
                kind === "link"
                  ? t(($) => $.resources.kind_link_kind_placeholder)
                  : t(($) => $.resources.kind_host_workdir_placeholder)
              }
              className={inputClass}
            />
          </div>
          <input
            value={note}
            onChange={(e) => setNote(e.target.value)}
            placeholder={t(($) => $.resources.kind_note_placeholder)}
            aria-label={t(($) => $.resources.kind_note_placeholder)}
            className={inputClass}
          />
        </>
      )}
      <div className="flex items-center justify-between gap-2">
        <p className="text-micro text-muted-foreground">
          {kind === "link"
            ? t(($) => $.resources.kind_link_hint)
            : kind === "note"
              ? t(($) => $.resources.kind_note_hint)
              : t(($) => $.resources.kind_host_hint)}
        </p>
        <Button
          type="submit"
          size="sm"
          variant="ghost"
          className="h-6 shrink-0 px-2 text-caption"
          disabled={!primary.trim() || submitting}
        >
          {initial ? t(($) => $.resources.mode_save) : t(($) => $.resources.url_submit)}
        </Button>
      </div>
    </form>
  );
}
