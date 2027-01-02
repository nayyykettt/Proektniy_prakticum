// Chromium DevTools Protocol via Node's built-in WebSocket; no external npm dependencies.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const os = require("node:os");
const path = require("node:path");
const { spawn } = require("node:child_process");
const [base, project, emptyProject, bin] = process.argv.slice(2);
assert.match(base, /^http:\/\/127\.0\.0\.1:\d+$/);
const delay = ms => new Promise(r => setTimeout(r, ms));
const timeout = 10000;
const errors = [];
async function until(action, label, ms = timeout) {
  const end = Date.now() + ms;
  let last;
  while (Date.now() < end) {
    try { if (last = await action()) return last; } catch (err) { last = err.message; }
    await delay(80);
  }
  assert.fail(label + ": " + String(last));
}
async function run() {
  const profile = await fs.mkdtemp(path.join(os.tmpdir(), "tp-headless-"));
  const chrome = spawn(bin, ["--headless=new", "--remote-debugging-port=0", "--user-data-dir=" + profile,
    "--no-first-run", "--no-default-browser-check", "--disable-background-networking",
    "--disable-sync", "--disable-component-update", "--disable-extensions", "--mute-audio",
    "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE localhost, EXCLUDE 127.0.0.1",
    "about:blank"], {stdio:"ignore"});
  let socket;
  try {
    const active = await until(async () => fs.readFile(path.join(profile, "DevToolsActivePort"), "utf8"), "Chrome debugging port");
    const port = active.trim().split("\n")[0];
    const tabs = await (await fetch("http://127.0.0.1:" + port + "/json/list")).json();
    const tab = tabs.find(t => t.type === "page");
    assert.ok(tab);
    socket = new WebSocket(tab.webSocketDebuggerUrl);
    await new Promise((resolve,reject) => { socket.onopen = resolve; socket.onerror = reject; });
    let id = 0;
    const pending = new Map();
    socket.onmessage = e => {
      const m = JSON.parse(e.data);
      if (m.id) {
        const p = pending.get(m.id);
        if (!p) return;
        pending.delete(m.id);
        m.error ? p.reject(new Error(m.error.message)) : p.resolve(m.result);
      } else if (m.method === "Runtime.exceptionThrown") {
        const e = m.params.exceptionDetails;
        errors.push(e.exception?.description || e.text);
      }
    };
    function send(method, params = {}) {
      const n = ++id;
      return new Promise((resolve,reject) => {
        pending.set(n,{resolve,reject});
        socket.send(JSON.stringify({id:n,method,params}));
      });
    }
    await send("Runtime.enable");
    await send("Page.enable");
    await send("Network.enable");
    await send("Page.addScriptToEvaluateOnNewDocument",{source:`window.__headerShift=[];try{
      new PerformanceObserver(list=>{for(const e of list.getEntries()){
        if(e.hadRecentInput)continue;
        for(const src of e.sources||[]){if(src.node?.closest?.('.topbar')) window.__headerShift.push({score:e.value,delta:Math.max(Math.abs(src.currentRect.x-src.previousRect.x),Math.abs(src.currentRect.y-src.previousRect.y))});}
      }}).observe({type:'layout-shift',buffered:true});
    }catch{}`});
    const value = async expression => {
      const r = await send("Runtime.evaluate",{expression,returnByValue:true,awaitPromise:true});
      if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text);
      return r.result.value;
    };
    const check = async (expression, label) => assert.ok(await value(expression), label);
    const wait = (expression, label) => until(() => value(expression), label);
    const click = async selector => value("document.querySelector(" + JSON.stringify(selector) + ").click()");
    const select = async (selector, v) => value("(()=>{const e=document.querySelector(" + JSON.stringify(selector) + ");e.value=" + JSON.stringify(v) + ";e.dispatchEvent(new Event('change',{bubbles:true}));})()");
    const goto = async (route, ready) => {
      const url = base + route;
      const r = await send("Page.navigate",{url});
      assert.equal(r.errorText, undefined, "Navigation");
      await wait("location.href.startsWith(" + JSON.stringify(url) + ") && document.readyState==='complete' && (" + ready + ")", route);
    };
    const viewport = (width,height) => send("Emulation.setDeviceMetricsOverride",{width,height,deviceScaleFactor:1,mobile:false});
    const screenshot = async name => {
      if (!process.env.TEAMPULSE_BROWSER_SCREENSHOTS) return;
      const shot = await send("Page.captureScreenshot",{format:"png",captureBeyondViewport:false});
      await fs.mkdir(process.env.TEAMPULSE_BROWSER_SCREENSHOTS,{recursive:true});
      await fs.writeFile(path.join(process.env.TEAMPULSE_BROWSER_SCREENSHOTS,name+".png"),Buffer.from(shot.data,"base64"));
    };
    const noPageOverflow = async label => {
      const metrics = await value("({viewport:document.documentElement.clientWidth,document:document.documentElement.scrollWidth,body:document.body.scrollWidth})");
      assert.ok(metrics.document <= metrics.viewport + 1 && metrics.body <= metrics.viewport + 1, label+" page overflow: "+JSON.stringify(metrics));
    };
    await viewport(1440,980);
    await goto("/", "!!document.querySelector('.cover')");
    await check("!document.querySelector('.topbar .tabs') && document.querySelector('.topbar .btn').pathname==='/login'", "guest home navigation");
    const authGeometry = async () => value(`(async()=>{await document.fonts.ready;
      const box = s => {const r=document.querySelector(s).getBoundingClientRect();return [r.x,r.y,r.width,r.height]};
      const a=document.querySelector('.auth-art'),v=a.querySelector('video'),cs=getComputedStyle(a);
      const tabs=[...document.querySelectorAll('.auth-switch a')];
      return {art:box('.auth-art'),radius:cs.borderRadius,clip:cs.overflow,background:cs.backgroundImage,
        form:box('.auth-box').slice(0,3),switch:box('.auth-switch'),tabWidths:tabs.map(t=>t.getBoundingClientRect().width),
        tabsFit:tabs.every(t=>t.scrollWidth<=t.clientWidth+1),bodyHeight:innerHeight,viewport:document.documentElement.clientWidth,
        theme:document.documentElement.dataset.theme,videoLoop:v.loop,videoHidden:v.hidden};
    })()`);
    const authSizes = [];
    for (const [width,height,theme] of [[1440,980,"light"],[1440,720,"light"],[1200,780,"dark"],[834,980,"light"],[390,844,"light"],[320,700,"light"]]) {
      await viewport(width,height);
      await send("Emulation.setEmulatedMedia",{features:[{name:"prefers-color-scheme",value:"dark"}]});
      let ref;
      await value(theme === "dark" ? "localStorage.setItem('tp-theme','dark')" : "localStorage.removeItem('tp-theme')");
      for (const route of ["/login","/register"]) {
        if (!ref) await goto(route, "!!document.querySelector('.auth-switch')");
        else { await click('.auth-switch a:not([aria-current])'); await wait("location.pathname==='/register' && document.readyState==='complete'", "switch to register"); }
        await check("!document.querySelector('header,.topbar,.tabs,.menu-toggle') && document.querySelector('.auth-switch [aria-current]').pathname===location.pathname", "auth header/tab");
        await check("[...document.querySelectorAll('.auth-switch a')].map(a=>a.pathname).join(',')==='/login,/register'", "auth routes");
        await noPageOverflow(route + "@" + width);
        const g=await authGeometry(), near=(a,b)=>Math.abs(a-b)<.75;
        assert.ok(g.tabsFit && near(g.tabWidths[0],g.tabWidths[1]),"equal non-clipped auth segments: "+JSON.stringify(g));
        assert.equal(g.theme,theme);assert.equal(g.videoLoop,false,"one-way animation retained");
        if(width>1150){assert.ok(near(g.art[0],16)&&near(g.art[1],16)&&near(g.art[3],height-32)&&g.radius==='24px'&&g.clip==='hidden',"inset rounded art: "+JSON.stringify(g));
          if(theme==='dark')assert.ok(g.background.includes('auth-dark.svg')&&g.videoHidden,"dark art retained");}
        else assert.equal(g.art[2],0,"hidden illustration on small screens");
        if(ref)for(const k of ['art','form','switch','tabWidths'])assert.ok(g[k].every((x,i)=>near(x,ref[k][i])),"identical login/register geometry "+k+": "+JSON.stringify({ref,g}));
        else ref=g;
        authSizes.push({route,width,height,theme,art:g.art,form:g.form,switch:g.switch,segments:g.tabWidths});
        await screenshot(route.slice(1)+"-"+width+"-"+height+"-"+theme);
      }
    }
    console.log("PASS auth geometry "+JSON.stringify(authSizes));
    await send("Emulation.setEmulatedMedia",{features:[]});
    await goto("/login", "!!document.querySelector('input[name=login]')");
    await value("document.querySelector('input[name=login]').value='graph-preview';document.querySelector('input[name=password]').value='preview-1234';document.querySelector('form').requestSubmit()");
    await wait("!!document.querySelector('.project-grid')", "sign-in redirect");
    await require("./mobile_project_menu.cjs")({project, goto, value, wait, click, viewport, screenshot, send});
    // Actual navigation link clicks (not mocked routes): compare stable header
    // geometry across active tabs, dark/light theme, scroll and mobile menu.
    const headerBaseline = process.env.TEAMPULSE_NAV_AUDIT === "baseline";
    const headerFailures=[];
    const requireHeader=(condition,label,details)=>{if(!condition)headerFailures.push(label+(details?' '+JSON.stringify(details):''));};
    const navLabels=["Обзор","Аналитика","Команда","Граф PR","Доска","Отчёты"];
    const visibleLogout = "(()=>{const f=[...document.querySelectorAll('.topbar form[action=\"/logout\"]')].find(f=>f.getBoundingClientRect().width>0 && f.getBoundingClientRect().height>0);return !!f && f.method==='post' && f.querySelector('input[name=csrf]')?.value.length>0 && f.querySelector('button')?.textContent.trim()==='Выйти'})()";
    const headerGeometry=()=>value(`(()=>{const out={}; const add=(k,n)=>{if(!n)return;const r=n.getBoundingClientRect();if(r.width<=0||r.height<=0||getComputedStyle(n).visibility==='hidden')return;out[k]=[r.x,r.y,r.width,r.height].map(x=>Math.round(x*100)/100)};
      for(const [k,sel] of Object.entries({bar:'.topbar',inner:'.topbar-in',brand:'.topbar .brand',theme:'.topbar .theme',toggle:'.topbar .menu-toggle',nav:'.topbar .tabs',settings:'.topbar .user a',logout:'.topbar form[action="/logout"] button',main:'main'}))add(k,document.querySelector(sel));
      for(const a of document.querySelectorAll('.topbar .tabs a:not(.mobile-link)'))add('tab:'+a.textContent.trim(),a);
      return {boxes:out,pwaHeight:document.querySelector(".pwa-tools")?.getBoundingClientRect().height||0,shift:window.__headerShift||[],scrollY,scrollHeight:document.documentElement.scrollHeight,windowHeight:innerHeight,position:getComputedStyle(document.querySelector('.topbar')).position,active:[...document.querySelectorAll('.topbar .tabs [aria-current]')].map(n=>n.textContent.trim())};
    })()`);
    const diffs=(a,b,keys,fields=[0,1,2,3])=>Object.fromEntries(keys.filter(k=>a[k]&&b[k]).map(k=>[k,Math.max(...fields.map(i=>Math.abs(a[k][i]-b[k][i]))) ]).filter(([,v])=>v>0.75));
    const headerMeasurements=[];
    for(const width of [1440,1200,834,390]) {
      await viewport(width,980);
      await goto("/projects", "!!document.querySelector('.project-grid')");
      requireHeader(await value(visibleLogout),"catalog visible CSRF logout@"+width);
      requireHeader(await value("!document.querySelector('.topbar .tabs,.topbar .menu-toggle')"),"catalog has no project tabs@"+width);
      await wait("!!document.querySelector('#tp-status')", "offline toolbar initialized");
      if(width>=641) await check("(()=>{const c=document.querySelector('#offline-controls').getBoundingClientRect(),p=document.querySelector('#tp-panel').getBoundingClientRect(),s=document.querySelector('#tp-status').getBoundingClientRect();return Math.abs(p.left-c.left)<1 && Math.abs(s.left-p.right-16)<1 && Math.abs((s.top+s.bottom)-(p.top+p.bottom))<2;})()", "offline label and connection status adjacent");
      await noPageOverflow("offline toolbar@"+width);
      await screenshot("header-catalog-"+width);
      await goto("/projects/"+project, "document.querySelector('.topbar .tabs [aria-current]')?.textContent.trim()==='Обзор'");
      let refClosed,refOpen;
      const routeData=[];
      for(const label of navLabels){
        if(label!==navLabels[0]){
          if(width<1151)await click(".menu-toggle");
          const links = width<=640 ? '.project-menu-tile' : '.topbar .tabs a:not(.mobile-link)';
          await value("[...document.querySelectorAll("+JSON.stringify(links)+")].find(n=>n.textContent.trim()==="+JSON.stringify(label)+").click()");
          await wait("document.readyState==='complete' && document.querySelector('.topbar .tabs [aria-current]')?.textContent.trim()==="+JSON.stringify(label),"nav "+label);
          if(width<1151)requireHeader(await value("document.querySelector('.menu-toggle').getAttribute('aria-expanded')==='false'"),"menu closes on navigation "+label+"@"+width);
        }
        await value("document.fonts.ready.then(()=>true)");
        await value("window.scrollTo(0,0)");
        if(label==="Обзор"||label==="Аналитика"){
          const cards=await value(`(()=>{const grid=document.querySelector('.dashboard-metrics'),els=[...grid.querySelectorAll('.metricbox')];return {
            labels:els.map(e=>e.firstChild.textContent.trim()),values:els.map(e=>e.querySelector('strong').textContent.trim()),
            columns:getComputedStyle(grid).gridTemplateColumns.split(' ').length, radius:els.map(e=>parseFloat(getComputedStyle(e).borderRadius)),
            colors:els.map(e=>[getComputedStyle(e).backgroundColor,getComputedStyle(e).color]),
            maxWidth:getComputedStyle(document.querySelector('main.page')).maxWidth,
            details:[...document.querySelectorAll('.dashboard-delivery-summary dt')].map(e=>e.textContent.trim())
          }})()`);
          const expected=label==="Обзор"?["Наблюдаемые практики","Коммиты","Коммиты с изменениями тестовых файлов","Авторы с активностью"]:["Наблюдаемые практики","Коммиты с изменениями тестовых файлов","Rework rate","Bus factor"];
          assert.deepEqual(cards.labels,expected,"restored KPI order "+label);
          assert.ok(cards.values.every(v=>v && !/undefined|NaN/.test(v)),"real KPI values");
          assert.equal(cards.columns,width<=760?2:4,"responsive KPI grid");
          assert.equal(cards.maxWidth,"1280px");
          assert.ok(cards.radius.every(r=>r>=16),"rounded KPI cards");
          assert.equal(cards.colors[0][1],"rgb(255, 255, 255)","first card white text");
          assert.ok(cards.colors.slice(1).every(c=>c[0]!==cards.colors[0][0]&&c[1]!=="rgb(255, 255, 255)"),"neutral cards dark text");
          assert.deepEqual(cards.details,["Среднее время до слияния","Выпусков за период","Открытых PR на конец периода"],"extra delivery metric values retained");
          await screenshot((label==="Обзор"?"dashboard-overview":"dashboard-analytics")+"-"+width);
        }
        if(label==="Доска"){
          await check("document.querySelector('.board-header h1').textContent==='Доска' && getComputedStyle(document.querySelector('.board-header .crumbs')).display!=='none'", "board heading and project name");
          await check("getComputedStyle(document.querySelector('.board-column')).backgroundColor==='rgb(232, 234, 235)' && getComputedStyle(document.querySelector('.board-card')).borderRadius==='16px'", "rounded cards on light gray columns");
          if(width>760) await check("getComputedStyle(document.querySelector('.board-column')).borderRadius==='24px' && document.querySelector('.board-column').offsetWidth===288", "original board column dimensions");
          await screenshot("kanban-"+width);
        }
        const closed=await headerGeometry();
        let opened=null, afterScroll=null;
        requireHeader(closed.active.length===1&&closed.active[0]===label,"single active tab@"+width,label);
        requireHeader(closed.boxes.bar&&closed.boxes.brand,"header visible@"+width,label);
        const keys=["bar","inner","brand","theme","toggle","nav","settings","logout",...navLabels.map(x=>"tab:"+x)];
        if(!refClosed)refClosed=closed.boxes;
        const closedShift=diffs(refClosed,closed.boxes,keys);
        requireHeader(!Object.keys(closedShift).length,"cross-page stable closed geometry "+label+"@"+width,closedShift);
        if(width<1151){
          await click(".menu-toggle");
          const shownNav = width<=640 ? '.project-menu-mobile' : '#project-nav';
          await wait("document.querySelector('.menu-toggle').getAttribute('aria-expanded')==='true' && document.querySelector("+JSON.stringify(shownNav)+").getBoundingClientRect().height>0","open menu");
          const open=opened=await headerGeometry();
          if(!refOpen)refOpen=open.boxes;
          const openShift=diffs(refOpen,open.boxes,keys);
          // Chromium may emit beforeinstallprompt while this menu is open:
          // ignore only the measured height delta of that independent install row.
          const openGeometry={...open.boxes,main:[...open.boxes.main]};
          openGeometry.main[1]-=open.pwaHeight-closed.pwaHeight;
          const anchorShift=diffs(closed.boxes,openGeometry,["brand","theme","toggle","bar","main"],[0,1,2]);
          requireHeader(!Object.keys(openShift).length,"cross-page stable menu open "+label+"@"+width,openShift);
          requireHeader(!Object.keys(anchorShift).length && Math.abs(closed.boxes.bar[3]-open.boxes.bar[3])<1,"menu overlay without topbar/body reflow "+label+"@"+width,anchorShift);
          if(label===navLabels[0])await screenshot("header-open-"+width);
          await value("document.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true}))");
          await wait("document.querySelector('.menu-toggle').getAttribute('aria-expanded')==='false'", "menu escape");
          if(label===navLabels[0] && !headerBaseline){
            await click(".menu-toggle");
            await click("main");
            await wait("document.querySelector('.menu-toggle').getAttribute('aria-expanded')==='false'", "outside click closes overlay");
          }
        }
        await click(".topbar .theme");
        await wait("document.documentElement.dataset.theme==='dark'","dark switch "+label);
        const dark=await headerGeometry();
        requireHeader(!Object.keys(diffs(closed.boxes,dark.boxes,keys)).length,"dark does not move header "+label+"@"+width,diffs(closed.boxes,dark.boxes,keys));
        if(label===navLabels[0])await screenshot("header-dark-"+width);
        if(label==="Обзор"||label==="Аналитика")await screenshot((label==="Обзор"?"dashboard-overview":"dashboard-analytics")+"-dark-"+width);
        await click(".topbar .theme");
        await wait("document.documentElement.dataset.theme==='light'","light restore");
        if(closed.scrollHeight>closed.windowHeight+100){
          await value("window.scrollTo(0,200)");
          await wait("scrollY>=100", "page scroll "+label);
          const scrolled=afterScroll=await headerGeometry();
          requireHeader(Math.abs(scrolled.boxes.bar[1])<1,"sticky header on scroll "+label+"@"+width,scrolled.position);
          await value("window.scrollTo(0,0)");
        }
        const final=await headerGeometry();
        const shiftMax=final.shift.reduce((max,x)=>Math.max(max,x.delta),0);
        requireHeader(shiftMax<1,"unexpected header layout shift "+label+"@"+width,final.shift);
        routeData.push({label,closed,opened,dark,afterScroll,final});
        await noPageOverflow("nav "+label+"@"+width);
      }
      headerMeasurements.push({width,routeData});
    }
    if(process.env.TEAMPULSE_BROWSER_SCREENSHOTS){
      await fs.mkdir(process.env.TEAMPULSE_BROWSER_SCREENSHOTS,{recursive:true});
      await fs.writeFile(path.join(process.env.TEAMPULSE_BROWSER_SCREENSHOTS,"header-measurements.json"),JSON.stringify({failures:headerFailures,measurements:headerMeasurements},null,2));
    }
    if(headerBaseline){
      console.log("HEADER BASELINE failures:",JSON.stringify(headerFailures));
      return;
    }
    assert.deepEqual(headerFailures,[],"header layout/navigation regression");
    await goto("/projects", "!!document.querySelector('.project-grid')");
    await check(visibleLogout,"catalog logout visible with CSRF");
    const invalidLogout=await value("(async()=>{const r=await fetch('/logout',{method:'POST',body:new URLSearchParams({csrf:'bad'}),redirect:'manual'});return r.status})()");
    assert.equal(invalidLogout,403,"logout invalid CSRF");
    await value("[...document.querySelectorAll('.topbar form[action=\"/logout\"]')].find(f=>f.getBoundingClientRect().width>0&&f.getBoundingClientRect().height>0).querySelector('button').click()");
    await wait("location.pathname==='/login' && !!document.querySelector('.auth-switch')", "logout via explicit upper button");
    const denied=await value("(async()=>{const r=await fetch('/api/projects');return r.status})()");
    assert.equal(denied,401,"logout clears access");
    await value("document.querySelector('input[name=login]').value='graph-preview';document.querySelector('input[name=password]').value='preview-1234';document.querySelector('form').requestSubmit()");
    await wait("!!document.querySelector('.project-grid')", "sign-in after logout");
    console.log("PASS native header: 24 real section navigation states, sticky scroll, stable active/theme geometry, mobile menu overlay, explicit catalog logout+CSRF");
    const graphRoute = "/projects/" + project + "/graph";
    for (const width of [1440,834,390]) {
      await viewport(width,980);
      await goto("/projects", "!!document.querySelector('.project-grid')");
      await check("!document.querySelector('.topbar .tabs,.topbar .menu-toggle') && document.querySelectorAll('.project-card').length===2", "project catalog no global tabs");
      await noPageOverflow("catalog@" + width);
      await screenshot("projects-"+width);
      await goto(graphRoute, "document.querySelector('.graph.analyzing aside')?.textContent.includes('PR #20')");
      await check("document.querySelector('.review-views button:first-child').getAttribute('aria-pressed')==='true' && !document.querySelector('.graph').hidden && document.getElementById('pr-board').hidden", "initial graph mode");
      await check("document.getElementById('pr-picker').value==='20'", "oldest active PR selected");
      await check("document.querySelector('.graph aside').textContent.includes('Alex') && document.querySelector('.graph aside').textContent.includes('Boris')", "real candidates");
      const dimensions = await value("(()=>{let c=document.querySelector('.graph canvas');return [c.clientWidth,c.clientHeight,c.width,c.height]})()");
      assert.ok(dimensions.every(d=>d>0), "visible canvas dimensions "+dimensions);
      await noPageOverflow("graph@" + width);
      await screenshot("graph-"+width);
    }
    // Foldable and widescreen: same graph, same live queue, no duplicated
    // assignment controls. The resize checks operate only on fixture data.
    await goto(graphRoute, "document.querySelector('.graph.analyzing aside')?.textContent.includes('PR #20')");
    const graphGeometry = () => value(`(() => {
      const box = sel => {const r=document.querySelector(sel).getBoundingClientRect();return [r.x,r.y,r.width,r.height]};
      const canvas=document.querySelector('.graph canvas');
      return {graph:box('.graph-main'),detail:box('.graph aside'),queue:box('#pr-board'),
        dock:document.querySelector('#reviews').hasAttribute('data-queue-dock'),
        hidden:document.querySelector('#pr-board').hidden,
        queueCount:document.querySelectorAll('#pr-board').length,flowCount:document.querySelectorAll('#flow').length,
        canvas:[canvas.clientWidth,canvas.clientHeight,canvas.width,canvas.height],
        fit:document.querySelector('.graph-zoom button:nth-of-type(2)').textContent};
    })()`);
    let wideFit;
    for (const [width,height] of [[320,700],[420,860],[600,900],[720,900],[834,980],[1000,1000],
      [1920,1080],[2560,1440],[3440,1440],[5120,1440]]) {
      await viewport(width,height);
      await wait(`innerWidth===${width} && document.querySelector('#reviews').hasAttribute('data-queue-dock')===${width>=4800}`,"responsive graph dock state");
      await delay(160);
      const g=await graphGeometry();
      assert.ok(g.canvas.every(n=>n>0) && g.queueCount===1 && g.flowCount===1,"single graph/queue@"+width+" "+JSON.stringify(g));
      assert.ok(g.canvas[0]===g.canvas[2]&&g.canvas[1]===g.canvas[3],"canvas raster matches layout@"+width);
      if (width>=720) assert.ok(g.detail[0]>=g.graph[0]+g.graph[2]-1&&Math.abs(g.detail[1]-g.graph[1])<2,"side-by-side graph and detail@"+width+" "+JSON.stringify(g));
      else assert.ok(g.detail[1]>=g.graph[1]+g.graph[3]-1,"folded graph then details@"+width);
      if(width>=4800) assert.ok(g.dock&&!g.hidden&&g.queue[0]>=g.detail[0]+g.detail[2]-1&&Math.abs(g.queue[1]-g.graph[1])<2,"real queue dock@"+width+" "+JSON.stringify(g));
      else assert.ok(!g.dock&&g.hidden,"queue separate outside 32:9");
      if(width===1920) wideFit=parseInt(g.fit,10);
      if(width>=2560) assert.ok(parseInt(g.fit,10)>=wideFit,"wide fit must not become smaller");
      await noPageOverflow("responsive graph@"+width);
    }
    await click(".review-views button:nth-child(2)");
    await wait("!document.querySelector('.graph').classList.contains('analyzing') && document.querySelector('.graph aside').textContent.includes('Иван')","32:9 history");
    await check("!document.querySelector('#pr-board').hidden && document.querySelector('#reviews').hasAttribute('data-queue-dock')","history keeps live dock");
    await click(".review-views button:first-child");
    await wait("document.querySelector('.graph.analyzing aside')?.textContent.includes('PR #20')","graph from history");
    await click(".review-views button:nth-child(3)");
    await check("!document.querySelector('#pr-board').hidden&&document.querySelector('.graph').hidden&&!document.querySelector('#reviews').hasAttribute('data-queue-dock')","full queue tab");
    await click(".review-views button:first-child");
    await wait("!!document.querySelector('#flow article .flow-row-links button')","dock populated");
    await click("#flow article .flow-row-links button");
    await wait("!!document.querySelector('#flow .flow-modal[open]')","dock detail dialog");
    await viewport(834,980);
    await wait("document.querySelector('.review-views button:nth-child(3)').getAttribute('aria-pressed')==='true'&&!document.querySelector('#pr-board').hidden&&!!document.querySelector('#flow .flow-modal[open]')","resize preserves open dock modal");
    await click("#flow .flow-modal .pr-dialog-header button");
    await click(".review-views button:first-child");
    await wait("document.querySelector('.graph.analyzing aside')?.textContent.includes('PR #20')&&document.querySelector('#pr-board').hidden","return to compact graph");
    console.log("PASS foldable/widescreen Graph PR: 10 viewports, live dock, history, full queue, modal preserved on resize");
    for(const width of [390,320]){
      await viewport(width,980);
      await goto("/projects", "!!document.querySelector('.project-grid')");
      const cards=await value("(()=>{const a=[...document.querySelectorAll('.project-card')].map(x=>x.getBoundingClientRect());const b=[...document.querySelectorAll('.project-link')].map(x=>({scroll:x.scrollWidth,width:x.clientWidth}));return {a:a.map(x=>({x:x.x,y:x.y,width:x.width})),b}})()");
      assert.ok(cards.a[1].x>cards.a[0].x && Math.abs(cards.a[1].y-cards.a[0].y)<2 && cards.a.every(c=>c.width>=130) && cards.b.every(c=>c.scroll<=c.width+1),"two-column catalog@"+width+" "+JSON.stringify(cards));
      await noPageOverflow("catalog@"+width);
      await check(visibleLogout,"narrow catalog visible logout@"+width);
      await screenshot("projects-"+width);
    }
    await viewport(1440,980);
    await goto(graphRoute, "document.querySelector('.graph.analyzing aside')?.textContent.includes('PR #20')");
    await click(".topbar .theme");
    await wait("document.documentElement.dataset.theme==='dark'","dark theme");
    await noPageOverflow("dark graph@1440");
    await screenshot("graph-dark-1440");
    await click(".topbar .theme");
    await wait("document.documentElement.dataset.theme==='light'","light theme");
    await click(".graph .review-files .graph-row");
    await wait("document.querySelector('.graph aside .review-detail-context')?.textContent==='main.go'", "file node selection");
    await check("document.querySelector('.graph aside').textContent.includes('Alex')", "file knowledge");
    await value("[...document.querySelectorAll('.graph aside button')].find(b=>b.textContent.includes('К обзору')).click()");
    await click(".graph aside .review-candidate");
    await wait("document.querySelector('.graph aside .review-detail-context')?.textContent==='Alex'", "candidate node selection");
    await check("!!document.querySelector('.graph aside .review-pr-header') && !!document.querySelector('.graph aside .review-action')", "candidate selection preserves PR and action");
    await click(".graph aside .review-action");
    await wait("document.getElementById('pr-detail').open", "assignment dialog");
    await check("document.querySelector('#pr-content .pr-choices').textContent.includes('Alex') && !document.querySelector('#pr-content .pr-choices').textContent.includes('Writer')", "self-review unavailable");
    await value("[...document.querySelectorAll('#pr-content .pr-choices label')].find(l=>l.textContent.startsWith('Alex')).querySelector('input').click()");
    await value("[...document.querySelectorAll('#pr-content button')].find(b=>/Сохранить назначение|Сохранить выбор/.test(b.textContent)).click()");
    await wait("document.querySelector('#pr-content .pr-success') || [...document.querySelectorAll('#pr-content .pr-choices label')].find(l=>l.textContent.startsWith('Alex'))?.querySelector('input:checked')", "assignment success");
    await wait("document.querySelector('#pr-content').textContent.includes('Локально')", "assignment audit recorded");
    await click("#pr-close");
    await select("#pr-picker","30");
    await wait("document.querySelector('.graph aside').textContent.includes('PR #30')", "select another PR");
    await check("/Недостаточно.*истории/.test(document.querySelector('.graph aside').textContent)", "no history not fabricated");
    await click(".review-views button:nth-child(2)");
    await wait("!document.querySelector('.graph').classList.contains('analyzing') && document.querySelector('.graph aside').textContent.includes('Иван')", "file history");
    await check("!document.getElementById('graphFilters').hidden && document.getElementById('pr-picker').hidden", "history filters");
    await click(".review-views button:nth-child(3)");
    await check("!document.getElementById('pr-board').hidden && document.querySelector('.graph').hidden", "queue view");
    const autoSwitch = '#flow [role="switch"]';
    const switchState = on => `document.querySelector('${autoSwitch}')?.getAttribute('aria-checked')==='${on}'`;
    await wait(switchState(false), "auto assignment off by default");
    await check(`document.querySelectorAll('${autoSwitch}').length===1 && document.querySelector('${autoSwitch}').textContent.includes('Только в TeamPulse')`, "one local auto switch");
    await screenshot("graph-queue");
    await click(autoSwitch);
    await wait(switchState(true), "auto assignment enabled");
    await check("document.querySelector('#flow .flow-list').textContent.includes('#30 ') && !document.querySelector('#flow .flow-list').textContent.includes('#40 ')", "missing file history stays in queue");
    await goto("/projects", "!!document.querySelector('.project-grid')");
    await goto(graphRoute + "#pulls", switchState(true));
    await click("#flow .pr-tabs button:nth-child(2)");
    await wait("document.querySelector('#flow .flow-list').textContent.includes('@eva')", "auto reviewer in active tab");
    await check("document.querySelectorAll('#flow article').length===2 && document.querySelector('#flow .flow-list').textContent.includes('@Alex')", "manual choice retained");
    for (const width of [1440,834,390,320]) {
      await viewport(width,980);
      await noPageOverflow("auto assignment@" + width);
      await screenshot("auto-assignment-" + width);
    }
    await value("document.querySelector('#flow [role=switch]').focus()");
    await send("Input.dispatchKeyEvent",{type:"keyDown",key:" ",code:"Space",windowsVirtualKeyCode:32});
    await send("Input.dispatchKeyEvent",{type:"keyUp",key:" ",code:"Space",windowsVirtualKeyCode:32});
    await wait(switchState(false), "disable auto assignment from the keyboard");
    await viewport(1440,980);
    await goto("/projects", "!!document.querySelector('.project-grid')");
    await goto(graphRoute + "#pulls", switchState(false));
    await check("document.querySelectorAll('#flow article').length===2 && document.querySelector('#flow .flow-list').textContent.includes('@eva')", "disable preserved assignments");
    console.log("PASS auto assignment: one switch, persistent enable/disable, keyboard, local assignment, manual choice and no-match queue, four viewport sizes");
    await value("document.getElementById('pr-legacy').open=true");
    await wait("!!document.querySelector('#pr-list article')", "legacy queue populated");
    await select("#pr-filters select[name=queue]","");
    await value("let q=document.querySelector('#pr-filters input[name=q]');q.value='New PR';q.dispatchEvent(new Event('input',{bubbles:true}))");
    await check("document.querySelectorAll('#pr-list article').length===1 && document.querySelector('#pr-list article').textContent.includes('New PR')", "queue filters");
    await click(".review-views button:first-child");
    await select("#pr-picker","");
    await wait("document.querySelector('.graph').classList.contains('tree-view') && document.querySelector('.graph aside').textContent.includes('Коммит')", "explicit tree");
    await goto("/projects/"+emptyProject+"/graph", "document.querySelector('.graph').classList.contains('tree-view') && document.querySelector('.graph aside').textContent.includes('Коммит')");
    await check("document.getElementById('pr-picker').value==='' && !document.querySelector('.graph').classList.contains('analyzing')", "no active PR: tree fallback");
    await screenshot("graph-empty");
    const teamLayout = async id => {
      await goto("/projects/"+id+"?view=team&from=2001-01-01&to=2001-01-02", "!!document.querySelector('.contributors .team-status')");
      await value("document.fonts.ready.then(()=>true)");
      return value("[...document.querySelectorAll('.trail,.heading,.metrics,.contributors')].map(e=>e.getBoundingClientRect().top)");
    };
    const teamPositions = await teamLayout(project);
    assert.deepEqual(await teamLayout(emptyProject),teamPositions,"sync error keeps team metrics and table in place");
    await check("!!document.querySelector('.team-status [role=alert] a')", "source settings remain accessible");
    await screenshot("team-sync-error");
    const authChecks = await value(`(async()=>{
      const url='/api/projects/${project}/pulls/20/reviewers';
      const csrf=(await (await fetch('/projects/${project}/graph')).text()).match(/data-csrf="([^"]+)"/)?.[1];
      const body=JSON.stringify({Before:['Alex'],After:['Writer'],Publish:false});
      const badCsrf=await fetch(url,{method:'PUT',headers:{'Content-Type':'application/json'},body});
      const selfReview=await fetch(url,{method:'PUT',headers:{'Content-Type':'application/json','X-CSRF-Token':csrf},body});
      return [badCsrf.status,selfReview.status];
    })()`);
    assert.deepEqual(authChecks,[403,400],"CSRF and self-review protection");
    await viewport(390,980);
    await goto("/projects/"+project+"/board", "!!document.querySelector('.board-modal-scrim')");
    await check("document.querySelector('#card-4 .board-card-weight').textContent.trim()==='2+' && !document.querySelector('#card-5 .board-card-weight')", "positive weight cyan plus and no zero badge");
    const boardGeometry = await value("(()=>{const t=document.querySelector('.board-track'),s=document.querySelector('.board-scroll'),[a,b]=t.querySelectorAll('.board-column');return {display:getComputedStyle(t).display,scroll:s.scrollWidth,viewport:s.clientWidth,delta:Math.abs(a.getBoundingClientRect().top-b.getBoundingClientRect().top),width:a.getBoundingClientRect().width}})()");
    assert.equal(boardGeometry.display,"flex");
    assert.ok(boardGeometry.scroll>boardGeometry.viewport && boardGeometry.delta<2 && Math.abs(boardGeometry.width-300)<2, "mobile horizontal board: "+JSON.stringify(boardGeometry));
    await noPageOverflow("board@390");
    await screenshot("board-390");
    for (const selector of [".board-create>summary",".board-column-menu>summary",".board-card-editor>summary",".board-add-card>summary"]) {
      await click(selector);
      await wait("!!document.querySelector('details[open][data-board-dialog] > .board-form[role=dialog][aria-modal=true]') && !document.querySelector('.board-modal-scrim').hidden","mobile board modal "+selector);
      await check("(()=>{const f=document.querySelector('details[open][data-board-dialog] > .board-form');return f.elements.csrf.value.length>0 && f.elements.revision.value.length>0 && new URL(f.getAttribute('action'),location.href).pathname.endsWith('/board') && getComputedStyle(f).position==='fixed' && getComputedStyle(f).zIndex==='101' && getComputedStyle(document.querySelector('.board-modal-scrim')).zIndex==='100'})()", "mobile overlay retains form fields/action");
      await check("document.activeElement?.matches('.board-dialog-head button')","mobile dialog initial focus");
      await screenshot("board-modal-"+selector.split('>')[0].slice(1));
      if (selector.includes("column")) {
        await value("document.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true}))");
      } else {
        await click("details[open][data-board-dialog] .board-dialog-head button");
      }
      await wait("document.querySelector('.board-modal-scrim').hidden && !document.querySelector('details[open][data-board-dialog]')","dismiss mobile board");
      await check("document.activeElement===document.querySelector("+JSON.stringify(selector)+")","focus restored to opener");
    }
    await send("Network.clearBrowserCookies");
    await goto("/login", "!!document.querySelector('input[name=login]')");
    await value("document.querySelector('input[name=login]').value='graph-intruder';document.querySelector('input[name=password]').value='preview-1234';document.querySelector('form').requestSubmit()");
    await wait("location.pathname==='/' && document.readyState==='complete'", "unauthorized user sign-in");
    const outside = await value(`(async()=>{const r=await fetch('/api/projects/${project}/pulls'); const b=await r.text();return [r.status,b.includes('Active reviewer candidate example')]})()`);
    assert.deepEqual(outside,[404,false],"nonmember cannot discover PR");
    assert.deepEqual(errors,[], "uncaught browser exceptions");
    console.log("PASS native Chromium: 6 auth routes, 3 project catalogs, 3 PR graph sizes, selection, local assignment, history, queue filters, manual/no-active fallback, mobile board scroll+4 dialogs+weights, CSRF/self-review/nonmember isolation; zero uncaught JS exceptions");
  } finally {
    if (socket) socket.close();
    chrome.kill("SIGTERM");
    await Promise.race([new Promise(resolve=>chrome.once("exit",resolve)),delay(2000)]);
    await fs.rm(profile,{recursive:true,force:true,maxRetries:3,retryDelay:100}).catch(()=>{});
  }
}
run().catch(err=>{console.error(err);process.exitCode=1;});
