package cloud

// Shared chrome and stylesheet for server-rendered auth/OAuth/staging pages.
// Pure HTML + inline CSS + inline SVG so CSP stays strict:
// default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'
//
// Visual language mirrors Memtwig v2 warm-paper (Tokens.swift, cloud/web SignIn):
// #F6F3EC paper canvas, a sunlit warm-paper optical panel on the left (compact top bar
// on mobile) with frosted glass tiles, and a crisp white 24px card on the right with
// #1B2636 navy primary actions and #E8A962/#8F5212 amber accents. No web fonts, no
// external images, no JS.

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
  --bg:#f6f3ec;
  --well:#efece4;
  --surface:#ffffff;
  --raised:#faf8f4;
  --fg:#1b2636;
  --body:#364253;
  --subtle:#4b5869;
  --faint:#6b7788;
  --line:rgba(27,38,54,.08);
  --line-strong:rgba(27,38,54,.14);
  --brand:#8f5212;
  --brand-dot:#e8a962;
  --brand-soft:rgba(232,169,98,.22);
  --ring:rgba(212,145,68,.55);
  --ok:#2d6a4f;
  --ok-bg:rgba(45,106,79,.1);
  --warn:#8f5212;
  --warn-bg:rgba(232,169,98,.14);
  --warn-line:rgba(212,145,68,.34);
  --err:#b23b29;
  --err-bg:rgba(217,107,87,.1);
  --err-line:rgba(217,107,87,.3);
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
.main-body{flex:1;display:flex;justify-content:center;align-items:flex-start;padding:24px 16px 24px}
@media (min-width:1024px){
  .shell{display:grid;grid-template-columns:1fr 1fr;height:100vh;height:100dvh}
  .aside-wrap{padding:18px;height:100%}
  .main{overflow-y:auto}
  .main-body{align-items:center;padding:48px 48px 24px}
}

/* ---------- warm optical panel ---------- */
.glow-panel{
  position:relative;
  isolation:isolate;
  overflow:hidden;
  border-radius:22px;
  min-height:76px;
  padding:14px 18px;
  display:flex;
  flex-direction:column;
  justify-content:space-between;
  color:var(--fg);
  background-color:var(--well);
  background-image:linear-gradient(160deg,#f2ede2 0%,#f6f3ec 54%,#ede7da 100%);
  box-shadow:inset 0 1px 0 rgba(255,255,255,.85);
}
.glow-panel::before{
  content:"";
  position:absolute;
  inset:0;
  z-index:1;
  pointer-events:none;
  background-image:radial-gradient(rgba(27,38,54,.09) 1px,transparent 1px);
  background-size:20px 20px;
  -webkit-mask-image:radial-gradient(ellipse 74% 72% at 50% 48%,rgba(0,0,0,.6) 0%,rgba(0,0,0,.15) 60%,transparent 90%);
  mask-image:radial-gradient(ellipse 74% 72% at 50% 48%,rgba(0,0,0,.6) 0%,rgba(0,0,0,.15) 60%,transparent 90%);
}
.glow-panel::after{
  content:"";
  position:absolute;
  inset:0;
  z-index:2;
  pointer-events:none;
  border-radius:inherit;
  box-shadow:inset 0 0 0 1px rgba(27,38,54,.08);
}
@media (min-width:1024px){
  .glow-panel{
    height:100%;
    border-radius:28px;
    padding:30px 40px 56px;
    background-image:linear-gradient(168deg,#f2ede1 0%,#f6f3ec 46%,#efe9dc 100%);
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
.orb-a{top:-10%;left:-14%;width:78%;height:46%;
  background:radial-gradient(ellipse at 50% 50%,rgba(244,200,140,.58) 0%,rgba(232,169,98,.3) 40%,transparent 72%);
  filter:blur(28px);animation:lava-a 14s ease-in-out -4s infinite}
.orb-b{top:18%;right:-18%;width:72%;height:44%;
  background:radial-gradient(ellipse at 50% 50%,rgba(232,169,98,.44) 0%,rgba(212,145,68,.2) 42%,transparent 74%);
  filter:blur(32px);animation:lava-b 17s ease-in-out -9s infinite}
.orb-c{bottom:8%;left:8%;width:68%;height:40%;
  background:radial-gradient(ellipse at 50% 50%,rgba(255,255,255,.78) 0%,rgba(246,243,236,.35) 45%,transparent 74%);
  filter:blur(26px);animation:lava-c 12s ease-in-out -2s infinite}
.orb-d{top:38%;left:24%;width:54%;height:34%;
  background:radial-gradient(ellipse at 50% 50%,rgba(232,169,98,.34) 0%,rgba(245,214,168,.18) 45%,transparent 74%);
  filter:blur(24px);animation:lava-d 10s ease-in-out -6s infinite}
@media (max-width:1023.98px){
  .orb-a,.orb-b,.orb-c,.orb-d{height:120%;filter:blur(22px)}
  .orb-b{top:-20%}
  .orb-c{bottom:-20%}
}
@keyframes lava-a{
  0%{transform:translate3d(0%,6%,0) rotate(0deg) scale(1,1);opacity:.85}
  25%{transform:translate3d(26%,28%,0) rotate(12deg) scale(.9,1.22);opacity:1}
  50%{transform:translate3d(44%,56%,0) rotate(-6deg) scale(1.18,.88);opacity:.8}
  75%{transform:translate3d(14%,38%,0) rotate(-14deg) scale(.94,1.16);opacity:.95}
  100%{transform:translate3d(0%,6%,0) rotate(0deg) scale(1,1);opacity:.85}
}
@keyframes lava-b{
  0%{transform:translate3d(0%,30%,0) rotate(0deg) scale(1.06,.92);opacity:.8}
  22%{transform:translate3d(-24%,8%,0) rotate(-10deg) scale(.86,1.24);opacity:1}
  52%{transform:translate3d(-48%,-6%,0) rotate(8deg) scale(1.18,.88);opacity:.85}
  78%{transform:translate3d(-20%,42%,0) rotate(14deg) scale(.92,1.18);opacity:.95}
  100%{transform:translate3d(0%,30%,0) rotate(0deg) scale(1.06,.92);opacity:.8}
}
@keyframes lava-c{
  0%{transform:translate3d(-6%,18%,0) rotate(0deg) scale(1.06,.92);opacity:.82}
  33%{transform:translate3d(22%,-18%,0) rotate(-12deg) scale(.9,1.24);opacity:1}
  66%{transform:translate3d(44%,10%,0) rotate(10deg) scale(1.16,.92);opacity:.9}
  100%{transform:translate3d(-6%,18%,0) rotate(0deg) scale(1.06,.92);opacity:.82}
}
@keyframes lava-d{
  0%{transform:translate3d(-16%,8%,0) rotate(0deg) scale(1,1);opacity:.72}
  30%{transform:translate3d(8%,46%,0) rotate(14deg) scale(.86,1.26);opacity:.95}
  60%{transform:translate3d(30%,26%,0) rotate(-8deg) scale(1.18,.88);opacity:.82}
  100%{transform:translate3d(-16%,8%,0) rotate(0deg) scale(1,1);opacity:.72}
}

/* ---------- panel content ---------- */
.panel-top{position:relative;z-index:3;display:flex;align-items:center;justify-content:space-between;gap:12px}
.brand{display:inline-flex;align-items:center;gap:10px;min-width:0}
.brand .mark{width:28px;height:28px;flex-shrink:0;border-radius:7px;box-shadow:0 4px 12px -4px rgba(27,38,54,.28)}
.brand-name{font-size:15px;font-weight:600;letter-spacing:-.02em;color:var(--fg);white-space:nowrap}
.panel-bottom{position:relative;z-index:3;display:none}
@media (min-width:1024px){
  .panel-bottom{display:flex;flex-direction:column;align-items:center;text-align:center;width:100%;max-width:360px;margin:auto auto 12px}
}
.panel-line{margin:28px 0 0;font-size:21px;line-height:1.35;font-weight:600;letter-spacing:-.025em;color:var(--fg);text-wrap:balance}
.panel-sub{margin:10px 0 0;font-size:14px;line-height:1.6;color:var(--subtle);text-wrap:balance}
.panel-pills{display:flex;flex-wrap:wrap;justify-content:center;gap:8px;margin-top:22px}
.panel-pill{
  display:inline-flex;align-items:center;gap:6px;
  padding:5px 11px;border-radius:999px;
  font-size:12px;font-weight:500;color:var(--subtle);
  background:rgba(255,255,255,.76);
  border:1px solid rgba(27,38,54,.08);
  box-shadow:inset 0 1px 0 rgba(255,255,255,.9),0 6px 18px -12px rgba(27,38,54,.18);
  -webkit-backdrop-filter:blur(12px);
  backdrop-filter:blur(12px);
}
.panel-pill::before{content:"";width:5px;height:5px;border-radius:999px;background:var(--brand-dot)}

.glass{
  display:flex;align-items:center;justify-content:center;
  background:linear-gradient(180deg,rgba(255,255,255,.88),rgba(255,255,255,.7));
  border:1px solid rgba(255,255,255,.92);
  box-shadow:inset 0 1px 0 rgba(255,255,255,.96),0 18px 40px -18px rgba(27,38,54,.2),0 2px 6px -2px rgba(27,38,54,.06);
  -webkit-backdrop-filter:blur(16px);
  backdrop-filter:blur(16px);
}
.hs{display:flex;align-items:center;justify-content:center;width:100%}
.hs-node{display:flex;flex-direction:column;align-items:center;gap:12px;width:116px;min-width:0}
.hs-tile{width:76px;height:76px;border-radius:20px}
.hs-tile .mark{width:38px;height:38px}
.hs-tile .client-icon{width:34px;height:34px}
.hs-name{max-width:100%;font-size:13px;font-weight:500;color:var(--subtle);white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.hs-link{display:flex;align-items:center;gap:8px;flex:1;max-width:120px;margin-bottom:29px;color:var(--faint)}
.hs-link svg{width:16px;height:16px;flex-shrink:0}
.hs-line{
  position:relative;flex:1;height:1.5px;overflow:hidden;
  background:linear-gradient(90deg,rgba(27,38,54,.08),rgba(27,38,54,.2),rgba(27,38,54,.08));
}
.hs-line::after{
  content:"";position:absolute;top:0;left:-40%;width:42%;height:1.5px;
  background:linear-gradient(90deg,transparent,#d49144,transparent);
  animation:hs-flow 2.8s cubic-bezier(.4,0,.2,1) infinite;
}
.hs-line+svg+.hs-line::after{animation-direction:reverse}
@keyframes hs-flow{to{left:100%}}
.hs-mini{display:inline-flex;align-items:center;gap:6px;height:32px;padding:0 10px;border-radius:999px;color:var(--subtle)}
.hs-mini .mark,.hs-mini .client-icon{width:16px;height:16px}
.hs-mini .arrows{width:12px;height:12px}
@media (min-width:1024px){.hs-mini{display:none}}
.client-icon{display:block;color:var(--fg)}
.solo-tile{width:80px;height:80px;border-radius:22px;position:relative}
.solo-tile .mark{width:42px;height:42px}

/* ---------- working column ---------- */
.box{
  width:100%;max-width:432px;
  background:var(--surface);
  border:1px solid var(--line);
  border-radius:24px;
  padding:32px 26px;
  box-shadow:0 18px 44px -22px rgba(27,38,54,.14),0 1px 2px rgba(27,38,54,.04);
}
@media (min-width:640px){.box{padding:38px 34px}}
.box-wide{max-width:448px}
h1{margin:0;font-size:26px;line-height:1.2;font-weight:600;letter-spacing:-.03em;color:var(--fg);overflow-wrap:anywhere}
@media (min-width:1024px){h1{font-size:28px}}
p.lead{margin:10px 0 0;font-size:15px;line-height:1.6;color:var(--subtle);overflow-wrap:anywhere}
p.note{margin:16px 0 0;font-size:13px;line-height:1.55;color:var(--faint)}
form{margin-top:26px}
label{display:block;font-size:13px;font-weight:500;color:var(--fg);margin-bottom:7px}
input[type="email"],input[type="text"]{
  width:100%;height:46px;padding:0 14px;margin-bottom:16px;
  font:inherit;font-size:15px;color:var(--fg);
  background:var(--raised);
  border:1px solid var(--line-strong);
  border-radius:12px;outline:none;
  transition:border-color .15s,box-shadow .15s,background-color .15s;
}
input::placeholder{color:var(--faint)}
input[type="email"]:focus,input[type="text"]:focus{
  background:var(--surface);
  border-color:var(--ring);
  box-shadow:0 0 0 3px var(--brand-soft);
}
button{
  display:inline-flex;align-items:center;justify-content:center;
  width:100%;height:46px;padding:0 18px;
  font:inherit;font-size:15px;font-weight:600;letter-spacing:-.01em;
  border-radius:12px;cursor:pointer;
  transition:background-color .15s,border-color .15s,color .15s,transform .1s,box-shadow .15s;
}
button:active{transform:translateY(.5px)}
button:focus-visible{outline:2px solid var(--ring);outline-offset:2px}
button.primary{
  border:1px solid transparent;
  background:#1b2636;
  color:#f6f3ec;
  box-shadow:0 10px 22px -12px rgba(27,38,54,.45);
}
button.primary:hover{background:#26354c}
button.secondary{
  border:1px solid var(--line-strong);
  background:var(--surface);
  color:var(--fg);
}
button.secondary:hover{background:var(--bg);border-color:rgba(27,38,54,.22)}
.actions{display:flex;flex-direction:column;gap:10px}
.actions-row{display:flex;gap:10px}
.actions-row button{flex:1}
code{
  font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;
  font-size:12.5px;padding:2px 6px;border-radius:6px;
  background:var(--well);color:var(--fg);overflow-wrap:anywhere;
}

/* callouts */
.banner{display:block}
.banner,.caution{
  padding:12px 14px;border-radius:12px;
  background:var(--warn-bg);border:1px solid var(--warn-line);
  font-size:13px;line-height:1.5;color:var(--body);
}
.banner strong{color:var(--warn);font-weight:600}
.caution{display:flex;gap:10px;align-items:flex-start;margin-top:20px}
.caution svg{width:16px;height:16px;flex-shrink:0;margin-top:2px;color:var(--warn)}
.caution-text{display:flex;flex-direction:column;gap:2px;min-width:0}
.caution-title{color:var(--warn);font-weight:600}
.alert{
  display:flex;gap:10px;align-items:flex-start;margin:16px 0 0;
  padding:12px 14px;border-radius:12px;
  background:var(--err-bg);border:1px solid var(--err-line);
  font-size:13px;line-height:1.5;color:var(--err);
}
.alert-dot{display:none}

/* structured sheet */
.details,.sheet{
  margin-top:22px;
  background:var(--bg);
  border:1px solid var(--line);
  border-radius:14px;
}
.detail-row,.row{display:flex;gap:14px;padding:13px 15px;align-items:flex-start}
.detail-row+.detail-row,.row+.row{border-top:1px solid var(--line)}
.detail-label,.row-label{flex:0 0 92px;font-size:13px;line-height:20px;color:var(--faint)}
.detail-val,.row-val{flex:1;min-width:0;font-size:14px;line-height:20px;color:var(--fg);overflow-wrap:anywhere}
.row-split{display:flex;align-items:center;justify-content:space-between;gap:10px}
.row-host{min-width:0;overflow-wrap:anywhere;font-weight:500}
.verified-label{
  flex-shrink:0;font-size:11.5px;font-weight:600;
  color:var(--ok);background:var(--ok-bg);
  padding:2px 8px;border-radius:999px;
}
.perm-list{list-style:none;margin:0;padding:0;display:flex;flex-direction:column;gap:8px}
.perm-item{display:flex;gap:9px;align-items:flex-start;color:var(--fg)}
.perm-item svg{flex-shrink:0;width:14px;height:14px;margin-top:3px;color:var(--brand)}
@media (max-width:359.98px){
  .detail-row,.row{flex-direction:column;gap:4px}
  .detail-label,.row-label{flex-basis:auto}
}

/* footer */
.foot{display:flex;justify-content:center;gap:20px;padding:16px 20px 28px;font-size:12.5px;color:var(--faint)}
.foot a{text-decoration:none;transition:color .15s}
.foot a:hover{color:var(--fg)}

@media (prefers-reduced-motion:reduce){
  .orb,.hs-line::after{animation:none}
}
</style>`

// memtwigMark is the twig brand mark (same geometry as site/public/favicon.svg).
const memtwigMark = `<svg class="mark" viewBox="0 0 64 64" fill="none" aria-hidden="true"><rect width="64" height="64" rx="14" fill="#1B2636"/><path d="M15 44.5V28C15 23 18.8 19.5 23.5 19.5C28.2 19.5 32 23 32 28V44.5" stroke="#F6F3EC" stroke-width="5.2" stroke-linecap="round"/><path d="M32 28C32 23 35.8 19.5 40.5 19.5C45.2 19.5 49 23 49 28V35" stroke="#F6F3EC" stroke-width="5.2" stroke-linecap="round"/><circle cx="49" cy="43.8" r="4.2" fill="#E8A962"/></svg>`

// authShellStart opens the split shell and the warm optical panel up to (and inside) .panel-top.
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

// authShellMain closes the optical panel and opens the working column.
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
    <p class="panel-sub">One workspace for Claude, ChatGPT, Gemini, and iOS.</p>
    <div class="panel-pills" aria-hidden="true">
      <span class="panel-pill">Plain Markdown</span>
      <span class="panel-pill">MCP ready</span>
      <span class="panel-pill">Private vault</span>
    </div>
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
