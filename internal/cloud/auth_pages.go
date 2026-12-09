package cloud

// Shared chrome and stylesheet for server-rendered auth/OAuth/staging pages.
// Pure HTML + inline CSS + inline SVG so CSP stays strict:
// default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'
//
// Layout mirrors the Cloud portal onboarding (cloud/web OnboardingView): dark midnight
// canvas, an inset dawn-amber "lava lamp" glow panel on the left (compact top strip on
// mobile) and the working column on the right. No web fonts, no images, no JS.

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
  color-scheme:dark;
  --bg:#050507;
  --surface:#111214;
  --raised:#16161a;
  --fg:#f4f4f5;
  --body:#d4d4d8;
  --subtle:#a1a1aa;
  --faint:#71717a;
  --line:rgba(255,255,255,.08);
  --line-strong:rgba(255,255,255,.12);
  --brand:#e8a962;
  --brand-dot:#e8a962;
  --brand-soft:rgba(232,169,98,.15);
  --ring:rgba(232,169,98,.45);
  --warn:#f0b454;
  --warn-bg:rgba(240,180,84,.08);
  --warn-line:rgba(240,180,84,.24);
  --err:#f4a493;
  --err-bg:rgba(240,96,79,.08);
  --err-line:rgba(240,96,79,.24);
}
*{box-sizing:border-box}
html,body{margin:0;min-height:100%}
body{
  font-family:ui-sans-serif,system-ui,-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,"Helvetica Neue",Arial,sans-serif;
  font-size:14px;
  line-height:1.5;
  background:var(--bg);
  color:var(--fg);
  -webkit-font-smoothing:antialiased;
  -moz-osx-font-smoothing:grayscale;
  text-rendering:optimizeLegibility;
}
a{color:inherit}

/* ---------- shell ---------- */
.shell{min-height:100vh;min-height:100dvh;display:flex;flex-direction:column}
.aside-wrap{flex-shrink:0;padding:12px 12px 0}
.main{flex:1;display:flex;flex-direction:column;min-width:0}
.main-body{flex:1;display:flex;justify-content:center;align-items:flex-start;padding:32px 20px 24px}
@media (min-width:1024px){
  .shell{display:grid;grid-template-columns:1fr 1fr;height:100vh;height:100dvh}
  .aside-wrap{padding:16px;height:100%}
  .main{overflow-y:auto}
  .main-body{align-items:center;padding:48px 48px 24px}
}

/* ---------- dawn glow panel (ported from .onboarding-glow-panel) ---------- */
.glow-panel{
  position:relative;
  isolation:isolate;
  overflow:hidden;
  border-radius:20px;
  min-height:96px;
  padding:16px 18px;
  display:flex;
  flex-direction:column;
  justify-content:space-between;
  color:#fff;
  background-color:#090b0f;
  background-image:linear-gradient(180deg,#2a1d12 0%,#1b2636 34%,#090b0f 66%,#090b0f 100%);
}
.glow-panel::before{
  content:"";
  position:absolute;
  inset:0;
  z-index:1;
  pointer-events:none;
  background:linear-gradient(180deg,rgba(9,11,15,0) 0%,rgba(9,11,15,.12) 60%,rgba(9,11,15,.5) 100%);
}
.glow-panel::after{
  content:"";
  position:absolute;
  inset:0;
  z-index:2;
  pointer-events:none;
  border-radius:inherit;
  box-shadow:inset 0 0 0 1px rgba(255,255,255,.06);
}
@media (min-width:1024px){
  .glow-panel{
    height:100%;
    padding:28px 40px 56px;
    background-image:linear-gradient(180deg,#2a1d12 0%,#1b2636 34%,#090b0f 66%,#090b0f 100%);
  }
  .glow-panel::before{
    background:linear-gradient(180deg,rgba(9,11,15,0) 0%,rgba(9,11,15,0) 46%,rgba(9,11,15,.78) 62%,rgba(9,11,15,.97) 76%,#090b0f 88%);
  }
}
.orb{
  position:absolute;
  z-index:0;
  pointer-events:none;
  border-radius:9999px;
  will-change:transform,opacity;
  backface-visibility:hidden;
}
.orb-a{top:-6%;left:-14%;width:78%;height:40%;
  background:radial-gradient(ellipse at 50% 50%,rgba(250,214,160,.95) 0%,rgba(232,169,98,.7) 36%,transparent 72%);
  filter:blur(22px);animation:lava-a 13s ease-in-out -4s infinite}
.orb-b{top:14%;right:-20%;width:74%;height:38%;
  background:radial-gradient(ellipse at 50% 50%,rgba(240,190,120,.85) 0%,rgba(214,140,69,.6) 38%,transparent 72%);
  filter:blur(24px);animation:lava-b 16s ease-in-out -9s infinite}
.orb-c{top:26%;left:4%;width:66%;height:34%;
  background:radial-gradient(ellipse at 50% 50%,rgba(232,169,98,.88) 0%,rgba(214,140,69,.6) 40%,transparent 72%);
  filter:blur(26px);animation:lava-c 10.5s ease-in-out -2s infinite}
.orb-d{top:0;left:30%;width:52%;height:28%;
  background:radial-gradient(ellipse at 50% 50%,rgba(255,232,196,.8) 0%,rgba(232,169,98,.5) 40%,transparent 72%);
  filter:blur(20px);animation:lava-d 9s ease-in-out -6s infinite}
@media (max-width:1023.98px){
  .orb-a,.orb-b,.orb-c,.orb-d{height:90%;filter:blur(18px)}
  .orb-b{top:-10%}
  .orb-c{top:10%}
}
@keyframes lava-a{
  0%{transform:translate3d(0%,6%,0) rotate(0deg) scale(1,1);opacity:.9}
  25%{transform:translate3d(34%,38%,0) rotate(14deg) scale(.86,1.34);opacity:1}
  50%{transform:translate3d(58%,82%,0) rotate(-8deg) scale(1.28,.82);opacity:.85}
  75%{transform:translate3d(18%,52%,0) rotate(-18deg) scale(.92,1.22);opacity:1}
  100%{transform:translate3d(0%,6%,0) rotate(0deg) scale(1,1);opacity:.9}
}
@keyframes lava-b{
  0%{transform:translate3d(0%,40%,0) rotate(0deg) scale(1.08,.9);opacity:.85}
  22%{transform:translate3d(-30%,8%,0) rotate(-12deg) scale(.82,1.32);opacity:1}
  52%{transform:translate3d(-64%,-6%,0) rotate(10deg) scale(1.24,.86);opacity:.9}
  78%{transform:translate3d(-26%,54%,0) rotate(16deg) scale(.9,1.26);opacity:1}
  100%{transform:translate3d(0%,40%,0) rotate(0deg) scale(1.08,.9);opacity:.85}
}
@keyframes lava-c{
  0%{transform:translate3d(-8%,30%,0) rotate(0deg) scale(1.1,.88);opacity:.8}
  33%{transform:translate3d(30%,-26%,0) rotate(-16deg) scale(.84,1.36);opacity:1}
  66%{transform:translate3d(62%,14%,0) rotate(12deg) scale(1.22,.9);opacity:.92}
  100%{transform:translate3d(-8%,30%,0) rotate(0deg) scale(1.1,.88);opacity:.8}
}
@keyframes lava-d{
  0%{transform:translate3d(-24%,10%,0) rotate(0deg) scale(1,1);opacity:.75}
  30%{transform:translate3d(8%,96%,0) rotate(20deg) scale(.8,1.4);opacity:1}
  60%{transform:translate3d(40%,58%,0) rotate(-10deg) scale(1.26,.84);opacity:.9}
  100%{transform:translate3d(-24%,10%,0) rotate(0deg) scale(1,1);opacity:.75}
}

/* ---------- panel content ---------- */
.panel-top{position:relative;z-index:3;display:flex;align-items:center;justify-content:space-between;gap:12px}
.brand{display:inline-flex;align-items:center;gap:10px;min-width:0}
.brand .mark{width:24px;height:24px;flex-shrink:0}
.brand-name{font-size:15px;font-weight:500;letter-spacing:-.015em;color:#fff;white-space:nowrap}
.panel-bottom{position:relative;z-index:3;display:none}
@media (min-width:1024px){
  .panel-bottom{display:flex;flex-direction:column;align-items:center;text-align:center;width:100%;max-width:340px;margin:0 auto}
}
.panel-line{margin:28px 0 0;font-size:20px;line-height:1.35;font-weight:400;letter-spacing:-.015em;color:rgba(255,255,255,.88);text-wrap:balance}
.panel-sub{margin:10px 0 0;font-size:14px;line-height:1.6;color:rgba(255,255,255,.58);text-wrap:balance}

.glass{
  display:flex;align-items:center;justify-content:center;
  background:linear-gradient(180deg,rgba(255,255,255,.1),rgba(255,255,255,.04));
  border:1px solid rgba(255,255,255,.12);
  box-shadow:inset 0 1px 0 rgba(255,255,255,.08),0 16px 40px -16px rgba(0,0,0,.6);
  -webkit-backdrop-filter:blur(14px);
  backdrop-filter:blur(14px);
}
.hs{display:flex;align-items:center;justify-content:center;width:100%}
.hs-node{display:flex;flex-direction:column;align-items:center;gap:12px;width:112px;min-width:0}
.hs-tile{width:72px;height:72px;border-radius:16px}
.hs-tile .mark{width:36px;height:36px}
.hs-tile .client-icon{width:34px;height:34px}
.hs-name{max-width:100%;font-size:13px;color:rgba(255,255,255,.66);white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.hs-link{display:flex;align-items:center;gap:8px;flex:1;max-width:120px;margin-bottom:29px;color:rgba(255,255,255,.55)}
.hs-link svg{width:16px;height:16px;flex-shrink:0}
.hs-line{
  position:relative;flex:1;height:1px;overflow:hidden;
  background:linear-gradient(90deg,rgba(255,255,255,.08),rgba(255,255,255,.22),rgba(255,255,255,.08));
}
.hs-line::after{
  content:"";position:absolute;top:0;left:-40%;width:40%;height:1px;
  background:linear-gradient(90deg,transparent,#e8a962,transparent);
  animation:hs-flow 2.8s cubic-bezier(.4,0,.2,1) infinite;
}
.hs-line+svg+.hs-line::after{animation-direction:reverse}
@keyframes hs-flow{to{left:100%}}
.hs-mini{display:inline-flex;align-items:center;gap:6px;height:32px;padding:0 8px;border-radius:8px;color:rgba(255,255,255,.6)}
.hs-mini .mark,.hs-mini .client-icon{width:16px;height:16px}
.hs-mini .arrows{width:12px;height:12px}
@media (min-width:1024px){.hs-mini{display:none}}
.client-icon{display:block;color:#fff}
.solo-tile{width:72px;height:72px;border-radius:16px}
.solo-tile .mark{width:36px;height:36px}

/* ---------- working column ---------- */
.box{width:100%;max-width:400px}
.box-wide{max-width:400px}
h1{margin:0;font-size:28px;line-height:1.2;font-weight:500;letter-spacing:-.025em;color:var(--fg);overflow-wrap:anywhere}
@media (min-width:1024px){h1{font-size:30px}}
p.lead{margin:10px 0 0;font-size:15px;line-height:1.6;color:var(--subtle);overflow-wrap:anywhere}
p.note{margin:16px 0 0;font-size:13px;line-height:1.55;color:var(--faint)}
form{margin-top:28px}
label{display:block;font-size:13px;font-weight:500;color:var(--body);margin-bottom:8px}
input[type="email"],input[type="text"]{
  width:100%;height:44px;padding:0 12px;margin-bottom:16px;
  font:inherit;font-size:15px;color:var(--fg);
  background:var(--surface);
  border:1px solid var(--line-strong);
  border-radius:8px;outline:none;
  transition:border-color .15s,box-shadow .15s;
}
input::placeholder{color:var(--faint)}
input[type="email"]:focus,input[type="text"]:focus{border-color:var(--ring);box-shadow:0 0 0 3px var(--brand-soft)}
button{
  display:inline-flex;align-items:center;justify-content:center;
  width:100%;height:44px;padding:0 16px;
  font:inherit;font-size:15px;font-weight:500;letter-spacing:-.005em;
  border-radius:8px;cursor:pointer;
  transition:background-color .15s,border-color .15s,color .15s,transform .1s;
}
button:active{transform:translateY(.5px)}
button:focus-visible{outline:2px solid var(--ring);outline-offset:2px}
button.primary{border:1px solid transparent;background:#fff;color:#09090b}
button.primary:hover{background:rgba(255,255,255,.88)}
button.secondary{border:1px solid var(--line-strong);background:transparent;color:rgba(255,255,255,.9)}
button.secondary:hover{background:rgba(255,255,255,.05);border-color:rgba(255,255,255,.18)}
.actions{display:flex;flex-direction:column;gap:10px}
.actions-row{display:flex;gap:10px}
.actions-row button{flex:1}
code{
  font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;
  font-size:12.5px;padding:1px 6px;border-radius:4px;
  background:rgba(255,255,255,.06);color:var(--body);overflow-wrap:anywhere;
}

/* callouts */
.banner{display:block}
.banner,.caution{
  padding:12px 14px;border-radius:8px;
  background:var(--warn-bg);border:1px solid var(--warn-line);
  font-size:13px;line-height:1.5;color:var(--body);
}
.banner strong{color:var(--warn);font-weight:500}
.caution{display:flex;gap:10px;align-items:flex-start;margin-top:24px}
.caution svg{width:16px;height:16px;flex-shrink:0;margin-top:1px;color:var(--warn)}
.caution-text{display:flex;flex-direction:column;gap:2px;min-width:0}
.caution-title{color:var(--warn);font-weight:500}
.alert{
  display:flex;gap:10px;align-items:flex-start;margin:16px 0 0;
  padding:12px 14px;border-radius:8px;
  background:var(--err-bg);border:1px solid var(--err-line);
  font-size:13px;line-height:1.5;color:var(--err);
}
.alert-dot{display:none}

/* structured sheet */
.details,.sheet{
  margin-top:24px;
  background:var(--surface);
  border:1px solid var(--line);
  border-radius:8px;
  box-shadow:inset 0 1px 0 rgba(255,255,255,.03);
}
.detail-row,.row{display:flex;gap:16px;padding:13px 16px;align-items:flex-start}
.detail-row+.detail-row,.row+.row{border-top:1px solid var(--line)}
.detail-label,.row-label{flex:0 0 96px;font-size:13px;line-height:20px;color:var(--faint)}
.detail-val,.row-val{flex:1;min-width:0;font-size:14px;line-height:20px;color:var(--fg);overflow-wrap:anywhere}
.row-split{display:flex;align-items:baseline;justify-content:space-between;gap:12px}
.row-host{min-width:0;overflow-wrap:anywhere}
.verified-label{flex-shrink:0;font-size:12.5px;color:var(--brand)}
.perm-list{list-style:none;margin:0;padding:0;display:flex;flex-direction:column;gap:8px}
.perm-item{display:flex;gap:10px;align-items:flex-start;color:var(--fg)}
.perm-item svg{flex-shrink:0;width:14px;height:14px;margin-top:3px;color:var(--brand)}
@media (max-width:359.98px){
  .detail-row,.row{flex-direction:column;gap:4px}
  .detail-label,.row-label{flex-basis:auto}
}

/* footer */
.foot{display:flex;justify-content:center;gap:20px;padding:20px 20px 28px;font-size:12.5px;color:var(--faint)}
.foot a{text-decoration:none;transition:color .15s}
.foot a:hover{color:var(--subtle)}

@media (prefers-reduced-motion:reduce){
  .orb,.hs-line::after{animation:none}
}
</style>`

// memtwigMark is the twig brand mark (same geometry as site/public/favicon.svg).
const memtwigMark = `<svg class="mark" viewBox="0 0 64 64" fill="none" aria-hidden="true"><rect width="64" height="64" rx="14" fill="#1B2636"/><path d="M15 44.5V28C15 23 18.8 19.5 23.5 19.5C28.2 19.5 32 23 32 28V44.5" stroke="#F6F3EC" stroke-width="5.2" stroke-linecap="round"/><path d="M32 28C32 23 35.8 19.5 40.5 19.5C45.2 19.5 49 23 49 28V35" stroke="#F6F3EC" stroke-width="5.2" stroke-linecap="round"/><circle cx="49" cy="43.8" r="4.2" fill="#E8A962"/></svg>`

// authShellStart opens the split shell and the glow panel up to (and inside) .panel-top.
// Callers append their panel content, then authShellMain.
const authShellStart = `<div class="shell">
<div class="aside-wrap">
<aside class="glow-panel">
  <div class="orb orb-c" aria-hidden="true"></div>
  <div class="orb orb-a" aria-hidden="true"></div>
  <div class="orb orb-b" aria-hidden="true"></div>
  <div class="orb orb-d" aria-hidden="true"></div>
  <div class="panel-top">
    <span class="brand">` + memtwigMark + `<span class="brand-name">Memtwig Cloud</span></span>`

// authShellMain closes the glow panel and opens the working column.
const authShellMain = `
</aside>
</div>
<main class="main">
<div class="main-body">`

// authPanelGeneric is the left panel body for pages without a client handshake.
const authPanelGeneric = `
  </div>
  <div class="panel-bottom">
    <div class="glass solo-tile">` + memtwigMark + `</div>
    <p class="panel-line">Your memory lives in a Markdown vault you own.</p>
  </div>`

const authPageHeader = authShellStart + authPanelGeneric + authShellMain

const authPageFooter = `
</div>
<footer class="foot">
  <a href="https://memtwig.com/cloud">memtwig.com</a>
  <a href="https://memtwig.com/privacy">Privacy</a>
</footer>
</main>
</div>`
