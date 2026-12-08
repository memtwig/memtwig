package mcp

// MCP Apps (SEP-1865) UI resources for the cloud consumer surface. Each view is a compact,
// self-contained HTML document (no external CDN, no network access) that talks to the host
// through the postMessage JSON-RPC bridge: ui/initialize, ui/notifications/tool-result,
// tools/call and ui/open-link.

const (
	UIReceiptURI   = "ui://memtwig/receipt"
	UIExplorerURI  = "ui://memtwig/explorer"
	MCPAppMimeType = "text/html;profile=mcp-app"
)

// uiSharedCSS is the dark "obsidian" theme shared by both views.
const uiSharedCSS = `:root{color-scheme:dark;--bg:#0d0f12;--panel:#15181d;--line:#262a31;--text:#e6e8eb;--muted:#8b93a1;--accent:#a78bfa;--ok:#34d399;--warn:#fbbf24;--err:#f87171}
*{box-sizing:border-box}html,body{margin:0;background:var(--bg);color:var(--text);font:13px/1.45 ui-sans-serif,system-ui,-apple-system,"Segoe UI",sans-serif}
main{padding:12px 14px}h1{font-size:13px;font-weight:600;margin:0 0 8px;display:flex;align-items:center;gap:8px}
h1 .dot{width:8px;height:8px;border-radius:50%;background:var(--accent)}
.muted{color:var(--muted)}.card{background:var(--panel);border:1px solid var(--line);border-radius:10px;padding:9px 11px;margin:6px 0}
.row{display:flex;gap:8px;align-items:baseline;flex-wrap:wrap}.badge{font-size:11px;padding:1px 7px;border-radius:999px;border:1px solid var(--line);color:var(--muted)}
.saved{color:var(--ok);border-color:#1f4d3d}.duplicate{color:var(--warn);border-color:#4d3f1a}.error{color:var(--err);border-color:#4d2222}
a{color:var(--accent);text-decoration:none;cursor:pointer}a:hover{text-decoration:underline}
code{font:12px ui-monospace,SFMono-Regular,Menlo,monospace;color:#c4b5fd}
input{width:100%;background:var(--panel);color:var(--text);border:1px solid var(--line);border-radius:8px;padding:7px 9px;font:inherit;outline:none}
input:focus{border-color:var(--accent)}pre{white-space:pre-wrap;word-break:break-word;font:12px/1.5 ui-monospace,Menlo,monospace;margin:6px 0 0;max-height:320px;overflow:auto}`

// uiBridgeJS implements the minimal MCP Apps JSON-RPC bridge with the host frame.
const uiBridgeJS = `const B={n:1,p:new Map(),h:{}};
function rpc(method,params){const id=B.n++;parent.postMessage({jsonrpc:"2.0",id,method,params:params||{}},"*");
return new Promise((res,rej)=>{B.p.set(id,{res,rej});setTimeout(()=>{if(B.p.delete(id))rej(new Error("timeout"))},15000)})}
function notify(method,params){parent.postMessage({jsonrpc:"2.0",method,params:params||{}},"*")}
function on(method,fn){B.h[method]=fn}
addEventListener("message",e=>{if(e.source!==parent)return;const m=e.data;if(!m||m.jsonrpc!=="2.0")return;
if(m.method){const f=B.h[m.method];if(f)f(m.params||{});if(m.id!=null)parent.postMessage({jsonrpc:"2.0",id:m.id,result:{}},"*");return}
const w=B.p.get(m.id);if(!w)return;B.p.delete(m.id);m.error?w.rej(new Error(m.error.message||"error")):w.res(m.result)});
function el(tag,cls,text){const x=document.createElement(tag);if(cls)x.className=cls;if(text!=null)x.textContent=String(text);return x}
function openLink(url){rpc("ui/open-link",{url}).catch(()=>{try{window.open(url,"_blank","noopener")}catch(_){}})}
function sc(r){return (r&&(r.structuredContent||r))||{}}
function start(name){rpc("ui/initialize",{protocolVersion:"2026-01-26",appInfo:{name,version:"1.0.0"},appCapabilities:{}})
.then(()=>notify("ui/notifications/initialized")).catch(()=>{})}`

const uiReceiptHTML = `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Memtwig receipt</title><style>` + uiSharedCSS + `</style></head><body><main>
<h1><span class="dot"></span>Saved to Memtwig</h1><div id="sum" class="muted">Waiting for the result…</div><div id="items"></div>
</main><script>` + uiBridgeJS + `
function render(r){const d=sc(r),items=d.items||[],sum=document.getElementById("sum"),box=document.getElementById("items");
box.textContent="";sum.textContent=(d.saved||0)+" saved · "+(d.duplicates||0)+" already known"+(d.failed?" · "+d.failed+" failed":"");
items.forEach(it=>{const c=el("div","card"),row=el("div","row");row.appendChild(el("span","badge "+(it.status||""),it.status||""));
row.appendChild(el("span","badge",it.kind||"note"));if(it.id){const a=el("a",null,it.id);a.onclick=()=>openLink(it.url);row.appendChild(a)}
c.appendChild(row);if(it.also&&it.also.length)c.appendChild(el("div","muted","also: "+it.also.join(", ")));
if(it.error)c.appendChild(el("div","error",it.error));if(it.notes&&it.notes.length)c.appendChild(el("div","muted",it.notes.join(" · ")));
if(it.undo_url){const u=el("a",null,"Undo");u.onclick=()=>openLink(it.undo_url);c.appendChild(u)}box.appendChild(c)})}
on("ui/notifications/tool-result",render);start("memtwig-receipt");
</script></body></html>`

const uiExplorerHTML = `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Memtwig explorer</title><style>` + uiSharedCSS + `</style></head><body><main>
<h1><span class="dot"></span>Memory explorer</h1><input id="q" type="search" placeholder="Search your memory…" autocomplete="off">
<div id="status" class="muted" style="margin-top:6px"></div><div id="results"></div><div id="note"></div>
</main><script>` + uiBridgeJS + `
const $=id=>document.getElementById(id);let t=null;
function show(results){const box=$("results");box.textContent="";$("note").textContent="";
if(!results.length){$("status").textContent="No matches.";return}$("status").textContent=results.length+" result(s)";
results.forEach(r=>{const c=el("div","card"),row=el("div","row"),a=el("a",null,r.title||r.id);a.onclick=()=>openNote(r.id);row.appendChild(a);
if(r.topic)row.appendChild(el("span","badge",r.topic));if(r.updated_at)row.appendChild(el("span","muted",String(r.updated_at).slice(0,10)));
c.appendChild(row);c.appendChild(el("div","muted",r.text||""));box.appendChild(c)})}
function search(q){if(!q.trim()){$("results").textContent="";$("status").textContent="";return}$("status").textContent="Searching…";
rpc("tools/call",{name:"search",arguments:{query:q,limit:8}}).then(r=>show(sc(r).results||[])).catch(e=>{$("status").textContent="Search failed: "+e.message})}
function openNote(id){$("status").textContent="Opening "+id+"…";rpc("tools/call",{name:"fetch",arguments:{id}}).then(r=>{const d=sc(r),c=el("div","card");
const a=el("a",null,d.title||id);a.onclick=()=>openLink(d.url);c.appendChild(a);c.appendChild(el("pre",null,d.text||""));
$("note").textContent="";$("note").appendChild(c);$("status").textContent=""}).catch(e=>{$("status").textContent="Open failed: "+e.message})}
$("q").addEventListener("input",e=>{clearTimeout(t);t=setTimeout(()=>search(e.target.value),300)});
on("ui/notifications/tool-input",p=>{const q=p&&p.arguments&&p.arguments.query;if(q){$("q").value=q}});
on("ui/notifications/tool-result",r=>{const d=sc(r);if(d.results)show(d.results)});start("memtwig-explorer");
</script></body></html>`

func uiResourceMeta() map[string]any {
	return map[string]any{"ui": map[string]any{
		"prefersBorder": true,
		"csp":           map[string]any{"connectDomains": []string{}, "resourceDomains": []string{}},
	}}
}

func cloudUIResources() []map[string]any {
	return []map[string]any{
		{
			"uri":         UIReceiptURI,
			"name":        "memtwig-receipt",
			"title":       "Memory Receipt",
			"description": "Inline receipt for remember: what was saved, where, and an undo link.",
			"mimeType":    MCPAppMimeType,
			"_meta":       uiResourceMeta(),
		},
		{
			"uri":         UIExplorerURI,
			"name":        "memtwig-explorer",
			"title":       "Memory Explorer",
			"description": "Search and read the user's memory notes inline.",
			"mimeType":    MCPAppMimeType,
			"_meta":       uiResourceMeta(),
		},
	}
}

func readCloudUIResource(uri string) ([]map[string]any, bool) {
	var html string
	switch uri {
	case UIReceiptURI:
		html = uiReceiptHTML
	case UIExplorerURI:
		html = uiExplorerHTML
	default:
		return nil, false
	}
	return []map[string]any{{
		"uri":      uri,
		"mimeType": MCPAppMimeType,
		"text":     html,
		"_meta":    uiResourceMeta(),
	}}, true
}
