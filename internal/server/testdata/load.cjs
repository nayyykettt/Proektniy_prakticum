const {chromium} = require("playwright");
const assert = require("node:assert/strict");
const url = new URL(process.argv[2]);
assert.equal(url.hostname, "127.0.0.1");
(async () => {
  const browser = await chromium.launch({executablePath: chromium.executablePath()});
  try {
    const page = await browser.newPage();
    const cookies = JSON.parse(require("node:fs").readFileSync(0, "utf8"));
    await page.context().addCookies(Object.entries(cookies).map(([name,value])=>({name,value,url:url.origin})));
    await page.goto(url.href);
    await page.evaluate(()=>{
      const draw=window.drawTeamPulseGraph;
      window.drawTeamPulseGraph=(ctx,state)=>{
        const result=draw(ctx,state);
        window.renderedNodes=state.nodes.length;
        return result;
      };
    });
    await page.getByRole("button",{name:"История файлов",exact:true}).click();
    await page.waitForFunction(()=>document.querySelector(".graph:not(.tree-view) .graph-status")?.textContent==="");
    const numbers=await page.evaluate(async()=>{
      const frames=()=>new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve)));
      await frames();
      const ready=performance.now();
      const fit=document.querySelector(".graph-zoom button:nth-of-type(2)");
      const before=fit.textContent;
      document.querySelector('.graph-zoom button:last-child').click();
      await frames();
      return {nodes:window.renderedNodes,readyMs:ready,zoomMs:performance.now()-ready,before,after:fit.textContent};
    });
    assert.ok(numbers.nodes>1 && numbers.nodes<=300);
    assert.notEqual(numbers.before,numbers.after);
    console.log(browser.version(), numbers);
  } finally {await browser.close();}
})().catch(e=>{console.error(e);process.exitCode=1;});
