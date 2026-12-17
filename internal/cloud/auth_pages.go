package cloud

// Shared chrome and stylesheet for server-rendered auth/OAuth/staging pages.
// Pure HTML + inline CSS, no JS, no web fonts. CSP stays strict:
// default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; form-action ...; frame-ancestors 'none'
// (img-src 'self' only admits the first-party mascot renders served by this binary).
//
// Visual language mirrors the cloud dashboard sign-in (cloud/web/src/views/SignIn.tsx)
// so app.memtwig.com and /login read as twins: on the left an inset warm-paper
// ambient card (.glow-panel, 28px radius on desktop, a compact rounded banner on
// mobile) lit by slow sunlit amber orbs behind a frosted hairline, holding the brand
// lockup, the 3D Memtwig mascot with its mini-bots (/auth-mascot.webp, or the
// handshake scene /auth-connect.webp on OAuth consent), an editorial headline and
// three refined pill tags; on the right a crisp white 24px card with a warm hairline,
// #1B2636 navy primary actions, #E8A962/#8F5212 amber accents and sage/terracotta
// semantic tones. The mascot renders sit on pure white and are multiply-blended, so
// they float in the ambient light with no rectangular seam.

// authPageIcons declares transparent RGBA PNG favicons before SVG so crawlers and
// favicon proxies pick a pre-rasterized transparent PNG instead of flattening SVG on white.
const authPageIcons = `<link rel="icon" type="image/png" sizes="48x48" href="/favicon-48x48.png">
<link rel="icon" type="image/png" sizes="32x32" href="/favicon-32x32.png">
<link rel="icon" type="image/png" sizes="192x192" href="/favicon-192x192.png">
<link rel="icon" type="image/svg+xml" href="/favicon.svg">
<link rel="shortcut icon" href="/favicon.ico">
<link rel="apple-touch-icon" sizes="180x180" href="/apple-touch-icon.png">`

const authPageStyle = `<style>
:root{
  color-scheme:light;
  --canvas:#f6f3ec;
  --surface:#ffffff;
  --fg:#1b2636;
  --body:#364253;
  --subtle:#4b5869;
  --faint:#6b7788;
  --line:rgba(27,38,54,.08);
  --input:rgba(27,38,54,.13);
  --amber:#e8a962;
  --brand:#8f5212;
  --brand-soft:rgba(232,169,98,.16);
  --ring:rgba(232,169,98,.6);
  --sage:#4d7c5f;
  --sage-soft:rgba(77,124,95,.12);
  --terracotta:#c85a42;
  --terracotta-ink:#a8342a;
  --terracotta-soft:rgba(200,90,66,.08);
  --shadow-card:0 1px 2px rgba(27,38,54,.04),0 8px 28px rgba(27,38,54,.05),0 32px 64px -32px rgba(27,38,54,.12);
}
*{box-sizing:border-box}
html,body{margin:0;min-height:100%}
body{
  font-family:ui-sans-serif,system-ui,-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,"Helvetica Neue",Arial,sans-serif;
  font-size:14px;line-height:1.5;color:var(--fg);background:var(--canvas);
  -webkit-font-smoothing:antialiased;-moz-osx-font-smoothing:grayscale;text-rendering:optimizeLegibility;
}
a{color:inherit}

/* ---------- shell ---------- */
.shell{min-height:100vh;min-height:100dvh;display:flex;flex-direction:column}
.aside-wrap{flex-shrink:0;padding:12px 12px 0}
.main{flex:1;display:flex;flex-direction:column;min-width:0}
.main-body{flex:1;display:flex;flex-direction:column;align-items:center;justify-content:flex-start;padding:20px 16px 28px}
@media (min-width:640px){.aside-wrap{padding:16px 16px 0}.main-body{padding:28px 24px 32px}}
@media (min-width:1024px){
  .shell{display:grid;grid-template-columns:minmax(0,1.04fr) minmax(0,1fr);height:100vh;height:100dvh}
  .aside-wrap{padding:18px;height:100%}
  .main{overflow-y:auto}
  .main-body{justify-content:center;padding:48px 40px 28px}
}
.work-inner{width:100%;max-width:420px}

/* ---------- inset warm ambient card (left) ---------- */
.glow-panel{
  position:relative;isolation:isolate;overflow:hidden;
  display:flex;flex-direction:column;
  border-radius:22px;padding:14px 16px 12px;color:var(--fg);
  background-color:#f2ebde;
  background-image:linear-gradient(160deg,#f3ebdc 0%,#f8f3ea 50%,#efe6d6 100%);
  box-shadow:0 1px 2px rgba(27,38,54,.04),0 22px 48px -34px rgba(143,82,18,.4);
}
/* ambient layers sit at negative z-index inside the isolated card, so the content
   above them creates no stacking context and the mascot blends with the glow */
.glow-panel::before{
  content:"";position:absolute;inset:0;z-index:-1;pointer-events:none;
  background-image:radial-gradient(rgba(143,82,18,.1) 1px,transparent 1px);
  background-size:20px 20px;
  -webkit-mask-image:radial-gradient(ellipse 70% 66% at 50% 46%,rgba(0,0,0,.5) 0%,rgba(0,0,0,.12) 60%,transparent 90%);
  mask-image:radial-gradient(ellipse 70% 66% at 50% 46%,rgba(0,0,0,.5) 0%,rgba(0,0,0,.12) 60%,transparent 90%);
}
/* delicate frosted rim: a bright inner highlight over a warm hairline */
.glow-panel::after{
  content:"";position:absolute;inset:0;z-index:4;pointer-events:none;border-radius:inherit;
  box-shadow:inset 0 0 0 1px rgba(143,82,18,.1),inset 0 1px 0 1px rgba(255,255,255,.75),inset 0 0 0 2px rgba(255,255,255,.28);
}
@media (min-width:640px){.glow-panel{padding:16px 20px 14px}}
@media (min-width:1024px){
  .glow-panel{height:100%;border-radius:28px;padding:30px 40px 40px;
    background-image:linear-gradient(168deg,#f2e9d9 0%,#f8f3ea 46%,#efe6d5 100%)}
}
.amb{position:absolute;z-index:-2;pointer-events:none;border-radius:9999px;will-change:transform,opacity;backface-visibility:hidden}
.amb-a{top:-12%;left:-16%;width:80%;height:48%;
  background:radial-gradient(ellipse at 50% 50%,rgba(244,196,130,.62) 0%,rgba(232,169,98,.3) 40%,transparent 72%);
  filter:blur(30px);animation:lava-a 15s ease-in-out -4s infinite}
.amb-b{top:16%;right:-20%;width:74%;height:46%;
  background:radial-gradient(ellipse at 50% 50%,rgba(232,169,98,.46) 0%,rgba(212,145,68,.2) 42%,transparent 74%);
  filter:blur(34px);animation:lava-b 18s ease-in-out -9s infinite}
.amb-c{bottom:4%;left:6%;width:72%;height:42%;
  background:radial-gradient(ellipse at 50% 50%,rgba(255,252,246,.85) 0%,rgba(250,244,234,.4) 45%,transparent 74%);
  filter:blur(26px);animation:lava-c 13s ease-in-out -2s infinite}
.amb-d{top:30%;left:20%;width:60%;height:38%;
  background:radial-gradient(ellipse at 50% 50%,rgba(245,214,168,.5) 0%,rgba(250,232,204,.22) 45%,transparent 74%);
  filter:blur(28px);animation:lava-d 11s ease-in-out -6s infinite}
@media (max-width:1023.98px){
  .amb-a,.amb-b,.amb-c,.amb-d{height:110%;filter:blur(22px)}
  .amb-b{top:-24%}
  .amb-c{bottom:-26%}
}
@keyframes lava-a{0%,100%{transform:translate3d(0,6%,0) scale(1,1);opacity:.85}25%{transform:translate3d(22%,24%,0) scale(.92,1.18);opacity:1}50%{transform:translate3d(38%,46%,0) scale(1.14,.9);opacity:.8}75%{transform:translate3d(12%,32%,0) scale(.95,1.12);opacity:.95}}
@keyframes lava-b{0%,100%{transform:translate3d(0,26%,0) scale(1.05,.93);opacity:.8}25%{transform:translate3d(-20%,8%,0) scale(.88,1.2);opacity:1}55%{transform:translate3d(-40%,-4%,0) scale(1.15,.9);opacity:.85}80%{transform:translate3d(-16%,36%,0) scale(.93,1.15);opacity:.95}}
@keyframes lava-c{0%,100%{transform:translate3d(-6%,16%,0) scale(1.05,.93);opacity:.82}33%{transform:translate3d(20%,-14%,0) scale(.9,1.2);opacity:1}66%{transform:translate3d(38%,8%,0) scale(1.14,.93);opacity:.9}}
@keyframes lava-d{0%,100%{transform:translate3d(-14%,6%,0) scale(1,1);opacity:.72}30%{transform:translate3d(8%,38%,0) scale(.88,1.22);opacity:.95}60%{transform:translate3d(26%,22%,0) scale(1.15,.9);opacity:.82}}

.panel-top{position:relative;display:flex;align-items:center;gap:10px}
.brand-tile{
  display:flex;align-items:center;justify-content:center;flex-shrink:0;
  width:34px;height:34px;border-radius:10px;background:#1b2636;color:#f6f3ec;
  box-shadow:inset 0 1px 0 rgba(255,255,255,.14),0 4px 12px -4px rgba(27,38,54,.45);
}
.brand-tile .monogram{width:21px;height:21px}
.brand-name{font-size:17px;font-weight:600;letter-spacing:-.02em;color:var(--fg)}
.brand-tag{
  padding:2px 8px;border-radius:999px;border:1px solid rgba(143,82,18,.14);background:rgba(255,255,255,.66);
  font-size:11px;font-weight:500;letter-spacing:.06em;text-transform:uppercase;color:var(--brand);
}
.panel-body{position:relative;flex:1;display:flex;flex-direction:column;align-items:center;justify-content:center;text-align:center}

/* the 3D mascot: the render's paper backdrop is normalised to pure white, so
   multiply blending lets the ambient light show through it with no edge at all
   and the frosted shell picks up the card's warm glow */
.mascot{display:block;height:auto;max-width:100%;margin:0 auto;mix-blend-mode:multiply;user-select:none;-webkit-user-drag:none;animation:mascot-float 7s ease-in-out infinite}
.mascot-hero{width:176px;margin:0 auto}
.mascot-connect{width:236px;margin:4px auto 4px}
@media (min-width:640px){.mascot-hero{width:196px}.mascot-connect{width:272px}}
@media (min-width:1024px){
  .mascot-hero{width:min(400px,100%,45vh);margin:0 auto}
  .mascot-connect{width:min(440px,100%,50vh);margin:0 auto 10px}
}
@keyframes mascot-float{0%,100%{transform:translateY(0)}50%{transform:translateY(-8px)}}

/* frosted connection pill (OAuth consent) */
.link-pill{
  display:inline-flex;align-items:center;gap:8px;max-width:100%;margin:2px auto 2px;
  padding:5px 12px 5px 6px;border-radius:999px;
  background:rgba(255,255,255,.72);border:1px solid rgba(255,255,255,.9);
  box-shadow:0 0 0 1px rgba(143,82,18,.08),0 8px 20px -14px rgba(143,82,18,.5),inset 0 1px 0 #ffffff;
  -webkit-backdrop-filter:blur(12px);backdrop-filter:blur(12px);
  font-size:13px;font-weight:500;color:var(--fg);
}
.lp-mark{display:flex;align-items:center;justify-content:center;flex-shrink:0;width:22px;height:22px;border-radius:7px;background:#1b2636;color:#f6f3ec}
.lp-mark .monogram{width:14px;height:14px}
.lp-knot{display:flex;color:var(--brand)}
.lp-knot svg{width:14px;height:14px}
.lp-client{display:flex;flex-shrink:0}
.lp-client .client-icon{width:16px;height:16px}
.lp-name{min-width:0;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.client-icon{display:block;color:var(--fg)}

/* editorial pitch (desktop only, like the dashboard) */
.pitch{display:none}
@media (min-width:1024px){.pitch{display:flex;flex-direction:column;align-items:center;max-width:480px}}
.pitch-title{margin:22px 0 0;font-size:38px;line-height:1.06;font-weight:600;letter-spacing:-.035em;color:var(--fg);text-wrap:balance}
.pitch-title span{color:var(--brand)}
@media (min-width:1280px){.pitch-title{font-size:44px}}
.pitch-sub{margin:14px 0 0;max-width:400px;font-size:15.5px;line-height:1.6;color:var(--subtle);text-wrap:balance}
.pills{display:flex;flex-wrap:wrap;justify-content:center;gap:8px;margin:24px 0 0;padding:0;list-style:none}
.pill{
  display:inline-flex;align-items:center;gap:8px;padding:6px 14px 6px 12px;border-radius:999px;
  border:1px solid rgba(255,255,255,.9);background:rgba(255,255,255,.72);
  font-size:13px;font-weight:500;color:var(--fg);
  box-shadow:0 0 0 1px rgba(143,82,18,.07),0 6px 18px -12px rgba(143,82,18,.45),inset 0 1px 0 #ffffff;
  -webkit-backdrop-filter:blur(12px);backdrop-filter:blur(12px);
}
.pill svg{width:16px;height:16px;flex-shrink:0}

/* ---------- working column (right) ---------- */
.box{
  width:100%;background:var(--surface);
  border:1px solid var(--line);border-radius:24px;
  padding:26px 22px;box-shadow:var(--shadow-card);
}
@media (min-width:640px){.box{padding:32px}}
.box-wide{max-width:none}
.icon-tile{
  display:flex;align-items:center;justify-content:center;width:44px;height:44px;margin-bottom:20px;
  border-radius:16px;background:var(--brand-soft);color:var(--brand);
}
.icon-tile svg{width:22px;height:22px}
h1{margin:0;font-size:28px;line-height:1.15;font-weight:600;letter-spacing:-.03em;color:var(--fg);overflow-wrap:anywhere}
p.lead{margin:10px 0 0;font-size:15px;line-height:1.6;color:var(--subtle);overflow-wrap:anywhere;text-wrap:pretty}
p.lead strong{color:var(--fg);font-weight:600}
p.note{margin:18px 0 0;font-size:13px;line-height:1.55;color:var(--faint)}
form{margin-top:28px}
label{display:block;font-size:14px;font-weight:500;color:var(--fg);margin-bottom:8px}
input[type="email"],input[type="text"]{
  width:100%;height:48px;padding:0 14px;margin-bottom:14px;
  font:inherit;font-size:15px;color:var(--fg);
  background:rgba(246,243,236,.6);
  border:1px solid var(--input);border-radius:12px;outline:none;
  transition:border-color .15s,box-shadow .15s,background-color .15s;
}
input::placeholder{color:var(--faint)}
input[type="email"]:focus,input[type="text"]:focus{background:var(--surface);border-color:rgba(212,145,68,.7);box-shadow:0 0 0 3px var(--ring)}
button{
  display:inline-flex;align-items:center;justify-content:center;gap:8px;
  width:100%;height:48px;padding:0 18px;margin:0;
  font:inherit;font-size:15px;font-weight:600;letter-spacing:-.01em;
  border-radius:12px;cursor:pointer;
  transition:background-color .15s,border-color .15s,color .15s,transform .1s,box-shadow .15s;
}
button:active{transform:translateY(.5px)}
button:focus-visible{outline:none;box-shadow:0 0 0 3px var(--ring)}
button.primary{
  margin-top:4px;border:1px solid transparent;background:#1b2636;color:#f6f3ec;
  box-shadow:inset 0 1px 0 rgba(255,255,255,.1),0 8px 20px -10px rgba(27,38,54,.5);
}
button.primary:hover{background:#26354c}
button.secondary{border:1px solid var(--input);background:var(--surface);color:var(--fg)}
button.secondary:hover{background:var(--canvas)}
.actions{display:flex;flex-direction:column;gap:10px}
.actions-row{display:flex;gap:10px}
.actions-row button{flex:1;margin-top:0}
code{
  font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;
  font-size:12.5px;padding:2px 6px;border-radius:6px;
  background:#f3efe7;color:var(--fg);overflow-wrap:anywhere;
}

/* callouts */
.banner{
  display:block;padding:12px 14px;border-radius:12px;
  background:var(--brand-soft);border:1px solid rgba(212,145,68,.3);
  font-size:13px;line-height:1.5;color:var(--body);
}
.banner strong{color:var(--brand);font-weight:600}
.caution{
  display:flex;gap:10px;align-items:flex-start;margin-top:20px;padding:12px 14px;border-radius:12px;
  background:var(--brand-soft);border:1px solid rgba(212,145,68,.3);
  font-size:13px;line-height:1.5;color:var(--body);
}
.caution svg{width:16px;height:16px;flex-shrink:0;margin-top:2px;color:var(--brand)}
.caution-text{display:flex;flex-direction:column;gap:2px;min-width:0}
.caution-title{color:var(--brand);font-weight:600}
.alert{
  display:flex;gap:10px;align-items:flex-start;margin:18px 0 0;
  padding:12px 14px;border-radius:12px;
  background:var(--terracotta-soft);border:1px solid rgba(200,90,66,.24);
  font-size:13px;line-height:1.5;color:var(--terracotta-ink);
}
.alert-dot{flex-shrink:0;width:6px;height:6px;margin-top:7px;border-radius:999px;background:var(--terracotta)}

/* structured sheet */
.details,.sheet{margin-top:24px;background:rgba(246,243,236,.55);border:1px solid var(--line);border-radius:16px}
.detail-row,.row{display:flex;gap:14px;padding:13px 16px;align-items:flex-start}
.detail-row+.detail-row,.row+.row{border-top:1px solid var(--line)}
.detail-label,.row-label{flex:0 0 96px;font-size:13px;line-height:20px;color:var(--faint)}
@media (max-width:479.98px){.detail-row,.row{gap:10px;padding:12px 14px}.detail-label,.row-label{flex-basis:82px}}
.detail-val,.row-val{flex:1;min-width:0;font-size:14px;line-height:20px;color:var(--fg);overflow-wrap:anywhere}
.row-split{display:flex;align-items:center;justify-content:space-between;gap:10px}
.row-host{min-width:0;overflow-wrap:anywhere;font-weight:500}
.verified-label{
  display:inline-flex;align-items:center;gap:5px;flex-shrink:0;
  font-size:11.5px;font-weight:600;color:var(--sage);background:var(--sage-soft);
  padding:2px 9px 2px 7px;border-radius:999px;
}
.verified-label::before{content:"";width:5px;height:5px;border-radius:999px;background:var(--sage)}
.perm-list{list-style:none;margin:0;padding:0;display:flex;flex-direction:column;gap:9px}
.perm-item{display:flex;gap:9px;align-items:flex-start;color:var(--fg)}
.perm-item svg{flex-shrink:0;width:14px;height:14px;margin-top:3px;color:var(--brand)}
@media (max-width:359.98px){
  .detail-row,.row{flex-direction:column;gap:4px}
  .detail-label,.row-label{flex-basis:auto}
}

/* footer */
.foot{display:flex;flex-wrap:wrap;align-items:center;justify-content:center;gap:4px 20px;margin-top:24px;font-size:12px;color:var(--faint)}
.foot a{text-decoration:none;border-radius:4px;transition:color .15s}
.foot a:hover{color:var(--subtle)}
.foot-dot{width:4px;height:4px;border-radius:999px;background:rgba(107,119,136,.5)}

@media (prefers-reduced-motion:reduce){
  .amb,.mascot{animation:none}
}
</style>`

// memtwigMonogram is the bare "m" monogram with the amber dot (same geometry as
// cloud/web BrandMark), drawn in currentColor so it sits on the navy brand tile.
const memtwigMonogram = `<svg class="monogram" viewBox="0 0 64 64" fill="none" aria-hidden="true"><path d="M13 46V27C13 21.5 17.2 17.5 22.5 17.5C27.8 17.5 32 21.5 32 27V46" stroke="currentColor" stroke-width="5.2" stroke-linecap="round"/><path d="M32 27C32 21.5 36.2 17.5 41.5 17.5C46.8 17.5 51 21.5 51 27V35.5" stroke="currentColor" stroke-width="5.2" stroke-linecap="round"/><circle cx="51" cy="45" r="4.4" fill="#E8A962"/></svg>`

// Pill glyphs (Markdown amber, MCP lavender, private vault / revoke sage).
const (
	pillMarkdown = `<svg viewBox="0 0 16 16" aria-hidden="true"><rect x=".75" y="3" width="14.5" height="10" rx="2.4" fill="#E8A962"/><path d="M3.4 10.4V5.6L5.3 7.8L7.2 5.6V10.4M10.9 5.6V10M9.2 8.4L10.9 10.1L12.6 8.4" fill="none" stroke="#FFFFFF" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round"/></svg>`
	pillMCP      = `<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M6 1.8V4.6M10 1.8V4.6" stroke="#8E84B8" stroke-width="1.5" stroke-linecap="round"/><path d="M3.6 4.6H12.4V7.4A4.4 4.4 0 0 1 3.6 7.4Z" fill="#8E84B8"/><path d="M8 11.8V14.4" stroke="#8E84B8" stroke-width="1.5" stroke-linecap="round"/></svg>`
	pillVault    = `<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M5.1 7V5.1A2.9 2.9 0 0 1 10.9 5.1V7" fill="none" stroke="#4D7C5F" stroke-width="1.5"/><rect x="2.8" y="6.6" width="10.4" height="7.8" rx="2.2" fill="#4D7C5F"/><circle cx="8" cy="10.4" r="1.1" fill="#FFFFFF"/></svg>`
	pillRevoke   = `<svg viewBox="0 0 16 16" fill="none" aria-hidden="true"><path d="M5.6 3.6L3 6.2L5.6 8.8" stroke="#4D7C5F" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"/><path d="M3.4 6.2H9.6A3.6 3.6 0 0 1 9.6 13.4H6.6" stroke="#4D7C5F" stroke-width="1.6" stroke-linecap="round"/></svg>`
)

// Public paths of the mascot renders shown inside the ambient card (see email_assets.go).
// The ?v= query busts long-lived caches whenever the artwork changes.
const (
	authMascotSrc  = authMascotPath + "?v=1"
	authConnectSrc = authConnectPath + "?v=1"
)

// authShellStart opens the split shell, the warm ambient card and its brand lockup,
// leaving .panel-body open. Callers append their visual + pitch, then authShellMain.
const authShellStart = `<div class="shell">
<div class="aside-wrap">
<aside class="glow-panel" aria-label="Memtwig Cloud">
  <div class="amb amb-c" aria-hidden="true"></div>
  <div class="amb amb-a" aria-hidden="true"></div>
  <div class="amb amb-b" aria-hidden="true"></div>
  <div class="amb amb-d" aria-hidden="true"></div>
  <header class="panel-top">
    <span class="brand-tile">` + memtwigMonogram + `</span>
    <span class="brand-name">memtwig</span>
    <span class="brand-tag">Cloud</span>
  </header>
  <div class="panel-body">`

// authShellMain closes the ambient card and opens the working column.
const authShellMain = `
  </div>
</aside>
</div>
<main class="main">
<div class="main-body">
<div class="work-inner">`

// authPanelGeneric is the ambient card body for pages without a client handshake.
const authPanelGeneric = `
    <img class="mascot mascot-hero" src="` + authMascotSrc + `" width="800" height="800" alt="" decoding="async" draggable="false">
    <div class="pitch">
      <p class="pitch-title">Everything you know, <span>in one calm place.</span></p>
      <p class="pitch-sub">Your notes stay plain Markdown, your AI chats remember what matters, and your vault stays yours.</p>
      <ul class="pills" aria-label="Highlights">
        <li class="pill">` + pillMarkdown + `Plain Markdown</li>
        <li class="pill">` + pillMCP + `MCP ready</li>
        <li class="pill">` + pillVault + `Private vault</li>
      </ul>
    </div>`

const authPageHeader = authShellStart + authPanelGeneric + authShellMain

const authPageFooter = `
<footer class="foot">
  <a href="https://memtwig.com/cloud">memtwig.com</a>
  <span class="foot-dot" aria-hidden="true"></span>
  <a href="https://memtwig.com/privacy">Privacy</a>
</footer>
</div>
</div>
</main>
</div>`

// Card glyphs for the login "sent" state and the magic-link confirmation page.
const (
	iconEnvelope = `<span class="icon-tile" aria-hidden="true"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="5.5" width="18" height="13" rx="2.6" fill="currentColor" fill-opacity=".16"/><path d="M3.8 7L12 12.6L20.2 7"/></svg></span>`
	iconKey      = `<span class="icon-tile" aria-hidden="true"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><circle cx="7.6" cy="12" r="4.8" fill="currentColor" fill-opacity=".16"/><path d="M12.4 12H21.2M17.6 12V15.4M21.2 12V14.6"/><circle cx="7.6" cy="12" r="1.2" fill="currentColor" stroke="none"/></svg></span>`
)
