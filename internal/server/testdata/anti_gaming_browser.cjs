// Chromium DevTools Protocol via Node's built-in WebSocket; no external npm dependencies.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const os = require("node:os");
const path = require("node:path");
const { spawn } = require("node:child_process");
const [base, bin, project, alice, bob] = process.argv.slice(2);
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
  const profile = await fs.mkdtemp(path.join(os.tmpdir(), "tp-score-browser-"));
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


    await viewport(1440,900);
    await goto("/login","!!document.querySelector('input[name=login]')");
    await select("input[name=login]","anti-browser");
    await select("input[name=password]","browser-password");
    await value("document.querySelector('input[name=login]').form.requestSubmit()");
    await wait("!!document.querySelector('.catalog-account')","password login");
    const board="/projects/"+project+"/board";
    await goto(board,"!!document.querySelector('.board-track')");
    await check("document.documentElement.dataset.theme==='light'","light theme");
    const open = async s => {
      await value("(()=>{const d=document.querySelector("+JSON.stringify(s)+");if(!d.open)d.querySelector('summary').click()})()");
      await wait("!!document.querySelector("+JSON.stringify(s+" .board-form[role=dialog]")+")","open "+s);
    };
    const set = async (s,name,v) => select(s+" [name="+name+"]",String(v));
    const revision = () => value("Number(document.querySelector('.board-move-form input[name=revision]').value)");
    const submit = async (s, action) => {
      const rev=await revision();
      const button=s+" button[name=action][value="+action+"]";
      await check("!!document.querySelector("+JSON.stringify(button)+") && !document.querySelector("+JSON.stringify(button)+").disabled","action available "+action);
      await click(button);
      await wait("document.readyState==='complete' && Number(document.querySelector('.board-move-form input[name=revision]')?.value)>"+rev,"submit "+action+" on "+s);
    };
    const add="#column-1 .board-add-card";
    await open(add);
    await set(add,"title","Release notes and pair work");
    await set(add,"author",alice);
    await set(add,"points",8);
    await submit(add,"card-add");
    await open(add);
    await set(add,"title","Peer documentation");
    await set(add,"result",4);
    await set(add,"author",bob);
    await set(add,"points",3);
    await submit(add,"card-add");
    const root="#card-4 .board-card-editor",child="#card-5 .board-card-editor";
    await open(root);
    await submit(root,"card-approve-plan");
    await open(root);
    await check("document.querySelector("+JSON.stringify(root+" input[name=points]") + ").readOnly","approved points locked in UI");
    await submit(root,"card-start");
    await viewport(390,844);
    await open(child);
    const geometry=async s=>value("(()=>{const f=document.querySelector("+JSON.stringify(s+" .board-form")+"),r=f.getBoundingClientRect();return {left:r.left,right:r.right,top:r.top,bottom:r.bottom,w:innerWidth,h:innerHeight,scrollW:f.scrollWidth,clientW:f.clientWidth,page:document.documentElement.scrollWidth,screen:document.documentElement.clientWidth,scrim:!document.querySelector('.board-modal-scrim').hidden}})()");
    for(const width of [390,320]){
      await viewport(width,844);
      const g=await geometry(child);
      assert.ok(g.scrim,"underlying board dimmed");
      assert.ok(g.left>=-1 && g.right<=g.w+1 && g.top>=-1 && g.bottom<=g.h+1,"mobile drawer in viewport "+JSON.stringify(g));
      assert.ok(g.scrollW<=g.clientW+2 && g.page<=g.screen+2,"no unintended horizontal overflow "+JSON.stringify(g));
    }
    await viewport(390,844);
    await set(child,"column",3);
    await set(child,"evidence_note","Peer documentation verified against the specification");
    await click(child+" input[name=confirmed]");
    await submit(child,"card-close");
    await open(root);
    await set(root,"column",3);
    await set(root,"evidence_kind","artifact");
    await set(root,"evidence_ref","doc:browser-fixture");
    await set(root,"evidence_note","Owner verified accepted documentation and implementation");
    await click(root+" input[name=confirmed]");
    await value("document.querySelector("+JSON.stringify(root+" .board-form")+").scrollTop=100000");
    await submit(root,"card-close");
    await check("document.querySelector('#card-4').innerText.includes('Принято') && document.querySelector('#card-5').innerText.includes('Принято')","accepted cards visible");
    const team="/projects/"+project+"?view=team";
    await goto(team,"!!document.querySelector('#zerocracy')");
    await check("document.querySelector('#zerocracy').innerText.includes('Принятые баллы: 8')","actual accepted 8 points");
    await click("#zerocracy details.log summary");
    await check("document.querySelector('#zerocracy').innerText.includes('artifact:doc:browser-fixture')","accepted evidence preserved in visible journal");
    await check("document.querySelector('#zerocracy').innerText.includes('Alice') && document.querySelector('#zerocracy').innerText.includes('Bob')","both recipients displayed");
    await check("document.documentElement.scrollWidth<=document.documentElement.clientWidth+2","journal mobile fits");
    await viewport(1440,900);
    await check("document.documentElement.scrollWidth<=document.documentElement.clientWidth+2","journal desktop fits");
    const link="#zerocracy a[href$='#card-4']";
    await check("!!document.querySelector("+JSON.stringify(link)+") && document.querySelector("+JSON.stringify(link)+").origin===location.origin","safe same-origin source link to accepted root");
    await click(link);
    await wait("document.readyState==='complete' && location.pathname==="+JSON.stringify(board)+" && location.hash==='#card-4' && !!document.querySelector('#card-4')","ledger source link navigates to original card");
    await open(root);
    await check("document.querySelector("+JSON.stringify(root)+").innerText.includes('doc:browser-fixture')","original card displays acceptance evidence");
    assert.deepEqual(errors,[],"JS exceptions during interaction");
    console.log("PASS browser: real login, create root and paid child, approve/start, mobile drawer 320/390, complete child then root with actual evidence, shared contribution 5+3 in visible journal, source link to original accepted card; desktop/mobile layouts");
  } finally {
    if (socket) socket.close();
    chrome.kill("SIGTERM");
    await Promise.race([new Promise(resolve=>chrome.once("exit",resolve)),delay(2000)]);
    await fs.rm(profile,{recursive:true,force:true,maxRetries:3,retryDelay:100}).catch(()=>{});
  }
}
run().catch(err=>{console.error(err);process.exitCode=1;});
