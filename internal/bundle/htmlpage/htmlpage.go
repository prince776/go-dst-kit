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
:root{--bg:#fff;--fg:#1d1d1f;--mut:#6e6e73;--line:#e3e3e8;--band:#f3b0a6;--pause:#b9c7f0;--cut:#f0d58a;--slow:#c9e6c3;--fail:#d70015;--tick:#555}
@media (prefers-color-scheme:dark){:root{--bg:#161618;--fg:#ececf1;--mut:#9a9aa2;--line:#2c2c31;--band:#7a3a33;--pause:#34416b;--cut:#6b5a22;--slow:#2f5a32;--fail:#ff5a64;--tick:#bbb}}
body{margin:0;font:13px/1.4 system-ui,-apple-system,sans-serif;background:var(--bg);color:var(--fg)}
header{padding:12px 16px;border-bottom:1px solid var(--line)}
h1{font-size:15px;margin:0 0 4px}
.mut{color:var(--mut)}
.err{color:var(--fail);white-space:pre-wrap;font-family:ui-monospace,monospace;font-size:12px;margin:6px 0 0}
#controls{padding:8px 16px;display:flex;gap:12px;flex-wrap:wrap;align-items:center;border-bottom:1px solid var(--line)}
#wrap{overflow-x:auto}
svg{display:block}
.lane text{font-size:11px;fill:var(--fg)}
#detail{padding:8px 16px;font-family:ui-monospace,monospace;font-size:12px;white-space:pre-wrap;border-top:1px solid var(--line)}
label{user-select:none}
#main{display:flex;align-items:flex-start}
#left{flex:1;min-width:0}
#panel{display:none;width:420px;flex:none;border-left:1px solid var(--line);padding:8px 12px;font-family:ui-monospace,monospace;font-size:12px;white-space:pre-wrap;word-break:break-word}
#panel h2{font:600 12px system-ui,sans-serif;margin:10px 0 2px}
#panel .bad{color:var(--fail)}
#panel a{color:#2e7fd9;cursor:pointer;text-decoration:underline}
#live{display:none;align-items:center;gap:8px}
#slider{width:320px}
.row{display:flex;gap:8px;align-items:flex-start}
.row button{flex:none;font-size:11px}
.row .dbg{color:var(--mut);font-size:11px}
</style></head><body>
<header><h1 id="title"></h1><div id="sub" class="mut"></div><div id="err" class="err"></div></header>
<div id="controls"><span>kinds:</span><span id="kinds"></span>
<label>zoom <input id="zoom" type="range" min="1" max="200" value="1"></label><span id="note" class="mut"></span>
<span id="live"><label>step <input id="slider" type="range" min="1" max="1" value="1"></label><span id="stepno"></span></span></div>
<div id="main"><div id="left">
<div id="wrap"><svg id="svg"></svg></div>
<div id="detail" class="mut">click an event</div></div>
<div id="panel"></div></div>
<script>
const D={{.Data}};
const M=D.manifest, ns=1e9;
const end=Math.max(M.sim_ns||1,1);
document.getElementById('title').textContent=M.test+'  '+M.path;
document.getElementById('sub').textContent='seed '+M.seed+' · '+M.steps+' steps · '+(end/ns).toFixed(3)+'s simulated · fingerprint '+M.fingerprint+' · '+(M.failure.kind||'');
document.getElementById('err').textContent=M.failure.message||'';
if(D.sampled)document.getElementById('note').textContent=D.sampled+' scheduler events sampled out';
const kinds=[...new Set(D.events.map(e=>e.kind))].sort(), on={};
const kc=document.getElementById('kinds');
for(const k of kinds){on[k]=k!=='sched';const l=document.createElement('label');const c=document.createElement('input');c.type='checkbox';c.checked=on[k];c.onchange=()=>{on[k]=c.checked;draw()};l.append(c,' '+k+' ');kc.append(l)}
const colors={fault:'var(--fail)',net:'#2e7fd9',disk:'#a05bd6',point:'#c27c0e',sched:'var(--mut)',user:'var(--tick)',check:'var(--fail)'};
const bandColor={down:'var(--band)',paused:'var(--pause)',cut:'var(--cut)'};
const lanes=D.lanes, LH=22, LW=140;
const laneOf={};lanes.forEach((l,i)=>laneOf[l.name]=i);
function laneFor(e){if(e.process&&laneOf[e.process]!==undefined)return laneOf[e.process];if(e.host&&laneOf[e.host]!==undefined)return laneOf[e.host];return -1}
const svg=document.getElementById('svg'), NS='http://www.w3.org/2000/svg';
function el(n,a){const x=document.createElementNS(NS,n);for(const k in a)x.setAttribute(k,a[k]);return x}
function draw(){
 const z=+document.getElementById('zoom').value, W=Math.max(900,(innerWidth-40)*z), H=(lanes.length+1)*LH+20;
 svg.setAttribute('width',W+LW);svg.setAttribute('height',H);svg.textContent='';
 const x=t=>LW+(t/end)*W;
 lanes.forEach((l,i)=>{const g=el('g',{class:'lane'});g.append(el('line',{x1:0,x2:W+LW,y1:(i+1)*LH,y2:(i+1)*LH,stroke:'var(--line)'}));const t=el('text',{x:4,y:i*LH+15});t.textContent=l.name;g.append(t);svg.append(g)});
 for(const e of D.timeline){const i=laneOf[e.target];if(i===undefined)continue;const to=e.to_ns<0?end:e.to_ns;const r=el('rect',{x:x(e.from_ns),y:i*LH+3,width:Math.max(1,x(to)-x(e.from_ns)),height:LH-6,fill:bandColor[e.what]||'var(--slow)',opacity:.8});const tt=el('title',{});tt.textContent=e.what+' '+e.target+(e.fault?' ('+e.fault+(e.call?' call fault c'+e.call:' #'+e.n)+')':'');r.append(tt);if(e.call)r.onclick=()=>go('fault c'+e.call);else if(e.n)r.onclick=()=>go('fault '+e.n);svg.append(r)}
 D.events.forEach((e,j)=>{if(!on[e.kind])return;const i=laneFor(e);const y=i<0?lanes.length*LH:i*LH;const c=el('rect',{x:x(e.sim_ns)-1,y:y+5,width:2,height:LH-10,fill:colors[e.kind]||'var(--tick)',style:'cursor:pointer'});c.onclick=()=>{show(j);go(momentFor(D.events[j]))};svg.append(c)});
 if(M.failure.message){const fx=x(M.failure.sim_ns);svg.append(el('line',{x1:fx,x2:fx,y1:0,y2:H,stroke:'var(--fail)','stroke-width':2}))}
 for(let k=0;k<=10;k++){const t=el('text',{x:x(end*k/10)+2,y:H-4,'font-size':10,fill:'var(--mut)'});t.textContent=(end*k/10/ns).toFixed(3)+'s';svg.append(t)}
}
// The moment just after an event: the start of the step after its.
function momentFor(e){return String(Math.max(1,Math.min(e.step+1,M.steps||1)))}
// The bundle's directory, for the "debug here" command: the server says
// it; opened from disk, the page sits in it.
let live=null;
function bundleDir(){if(live)return live.dir;if(location.protocol==='file:'){try{return decodeURIComponent(location.pathname.replace(/\/[^\/]*$/,''))}catch(x){}}return 'DIR'}
function sh(s){return /^[A-Za-z0-9_\/.:=+@%-]+$/.test(s)?s:"'"+s.replace(/'/g,"'\\''")+"'"}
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
// Live mode: only when the page is served by dst timeline -serve. Opened
// from disk, fetch finds no server and none of this shows.
const panel=document.getElementById('panel'), slider=document.getElementById('slider'), stepno=document.getElementById('stepno');
let seq=0, ctl=null, timer=null;
function go(m){
 if(!live)return;
 if(ctl)ctl.abort();
 ctl=new AbortController();const my=++seq;
 panel.className='';panel.textContent='replaying to '+m+' ...';
 fetch('api/explain?moment='+encodeURIComponent(m),{signal:ctl.signal})
  .then(r=>r.json().then(j=>({ok:r.ok,j})))
  .then(({ok,j})=>{if(my!==seq)return;if(!ok){if(!j.superseded)showErr(m,j.error);return}showX(j)})
  .catch(e=>{if(e.name!=='AbortError'&&my===seq)showErr(m,String(e))});
}
function put(tag,text){const n=document.createElement(tag);n.textContent=text;panel.append(n);return n}
function showErr(m,msg){panel.textContent='';put('h2','moment '+m);put('div',msg).className='bad'}
function showX(x){
 panel.textContent='';
 if(x.step){slider.value=x.step;stepno.textContent=x.step}
 put('h2',(x.moment?'moment '+x.moment+': ':'the failure: ')+'step '+x.step+', '+x.time+' simulated');
 if(x.moment){put('div',x.moment_after?'just after '+x.moment_is:'just before '+x.next+' runs ('+x.moment_is+')')}
 put('div',x.message||'').className='mut';
 const b=document.createElement('button');b.textContent='debug here';
 b.onclick=()=>{const c=debugCmd(x.moment||'fail');navigator.clipboard&&navigator.clipboard.writeText(c).catch(()=>{});b.textContent=c};panel.append(b);
 put('h2','faults active');
 if(!(x.faults_active||[]).length)put('div','none');
 for(const f of x.faults_active||[])put('div',f.what+' '+f.target+(f.fault?' ('+f.fault+(f.call?', call fault '+f.call:f.n?', event '+f.n:'')+')':'')+' from '+f.from+(f.to&&f.to!=='still'?' to '+f.to:''));
 put('h2','goroutines');
 let cur=null;
 for(const g of x.goroutines||[]){
  if(g.where!==cur){cur=g.where;put('div',cur+':').className='mut'}
  const d=put('div','  '+(g.task||g.name)+(g.state&&g.state!=='next'?' ['+g.state+']':'')+' '+(g.state==='next'?'runs this step':(g.waits||g.why||'')+(g.on?' on '+g.on:'')));
  const w=g.waker;
  if(w&&w.cause&&w.cause.text){const c=w.cause;const a=document.createElement('a');a.textContent=c.text;if(c.step>0&&c.sure!=='unknown'&&c.by)a.onclick=()=>go(String(c.step));d.append('\n    ',a)}
  else if(w&&w.step>0){const a=document.createElement('a');a.textContent='woken by '+(w.by||w.how)+' at step '+w.step+(w.via?' on '+w.via:'');a.onclick=()=>go(String(w.step));d.append('\n    ',a)}
  for(const s of (g.stack||[]).slice(0,3))d.append('\n    '+s);
 }
 for(const k of ['components'])if((x[k]||[]).length){put('h2',k);for(const c of x[k])put('div',c)}
 if(x.watches){put('h2','watches');for(const k of Object.keys(x.watches).sort())put('div',k+' = '+x.watches[k])}
 const raw=document.createElement('details');raw.append(document.createElement('summary'));raw.firstChild.textContent='dst explain -json';
 const pre=document.createElement('pre');pre.textContent=JSON.stringify(x,null,2);raw.append(pre);panel.append(raw);
}
function startLive(){
 document.getElementById('live').style.display='flex';panel.style.display='block';
 slider.max=Math.max(1,M.steps||live.steps||1);slider.value=M.failure.step||slider.max;stepno.textContent=slider.value;
 slider.oninput=()=>{stepno.textContent=slider.value;clearTimeout(timer);timer=setTimeout(()=>go(slider.value),150)};
 go('fail');
}
if(location.protocol!=='file:')fetch('api/info').then(r=>r.ok?r.json():Promise.reject()).then(i=>{live=i;startLive()}).catch(()=>{});
document.getElementById('zoom').oninput=draw;addEventListener('resize',draw);draw();
</script></body></html>
`))
