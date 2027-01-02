// Chromium DevTools Protocol via Node's built-in WebSocket; no external npm dependencies.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const os = require("node:os");
const path = require("node:path");
const { spawn } = require("node:child_process");
const [base, bin, oauthLogin] = process.argv.slice(2);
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
    await select("input[name=login]","acct-browser");
    await select("input[name=password]","browser-password");
    await value("document.querySelector('input[name=login]').form.requestSubmit()");
    await wait("!!document.querySelector('.catalog-account')","password login");
    await click(".catalog-account summary");
    await click("a[href='/account']");
    await wait("location.pathname==='/account' && document.readyState==='complete'","account via settings");
    for (const [width,height] of [[1440,900],[768,1024],[390,844],[320,640]]) {
      await viewport(width,height);
      await check("document.documentElement.scrollWidth<=document.documentElement.clientWidth","account no horizontal overflow "+width);
      await check("!!document.querySelector('form[action$=delete] input[name=password]')","password reauth visible");
      await check("document.querySelector('form[action$=delete] button').getBoundingClientRect().width>0","visible delete button");
    }
    const staleCookie = (await send("Network.getCookies",{urls:[base]})).cookies.find(c=>c.name==="tp_session");
    assert.ok(staleCookie);
    await select("input[name=confirm]","acct-browser");
    await select("input[name=password]","wrong");
    await value("document.querySelector('form[action$=delete]').requestSubmit()");
    await wait("document.body.textContent.includes('Неверный пароль')","password mismatch");
    await select("input[name=confirm]","acct-browser");
    await select("input[name=password]","browser-password");
    await value("document.querySelector('form[action$=delete]').requestSubmit()");
    await wait("location.pathname==='/login' && document.body.textContent.includes('Аккаунт удалён')","deletion confirmation");
    await send("Network.setCookie",{name:staleCookie.name,value:staleCookie.value,url:base});
    await check("(async()=>{const r=await fetch('/api/projects');return r.status===401;})()","deleted user's API session rejected");
    await send("Page.navigate",{url:base+"/test-oauth"});await wait("location.pathname==='/account' && document.readyState==='complete'","OAuth account fixture");
    await check("!document.querySelector('form[action$=delete] input[name=password]')","OAuth deletion requires no local password");
    await check("document.body.textContent.includes('пяти минут')","OAuth recent login instruction");
    await select("input[name=confirm]",oauthLogin);
    await value("document.querySelector('form[action$=delete]').requestSubmit()");
    await wait("location.pathname==='/login' && document.body.textContent.includes('Аккаунт удалён')","OAuth deletion confirmation");
    console.log("Account deletion: desktop/tablet/mobile, wrong password, revoked API cookie, OAuth fixture passed");
  } finally {
    if (socket) socket.close();
    chrome.kill("SIGTERM");
    await Promise.race([new Promise(resolve=>chrome.once("exit",resolve)),delay(2000)]);
    await fs.rm(profile,{recursive:true,force:true,maxRetries:3,retryDelay:100}).catch(()=>{});
  }
}
run().catch(err=>{console.error(err);process.exitCode=1;});
