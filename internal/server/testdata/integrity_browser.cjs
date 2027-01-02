// Chromium DevTools Protocol via Node's built-in WebSocket; no external npm dependencies.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const os = require("node:os");
const path = require("node:path");
const { spawn } = require("node:child_process");
const [base, project, bin] = process.argv.slice(2);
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
      if(metrics.document>metrics.viewport+1||metrics.body>metrics.viewport+1){
        const wide=await value(`[...document.querySelectorAll('main,main *')].filter(n=>{const r=n.getBoundingClientRect();return r.right>innerWidth+1&&r.width>0&&!n.closest('.table-wrap')}).sort((a,b)=>b.getBoundingClientRect().width-a.getBoundingClientRect().width).slice(0,15).map(n=>[n.tagName,n.id,String(n.className),Math.round(n.getBoundingClientRect().width),Math.round(n.getBoundingClientRect().right)])`);
        assert.fail(label+" page overflow: "+JSON.stringify({metrics,wide}));
      }
    };

    await viewport(1440,900);
    await goto("/login", "!!document.querySelector('input[name=login]')");
    await value("document.querySelector('input[name=login]').value='integrity-browser'; document.querySelector('input[name=password]').value='preview-1234';document.querySelector('form').requestSubmit()");
    await wait("location.pathname==='/' && document.readyState==='complete'", "fixture sign-in");
    await goto("/projects/"+project+"?view=analytics", "!!document.querySelector('#evidence-coverage')");
    await check("document.querySelector('#quality-score').textContent.includes('Недостаточно данных')","no synthetic quality rating");
    await check("document.querySelector('#evidence-coverage').textContent.includes('результаты CI не подключены')", "journal/CI separated");
    await check("document.querySelector('#evidence-coverage details table') !== null", "activity evidence rows");
    for (const width of [1440,834,390]) {
      await viewport(width,900);
      await delay(350);
      for (const theme of ["light","dark"]) {
        await value("document.documentElement.dataset.theme="+JSON.stringify(theme)+";document.querySelector('#evidence-coverage details').open=true;");
        await value("document.querySelector('#evidence-coverage').scrollIntoView({block:'center'});");
        await noPageOverflow(theme+" "+width+" analytics");
        await check(`(()=>{const el=document.querySelector('#evidence-coverage');const r=el.getBoundingClientRect();return r.width>0&&r.left>=0&&r.right<=innerWidth+1&&getComputedStyle(el).display!=='none'})()`,"evidence panel within viewport");
        await screenshot("integrity-"+theme+"-"+width);
      }
    }
    await viewport(390,900);
    await goto("/projects/"+project+"?view=team","!!document.querySelector('.dashboard-team-contributors')");
    for(const theme of ["light","dark"]){
       await value("document.documentElement.dataset.theme="+JSON.stringify(theme));
       await check("document.body.innerText.includes('Вероятное распределение знаний')", "knowledge uncertainty visible");
       await noPageOverflow(theme+" mobile team");
    }
    assert.deepEqual(errors,[], "uncaught browser exceptions");
    console.log("PASS analytics integrity evidence and team knowledge, light/dark desktop/tablet/mobile without page overflow");
  } finally {
    if (socket) socket.close();
    chrome.kill("SIGTERM");
    await Promise.race([new Promise(resolve=>chrome.once("exit",resolve)),delay(2000)]);
    await fs.rm(profile,{recursive:true,force:true,maxRetries:3,retryDelay:100}).catch(()=>{});
  }
}
run().catch(err=>{console.error(err);process.exitCode=1;});
