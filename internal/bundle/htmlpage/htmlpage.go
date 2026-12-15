// Package htmlpage renders a failure bundle as one self-contained HTML
// page: a lane per host (a sub-lane per process), the faults as bands,
// the logged events as ticks, the failure as a marker, on a simulated-time
// axis that zooms; clicking a tick shows its event and the ones around it.
// No external URLs: it opens from disk with no network ([html-self-contained]).
//
// Depends on: internal/bundle
package htmlpage

import (
	"bytes"
	"encoding/json"
	"html/template"
	"slices"

	"github.com/prince776/go-dst-kit/internal/bundle"
)

// MaxEvents is the most events a page carries: past it, the scheduler's
// own events are sampled (every other kind is kept), and the page says so.
const MaxEvents = 200_000

// lane is one row: a host, or a process of one.
type lane struct {
	Name string `json:"name"`
	Host string `json:"host"`
}

type data struct {
	Manifest bundle.Manifest `json:"manifest"`
	Lanes    []lane          `json:"lanes"`
	Events   []bundle.Event  `json:"events"`
	Timeline []bundle.Entry  `json:"timeline"`
	Sampled  int             `json:"sampled"` // sched events left out
	// StepDT is each step's simulated time, delta-encoded: step N (from 1)
	// ran at the sum of StepDT[0..N-1] ns. Empty for a bundle with no step
	// log (one written before 2.1): the page then has no playhead time.
	StepDT []int64 `json:"step_dt"`
}

// Render renders b.
func Render(b *bundle.Bundle) []byte {
	d := data{Manifest: b.Manifest, Timeline: b.Timeline}
	seen := map[string]bool{}
	add := func(name, host string) {
		if name != "" && !seen[name] {
			seen[name] = true
			d.Lanes = append(d.Lanes, lane{name, host})
		}
	}
	for _, h := range b.Manifest.Hosts {
		add(h, h)
	}
	for _, e := range b.Events {
		add(e.Host, e.Host)
		if e.Process != "" && e.Process != e.Host {
			add(e.Process, e.Host)
		}
	}
	for _, e := range b.Timeline {
		if e.Target != "" && !slices.ContainsFunc(d.Lanes, func(l lane) bool { return l.Name == e.Target }) {
			// a link ("a>b") or a device ("a/disk"): its own lane
			add(e.Target, "")
		}
	}
	var prev int64
	for _, s := range b.Steps {
		d.StepDT = append(d.StepDT, s.Time-prev)
		prev = s.Time
	}
	d.Events = b.Events
	if len(d.Events) > MaxEvents {
		var sched int
		for _, e := range d.Events {
			if e.Kind == "sched" {
				sched++
			}
		}
		keep := max(1, sched/max(1, MaxEvents-(len(d.Events)-sched)))
		var out []bundle.Event
		n := 0
		for _, e := range d.Events {
			if e.Kind == "sched" {
				n++
				if n%keep != 0 {
					d.Sampled++
					continue
				}
			}
			out = append(out, e)
		}
		d.Events = out
	}
	js, err := json.Marshal(d)
	if err != nil {
		js = []byte("{}")
	}
	var buf bytes.Buffer
	if err := page.Execute(&buf, map[string]any{"Title": b.Manifest.Test + " " + b.Manifest.Path, "Data": template.JS(js)}); err != nil {
		return []byte("<!doctype html><title>bundle</title><pre>" + template.HTMLEscapeString(err.Error()) + "</pre>")
	}
	return buf.Bytes()
}

var page = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title>
<style>
/* One set of variables drives both themes. Light is the base; dark applies
   when the system asks for it, unless the toggle chose light, or when the
   toggle chose dark. */
:root{color-scheme:light;--bg:#ffffff;--panel:#f7f8fa;--fg:#1d2433;--mut:#5b6475;--line:#e3e6eb;--acc:#2563eb;--onacc:#ffffff;--accbg:#fff6d5;--link:#1d4ed8;--card:#f3f4f6;--fail:#c4262b;--failbg:#fdecec;
--k-fault:#e5484d;--k-disk:#7c3aed;--k-net:#0ea5e9;--k-mark:#16a34a;--k-watch:#16a34a;--k-check:#e5484d;--k-user:#5b6475;--k-point:#b45309;--k-sched:#9aa3b2;
--b-down:#e5484d;--b-cut:#f5a524;--b-pause:#2563eb;--b-slow:#16a34a;--shadow:0 4px 14px rgba(20,28,45,.16)}
:root[data-theme=dark]{color-scheme:dark;--bg:#14161a;--panel:#1b1e24;--fg:#e8eaf0;--mut:#9aa3b2;--line:#2c313a;--acc:#6ea8ff;--onacc:#0b1220;--accbg:#3a3418;--link:#7db4ff;--card:#20242b;--fail:#ff7b80;--failbg:#34191b;
--k-fault:#ff6b70;--k-disk:#a78bfa;--k-net:#38bdf8;--k-mark:#4ade80;--k-watch:#4ade80;--k-check:#ff6b70;--k-user:#9aa3b2;--k-point:#f59e0b;--k-sched:#6b7280;
--b-down:#ff6b70;--b-cut:#fbbf24;--b-pause:#6ea8ff;--b-slow:#4ade80;--shadow:0 4px 14px rgba(0,0,0,.5)}
@media (prefers-color-scheme:dark){:root:not([data-theme=light]){color-scheme:dark;--bg:#14161a;--panel:#1b1e24;--fg:#e8eaf0;--mut:#9aa3b2;--line:#2c313a;--acc:#6ea8ff;--onacc:#0b1220;--accbg:#3a3418;--link:#7db4ff;--card:#20242b;--fail:#ff7b80;--failbg:#34191b;
--k-fault:#ff6b70;--k-disk:#a78bfa;--k-net:#38bdf8;--k-mark:#4ade80;--k-watch:#4ade80;--k-check:#ff6b70;--k-user:#9aa3b2;--k-point:#f59e0b;--k-sched:#6b7280;
--b-down:#ff6b70;--b-cut:#fbbf24;--b-pause:#6ea8ff;--b-slow:#4ade80;--shadow:0 4px 14px rgba(0,0,0,.5)}}
*{box-sizing:border-box}
body{margin:0;font:15px/1.45 system-ui,-apple-system,"Segoe UI",sans-serif;background:var(--bg);color:var(--fg)}
header{padding:14px 20px 12px;border-bottom:1px solid var(--line);background:var(--bg)}
#hrow{display:flex;align-items:center;gap:12px}
h1{font-size:19px;margin:0;flex:1;font-weight:650}
.mut{color:var(--mut)}
#sub{margin-top:2px;font-size:14px}
button{font:inherit;font-size:14.5px;color:var(--fg);background:var(--bg);border:1px solid var(--line);border-radius:8px;min-height:36px;padding:0 13px;cursor:pointer}
button:hover{background:var(--panel);border-color:var(--mut)}
button:focus-visible,input:focus-visible+span{outline:2px solid var(--acc);outline-offset:1px}
#theme{min-height:32px;font-size:13.5px}
#err{margin:10px 0 0;padding:9px 13px;background:var(--failbg);border:1px solid var(--fail);border-left-width:4px;border-radius:8px;color:var(--fg)}
#err b{color:var(--fail);font-size:13.5px;text-transform:uppercase;letter-spacing:.03em}
#err pre{margin:3px 0 0;font:13px/1.45 ui-monospace,SFMono-Regular,Menlo,monospace;white-space:pre-wrap}
#toolbar{padding:10px 20px;display:flex;gap:10px 16px;flex-wrap:wrap;align-items:center;border-bottom:1px solid var(--line);background:var(--panel)}
.grp{display:flex;border:1px solid var(--line);border-radius:8px;overflow:hidden;background:var(--bg)}
.grp button{border:0;border-radius:0;border-right:1px solid var(--line);min-width:42px}
.grp button:last-child{border-right:0}
#b-fail{color:var(--fail);border-color:var(--fail);font-weight:600}
#slider{flex:1;min-width:180px;max-width:560px}
input[type=range]{-webkit-appearance:none;appearance:none;height:24px;background:transparent;margin:0}
input[type=range]::-webkit-slider-runnable-track{height:8px;border-radius:4px;background:var(--line)}
input[type=range]::-moz-range-track{height:8px;border-radius:4px;background:var(--line)}
input[type=range]::-webkit-slider-thumb{-webkit-appearance:none;width:22px;height:22px;margin-top:-7px;border-radius:50%;background:var(--acc);border:3px solid var(--bg);box-shadow:0 0 0 1px var(--acc)}
input[type=range]::-moz-range-thumb{width:16px;height:16px;border-radius:50%;background:var(--acc);border:3px solid var(--bg)}
#stepno{font:600 14.5px ui-monospace,SFMono-Regular,Menlo,monospace;min-width:150px}
#keys{margin-left:auto;font-size:13px}
#kindbar{padding:9px 20px;display:flex;gap:8px 8px;flex-wrap:wrap;align-items:center;border-bottom:1px solid var(--line)}
.pill{display:inline-flex;align-items:center;gap:6px;border:1px solid var(--line);border-radius:999px;padding:3px 11px 3px 9px;font-size:14px;cursor:pointer;user-select:none;background:var(--bg)}
.pill input{position:absolute;opacity:0;pointer-events:none}
.pill i{width:10px;height:10px;border-radius:50%;background:var(--c);opacity:.35}
.pill.on{border-color:var(--c);background:color-mix(in srgb,var(--c) 12%,var(--bg))}
.pill.on i{opacity:1}
.pill:has(input:focus-visible){outline:2px solid var(--acc)}
#kindbar label.z{margin-left:auto;display:flex;align-items:center;gap:8px;font-size:14px;color:var(--mut)}
#wrap{overflow-x:auto}
svg{display:block}
#detail{padding:10px 20px;font:13px ui-monospace,SFMono-Regular,Menlo,monospace;white-space:pre-wrap;border-top:1px solid var(--line)}
#tip{position:fixed;z-index:50;pointer-events:none;max-width:420px;padding:7px 10px;border-radius:8px;background:var(--fg);color:var(--bg);font:13px/1.4 ui-monospace,SFMono-Regular,Menlo,monospace;box-shadow:var(--shadow);white-space:pre-wrap;display:none}
#main{display:flex;align-items:flex-start}
#left{flex:1;min-width:0}
#panel{display:none;width:460px;flex:none;border-left:1px solid var(--line);background:var(--panel);font-size:15px;position:sticky;top:0;max-height:100vh;overflow-y:auto}
#phead{position:sticky;top:0;z-index:2;background:var(--panel);padding:12px 16px 10px;border-bottom:1px solid var(--line)}
#ph-title{font:650 26px/1.2 system-ui,sans-serif;color:var(--acc)}
#ph-sub{font-size:14.5px;margin-top:3px}
#ph-stat{font-size:13.5px;color:var(--acc);min-height:18px}
#ph-acts{margin-top:6px;display:flex;gap:8px;align-items:center;flex-wrap:wrap}
#ph-acts button{font-size:14px}
.cmdbox{display:block;margin-top:8px;padding:6px 8px;background:var(--card);border:1px solid var(--line);border-radius:6px;font:13.5px ui-monospace,SFMono-Regular,Menlo,monospace;user-select:all;word-break:break-all}
#pbody{padding:6px 16px 24px;font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:14px;white-space:pre-wrap;word-break:break-word;transition:opacity .15s}
#pbody.busy{opacity:.45}
#pbody h2{font:650 15px system-ui,sans-serif;margin:14px 0 4px}
#pbody .bad{color:var(--fail)}
#pbody details.g{margin:8px 0;border-left:3px solid var(--line);padding-left:10px}
#pbody details.g[open]{border-left-color:var(--acc)}
#pbody details.g>summary{cursor:pointer;white-space:pre-wrap}
#pbody details.g>summary .fr{color:var(--mut);display:block;margin-left:14px}
#pbody details.g .gb{margin:4px 0 4px 6px}
#pbody .frm{cursor:pointer;color:var(--mut)}
#pbody .frm:hover{color:var(--fg)}
#pbody .snip{margin:4px 0 8px 10px;background:var(--card);border:1px solid var(--line);border-radius:6px;white-space:pre;overflow-x:auto;font-size:13.5px}
#pbody .snip .sl{padding:0 10px}
#pbody .snip .sl.hl{background:var(--accbg);box-shadow:inset 3px 0 0 var(--acc)}
#pbody .snip .n{display:inline-block;width:3.5em;color:var(--mut);user-select:none}
#pbody .snip .sh{padding:3px 10px;color:var(--mut);font-size:12.5px;border-bottom:1px solid var(--line)}
#pbody a{color:var(--link);cursor:pointer;text-decoration:underline}
.row{display:flex;gap:8px;align-items:flex-start}
.row button{flex:none;font-size:12.5px;min-height:28px}
.row .dbg{color:var(--mut);font-size:12.5px}
</style></head><body>
<header><div id="hrow"><h1 id="title"></h1><button id="theme" title="switch between the light and the dark theme"></button></div><div id="sub" class="mut"></div><div id="err" hidden><b id="errk"></b><pre id="errm"></pre></div></header>
<div id="toolbar">
<div class="grp"><button id="b-start" title="the first step">&#9198; start</button><button id="b-back" title="one step back (left arrow; shift: 100)">&#9664; step</button><button id="b-fwd" title="one step forward (right arrow; shift: 100)">step &#9654;</button></div>
<div class="grp"><button id="b-pf" title="the fault before ( [ )">&laquo; fault</button><button id="b-nf" title="the fault after ( ] )">fault &raquo;</button></div>
<button id="b-fail" title="the failure ( f )">&#9888; failure</button>
<input id="slider" type="range" min="1" max="1" value="1" aria-label="step"><span id="stepno"></span>
<span id="keys" class="mut">keys: &larr; &rarr; step · shift 100 · [ ] fault · f failure</span></div>
<div id="kindbar"><span id="kinds"></span><span id="note" class="mut"></span>
<label class="z">zoom around the playhead <input id="zoom" type="range" min="1" max="200" value="1"></label></div>
<div id="tip"></div>
<div id="main"><div id="left">
<div id="wrap"><svg id="svg"></svg></div>
<div id="detail" class="mut" hidden>click an event</div></div>
<div id="panel"><div id="phead"><div id="ph-title"></div><div id="ph-sub"></div><div id="ph-stat"></div><div id="ph-acts"></div></div><div id="pbody"></div></div></div>
<script>
const D={{.Data}};
const M=D.manifest, ns=1e9;
const end=Math.max(M.sim_ns||1,1);
document.getElementById('title').textContent=M.test+'  '+M.path;
document.getElementById('sub').textContent='seed '+M.seed+' · '+M.steps+' steps · '+(end/ns).toFixed(3)+'s simulated · fingerprint '+M.fingerprint+' · '+(M.failure.kind||'');
if(M.failure.message){document.getElementById('err').hidden=false;document.getElementById('errk').textContent='Failure'+(M.failure.kind?' · '+M.failure.kind:'');document.getElementById('errm').textContent=M.failure.message}
// Theme: the system's unless the toggle chose; the choice is remembered.
(function(){
 const root=document.documentElement, btn=document.getElementById('theme'), mq=window.matchMedia?matchMedia('(prefers-color-scheme: dark)'):null;
 try{const t=localStorage.getItem('dst-theme');if(t==='light'||t==='dark')root.dataset.theme=t}catch(e){}
 try{const q=new URLSearchParams(location.search).get('theme');if(q==='light'||q==='dark')root.dataset.theme=q}catch(e){} // ?theme=light|dark: for this view only
 const eff=()=>root.dataset.theme||(mq&&mq.matches?'dark':'light');
 const label=()=>{btn.textContent=eff()==='dark'?'\u2600 Light theme':'\u263E Dark theme'};
 btn.onclick=()=>{const t=eff()==='dark'?'light':'dark';root.dataset.theme=t;try{localStorage.setItem('dst-theme',t)}catch(e){}label()};
 if(mq&&mq.addEventListener)mq.addEventListener('change',label);
 label();
})();
if(D.sampled)document.getElementById('note').textContent=D.sampled+' scheduler events sampled out';
// Each step's simulated time (the page data holds them delta-encoded).
const stepT=[];{let a=0;for(const d of D.step_dt||[]){a+=d;stepT.push(a)}}
const NSTEP=Math.max(1,M.steps||stepT.length||1);
function fmtT(t){return (t/ns).toFixed(3)+' s'}
function timeOf(n){return n>=1&&n<=stepT.length?stepT[n-1]:null}
// The first step that ran at or after t (1-based).
function stepAt(t){let lo=0,hi=stepT.length;while(lo<hi){const m=(lo+hi)>>1;if(stepT[m]<t)lo=m+1;else hi=m}return Math.min(lo+1,NSTEP)}
const kinds=[...new Set(D.events.map(e=>e.kind))].sort(), on={};
const kc=document.getElementById('kinds');
for(const k of kinds){on[k]=k!=='sched';const l=document.createElement('label');l.className='pill'+(on[k]?' on':'');l.style.setProperty('--c','var(--k-'+k+',var(--k-user))');const c=document.createElement('input');c.type='checkbox';c.checked=on[k];c.onchange=()=>{on[k]=c.checked;l.classList.toggle('on',c.checked);draw()};const d=document.createElement('i');l.append(c,d,k);kc.append(l)}
const colors={};for(const k of ['fault','disk','net','mark','watch','check','user','point','sched'])colors[k]='var(--k-'+k+')';
const bandColor={down:'var(--b-down)',paused:'var(--b-pause)',cut:'var(--b-cut)'};
const lanes=D.lanes, LW=156, TOP=28, MINH=30, MAXH=88;
let HH=MINH, LKH=22;
// Rows: the hosts (and their processes) first; the links ("a>b") are one
// "network" row until its name is clicked, then one row each.
const hostLanes=lanes.filter(l=>l.name.indexOf('>')<0), linkLanes=lanes.filter(l=>l.name.indexOf('>')>=0);
let netOpen=false, rows=[], rowOf={}, RH=0;
// The rows share the height between the toolbar and the bottom of the window
// (host rows 30 to 56px), so the timeline fills the screen without scrolling.
function fitRows(){
 const d=document.getElementById('detail'), top=wrap.getBoundingClientRect().top+scrollY;
 const room=innerHeight-top-(d.hidden?0:d.offsetHeight)-TOP-24-22-16;
 const units=hostLanes.length+(linkLanes.length?1:0)+(netOpen?linkLanes.length*.6:0);
 HH=Math.max(MINH,Math.min(MAXH,Math.floor(room/Math.max(1,units))));LKH=Math.max(20,Math.round(HH*.6));
}
function buildRows(){
 fitRows();rows=[];rowOf={};
 for(const l of hostLanes){rowOf[l.name]=rows.length;rows.push({name:l.name,h:HH,sub:!!l.host&&l.host!==l.name,host:l.host===l.name})}
 if(linkLanes.length){
  const n=rows.length;rows.push({name:'network',h:HH,net:true});
  for(const l of linkLanes)rowOf[l.name]=netOpen?rows.length:n,netOpen&&rows.push({name:l.name,h:LKH,link:true});
 }
 let y=0;for(const r of rows){r.y=y;y+=r.h}RH=y;
}
function laneFor(e){const n=e.process&&rowOf[e.process]!==undefined?e.process:(e.host&&rowOf[e.host]!==undefined?e.host:null);return n===null?-1:rowOf[n]}
const tip=document.getElementById('tip');
function tipOn(node,text){
 node.addEventListener('mouseenter',e=>{tip.textContent=text;tip.style.display='block'});
 node.addEventListener('mousemove',e=>{const w=tip.offsetWidth,h=tip.offsetHeight;tip.style.left=Math.max(4,Math.min(e.clientX+14,innerWidth-w-8))+'px';tip.style.top=(e.clientY+18+h>innerHeight?e.clientY-h-12:e.clientY+18)+'px'});
 node.addEventListener('mouseleave',()=>{tip.style.display='none'});
}
function stepTime(n){const t=timeOf(n);return 'step '+n+(t===null?'':' · '+fmtT(t))}
// "kv power loss", "link cut": the fault's name, said short.
function bandLabel(e){
 const f=e.fault||'', nm=f.replace(/^[^.]*\./,'').replace(/-/g,' ');
 if(e.target.indexOf('>')>=0)return (f?f.split('.')[0]+' '+nm:'link '+e.what);
 return e.target+' '+(nm||e.what);
}
function bandTip(e){
 const to=e.to_ns<0?'the end':fmtT(e.to_ns);
 return bandLabel(e)+(e.fault?'  ('+e.fault+(e.call?' call fault c'+e.call:e.n?' #'+e.n:'')+')':'')+'\n'+e.what+' on '+e.target+'\nfrom '+fmtT(e.from_ns)+' to '+to+(e.n||e.call?'\nclick: the cluster just after it':'');
}
function eventTip(e){
 return '['+e.kind+'] '+(e.msg||'')+'\n'+stepTime(e.step)+' · '+fmtT(e.sim_ns)+(e.host||e.process||e.goroutine?'\n'+[e.host,e.process&&e.process!==e.host?e.process:'',e.goroutine].filter(Boolean).join(' · '):'')+'\nclick: the cluster just after it';
}
const svg=document.getElementById('svg'), wrap=document.getElementById('wrap'), NS='http://www.w3.org/2000/svg';
function el(n,a){const x=document.createElementNS(NS,n);for(const k in a)x.setAttribute(k,a[k]);return x}
// The playhead: the selected step's time, across all lanes.
let cur=Math.max(1,Math.min(M.failure.step||NSTEP,NSTEP)), geo={W:900,H:0}, ph=null;
const X=t=>LW+(t/end)*geo.W;
function niceStep(span){const p=Math.pow(10,Math.floor(Math.log10(span))),f=span/p;return (f<=1?1:f<=2?2:f<=5?5:10)*p}
function draw(){
 buildRows();
 const z=+document.getElementById('zoom').value, W=Math.max(300,(wrap.clientWidth-LW-8)*z), AX=24, FR=22, H=RH+AX+FR;
 geo={W,H};
 svg.setAttribute('width',W+LW+8);svg.setAttribute('height',H+TOP);svg.textContent='';
 const root=el('g',{transform:'translate(0,'+TOP+')'});svg.append(root);
 const x=X;
 const bg=el('rect',{x:LW,y:0,width:W,height:H,fill:'transparent'});
 bg.onclick=e=>{const px=e.clientX-svg.getBoundingClientRect().left-LW;step(stepAt(px/W*end))};root.append(bg);
 // rows: a faint tint under the network, a line under each row
 for(const r of rows){
  if(r.net||r.link)root.append(el('rect',{x:LW,y:r.y,width:W+8,height:r.h,fill:'var(--panel)','pointer-events':'none'}));
  root.append(el('line',{x1:0,x2:W+LW+8,y1:r.y+r.h,y2:r.y+r.h,stroke:'var(--line)','pointer-events':'none'}));
 }
 // the time axis: ticks with units, light gridlines down through the rows
 const secs=end/ns, st=niceStep(secs/Math.max(2,Math.floor(W/130))), dec=st>=1?0:Math.min(3,Math.ceil(-Math.log10(st)));
 for(let k=0;k*st<=secs+1e-9;k++){
  const px=x(k*st*ns);
  root.append(el('line',{x1:px,x2:px,y1:0,y2:RH,stroke:'var(--line)','stroke-width':1,opacity:.7,'pointer-events':'none'}));
  const t=el('text',{x:px+3,y:RH+16,'font-size':12,fill:'var(--mut)','pointer-events':'none'});t.textContent=(k*st).toFixed(dec)+' s';root.append(t);
 }
 // bands: a fault's bands, tinted, with a solid edge. The label goes inside when all of it
 // fits, else just outside: right of the band, else left, else above or below with a thin
 // leader. The collapsed network draws each distinct band once.
 const drawn=new Set(), occ=rows.map(()=>[]), ticks=rows.map(()=>[]), todo=[];
 for(const e of D.timeline){
  const i=rowOf[e.target];if(i===undefined)continue;
  const rw=rows[i], to=e.to_ns<0?end:e.to_ns;
  if(rw.net){const k=e.what+'|'+e.from_ns+'|'+e.to_ns+'|'+(e.n||'')+'|'+(e.call||'');if(drawn.has(k))continue;drawn.add(k)}
  const c=({down:'var(--b-down)',paused:'var(--b-pause)',cut:'var(--b-cut)'})[e.what]||'var(--b-slow)';
  const bh=Math.max(14,Math.min(28,Math.round(rw.h*.42))), bx=x(e.from_ns), bw=Math.max(2,x(to)-bx), by=rw.y+(rw.h-bh)/2;
  const r=el('g',{style:(e.call||e.n)?'cursor:pointer':''});
  r.append(el('rect',{x:bx,y:by,width:bw,height:bh,rx:3,fill:c,'fill-opacity':.25,stroke:c,'stroke-width':1.5}));
  tipOn(r,bandTip(e));
  if(e.call)r.onclick=()=>go('fault c'+e.call);else if(e.n)r.onclick=()=>go('fault '+e.n);
  root.append(r);
  occ[i].push([bx,bx+bw,by-1,by+bh+1]);
  const lab=rw.net&&!netOpen?(e.fault?e.fault.split('.')[0]+' '+e.fault.replace(/^[^.]*\./,'').replace(/-/g,' '):'link '+e.what):bandLabel(e);
  todo.push({i,bx,bw,by,bh,lab,c,rw});
 }
 // event ticks: tall, coloured by kind
 D.events.forEach((e,j)=>{
  if(!on[e.kind])return;
  const i=laneFor(e), r=i<0?null:rows[i];if(!r)return;
  const th=r.h*.7, c=el('rect',{x:x(e.sim_ns)-1.25,y:r.y+(r.h-th)/2,width:2.5,height:th,fill:colors[e.kind]||'var(--k-user)',style:'cursor:pointer'});
  c.onclick=()=>{show(j);go(momentFor(D.events[j]))};tipOn(c,eventTip(e));root.append(c);
  ticks[i].push([x(e.sim_ns)-1.25,x(e.sim_ns)+1.25,r.y+(r.h-th)/2,r.y+(r.h+th)/2]);
 });
 // the band labels, above the ticks: inside if all of it fits, else just outside; never over
 // another band or label, and over event ticks only when no place clear of them is left
 const hit=(l,x0,x1,y0,y1)=>l.some(o=>x0<o[1]+3&&x1>o[0]-3&&y0<o[3]&&y1>o[2]);
 const free=(i,x0,x1,y0,y1,overTicks)=>{const r=rows[i];return x0>=LW+2&&x1<=W+LW+6&&y0>=r.y-8&&y1<=r.y+r.h+8&&!hit(occ[i],x0,x1,y0,y1)&&(overTicks||!hit(ticks[i],x0,x1,y0,y1))};
 for(const b of todo){
  const tw=b.lab.length*7.2, mid=b.by+b.bh/2, cy=mid+4.5, ab=b.by-5, be=b.by+b.bh+15;
  const put=(tx,ty,anchor,leader,pill)=>{
   const t=el('text',{x:tx,y:ty,'text-anchor':anchor,'font-size':12.5,fill:'var(--fg)','pointer-events':'none',stroke:'var(--bg)','stroke-width':4,'paint-order':'stroke','stroke-linejoin':'round'});
   t.textContent=b.lab;root.append(t);
   if(pill){let w=tw;try{w=t.getComputedTextLength()||tw}catch(_){}const px=anchor==='end'?tx-w:tx;t.before(el('rect',{x:px-5,y:ty-13,width:w+10,height:18,rx:4,fill:'var(--bg)','fill-opacity':.94,stroke:b.c,'stroke-width':1,'pointer-events':'none'}))}
   const x0=anchor==='end'?tx-tw:tx;occ[b.i].push([x0,x0+tw,ty-13,ty+4]);
   if(leader)root.append(el('line',{x1:leader[0],y1:leader[1],x2:leader[0],y2:leader[2],stroke:b.c,'stroke-width':1.5,'pointer-events':'none'}));
  };
  if(b.bw>=tw+12){put(b.bx+6,cy,'start');continue}
  const rx=b.bx+b.bw+5, lx=b.bx-5, ex=b.bx+b.bw, tries=[
   [rx,'start',cy,null],[lx,'end',cy,null],
   [b.bx,'start',ab,[b.bx+2,b.by,ab+4]],[ex,'end',ab,[ex-2,b.by,ab+4]],
   [b.bx,'start',be,[b.bx+2,b.by+b.bh,be-12]],[ex,'end',be,[ex-2,b.by+b.bh,be-12]],
   [b.bx,'start',ab-16,[b.bx+2,b.by,ab-12]],[b.bx,'start',be+16,[b.bx+2,b.by+b.bh,be+4]]];
  let done=false;
  for(const [tx,an,ty,ld] of tries){const x0=an==='end'?tx-tw:tx;if(free(b.i,x0,x0+tw,ty-13,ty+4,false)){put(tx,ty,an,ld);done=true;break}}
  if(!done){
   // no place clear of the ticks: the place crossing the fewest, on a small card so it reads
   let best=null,bn=1e9;
   for(const tr of tries){const [tx,an,ty]=tr,x0=an==='end'?tx-tw:tx;if(!free(b.i,x0,x0+tw,ty-13,ty+4,true))continue;
    const n=ticks[b.i].filter(o=>x0<o[1]+3&&x0+tw>o[0]-3&&ty-13<o[3]&&ty+4>o[2]).length;if(n<bn){bn=n;best=tr}}
   if(best)put(best[0],best[2],best[1],best[3],true);
  }
  // (with no place clear of bands and labels the label is left out; the tooltip has it)
 }
 // the failure: a red marker at its time, labelled
 if(M.failure.message){
  const fx=x(M.failure.sim_ns), lab='failure', w=lab.length*7+14, right=fx+w>W+LW;
  root.append(el('line',{x1:fx,x2:fx,y1:0,y2:RH+AX+4,stroke:'var(--k-fault)','stroke-width':2,'pointer-events':'none'}));
  const fg=el('g',{style:'cursor:pointer'});
  fg.append(el('rect',{x:right?fx-w:fx,y:RH+AX+2,width:w,height:18,rx:4,fill:'var(--k-fault)'}));
  const t=el('text',{x:right?fx-7:fx+7,y:RH+AX+15,'text-anchor':right?'end':'start','font-size':12,fill:'#fff','font-weight':600});t.textContent=lab;fg.append(t);
  fg.onclick=()=>toFailure();tipOn(fg,'the failure: '+stepTime(M.failure.step||NSTEP)+'\nclick: go there');root.append(fg);
 }
 // the row names stay at the left edge of what is visible, however far it is scrolled
 labels=el('g',{});labels.append(el('rect',{x:0,y:0,width:LW-4,height:RH,fill:'var(--bg)'}));labels.append(el('line',{x1:LW-4,x2:LW-4,y1:0,y2:RH,stroke:'var(--line)'}));
 for(const r of rows){
  const t=el('text',{x:(r.sub||r.link?22:10),y:r.y+r.h/2+5,'font-size':r.link?12.5:14,'font-weight':r.host||r.net?650:400,fill:r.link||r.sub?'var(--mut)':'var(--fg)'});
  if(r.net){
   t.textContent=(netOpen?'▾ ':'▸ ')+'network';t.style.cursor='pointer';t.onclick=()=>{netOpen=!netOpen;draw()};
   tipOn(t,netOpen?'click: collapse the links into one lane':'the network: '+linkLanes.length+' links in one lane\nclick: one lane per link');
  }else t.textContent=r.name;
  labels.append(t);
 }
 root.append(labels);placeLabels();
 ph=el('g',{'pointer-events':'none'});svg.append(ph);placePlayhead();
}
let labels=null;
function placeLabels(){if(labels)labels.setAttribute('transform','translate('+wrap.scrollLeft+',0)')}
wrap.addEventListener('scroll',placeLabels);
// fit again whenever the room changes: a resize, or the panel taking its share
let fitW=0;if(window.ResizeObserver)new ResizeObserver(()=>{if(wrap.clientWidth!==fitW){fitW=wrap.clientWidth;draw()}}).observe(wrap);
function placePlayhead(){
 if(!ph)return;ph.textContent='';
 const t=timeOf(cur);if(t===null)return;
 const px=X(t), label='step '+cur+' · '+fmtT(t), w=label.length*7.4+14, right=px+w>geo.W+LW;
 ph.append(el('line',{x1:px,x2:px,y1:TOP-5,y2:TOP+geo.H,stroke:'var(--acc)','stroke-width':2}));
 ph.append(el('rect',{x:right?px-w:px,y:3,width:w,height:20,rx:4,fill:'var(--acc)'}));
 const tx=el('text',{x:right?px-7:px+7,y:17.5,'text-anchor':right?'end':'start','font-size':12,'font-family':'ui-monospace,monospace','font-weight':600,fill:'var(--onacc)'});tx.textContent=label;ph.append(tx);
 if(px<wrap.scrollLeft+LW+4||px>wrap.scrollLeft+wrap.clientWidth-20)wrap.scrollLeft=Math.max(0,px-wrap.clientWidth/2);
}
// Moves the playhead and the slider now, before any replay answers.
function setStep(n){
 cur=Math.max(1,Math.min(Math.round(n)||1,NSTEP));slider.value=cur;
 const t=timeOf(cur);stepno.textContent='step '+cur+(t===null?'':' · '+fmtT(t));
 placePlayhead();
 if(live)headTitle();
}
// The moment just after an event: the start of the step after its.
function momentFor(e){return String(Math.max(1,Math.min(e.step+1,M.steps||1)))}
// The bundle's directory, for the "debug here" command: the server says
// it; opened from disk, the page sits in it.
let live=null;
function bundleDir(){if(live)return live.dir;if(location.protocol==='file:'){try{return decodeURIComponent(location.pathname.replace(/\/[^\/]*$/,''))}catch(x){}}return 'DIR'}
function sh(s){return /^[A-Za-z0-9_\/.:=+@%-]+$/.test(s)?s:"'"+s.replace(/'/g,"'\\''")+"'"}
function explainCmd(m){return 'dst explain '+sh(bundleDir())+' '+sh(m)}
function debugCmd(m){return 'dst debug '+sh(bundleDir())+' '+sh(m)}
function show(j){
 document.getElementById('detail').hidden=false;
 const lo=Math.max(0,j-5),hi=Math.min(D.events.length,j+6), d=document.getElementById('detail');
 d.textContent='';d.classList.remove('mut');
 for(let k=lo;k<hi;k++){
  const e=D.events[k], row=document.createElement('div'), t=document.createElement('span'), b=document.createElement('button'), c=document.createElement('span');
  row.className='row';t.textContent=(k===j?'> ':'  ')+JSON.stringify(e);t.style.flex='1';
  b.textContent='debug here';b.title='copy: '+debugCmd(momentFor(e));c.className='dbg';
  b.onclick=()=>{const cmd=debugCmd(momentFor(e));c.textContent=cmd;
   if(navigator.clipboard&&navigator.clipboard.writeText)navigator.clipboard.writeText(cmd).then(()=>{c.textContent='copied: '+cmd},()=>{});
   const r=document.createRange();r.selectNodeContents(c);const s=getSelection();s.removeAllRanges();s.addRange(r)};
  row.append(t,b,c);d.append(row)}
 draw(); // the rows give up the height the detail takes
}
const slider=document.getElementById('slider'), stepno=document.getElementById('stepno');
let timer=null, seq=0, ctl=null;

// Moves to step n: the playhead at once, the replay a moment later (a
// run of key presses or a drag asks for one replay, not one each).
function step(n,now){
 setStep(n);
 if(!live)return;
 clearTimeout(timer);timer=setTimeout(()=>go(String(cur)),now?0:150);
}
slider.max=NSTEP;slider.oninput=()=>step(+slider.value);
const jump=d=>step(cur+d);
document.getElementById('b-start').onclick=()=>step(1,true);
document.getElementById('b-back').onclick=()=>jump(-1);
document.getElementById('b-fwd').onclick=()=>jump(1);
document.getElementById('b-fail').onclick=()=>toFailure();
document.getElementById('b-pf').onclick=()=>faultStep(-1);
document.getElementById('b-nf').onclick=()=>faultStep(1);
function toFailure(){step(M.failure.step||NSTEP,true)}
let triedFail=false;
// Faults, in order of their start: each once (a fault with bands on several
// lanes counts once), with the step it starts at.
const faults=[];{const seen={};for(const e of D.timeline){const k=e.call?'c'+e.call:e.n?'n'+e.n:'';if(!k)continue;if(!seen[k]){seen[k]={moment:e.call?'fault c'+e.call:'fault '+e.n,from:e.from_ns};faults.push(seen[k])}else seen[k].from=Math.min(seen[k].from,e.from_ns)}
 faults.sort((a,b)=>a.from-b.from);for(const f of faults)f.step=stepAt(f.from)}
let lastFault=-1;
function faultStep(dir){
 let i;
 if(lastFault>=0&&cur===lastFaultStep)i=lastFault+dir;
 else if(dir<0){i=-1;faults.forEach((f,k)=>{if(f.step<cur)i=k})}
 else{i=faults.findIndex(f=>f.step>cur)}
 if(i<0||i>=faults.length)return;
 lastFault=i;lastFaultStep=null;
 const f=faults[i];setStep(f.step);
 if(live)go(f.moment);
 lastFaultStep=cur;
}
let lastFaultStep=null;
addEventListener('keydown',e=>{
 if(e.ctrlKey||e.metaKey||e.altKey)return;
 const t=e.target;if(t&&(t.tagName==='TEXTAREA'||(t.tagName==='INPUT'&&t.type==='text')))return;
 const k=e.key;
 if(k==='ArrowLeft')jump(e.shiftKey?-100:-1);
 else if(k==='ArrowRight')jump(e.shiftKey?100:1);
 else if(k==='f')toFailure();
 else if(k==='[')faultStep(-1);
 else if(k===']')faultStep(1);
 else return;
 e.preventDefault();
});
// Live mode: only when the page is served by dst timeline -serve. Opened
// from disk, fetch finds no server and none of this shows.
const phTitle=document.getElementById('ph-title'), phSub=document.getElementById('ph-sub'), phStat=document.getElementById('ph-stat'), phActs=document.getElementById('ph-acts'), pbody=document.getElementById('pbody');
// The header says where the playhead is at once, whatever the replay is doing.
function headTitle(){const t=timeOf(cur);phTitle.textContent='Step '+cur+(t===null?'':' · '+fmtT(t))}
function go(m){
 if(!live)return;
 if(ctl)ctl.abort();
 ctl=new AbortController();const my=++seq;
 history.replaceState(null,'','#m='+encodeURIComponent(m));
 // what was shown stays, dimmed, until the answer comes
 pbody.classList.add('busy');phStat.textContent='replaying to '+m+' ...';
 fetch('api/explain?moment='+encodeURIComponent(m),{signal:ctl.signal})
  .then(r=>r.json().then(j=>({ok:r.ok,j})))
  .then(({ok,j})=>{if(my!==seq)return;if(!ok){if(!j.superseded){if(m===String(M.failure.step)&&!triedFail){triedFail=true;go('fail')}else showErr(m,j.error)}return}showX(j)})
  .catch(e=>{if(e.name!=='AbortError'&&my===seq)showErr(m,String(e))});
}
function put(tag,text){const n=document.createElement(tag);n.textContent=text;pbody.append(n);return n}
function showErr(m,msg){
 phStat.textContent='';pbody.classList.remove('busy');
 phSub.textContent='moment '+m+' did not resolve';pbody.textContent='';put('div',msg).className='bad';
}
function frameLoc(f){const m=/ \((.*):(\d+)\)$/.exec(f||'');return m?{file:m[1],line:+m[2]}:null}
const snipCache=new Map();
// Shows the lines around a frame's line, from /api/source.
function loadSnippet(box,full){
 const loc=frameLoc(full);box.textContent='';
 if(!loc)return;
 const key=loc.file+':'+loc.line;
 if(!snipCache.has(key))snipCache.set(key,fetch('api/source?file='+encodeURIComponent(loc.file)+'&line='+loc.line).then(r=>r.json().then(j=>({ok:r.ok,j}))));
 box.textContent='loading source ...';
 snipCache.get(key).then(({ok,j})=>{
  box.textContent='';
  if(!ok){box.textContent=j.error||'no source';box.className='snip mut';return}
  const h=document.createElement('div');h.className='sh';h.textContent=j.file+':'+j.line;h.title=loc.file;box.append(h);
  j.lines.forEach((t,i)=>{const n=j.start+i,d=document.createElement('div');d.className='sl'+(n===j.line?' hl':'');const a=document.createElement('span');a.className='n';a.textContent=n;d.append(a,t===''?' ':t);box.append(d)});
 }).catch(e=>{box.textContent='no source: '+e;box.className='snip mut'});
}
function stateText(g){return g.state==='next'?'runs this step':(g.waits||g.why||'')+(g.on?' on '+g.on:'')}
// One goroutine: its state and innermost program frame in the summary; open,
// its waker, its frames and the code at the innermost one.
function goroutineCard(g){
 const det=document.createElement('details');det.className='g'+(g.state==='next'?' next':'');
 const sum=document.createElement('summary'),b=document.createElement('b');b.textContent=g.task||g.name;
 sum.append(b,(g.state&&g.state!=='next'?' ['+g.state+'] ':' ')+stateText(g));
 const short=g.stack||[],full=g.stack_full||[];
 const fr=document.createElement('span');fr.className='fr';fr.textContent=short.length?short[0]:'no frame of the program (it is inside the kit)';sum.append(fr);det.append(sum);
 const body=document.createElement('div');body.className='gb';det.append(body);
 const w=g.waker;
 if(w&&w.cause&&w.cause.text){const c=w.cause;const a=document.createElement('a');a.textContent=c.text;if(c.step>0&&c.sure!=='unknown'&&c.by)a.onclick=()=>go(String(c.step));body.append(a,'\n')}
 else if(w&&w.step>0){const a=document.createElement('a');a.textContent='woken by '+(w.by||w.how)+' at step '+w.step+(w.via?' on '+w.via:'');a.onclick=()=>go(String(w.step));body.append(a,'\n')}
 short.slice(0,8).forEach((f,i)=>{
  const row=document.createElement('div');row.className='frm';row.textContent=f;
  const box=document.createElement('div');box.className='snip';box.style.display='none';
  let loaded=false;const open=()=>{box.style.display='block';if(!loaded){loaded=true;loadSnippet(box,full[i])}};
  row.onclick=()=>{if(box.style.display==='none')open();else box.style.display='none'};
  body.append(row,box);
  if(i===0)det.addEventListener('toggle',()=>{if(det.open)open()});
  if(i===0&&g.state==='next'){det.open=true;open()}
 });
 return det;
}
function showX(x){
 pbody.classList.remove('busy');phStat.textContent='';pbody.textContent='';phActs.textContent='';
 if(x.step)setStep(x.step);
 headTitle();
 const nextG=(x.goroutines||[]).find(g=>g.state==='next');
 let sub='';
 if(x.moment)sub+='from moment '+x.moment+' ('+x.moment_is+')\n';
 else sub+='the failure\n';
 if(x.moment===String(M.failure.step))sub='the failing step\n'+(x.moment_is?'('+x.moment_is+')\n':'');
 if(x.moment_after)sub+='just after '+x.moment_is;
 else sub+='just before '+(x.next||(nextG&&nextG.task)||'the failing step')+' runs'+(nextG&&nextG.where?' (on '+nextG.where+')':'');
 phSub.textContent=sub;phSub.style.whiteSpace='pre-line';
 const m=x.moment||'fail';
 const b=document.createElement('button');b.textContent='debug here';b.onclick=()=>copyCmd(debugCmd(m));
 const b2=document.createElement('button');b2.textContent='copy explain command';b2.onclick=()=>copyCmd(explainCmd(m));
 phActs.append(b,b2);
 if(x.message){const d=document.createElement('details');d.className='mut';const sm=document.createElement('summary');sm.textContent='the run\'s failure';d.append(sm,x.message);pbody.append(d)}
 put('h2','faults active');
 if(!(x.faults_active||[]).length)put('div','none');
 for(const f of x.faults_active||[])put('div',f.what+' '+f.target+(f.fault?' ('+f.fault+(f.call?', call fault '+f.call:f.n?', event '+f.n:'')+')':'')+' from '+f.from+(f.to&&f.to!=='still'?' to '+f.to:''));
 put('h2','goroutines');
 // the goroutine that takes the step first, open; the others closed
 const gs=(x.goroutines||[]).slice().sort((p,q)=>(q.state==='next')-(p.state==='next'));
 for(const g of gs)pbody.append(goroutineCard(g));
 for(const k of ['components'])if((x[k]||[]).length){put('h2',k);for(const c of x[k])put('div',c)}
 if(x.watches){put('h2','watches');for(const k of Object.keys(x.watches).sort())put('div',k+' = '+x.watches[k])}
 const raw=document.createElement('details');raw.append(document.createElement('summary'));raw.firstChild.textContent='dst explain -json';
 const pre=document.createElement('pre');pre.textContent=JSON.stringify(x,null,2);raw.append(pre);pbody.append(raw);
}
// Copies a command; if the browser won't let the page use the clipboard,
// shows the command in a box to select.
function copyCmd(cmd){
 let box=document.getElementById('cmdbox');
 if(!box){box=document.createElement('code');box.id='cmdbox';box.className='cmdbox';phActs.parentNode.append(box)}
 box.style.display='none';box.textContent=cmd;
 const fallback=()=>{box.style.display='block';const r=document.createRange();r.selectNodeContents(box);const s=getSelection();s.removeAllRanges();s.addRange(r)};
 try{
  if(navigator.clipboard&&navigator.clipboard.writeText)navigator.clipboard.writeText(cmd).then(()=>{phStat.textContent='copied: '+cmd},fallback);
  else fallback();
 }catch(e){fallback()}
}
// #m=MOMENT in the address opens the page at that moment (go keeps it
// there, so a copied address returns to the same place).
function startLive(){headTitle();document.getElementById('panel').style.display='block';draw();const h=/^#m=(.*)$/.exec(location.hash);let m=M.failure.step?String(M.failure.step):'fail';if(h){try{m=decodeURIComponent(h[1])||m}catch(x){}}go(m)}
setStep(cur);
if(location.protocol!=='file:')fetch('api/info').then(r=>r.ok?r.json():Promise.reject()).then(i=>{live=i;startLive()}).catch(()=>{});
function zoomed(){
 // the playhead keeps its place on the screen while the zoom changes
 const t=timeOf(cur);const before=t===null?null:X(t)-wrap.scrollLeft;
 draw();
 if(before!==null)wrap.scrollLeft=Math.max(0,X(t)-before);
}
document.getElementById('zoom').oninput=zoomed;addEventListener('resize',draw);draw();
</script></body></html>
`))
