import type { useT } from "../i18n";
import type { Tone } from "./compute-model";

// Labels and tone classes shared by the compute view and the compute popover.

export const TONE_TEXT: Record<Tone, string> = {
  success: "text-success",
  warning: "text-warning",
  destructive: "text-destructive",
  muted: "text-muted-foreground",
};

export const TONE_DOT: Record<Tone, string> = {
  success: "bg-success",
  warning: "bg-warning",
  destructive: "bg-destructive",
  muted: "bg-muted-foreground/50",
};

export function classLabel(t: ReturnType<typeof useT<"runtimes">>["t"], cls: string): string {
  switch (cls) {
    case "test":
      return t(($) => $.compute.class_test);
    case "production":
      return t(($) => $.compute.class_production);
    case "worker":
      return t(($) => $.compute.class_worker);
    default:
      return t(($) => $.compute.class_unclassified);
  }
}

export function statusLabel(t: ReturnType<typeof useT<"runtimes">>["t"], status: string): string {
  switch (status) {
    case "running":
      return t(($) => $.compute.status_running);
    case "queued":
      return t(($) => $.compute.status_queued);
    case "succeeded":
      return t(($) => $.compute.status_succeeded);
    case "failed":
      return t(($) => $.compute.status_failed);
    case "cancelled":
      return t(($) => $.compute.status_cancelled);
    default:
      return status;
  }
}

export function trendLabel(t: ReturnType<typeof useT<"runtimes">>["t"], trend: string | undefined): string {
  switch (trend) {
    case "steady":
      return t(($) => $.compute.trend_steady);
    case "slowing":
      return t(($) => $.compute.trend_slowing);
    case "stalled":
      return t(($) => $.compute.trend_stalled);
    case "complete":
      return t(($) => $.compute.trend_complete);
    default:
      return t(($) => $.compute.trend_unknown);
  }
}
