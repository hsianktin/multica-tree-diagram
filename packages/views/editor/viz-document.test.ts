// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  VIZ_HEIGHT_MESSAGE,
  VIZ_MAX_HEIGHT_PX,
  VIZ_MIN_HEIGHT_PX,
  VIZ_THEME_MESSAGE,
  buildVizDocument,
  defaultVizTheme,
  parseVizHeightMessage,
  vizThemeCss,
  vizThemeMessage,
} from "./viz-document";

describe("buildVizDocument", () => {
  it("wraps the author markup in a themed document with the bridge script", () => {
    const doc = buildVizDocument('<div class="card">hi</div>', defaultVizTheme(false));
    expect(doc.startsWith("<!doctype html>")).toBe(true);
    expect(doc).toContain('<html data-theme="light">');
    expect(doc).toContain('<div class="card">hi</div>');
    expect(doc).toContain('id="multica-viz-theme"');
    expect(doc).toContain(VIZ_HEIGHT_MESSAGE);
    // Shared arrowheads are declared once for every author SVG.
    expect(doc).toContain('<marker id="arrow"');
    expect(doc).toContain('<marker id="arrow-8"');
    // Layout vocabulary ships with the block.
    expect(doc).toContain(".cols{display:grid");
    expect(doc).toContain(".card .card{");
  });

  it("marks dark documents dark", () => {
    const doc = buildVizDocument("<svg></svg>", defaultVizTheme(true));
    expect(doc).toContain('<html data-theme="dark">');
    expect(doc).toContain("color-scheme: dark;");
  });
});

describe("vizThemeCss", () => {
  it("emits every block variable and the tone palette", () => {
    const css = vizThemeCss(defaultVizTheme(false));
    for (const name of ["fg", "muted-fg", "border", "card", "accent", "c1", "c8", "c3-soft", "font"]) {
      expect(css).toContain(`--${name}:`);
    }
  });

  it("uses host values and falls back for missing ones", () => {
    const theme = defaultVizTheme(false);
    theme.vars = { fg: "rgb(1, 2, 3)" };
    const css = vizThemeCss(theme);
    expect(css).toContain("--fg: rgb(1, 2, 3);");
    expect(css).toContain("--accent: oklch(0.55 0.16 255);");
  });

  it("cannot be broken out of by a hostile token value", () => {
    const theme = defaultVizTheme(false);
    theme.vars = { fg: "red}</style><script>alert(1)</script>{" };
    theme.fontFamily = "x;}body{display:none";
    const css = vizThemeCss(theme);
    expect(css).not.toContain("</style>");
    expect(css).not.toMatch(/\}body/);
    // Exactly one rule: the :root block.
    expect(css.split("{").length).toBe(2);
  });

  it("flips tone lightness with the theme", () => {
    expect(vizThemeCss(defaultVizTheme(false))).toContain("--c1: oklch(0.58 0.15 255);");
    expect(vizThemeCss(defaultVizTheme(true))).toContain("--c1: oklch(0.74 0.13 255);");
  });
});

describe("parseVizHeightMessage", () => {
  it("accepts a height message and rounds up", () => {
    expect(parseVizHeightMessage({ type: VIZ_HEIGHT_MESSAGE, height: 120.2 })).toBe(121);
  });

  it("clamps to the allowed range", () => {
    expect(parseVizHeightMessage({ type: VIZ_HEIGHT_MESSAGE, height: 1e9 })).toBe(VIZ_MAX_HEIGHT_PX);
    expect(parseVizHeightMessage({ type: VIZ_HEIGHT_MESSAGE, height: -5 })).toBe(VIZ_MIN_HEIGHT_PX);
  });

  it("rejects anything else", () => {
    for (const data of [
      null,
      "multica-viz:height",
      { type: "other", height: 10 },
      { type: VIZ_HEIGHT_MESSAGE, height: "10" },
      { type: VIZ_HEIGHT_MESSAGE, height: Number.NaN },
      { type: VIZ_HEIGHT_MESSAGE, height: Number.POSITIVE_INFINITY },
    ]) {
      expect(parseVizHeightMessage(data)).toBeNull();
    }
  });
});

describe("vizThemeMessage", () => {
  it("carries the rebuilt :root rule", () => {
    const message = vizThemeMessage(defaultVizTheme(true));
    expect(message.type).toBe(VIZ_THEME_MESSAGE);
    expect(message.dark).toBe(true);
    expect(message.css.startsWith(":root{color-scheme: dark;")).toBe(true);
  });
});
