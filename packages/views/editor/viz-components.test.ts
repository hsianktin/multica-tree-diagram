import { beforeEach, describe, expect, it } from "vitest";
import { VIZ_COMPONENTS_CSS, VIZ_COMPONENTS_SCRIPT, VIZ_COMPONENT_TAGS } from "./viz-components";
import { buildVizDocument, defaultVizTheme } from "./viz-document";

// Runs the in-block renderer against the current jsdom document, as the
// sandboxed block does after parsing author markup.
function render(markup: string) {
  document.body.innerHTML = markup;
  new Function(VIZ_COMPONENTS_SCRIPT)();
  return document.body;
}

function errors(root: HTMLElement) {
  return Array.from(root.querySelectorAll("[data-viz-error]")).map(
    (el) => `${el.tagName}: ${el.getAttribute("data-viz-error")}`,
  );
}

describe("viz components", () => {
  beforeEach(() => {
    document.body.innerHTML = "";
  });

  it("ships with the document: CSS in the head, renderer before the bridge", () => {
    const doc = buildVizDocument("<v-bars></v-bars>", defaultVizTheme(false));
    expect(doc).toContain(VIZ_COMPONENTS_CSS);
    expect(doc.indexOf(VIZ_COMPONENTS_SCRIPT)).toBeGreaterThan(doc.indexOf("<v-bars>"));
    expect(doc.indexOf(VIZ_COMPONENTS_SCRIPT)).toBeLessThan(doc.indexOf("multica-viz:height"));
    // The renderer is embedded verbatim, so it must not end the script early.
    expect(VIZ_COMPONENTS_SCRIPT).not.toMatch(/<\/script/i);
  });

  it("draws value bars scaled to max, with author-formatted values and ticks", () => {
    const root = render(
      `<v-bars max="0.08" ticks="0,0.04,0.08">
        <v-bar label="Constant" value="0.0770" tone="muted"></v-bar>
        <v-bar label="CLE" value="0.0132" tone="2"></v-bar>
      </v-bars>`,
    );
    expect(errors(root)).toEqual([]);
    const fills = root.querySelectorAll<HTMLElement>(".vb-fill");
    expect(fills).toHaveLength(2);
    expect(fills[0]!.style.width).toBe("96.3%");
    expect(fills[1]!.style.background).toContain("var(--c2)");
    expect(root.querySelector(".vb-head b")?.textContent).toBe("0.0770");
    expect(Array.from(root.querySelectorAll(".vb-axis span")).map((s) => s.textContent)).toEqual([
      "0",
      "0.04",
      "0.08",
    ]);
  });

  it("draws range bars with an en-dash label and evenly generated ticks", () => {
    const root = render(
      `<v-bars max="100" ticks="4" unit="%"><v-bar label="CLE" from="35" to="50"></v-bar></v-bars>`,
    );
    const fill = root.querySelector<HTMLElement>(".vb-fill")!;
    expect(fill.style.left).toBe("35%");
    expect(fill.style.width).toBe("15%");
    expect(root.querySelector(".vb-range span")?.textContent).toBe("35–50%");
    expect(root.querySelectorAll(".vb-axis span")).toHaveLength(5);
  });

  it("aligns peak tracks, marks and the 5′→3′ axis in one labelled grid", () => {
    const root = render(
      `<v-tracks marks="0.4:4, 0.6:5" brackets="0.35-0.65:7" start="5′" end="3′" site="0.5:BP">
        <v-track label="Control" tone="7" peaks="0.4:1 0.6:.9 0.8:.5:2" back="0.4:.2"></v-track>
        <v-track label="Reads" spans="0.1-0.5, 0.2-0.5" rule="0.5"></v-track>
      </v-tracks>`,
    );
    expect(errors(root)).toEqual([]);
    const plots = root.querySelectorAll(".vt-plot");
    // marks row + 2 tracks + axis row
    expect(plots).toHaveLength(4);
    expect(root.querySelectorAll(".vt-label")).toHaveLength(4);
    const svgs = Array.from(plots).map((p) => p.querySelector("svg")!);
    const widths = new Set(svgs.map((s) => s.getAttribute("width")));
    expect(widths.size).toBe(1);
    expect(svgs[0]!.textContent).toBe("45");
    // Two tones in the peak row → two filled areas, plus the muted background series.
    expect(svgs[1]!.querySelectorAll("path")).toHaveLength(3);
    expect(svgs[2]!.querySelectorAll("rect")).toHaveLength(2);
    expect(svgs[3]!.querySelector("circle")).not.toBeNull();
    expect(svgs[3]!.textContent).toContain("BP");
  });

  it("renders gene, cells, fate, RNA and DNA glyphs without errors", () => {
    const root = render(
      `<v-gene name="C6orf10" exons="Exon 1, Exon 2" site="BP"></v-gene>
       <v-cells n="30" tone="3" label="HSC"></v-cells>
       <v-fate from="muted" to="2,5" labels="A, B"></v-fate>
       <v-rna n="3" label="Old RNA"></v-rna>
       <v-dna pol="0.5" arrow></v-dna>`,
    );
    expect(errors(root)).toEqual([]);
    expect(root.querySelectorAll(".vg-exon")).toHaveLength(2);
    expect(root.querySelector(".vg-site em")?.textContent).toBe("BP");
    expect(root.querySelector("v-cells svg")!.querySelectorAll("circle")).toHaveLength(30);
    expect(root.querySelector("v-fate svg")!.querySelectorAll("path[marker-end]")).toHaveLength(2);
    expect(root.querySelector("v-rna svg")!.querySelectorAll("path")).toHaveLength(3);
    expect(root.querySelector("v-dna rect")).not.toBeNull();
  });

  it("draws the same cluster for the same markup (deterministic seed)", () => {
    const a = render(`<v-cells n="12"></v-cells>`).innerHTML;
    const b = render(`<v-cells n="12"></v-cells>`).innerHTML;
    expect(a).toBe(b);
  });

  it("escapes author text and ignores unknown tones", () => {
    const root = render(
      `<v-bars><v-bar label="<img src=x onerror=alert(1)>" value="1" tone="url(javascript:x)"></v-bar></v-bars>`,
    );
    expect(root.querySelector("img")).toBeNull();
    expect(root.querySelector(".vb-head span")?.textContent).toBe("<img src=x onerror=alert(1)>");
    expect(root.querySelector<HTMLElement>(".vb-fill")!.style.background).not.toContain("javascript");
  });

  it("draws a line plot with nice linear ticks, a legend, markers, error bars and references", () => {
    const root = render(
      `<v-plot x-label="Time (h)" y-label="Count" height="200">
        <v-series label="WT" tone="1" points="0:1 1:3.4:0.5 2:2.9 3:6.1" markers></v-series>
        <v-series label="KO" tone="6" dash y="1 1.5 2 2.2" band="0:0.8:1.2 3:2:2.4"></v-series>
        <v-ref y="5" label="threshold"></v-ref>
      </v-plot>`,
    );
    expect(errors(root)).toEqual([]);
    const svg = root.querySelector("v-plot svg")!;
    expect(svg.getAttribute("height")).toBe("200");
    const ticks = (sel: string) =>
      Array.from(svg.querySelectorAll<SVGTextElement>("text"))
        .filter((t) => t.getAttribute("text-anchor") === sel)
        .map((t) => t.textContent);
    // y ticks are right-aligned: data 0.8..6.1 widens to a nice 0..8 range.
    expect(ticks("end")).toEqual(["0", "2", "4", "6", "8", "threshold"]);
    expect(svg.textContent).toContain("Time (h)");
    expect(svg.textContent).toContain("Count");
    const lines = Array.from(svg.querySelectorAll("g path")).filter((p) =>
      (p.getAttribute("style") ?? "").includes("stroke-width:2"),
    );
    expect(lines).toHaveLength(2);
    expect(lines[0]!.getAttribute("d")!.match(/[ML]/g)).toHaveLength(4);
    expect(lines[1]!.getAttribute("style")).toContain("stroke-dasharray:6 4");
    expect(svg.querySelectorAll("g circle")).toHaveLength(4);
    expect(svg.querySelector("g circle title")?.textContent).toBe("WT: (0, 1)");
    expect(svg.querySelector("g path[style*='fill-opacity:.16']")).not.toBeNull();
    expect(root.querySelectorAll(".vp-legend .key")).toHaveLength(2);
    expect(root.querySelector(".vp-legend .key.dash")?.textContent).toBe("KO");
  });

  it("draws log axes with decade ticks and drops non-positive points", () => {
    const root = render(
      `<v-plot x-scale="log" y-scale="log">
        <v-series points="1:0.0001 10:0.001 100:0.01 1000:0.1 0:5 10000:-1"></v-series>
      </v-plot>`,
    );
    expect(errors(root)).toEqual([]);
    const labels = Array.from(root.querySelectorAll("v-plot svg text")).map((t) => t.textContent);
    expect(labels).toContain("10⁻⁴");
    expect(labels).toContain("0.1");
    expect(labels).toContain("1000");
    const line = Array.from(root.querySelectorAll("v-plot g path")).find((p) =>
      (p.getAttribute("style") ?? "").includes("stroke-width:2"),
    )!;
    expect(line.getAttribute("d")!.match(/[ML]/g)).toHaveLength(4);
    // A single unnamed series gets no legend.
    expect(root.querySelector(".vp-legend")).toBeNull();
  });

  it("honours explicit ranges and tick lists, and escapes series labels", () => {
    const root = render(
      `<v-plot x-min="0" x-max="10" y-min="0" y-max="1" x-ticks="0,5,10" legend="true">
        <v-series label="<b>x</b>" points="0:0 10:1"></v-series>
      </v-plot>`,
    );
    const xt = Array.from(root.querySelectorAll("v-plot svg text"))
      .filter((t) => t.getAttribute("text-anchor") === "middle")
      .map((t) => t.textContent);
    expect(xt).toEqual(["0", "5", "10"]);
    expect(root.querySelector(".vp-legend b")).toBeNull();
    expect(root.querySelector(".vp-legend .key")?.textContent).toBe("<b>x</b>");
  });

  it("lists every tag it renders", () => {
    for (const tag of VIZ_COMPONENT_TAGS) expect(VIZ_COMPONENTS_SCRIPT).toContain(`"${tag}":`);
  });
});
