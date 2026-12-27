"use client";

/**
 * VizBlock — readonly rendering of ```viz and ```svg fences: author HTML/SVG
 * shown as a native-looking visual block rather than a framed preview.
 *
 * Differences from HtmlBlockPreview (```html):
 *   - no frame: the iframe is borderless and transparent, so cards and SVG
 *     sit directly on the page;
 *   - auto height: the block reports its content height and the iframe
 *     follows it (clamped), instead of a fixed 480px viewport;
 *   - theme-aware: host tokens are mirrored in, and a light/dark switch is
 *     pushed to the mounted block without reloading it;
 *   - a layout vocabulary and SVG helpers (see viz-document.ts).
 *
 * Isolation is unchanged: `sandbox="allow-scripts"` without
 * `allow-same-origin`, and the only message accepted back is a height.
 */

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Check, Code as CodeIcon, Copy, Eye } from "lucide-react";
import { cn } from "@multica/ui/lib/utils";
import { copyText } from "@multica/ui/lib/clipboard";
import { useT } from "../i18n";
import { CodeBlockStatic } from "./code-block-static";
import {
  buildVizDocument,
  parseVizHeightMessage,
  readHostVizTheme,
  vizThemeMessage,
  type VizTheme,
} from "./viz-document";

/**
 * Height reserved before the block reports its own. Kept small because the
 * lazy shell keeps its reservation as a min-height after mount: a short block
 * (a row of pills) must not sit in a tall empty slot.
 */
export const VIZ_BLOCK_INITIAL_HEIGHT_PX = 64;

// Last measured height per source, so a remount (virtualized row, tab switch)
// reserves the real height instead of the default. In-memory only: it is read
// from effects, never during render, so server and client first frames match.
const measuredHeights = new Map<string, number>();
const MAX_CACHED_HEIGHTS = 200;

function rememberHeight(source: string, height: number) {
  if (measuredHeights.size >= MAX_CACHED_HEIGHTS && !measuredHeights.has(source)) {
    const oldest = measuredHeights.keys().next().value;
    if (oldest !== undefined) measuredHeights.delete(oldest);
  }
  measuredHeights.set(source, height);
}

/** Cached height for a source, or the default. Effect-only by convention. */
export function reservedVizHeightPx(source: string): number {
  return measuredHeights.get(source) ?? VIZ_BLOCK_INITIAL_HEIGHT_PX;
}

interface VizBlockProps {
  /** Author markup (HTML fragment and/or inline SVG). */
  source: string;
  /** Fence language shown in the hover header (`viz` or `svg`). */
  language: string;
  className?: string;
}

export function VizBlock({ source, language, className }: VizBlockProps) {
  const { t } = useT("editor");
  const [view, setView] = useState<"preview" | "source">("preview");
  const [copied, setCopied] = useState(false);

  const handleCopy = async () => {
    if (!source) return;
    if (await copyText(source)) {
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    }
  };

  const toggleLabel =
    view === "preview"
      ? t(($) => $.code_block.show_source)
      : t(($) => $.code_block.show_preview);

  return (
    <div className={cn("viz-block group/code relative my-3", className)} data-viz-block="">
      <div className="absolute top-0 right-0 z-10 flex items-center gap-1.5 px-1 py-1 opacity-0 transition-opacity group-hover/code:opacity-100 focus-within:opacity-100">
        <span className="text-caption text-muted-foreground select-none">{language}</span>
        <button
          type="button"
          onClick={() => setView((v) => (v === "preview" ? "source" : "preview"))}
          className="flex h-6 w-6 items-center justify-center rounded bg-background/80 text-muted-foreground hover:bg-muted hover:text-foreground transition-colors"
          title={toggleLabel}
          aria-label={toggleLabel}
        >
          {view === "preview" ? <CodeIcon className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
        </button>
        <button
          type="button"
          onClick={handleCopy}
          className="flex h-6 w-6 items-center justify-center rounded bg-background/80 text-muted-foreground hover:bg-muted hover:text-foreground transition-colors"
          title={t(($) => $.code_block.copy_code)}
          aria-label={t(($) => $.code_block.copy_code)}
        >
          {copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
        </button>
      </div>
      {view === "preview" ? (
        <VizFrame source={source} title={t(($) => $.code_block.viz_preview)} />
      ) : (
        <div className="code-block-wrapper">
          <CodeBlockStatic language="xml" body={source} />
        </div>
      )}
    </div>
  );
}

/**
 * The borderless, self-sizing iframe. Exported for the editable NodeView,
 * which renders it above the source while the author types.
 */
export function VizFrame({ source, title }: { source: string; title: string }) {
  const hostRef = useRef<HTMLDivElement>(null);
  const iframeRef = useRef<HTMLIFrameElement>(null);
  // The theme the document is BUILT with. Read once after mount (the DOM is
  // not available during render); later theme changes are posted to the
  // running block so it is not reloaded.
  const [initialTheme, setInitialTheme] = useState<VizTheme | null>(null);
  const [dark, setDark] = useState(false);
  const [height, setHeight] = useState(VIZ_BLOCK_INITIAL_HEIGHT_PX);

  useEffect(() => {
    const theme = readHostVizTheme(hostRef.current);
    setInitialTheme(theme);
    setDark(theme.dark);
    setHeight(reservedVizHeightPx(source));
    // Rebuilding on source change is intended: new markup is a new document.
  }, [source]);

  const srcDoc = useMemo(
    () => (initialTheme ? buildVizDocument(source, initialTheme) : null),
    [source, initialTheme],
  );

  useEffect(() => {
    const onMessage = (event: MessageEvent) => {
      if (event.source == null || event.source !== iframeRef.current?.contentWindow) return;
      const next = parseVizHeightMessage(event.data);
      if (next == null) return;
      rememberHeight(source, next);
      setHeight((current) => (current === next ? current : next));
    };
    window.addEventListener("message", onMessage);
    return () => window.removeEventListener("message", onMessage);
  }, [source]);

  const pushTheme = useCallback(() => {
    const theme = readHostVizTheme(hostRef.current);
    setDark(theme.dark);
    iframeRef.current?.contentWindow?.postMessage(vizThemeMessage(theme), "*");
  }, []);

  // Theme switches toggle `.dark` (or inline token overrides) on <html>.
  useEffect(() => {
    if (!initialTheme || typeof MutationObserver !== "function") return;
    const observer = new MutationObserver(pushTheme);
    observer.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ["class", "style", "data-theme"],
    });
    return () => observer.disconnect();
  }, [initialTheme, pushTheme]);

  return (
    <div ref={hostRef} className="w-full" style={{ minHeight: srcDoc ? undefined : height }}>
      {srcDoc != null && (
        <iframe
          ref={iframeRef}
          srcDoc={srcDoc}
          // Never add allow-same-origin: with allow-scripts it defeats the sandbox.
          sandbox="allow-scripts"
          title={title}
          // Re-sync in case the theme changed between building and loading.
          onLoad={pushTheme}
          scrolling="no"
          className="block w-full border-0 bg-transparent"
          // Matching color-scheme keeps the frame transparent; a mismatch
          // makes the browser paint an opaque backdrop behind it.
          style={{ height, colorScheme: dark ? "dark" : "light" }}
        />
      )}
    </div>
  );
}
