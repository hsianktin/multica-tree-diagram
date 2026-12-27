# Figure recipes

Four complete `viz` figures, each checked in headless Chromium at 900px and
380px in light and dark mode. Copy the closest, replace the text and data,
and keep the structure. Put each one inside a fence that opens with three
backticks plus `viz` and closes with three backticks.

## 1. Multi-panel scientific readout (lettered panels, tracks, value cells)

Shows: `panel` / `panel-head` / `tag` / `chip`, `cols-3 divided`, `<v-gene>`,
`kv` value cells, `<v-tracks>` with peaks, a grey background series, read
spans, marks, brackets, a branch-point site and a 3′SS exon, a legend and a
summary `banner`.

```html
<div class="fig">
<h1>3. Functional tests and their actual readouts</h1>
<section class="panel">
  <h2 class="panel-head"><span class="tag">A</span><span class="chip">ATP-dependent in-vitro splicing (C6orf10 minigene)</span></h2>
  <div class="cols-3 divided" style="--gap:16px">
    <div class="stack">
      <v-gene name="C6orf10" exons="Exon 1, Exon 2" site="BP"></v-gene>
      <div class="kv"><span class="head">A / B truncation reads</span><span class="tone-7">+ ATP</span><span class="tone-7">abundant</span><span>− ATP</span><span>≥ 18× ↓</span><span class="head">Spliced-junction reads</span><span class="tone-7">+ ATP</span><span class="tone-7">364</span><span>− ATP</span><span>5</span></div>
    </div>
    <div class="stack">
      <div class="row between"><span class="chip">Spliceosome iCLIP: peaks 4/5</span><span class="chip tone-7">~11× ↑</span></div>
      <div class="row" style="--gap:14px"><span class="key line tone-7">+ ATP</span><span class="key line tone-muted">− ATP</span></div>
      <v-tracks marks="0.4:4, 0.58:5" start="5′" end="3′" site="0.5:BP" height="64">
        <v-track tone="7" peaks="0.4:1 0.58:0.95" back="0.4:.18 0.58:.15"></v-track>
      </v-tracks>
    </div>
    <div class="stack">
      <div class="title">Lariat-derived cDNA truncations</div>
      <v-tracks start="5′" end="3′" site="0.5:BP">
        <v-track label="A" badge spans="0.05-0.45, 0.12-0.45, 0.2-0.45, 0.28-0.45" rule="0.45"></v-track>
        <v-track label="B" badge spans="0.52-0.92, 0.52-0.85, 0.52-0.78, 0.52-0.7" rule="0.52"></v-track>
      </v-tracks>
    </div>
  </div>
  <div class="source">● Only ~1% of total reads mapped to the added substrate or its product.</div>
</section>
<section class="panel">
  <h2 class="panel-head"><span class="tag">B</span><span class="chip">PRPF8 knockdown</span></h2>
  <div class="cols-3 divided" style="--gap:16px">
    <div class="stack">
      <v-tracks marks="0.1:1, 0.2:2, 0.45:4, 0.55:5, 0.8:6, 0.9:7" brackets="0.07-0.23:7, 0.42-0.58:7, 0.77-0.93:2" start="5′" end="3′" site="0.5:BP" width="0.03">
        <v-track label="Control" tone="7" peaks="0.1:.55 0.2:.35 0.45:1 0.55:.95 0.8:.95:2 0.9:.7:2"></v-track>
        <v-track label="PRPF8-KD" tone="7" peaks="0.1:.45 0.2:.35 0.45:.4 0.55:.35 0.8:1:2 0.9:.6:2"></v-track>
      </v-tracks>
      <div class="row" style="--gap:14px"><span class="key tone-7">SF3 / U2 (peaks 1,2,4,5)</span><span class="key tone-2">U2AF (peaks 6,7)</span></div>
    </div>
    <div class="stack"><div class="title center">Changes in contact signals</div>
      <div class="kv"><span class="tone-7">Peaks 4/5</span><span class="tone-7">↓</span><span>Peaks 2</span><span>↑</span><span>Peaks 6</span><span>↑</span><span class="tone-1">A / B reads</span><span class="tone-1">~ 2× ↓</span></div></div>
    <div class="stack"><span class="chip">Dependence on BP features</span>
      <v-tracks height="26"><v-track label="proximal" tone="7" peaks="0.4:1 0.6:.9"></v-track><v-track label="distal" tone="7" peaks="0.4:.25 0.6:.2"></v-track></v-tracks>
      <div class="box small">Loss at peaks 4/5 stronger for distal BPs</div></div>
  </div>
</section>
<section class="panel">
  <h2 class="panel-head"><span class="tag">C</span><span class="chip">BP features and individual-protein eCLIP</span><span class="small muted" style="font-weight:400">ENCODE eCLIP; 10 groups/quantiles</span></h2>
  <div class="cols-3 divided" style="--gap:16px">
    <div class="stack"><span class="chip">BP position (distance to 3′SS)</span>
      <v-tracks marks="0.18:4, 0.3:5, 0.62:6, 0.74:7" brackets="0.14-0.34:7, 0.58-0.78:2" exon="3′SS" site="0.35:BP">
        <v-track label="Proximal BP" tone="7" peaks="0.18:1 0.3:.9 0.62:.25:2 0.74:.2:2"></v-track>
        <v-track label="Distal BP" tone="7" peaks="0.18:.2 0.3:.18 0.62:1:2 0.74:.9:2"></v-track>
      </v-tracks></div>
    <div class="stack"><span class="chip">BP sequence score</span>
      <v-tracks marks="0.18:4, 0.3:5, 0.62:6, 0.74:7" brackets="0.14-0.34:7, 0.58-0.78:2" exon="3′SS" site="0.35:BP">
        <v-track label="High score" tone="7" peaks="0.18:1 0.3:.9 0.62:.25:2 0.74:.2:2"></v-track>
        <v-track label="Low score" tone="7" peaks="0.18:.15 0.3:.12 0.62:1:2 0.74:.8:2"></v-track>
      </v-tracks></div>
    <ul class="bullets small"><li>Normalized crosslink profiles, not direct affinity measurements.</li><li>PRPF8 depletion exposed a distance-dependent loss at peaks 4/5.</li></ul>
  </div>
</section>
<div class="banner left"><b>Three distinct readouts:</b> spliceosome iCLIP under perturbation; lariat-derived cDNA stops; individual-protein eCLIP profiles.</div>
</div>
```

## 2. Research-aims diagram (cards, cell fates, transcription glyphs)

Shows: nested `card`s, `eyebrow` / `title`, `<v-fate>` for differentiation,
`<v-dna>` with a polymerase and `<v-rna>` old/new strands, a toned `banner`,
a `source` disclaimer and a numbered `figcaption`.

```html
<figure class="fig card">
  <div class="card center"><div class="title">核心科学问题</div><div>噪声结构的简化如何影响动力学预测与生物学推断？</div></div>
  <div class="card">
    <div class="eyebrow">研究内容 3.1 · 理论与仿真</div>
    <div class="title">建立噪声结构与模型误差的联系</div>
    <div>SSA 基准、常数噪声、CLE、爆发型 CLE</div>
    <div class="small muted">已知真实动力学 → 量化预测与推断误差</div>
  </div>
  <div class="cols-2">
    <div class="card stack">
      <div><div class="eyebrow">研究内容 3.2</div><div class="title">细胞状态层面</div></div>
      <div class="center"><v-fate from="muted" to="2,5" n="22"></v-fate></div>
      <div>谱系追踪与发育扩散</div><hr style="margin:0"><div>细胞状态演化与命运概率</div>
    </div>
    <div class="card stack">
      <div><div class="eyebrow">研究内容 3.3</div><div class="title">分子反应层面</div></div>
      <div class="stack center" style="--gap:2px"><v-dna pol="0.5" arrow w="220"></v-dna>
        <div class="row" style="justify-content:center;--gap:18px"><v-rna label="Old RNA"></v-rna><v-rna tone="1" label="New RNA"></v-rna></div></div>
      <div>RNA 标记与反应噪声</div><hr style="margin:0"><div>转录活性与细胞异质性</div>
    </div>
  </div>
  <div class="card">
    <div class="eyebrow">研究内容 3.4 · 方法综合</div>
    <div class="title">噪声模型评价与实验设计</div>
    <div>独立预测、竞争性解释、统计精度、实验资源分配</div>
  </div>
  <div class="banner tone-1"><div class="title">研究目标</div>明确噪声模型的适用范围，提高组学随机动力学模型的预测与解释能力</div>
  <div class="source">细胞群与 RNA 图示用于说明研究对象，并非实验数据。</div>
  <figcaption><b>图 1</b>研究内容之间的逻辑关系</figcaption>
</figure>
```

## 3. Benchmark bars (value bars and range bars)

Shows: `<v-bars>` with author-formatted values and explicit ticks; range bars
with a generated tick count and a unit; a `source` note and caption.

```html
<figure class="fig card">
  <div class="cols-2 divided">
    <div class="stack">
      <div><div class="title">仿真：命运概率预测误差</div><div class="small muted">平均绝对误差（MAE），越低越好</div></div>
      <v-bars max="0.08" ticks="0,0.02,0.04,0.06,0.08">
        <v-bar label="常数噪声" value="0.0770" tone="muted"></v-bar>
        <v-bar label="单位 CLE" value="0.0132" tone="2"></v-bar>
        <v-bar label="爆发型 CLE" value="0.0387" tone="4"></v-bar>
      </v-bars>
    </div>
    <div class="stack">
      <div><div class="title">仿真：持续性转录 CV 的区间覆盖率</div><div class="small muted">不同仿真条件下的覆盖率范围</div></div>
      <v-bars max="100" ticks="4" unit="%">
        <v-bar label="单位 CLE" from="35" to="50" tone="2"></v-bar>
        <v-bar label="爆发型 CLE" from="79" to="94" tone="4"></v-bar>
      </v-bars>
      <div class="small muted">常数噪声：当前研究记录未提供覆盖率。</div>
    </div>
  </div>
  <div class="source">数据来源：本研究已有 SSA 仿真结果（§4.2）。覆盖率范围反映不同仿真条件，非覆盖率本身的置信区间。</div>
  <figcaption><b>图 2</b>仿真基准：命运预测误差与持续 CV 区间覆盖率</figcaption>
</figure>
```

## 4. Line plot (series, log axis, error bars, band, reference lines)

Shows: `<v-plot>` with three `<v-series>` (markers, error bars from the third
`points` field, a shaded `band`, a dashed series), a log y-axis, a horizontal
and a vertical `<v-ref>`, axis labels, the automatic legend, and a caption.

```html
<figure class="fig card">
  <div class="title">Fate-prediction error vs. training time</div>
  <v-plot x-label="Training epochs" y-label="MSE" y-scale="log" height="240">
    <v-series label="Constant noise" tone="muted" points="1:0.09 5:0.081 10:0.079 20:0.078 40:0.077" markers></v-series>
    <v-series label="CLE" tone="2" markers
      points="1:0.08 5:0.041 10:0.024:0.004 20:0.016:0.003 40:0.0132:0.002"
      band="1:0.07:0.09 5:0.035:0.047 10:0.02:0.028 20:0.013:0.019 40:0.011:0.015"></v-series>
    <v-series label="CLE + prior" tone="7" dash points="1:0.075 5:0.033 10:0.018 20:0.012 40:0.0101"></v-series>
    <v-ref y="0.02" label="target"></v-ref>
    <v-ref x="10" label="warm-up end" tone="4"></v-ref>
  </v-plot>
  <figcaption><b>Fig. 3</b> Example data, schematic</figcaption>
</figure>
```

For an evenly sampled curve, `y` alone is shorter:
`<v-series label="u(t)" tone="1" area y="0 0.4 1.1 2.3 3.1 3.4"></v-series>`.
