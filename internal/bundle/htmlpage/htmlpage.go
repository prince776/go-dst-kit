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
:root{--bg:#fff;--fg:#1d1d1f;--mut:#6e6e73;--line:#e3e3e8;--band:#f3b0a6;--pause:#b9c7f0;--cut:#f0d58a;--slow:#c9e6c3;--fail:#d70015;--tick:#555;--acc:#c76a00;--accbg:#fff1dc;--link:#1a64c4;--card:#f6f6f8}
@media (prefers-color-scheme:dark){:root{--bg:#161618;--fg:#ececf1;--mut:#9a9aa2;--line:#2c2c31;--band:#7a3a33;--pause:#34416b;--cut:#6b5a22;--slow:#2f5a32;--fail:#ff5a64;--tick:#bbb;--acc:#ffa31a;--accbg:#3a2d12;--link:#5aa9ff;--card:#1e1e22}}
body{margin:0;font:13px/1.4 system-ui,-apple-system,sans-serif;background:var(--bg);color:var(--fg)}
header{padding:12px 16px;border-bottom:1px solid var(--line)}
h1{font-size:15px;margin:0 0 4px}
.mut{color:var(--mut)}
.err{color:var(--fail);white-space:pre-wrap;font-family:ui-monospace,monospace;font-size:12px;margin:6px 0 0}
#controls{padding:8px 16px;display:flex;gap:12px;flex-wrap:wrap;align-items:center;border-bottom:1px solid var(--line)}
#nav{padding:8px 16px;display:flex;gap:6px;flex-wrap:wrap;align-items:center;border-bottom:1px solid var(--line)}
#nav button{font:inherit;padding:3px 9px;cursor:pointer}
#nav .sep{width:10px}
#nav #slider{flex:1;min-width:200px;max-width:640px;accent-color:var(--acc)}
#stepno{font-family:ui-monospace,monospace;min-width:150px}
#keys{margin-left:auto;font-size:11px}
#wrap{overflow-x:auto}
svg{display:block}
.lane text{font-size:11px;fill:var(--fg)}
#detail{padding:8px 16px;font-family:ui-monospace,monospace;font-size:12px;white-space:pre-wrap;border-top:1px solid var(--line)}
label{user-select:none}
#main{display:flex;align-items:flex-start}
#left{flex:1;min-width:0}
#panel{display:none;width:500px;flex:none;border-left:1px solid var(--line);font-size:13px;position:sticky;top:0;max-height:100vh;overflow-y:auto}
#phead{position:sticky;top:0;z-index:2;background:var(--bg);padding:10px 14px 8px;border-bottom:1px solid var(--line)}
#ph-title{font:600 20px system-ui,sans-serif;color:var(--acc)}
#ph-sub{font-size:13.5px;margin-top:2px}
#ph-stat{font-size:12.5px;color:var(--acc);min-height:16px}
#ph-acts{margin-top:4px;display:flex;gap:6px;align-items:center;flex-wrap:wrap}
#ph-acts button{font:inherit;font-size:12px;cursor:pointer}
.cmdbox{display:block;margin-top:6px;padding:4px 6px;background:var(--card);border:1px solid var(--line);font:12.5px ui-monospace,monospace;user-select:all;word-break:break-all}
#pbody{padding:6px 14px 20px;font-family:ui-monospace,monospace;font-size:13px;white-space:pre-wrap;word-break:break-word;transition:opacity .15s}
#pbody.busy{opacity:.45}
#pbody h2{font:600 13px system-ui,sans-serif;margin:12px 0 3px}
#pbody .bad{color:var(--fail)}
#pbody details.g{margin:6px 0;border-left:3px solid var(--line);padding-left:8px}
#pbody details.g[open]{border-left-color:var(--acc)}
#pbody details.g>summary{cursor:pointer;white-space:pre-wrap}
#pbody details.g>summary .fr{color:var(--mut);display:block;margin-left:14px}
#pbody details.g .gb{margin:4px 0 4px 6px}
#pbody .frm{cursor:pointer;color:var(--mut)}
#pbody .frm:hover{color:var(--fg)}
#pbody .snip{margin:3px 0 6px 10px;background:var(--card);border:1px solid var(--line);border-radius:4px;white-space:pre;overflow-x:auto;font-size:13px}
#pbody .snip .sl{padding:0 8px}
#pbody .snip .sl.hl{background:var(--accbg);box-shadow:inset 3px 0 0 var(--acc)}
#pbody .snip .n{display:inline-block;width:3.5em;color:var(--mut);user-select:none}
#pbody .snip .sh{padding:2px 8px;color:var(--mut);font-size:12px;border-bottom:1px solid var(--line)}
#pbody a{color:var(--link);cursor:pointer;text-decoration:underline}
.row{display:flex;gap:8px;align-items:flex-start}
.row button{flex:none;font-size:11px}
.row .dbg{color:var(--mut);font-size:11px}
</style></head><body>
<header><h1 id="title"></h1><div id="sub" class="mut"></div><div id="err" class="err"></div></header>
<div id="controls"><span>kinds:</span><span id="kinds"></span>
<label>zoom (around the playhead) <input id="zoom" type="range" min="1" max="200" value="1"></label><span id="note" class="mut"></span></div>
<div id="nav">
<button id="b-start" title="the first step">|&lt; start</button><button id="b-back" title="one step back (left arrow; shift: 100)">&lt; step</button><button id="b-fwd" title="one step forward (right arrow; shift: 100)">step &gt;</button><span class="sep"></span>
<button id="b-pf" title="the fault before ( [ )">&lt;&lt; fault</button><button id="b-nf" title="the fault after ( ] )">fault &gt;&gt;</button><button id="b-fail" title="the failure ( f )">failure</button>
<input id="slider" type="range" min="1" max="1" value="1" aria-label="step"><span id="stepno"></span>
<span id="keys" class="mut">keys: &larr; &rarr; step · shift 100 · [ ] fault · f failure</span></div>
<div id="main"><div id="left">
<div id="wrap"><svg id="svg"></svg></div>
<div id="detail" class="mut">click an event</div></div>
<div id="panel"><div id="phead"><div id="ph-title"></div><div id="ph-sub"></div><div id="ph-stat"></div><div id="ph-acts"></div></div><div id="pbody"></div></div></div>
<script>
const D={{.Data}};
const M=D.manifest, ns=1e9;
const end=Math.max(M.sim_ns||1,1);
document.getElementById('title').textContent=M.test+'  '+M.path;
document.getElementById('sub').textContent='seed '+M.seed+' · '+M.steps+' steps · '+(end/ns).toFixed(3)+'s simulated · fingerprint '+M.fingerprint+' · '+(M.failure.kind||'');
document.getElementById('err').textContent=M.failure.message||'';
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
for(const k of kinds){on[k]=k!=='sched';const l=document.createElement('label');const c=document.createElement('input');c.type='checkbox';c.checked=on[k];c.onchange=()=>{on[k]=c.checked;draw()};l.append(c,' '+k+' ');kc.append(l)}
const colors={fault:'var(--fail)',net:'#2e7fd9',disk:'#a05bd6',point:'#c27c0e',sched:'var(--mut)',user:'var(--tick)',check:'var(--fail)'};
const bandColor={down:'var(--band)',paused:'var(--pause)',cut:'var(--cut)'};
const lanes=D.lanes, LH=22, LW=140, TOP=22;
const laneOf={};lanes.forEach((l,i)=>laneOf[l.name]=i);
function laneFor(e){if(e.process&&laneOf[e.process]!==undefined)return laneOf[e.process];if(e.host&&laneOf[e.host]!==undefined)return laneOf[e.host];return -1}
const svg=document.getElementById('svg'), wrap=document.getElementById('wrap'), NS='http://www.w3.org/2000/svg';
function el(n,a){const x=document.createElementNS(NS,n);for(const k in a)x.setAttribute(k,a[k]);return x}
// The playhead: the selected step's time, across all lanes.
let cur=Math.max(1,Math.min(M.failure.step||NSTEP,NSTEP)), geo={W:900,H:0}, ph=null;
const X=t=>LW+(t/end)*geo.W;
function draw(){
 const z=+document.getElementById('zoom').value, W=Math.max(300,(wrap.clientWidth-LW-8)*z), H=(lanes.length+1)*LH+20;
 geo={W,H};
 svg.setAttribute('width',W+LW+8);svg.setAttribute('height',H+TOP);svg.textContent='';
 const root=el('g',{transform:'translate(0,'+TOP+')'});svg.append(root);
 const x=X;
 const bg=el('rect',{x:LW,y:0,width:W,height:H,fill:'transparent'});
 bg.onclick=e=>{const px=e.clientX-svg.getBoundingClientRect().left-LW;step(stepAt(px/W*end))};root.append(bg);
 lanes.forEach((l,i)=>{const g=el('g',{class:'lane'});g.append(el('line',{x1:0,x2:W+LW,y1:(i+1)*LH,y2:(i+1)*LH,stroke:'var(--line)','pointer-events':'none'}));root.append(g)});
 for(const e of D.timeline){const i=laneOf[e.target];if(i===undefined)continue;const to=e.to_ns<0?end:e.to_ns;const r=el('rect',{x:x(e.from_ns),y:i*LH+3,width:Math.max(1,x(to)-x(e.from_ns)),height:LH-6,fill:bandColor[e.what]||'var(--slow)',opacity:.8});const tt=el('title',{});tt.textContent=e.what+' '+e.target+(e.fault?' ('+e.fault+(e.call?' call fault c'+e.call:' #'+e.n)+')':'');r.append(tt);if(e.call)r.onclick=()=>go('fault c'+e.call);else if(e.n)r.onclick=()=>go('fault '+e.n);root.append(r)}
 D.events.forEach((e,j)=>{if(!on[e.kind])return;const i=laneFor(e);const y=i<0?lanes.length*LH:i*LH;const c=el('rect',{x:x(e.sim_ns)-1,y:y+5,width:2,height:LH-10,fill:colors[e.kind]||'var(--tick)',style:'cursor:pointer'});c.onclick=()=>{show(j);go(momentFor(D.events[j]))};root.append(c)});
 if(M.failure.message){const fx=x(M.failure.sim_ns);root.append(el('line',{x1:fx,x2:fx,y1:0,y2:H,stroke:'var(--fail)','stroke-width':2,'pointer-events':'none'}))}
 const tk=W<900?5:10;for(let k=0;k<=tk;k++){const t=el('text',{x:x(end*k/tk)+(k===tk?-2:2),y:H-4,'font-size':10,'text-anchor':k===tk?'end':'start',fill:'var(--mut)'});t.textContent=(end*k/tk/ns).toFixed(3)+'s';root.append(t)}
 // the lane names stay at the left edge of what is visible, however far it is scrolled
 labels=el('g',{});labels.append(el('rect',{x:0,y:0,width:LW-4,height:H,fill:'var(--bg)'}));
 lanes.forEach((l,i)=>{const t=el('text',{x:4,y:i*LH+15,'font-size':11,fill:'var(--fg)'});t.textContent=l.name;labels.append(t)});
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
 const px=X(t), label='step '+cur+' · '+fmtT(t), w=label.length*6.6+12, right=px+w>geo.W+LW;
 ph.append(el('line',{x1:px,x2:px,y1:TOP-5,y2:TOP+geo.H,stroke:'var(--acc)','stroke-width':2}));
 ph.append(el('rect',{x:right?px-w:px,y:2,width:w,height:17,rx:3,fill:'var(--acc)'}));
 const tx=el('text',{x:right?px-6:px+6,y:14.5,'text-anchor':right?'end':'start','font-size':11,'font-family':'ui-monospace,monospace',fill:'#161618'});tx.textContent=label;ph.append(tx);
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
