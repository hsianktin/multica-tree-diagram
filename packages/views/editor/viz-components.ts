/**
 * viz-components — the figure vocabulary of a ```viz block.
 *
 * The base stylesheet in viz-document.ts gives authors layout primitives
 * (cards, columns, pills). This module adds what makes a scientific figure
 * quick to write: a handful of CSS figure classes (panels with letter tags,
 * title chips, value cells, captions, legends) and declarative custom tags
 * that the block draws itself:
 *
 *   <v-bars>    horizontal value bars and range bars with a tick axis
 *   <v-tracks>  aligned coverage tracks (Gaussian peaks or read spans) over a
 *               5′→3′ axis with a marked site, peak labels and brackets
 *   <v-gene>    exon / intron schematic with a marked site
 *   <v-cells>   a deterministic cluster of cells (a population)
 *   <v-fate>    one population branching into several (differentiation)
 *   <v-rna>     wavy RNA strands;  <v-dna> a duplex with a polymerase
 *   <v-plot>    a line plot of numeric (x, y) series on linear or log axes,
 *               with ticks, axis labels, a legend, markers, error bars,
 *               bands and reference lines
 *
 * Authors write attributes, never coordinates; everything is coloured from
 * the theme variables, so a light/dark switch needs no redraw.
 *
 * The runtime is plain ES5 kept as a string: it runs inside the sandboxed
 * block, where nothing from the app bundle exists. It must not contain a
 * backtick or `${`, because it is embedded in a template-free string below.
 */

export const VIZ_COMPONENT_TAGS = [
  "v-bars",
  "v-tracks",
  "v-gene",
  "v-cells",
  "v-fate",
  "v-rna",
  "v-dna",
  "v-plot",
] as const;

export const VIZ_COMPONENTS_CSS = [
  // Custom tags are unknown inline elements until styled.
  "v-bars,v-tracks,v-gene,v-dna,v-plot{display:block;min-width:0}",
  "v-cells,v-rna,v-fate{display:inline-block;vertical-align:middle;max-width:100%;line-height:0}",
  "v-bar,v-track,v-series,v-ref{display:none}",
  // Figure frame and caption
  ".fig{margin:0;display:flex;flex-direction:column;gap:var(--gap,12px)}",
  ".fig>figcaption,.caption{text-align:center;font-size:13px;color:var(--muted-fg)}",
  ".fig>figcaption b,.caption b{color:var(--fg);margin-right:.6em}",
  ".source{font-size:12px;line-height:1.5;color:var(--muted-fg)}",
  // Panels: a lettered section of a multi-panel figure
  ".panel{display:flex;flex-direction:column;gap:var(--gap,10px);min-width:0}",
  ".panel+.panel{border-top:1px solid var(--border);padding-top:14px;margin-top:4px}",
  ".panel-head{display:flex;flex-wrap:wrap;align-items:center;gap:8px;margin:0;font-size:17px;font-weight:700;line-height:1.3}",
  ".tag{font-weight:800;font-size:18px;min-width:1em}",
  ".chip{display:inline-block;background:var(--tone-soft,var(--muted));border-radius:8px;padding:2px 10px;font-weight:600;line-height:1.45}",
  ".panel-head .chip{padding:3px 12px}",
  ".eyebrow{font-size:12px;color:var(--muted-fg)}",
  ".title{font-size:15px;font-weight:700;line-height:1.35}",
  ".divided>*+*{border-left:1px solid var(--border);padding-left:14px}",
  "@media (max-width:560px){.divided>*+*{border-left:0;padding-left:0}}",
  // Value cells: a compact grid of rounded, optionally toned cells
  ".kv{display:inline-grid;grid-template-columns:repeat(var(--kv-cols,2),auto);gap:4px;font-weight:600;font-size:13px}",
  ".kv>*{background:var(--muted);border-radius:6px;padding:3px 12px;text-align:center;white-space:nowrap}",
  ".kv>[class*='tone-']{background:var(--tone-soft);color:color-mix(in oklch,var(--tone) 70%,var(--fg))}",
  ".kv>.head{background:transparent;padding-left:0;padding-right:0;text-align:left;grid-column:1/-1}",
  // Banner: the summary strip under a figure
  ".banner{background:var(--tone-soft,var(--muted));border-radius:var(--radius);padding:10px 16px;text-align:center}",
  ".banner.left{text-align:left}",
  // Legend keys and dotted bullets
  ".keys{display:flex;flex-direction:column;gap:6px;font-size:13px}",
  ".key{display:inline-flex;align-items:baseline;gap:6px}",
  ".key::before{content:'';flex:none;width:.8em;height:.8em;border-radius:2px;background:var(--tone,var(--accent));transform:translateY(.1em)}",
  ".key.line::before{height:3px;border-radius:2px;transform:translateY(-.25em)}",
  ".bullets{list-style:none;padding:0;margin:0;display:flex;flex-direction:column;gap:8px}",
  ".bullets>li{position:relative;padding-left:16px}",
  ".bullets>li::before{content:'';position:absolute;left:2px;top:.6em;width:6px;height:6px;border-radius:50%;background:var(--tone,var(--muted-fg))}",
  ".down{display:flex;justify-content:center;color:var(--muted-fg);font-size:18px;line-height:1}",
  ".down::before{content:'\\2193'}",
  ".tone-muted{--tone:var(--muted-fg);--tone-soft:var(--muted)}",
  // <v-bars>
  ".vb{display:flex;flex-direction:column;gap:12px}",
  ".vb-head{display:flex;justify-content:space-between;align-items:baseline;gap:8px;font-size:13px;margin-bottom:5px}",
  ".vb-head b{font-variant-numeric:tabular-nums}",
  ".vb-plot{position:relative}",
  ".vb-track{position:relative;height:var(--vb-h,10px);border-radius:999px}",
  ".vb-track.bg{background:var(--muted)}",
  ".vb-fill{position:absolute;top:0;bottom:0;border-radius:999px;min-width:2px}",
  ".vb-range{position:relative;height:18px}",
  ".vb-range>span{position:absolute;bottom:3px;transform:translateX(-50%);font-size:12px;font-weight:700;white-space:nowrap}",
  ".vb-axis{position:relative;height:16px;font-size:11px;color:var(--muted-fg);font-variant-numeric:tabular-nums}",
  ".vb-axis>span{position:absolute;top:0;transform:translateX(-50%);white-space:nowrap}",
  ".vb-axis>span:first-child{transform:none}.vb-axis>span:last-child{transform:translateX(-100%)}",
  // <v-tracks>
  ".vt{display:grid;grid-template-columns:auto minmax(0,1fr);column-gap:12px;row-gap:2px;align-items:center}",
  ".vt.nolabel{grid-template-columns:minmax(0,1fr)}",
  ".vt-label{font-size:13px;font-weight:600;white-space:nowrap}",
  ".vt-label.badge{display:inline-flex;align-items:center;justify-content:center;width:24px;height:24px;border-radius:50%;background:var(--muted);font-size:12px;justify-self:center}",
  ".vt-plot{min-width:0;line-height:0}",
  // <v-gene>
  ".vg{display:flex;align-items:center;font-size:13px;line-height:1.3}",
  ".vg.has-site{padding-top:18px}",
  ".vg-name{font-style:italic;color:var(--muted-fg);margin-right:10px;white-space:nowrap}",
  ".vg-exon{background:var(--ex);color:var(--card);padding:3px 12px;border-radius:2px;white-space:nowrap;font-weight:500}",
  ".vg-intron{flex:1 1 40px;min-width:28px;height:3px;background:var(--in);position:relative}",
  ".vg-site{position:absolute;left:50%;top:50%;width:13px;height:13px;border-radius:50%;background:var(--st);border:2px solid var(--card);transform:translate(-50%,-50%)}",
  ".vg-site>em{position:absolute;bottom:115%;left:50%;transform:translateX(-50%);font-style:normal;font-weight:600;font-size:12px;color:var(--st);white-space:nowrap}",
  // <v-plot>
  ".vp{display:flex;flex-direction:column;gap:6px;min-width:0}",
  ".vp-title{font-size:14px;font-weight:700;text-align:center}",
  ".vp-svg{min-width:0;line-height:0}",
  ".vp-legend{display:flex;flex-wrap:wrap;justify-content:center;gap:4px 14px;font-size:12px}",
  ".vp-legend .key::before{width:1.4em}",
  ".vp-legend .key.dash::before{background:repeating-linear-gradient(90deg,var(--tone) 0 5px,transparent 5px 8px)}",
  ".vz-label{display:block;text-align:center;font-size:11px;line-height:1.4;color:var(--muted-fg);margin-top:4px}",
].join("\n");

/**
 * The in-block renderer. Runs once after the author markup is parsed, then
 * redraws width-dependent tags (tracks) when they resize. Parsed specs are
 * cached on the element because rendering replaces its children.
 */
export const VIZ_COMPONENTS_SCRIPT = String.raw`(function(){
"use strict";
var SVGNS='xmlns="http://www.w3.org/2000/svg"';
var NAMED={fg:"var(--fg)",muted:"var(--muted-fg)",faint:"var(--faint)",accent:"var(--accent)",success:"var(--success)",warning:"var(--warning)",danger:"var(--danger)",info:"var(--info)",border:"var(--border)"};
function esc(s){return String(s==null?"":s).replace(/[&<>"']/g,function(c){return {"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;","'":"&#39;"}[c];});}
function tone(t,d){
  var v=t==null?"":String(t).trim();
  if(/^[1-8]$/.test(v))return "var(--c"+v+")";
  if(NAMED[v])return NAMED[v];
  return d==null?"var(--accent)":tone(d,null);
}
function soft(t,d){var c=tone(t,d);return c==="var(--muted-fg)"?"var(--muted)":"color-mix(in oklch, "+c+" 18%, transparent)";}
function num(v,d){var n=parseFloat(v);return isFinite(n)?n:d;}
function attr(el,n,d){var v=el.getAttribute(n);return v==null||v===""?d:v;}
function has(el,n){var v=el.getAttribute(n);return v!=null&&v!=="false";}
function list(s){return String(s||"").split(",").map(function(x){return x.trim();}).filter(function(x){return x!=="";});}
function tokens(s){return String(s||"").split(/[\s,;]+/).filter(function(x){return x!=="";});}
function clamp01(x){return x<0?0:x>1?1:x;}
function r1(x){return Math.round(x*10)/10;}
function fmt(v){return String(Math.round(v*1e6)/1e6);}
function rng(seed){var a=(seed>>>0)||1;return function(){a=(a+0x6D2B79F5)>>>0;var t=a;t=Math.imul(t^(t>>>15),t|1);t^=t+Math.imul(t^(t>>>7),t|61);return((t^(t>>>14))>>>0)/4294967296;};}
function hash(s){var h=2166136261;for(var i=0;i<s.length;i++){h^=s.charCodeAt(i);h=Math.imul(h,16777619);}return h>>>0;}
function attrs(el){var o={};for(var i=0;i<el.attributes.length;i++){o[el.attributes[i].name]=el.attributes[i].value;}return o;}
function kids(el,tag){var out=[];for(var i=0;i<el.children.length;i++){if(el.children[i].tagName.toLowerCase()===tag)out.push(attrs(el.children[i]));}return out;}
function width(el,d){var w=el.getBoundingClientRect?el.getBoundingClientRect().width:0;return w>0?w:d;}
function text(x,y,s,style,anchor){return '<text x="'+r1(x)+'" y="'+r1(y)+'" text-anchor="'+(anchor||"middle")+'" style="'+style+'">'+esc(s)+"</text>";}

/* ---- <v-bars> ---------------------------------------------------- */
function renderBars(el){
  var bars=el._vz||(el._vz=kids(el,"v-bar"));
  var min=num(attr(el,"min"),0),hi=min;
  bars.forEach(function(b){hi=Math.max(hi,num(b.value,min),num(b.to,min));});
  var max=num(attr(el,"max"),hi);if(!(max>min))max=min+1;
  var unit=attr(el,"unit","");
  var pos=function(v){return clamp01((v-min)/(max-min))*100;};
  var showTrack=attr(el,"track","true")!=="false";
  var h=num(attr(el,"thickness"),10);
  var html='<div class="vb" style="--vb-h:'+h+'px">';
  bars.forEach(function(b,i){
    var c=tone(b.tone,attr(el,"tone",String(i%8+1)));
    var isRange=b.from!=null&&b.to!=null;
    html+='<div class="vb-row">';
    if(isRange){
      var a=pos(num(b.from,min)),z=pos(num(b.to,min));if(z<a){var t=a;a=z;z=t;}
      var label=b.text!=null?b.text:(b.from+"–"+b.to+unit);
      html+='<div class="vb-head"><span>'+esc(b.label)+'</span></div>';
      html+='<div class="vb-plot"><div class="vb-range"><span style="left:'+r1((a+z)/2)+'%;color:'+c+'">'+esc(label)+'</span></div>';
      html+='<div class="vb-track'+(showTrack?" bg":"")+'"><div class="vb-fill" style="left:'+r1(a)+'%;width:'+r1(z-a)+'%;background:'+c+'"></div></div></div>';
    }else{
      var v=num(b.value,min),shown=b.text!=null?b.text:(b.value==null?"":b.value+unit);
      html+='<div class="vb-head"><span>'+esc(b.label)+'</span><b>'+esc(shown)+'</b></div>';
      html+='<div class="vb-track'+(showTrack?" bg":"")+'"><div class="vb-fill" style="left:0;width:'+r1(pos(v))+'%;background:'+c+'"></div></div>';
    }
    html+="</div>";
  });
  var ticks=attr(el,"ticks","");
  if(ticks){
    var tv;
    if(ticks.indexOf(",")<0&&/^\d+$/.test(ticks.trim())){var n=Math.max(1,parseInt(ticks,10));tv=[];for(var k=0;k<=n;k++)tv.push(fmt(min+(max-min)*k/n));}
    else tv=list(ticks);
    html+='<div class="vb-axis">'+tv.map(function(t){return '<span style="left:'+r1(pos(num(t,min)))+'%">'+esc(t+unit)+"</span>";}).join("")+"</div>";
  }
  el.innerHTML=html+"</div>";
}

/* ---- <v-tracks> -------------------------------------------------- */
function parsePeaks(s,defTone){
  return tokens(s).map(function(tk){var p=tk.split(":");return {x:num(p[0],NaN),h:num(p[1],1),t:p[2]||defTone};}).filter(function(p){return isFinite(p.x);});
}
function parseRanges(s,defTone){
  return list(s).map(function(tk){var p=tk.split(":"),ab=p[0].split("-");return {a:num(ab[0],NaN),b:num(ab[1],NaN),t:p[1]||defTone};}).filter(function(r){return isFinite(r.a)&&isFinite(r.b);});
}
function parseMarks(s){
  return list(s).map(function(tk){var i=tk.indexOf(":");return i<0?null:{x:num(tk.slice(0,i),NaN),s:tk.slice(i+1).trim()};}).filter(function(m){return m&&isFinite(m.x);});
}
function areaPath(peaks,X,base,amp,sigma,W){
  var d="M"+r1(X(0))+" "+base,step=Math.max(1,W/240);
  for(var px=X(0);px<=X(1)+0.01;px+=step){
    var u=(px-X(0))/(X(1)-X(0)),y=0;
    for(var i=0;i<peaks.length;i++){var dx=(u-peaks[i].x)/sigma;if(dx>-5&&dx<5)y+=peaks[i].h*Math.exp(-0.5*dx*dx);}
    d+="L"+r1(px)+" "+r1(base-Math.min(1.15,y)*amp);
  }
  return d+"L"+r1(X(1))+" "+base+"Z";
}
function groupBy(items){var g={},order=[];items.forEach(function(p){if(!g[p.t]){g[p.t]=[];order.push(p.t);}g[p.t].push(p);});return order.map(function(t){return {t:t,items:g[t]};});}
function trackSvg(row,W,geo,el){
  var H,out="";
  if(row.kind==="marks"){
    H=row.brackets.length?28:20;
    row.marks.forEach(function(m){out+=text(geo.X(m.x),13,m.s,"font-size:13px;font-weight:700;fill:var(--fg)");});
    row.brackets.forEach(function(b){var y=H-3;out+='<path d="M'+r1(geo.X(b.a))+" "+y+"V"+(y-5)+"H"+r1(geo.X(b.b))+"V"+y+'" style="fill:none;stroke:'+tone(b.t,"muted")+';stroke-width:1.4"/>';});
  }else if(row.kind==="axis"){
    var y=geo.exon?26:11;H=y+(geo.siteLabel?25:11);
    var line=tone(attr(el,"axis-tone","4")),ex=W-geo.pad-geo.exonW;
    out+='<line x1="'+r1(geo.X(0))+'" y1="'+y+'" x2="'+r1(geo.exon?ex:geo.X(1))+'" y2="'+y+'" style="stroke:'+line+';stroke-width:3;stroke-linecap:round"/>';
    if(geo.start)out+=text(geo.X(0)-7,y+4,geo.start,"font-size:13px;font-weight:600;fill:var(--fg)","end");
    if(geo.exon){
      out+='<rect x="'+r1(ex)+'" y="'+(y-8)+'" width="'+geo.exonW+'" height="16" rx="1" style="fill:'+tone(attr(el,"exon-tone","1"))+'"/>';
      out+='<line x1="'+r1(ex)+'" y1="'+(y-11)+'" x2="'+r1(ex)+'" y2="'+(y+11)+'" style="stroke:var(--fg);stroke-width:1.5"/>';
      out+=text(ex+geo.exonW/2,y-14,geo.exon,"font-size:13px;fill:var(--fg)");
    }
    if(geo.end&&!geo.exon)out+=text(geo.X(1)+7,y+4,geo.end,"font-size:13px;font-weight:600;fill:var(--fg)","start");
    if(geo.site!=null){var st=tone(attr(el,"site-tone","8"));out+='<circle cx="'+r1(geo.X(geo.site))+'" cy="'+y+'" r="6" style="fill:'+st+';stroke:var(--card);stroke-width:2"/>';
      if(geo.siteLabel)out+=text(geo.X(geo.site),y+22,geo.siteLabel,"font-size:13px;font-weight:600;fill:"+st);}
  }else if(row.kind==="spans"){
    var bh=num(row.thick,5),gap=4,spans=parseRanges(row.spans,row.tone);
    H=Math.max(14,spans.length*(bh+gap)+gap);
    spans.forEach(function(s,i){var a=geo.X(Math.min(s.a,s.b)),b=geo.X(Math.max(s.a,s.b));out+='<rect x="'+r1(a)+'" y="'+(gap+i*(bh+gap))+'" width="'+r1(Math.max(1,b-a))+'" height="'+bh+'" rx="1" style="fill:'+tone(s.t,"1")+'"/>';});
    tokens(row.rule).forEach(function(x){var px=r1(geo.X(num(x,0)));out+='<line x1="'+px+'" y1="1" x2="'+px+'" y2="'+(H-1)+'" style="stroke:var(--fg);stroke-width:1.2"/>';});
  }else{
    H=num(row.height,num(attr(el,"height"),40));var base=H-2,amp=H-6,sigma=num(row.width,num(attr(el,"width"),0.03));
    var back=parsePeaks(row.back,"muted");
    groupBy(back).forEach(function(g){out+='<path d="'+areaPath(g.items,geo.X,base,amp,sigma,W)+'" style="fill:'+tone(g.t,"muted")+';fill-opacity:.35"/>';});
    groupBy(parsePeaks(row.peaks,row.tone)).forEach(function(g){var c=tone(g.t,"1");out+='<path d="'+areaPath(g.items,geo.X,base,amp,sigma,W)+'" style="fill:'+c+';fill-opacity:.82;stroke:'+c+';stroke-width:1.2;stroke-linejoin:round"/>';});
    out+='<line x1="'+r1(geo.X(0))+'" y1="'+base+'" x2="'+r1(geo.X(1))+'" y2="'+base+'" style="stroke:var(--muted-fg);stroke-opacity:.6;stroke-width:1"/>';
  }
  return '<svg '+SVGNS+' width="'+r1(W)+'" height="'+H+'" viewBox="0 0 '+r1(W)+" "+H+'" role="img" aria-label="'+esc(row.label||row.kind)+'">'+out+"</svg>";
}
function renderTracks(el){
  var spec=el._vz;
  if(!spec){
    var rows=kids(el,"v-track").map(function(t){t.kind=t.spans!=null?"spans":"peaks";t.tone=t.tone||attr(el,"tone","1");return t;});
    var marks=parseMarks(attr(el,"marks","")),brackets=parseRanges(attr(el,"brackets",""),"muted");
    if(marks.length||brackets.length)rows.unshift({kind:"marks",marks:marks,brackets:brackets});
    var start=attr(el,"start",""),end=attr(el,"end",""),site=attr(el,"site",null),exon=attr(el,"exon","");
    if(start||end||site!=null||exon||has(el,"axis"))rows.push({kind:"axis"});
    spec=el._vz={rows:rows,start:start,end:end,site:site,exon:exon};
  }
  var labelled=spec.rows.some(function(r){return r.label!=null&&r.label!=="";});
  var html='<div class="vt'+(labelled?"":" nolabel")+'">';
  spec.rows.forEach(function(r,i){
    if(labelled)html+='<div class="vt-label'+(r.badge!=null?" badge":"")+'">'+esc(r.label||"")+"</div>";
    html+='<div class="vt-plot" data-row="'+i+'"></div>';
  });
  el.innerHTML=html+"</div>";
  drawTracks(el);
}
function drawTracks(el){
  var spec=el._vz,plots=el.querySelectorAll(".vt-plot");if(!plots.length)return;
  var W=Math.max(80,width(plots[0],400));
  if(spec.w===W)return;spec.w=W;
  var sl=String(spec.site==null?"":spec.site).split(":");
  var geo={start:spec.start,end:spec.end,exon:spec.exon,exonW:spec.exon?34:0,site:spec.site==null?null:clamp01(num(sl[0],0.5)),siteLabel:sl.slice(1).join(":").trim()};
  geo.pad=(spec.start||(spec.end&&!spec.exon))?22:4;
  var x0=geo.pad,x1=W-geo.pad-geo.exonW-(geo.exon?4:0);
  geo.X=function(u){return x0+u*(x1-x0);};
  for(var i=0;i<plots.length;i++)plots[i].innerHTML=trackSvg(spec.rows[+plots[i].getAttribute("data-row")],W,geo,el);
}

/* ---- <v-gene> ---------------------------------------------------- */
function renderGene(el){
  var exons=list(attr(el,"exons","Exon 1, Exon 2"));if(!exons.length)exons=[""];
  var siteAt=Math.max(1,parseInt(attr(el,"site-at","1"),10)||1),site=attr(el,"site",null);
  var html='<div class="vg'+(site?" has-site":"")+'" style="--ex:'+tone(attr(el,"tone","1"))+";--in:"+tone(attr(el,"intron-tone","4"))+";--st:"+tone(attr(el,"site-tone","8"))+'">';
  if(attr(el,"name",""))html+='<span class="vg-name">'+esc(attr(el,"name",""))+"</span>";
  exons.forEach(function(e,i){
    if(i>0){html+='<span class="vg-intron">'+(site!=null&&i===siteAt?'<i class="vg-site">'+(site?"<em>"+esc(site)+"</em>":"")+"</i>":"")+"</span>";}
    html+='<span class="vg-exon">'+esc(e)+"</span>";
  });
  el.innerHTML=html+"</div>";
}

/* ---- <v-cells> / <v-fate> ---------------------------------------- */
function cluster(cx,cy,R,n,fill,seed,dot){
  var rand=rng(seed),out="",golden=2.399963;
  for(var i=0;i<n;i++){
    var rr=R*Math.sqrt((i+0.5)/n),th=i*golden+(rand()-0.5)*0.9,jr=rr+(rand()-0.5)*R*0.18;
    out+='<circle cx="'+r1(cx+jr*Math.cos(th))+'" cy="'+r1(cy+jr*Math.sin(th))+'" r="'+r1(dot*(0.8+rand()*0.4))+'" style="fill:'+fill+'"/>';
  }
  return out;
}
function dotSize(R,n){return Math.max(1.6,Math.min(5,R*0.55/Math.sqrt(n)));}
function renderCells(el){
  var n=Math.max(1,Math.min(400,parseInt(attr(el,"n","24"),10)||24)),size=num(attr(el,"size"),56),R=size/2-3;
  var seed=num(attr(el,"seed"),hash(el.outerHTML)),lab=attr(el,"label","");
  el.innerHTML='<svg '+SVGNS+' width="'+size+'" height="'+size+'" viewBox="0 0 '+size+" "+size+'" role="img" aria-label="'+esc(lab||"cells")+'">'+cluster(size/2,size/2,R,n,tone(attr(el,"tone","muted")),seed,num(attr(el,"r"),dotSize(R,n)))+"</svg>"+(lab?'<span class="vz-label">'+esc(lab)+"</span>":"");
}
function renderFate(el){
  var targets=list(attr(el,"to","1,5")),labels=list(attr(el,"labels","")),n=Math.max(3,Math.min(200,parseInt(attr(el,"n","20"),10)||20));
  var R=num(attr(el,"size"),48)/2,W=num(attr(el,"w"),240),gapY=R*2+18,H=Math.max(R*2+12,targets.length*gapY);
  var hasLab=labels.length>0||attr(el,"label","");if(hasLab)H+=16;
  var seed=num(attr(el,"seed"),7),cy=(hasLab?H-16:H)/2,sx=R+4,tx=W-R-4,out="";
  out+=cluster(sx,cy,R,n,tone(attr(el,"from","muted")),seed,dotSize(R,n));
  if(attr(el,"label",""))out+=text(sx,cy+R+15,attr(el,"label",""),"font-size:11px;fill:var(--muted-fg)");
  targets.forEach(function(t,i){
    var ty=(hasLab?H-16:H)*(i+0.5)/targets.length;
    var c=tone(t,"1");
    out+='<path d="M'+r1(sx+R+6)+" "+r1(cy)+"C"+r1((sx+tx)/2)+" "+r1(cy)+" "+r1((sx+tx)/2)+" "+r1(ty)+" "+r1(tx-R-8)+" "+r1(ty)+'" style="fill:none;stroke:var(--muted-fg);stroke-width:1.4;stroke-dasharray:4 4" marker-end="url(#arrow-muted)"/>';
    out+=cluster(tx,ty,R*0.8,Math.round(n*0.8),c,seed+i+1,dotSize(R*0.8,n*0.8));
    if(labels[i])out+=text(tx,ty+R*0.8+14,labels[i],"font-size:11px;fill:var(--muted-fg)");
  });
  el.innerHTML='<svg '+SVGNS+' width="'+W+'" height="'+r1(H)+'" viewBox="0 0 '+W+" "+r1(H)+'" role="img" aria-label="'+esc(attr(el,"aria","differentiation"))+'">'+out+"</svg>";
}

/* ---- <v-rna> / <v-dna> ------------------------------------------- */
function wave(x0,x1,y,amp,period){var d="M"+r1(x0)+" "+r1(y);for(var x=x0;x<x1;x+=period/2){d+="q"+r1(period/4)+" "+r1(-amp*2)+" "+r1(period/2)+" 0";amp=-amp;}return d;}
function renderRna(el){
  var n=Math.max(1,Math.min(12,parseInt(attr(el,"n","3"),10)||3)),W=num(attr(el,"w"),84),gap=9,H=n*gap+6,c=tone(attr(el,"tone","muted"));
  var out="";for(var i=0;i<n;i++)out+='<path d="'+wave(3,W-3,6+i*gap,2.4,16)+'" style="fill:none;stroke:'+c+';stroke-width:1.8;stroke-linecap:round"/>';
  var lab=attr(el,"label","");
  el.innerHTML='<svg '+SVGNS+' width="'+W+'" height="'+H+'" viewBox="0 0 '+W+" "+H+'" role="img" aria-label="'+esc(lab||"RNA")+'">'+out+"</svg>"+(lab?'<span class="vz-label">'+esc(lab)+"</span>":"");
}
function renderDna(el){
  var W=num(attr(el,"w"),260),pol=attr(el,"pol",null),arrow=has(el,"arrow"),H=arrow?62:pol!=null?36:20,y=pol!=null?16:8,c=tone(attr(el,"tone","muted"));
  var out='<line x1="0" y1="'+(y-3)+'" x2="'+W+'" y2="'+(y-3)+'" style="stroke:'+c+';stroke-width:1.6"/><line x1="0" y1="'+(y+3)+'" x2="'+W+'" y2="'+(y+3)+'" style="stroke:'+c+';stroke-width:1.6"/>';
  if(pol!=null){var px=clamp01(num(pol,0.5))*W;out+='<rect x="'+r1(px-13)+'" y="'+(y-13)+'" width="26" height="26" rx="5" style="fill:'+tone(attr(el,"pol-tone","muted"))+'"/>';
    if(arrow)out+='<line x1="'+r1(px)+'" y1="'+(y+18)+'" x2="'+r1(px)+'" y2="'+(H-3)+'" style="stroke:var(--muted-fg);stroke-width:1.4" marker-end="url(#arrow-muted)"/>';}
  el.innerHTML='<svg '+SVGNS+' width="'+W+'" height="'+H+'" viewBox="0 0 '+W+" "+H+'" style="margin:0 auto" role="img" aria-label="'+esc(attr(el,"aria","DNA"))+'">'+out+"</svg>";
}

/* ---- <v-plot> ---------------------------------------------------- */
var plotSeq=0;
function log10(v){return Math.log(v)/Math.LN10;}
function niceStep(span,n){var raw=span/Math.max(1,n),p=Math.pow(10,Math.floor(log10(raw))),f=raw/p;return (f<1.5?1:f<3?2:f<7?5:10)*p;}
function linTicks(lo,hi,n){var st=niceStep(hi-lo,n),out=[];for(var k=Math.ceil(lo/st-1e-9);k*st<=hi+st*1e-9;k++)out.push(k===0?0:k*st);return out;}
function logTicks(lo,hi){
  var a=Math.floor(log10(lo)+1e-9),b=Math.ceil(log10(hi)-1e-9),out=[],every=Math.max(1,Math.ceil((b-a)/7));
  var mult=b-a<=2?[1,2,5]:[1];
  for(var k=a;k<=b;k+=every)mult.forEach(function(m){var v=m*Math.pow(10,k);if(v>=lo*(1-1e-9)&&v<=hi*(1+1e-9))out.push(v);});
  return out;
}
var SUP={"-":"⁻","0":"⁰","1":"¹","2":"²","3":"³","4":"⁴","5":"⁵","6":"⁶","7":"⁷","8":"⁸","9":"⁹"};
function tickText(v,isLog){
  if(v===0)return "0";
  var k=Math.round(log10(Math.abs(v)));
  if(isLog&&Math.abs(v-Math.pow(10,k))<Math.pow(10,k)*1e-9&&(k<-2||k>3))return "10"+String(k).split("").map(function(c){return SUP[c];}).join("");
  var a=Math.abs(v);
  if(a>=1e5||a<1e-3)return Number(v.toPrecision(3)).toExponential().replace("e+","e");
  return String(Number(v.toPrecision(10)));
}
function parseSeries(s,i,el){
  var pts;
  if(s.points!=null)pts=tokens(s.points).map(function(tk){var p=tk.split(":");return {x:num(p[0],NaN),y:num(p[1],NaN),e:num(p[2],NaN)};});
  else{var ys=tokens(s.y),xs=tokens(s.x);pts=ys.map(function(y,j){return {x:xs.length?num(xs[j],NaN):j,y:num(y,NaN),e:NaN};});}
  pts=pts.filter(function(p){return isFinite(p.x)&&isFinite(p.y);});
  var band=tokens(s.band).map(function(tk){var p=tk.split(":");return {x:num(p[0],NaN),lo:num(p[1],NaN),hi:num(p[2],NaN)};}).filter(function(b){return isFinite(b.x)&&isFinite(b.lo)&&isFinite(b.hi);});
  var mk=s.markers!=null?s.markers:s.marker!=null?s.marker:attr(el,"markers","none");
  return {label:s.label||"",tone:tone(s.tone,String(i%8+1)),pts:pts,band:band,dash:s.dash!=null&&s.dash!=="false",
    area:s.area!=null&&s.area!=="false",marker:mk===""||mk==="true"?"circle":mk,lw:num(s.thickness,num(attr(el,"thickness"),2))};
}
function plotAxis(el,ax,vals,len){
  var isLog=attr(el,ax+"-scale","linear")==="log";
  if(isLog)vals=vals.filter(function(v){return v>0;});
  var lo=num(attr(el,ax+"-min"),NaN),hi=num(attr(el,ax+"-max"),NaN),fixLo=isFinite(lo),fixHi=isFinite(hi);
  if(isLog&&fixLo&&lo<=0){lo=NaN;fixLo=false;}
  var dlo=vals.length?Math.min.apply(null,vals):(isLog?1:0),dhi=vals.length?Math.max.apply(null,vals):(isLog?10:1);
  if(!fixLo)lo=dlo;if(!fixHi)hi=dhi;
  if(!(hi>lo)){if(isLog){lo=lo/10;hi=hi*10;}else{var d=lo===0?1:Math.abs(lo)*0.1;if(!fixLo)lo-=d;if(!fixHi||!(hi>lo))hi=lo+2*d;}}
  var tk=attr(el,ax+"-ticks",""),n=/^\d+$/.test(tk.trim())?Math.max(1,parseInt(tk,10)):Math.max(2,Math.round(len/(ax==="x"?90:48)));
  if(isLog){if(!fixLo)lo=Math.pow(10,Math.floor(log10(lo)+1e-9));if(!fixHi)hi=Math.pow(10,Math.ceil(log10(hi)-1e-9));}
  else if(attr(el,"nice","true")!=="false"){var st=niceStep(hi-lo,n);if(!fixLo)lo=Math.floor(lo/st+1e-9)*st;if(!fixHi)hi=Math.ceil(hi/st-1e-9)*st;}
  var ticks=tk&&!/^\d+$/.test(tk.trim())?list(tk).map(function(t){return num(t,NaN);}).filter(function(t){return isFinite(t)&&t>=lo&&t<=hi&&(!isLog||t>0);}):isLog?logTicks(lo,hi):linTicks(lo,hi,n);
  var f=isLog?function(v){return (log10(v)-log10(lo))/(log10(hi)-log10(lo));}:function(v){return (v-lo)/(hi-lo);};
  return {lo:lo,hi:hi,log:isLog,ticks:ticks,f:f,ok:function(v){return isFinite(v)&&(!isLog||v>0);}};
}
function renderPlot(el){
  var spec=el._vz;
  if(!spec){
    spec=el._vz={series:kids(el,"v-series").map(function(s,i){return parseSeries(s,i,el);}),refs:kids(el,"v-ref"),id:"vp"+(++plotSeq)};
  }
  spec.w=null;
  var named=spec.series.filter(function(s){return s.label;}),leg=attr(el,"legend",named.length>1?"true":"false")!=="false"&&named.length>0;
  var html='<div class="vp">';
  if(attr(el,"title",""))html+='<div class="vp-title">'+esc(attr(el,"title",""))+"</div>";
  html+='<div class="vp-svg"></div>';
  if(leg)html+='<div class="vp-legend">'+named.map(function(s){return '<span class="key line'+(s.dash?" dash":"")+'" style="--tone:'+s.tone+'">'+esc(s.label)+"</span>";}).join("")+"</div>";
  el.innerHTML=html+"</div>";
  drawPlot(el);
}
function drawPlot(el){
  var spec=el._vz,box=el.querySelector(".vp-svg");if(!spec||!box)return;
  var W=Math.max(160,width(box,480));if(spec.w===W)return;spec.w=W;
  var H=Math.max(80,num(attr(el,"height"),220)),xl=attr(el,"x-label",""),yl=attr(el,"y-label","");
  var xs=[],ys=[];
  spec.series.forEach(function(s){
    s.pts.forEach(function(p){xs.push(p.x);ys.push(p.y);if(isFinite(p.e)){ys.push(p.y-p.e);ys.push(p.y+p.e);}});
    s.band.forEach(function(b){xs.push(b.x);ys.push(b.lo);ys.push(b.hi);});
  });
  spec.refs.forEach(function(r){if(r.y!=null&&isFinite(num(r.y,NaN)))ys.push(num(r.y,0));if(r.x!=null&&isFinite(num(r.x,NaN)))xs.push(num(r.x,0));});
  var top=10,bottom=22+(xl?18:0),right=14,plotH=H-top-bottom;
  var Y=plotAxis(el,"y",ys,plotH);
  var yw=Y.ticks.reduce(function(m,t){return Math.max(m,tickText(t,Y.log).length);},1)*6.6;
  var left=Math.ceil(yw+10+(yl?18:0)),plotW=W-left-right;
  var X=plotAxis(el,"x",xs,plotW);
  var px=function(v){return left+X.f(v)*plotW;},py=function(v){return top+(1-Y.f(v))*plotH;};
  var lab="font-size:11px;fill:var(--muted-fg);font-variant-numeric:tabular-nums",out="";
  out+='<defs><clipPath id="'+spec.id+'"><rect x="'+(left-5)+'" y="'+(top-5)+'" width="'+r1(plotW+10)+'" height="'+(plotH+10)+'"/></clipPath></defs>';
  var grid=attr(el,"grid","true")!=="false";
  Y.ticks.forEach(function(t){var y=r1(py(t));
    if(grid)out+='<line x1="'+left+'" y1="'+y+'" x2="'+r1(left+plotW)+'" y2="'+y+'" style="stroke:var(--border);stroke-width:1"/>';
    out+=text(left-6,y+4,tickText(t,Y.log),lab,"end");});
  X.ticks.forEach(function(t){var x=r1(px(t));
    if(grid)out+='<line x1="'+x+'" y1="'+top+'" x2="'+x+'" y2="'+(top+plotH)+'" style="stroke:var(--border);stroke-width:1;stroke-opacity:.6"/>';
    out+='<line x1="'+x+'" y1="'+(top+plotH)+'" x2="'+x+'" y2="'+(top+plotH+4)+'" style="stroke:var(--muted-fg);stroke-width:1"/>';
    out+=text(x,top+plotH+16,tickText(t,X.log),lab);});
  out+='<path d="M'+left+" "+top+"V"+(top+plotH)+"H"+r1(left+plotW)+'" style="fill:none;stroke:var(--muted-fg);stroke-width:1.2"/>';
  if(xl)out+=text(left+plotW/2,H-4,xl,"font-size:12px;fill:var(--fg)");
  if(yl)out+='<text x="0" y="0" text-anchor="middle" transform="translate(12 '+r1(top+plotH/2)+') rotate(-90)" style="font-size:12px;fill:var(--fg)">'+esc(yl)+"</text>";
  var g='<g clip-path="url(#'+spec.id+')">';
  spec.series.forEach(function(s){
    var band=s.band.filter(function(b){return X.ok(b.x)&&Y.ok(b.lo)&&Y.ok(b.hi);});
    if(band.length>1){var d="M"+band.map(function(b){return r1(px(b.x))+" "+r1(py(b.hi));}).join("L");
      d+="L"+band.slice().reverse().map(function(b){return r1(px(b.x))+" "+r1(py(b.lo));}).join("L")+"Z";
      g+='<path d="'+d+'" style="fill:'+s.tone+';fill-opacity:.16;stroke:none"/>';}
    var d2="",pen=false,first=null,last=null;
    s.pts.forEach(function(p){if(!X.ok(p.x)||!Y.ok(p.y)){pen=false;return;}var c=r1(px(p.x))+" "+r1(py(p.y));d2+=(pen?"L":"M")+c;pen=true;if(!first)first=p;last=p;});
    if(s.area&&first){var base=r1(py(Y.log?Y.lo:Math.min(Math.max(0,Y.lo),Y.hi)));
      g+='<path d="'+d2+"L"+r1(px(last.x))+" "+base+"L"+r1(px(first.x))+" "+base+'Z" style="fill:'+s.tone+';fill-opacity:.14;stroke:none"/>';}
    if(d2)g+='<path d="'+d2+'" style="fill:none;stroke:'+s.tone+";stroke-width:"+s.lw+";stroke-linejoin:round;stroke-linecap:round"+(s.dash?";stroke-dasharray:6 4":"")+'"/>';
    s.pts.forEach(function(p){
      if(!X.ok(p.x)||!Y.ok(p.y))return;var x=r1(px(p.x)),y=r1(py(p.y));
      if(isFinite(p.e)&&Y.ok(p.y-p.e)){var a=r1(py(p.y-p.e)),b=r1(py(p.y+p.e));
        g+='<path d="M'+x+" "+a+"V"+b+"M"+r1(x-3)+" "+a+"h6M"+r1(x-3)+" "+b+'h6" style="fill:none;stroke:'+s.tone+';stroke-width:1.2"/>';}
      if(s.marker==="none")return;
      var tip="<title>"+esc((s.label?s.label+": ":"")+"("+fmt(p.x)+", "+fmt(p.y)+")")+"</title>";
      if(s.marker==="square")g+='<rect x="'+r1(x-3)+'" y="'+r1(y-3)+'" width="6" height="6" style="fill:'+s.tone+';stroke:var(--card);stroke-width:1">'+tip+"</rect>";
      else g+='<circle cx="'+x+'" cy="'+y+'" r="3.2" style="fill:'+(s.marker==="open"?"var(--card)":s.tone)+";stroke:"+(s.marker==="open"?s.tone:"var(--card)")+';stroke-width:1.2">'+tip+"</circle>";
    });
  });
  spec.refs.forEach(function(r){
    var c=tone(r.tone,"muted"),lb=r.label||"";
    if(r.y!=null&&Y.ok(num(r.y,NaN))){var y=r1(py(num(r.y,0)));g+='<line x1="'+left+'" y1="'+y+'" x2="'+r1(left+plotW)+'" y2="'+y+'" style="stroke:'+c+';stroke-width:1.2;stroke-dasharray:4 3"/>';
      if(lb)g+=text(left+plotW-4,y-4,lb,"font-size:11px;fill:"+c,"end");}
    if(r.x!=null&&X.ok(num(r.x,NaN))){var x=r1(px(num(r.x,0)));g+='<line x1="'+x+'" y1="'+top+'" x2="'+x+'" y2="'+(top+plotH)+'" style="stroke:'+c+';stroke-width:1.2;stroke-dasharray:4 3"/>';
      if(lb)g+=text(x+4,top+11,lb,"font-size:11px;fill:"+c,"start");}
  });
  out+=g+"</g>";
  box.innerHTML='<svg '+SVGNS+' width="'+r1(W)+'" height="'+H+'" viewBox="0 0 '+r1(W)+" "+H+'" role="img" aria-label="'+esc(attr(el,"aria",attr(el,"title","line plot")))+'">'+out+"</svg>";
}

var RENDER={"v-bars":renderBars,"v-tracks":renderTracks,"v-gene":renderGene,"v-cells":renderCells,"v-fate":renderFate,"v-rna":renderRna,"v-dna":renderDna,"v-plot":renderPlot};
function renderAll(root){
  Object.keys(RENDER).forEach(function(tag){
    var els=(root||document).querySelectorAll(tag);
    for(var i=0;i<els.length;i++){try{RENDER[tag](els[i]);}catch(e){els[i].setAttribute("data-viz-error",String(e&&e.message||e));}}
  });
  if(typeof ResizeObserver==="function"){
    [["v-tracks",drawTracks],["v-plot",drawPlot]].forEach(function(td){
      var els=(root||document).querySelectorAll(td[0]);
      for(var j=0;j<els.length;j++){(function(el){new ResizeObserver(function(){try{td[1](el);}catch(e){}}).observe(el);})(els[j]);}
    });
  }
}
window.multicaViz={render:renderAll};
renderAll(document);
})();`;
