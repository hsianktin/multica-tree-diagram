/**
 * viz-document — builds the sandboxed document behind a ```viz (or ```svg)
 * fence: a "native" visual block that sizes itself to its content, follows
 * the host's width and light/dark theme, and ships a small layout vocabulary
 * (cards, columns, borders, text blocks) plus SVG helpers (tone palette,
 * arrowhead markers) so scientific illustrations do not need hand-written
 * colour plumbing.
 *
 * Pure string building — no DOM access — so it is unit-testable under node.
 * The host-side reader (`readHostVizTheme`) is the only function here that
 * touches the DOM, and it is only called from effects.
 *
 * Isolation model is the same as ```html blocks: the document runs in an
 * `allow-scripts` sandbox WITHOUT `allow-same-origin`, so it cannot reach the
 * app's cookies, storage or DOM. The only channel is postMessage, and the
 * host only accepts one message shape from it (a height), which it clamps.
 *
 * The figure vocabulary (panels, value cells, `<v-bars>`, `<v-tracks>`, …)
 * lives in viz-components.ts and is appended here.
 */

import { VIZ_COMPONENTS_CSS, VIZ_COMPONENTS_SCRIPT } from "./viz-components";

/** Host design tokens mirrored into the visual block. */
export interface VizTheme {
  dark: boolean;
  /** CSS variable name (without `--`) → value. */
  vars: Record<string, string>;
  fontFamily: string;
}

/**
 * Block variable ← host token. Block names are short and stable because
 * authors type them (`var(--fg)`); host tokens may be renamed freely as long
 * as this table follows.
 */
export const VIZ_TOKEN_MAP: ReadonlyArray<readonly [string, string]> = [
  ["fg", "foreground"],
  ["muted-fg", "muted-foreground"],
  ["faint", "faint-foreground"],
  ["bg", "background"],
  ["card", "card"],
  ["muted", "muted"],
  ["border", "input"],
  ["accent", "brand"],
  ["success", "success"],
  ["warning", "warning"],
  ["danger", "destructive"],
  ["info", "info"],
  ["chart-1", "chart-1"],
  ["chart-2", "chart-2"],
  ["chart-3", "chart-3"],
  ["chart-4", "chart-4"],
  ["chart-5", "chart-5"],
  ["radius", "radius"],
];

/** Fallbacks used when a host token cannot be read (SSR, tests, old hosts). */
const LIGHT_FALLBACK: Record<string, string> = {
  fg: "oklch(0.141 0.005 285.823)",
  "muted-fg": "oklch(0.505 0.016 285.938)",
  faint: "oklch(0.606 0.016 285.938)",
  bg: "oklch(0.985 0 0)",
  card: "oklch(1 0 0)",
  muted: "oklch(0.967 0.001 286.375)",
  border: "oklch(0.92 0.004 286.32)",
  accent: "oklch(0.55 0.16 255)",
  success: "oklch(0.55 0.16 145)",
  warning: "oklch(0.75 0.16 85)",
  danger: "oklch(0.577 0.245 27.325)",
  info: "oklch(0.55 0.18 250)",
  "chart-1": "oklch(0.55 0.16 255)",
  "chart-2": "oklch(0.66 0.13 255)",
  "chart-3": "oklch(0.76 0.10 255)",
  "chart-4": "oklch(0.85 0.06 255)",
  "chart-5": "oklch(0.92 0.03 255)",
  radius: "0.625rem",
};

const DARK_FALLBACK: Record<string, string> = {
  ...LIGHT_FALLBACK,
  fg: "oklch(0.985 0 0)",
  "muted-fg": "oklch(0.705 0.015 286.067)",
  faint: "oklch(0.60 0.015 286.067)",
  bg: "oklch(0.18 0.005 285.823)",
  card: "oklch(0.21 0.006 285.885)",
  muted: "oklch(0.274 0.006 286.033)",
  border: "oklch(1 0 0 / 15%)",
  accent: "oklch(0.65 0.16 255)",
  success: "oklch(0.65 0.15 145)",
  warning: "oklch(0.70 0.16 85)",
  danger: "oklch(0.704 0.191 22.216)",
  info: "oklch(0.65 0.18 250)",
  "chart-1": "oklch(0.72 0.16 255)",
  "chart-2": "oklch(0.62 0.13 255)",
  "chart-3": "oklch(0.52 0.10 255)",
  "chart-4": "oklch(0.42 0.06 255)",
  "chart-5": "oklch(0.32 0.03 255)",
};

const SYSTEM_FONTS =
  'system-ui, -apple-system, "Segoe UI", Roboto, "Helvetica Neue", "PingFang SC", "Noto Sans CJK SC", sans-serif';

export function defaultVizTheme(dark: boolean): VizTheme {
  return {
    dark,
    vars: { ...(dark ? DARK_FALLBACK : LIGHT_FALLBACK) },
    fontFamily: SYSTEM_FONTS,
  };
}

/**
 * Hue of each categorical tone (1–8). Chosen to stay distinguishable for
 * cell populations / lineages: blue, teal, green, amber, orange, red, violet,
 * pink. Lightness flips with the theme so tones keep contrast on both.
 */
const TONE_HUES = [255, 190, 145, 85, 50, 25, 300, 350] as const;
export const VIZ_TONE_COUNT = TONE_HUES.length;

/** Message the block posts to report its content height. */
export const VIZ_HEIGHT_MESSAGE = "multica-viz:height";
/** Message the host posts to retheme a mounted block without reloading it. */
export const VIZ_THEME_MESSAGE = "multica-viz:theme";

export const VIZ_MIN_HEIGHT_PX = 16;
export const VIZ_MAX_HEIGHT_PX = 6000;

/**
 * Validates a message from the block and returns the clamped height, or null
 * for anything else. The block runs author scripts, so the payload is
 * untrusted: only a finite number is accepted, and it is clamped so a block
 * cannot make itself arbitrarily tall.
 */
export function parseVizHeightMessage(data: unknown): number | null {
  if (typeof data !== "object" || data === null) return null;
  const record = data as Record<string, unknown>;
  if (record.type !== VIZ_HEIGHT_MESSAGE) return null;
  const height = record.height;
  if (typeof height !== "number" || !Number.isFinite(height)) return null;
  return Math.min(VIZ_MAX_HEIGHT_PX, Math.max(VIZ_MIN_HEIGHT_PX, Math.ceil(height)));
}

/** A value may not close the surrounding <style> element or open a rule. */
function cssValue(value: string): string {
  return value.replace(/[<>{}]/g, "").replace(/;/g, "").trim();
}

/** The theme-dependent `:root` rule: host tokens plus the tone palette. */
export function vizThemeCss(theme: VizTheme): string {
  const fallback = theme.dark ? DARK_FALLBACK : LIGHT_FALLBACK;
  const lines: string[] = [`color-scheme: ${theme.dark ? "dark" : "light"};`];
  for (const [name] of VIZ_TOKEN_MAP) {
    const raw = theme.vars[name];
    const value = raw && cssValue(raw) ? cssValue(raw) : fallback[name];
    lines.push(`--${name}: ${value};`);
  }
  const toneL = theme.dark ? 0.74 : 0.58;
  const toneC = theme.dark ? 0.13 : 0.15;
  TONE_HUES.forEach((hue, i) => {
    const n = i + 1;
    lines.push(`--c${n}: oklch(${toneL} ${toneC} ${hue});`);
    lines.push(`--c${n}-soft: color-mix(in oklch, var(--c${n}) ${theme.dark ? 24 : 16}%, transparent);`);
  });
  lines.push(`--font: ${cssValue(theme.fontFamily) || SYSTEM_FONTS};`);
  return `:root{${lines.join("")}}`;
}

function toneRules(): string {
  const rules: string[] = [];
  for (let n = 1; n <= VIZ_TONE_COUNT; n++) {
    rules.push(
      `.tone-${n}{--tone:var(--c${n});--tone-soft:var(--c${n}-soft)}`,
      `.c${n}{color:var(--c${n})}`,
      `.fill-${n}{fill:var(--c${n})}`,
      `.soft-${n}{fill:var(--c${n}-soft)}`,
      `.stroke-${n}{stroke:var(--c${n})}`,
    );
  }
  return rules.join("");
}

/**
 * Theme-independent stylesheet: the layout vocabulary authors compose with.
 * Everything is expressed through the variables above, so a theme switch only
 * swaps the `:root` rule.
 */
export const VIZ_BASE_CSS = [
  "*,*::before,*::after{box-sizing:border-box}",
  "html,body{margin:0;background:transparent}",
  // flow-root contains child margins so the measured height is the real one.
  "body{display:flow-root;padding:1px;color:var(--fg);font-family:var(--font);font-size:14px;line-height:1.55;-webkit-font-smoothing:antialiased;overflow-wrap:anywhere}",
  "h1,h2,h3,h4{margin:0 0 .4em;line-height:1.3;font-weight:600}",
  "h1{font-size:20px}h2{font-size:17px}h3{font-size:15px}h4{font-size:14px}",
  "p{margin:0 0 .6em}p:last-child{margin-bottom:0}",
  "ul,ol{margin:0 0 .6em;padding-left:1.25em}",
  "a{color:var(--accent)}",
  "code{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:.92em;background:var(--muted);padding:.1em .35em;border-radius:4px}",
  "hr{border:0;border-top:1px solid var(--border);margin:12px 0}",
  "table{border-collapse:collapse;width:100%}th,td{border-bottom:1px solid var(--border);padding:6px 8px;text-align:left}th{font-weight:600;color:var(--muted-fg)}",
  // Text blocks
  ".muted{color:var(--muted-fg)}.faint{color:var(--faint)}",
  ".small{font-size:12px;line-height:1.45}.big{font-size:17px}",
  ".label{font-size:11px;font-weight:600;letter-spacing:.06em;text-transform:uppercase;color:var(--muted-fg)}",
  ".lede{font-size:15px;color:var(--muted-fg)}",
  ".stat{font-size:24px;font-weight:600;line-height:1.2;font-variant-numeric:tabular-nums}",
  ".center{text-align:center}.right{text-align:right}",
  // Containers
  ".card{background:var(--card);border:1px solid var(--border);border-radius:var(--radius);padding:12px 14px;min-width:0}",
  ".card .card{background:var(--muted);padding:10px 12px}",
  ".card .card .card{background:var(--card)}",
  ".box{border:1px solid var(--border);border-radius:6px;padding:8px 10px;min-width:0}",
  ".dashed{border-style:dashed}",
  ".note{border-left:3px solid var(--tone,var(--accent));background:var(--tone-soft,var(--muted));padding:8px 12px;border-radius:0 6px 6px 0}",
  ".pill{display:inline-flex;align-items:center;gap:4px;border:1px solid var(--tone,var(--border));background:var(--tone-soft,transparent);color:var(--fg);border-radius:999px;padding:1px 8px;font-size:12px;line-height:18px;white-space:nowrap}",
  ".dot{display:inline-block;width:.6em;height:.6em;border-radius:50%;background:var(--tone,var(--accent));vertical-align:.05em}",
  ".card[class*='tone-'],.box[class*='tone-']{border-color:color-mix(in oklch,var(--tone) 55%,var(--border));background:linear-gradient(var(--tone-soft),var(--tone-soft)) var(--card)}",
  ".accent-top{border-top:3px solid var(--tone,var(--accent))}",
  // Layout
  ".stack{display:flex;flex-direction:column;gap:var(--gap,10px)}",
  ".row{display:flex;flex-wrap:wrap;align-items:center;gap:var(--gap,8px)}",
  ".between{justify-content:space-between}",
  ".grow{flex:1 1 0;min-width:0}",
  // Auto-fit columns wrap by themselves as the block narrows.
  ".cols{display:grid;gap:var(--gap,12px);grid-template-columns:repeat(auto-fit,minmax(min(100%,var(--col-min,180px)),1fr))}",
  ".cols-2{display:grid;gap:var(--gap,12px);grid-template-columns:repeat(2,minmax(0,1fr))}",
  ".cols-3{display:grid;gap:var(--gap,12px);grid-template-columns:repeat(3,minmax(0,1fr))}",
  ".cols-4{display:grid;gap:var(--gap,12px);grid-template-columns:repeat(4,minmax(0,1fr))}",
  "@media (max-width:560px){.cols-3,.cols-4{grid-template-columns:repeat(2,minmax(0,1fr))}}",
  "@media (max-width:380px){.cols-2,.cols-3,.cols-4{grid-template-columns:minmax(0,1fr)}}",
  ".span-2{grid-column:span 2}.span-all{grid-column:1/-1}",
  ".flow{display:flex;flex-wrap:wrap;align-items:center;gap:6px}",
  ".flow>.arrow::before{content:'\\2192';color:var(--muted-fg)}",
  // SVG
  "svg{display:block;max-width:100%;height:auto;overflow:visible}",
  "svg text{fill:currentColor;font-family:var(--font);font-size:12px}",
  // Text-only: a `.muted` connector path must stay unfilled (see `.line`).
  "svg text.muted,svg tspan.muted{fill:var(--muted-fg)}",
  ".line{fill:none;stroke:currentColor;stroke-width:1.5;stroke-linecap:round;stroke-linejoin:round}",
  ".line.muted{stroke:var(--muted-fg)}.line.dashed{stroke-dasharray:4 4}",
  ".fill-fg{fill:var(--fg)}.fill-muted{fill:var(--muted)}.fill-card{fill:var(--card)}.fill-accent{fill:var(--accent)}",
  ".stroke-fg{stroke:var(--fg)}.stroke-border{stroke:var(--border)}.stroke-muted{stroke:var(--muted-fg)}.stroke-accent{stroke:var(--accent)}",
  toneRules(),
].join("\n");

/**
 * Shared arrowhead markers. Markers resolve within the whole document, so
 * every author SVG can use `marker-end="url(#arrow)"` (or `#arrow-1`..`#arrow-8`
 * for a tone, `#arrow-muted`) without declaring its own <defs>.
 */
function markerDefs(): string {
  const marker = (id: string, fill: string) =>
    `<marker id="${id}" viewBox="0 0 10 10" refX="8.5" refY="5" markerWidth="7" markerHeight="7" markerUnits="userSpaceOnUse" orient="auto-start-reverse"><path d="M0 0L10 5L0 10z" style="fill:${fill}"/></marker>`;
  const markers = [marker("arrow", "var(--fg)"), marker("arrow-muted", "var(--muted-fg)")];
  for (let n = 1; n <= VIZ_TONE_COUNT; n++) markers.push(marker(`arrow-${n}`, `var(--c${n})`));
  return `<svg width="0" height="0" style="position:absolute" aria-hidden="true" focusable="false"><defs>${markers.join("")}</defs></svg>`;
}

/**
 * In-block bridge: reports the content height whenever it changes, and
 * accepts theme updates from the host. Only the parent may retheme the block.
 */
const BRIDGE_SCRIPT = `(function(){
var last=-1;
function report(){var b=document.body;if(!b)return;var h=Math.ceil(b.getBoundingClientRect().height);if(h!==last){last=h;parent.postMessage({type:"${VIZ_HEIGHT_MESSAGE}",height:h},"*");}}
if(typeof ResizeObserver==="function"){new ResizeObserver(report).observe(document.body);}
addEventListener("load",report);
if(document.fonts&&document.fonts.ready){document.fonts.ready.then(report);}
addEventListener("message",function(e){if(e.source!==parent)return;var d=e.data;if(!d||d.type!=="${VIZ_THEME_MESSAGE}"||typeof d.css!=="string")return;var s=document.getElementById("multica-viz-theme");if(s)s.textContent=d.css;document.documentElement.setAttribute("data-theme",d.dark?"dark":"light");report();});
report();
})();`;

/**
 * Wraps author markup as a complete document. An ```svg fence is the same
 * pipeline: its body is simply an <svg> element.
 */
export function buildVizDocument(body: string, theme: VizTheme): string {
  return [
    "<!doctype html>",
    `<html data-theme="${theme.dark ? "dark" : "light"}">`,
    "<head>",
    '<meta charset="utf-8">',
    '<meta name="viewport" content="width=device-width,initial-scale=1">',
    `<style id="multica-viz-theme">${vizThemeCss(theme)}</style>`,
    `<style>${VIZ_BASE_CSS}\n${VIZ_COMPONENTS_CSS}</style>`,
    "</head>",
    "<body>",
    markerDefs(),
    body,
    // Components render before the bridge takes its first measurement.
    `<script>${VIZ_COMPONENTS_SCRIPT}</script>`,
    `<script>${BRIDGE_SCRIPT}</script>`,
    "</body>",
    "</html>",
  ].join("\n");
}

/** Message the host posts to retheme a mounted block. */
export function vizThemeMessage(theme: VizTheme): { type: string; css: string; dark: boolean } {
  return { type: VIZ_THEME_MESSAGE, css: vizThemeCss(theme), dark: theme.dark };
}

/**
 * Reads the host theme as seen by `el` — scoped token overrides on an
 * ancestor are honoured, and dark mode is the nearest `.dark` ancestor.
 * Effect-only: touches the DOM.
 */
export function readHostVizTheme(el: Element | null): VizTheme {
  const target = el ?? (typeof document !== "undefined" ? document.documentElement : null);
  if (!target || typeof getComputedStyle !== "function") return defaultVizTheme(false);
  const dark = target.closest(".dark") != null;
  const style = getComputedStyle(target);
  const vars: Record<string, string> = {};
  for (const [name, token] of VIZ_TOKEN_MAP) {
    const value = style.getPropertyValue(`--${token}`).trim();
    if (value) vars[name] = value;
  }
  const hostFont = style.fontFamily?.trim();
  return {
    dark,
    vars: { ...(dark ? DARK_FALLBACK : LIGHT_FALLBACK), ...vars },
    fontFamily: hostFont ? `${hostFont}, ${SYSTEM_FONTS}` : SYSTEM_FONTS,
  };
}
