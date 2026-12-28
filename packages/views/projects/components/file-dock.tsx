"use client";

import { lazy, Suspense, type ReactNode, type Ref, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { Files, Link2, PanelRightClose, Pin } from "lucide-react";
import type { PinConversation, ProjectFilePin, ProjectFilePinChange } from "@multica/core/api/schemas";
import { conversationFilePinsOptions } from "@multica/core/projects/queries";
import { useChangeConversationFilePin } from "@multica/core/projects/mutations";
import { Button } from "@multica/ui/components/ui/button";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { PreviewTabs } from "./preview-tabs";
import { paths, useWorkspaceSlug } from "@multica/core/paths";
import { copyText } from "@multica/ui/lib/clipboard";
import { useOptionalNavigation } from "../../navigation";
import { DOCK_HEADER, dockHeaderRef } from "./dock-header";
import { visibleRow } from "../../common/visible-conversation-row";

const PinnedFile = lazy(() => import("./pinned-file"));
// Keep in sync with --file-dock-duration in packages/ui/styles/base.css.
const DOCK_TRANSITION_MS = 260;
const DOCK_SETTLE_MS = DOCK_TRANSITION_MS + 120;
const EMPTY_PINS: ProjectFilePin[] = [];

function pinRouteIntent(
  pathname: string, params: URLSearchParams, base: string | null,
  conversation: PinConversation | null, identifierPath: string | null,
) {
  if (!base || !conversation || params.get("pins") !== "1") return null;
  const matches = conversation.kind === "chat"
    ? pathname === base && params.get("session") === conversation.id
    : pathname === base || pathname === identifierPath;
  return matches ? params.get("pin") ?? "" : null;
}

type FileDock = Pick<ReturnType<typeof useFileDock>, "visible" | "dock">;

/**
 * Hosts the preview above everything inside it. Opening or closing never
 * animates a width: the conversation takes its final width in one layout, and
 * the preview slides over that layout as a finished surface.
 */
export function FileDockLayout({ fileDock, children, paneRef, split = false }: {
  fileDock: FileDock;
  children: ReactNode;
  paneRef?: Ref<HTMLDivElement>;
  /** The children place `FileDockConversation` beside panels the preview covers. */
  split?: boolean;
}) {
  return (
    <div ref={paneRef} data-file-dock-layout className="@container/dock relative flex min-h-0 min-w-0 flex-1">
      {split ? children : <FileDockConversation fileDock={fileDock}>{children}</FileDockConversation>}
      {fileDock.dock}
    </div>
  );
}

export function FileDockConversation({ fileDock, children }: { fileDock: FileDock; children: ReactNode }) {
  return (
    <div data-file-dock-conversation={fileDock.visible ? "docked" : "full"} className="flex h-full min-h-0 min-w-0 flex-1 flex-col">
      {children}
    </div>
  );
}

export function useFileDock(wsId: string, conversation: PinConversation | null, projectId?: string | null, issueIdentifier?: string) {
  const { t } = useT("projects");
  const navigation = useOptionalNavigation();
  const slug = useWorkspaceSlug();
  const target = conversation ?? { kind: "issue", id: "" };
  const mutation = useChangeConversationFilePin(wsId, target);
  const scope = conversation ? JSON.stringify([wsId, conversation.kind, conversation.id]) : "";
  const workspacePaths = slug ? paths.workspace(slug) : null;
  const base = conversation && workspacePaths
    ? conversation.kind === "issue" ? workspacePaths.issueDetail(conversation.id) : workspacePaths.chat()
    : null;
  const identifierPath = issueIdentifier && workspacePaths ? workspacePaths.issueDetail(issueIdentifier) : null;
  const intent = navigation
    ? pinRouteIntent(navigation.pathname, navigation.searchParams, base, conversation, identifierPath)
    : null;
  const [view, setView] = useState<{ scope: string; open: boolean; label?: string; linked?: boolean; automatic?: boolean }>();
  const [observed, setObserved] = useState({ scope, intent: null as string | null });
  // Apply route intents before committing a frame. A URL for a different
  // conversation cannot open this pane while its route/data is catching up.
  if (observed.scope !== scope || observed.intent !== intent) {
    setObserved({ scope, intent });
    if (intent !== null) setView({ scope, open: true, label: intent || undefined, linked: !!intent });
    else if (observed.scope !== scope) setView(undefined);
  }
  const [exitingScope, setExitingScope] = useState<string>();
  const current = view?.scope === scope ? view : undefined;
  const visible = !!scope && current?.open === true;
  const exiting = !visible && !!scope && exitingScope === scope;
  useEffect(() => {
    if (!exiting) {
      if (exitingScope) setExitingScope(undefined);
      return;
    }
    const timeout = setTimeout(() => setExitingScope(undefined), DOCK_SETTLE_MS);
    return () => clearTimeout(timeout);
  }, [exiting, exitingScope]);
  const query = useQuery({
    ...conversationFilePinsOptions(wsId, target, projectId),
    placeholderData: undefined,
    // Recover from missed websocket events only while the reader is here.
    refetchInterval: visible ? 30_000 : false,
  });
  const pins = query.data ?? EMPTY_PINS;
  const selected = pins.find((pin) => pin.label === current?.label) ?? (current?.linked ? undefined : pins[0]);
  const positions = useMemo(() => ({ current: new Map<string, number>() }), [scope]);
  const liveScope = useRef(scope);
  useLayoutEffect(() => {
    liveScope.current = scope;
  }, [scope]);
  useLayoutEffect(() => {
    // Lock the initial tab even if an agent inserts a new pin at the front.
    if (visible && selected && current?.label !== selected.label) {
      setView({ ...current, scope, open: true, label: selected.label });
    }
    const labels = new Set(pins.map(pin => pin.label));
    for (const label of positions.current.keys()) {
      if (!labels.has(label)) positions.current.delete(label);
    }
  }, [visible, scope, selected, current?.label, pins, positions]);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const panelRef = useRef<HTMLElement>(null);
  const focus = useRef<"panel" | "trigger" | null>(null);
  const previousIntent = useRef<string | null>(null);

  // Hold the reader's place when the conversation changes width: the live end
  // if they are there, otherwise the first visible message. A conversation's own
  // bottom-follow may not have noticed a scroll made just before the toggle.
  const anchor = useRef<{ log: HTMLElement; restore: () => void } | null>(null);
  const capturePosition = useCallback(() => {
    anchor.current = null;
    const container = triggerRef.current?.closest("[data-file-dock-layout]");
    const log = container?.querySelector<HTMLElement>('[role="log"], [data-tab-scroll-root]');
    if (!log) return;
    if (log.scrollHeight - log.scrollTop - log.clientHeight < 2) {
      anchor.current = { log, restore: () => { log.scrollTop = log.scrollHeight; } };
      return;
    }
    const current = visibleRow(log);
    if (!current) return;
    anchor.current = { log, restore: () => {
      if (log.contains(current.row)) {
        log.scrollTop += current.row.getBoundingClientRect().top - log.getBoundingClientRect().top - current.offset;
      }
    } };
  }, []);

  // Rich links emit an explicit navigation intent. A click just after closing
  // the dock can race the asynchronous URL replacement, leaving searchParams
  // unchanged even though the reader has clicked the same link again.
  const conversationKind = conversation?.kind;
  const conversationId = conversation?.id;
  useEffect(() => {
    if (intent === null || !base || !conversationKind || !conversationId) return;
    const reopen = (event: Event) => {
      const detail = (event as CustomEvent<{ path?: string; disposition?: string }>).detail;
      if (!detail?.path?.startsWith("/") || detail.path.startsWith("//") || (detail.disposition && detail.disposition !== "push")) return;
      const url = new URL(detail.path, "https://multica.invalid");
      if (url.origin !== "https://multica.invalid") return;
      const label = pinRouteIntent(url.pathname, url.searchParams, base, { kind: conversationKind, id: conversationId }, identifierPath);
      if (label === null) return;
      if (!visible) {
        capturePosition();
        focus.current = "panel";
      }
      setExitingScope(undefined);
      setView({ scope, open: true, label: label || undefined, linked: !!label });
    };
    window.addEventListener("multica:navigate", reopen);
    return () => window.removeEventListener("multica:navigate", reopen);
  }, [base, conversationKind, conversationId, identifierPath, scope, visible, intent, capturePosition]);

  // Automatic opening must neither steal focus nor cover a narrow conversation.
  // An explicit close lasts until the reader changes conversations.
  useLayoutEffect(() => {
    if (!scope || (current && !current.automatic) || !pins.length) return;
    const container = triggerRef.current?.closest("[data-file-dock-layout]");
    if (!container) return;
    const show = () => {
      if (container.clientWidth < 1080) {
        if (current?.automatic) setView(undefined);
        return;
      }
      if (current) return;
      capturePosition();
      setView({ scope, open: true, automatic: true });
    };
    show();
    const observer = new ResizeObserver(show);
    observer.observe(container);
    return () => observer.disconnect();
  }, [scope, current, pins.length, capturePosition]);

  useLayoutEffect(() => {
    const incomingLink = intent !== null && previousIntent.current !== intent;
    previousIntent.current = intent;
    if (visible && (focus.current === "panel" || incomingLink)) panelRef.current?.focus({ preventScroll: true });
    if (!visible && focus.current === "trigger") triggerRef.current?.focus({ preventScroll: true });
    focus.current = null;
  }, [visible, scope, intent]);

  useLayoutEffect(() => {
    const position = anchor.current;
    anchor.current = null;
    position?.restore();
    if (!position || window.matchMedia("(prefers-reduced-motion: reduce)").matches) return;
    const observer = new ResizeObserver(position.restore);
    observer.observe(position.log);
    if (position.log.firstElementChild) observer.observe(position.log.firstElementChild);
    // A virtual list can also move its rows without resizing: it replaces the
    // estimated height of rows above the reader and keeps the same total. Catch
    // that before it paints. Do not hold on a timer: that would also undo a jump
    // to another message made while the pane settles.
    const mutations = new MutationObserver(position.restore);
    mutations.observe(position.log, { subtree: true, childList: true, attributes: true, attributeFilter: ["style"] });
    const stop = () => {
      observer.disconnect();
      mutations.disconnect();
    };
    const timeout = setTimeout(stop, DOCK_SETTLE_MS);
    position.log.addEventListener("wheel", stop, { passive: true });
    position.log.addEventListener("touchstart", stop, { passive: true });
    position.log.addEventListener("pointerdown", stop);
    position.log.addEventListener("keydown", stop);
    return () => {
      clearTimeout(timeout);
      stop();
      position.log.removeEventListener("wheel", stop);
      position.log.removeEventListener("touchstart", stop);
      position.log.removeEventListener("pointerdown", stop);
      position.log.removeEventListener("keydown", stop);
    };
  }, [visible, scope]);

  function clearIntent() {
    if (intent === null || !navigation) return;
    const next = new URLSearchParams(navigation.searchParams);
    next.delete("pins");
    next.delete("pin");
    const query = next.toString();
    navigation.replace(navigation.pathname + (query ? "?" + query : "") + (navigation.hash ?? ""));
  }

  function select(label: string) {
    clearIntent();
    setView({ scope, open: true, label });
  }

  function hide() {
    clearIntent();
    capturePosition();
    focus.current = "trigger";
    setExitingScope(window.matchMedia("(prefers-reduced-motion: reduce)").matches ? undefined : scope);
    setView({ scope, open: false, label: selected?.label });
  }

  function change(input: ProjectFilePinChange) {
    mutation.mutate(input, {
      onSuccess: () => {
        if ("remove" in input || liveScope.current !== scope) return;
        if (!visible) capturePosition();
        select(input.label);
      },
      onError: () => toast.error(t(($) => $.files.pinFailed)),
    });
  }

  const title = t(($) => $.files.pinned);
  function copyLink(label?: string) {
    if (!base || !navigation || !conversation) return;
    const query = new URLSearchParams();
    if (conversation.kind === "chat") query.set("session", conversation.id);
    query.set("pins", "1");
    if (label !== undefined) query.set("pin", label);
    void copyText(navigation.getShareableUrl(base + "?" + query)).then(copied => {
      if (copied) toast.success(t(($) => $.detail.toast_link_copied));
      else toast.error(t(($) => $.tree.conversation.copy_node_link_failed));
    });
  }
  const copyAll = base && navigation && <Button variant="ghost" size="sm"
    onClick={() => copyLink()}><Link2 />{t(($) => $.files.copyPinsLink)}</Button>;
  const close = <Button variant="ghost" size="icon-sm" className="pointer-coarse:size-11"
    title={t(($) => $.files.closePins)} aria-label={t(($) => $.files.closePins)} onClick={hide}>
    <PanelRightClose />
  </Button>;
  return {
    visible, hide, pins, change,
    trigger: conversation && (
      <Button ref={triggerRef} variant={visible ? "brandSubtle" : "ghost"} size="icon"
        aria-expanded={visible} aria-label={title} title={title} onClick={() => {
          if (visible) return hide();
          capturePosition();
          focus.current = "panel";
          setView({ scope, open: true, label: selected?.label });
        }}>
        <Files />
      </Button>
    ),
    dock: (visible || exiting) && conversation && (
      <div key={scope} data-file-dock-slide={visible ? "open" : "closed"} inert={!visible}
        onTransitionEnd={event => {
          if (!exiting) return;
          if (event.target === event.currentTarget.firstElementChild && event.propertyName === "transform") setExitingScope(undefined);
        }}>
      <aside ref={panelRef} tabIndex={-1} aria-label={title} aria-hidden={!visible}
        className="flex h-full min-h-0 min-w-0 flex-col bg-background text-foreground outline-none @min-[1080px]/dock:border-l"
        onKeyDown={(event) => {
          if (event.key === "Escape" && !event.nativeEvent.isComposing) {
            event.stopPropagation();
            hide();
          }
        }}>
        {selected && !query.isError ? (
          <Suspense fallback={<div ref={dockHeaderRef} className={cn(DOCK_HEADER, "px-1.5")}><Skeleton className="mr-2 h-8 flex-1" />{close}</div>}>
            <PinnedFile key={scope} wsId={wsId} projectId={projectId ?? ""} conversation={conversation} pin={selected}
              positions={positions} refreshPins={query.refetch} close={close}
              tabs={<PreviewTabs pins={pins} selected={selected.label} select={select} />}
              onUnpin={() => change({ label: selected.label, remove: true })}
              links={<>{copyAll}{base && navigation && <Button variant="ghost" size="sm"
                onClick={() => copyLink(selected.label)}><Link2 />{t(($) => $.files.copyPinLink)}</Button>}</>} />
          </Suspense>
        ) : (
          <>
            <div ref={dockHeaderRef} className={cn(DOCK_HEADER, "justify-between pr-1.5 pl-3 text-label font-medium")}>{title}<div className="flex items-center">{copyAll}{close}</div></div>
            {query.isError ? <p className="p-3" role="alert">{t(($) => $.files.failed)}</p>
              : query.isPending ? <Skeleton className="m-3 h-32" />
              : pins.length ? <div className="space-y-2 p-3">
                <p role="status" className="text-muted-foreground text-label">{t(($) => $.files.pinUnavailable)}</p>
                {pins.map(pin => <Button key={pin.label} variant="outline" className="w-full justify-start"
                  onClick={() => select(pin.label)}><span className="truncate">{pin.label}</span></Button>)}
              </div> : <div className="m-auto flex max-w-72 flex-col items-center gap-2 p-4 text-center text-label text-muted-foreground">
                <Pin className="size-5" />
                <p className="font-medium text-foreground">{t(($) => $.files.awaiting)}</p>
                <p>{t(($) => $.files.pinHelp)}</p>
              </div>}
          </>
        )}
      </aside>
      </div>
    ),
  };
}
