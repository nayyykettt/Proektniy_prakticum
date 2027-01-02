// Chromium DevTools Protocol via Node's built-in WebSocket; no external npm dependencies.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const os = require("node:os");
const path = require("node:path");
const { launchChrome } = require("./chromium_process.cjs");
const [base, bin] = process.argv.slice(2);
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
  try {
    for (const cold of [false,true]) {
      await fs.rm(path.join(profile,"DevToolsActivePort"),{force:true});
      await launch(profile,cold);
    }
  } finally {
    await fs.rm(profile,{recursive:true,force:true,maxRetries:3,retryDelay:100});
  }
}
async function launch(profile,cold) {
  const chrome = launchChrome(bin, profile);
  let socket,inspect;
  try {
    const port = await chrome.debuggingPort();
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
    inspect=value;
    const check = async (expression, label) => assert.ok(await value(expression), label);
    const wait = (expression, label) => until(() => value(expression), label);
    const click = async selector => value("document.querySelector(" + JSON.stringify(selector) + ").click()");
    const goto = async (route, ready) => {
      const url = base + route;
      const r = await send("Page.navigate",{url});
      assert.equal(r.errorText, undefined, "Navigation");
      await wait("location.href.startsWith(" + JSON.stringify(url) + ") && document.readyState==='complete' && (" + ready + ")", route);
    };
    const viewport = (width,height) => send("Emulation.setDeviceMetricsOverride",{width,height,deviceScaleFactor:1,mobile:false});
    const login = async (user,password,remember=false) => {
      await goto("/login","!!document.querySelector('[name=login]')");
      if (remember) await click('[name=remember]');
      await value(`document.querySelector('[name=login]').value='${user}';document.querySelector('[name=password]').value='${password}';document.querySelector('form').requestSubmit()`);
      await wait("location.pathname==='/' && !!document.querySelector('#tp-panel')","login");
    };
    const checkPersistentCookies = async stage => {
      // Never output the cookie values. The offline view needs the persistent
      // tp_view marker, and online replay after restart needs tp_session.
      const {cookies} = await send("Network.getCookies",{urls:[base]});
      const persistent = name => cookies.some(c=>c.name===name && !c.session && c.expires > Date.now()/1000);
      assert.deepEqual({session:persistent("tp_session"), view:persistent("tp_view")},
        {session:true, view:true}, stage + " persistent cookies");
    };
    if (!cold) {
      // Cold restart requires explicit persistent sign-in. Other fixture
      // users continue to exercise normal browser-session authentication.
      await login("offline-owner","owner-password",true);
      await click("#tp-panel summary");
      await wait("!!document.querySelector('#tp-choices input:checked')","catalog");
      assert.equal(await value("window.teamPulseReady"),true);
      assert.deepEqual((await send("Page.getAppManifest")).errors,[]);
      console.log(await send("Browser.getVersion"), await send("Page.getInstallabilityErrors"));
      await click("#tp-save");
      await wait("document.querySelector('#tp-ready').textContent.includes('Готово')","download");
      await check("(async()=> (await caches.keys()).length>0 && !(await caches.match('/api/offline')))()","cache policy");
      await fetch(base+"/test/update");
      await value("(async()=>{await (await navigator.serviceWorker.ready).update()})()");
      await wait("!!document.querySelector('.pwa-action:last-child:not([hidden])')","waiting update");
      await click(".pwa-action:last-child");
      await wait("document.querySelector('#tp-ready')?.textContent.includes('Готово') && document.querySelector('.pwa-action:last-child').hidden && !document.querySelector('#tp-panel').open","update activated");
      await fetch(base+"/test/break");
      await click("#tp-sync");
      await wait("document.querySelector('#tp-status').textContent.includes('Ошибка') && !document.querySelector('#tp-sync').disabled","interrupted transfer settled");
      // The old snapshot must survive the interrupted transfer. Read the real
      // IndexedDB state (with the normal integrity validation) before shutdown.
      assert.deepEqual(await value(`(async()=>{
        const db=await import('/static/offline-db.js'), cfg=await db.config(), meta=await db.metadata();
        return {valid:db.valid(cfg), count:meta.length, commits:meta.length?(await db.snapshot(meta[0])).commits.length:0};
      })()`), {valid:true,count:1,commits:5}, "valid snapshot before restart");
      await checkPersistentCookies("warm");
      assert.ok((await fetch(base+"/test/disconnect")).ok,"disconnect origin");
      // Kill signals need not flush Chromium's async cookie and storage
      // writes. Request a normal browser exit and wait for the actual process
      // to finish before opening this profile again. The origin stays down.
      const exited = chrome.waitForExit();
      await Promise.race([send("Browser.close"), exited]);
      await exited;
      return;
    }
    await checkPersistentCookies("cold");
    await goto("/offline","!!document.querySelector('.ov-tiles')");
    await check("document.querySelector('.ov-tiles strong').textContent==='5'","offline metrics");
    await wait("document.querySelector('#tp-status').textContent.includes('Офлайн')","connection unavailable");
    const network = offline=>send("Network.emulateNetworkConditions",{offline,latency:0,downloadThroughput:-1,uploadThroughput:-1});
    await network(true);
    await click(".ov-tab:nth-child(3)");
    await wait("!!document.querySelector('.ov-graph line')","graph edges");
    await check("(()=>{let g=document.querySelector('.ov-graph'),a=g.getAttribute('viewBox'); g.dispatchEvent(new KeyboardEvent('keydown',{key:'+'}));return a!==g.getAttribute('viewBox')})()","graph zoom");
    for (const width of [320,768,1100,360]) {
      await viewport(width,740);
      await check("document.documentElement.scrollWidth<=innerWidth+1","overflow "+width);
    }
    await click(".ov-tab:nth-child(4)");
    await value("const search=document.querySelector('[type=search]');search.value='step 2';search.dispatchEvent(new Event('input'))");
    await wait("document.querySelectorAll('.ov-body summary').length===1 && document.querySelector('.ov-body').textContent.includes('step 2')","local search");
    await click(".ov-controls button");
    await click(".ov-tab:nth-child(5)");
    await wait("document.querySelector('.ov-body summary')?.textContent.includes('Review test')","PR list");
    await click(".ov-body summary");
    await wait("!!document.querySelector('.ov-body button.ov-link')","candidate");
    await click(".ov-body button.ov-link");
    await wait("document.querySelector('#tp-queue').textContent.includes('Ожидает')","outbox");
    await fetch(base+"/test/reconnect");
    await network(false);
    await wait("!document.querySelector('#tp-queue').textContent && document.querySelector('#tp-status').textContent.startsWith('Онлайн')","automatic replay");
    await wait("!document.querySelector('#tp-sync').disabled","sync settled");
    // Simulate quota failure on the second put, after the payload write
    // is scheduled. Exercise rollback in Chromium's real IndexedDB.
    await check(`(async()=>{
      const db=await import('/static/offline-db.js');
      const cfg=await db.config(), [old]=await db.metadata();
      const put=IDBObjectStore.prototype.put;
      IDBObjectStore.prototype.put=function(...args){
        if(this.name==="metadata") throw new DOMException("quota","QuotaExceededError");
        return put.apply(this,args);
      };
      try {
        await db.commit(cfg,{...old,etag:"bad"},new ArrayBuffer(64));
        return false;
      } catch(e) {
        return e.name==='QuotaExceededError' && (await db.snapshot((await db.metadata())[0])).commits.length===5;
      } finally { IDBObjectStore.prototype.put=put; }
    })()`,"quota rollback");
    await value(`(async()=>{
      const db=await import('/static/offline-db.js'),cfg=await db.config();
      await db.configure(cfg,{...cfg,expires:Date.now()+400});
      document.dispatchEvent(new Event('visibilitychange'));
    })()`);
    await wait("!document.querySelector('.ov') && !document.querySelector('#tp-saved').textContent","expired access");
    await goto("/projects","!!document.querySelector('#tp-panel')");
    await click("#tp-panel summary");
    await wait("!!document.querySelector('#tp-choices input:checked')","new selection");
    await click("#tp-save");
    await wait("document.querySelector('#tp-ready').textContent.includes('Готово')","reloaded data");
    // A stale transaction from a previous session must not erase this profile.
    await check(`(async()=>{
      const db=await import('/static/offline-db.js'), cfg=await db.config();
      try { await db.clear('wrong-session'); return false; }
      catch { return (await db.config()).generation===cfg.generation; }
    })()`,"stale purge fenced");
    // Keep a second server-rendered authenticated page open across logout.
    // The first page will broadcast cache clearing before the logout POST;
    // its sibling must also stop displaying private server-rendered content.
    const openStale=async()=>{
      const {targetId:staleID}=await send("Target.createTarget",{url:base+"/projects",background:true});
      const staleURL = await until(async()=>(await (await fetch("http://127.0.0.1:" + port + "/json/list")).json()).find(t=>t.id===staleID),"second page target");
      assert.ok(staleURL,"second page target");
      const staleSocket = new WebSocket(staleURL.webSocketDebuggerUrl);
      await new Promise((resolve,reject)=>{staleSocket.onopen=resolve;staleSocket.onerror=reject;});
      let seq=0;
      const stalePending=new Map();
      staleSocket.onmessage=e=>{
        const m=JSON.parse(e.data);
        if (!m.id) return;
        const callback=stalePending.get(m.id);
        if(callback){stalePending.delete(m.id);callback(m.result);}
      };
      const staleSend=(method,params={})=>new Promise(resolve=>{
        const n=++seq;stalePending.set(n,resolve);staleSocket.send(JSON.stringify({id:n,method,params}));
      });
      await until(async()=>{
        const state=await staleSend("Runtime.evaluate",{expression:"location.pathname==='/projects' && !!document.querySelector('#tp-panel')",returnByValue:true});
        return state?.result?.value;
      },"second authenticated page");
      return {staleID,staleSocket,staleSend};
    };
    let {staleID,staleSocket,staleSend}=await openStale();
    await click("form[action='/logout'] button");
    await wait("location.pathname==='/login'","logout");
    await check("(async()=>!(await (await import('/static/offline-db.js')).config()))()","storage cleared");
    await staleSend("Page.bringToFront");
    await until(async()=>{
      const state=await staleSend("Runtime.evaluate",{expression:"location.pathname==='/login' || document.documentElement.hidden",returnByValue:true});
      return state?.result?.value;
    },"stale authenticated page hidden or redirected");
    await send("Target.closeTarget",{targetId:staleID});
    staleSocket.close();
    await send("Page.bringToFront");
    await login("offline-next","next-password");
    await check("!document.querySelector('#tp-saved').textContent","user isolation");
    // Delete only the empty disposable account. Seed a local profile and
    // a distinct cache so Clear-Site-Data and the login cleanup are verified.
    await goto("/account","!!document.querySelector('form[action=\"/account/delete\"]')");
    ({staleID,staleSocket,staleSend}=await openStale());
    await check(`(async()=>{
      const db=await import('/static/offline-db.js'),scope=db.marker();
      const user=Number(document.querySelector('#offline-controls').dataset.user);
      await db.configure(await db.config(),{scope,user,ids:[],days:30,expires:Date.now()+60000,generation:crypto.randomUUID()});
      await (await caches.open('teampulse-deletion-fixture')).put('/test/deletion-cache',new Response('disposable'));
      return !!(await db.config()) && !!(await caches.match('/test/deletion-cache'));
    })()`,"deletion fixture seeded");
    await value(`document.querySelector('[name=confirm]').value='offline-next';
      document.querySelector('form[action="/account/delete"] [name=password]').value='next-password';`);
    await click("form[action='/account/delete'] button");
    await wait("location.pathname==='/login' && location.search.includes('account_deleted')","account deleted");
    await check("!document.cookie.includes('tp_view=')","deleted session marker gone");
    await check("(async()=>!(await (await import('/static/offline-db.js')).config()) && !(await caches.match('/test/deletion-cache')))()","deletion cache purged");
    await staleSend("Page.bringToFront");
    await until(async()=>{
      const state=await staleSend("Runtime.evaluate",{expression:"location.pathname==='/login' || document.documentElement.hidden",returnByValue:true});
      return state?.result?.value;
    },"deleted account stale tab hidden or redirected");
    await send("Target.closeTarget",{targetId:staleID});
    staleSocket.close();
    assert.deepEqual(errors,[]);
    console.log("PASS update, interruption, quota, expiry, cold start with origin down, metrics, zoom, resize, search, review, reconnect, logout, isolation, account deletion and cache purge");
  } catch (error) {
    console.error(errors, await inspect?.("document.body.innerText.slice(0,1600)").catch(()=>null));
    throw error;
  } finally {
    socket?.close();
    await chrome.close();
  }
}
run().catch(error=>{console.error(error);process.exitCode=1});
