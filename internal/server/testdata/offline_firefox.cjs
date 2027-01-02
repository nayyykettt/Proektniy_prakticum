// WebDriver BiDi with a fresh Firefox profile and the local httptest server.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const os = require("node:os");
const path = require("node:path");
const {spawn} = require("node:child_process");
const [base,bin] = process.argv.slice(2);
assert.match(base,/^http:\/\/127\.0\.0\.1:\d+$/);
const delay = ms=>new Promise(resolve=>setTimeout(resolve,ms));

async function test() {
  const profile = await fs.mkdtemp(path.join(os.tmpdir(),"tp-firefox-"));
  const firefox = spawn(bin,["--headless","--no-remote","--profile",profile,"--remote-debugging-port","0","about:blank"]);
  let output="",socket;
  for (const stream of [firefox.stderr,firefox.stdout]) stream.on("data",chunk=>output+=chunk);
  try {
    for(let i=0;i<150 && !output.includes("ws://");i++) await delay(100);
    const port=output.match(/ws:\/\/[^:]+:(\d+)/)?.[1];
    assert.ok(port, output.slice(-500));
    socket=new WebSocket("ws://127.0.0.1:"+port+"/session");
    await new Promise((resolve,reject)=>{socket.onopen=resolve;socket.onerror=reject;});
    let id=0;
    function send(method,params={}) {
      return new Promise((resolve,reject)=>{
        const timer=setTimeout(()=>reject(Error(method)),20000);
        socket.onmessage=({data})=>{
          const response=JSON.parse(data);
          if(response.id!==id) return;
          clearTimeout(timer);
          if(response.error) reject(Error(response.message));
          else resolve(response.result);
        };
        socket.send(JSON.stringify({id:++id,method,params}));
      });
    }
    const {capabilities}=await send("session.new",{capabilities:{}});
    const {context}=(await send("browsingContext.getTree")).contexts[0];
    const navigate=route=>send("browsingContext.navigate",{context,url:base+route,wait:"complete"});
    async function value(expression){
      const r=await send("script.evaluate",{expression,awaitPromise:true,target:{context}});
      if(r.type==="exception") throw Error(r.exceptionDetails.text);
      return r.result.value;
    }
    async function wait(expression){
      for(let i=0;i<100;i++){
        if(await value(expression).catch(()=>false)) return;
        await delay(100);
      }
      assert.fail(expression+" "+await value("document.body.innerText.slice(0,500)"));
    }
    await navigate("/login");
    await value("document.querySelector('[name=login]').value='offline-owner';document.querySelector('[name=password]').value='owner-password';document.querySelector('form').requestSubmit()");
    await wait("!!document.querySelector('#tp-panel')");
    await value("document.querySelector('#tp-panel summary').click()");
    await wait("!!document.querySelector('#tp-choices input:checked')");
    assert.equal(await value("window.teamPulseReady"),true);
    await value("document.querySelector('#tp-save').click()");
    await wait("document.querySelector('#tp-ready').textContent.includes('Готово')");
    await navigate("/offline");
    await wait("document.querySelector('.ov-tiles strong')?.textContent==='5'");
    await value("document.querySelector('.ov-tab:nth-child(3)').click()");
    await wait("!!document.querySelector('.ov-graph line')");
    console.log("PASS Firefox",capabilities.browserVersion,"service worker, download, local metrics and graph");
    await send("session.end");
  } finally {
    socket?.close();
    firefox.kill("SIGTERM");
    await Promise.race([new Promise(resolve=>firefox.once("exit",resolve)),delay(2000)]);
    await fs.rm(profile,{recursive:true,force:true,maxRetries:3,retryDelay:100});
  }
}
test().catch(error=>{console.error(error);process.exitCode=1;});
