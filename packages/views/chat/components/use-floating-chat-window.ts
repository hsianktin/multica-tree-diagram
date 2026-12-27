"use client";

import { useRef, type CSSProperties } from "react";
import { useChatStore } from "@multica/core/chat";
import { cn } from "@multica/ui/lib/utils";
import { useIsMobile } from "@multica/ui/hooks/use-mobile";
import { useChatResize } from "./use-chat-resize";
import { useVisualViewportKeyboard } from "./use-visual-viewport-keyboard";

export function useFloatingChatWindow(isOpen: boolean) {
  const isExpanded = useChatStore((s) => s.isExpanded);
  const windowRef = useRef<HTMLDivElement>(null);
  const {
    renderWidth,
    renderHeight,
    isAtMax,
    boundsReady,
    isDragging,
    toggleExpand,
    startDrag,
  } = useChatResize(windowRef);
  const isMobile = useIsMobile();
  const keyboard = useVisualViewportKeyboard();

  const containerClass = cn(
    "absolute z-50 flex flex-col overflow-hidden bg-surface-raised @container",
    isMobile
      ? "inset-x-0"
      : "right-2 rounded-xl shadow-[var(--floating-shadow)] ring-1 ring-surface-border",
  );
  const containerStyle: CSSProperties = {
    transformOrigin: "bottom right",
    pointerEvents: isOpen ? "auto" : "none",
    ...(isMobile
      ? {
          top: "auto",
          bottom: keyboard ? keyboard.occludedBottom : 0,
          maxHeight: "none",
        }
      : {
          top: "auto",
          bottom: keyboard ? keyboard.occludedBottom + 8 : 8,
          maxHeight: keyboard ? keyboard.viewportHeight - 16 : "none",
        }),
  };
  const motionSize = isMobile
    ? {
        width: "100%",
        height: keyboard ? keyboard.viewportHeight : "100%",
      }
    : { width: renderWidth, height: renderHeight };
  const isVisible = isOpen && (isExpanded || boundsReady);

  return {
    windowRef,
    containerClass,
    containerStyle,
    motionSize,
    isVisible,
    isExpanded,
    isAtMax,
    isDragging,
    isMobile,
    toggleExpand,
    startDrag,
  };
}
