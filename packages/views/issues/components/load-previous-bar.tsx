"use client";

import { ChevronUp, Loader2, RotateCcw } from "lucide-react";
import type { TimelineHistoryStatus } from "@multica/core/issues/timeline-history";
import { useT } from "../../i18n";
import { TimelineBar } from "./timeline-bar";

/** Fetches the page before the loaded part of a timeline. */
export function LoadPreviousBar({
  status,
  onClick,
}: {
  status: TimelineHistoryStatus;
  onClick: () => void;
}) {
  const { t } = useT("issues");
  const loading = status === "loading";
  const label =
    status === "error"
      ? t(($) => $.detail.timeline_load_previous_failed)
      : loading
        ? t(($) => $.detail.timeline_loading_previous)
        : t(($) => $.detail.timeline_load_previous);
  return (
    <>
      <TimelineBar
        icon={loading ? Loader2 : status === "error" ? RotateCcw : ChevronUp}
        iconClassName={loading ? "animate-spin" : undefined}
        disabled={loading}
        onClick={onClick}
      >
        {label}
      </TimelineBar>
      {/* Outside the button: a live region inside it hides the button's name. */}
      <span role="status" className="sr-only">
        {status === "idle" ? "" : label}
      </span>
    </>
  );
}
