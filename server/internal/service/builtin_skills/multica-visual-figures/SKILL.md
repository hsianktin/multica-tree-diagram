---
name: multica-visual-figures
description: "Use when an issue comment, issue description, chat reply or Project Home brief should show a figure — a schematic, a multi-panel summary, line plots, bar or range charts, coverage tracks, gene or cell diagrams — drawn natively in Multica with a viz fence instead of an image or Mermaid."
user-invocable: false
---

# Visual figures in Multica Markdown

Every Markdown surface (comments, issue descriptions, chat, Project Home)
renders a fenced block whose language is `viz` as a native figure: HTML plus
inline SVG in a sandbox, borderless, sized to its content, following the
reader's width and light/dark theme. A `svg` fence takes a bare `<svg>`.

Use it when layout, a scientific drawing or a small data plot carries the
point. Use Mermaid for plain flowcharts. `<v-plot>` handles line plots of up
to a few hundred points per series; for dense scatter, heatmaps or anything
needing a real plotting library, attach a PNG.

Rules:

- Close the fence. An unclosed fence stays plain code.
- Colour only through tones: `tone="1"`…`"8"` (blue, teal, green, amber,
  orange, red, violet, pink), `muted`, `accent`. Never hard-code hex colours;
  they break dark mode.
- Positions on a sequence are fractions `0`…`1`, never pixels.
- No external scripts, fonts or images: the sandbox has no network origin.
- Mark illustrative glyphs as such ("schematic, not data") when a reader
  could mistake them for measurements.

## Layout classes (HTML)

| Class | Use |
| --- | --- |
| `fig` (on `<figure>`), `figcaption`, `caption` | Figure frame; caption `<b>Fig. 1</b> text` |
| `card`, `box`, `note`, `banner` | Containers; nested cards alternate fills; `banner` is the summary strip |
| `cols` (auto-fit), `cols-2/3/4`, `divided` | Columns that stack on narrow screens; `divided` adds rules between |
| `row`, `stack`, `between`, `grow`, `center` | Flex helpers; set `style="--gap:16px"` to change spacing |
| `panel`, `panel-head`, `tag`, `chip` | Lettered panel: `<h2 class="panel-head"><span class="tag">A</span><span class="chip">Title</span></h2>` |
| `eyebrow`, `title`, `muted`, `small`, `source` | Text roles |
| `kv` | Grid of rounded value cells, `style="--kv-cols:3"`; a cell with `tone-N` is tinted |
| `keys` + `key tone-N` (`key line` for a line swatch) | Legend |
| `bullets`, `pill`, `stat`, `down` | Dotted list, pill, big number, centred ↓ |

Any container takes `tone-N` or `tone-muted`.

## Figure tags (drawn by the block)

| Tag | Attributes |
| --- | --- |
| `<v-bars>` with `<v-bar>` children | bars: `min`, `max`, `ticks` (`"0,0.02,0.04"` or a count `"4"`), `unit`, `thickness`, `track="false"`; bar: `label`, `value` (shown as written) or `from`+`to` (range), `text`, `tone` |
| `<v-tracks>` with `<v-track>` children | tracks: `start`, `end` (axis ends, e.g. `5′` `3′`), `site="0.5:BP"`, `exon="3′SS"` (block at the 3′ end), `marks="0.4:4, 0.6:5"`, `brackets="0.35-0.65:7"`, `height`, `width` (peak σ, default 0.03), `axis-tone`, `site-tone`; track: `label`, `badge`, `tone`, `peaks="x:h x:h:tone"`, `back="x:h"` (grey background series), or `spans="a-b, a-b"` with `rule="x"` |
| `<v-gene>` | `name`, `exons="Exon 1, Exon 2"`, `site="BP"`, `site-at` (intron index), `tone`, `intron-tone`, `site-tone` |
| `<v-cells>` | `n`, `tone`, `size` (px), `label`, `seed` |
| `<v-fate>` | `from` (tone), `to="2,5"` (target tones), `labels="A, B"`, `label`, `n`, `size`, `w` |
| `<v-rna>` | `n` strands, `tone`, `label`, `w` |
| `<v-dna>` | `pol="0.5"` (polymerase position), `arrow`, `tone`, `w` |
| `<v-plot>` with `<v-series>` / `<v-ref>` children | plot: `x-label`, `y-label`, `title`, `height` (px, default 220), `x-scale`/`y-scale="log"`, `x-min` `x-max` `y-min` `y-max` (default: data range widened to nice ticks; `nice="false"` keeps it exact), `x-ticks`/`y-ticks` (count `"4"` or list `"0,5,10"`), `grid="false"`, `legend="true\|false"` (default: on with ≥2 named series), `markers` (default for all series), `thickness`; series: `label`, `tone`, `points="x:y x:y:err …"` (`err` draws an error bar) or `y="1 2 3"` with optional `x="…"` (default 0,1,2…), `markers` / `markers="open\|square\|none"`, `dash`, `area`, `band="x:lo:hi …"` (shaded interval); ref: `y="0.5"` or `x="10"`, `label`, `tone` (dashed reference line) |

Plot values are real data units, not fractions; the plot scales them.
Log axes drop points ≤ 0. Markers show `(x, y)` on hover.

Peak heights are absolute (0–1), so rows in one `<v-tracks>` are comparable;
all rows share one x-axis and the label column aligns them.

Raw SVG still works alongside the tags: classes `fill-N`, `soft-N`,
`stroke-N`, `line`, and markers `url(#arrow)`, `url(#arrow-N)`,
`url(#arrow-muted)` need no `<defs>`.

## Minimal examples

````markdown
```viz
<figure class="fig card">
  <div class="title">Fate-prediction error</div>
  <v-bars max="0.08" ticks="0,0.04,0.08">
    <v-bar label="Constant noise" value="0.0770" tone="muted"></v-bar>
    <v-bar label="CLE" value="0.0132" tone="2"></v-bar>
  </v-bars>
  <figcaption><b>Fig. 2</b> Simulation benchmark</figcaption>
</figure>
```
````

````markdown
```viz
<v-tracks marks="0.4:4, 0.58:5" start="5′" end="3′" site="0.5:BP">
  <v-track label="Control" tone="7" peaks="0.4:1 0.58:.9 0.8:.6:2"></v-track>
  <v-track label="KD" tone="7" peaks="0.4:.4 0.58:.35 0.8:1:2"></v-track>
</v-tracks>
```
````

````markdown
```viz
<v-plot x-label="Epoch" y-label="Loss" y-scale="log">
  <v-series label="Train" tone="1" points="1:0.9 5:0.31 10:0.12 20:0.05" markers></v-series>
  <v-series label="Val" tone="6" dash points="1:0.95 5:0.4:0.05 10:0.2:0.03 20:0.15:0.02"></v-series>
  <v-ref y="0.1" label="target"></v-ref>
</v-plot>
```
````

Full worked figures (a three-panel splicing readout, a research-aims
diagram with cell fates and RNA, a bar/range benchmark, a line plot with
bands and reference lines) are in
`references/figure-recipes.md`. Copy the closest one and edit it.

## Check before posting

- Read the fence once for unbalanced tags; a missing `</v-tracks>` swallows
  the rest of the figure.
- Keep labels short: at phone width `cols-3` collapses to one column, and a
  long track label narrows its plot.
- After posting, open the comment and confirm it renders as a figure, not
  code. An old desktop build shows code; that is expected.
