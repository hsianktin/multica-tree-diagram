"use client";

import { useEffect, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { useQuery } from "@tanstack/react-query";
import { CodeXml, Eye, PinOff, RefreshCw } from "lucide-react";
import type { PinConversation, ProjectFilePin } from "@multica/core/api/schemas";
import { projectFilesOptions } from "@multica/core/projects/queries";
import { Button } from "@multica/ui/components/ui/button";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { DOCK_HEADER, dockHeaderRef } from "./dock-header";
import { useProjectFilePreview } from "./project-file-preview";

type Props = {
  wsId: string;
  projectId: string;
  conversation: PinConversation;
  pin: ProjectFilePin;
  refreshPins: () => Promise<unknown>;
  onUnpin: () => void;
  positions: RefObject<Map<string, number>>;
  tabs: ReactNode;
  close: ReactNode;
  links: ReactNode;
};

// Mount only for the visible path. Verify the listing before using a cached
// folder, then recheck metadata on focus without reloading an unchanged PDF.
export default function PinnedFile({ wsId, projectId, conversation, pin, refreshPins, onUnpin, positions, tabs, close, links }: Props) {
  const { t, i18n } = useT("projects");
  const { path, attachment_id: attachmentId } = pin;
  const folder = path.substring(0, path.lastIndexOf("/"));
  const name = path.slice(path.lastIndexOf("/") + 1);
  const { data, isError, isFetchedAfterMount, refetch } = useQuery({
    ...projectFilesOptions(wsId, projectId, folder),
    enabled: !!projectId && !!path,
    staleTime: 0,
    refetchOnWindowFocus: true,
    refetchInterval: path ? 10_000 : false,
    retry: false,
  });
  // The metadata check above is silent. Only a refresh the reader asked for
  // spins the button; a spinner every ten seconds reads as a reload.
  // A nested directory returns 404 when the entire mount goes away.
  const root = useQuery({
    ...projectFilesOptions(wsId, projectId, ""),
    enabled: !!projectId && !!folder && isError,
    staleTime: 0,
  });
  useEffect(() => {
    if (!projectId || !path) return;
    const check = () => void refetch({ cancelRefetch: false });
    window.addEventListener("focus", check);
    return () => window.removeEventListener("focus", check);
  }, [projectId, path, refetch]);

  const listing = path && isFetchedAfterMount && !isError ? data : undefined;
  const entry = attachmentId ? { name: pin.filename, size: pin.size, modified: "" }
    : listing?.mounted ? listing.entries.find((f) => !f.directory && f.name === name) : undefined;
  const preview = useProjectFilePreview(wsId, projectId, folder, entry, async () => {
    await Promise.all([refreshPins(), projectId && path && refetch()]);
  }, "dock", attachmentId ? { conversation, id: attachmentId } : undefined);
  const unmounted = listing?.mounted === false || (isError && folder && root.data?.mounted === false);
  const scroller = useRef<HTMLDivElement>(null);
  const [source, setSource] = useState<string>();
  const html = entry && /\.html?$/i.test(entry.name) && preview.supported;
  const raw = html && source === pin.label;
  const toggle = raw ? t(($) => $.files.showPreview) : t(($) => $.files.showSource);
  const revision = JSON.stringify([attachmentId, path, entry?.modified, entry?.size]);
  const previous = useRef<{ label: string; revision: string }>(undefined);
  const [updated, setUpdated] = useState(false);
  useLayoutEffect(() => {
    if (!preview.ready) return;
    if (scroller.current) scroller.current.scrollTop = positions.current.get(pin.label) ?? 0;
    const changed = previous.current?.label === pin.label && previous.current.revision !== revision;
    previous.current = { label: pin.label, revision };
    setUpdated(changed);
    if (!changed) return;
    const timer = setTimeout(() => setUpdated(false), 2000);
    return () => clearTimeout(timer);
  }, [preview.ready, pin.label, revision, positions]);

  return (
    <>
      <div ref={dockHeaderRef} className={cn(DOCK_HEADER, "gap-0.5 px-1.5")}>
        {tabs}
        <div className="mx-1 h-4 w-px bg-border" />
        {html && <Button variant="ghost" size="icon-sm" className="pointer-coarse:size-11"
          aria-label={toggle} title={toggle} onClick={() => setSource(raw ? undefined : pin.label)}>
          {raw ? <Eye /> : <CodeXml />}
        </Button>}
        <Button variant="ghost" size="icon-sm" className="pointer-coarse:size-11" aria-label={t(($) => $.files.refresh)}
          title={t(($) => $.files.refresh)} disabled={preview.refreshing} onClick={() => {
            // A scroll event can still be queued when the reader presses
            // refresh. Capture the actual position before the preview collapses.
            if (preview.ready && scroller.current) positions.current.set(pin.label, scroller.current.scrollTop);
            void preview.refresh();
          }}>
          <RefreshCw className={preview.refreshing ? "motion-safe:animate-spin" : ""} />
        </Button>
        <Button variant="ghost" size="icon-sm" className="pointer-coarse:size-11" aria-label={t(($) => $.files.unpin)}
          title={t(($) => $.files.unpin)} onClick={onUnpin}>
          <PinOff />
        </Button>
        {close}
      </div>
      <div role="region" aria-label={pin.label} ref={scroller} onScroll={(e) => {
        if (preview.ready) positions.current.set(pin.label, e.currentTarget.scrollTop);
      }} className="min-h-0 flex-1 overflow-auto text-body [overflow-wrap:anywhere] [&>iframe]:h-full [&>img]:mx-auto [&>img]:max-h-full [&>pre]:p-4 [&>p]:p-4">
        {unmounted ? <p>{t(($) => $.files.unmounted)}</p>
          : (path && isError) || preview.failed ? <p role="alert">{t(($) => $.files.failed)}</p>
          : path && !projectId ? <p role="alert">{t(($) => $.files.missing)}</p>
          : !attachmentId && !listing ? <Skeleton className="h-32" />
          : !entry ? <p role="alert">{t(($) => $.files.missing)}</p>
          : preview.render(undefined, !!raw)}
      </div>
      {links && <div className="flex shrink-0 flex-wrap items-center gap-1 border-t px-2">{links}</div>}
      <div className="flex shrink-0 items-center gap-2 border-t px-3 py-1 text-caption text-muted-foreground">
        <span className="min-w-0 flex-1 truncate" title={path || undefined}>{path || pin.filename}</span>
        <span role="status" className="text-foreground">{updated && preview.ready && t(($) => $.files.updated)}</span>
        {entry?.modified && <time dateTime={entry.modified}>{new Date(entry.modified).toLocaleTimeString(i18n.language)}</time>}
      </div>
    </>
  );
}
