export function css() {
  return `
:root{color-scheme:light;--ink:#0b1411;--text:#1f2a26;--muted:#5d6b66;--subtle:#8d9a95;--bg:#f6faf8;--paper:#ffffff;--accent:#128c7e;--accent-soft:rgba(18,140,126,.1);--accent-strong:#0e6b5f;--accent-on:#ffffff;--wa-green:#25d366;--wa-teal:#075e54;--wa-mint:#dcf8c6;--wa-blue:#34b7f1;--line:#e3ebe7;--line-soft:#eef4f1;--code-bg:#0c1f1a;--code-fg:#e6f3ed;--code-border:#14302a;--code-scroll:#1f4a40;--prompt:#62847b;--shadow-soft:0 4px 14px rgba(15,17,21,.08);--shadow-mobile:0 18px 40px rgba(15,17,21,.18)}
:root[data-theme="dark"]{color-scheme:dark;--ink:#ecf2ee;--text:#c8d3ce;--muted:#8a978f;--subtle:#5d6b66;--bg:#0a1411;--paper:#0f1a16;--accent:#25d366;--accent-soft:rgba(37,211,102,.14);--accent-strong:#3ee07a;--accent-on:#062018;--line:#1d2a25;--line-soft:#16201c;--code-bg:#04100c;--code-fg:#d6e5dd;--code-border:#1d3a32;--code-scroll:#27554a;--prompt:#7ba398;--shadow-soft:0 4px 18px rgba(0,0,0,.45);--shadow-mobile:0 18px 40px rgba(0,0,0,.6)}
*{box-sizing:border-box}
html{scroll-behavior:smooth;scroll-padding-top:24px}
body{margin:0;background:var(--bg);color:var(--text);font-family:"Inter",ui-sans-serif,system-ui,-apple-system,Segoe UI,sans-serif;line-height:1.65;overflow-x:hidden;-webkit-font-smoothing:antialiased;font-feature-settings:"cv02","cv03","cv04","cv11";transition:background .2s,color .2s}
::selection{background:var(--accent);color:var(--accent-on)}
a{color:var(--accent);text-decoration:none;transition:color .12s}
a:hover{text-decoration:underline;text-underline-offset:.2em}
.shell{display:grid;grid-template-columns:268px minmax(0,1fr);min-height:100vh}
.sidebar{position:sticky;top:0;height:100vh;overflow:auto;padding:24px 22px;background:var(--paper);border-right:1px solid var(--line);scrollbar-width:thin;scrollbar-color:var(--line) transparent;transition:background .2s,border-color .2s}
.sidebar::-webkit-scrollbar{width:6px}
.sidebar::-webkit-scrollbar-thumb{background:var(--line);border-radius:6px}
.sidebar-head{display:flex;align-items:center;gap:10px;margin-bottom:24px}
.brand{display:flex;align-items:center;gap:11px;color:var(--ink);text-decoration:none;flex:1 1 auto;min-width:0}
.brand:hover{text-decoration:none}
.brand .mark{display:inline-flex;width:32px;height:32px;flex:0 0 32px}
.brand .mark svg{display:block}
.brand strong{display:block;font-size:1.05rem;line-height:1.1;font-weight:600;letter-spacing:0;color:var(--ink)}
.brand small{display:block;color:var(--muted);font-size:.74rem;margin-top:3px;font-weight:400}
.theme-toggle{flex:0 0 auto;display:inline-flex;align-items:center;justify-content:center;width:36px;height:36px;border-radius:9px;background:transparent;border:1px solid var(--line);color:var(--muted);cursor:pointer;padding:0;transition:color .15s,border-color .15s,background .15s}
.theme-toggle:hover{color:var(--ink);border-color:var(--ink);background:var(--line-soft)}
.theme-toggle:focus-visible{outline:2px solid var(--accent);outline-offset:2px}
.theme-toggle svg{width:18px;height:18px;display:block}
.theme-toggle .icon-sun{display:none}
:root[data-theme="dark"] .theme-toggle .icon-sun{display:block}
:root[data-theme="dark"] .theme-toggle .icon-moon{display:none}
.search{display:block;margin:0 0 22px}
.search span{display:block;color:var(--muted);font-size:.7rem;font-weight:600;text-transform:uppercase;letter-spacing:0;margin-bottom:7px}
.search input{width:100%;border:1px solid var(--line);background:var(--paper);border-radius:8px;padding:9px 12px;font:inherit;font-size:.9rem;color:var(--text);outline:none;transition:border-color .15s,box-shadow .15s}
.search input:focus{border-color:var(--accent);box-shadow:0 0 0 3px var(--accent-soft)}
nav section{margin:0 0 18px}
nav h2{font-size:.68rem;color:var(--muted);text-transform:uppercase;letter-spacing:0;margin:0 0 6px;font-weight:600}
.nav-link{display:block;color:var(--text);text-decoration:none;border-radius:6px;padding:5px 10px;margin:1px 0;font-size:.9rem;line-height:1.4;transition:background .12s,color .12s}
.nav-link:hover{background:var(--line-soft);color:var(--ink);text-decoration:none}
.nav-link.active{background:var(--accent-soft);color:var(--accent);font-weight:600}
main{min-width:0;padding:32px clamp(20px,4.5vw,56px) 80px;max-width:1180px;margin:0 auto;width:100%}
.hero{display:flex;align-items:flex-end;justify-content:space-between;gap:22px;border-bottom:1px solid var(--line);padding:8px 0 22px;margin-bottom:8px;flex-wrap:wrap}
.hero-text{min-width:0;flex:1 1 320px}
.eyebrow{margin:0 0 8px;color:var(--muted);font-weight:600;text-transform:uppercase;letter-spacing:0;font-size:.7rem}
.hero h1{font-size:2.25rem;line-height:1.1;letter-spacing:0;margin:0;font-weight:700;color:var(--ink)}
.hero-meta{display:flex;gap:8px;flex:0 0 auto;flex-wrap:wrap}
.repo,.edit,.btn-ghost{border:1px solid var(--line);color:var(--text);text-decoration:none;border-radius:7px;padding:6px 11px;font-weight:500;font-size:.83rem;background:var(--paper);transition:border-color .15s,color .15s,background .15s}
.repo:hover,.edit:hover,.btn-ghost:hover{border-color:var(--ink);color:var(--ink);text-decoration:none}
.edit{color:var(--muted)}
.home-hero{padding:14px 0 28px;margin-bottom:8px;border-bottom:1px solid var(--line)}
.home-hero h1{font-size:3.25rem;line-height:1.04;letter-spacing:-.025em;text-wrap:balance;margin:0 0 .35em;font-weight:700;color:var(--ink)}
.home-hero .lede{font-size:1.18rem;line-height:1.55;color:var(--text);margin:0 0 1.2em;max-width:60ch}
.home-cta{display:flex;flex-wrap:wrap;gap:10px;align-items:center;margin:0 0 18px}
.home-cta .btn{display:inline-flex;align-items:center;gap:7px;min-height:46px;border-radius:8px;padding:0 16px;font-weight:600;font-size:.92rem;text-decoration:none;transition:background .15s,border-color .15s,color .15s,transform .12s}
.home-cta .btn-primary{background:var(--accent);color:var(--accent-on);border:1px solid var(--accent)}
.home-cta .btn-primary:hover{background:var(--accent-strong);border-color:var(--accent-strong);text-decoration:none;color:var(--accent-on)}
.home-cta .btn-ghost{padding:0 16px}
.home-install{display:flex;align-items:center;gap:14px;min-height:46px;background:var(--code-bg);color:var(--code-fg);border-radius:10px;padding:5px 10px 5px 18px;font:500 .95rem/1.2 "JetBrains Mono","SF Mono",ui-monospace,monospace;max-width:34em;border:1px solid var(--code-border)}
.home-install .prompt{color:var(--prompt);user-select:none;flex:0 0 auto}
.home-install code{flex:1 1 auto;background:transparent;border:0;color:var(--code-fg);font:inherit;padding:0;white-space:pre;overflow:auto;scrollbar-width:none}
.home-more{font-size:.9rem;padding:0 4px}
.demo{display:grid;grid-template-columns:250px minmax(0,1fr);gap:20px;margin:26px 0 0}
.demo-chat{display:flex;flex-direction:column;gap:9px;justify-content:center}
.demo-chat p{align-self:flex-start;max-width:230px;margin:0;padding:9px 14px;border-radius:15px 15px 15px 4px;background:var(--paper);border:1px solid var(--line);font-size:.92rem;line-height:1.4;color:var(--text)}
.demo-chat p.me{align-self:flex-end;border-radius:15px 15px 4px 15px;background:var(--accent-soft)}
.demo-chat strong{display:block;font-size:.78rem;color:var(--accent)}
.demo-chat b{color:var(--accent);font-weight:600}
.demo-term{display:flex;align-items:center;min-width:0;overflow-x:auto;padding:16px 20px;border:1px solid var(--code-border);border-radius:12px;background:var(--code-bg);color:#c7d8d0;font:400 .76rem/1.95 "JetBrains Mono","SF Mono",ui-monospace,monospace;scrollbar-width:thin;scrollbar-color:var(--code-scroll) transparent}
.demo-term pre{margin:0;font:inherit;width:max-content}
.demo-term b{color:#7ff0b8;font-weight:600}
.demo-term .p,.demo-term .h{color:#7d958b}
.home-paths{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:12px;margin:20px 0 0}
.home-paths a{display:block;padding:15px 16px;border:1px solid var(--line);border-radius:10px;background:var(--paper);color:var(--muted);font-size:.88rem;line-height:1.45;transition:border-color .15s}
.home-paths a:hover{border-color:var(--accent);text-decoration:none}
.home-paths strong{display:block;margin-bottom:3px;color:var(--ink);font-size:.95rem;font-weight:600}
@media(max-width:1180px){.demo{grid-template-columns:minmax(0,1fr)}.demo-chat{max-width:340px}.home-paths{grid-template-columns:repeat(2,minmax(0,1fr))}}
@media(max-width:520px){.demo-term{margin:0 -14px;border-radius:0;border-left:0;border-right:0;padding:14px;font-size:.72rem}.home-paths{grid-template-columns:minmax(0,1fr)}}
.doc-grid{display:grid;grid-template-columns:minmax(0,1fr);gap:48px;margin-top:24px}
.doc-grid-home{margin-top:8px}
@media(min-width:1180px){.doc-grid{grid-template-columns:minmax(0,72ch) 200px;justify-content:start}.doc-grid-home{grid-template-columns:minmax(0,76ch);justify-content:start}}
.doc{min-width:0;max-width:72ch;overflow-wrap:break-word}
.doc-home{max-width:76ch}
.doc h1{font-size:2.6rem;line-height:1.08;letter-spacing:0;margin:0 0 .4em;font-weight:700;color:var(--ink)}
body:not(.home) .doc>h1:first-child{display:none}
.doc h2{font-size:1.45rem;line-height:1.2;margin:2em 0 .5em;font-weight:600;letter-spacing:0;color:var(--ink);position:relative}
.doc h3{font-size:1.1rem;margin:1.7em 0 .35em;position:relative;font-weight:600;color:var(--ink);letter-spacing:0}
.doc h4{font-size:.98rem;margin:1.4em 0 .25em;color:var(--ink);position:relative;font-weight:600}
.doc h2:first-child,.doc h3:first-child,.doc h4:first-child{margin-top:.2em}
.doc :is(h2,h3,h4) .anchor{position:absolute;left:-1.05em;top:0;color:var(--subtle);opacity:0;text-decoration:none;font-weight:400;padding-right:.3em;transition:opacity .12s,color .12s}
.doc :is(h2,h3,h4):hover .anchor{opacity:.7}
.doc :is(h2,h3,h4) .anchor:hover{opacity:1;color:var(--accent);text-decoration:none}
.doc p{margin:0 0 1.05em}
.doc ul,.doc ol{padding-left:1.3rem;margin:0 0 1.15em}
.doc li{margin:.25em 0}
.doc li>p{margin:0 0 .4em}
.doc strong{font-weight:600;color:var(--ink)}
.doc em{font-style:italic}
.doc code{font-family:"JetBrains Mono","SF Mono",ui-monospace,monospace;font-size:.84em;background:var(--line-soft);border:1px solid var(--line);border-radius:5px;padding:.08em .35em;color:var(--ink)}
.doc pre{position:relative;overflow:auto;background:var(--code-bg);color:var(--code-fg);border-radius:8px;padding:18px 22px;margin:1.3em 0;font-size:.85em;line-height:1.6;scrollbar-width:thin;scrollbar-color:var(--code-scroll) transparent;border:1px solid var(--code-border)}
.doc pre::-webkit-scrollbar{height:8px;width:8px}
.doc pre::-webkit-scrollbar-thumb{background:var(--code-scroll);border-radius:8px}
.doc pre code{display:block;background:transparent;border:0;color:inherit;padding:0;font-size:1em;white-space:pre}
.doc pre .hl-c{color:#7f9990;font-style:italic}
.doc pre .hl-s{color:#a6e3a1}
.doc pre .hl-v{color:#f9c779}
.doc pre .hl-f{color:#89c2d9}
.doc pre .hl-n{color:#f4a47a}
.doc pre .hl-k{color:#cba6f7}
.copy{display:inline-flex;align-items:center;justify-content:center;flex:0 0 auto;width:34px;height:34px;background:rgba(255,255,255,.06);color:var(--code-fg);border:1px solid rgba(255,255,255,.18);border-radius:8px;padding:0;cursor:pointer;transition:background .15s,border-color .15s,color .15s,opacity .15s}
.copy:hover{background:rgba(255,255,255,.14);border-color:rgba(255,255,255,.3)}
.copy:focus-visible{outline:2px solid var(--accent);outline-offset:2px}
.copy svg{width:16px;height:16px;display:block;pointer-events:none}
.copy .icon-check{display:none}
.copy.copied{background:var(--wa-green);border-color:var(--wa-green);color:#062018}
.copy.copied .icon-clip{display:none}
.copy.copied .icon-check{display:block}
.home-install .copy{margin-left:auto}
.doc pre .copy{position:absolute;top:10px;right:10px;opacity:0}
.doc pre:hover .copy,.doc pre .copy:focus-visible,.doc pre .copy.copied{opacity:1}
.doc blockquote{margin:1.4em 0;padding:10px 16px;border-left:3px solid var(--accent);background:var(--accent-soft);border-radius:0 8px 8px 0;color:var(--text)}
.doc blockquote p:last-child{margin-bottom:0}
.doc table{width:100%;border-collapse:collapse;margin:1.2em 0;font-size:.92em}
.doc th,.doc td{border-bottom:1px solid var(--line);padding:9px 10px;text-align:left;vertical-align:top}
.doc th{font-weight:600;color:var(--ink);background:var(--line-soft);border-bottom:1px solid var(--line)}
.doc hr{border:0;border-top:1px solid var(--line);margin:2.2em 0}
.toc{position:sticky;top:24px;align-self:start;font-size:.84rem;padding-left:14px;border-left:1px solid var(--line);max-height:calc(100vh - 48px);overflow:auto;scrollbar-width:thin;scrollbar-color:var(--line) transparent}
.toc::-webkit-scrollbar{width:5px}
.toc::-webkit-scrollbar-thumb{background:var(--line);border-radius:5px}
.toc h2{font-size:.66rem;color:var(--muted);text-transform:uppercase;letter-spacing:0;margin:0 0 10px;font-weight:600}
.toc a{display:block;color:var(--muted);text-decoration:none;padding:4px 0 4px 10px;line-height:1.35;border-left:2px solid transparent;margin-left:-12px;transition:color .12s,border-color .12s}
.toc a:hover{color:var(--ink);text-decoration:none}
.toc a.active{color:var(--accent);border-left-color:var(--accent);font-weight:500}
.toc-l3{padding-left:22px!important;font-size:.94em}
@media(max-width:1179px){.toc{display:none}}
.page-nav{display:grid;grid-template-columns:1fr 1fr;gap:14px;margin-top:48px;border-top:1px solid var(--line);padding-top:20px}
.page-nav>a{display:block;border:1px solid var(--line);background:var(--paper);border-radius:9px;padding:13px 16px;text-decoration:none;color:var(--text);transition:border-color .15s,transform .15s,box-shadow .15s}
.page-nav>a:hover{border-color:var(--accent);text-decoration:none;color:var(--ink)}
.page-nav small{display:block;color:var(--muted);font-size:.7rem;text-transform:uppercase;letter-spacing:0;margin-bottom:5px;font-weight:600}
.page-nav span{display:block;font-weight:600;line-height:1.3;color:var(--ink)}
.page-nav-prev{text-align:left}
.page-nav-next{text-align:right;grid-column:2}
.page-nav-prev:only-child{grid-column:1}
.nav-toggle{display:none;position:fixed;top:14px;right:14px;top:calc(14px + env(safe-area-inset-top, 0px));right:calc(14px + env(safe-area-inset-right, 0px));z-index:20;width:40px;height:40px;border-radius:9px;background:var(--paper);border:1px solid var(--line);color:var(--ink);cursor:pointer;padding:10px 9px;flex-direction:column;align-items:stretch;justify-content:space-between;box-shadow:var(--shadow-soft)}
.nav-toggle span{display:block;width:100%;height:2px;flex:0 0 2px;background:currentColor;border-radius:2px;transition:transform .2s,opacity .2s}
.nav-toggle[aria-expanded="true"] span:nth-child(1){transform:translateY(8px) rotate(45deg)}
.nav-toggle[aria-expanded="true"] span:nth-child(2){opacity:0}
.nav-toggle[aria-expanded="true"] span:nth-child(3){transform:translateY(-8px) rotate(-45deg)}
@media(max-width:900px){
  .shell{display:block}
  .sidebar{position:fixed;inset:0 30% 0 0;max-width:320px;height:100vh;z-index:15;transform:translateX(-100%);transition:transform .25s ease,background .2s,border-color .2s;background:var(--paper);pointer-events:none}
  .sidebar.open{transform:translateX(0);pointer-events:auto;box-shadow:var(--shadow-mobile)}
  .nav-toggle{display:flex}
  main{padding:64px 18px 56px}
  .hero{padding-top:6px}
  .hero h1{font-size:1.8rem}
  .home-hero h1{font-size:2.45rem}
  .doc h1{font-size:2.1rem}
  .hero-meta{width:100%;justify-content:flex-start}
  .home-hero{padding-top:8px}
  .doc{padding:0}
  .doc-grid{margin-top:18px;gap:24px}
  .doc :is(h2,h3,h4) .anchor{display:none}
}
@media(max-width:520px){
  main{padding:60px 14px 48px}
  .doc pre{margin-left:-14px;margin-right:-14px;border-radius:0;border-left:0;border-right:0}
  .home-install{width:100%;gap:10px;padding-left:13px;font-size:.84rem}
  .home-install .copy{margin-left:0}
}
`;
}

export function js() {
  return `
const COPY_ICON='${copyIconMarkup()}';
const html=document.documentElement;
const themeBtn=document.querySelector('.theme-toggle');
function applyTheme(t){html.setAttribute('data-theme',t);if(themeBtn){themeBtn.setAttribute('aria-pressed',t==='dark'?'true':'false');themeBtn.setAttribute('aria-label',t==='dark'?'Switch to light mode':'Switch to dark mode');themeBtn.title=t==='dark'?'Switch to light mode':'Switch to dark mode'}}
function readStoredTheme(){try{return localStorage.getItem('wacli-theme')}catch{return null}}
function storeTheme(t){try{localStorage.setItem('wacli-theme',t)}catch{}}
applyTheme(html.getAttribute('data-theme')||'light');
themeBtn?.addEventListener('click',()=>{const next=html.getAttribute('data-theme')==='dark'?'light':'dark';applyTheme(next);storeTheme(next)});
const prefersDark=window.matchMedia('(prefers-color-scheme: dark)');
const onPrefChange=()=>{if(readStoredTheme())return;applyTheme(prefersDark.matches?'dark':'light')};
if(prefersDark.addEventListener)prefersDark.addEventListener('change',onPrefChange);
else prefersDark.addListener?.(onPrefChange);
const sidebar=document.querySelector('.sidebar');
const navToggle=document.querySelector('.nav-toggle');
const mobileNav=window.matchMedia('(max-width: 900px)');
const sidebarFocusable='a[href],button,input,select,textarea,[tabindex]';
function setSidebarFocusable(enabled){
  sidebar?.querySelectorAll(sidebarFocusable).forEach((el)=>{
    if(enabled){
      if(el.dataset.sidebarTabindex!==undefined){
        if(el.dataset.sidebarTabindex)el.setAttribute('tabindex',el.dataset.sidebarTabindex);
        else el.removeAttribute('tabindex');
        delete el.dataset.sidebarTabindex;
      }
    }else if(el.dataset.sidebarTabindex===undefined){
      el.dataset.sidebarTabindex=el.getAttribute('tabindex')??'';
      el.setAttribute('tabindex','-1');
    }
  });
}
function setSidebarOpen(open){
  if(!sidebar||!navToggle)return;
  sidebar.classList.toggle('open',open);
  navToggle.setAttribute('aria-expanded',open?'true':'false');
  if(mobileNav.matches){
    sidebar.inert=!open;
    if(open)sidebar.removeAttribute('aria-hidden');
    else sidebar.setAttribute('aria-hidden','true');
    setSidebarFocusable(open);
  }else{
    sidebar.inert=false;
    sidebar.removeAttribute('aria-hidden');
    setSidebarFocusable(true);
  }
}
setSidebarOpen(false);
navToggle?.addEventListener('click',()=>setSidebarOpen(!sidebar?.classList.contains('open')));
document.addEventListener('click',(e)=>{if(!sidebar?.classList.contains('open'))return;if(sidebar.contains(e.target)||navToggle?.contains(e.target))return;setSidebarOpen(false)});
document.addEventListener('keydown',(e)=>{if(e.key==='Escape')setSidebarOpen(false)});
const syncSidebarForViewport=()=>setSidebarOpen(sidebar?.classList.contains('open')??false);
if(mobileNav.addEventListener)mobileNav.addEventListener('change',syncSidebarForViewport);
else mobileNav.addListener?.(syncSidebarForViewport);
const input=document.getElementById('doc-search');
input?.addEventListener('input',()=>{const q=input.value.trim().toLowerCase();document.querySelectorAll('nav section').forEach(sec=>{let any=false;sec.querySelectorAll('.nav-link').forEach(a=>{const m=!q||a.textContent.toLowerCase().includes(q);a.style.display=m?'block':'none';if(m)any=true});sec.style.display=any?'block':'none'})});
function attachCopy(target,getText,label){
  const btn=document.createElement('button');
  btn.type='button';
  btn.className='copy';
  btn.setAttribute('aria-label',label||'Copy to clipboard');
  btn.title=label||'Copy';
  btn.innerHTML=COPY_ICON;
  btn.addEventListener('click',async()=>{
    try{
      await navigator.clipboard.writeText(getText());
      btn.classList.add('copied');
      btn.setAttribute('aria-label','Copied');
      btn.title='Copied';
      setTimeout(()=>{btn.classList.remove('copied');btn.setAttribute('aria-label',label||'Copy to clipboard');btn.title=label||'Copy'},1400);
    }catch{
      btn.title='Copy failed';
      setTimeout(()=>{btn.title=label||'Copy'},1400);
    }
  });
  target.appendChild(btn);
}
document.querySelectorAll('.doc pre').forEach(pre=>attachCopy(pre,()=>pre.querySelector('code')?.textContent??'','Copy code'));
document.querySelectorAll('.home-install').forEach(el=>attachCopy(el,()=>el.querySelector('code')?.textContent??'','Copy install command'));
const tocLinks=document.querySelectorAll('.toc a');
if(tocLinks.length){const map=new Map();tocLinks.forEach(a=>{const id=a.getAttribute('href').slice(1);const el=document.getElementById(id);if(el)map.set(el,a)});const setActive=l=>{tocLinks.forEach(x=>x.classList.remove('active'));l.classList.add('active')};const obs=new IntersectionObserver(entries=>{const visible=entries.filter(e=>e.isIntersecting).sort((a,b)=>a.boundingClientRect.top-b.boundingClientRect.top);if(visible.length){const link=map.get(visible[0].target);if(link)setActive(link)}},{rootMargin:'-15% 0px -65% 0px',threshold:0});map.forEach((_,el)=>obs.observe(el))}
`;
}

export function themeBootstrapScript() {
  return `(function(){try{var s=localStorage.getItem('wacli-theme');var t=s||(window.matchMedia('(prefers-color-scheme: dark)').matches?'dark':'light');document.documentElement.setAttribute('data-theme',t);}catch(e){document.documentElement.setAttribute('data-theme','light');}})();`;
}

export function themeToggleMarkup() {
  return `<button class="theme-toggle" type="button" aria-label="Toggle dark mode" aria-pressed="false" title="Toggle dark mode">
        <svg class="icon-moon" viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z"/></svg>
        <svg class="icon-sun" viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M4.93 19.07l1.41-1.41M17.66 6.34l1.41-1.41"/></svg>
      </button>`;
}

function copyIconMarkup() {
  return '<svg class="icon-clip" viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/></svg><svg class="icon-check" viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M5 12.5l4 4 10-10"/></svg>';
}

export function faviconSvg() {
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" role="img" aria-label="wacli">
<rect width="64" height="64" rx="15" fill="#12362c"/><path d="M18 13h28a8 8 0 0 1 8 8v17a8 8 0 0 1-8 8H29l-9.2 7.4c-1 .8-2.4.1-2.4-1.2V46A8 8 0 0 1 10 38V21a8 8 0 0 1 8-8z" fill="#7ff0b8"/><path d="M20 22.5l7.5 7-7.5 7M32 36.5h12" fill="none" stroke="#12362c" stroke-width="4.6" stroke-linecap="round" stroke-linejoin="round"/>
</svg>`;
}

// Messages are invented; the table is real output of `wacli messages search harbor` on a local test store.
export function homeDemoHtml() {
  const hit = "<b>[harbor]</b>";
  return `<div class="demo">
          <div class="demo-chat" role="img" aria-label="Example group chat about a boat trip">
            <p><strong>Ada</strong>Boat leaves the <b>harbor</b> at 7:40 on Saturday</p>
            <p><strong>Grace</strong>I'll bring coffee</p>
            <p class="me">See you at the <b>harbor</b>!</p>
          </div>
          <div class="demo-term" role="region" aria-label="Example wacli output" tabindex="0"><pre><span class="p">$ </span><b>wacli</b> messages search harbor
<span class="h">TIME                 CHAT          FROM   ID      MATCH</span>
2026-12-20 18:06:00  Sailing crew  me     3EB0A3  See you at the ${hit}!
2026-12-18 09:15:00  Grace         Grace  3EB0A4  Is there parking near the ${hit}?
2026-12-20 18:02:00  Sailing crew  Ada    3EB0A1  Boat leaves the ${hit} at 7:40 on Saturday</pre></div>
        </div>`;
}
