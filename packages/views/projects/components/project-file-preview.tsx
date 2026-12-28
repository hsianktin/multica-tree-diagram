"use client";

import { useId, useLayoutEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import type { PinConversation } from "@multica/core/api/schemas";
import { projectFileMediaOptions, projectFileTextOptions } from "@multica/core/projects/queries";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { useT } from "../../i18n";
import { isDesktopShell } from "../../platform/local-directory";
import { withFragmentNavShim } from "../../editor/utils/iframe-fragment-nav";
import { RichContent } from "../../rich-content";

type Entry = { name: string; size: number; modified: string };

function MediaPreview({ blob, type, name, docked }: { blob: Blob; type: string; name: string; docked: boolean }) {
  const [source, setSource] = useState<{ blob: Blob; url: string }>();
  useLayoutEffect(() => {
    const url = URL.createObjectURL(blob.slice(0, blob.size, type));
    setSource({ blob, url });
    return () => URL.revokeObjectURL(url);
  }, [blob, type]);

  // Never reuse an image or PDF viewer while its replacement is loading.
  if (source?.blob !== blob) return null;
  // Leave room for the paper in narrow docks. Chromium otherwise opens a
  // 300px thumbnail panel inside the PDF frame.
  return type === "application/pdf" ? (
    <iframe className="h-[65vh] w-full" src={docked ? source.url + "#navpanes=0&view=FitH" : source.url} title={name} />
  ) : (
    <img className="max-h-[65vh] max-w-full object-contain" src={source.url} alt={name} />
  );
}

export function useProjectFilePreview(
  wsId: string, projectId: string, folder: string, entry: Entry | undefined,
  refetch: () => Promise<unknown>, surface: "browser" | "dock", attachment?: { conversation: PinConversation; id: string },
) {
  const { t } = useT("projects");
  const path = entry ? (folder ? folder + "/" : "") + entry.name : "";
  const paneId = useId();
  const [refreshing, setRefreshing] = useState(false);
  const [generation, setGeneration] = useState(0);

  // Manual refresh also handles replacements with the same size and mtime.
  const refresh = async () => {
    setRefreshing(true);
    setGeneration((n) => n + 1);
    try {
      await refetch();
    } finally {
      setRefreshing(false);
    }
  };
  const preview =
    entry &&
    entry.size <= 1024 * 1024 &&
    /\.(md|markdown|txt|log|csv|tsv|json|toml|ya?ml|tex|py|jl|go|tsx?|rs|js|css|html?)$/i.test(entry.name);
  // A refresh or a second open pane must not borrow another pane's retained read.
  // An attachment's bytes never change, so reopening the same one can reuse them.
  const revision = JSON.stringify([entry?.modified, entry?.size, attachment ? null : paneId, generation]);
  const textOptions = projectFileTextOptions(wsId, projectId, preview && !refreshing ? path : "", revision, attachment);
  const text = useQuery(textOptions);
  const mediaType = entry && entry.size <= 25 * 1024 * 1024
    ? ({ png: "image/png", jpg: "image/jpeg", jpeg: "image/jpeg", gif: "image/gif", webp: "image/webp", pdf: "application/pdf" } as Record<string, string>)[entry.name.split(".").pop()?.toLowerCase() ?? ""]
    : undefined;
  const mediaOptions = projectFileMediaOptions(wsId, projectId, entry && mediaType && !refreshing ? path : "", revision, attachment);
  const media = useQuery(mediaOptions);
  const active = preview ? text : media;
  // An expired or invalidated revisit has cached data while revalidating.
  const ready = active.isSuccess && !active.failureReason && (active.fetchStatus === "idle" || active.isFetchedAfterMount);
  const supported = Boolean(preview || mediaType);
  const failed = text.isError || media.isError;
  const render = (shown = ready ? text.data : undefined, raw = false) => {
    if (!entry) return null;
    if (shown !== undefined) {
      if (surface === "dock" && !raw && /\.html?$/i.test(entry.name)) {
        // Render self-contained documents only. Electron's app renderer disables
        // webSecurity, so do not grant uploaded scripts execution there.
        const interactive = !isDesktopShell();
        const policy = "default-src 'none'; img-src data: blob:; font-src data:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none';" +
          (interactive ? " script-src 'unsafe-inline';" : "");
        const prefix = `<!doctype html><meta http-equiv="Content-Security-Policy" content="${policy}"><meta name="referrer" content="no-referrer"><meta name="color-scheme" content="light dark">`;
        return <iframe title={entry.name} className="w-full border-0 bg-background [color-scheme:inherit]"
          sandbox={interactive ? "allow-scripts" : ""} referrerPolicy="no-referrer"
          srcDoc={prefix + (interactive ? withFragmentNavShim(shown) : shown)} />;
      }
      if (/\.m(?:d|arkdown)$/i.test(entry.name)) {
        return <RichContent content={shown} className={surface === "dock"
          ? "mx-auto w-full max-w-[72ch] px-4 py-5 text-foreground @min-[1080px]/dock:px-6"
          : undefined} />;
      }
      return <pre className="whitespace-pre-wrap text-label">{shown}</pre>;
    }
    if (ready && media.data && mediaType) {
      return <MediaPreview key={path} blob={media.data} type={mediaType} name={entry.name} docked={surface === "dock"} />;
    }
    if (!supported) return <p className="text-muted-foreground">{t(($) => $.files.noPreview)}</p>;
    return failed ? null : <Skeleton className="h-32" />;
  };
  return { active, ready, text, supported, failed, render, refresh, refreshing, key: preview ? textOptions.queryKey : mediaOptions.queryKey };
}
