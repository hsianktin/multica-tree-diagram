// Project Home templates (DEMO1-462).
//
// One shared ROOT template lays out every project's Home; each project may
// carry a small OVERRIDE on top of it (hide a section, add one, retitle,
// give it a cover). Both live in `workspace.settings.project_home`, so a
// change to the root reaches every project that has not opted out of it.
//
//   settings.project_home = {
//     version: 1,
//     root: { sections: [...] },
//     projects: { "<project-id>": { cover?, accent?, hide?, add?, patch? } }
//   }
//
// Section types the renderer knows are listed in PROJECT_HOME_SECTION_TYPES.
// Where a section lands is decided by its type, not its position: work
// (lanes, shipped, brief, markdown) fills the main column, context (links,
// rhythm, crew, resources) the side column; order holds within a column.
// An unknown type is kept (a newer client or a plugin may draw it) and simply
// skipped by renderers that cannot.

export const PROJECT_HOME_SETTINGS_KEY = "project_home";

export const PROJECT_HOME_SECTION_TYPES = [
  "hero",
  "actions",
  "spectrum",
  "lanes",
  "brief",
  "rhythm",
  "crew",
  "shipped",
  "resources",
  "links",
  "markdown",
] as const;

export type ProjectHomeSectionType = (typeof PROJECT_HOME_SECTION_TYPES)[number];

/** A link tile: an installer, a doc, a dashboard. */
export interface ProjectHomeLink {
  label: string;
  url: string;
  /** Second line under the label: file type, size, platform. */
  note?: string;
  /** lucide-style hint the renderer maps to a glyph: download, link, book, terminal… */
  icon?: string;
}

/** A built-in or link action on the actions row. */
export interface ProjectHomeAction {
  /** `new_issue`, `issues`, `copy_markdown`, or `link` (with url). */
  kind: string;
  label?: string;
  url?: string;
}

export interface ProjectHomeSection {
  /** Stable handle for `hide`, `patch` and `after`. Defaults to `type`. */
  id?: string;
  type: ProjectHomeSectionType | (string & {});
  title?: string;
  /** links */
  items?: ProjectHomeLink[];
  /** actions */
  actions?: ProjectHomeAction[];
  /** markdown */
  body?: string;
}

export interface ProjectHomeTemplate {
  sections: ProjectHomeSection[];
}

export interface ProjectHomeOverride {
  /** Image URL for the Home banner and the Projects gallery. */
  cover?: string;
  /** Attribution shown on the cover: "Author · License · Source". */
  cover_credit?: string;
  /** Where the cover came from, linked from the credit. */
  cover_source?: string;
  /** CSS color for the hero glow. */
  accent?: string;
  /** Section ids to drop from the root. */
  hide?: string[];
  /** Sections to insert; `after` names a section id, absent = append. */
  add?: (ProjectHomeSection & { after?: string })[];
  /** Field overrides for root sections, keyed by section id. */
  patch?: Record<string, Partial<ProjectHomeSection>>;
}

export interface ProjectHomeSettings {
  version: 1;
  root: ProjectHomeTemplate;
  projects: Record<string, ProjectHomeOverride>;
}

export interface ResolvedProjectHome {
  cover: string | null;
  coverCredit: string | null;
  coverSource: string | null;
  accent: string | null;
  sections: (ProjectHomeSection & { id: string })[];
}

export const DEFAULT_PROJECT_HOME_TEMPLATE: ProjectHomeTemplate = {
  sections: [
    { type: "hero" },
    { type: "actions", actions: [{ kind: "new_issue" }, { kind: "issues" }, { kind: "copy_markdown" }] },
    { type: "lanes" },
    { type: "shipped" },
    { type: "brief" },
    { type: "rhythm" },
    { type: "crew" },
    { type: "resources" },
  ],
};

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function sectionId(section: ProjectHomeSection) {
  return section.id || section.type;
}

function cleanSection(raw: unknown): ProjectHomeSection | null {
  if (!isRecord(raw) || typeof raw.type !== "string" || !raw.type) return null;
  const section: ProjectHomeSection = { type: raw.type };
  if (typeof raw.id === "string" && raw.id) section.id = raw.id;
  if (typeof raw.title === "string") section.title = raw.title;
  if (typeof raw.body === "string") section.body = raw.body;
  if (Array.isArray(raw.items)) {
    section.items = raw.items.filter(
      (item): item is ProjectHomeLink =>
        isRecord(item) && typeof item.label === "string" && typeof item.url === "string",
    );
  }
  if (Array.isArray(raw.actions)) {
    section.actions = raw.actions.filter(
      (action): action is ProjectHomeAction => isRecord(action) && typeof action.kind === "string",
    );
  }
  if (typeof raw.after === "string") (section as { after?: string }).after = raw.after;
  return section;
}

/**
 * Whether a stored cover can be an <img> source. Older CLIs saved a bare
 * attachment ID ("01a1…"), which the browser resolves as a page path and
 * shows as a broken image; such a value is treated as no cover.
 */
export function isImageSrc(value: unknown): value is string {
  return typeof value === "string" && /^(\/uploads\/|https?:\/\/|data:image\/|blob:)/.test(value.trim());
}

/**
 * Read `workspace.settings.project_home`, tolerating anything a hand edit or
 * an older client may have left there. Never throws.
 */
export function readProjectHomeSettings(settings: Record<string, unknown> | null | undefined): ProjectHomeSettings {
  const raw = settings?.[PROJECT_HOME_SETTINGS_KEY];
  const out: ProjectHomeSettings = { version: 1, root: DEFAULT_PROJECT_HOME_TEMPLATE, projects: {} };
  if (!isRecord(raw)) return out;
  if (isRecord(raw.root) && Array.isArray(raw.root.sections)) {
    const sections = raw.root.sections.map(cleanSection).filter((s): s is ProjectHomeSection => s !== null);
    if (sections.length > 0) out.root = { sections };
  }
  if (isRecord(raw.projects)) {
    for (const [projectId, value] of Object.entries(raw.projects)) {
      if (!isRecord(value)) continue;
      const override: ProjectHomeOverride = {};
      if (isImageSrc(value.cover)) override.cover = value.cover;
      if (typeof value.cover_credit === "string" && value.cover_credit) override.cover_credit = value.cover_credit;
      if (typeof value.cover_source === "string" && value.cover_source) override.cover_source = value.cover_source;
      if (typeof value.accent === "string" && value.accent) override.accent = value.accent;
      if (Array.isArray(value.hide)) override.hide = value.hide.filter((h): h is string => typeof h === "string");
      if (Array.isArray(value.add)) {
        override.add = value.add.map(cleanSection).filter((s): s is ProjectHomeSection => s !== null);
      }
      if (isRecord(value.patch)) {
        override.patch = {};
        for (const [id, patch] of Object.entries(value.patch)) {
          if (!isRecord(patch)) continue;
          const cleaned = cleanSection({ type: "_", ...patch });
          if (!cleaned) continue;
          const { type: _type, ...rest } = cleaned;
          override.patch[id] = typeof patch.type === "string" ? { ...rest, type: patch.type } : rest;
        }
      }
      out.projects[projectId] = override;
    }
  }
  return out;
}

/**
 * The settings object to PATCH back, preserving unrelated workspace settings.
 * A root that is still the built-in default is left out, so a later change
 * to the default reaches workspaces that never customized it.
 */
export function writeProjectHomeSettings(
  settings: Record<string, unknown> | null | undefined,
  next: ProjectHomeSettings,
): Record<string, unknown> {
  const { root, ...rest } = next;
  const stored = root === DEFAULT_PROJECT_HOME_TEMPLATE ? rest : next;
  return { ...(settings ?? {}), [PROJECT_HOME_SETTINGS_KEY]: stored };
}

/** Root template + one project's override → the section list to render. */
export function resolveProjectHome(
  template: ProjectHomeTemplate,
  override: ProjectHomeOverride | undefined,
): ResolvedProjectHome {
  const hidden = new Set(override?.hide ?? []);
  const sections: (ProjectHomeSection & { id: string })[] = template.sections
    .filter((s) => !hidden.has(sectionId(s)))
    .map((s) => ({ ...s, ...(override?.patch?.[sectionId(s)] ?? {}), id: sectionId(s) }));

  const taken = new Set(sections.map((s) => s.id));
  for (const added of override?.add ?? []) {
    const { after, ...rest } = added as ProjectHomeSection & { after?: string };
    let id = sectionId(rest);
    for (let n = 2; taken.has(id); n++) id = `${sectionId(rest)}-${n}`;
    taken.add(id);
    const section = { ...rest, id };
    const anchor = after ? sections.findIndex((s) => s.id === after) : -1;
    if (anchor >= 0) sections.splice(anchor + 1, 0, section);
    else sections.push(section);
  }

  return {
    cover: override?.cover ?? null,
    coverCredit: override?.cover ? override.cover_credit ?? null : null,
    coverSource: override?.cover ? override.cover_source ?? null : null,
    accent: override?.accent ?? null,
    sections,
  };
}
