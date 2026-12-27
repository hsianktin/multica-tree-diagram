import type { ProjectMode } from "../types";

export const DEFAULT_RESEARCH_FRONT_WINDOW_MINUTES = 15;
export const MAX_RESEARCH_FRONT_WINDOW_MINUTES = 24 * 60;

export const STEPFUN_QUOTA_KEY = "quota:stepfun";
export const ANTIGRAVITY_QUOTA_KEY = "quota:antigravity";

export function quotaAccountKey(provider: string, name: string): string {
  return `quota:${provider}:${name}`;
}

export interface WorkspaceStatusBarFeatures {
  /** Quota selector keys hidden from the status bar and its popover. */
  hiddenQuota: string[];
}

export interface WorkspaceProjectFilesFeatures {
  /** Project id → folder path relative to MULTICA_PROJECT_FILES_ROOT. */
  folders: Record<string, string>;
}

export interface WorkspaceResearchFeatures {
  defaultProjectMode: ProjectMode;
  frontWindowMinutes: number;
  personalDaemonId: string;
}

export interface WorkspaceFeatures {
  statusBar: WorkspaceStatusBarFeatures;
  projectFiles: WorkspaceProjectFilesFeatures;
  research: WorkspaceResearchFeatures;
}

function asRecord(value: unknown): Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : {};
}

function uniqueStrings(value: unknown): string[] {
  if (!Array.isArray(value)) return [];
  const seen = new Set<string>();
  const out: string[] = [];
  for (const item of value) {
    if (typeof item !== "string") continue;
    const trimmed = item.trim();
    if (!trimmed || seen.has(trimmed)) continue;
    seen.add(trimmed);
    out.push(trimmed);
  }
  return out;
}

/**
 * A folder relative to the operator's published files root. Empty means the
 * default workspace/project folder. The same rules are enforced by the Go
 * server; dotfiles, node_modules, absolute paths, and traversal never pass.
 */
export function isValidProjectFilesFolder(raw: string): boolean {
  const trimmed = raw.trim();
  if (!trimmed) return false;
  if (trimmed.includes("\\") || trimmed.includes("\0") || trimmed.startsWith("/")) {
    return false;
  }
  return trimmed.split("/").every((part) =>
    part !== "" &&
    part !== "." &&
    part !== ".." &&
    !part.startsWith(".") &&
    part.toLowerCase() !== "node_modules",
  );
}

/** Returns the normalized folder, or "" when empty or invalid. */
export function normalizeProjectFilesFolder(raw: string): string {
  return isValidProjectFilesFolder(raw) ? raw.trim() : "";
}

export function clampResearchFrontWindowMinutes(value: number): number {
  if (!Number.isFinite(value)) return DEFAULT_RESEARCH_FRONT_WINDOW_MINUTES;
  return Math.min(
    MAX_RESEARCH_FRONT_WINDOW_MINUTES,
    Math.max(1, Math.round(value)),
  );
}

/**
 * Reads the `workspace.settings.features` bag. Every field is optional and
 * malformed values fall back to the defaults so older/newer clients and the
 * server always agree on safe behavior.
 */
export function readWorkspaceFeatures(
  settings: Record<string, unknown> | undefined | null,
): WorkspaceFeatures {
  const features = asRecord(asRecord(settings).features);
  const statusBar = asRecord(features.status_bar);
  const projectFiles = asRecord(features.project_files);
  const research = asRecord(features.research);

  const folders: Record<string, string> = {};
  for (const [projectId, raw] of Object.entries(asRecord(projectFiles.folders))) {
    if (typeof raw !== "string") continue;
    const normalized = normalizeProjectFilesFolder(raw);
    if (normalized) folders[projectId] = normalized;
  }

  const rawWindow = research.front_window_minutes;
  const frontWindowMinutes =
    typeof rawWindow === "number" && Number.isInteger(rawWindow) && rawWindow >= 1 && rawWindow <= MAX_RESEARCH_FRONT_WINDOW_MINUTES
      ? rawWindow
      : DEFAULT_RESEARCH_FRONT_WINDOW_MINUTES;

  const personalDaemonId =
    typeof research.personal_daemon_id === "string"
      ? research.personal_daemon_id.trim()
      : "";

  return {
    statusBar: {
      hiddenQuota: uniqueStrings(statusBar.hidden_quota),
    },
    projectFiles: {
      folders,
    },
    research: {
      defaultProjectMode: research.default_project_mode === "research" ? "research" : "development",
      frontWindowMinutes,
      personalDaemonId,
    },
  };
}

/**
 * Merges a features patch into raw workspace settings without dropping other
 * workspace or unknown feature keys.
 */
export function updateWorkspaceFeatures(
  settings: Record<string, unknown> | undefined | null,
  patch: Partial<WorkspaceFeatures>,
): Record<string, unknown> {
  const current = asRecord(settings);
  const currentFeatures = asRecord(current.features);
  const nextFeatures: Record<string, unknown> = { ...currentFeatures };

  if (patch.statusBar) {
    nextFeatures.status_bar = {
      ...asRecord(currentFeatures.status_bar),
      hidden_quota: uniqueStrings(patch.statusBar.hiddenQuota),
    };
  }
  if (patch.projectFiles) {
    const folders: Record<string, string> = {};
    for (const [projectId, folder] of Object.entries(patch.projectFiles.folders)) {
      const normalized = normalizeProjectFilesFolder(folder);
      if (normalized) folders[projectId] = normalized;
    }
    nextFeatures.project_files = {
      ...asRecord(currentFeatures.project_files),
      folders,
    };
  }
  if (patch.research) {
    nextFeatures.research = {
      ...asRecord(currentFeatures.research),
      default_project_mode: patch.research.defaultProjectMode === "research" ? "research" : "development",
      front_window_minutes: clampResearchFrontWindowMinutes(patch.research.frontWindowMinutes),
      personal_daemon_id: patch.research.personalDaemonId.trim(),
    };
  }

  return { ...current, features: nextFeatures };
}

export function isQuotaVisible(features: WorkspaceFeatures, key: string): boolean {
  return !features.statusBar.hiddenQuota.includes(key);
}

/** Applies a project's configured folder or returns the server default. */
export function projectFilesFolder(features: WorkspaceFeatures, projectId: string): string {
  return features.projectFiles.folders[projectId] ?? "";
}
