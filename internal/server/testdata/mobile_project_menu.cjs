const assert = require("node:assert/strict");

// Run against authenticated real templates and assets in a disposable httptest
// server; no real project or account. All URL assertions use the actual project.
module.exports = async function groupedMenu({project, goto, value, wait, click, viewport, screenshot, send}) {
  const nav = ".project-menu-mobile", toggle = ".menu-toggle";
  const sel = s => "document.querySelector(" + JSON.stringify(s) + ")";
  const expanded = sel(toggle) + ".getAttribute('aria-expanded')";
  const visible = s => sel(s) + "?.getBoundingClientRect().width > 0";
  const labels = [
    ["Обзор", "Очередь PR", "Доска", "Команда"],
    ["Аналитика", "Граф PR", "Отчёты", "Журнал поставки", "Разработка с ИИ", "Правила оценки"],
    ["Все проекты", "Настройки"]
  ];
  const path = "/projects/" + project;
  const open = async () => { await click(toggle); await wait(expanded + "==='true' && " + visible(nav), "visible tile menu"); };
  const close = async () => {
    await value("document.activeElement.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true}))");
    await wait(expanded + "==='false' && document.activeElement===" + sel(toggle), "Escape restores toggle focus");
  };
  await goto(path, "!!document.querySelector('#project-menu')");
  for (const width of [320,360,390,430,640,641,768,1440]) {
    await viewport(width, width === 320 ? 480 : 844);
    await value("new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(()=>resolve(true))))");
    if (width > 640) {
      if (width < 1151) await click(toggle);
      assert.equal(await value(visible(nav)), false, "no mobile duplicate at "+width);
      assert.equal(await value(visible("#project-nav")), true, "legacy tabs at "+width);
      if (width < 1151) await click(toggle);
      continue;
    }
    for (const theme of ["light","dark"]) {
      if (await value("document.documentElement.dataset.theme") !== theme) await click(".topbar .theme");
      await open();
      const m = await value(`(() => {
        const n=document.querySelector('.project-menu-mobile'), box=document.querySelector('#project-menu');
        const tiles=[...n.querySelectorAll('a')], groups=[...n.querySelectorAll('.project-menu-section')];
        const rect=t=>{const b=t.getBoundingClientRect();return [b.left,b.top,b.right,b.bottom]};
        const f=n.querySelector('form[action="/logout"]');
        return {heads:groups.map(g=>g.querySelector('h2').textContent.trim().toUpperCase()),
          names:groups.map(g=>[...g.querySelectorAll('a')].map(t=>t.textContent.trim())),
          coords:groups.map(g=>[...g.querySelectorAll('a')].map(rect)),
          current:tiles.filter(t=>t.hasAttribute('aria-current')).map(t=>t.textContent.trim()),
          focus:document.activeElement?.textContent.trim(),
          activeStyle:[getComputedStyle(tiles[0]).backgroundColor,getComputedStyle(tiles[0]).color],
          widths:tiles.map(t=>[t.scrollWidth,t.clientWidth]),
          box:[box.scrollWidth,box.clientWidth], vw:document.documentElement.clientWidth, sw:document.documentElement.scrollWidth,
          csrf:f?.method==='post' && !!f.querySelector('input[name="csrf"]')?.value && !!f.querySelector('button[type="submit"]'),
          hiddenOld:document.querySelector('#project-nav').getBoundingClientRect().width===0,
          destinations:tiles.map(t=>t.href),
          old:[...document.querySelectorAll('#project-nav a,#project-menu > .user a')].map(t=>[t.textContent.trim(),t.href])};
      })()`);
      assert.deepEqual(m.heads,["РАБОТА","АНАЛИТИКА","УПРАВЛЕНИЕ"]);
      assert.deepEqual(m.names,labels); assert.deepEqual(m.current,["Обзор"]); assert.equal(m.focus,"Обзор");
      assert.deepEqual(m.activeStyle,["rgb(0, 171, 255)","rgb(255, 255, 255)"],"brand active tile @"+width+" "+theme);
      assert.ok(m.csrf && m.hiddenOld && m.box[0]<=m.box[1]+1 && m.sw<=m.vw+1, "single menu, no horizontal overflow, CSRF logout @"+width);
      assert.ok(m.widths.every(([sw,cw])=>sw<=cw+1), "labels fit @"+width);
      const old=new Map(m.old);
      labels.flat().forEach((label,i)=>assert.equal(m.destinations[i],old.get(label),"same real route for "+label));
      for(const rows of m.coords) for(let i=0;i<rows.length;i+=2) {
        const [a,b]=[rows[i],rows[i+1]];
        assert.ok(a[0]>=0 && b[2]<=m.vw+1 && a[2]<=b[0] && Math.abs(a[1]-b[1])<1 && a[3]-a[1]>=40 &&
          (i===0 || rows[i-2][3]<=a[1]), "unclipped two-column targets "+width+": "+JSON.stringify([a,b]));
      }
      if (width===390) await screenshot("project-menu-tiles-"+theme);
      await close();
    }
    if (await value("document.documentElement.dataset.theme")==="dark") await click(".topbar .theme");
  }
  await viewport(390,844);
  await value("new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(()=>resolve(true))))");
  // These routes must distinguish parent pages from their exact anchor.
  for(const label of ["Доска","Отчёты","Очередь PR","Граф PR","Разработка с ИИ","Аналитика","Правила оценки","Команда","Журнал поставки","Настройки"]) {
    await open();
    const tile="Array.from(document.querySelectorAll('.project-menu-tile')).find(a=>a.textContent.trim()==="+JSON.stringify(label)+")";
    const expected=await value(tile+".href");
    await value(tile+".click()");
    await wait("location.href==="+JSON.stringify(expected)+" && document.readyState==='complete' && "+expanded+"==='false'", "tile route: "+label);
    await open();
    assert.deepEqual(await value("[...document.querySelectorAll('.project-menu-mobile a[aria-current]')].map(a=>a.textContent.trim())"),[label],"active: "+label);
    await close();
  }
  await open();
  await click('.project-menu-tile[href="/projects"]');
  await wait("location.pathname==='/projects' && !!document.querySelector('.project-grid') && !document.querySelector('#project-menu')","catalog has no project navigation");
  await viewport(320,480);
  await goto(path,"!!document.querySelector('#project-menu')");
  await open();
  const point=await value(`(()=>{const b=document.querySelector('.project-menu-logout button');b.scrollIntoView({block:'nearest'});
    const r=b.getBoundingClientRect(),x=r.left+r.width/2,y=r.top+r.height/2;
    return b.contains(document.elementFromPoint(x,y)) && {x,y};})()`);
  assert.ok(point,"logout reachable, even on a short screen");
  for(const type of ["mousePressed","mouseReleased"]) await send("Input.dispatchMouseEvent",{type,...point,button:"left",clickCount:1});
  await wait("location.pathname==='/login' && !!document.querySelector('input[name=login]') && !document.querySelector('#project-menu')", "tile menu logout navigates to guest page");
  assert.equal(await value("fetch('/api/projects').then(r=>r.status)"),401,"mobile logout revoked the session");
  await value("document.querySelector('input[name=login]').value='graph-preview';document.querySelector('input[name=password]').value='preview-1234';document.querySelector('form').requestSubmit()");
  await wait("!!document.querySelector('.project-grid')","fixture signed back in");
  console.log("PASS grouped project menu: actual links, hash selection, keyboard focus, CSRF, 320–1440px, two themes");
};
