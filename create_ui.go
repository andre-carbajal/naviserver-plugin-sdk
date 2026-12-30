package pluginsdk

import (
	"html"
	"regexp"
	"strings"
)

var (
	closingStyleTagPattern  = regexp.MustCompile(`(?i)</style`)
	closingScriptTagPattern = regexp.MustCompile(`(?i)</script`)
)

// CreateBridgeBaseCSS provides the shared responsive form layout styling used by
// plugin creation screens inside NaviServer's iframe host.
const CreateBridgeBaseCSS = `form{display:grid;gap:14px}label{display:grid;gap:6px}input,select{font:inherit;min-width:0}section{display:grid;grid-template-columns:repeat(auto-fit,minmax(180px,1fr));gap:14px}.toggle{display:flex;align-items:center}[hidden]{display:none}`

// CreateBridgeJS provides the shared postMessage / MessageChannel bridge between a
// plugin's create.html screen and NaviServer's host window. It exposes a global
// `NaviCreateBridge` helper with `connect({ form, onReady })`, `rpc(method, params, timeoutMs)`,
// `draft(valid, data)`, `setStatus(el, text)`, and `choices(select, values, previous)`.
const CreateBridgeJS = `window.NaviCreateBridge=(function(){
let channel=null,sequence=0;const pending=new Map();
function rpc(method,params,timeoutMs=30000){
  if(!channel)return Promise.reject(new Error('Bridge channel not connected'));
  const id=String(++sequence);
  return new Promise((resolve,reject)=>{
    const timer=setTimeout(()=>{const p=pending.get(id);if(p){pending.delete(id);p.reject(new Error('Provider request timed out'));}},timeoutMs);
    pending.set(id,{resolve,reject,timer});
    channel.postMessage({type:'naviserver:rpc',id,method,params});
  });
}
function draft(valid,data){
  if(!channel)return;
  channel.postMessage({type:'naviserver:draft',valid:!!valid,data});
}
function setStatus(el,text){
  if(!el)return;
  el.textContent=text||'';
  el.hidden=!text;
}
function choices(select,values,previous){
  const prev=previous!==undefined?previous:select.value;
  select.replaceChildren(...values.map(value=>{
    const o=document.createElement('option');
    o.value=String(value);
    o.textContent=String(value);
    return o;
  }));
  if(values.includes(prev))select.value=prev;
}
function connect({form,onReady}){
  window.addEventListener('message',event=>{
    if(event.source!==parent||event.data?.type!=='naviserver:init'||!event.ports[0]||channel)return;
    channel=event.ports[0];
    channel.onmessage=({data})=>{
      if(!data)return;
      if(data?.type==='naviserver:busy'){
        if(form){for(const control of form.elements)control.disabled=!!data.busy;}
        return;
      }
      const p=pending.get(String(data.id));
      if(!p)return;
      pending.delete(String(data.id));
      if(typeof clearTimeout==='function')clearTimeout(p.timer);
      if(data.error)p.reject(new Error(typeof data.error==='string'?data.error:data.error.message));
      else p.resolve(data.result);
    };
    channel.start();
    channel.postMessage({type:'naviserver:ready'});
    if(onReady)onReady();
  });
}
return {connect,rpc,draft,setStatus,choices};
})();`

// CreatePageSpec describes a plugin creation HTML page built on the shared SDK bridge.
type CreatePageSpec struct {
	Title    string
	ExtraCSS string
	BodyHTML string
	ScriptJS string
}

// RenderCreateHTML renders a complete, self-contained create.html document with the
// shared NaviServer bridge CSS and JS embedded.
func RenderCreateHTML(spec CreatePageSpec) []byte {
	var b strings.Builder
	b.WriteString("<!doctype html><html lang=\"en\"><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width,initial-scale=1\"><title>")
	b.WriteString(html.EscapeString(spec.Title))
	b.WriteString("</title>\n<style>")
	b.WriteString(CreateBridgeBaseCSS)
	if spec.ExtraCSS != "" {
		b.WriteString(closingStyleTagPattern.ReplaceAllString(spec.ExtraCSS, `\3c /style`))
	}
	b.WriteString("</style>\n")
	b.WriteString(spec.BodyHTML)
	b.WriteString("\n<script>\n'use strict';\n")
	b.WriteString(CreateBridgeJS)
	b.WriteString("\n")
	b.WriteString(closingScriptTagPattern.ReplaceAllString(spec.ScriptJS, `<\/script`))
	b.WriteString("\n</script></html>")
	return []byte(b.String())
}
