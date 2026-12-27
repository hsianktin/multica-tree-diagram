"use client";

import { useSyncExternalStore } from "react";
import { ChevronLeft, ChevronRight } from "lucide-react";
import { cn } from "@multica/ui/lib/utils";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import { useShortcut, type ShortcutActionId } from "@multica/core/shortcuts";
import { useOptionalNavigation } from "../navigation";
import { ShortcutKeycaps } from "../common/shortcut-keycaps";
import { useT } from "../i18n";

/**
 * Back/forward state supplied by a shell that tracks its own history
 * reactively. Desktop passes the active tab's virtual history here
 * (`useTabHistory()`), so the buttons re-render the moment the index moves.
 */
export interface HistoryNavState {
  canGoBack: boolean;
  canGoForward: boolean;
  goBack: () => void;
  goForward: () => void;
}

// Nothing to subscribe to: the adapter answers `canGoBack()` from platform
// state it does not publish, and its identity changes with every location
// change, which re-renders this component anyway. useSyncExternalStore is here
// only for its server snapshot — the browser's history is unknown during SSR
// and hydration, and both must render the disabled state.
const noopSubscribe = () => () => {};

/**
 * Global back/forward for the app shell.
 *
 * Without `history`, it reads the navigation adapter: enabled only when the
 * adapter positively knows there is an in-app page in that direction
 * (`canGoBack()` / `canGoForward()`). An adapter that cannot answer — a cold
 * open on web, a browser without the Navigation API — leaves the control
 * disabled, so it can never step the user off Multica.
 */
export function HistoryNavButtons({
  history,
  className,
}: {
  history?: HistoryNavState;
  className?: string;
}) {
  const navigation = useOptionalNavigation();
  const adapterCanGoBack = useSyncExternalStore(
    noopSubscribe,
    () => navigation?.canGoBack?.() === true,
    () => false,
  );
  const adapterCanGoForward = useSyncExternalStore(
    noopSubscribe,
    () => navigation?.canGoForward?.() === true,
    () => false,
  );
  // A surface mounted outside any navigation provider has no history to walk.
  if (!history && !navigation) return null;

  const canGoBack = history ? history.canGoBack : adapterCanGoBack;
  const canGoForward = history ? history.canGoForward : adapterCanGoForward;
  const goBack = history ? history.goBack : navigation?.back;
  const goForward = history ? history.goForward : navigation?.forward;

  return (
    <div
      className={cn("flex shrink-0 items-center gap-0.5", className)}
      data-slot="history-nav"
    >
      <HistoryButton
        action="goBack"
        enabled={canGoBack && goBack !== undefined}
        onClick={goBack}
      />
      <HistoryButton
        action="goForward"
        enabled={canGoForward && goForward !== undefined}
        onClick={goForward}
      />
    </div>
  );
}

function HistoryButton({
  action,
  enabled,
  onClick,
}: {
  action: Extract<ShortcutActionId, "goBack" | "goForward">;
  enabled: boolean;
  onClick: (() => void) | undefined;
}) {
  const { t } = useT("layout");
  const shortcut = useShortcut(action);
  const label =
    action === "goBack"
      ? t(($) => $.history.back)
      : t(($) => $.history.forward);
  const Icon = action === "goBack" ? ChevronLeft : ChevronRight;

  return (
    <Tooltip>
      <TooltipTrigger
        // TooltipTrigger's own `disabled` turns the tooltip off, not the
        // button; the button's disabled state belongs on the rendered element.
        render={<button type="button" disabled={!enabled} />}
        aria-label={label}
        onClick={() => onClick?.()}
        className={cn(
          "flex size-7 items-center justify-center rounded-md text-muted-foreground transition-colors",
          "hover:bg-sidebar-accent hover:text-sidebar-accent-foreground",
          "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-sidebar-ring",
          "disabled:pointer-events-none disabled:opacity-40",
        )}
        style={{ WebkitAppRegion: "no-drag" } as React.CSSProperties}
      >
        <Icon className="size-4" />
      </TooltipTrigger>
      <TooltipContent side="bottom" sideOffset={4} className="flex items-center gap-2">
        {label}
        {shortcut ? <ShortcutKeycaps shortcut={shortcut} decorative /> : null}
      </TooltipContent>
    </Tooltip>
  );
}
