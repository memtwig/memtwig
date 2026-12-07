package cloud

// Shared chrome and stylesheet for server-rendered auth/OAuth/staging pages.
// Pure HTML + inline CSS + inline SVG so CSP stays strict:
// default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'

const authPageStyle = `<style>
:root{
  color-scheme:light dark;
  --bg:#fcfcfb;
  --surface:#ffffff;
  --fg:#171918;
  --subtle:#474d4a;
  --faint:#6f7572;
  --border:rgba(23,25,24,.1);
  --input-border:rgba(23,25,24,.15);
  --primary:#171918;
  --primary-fg:#fafafa;
  --primary-hover:#2c302e;
  --secondary-bg:transparent;
  --secondary-hover:rgba(23,25,24,.05);
  --brand-glow:rgba(47,174,93,.11);
  --ring:rgba(20,120,58,.4);
  --warn-bg:rgba(212,138,22,.1);
  --warn-border:rgba(212,138,22,.28);
  --warn-fg:#8a5500;
  --err-fg:#b42318;
  --err-dot:#d92d20;
  --code-bg:rgba(23,25,24,.055);
}
@media (prefers-color-scheme:dark){
  :root{
    --bg:#0a0e0c;
    --surface:#101714;
    --fg:#edf1ee;
    --subtle:#a9b5af;
    --faint:#788780;
    --border:rgba(255,255,255,.09);
    --input-border:rgba(255,255,255,.13);
    --primary:#edf1ee;
    --primary-fg:#090d0b;
    --primary-hover:#d8e1db;
    --secondary-bg:rgba(255,255,255,.04);
    --secondary-hover:rgba(255,255,255,.08);
    --brand-glow:rgba(88,204,125,.09);
    --ring:rgba(88,204,125,.45);
    --warn-bg:rgba(240,180,84,.1);
    --warn-border:rgba(240,180,84,.26);
    --warn-fg:#f0b454;
    --err-fg:#f4a493;
    --err-dot:#f0604f;
    --code-bg:rgba(255,255,255,.07);
  }
}
*{box-sizing:border-box}
html,body{height:100%;margin:0}
body{
  font-family:"Google Sans Flex",ui-sans-serif,system-ui,-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;
  background:var(--bg);
  color:var(--fg);
  -webkit-font-smoothing:antialiased;
  text-rendering:optimizeLegibility;
}
.page{
  position:relative;
  min-height:100%;
  display:flex;
  flex-direction:column;
}
.glow{
  pointer-events:none;
  position:absolute;
  inset:0 0 auto 0;
  height:320px;
  background:radial-gradient(60% 100% at 50% 0%,var(--brand-glow),transparent);
}
.topbar{
  position:relative;
  display:flex;
  align-items:center;
  gap:10px;
  padding:24px 24px 0;
}
@media (min-width:768px){.topbar{padding:32px 40px 0}}
.brand-name{
  font-size:15px;
  font-weight:600;
  letter-spacing:-.015em;
  color:var(--fg);
}
.center{
  position:relative;
  flex:1;
  display:flex;
  align-items:center;
  justify-content:center;
  padding:48px 20px;
}
.box{
  width:100%;
  max-width:380px;
}
.box-wide{
  max-width:440px;
}
h1{
  margin:0;
  font-size:28px;
  line-height:1.18;
  font-weight:600;
  letter-spacing:-.025em;
}
p.lead{
  margin:12px 0 0;
  font-size:15px;
  line-height:1.6;
  color:var(--subtle);
}
p.note{
  margin:12px 0 0;
  font-size:13px;
  line-height:1.55;
  color:var(--faint);
}
form{margin-top:28px}
label{
  display:block;
  font-size:13px;
  font-weight:500;
  color:var(--subtle);
  margin-bottom:8px;
}
input[type="email"],input[type="text"]{
  width:100%;
  height:44px;
  padding:0 12px;
  font:inherit;
  font-size:15px;
  color:var(--fg);
  background:var(--surface);
  border:1px solid var(--input-border);
  border-radius:6px;
  outline:none;
  margin-bottom:12px;
  transition:border-color .15s,box-shadow .15s;
}
input[type="email"]:focus,input[type="text"]:focus{
  border-color:var(--ring);
  box-shadow:0 0 0 3px var(--brand-glow);
}
.actions{
  display:flex;
  flex-direction:column;
  gap:10px;
  margin-top:24px;
}
.actions-row{
  display:flex;
  gap:10px;
  margin-top:24px;
}
button{
  appearance:none;
  width:100%;
  height:44px;
  padding:0 18px;
  font:inherit;
  font-size:15px;
  font-weight:500;
  border-radius:6px;
  cursor:pointer;
  transition:background-color .15s,border-color .15s,opacity .15s;
}
button.primary{
  border:1px solid transparent;
  background:var(--primary);
  color:var(--primary-fg);
}
button.primary:hover{background:var(--primary-hover)}
button.secondary{
  border:1px solid var(--input-border);
  background:var(--secondary-bg);
  color:var(--fg);
}
button.secondary:hover{background:var(--secondary-hover)}
.banner{
  margin:20px 0 0;
  padding:11px 13px;
  border-radius:6px;
  border:1px solid var(--warn-border);
  background:var(--warn-bg);
  color:var(--warn-fg);
  font-size:13px;
  line-height:1.5;
}
.details{
  margin:20px 0 0;
  padding:14px 16px;
  border-radius:6px;
  border:1px solid var(--border);
  background:var(--surface);
  display:flex;
  flex-direction:column;
  gap:10px;
  font-size:13.5px;
}
.detail-row{
  display:flex;
  justify-content:space-between;
  align-items:baseline;
  gap:12px;
}
.detail-label{color:var(--faint);flex-shrink:0}
.detail-val{color:var(--fg);font-weight:500;text-align:right;word-break:break-word}
code{
  font-family:ui-monospace,SFMono-Regular,Menlo,Monaco,Consolas,monospace;
  font-size:12.5px;
  padding:2px 6px;
  border-radius:4px;
  background:var(--code-bg);
  color:var(--fg);
}
.alert{
  margin:16px 0 0;
  display:flex;
  gap:8px;
  font-size:14px;
  line-height:1.55;
  color:var(--err-fg);
}
.alert-dot{
  width:6px;
  height:6px;
  margin-top:8px;
  flex-shrink:0;
  border-radius:999px;
  background:var(--err-dot);
}
.foot{
  position:relative;
  display:flex;
  flex-wrap:wrap;
  align-items:center;
  justify-content:center;
  gap:4px 20px;
  padding:0 24px 32px;
  font-size:12px;
  color:var(--faint);
}
.foot a{color:inherit;text-decoration:none}
.foot a:hover{color:var(--subtle)}
</style>`

const authPageHeader = `<div class="page">
<div class="glow" aria-hidden="true"></div>
<header class="topbar">
  <svg width="24" height="24" viewBox="0 0 32 32" fill="none" aria-hidden="true">
    <rect width="32" height="32" rx="8" fill="#58cc7d"/>
    <path d="M16 24.5V8" stroke="#111312" stroke-width="2.6" stroke-linecap="round"/>
    <path d="M16 18.2L22 12.2" stroke="#111312" stroke-width="2.6" stroke-linecap="round"/>
    <path d="M16 13.8L10.2 9.4" stroke="#111312" stroke-width="2.6" stroke-linecap="round"/>
    <circle cx="22.5" cy="11.7" r="2.2" fill="#111312"/>
  </svg>
  <span class="brand-name">Memtwig Cloud</span>
</header>
<main class="center">`

const authPageFooter = `</main>
<footer class="foot">
  <a href="https://memtwig.com/cloud">memtwig.com</a>
  <a href="https://memtwig.com/privacy">Privacy</a>
</footer>
</div>`
