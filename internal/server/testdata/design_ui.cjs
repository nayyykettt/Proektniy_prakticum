const { JSDOM } = require("jsdom");
const assert = require("node:assert/strict");
const base = process.argv[2];
assert.match(base, /^http:\/\/127\.0\.0\.1:\d+$/);

async function run() {
  const login = await fetch(base + "/login", {
    method: "POST", redirect: "manual",
    body: new URLSearchParams({login: "preview", password: "preview-1234"}),
  });
  const cookie = login.headers.getSetCookie().map(v => v.split(";")[0]).join("; ");
  async function loadStyles(doc) {
    for (const link of doc.querySelectorAll('link[rel="stylesheet"]')) {
      assert.equal(new URL(link.href).origin, base);
      const response = await fetch(link.href);
      assert.equal(response.status, 200);
      const style = doc.createElement("style");
      style.textContent = await response.text();
      doc.head.appendChild(style);
      assert.ok(style.sheet?.cssRules.length);
    }
    return selector => doc.defaultView.getComputedStyle(doc.querySelector(selector));
  }
  async function page(path, signedIn = true) {
    const resp = await fetch(base + path, {headers: signedIn ? {cookie} : {}});
    assert.equal(resp.status, 200);
    const { window } = new JSDOM(await resp.text(), { url: resp.url, runScripts: "outside-only" });
    const doc = window.document;
    // Keep the navigation handlers in desktop mode.
    window.matchMedia = () => ({matches:false, addEventListener(){}, removeEventListener(){}, addListener(){}, removeListener(){}});
    for (const script of doc.querySelectorAll('script[src*="design.js"], script[src*="auth.js"], script[src*="auth-switch.js"]')) {
      assert.equal(new URL(script.src).origin,base);
      window.eval(await (await fetch(script.src)).text());
    }
    doc.dispatchEvent(new window.Event("DOMContentLoaded"));
    return doc;
  }
  const home = await page("/", false);
  assert.equal(home.querySelectorAll(".directions a").length, 8);
  assert.equal(home.querySelector(".topbar .tabs"), null);
  assert.equal(home.querySelector(".topbar .btn").pathname, "/login");
  assert.equal(home.querySelector(".cover .btn").pathname, "/projects");
  const target = "/projects/1/board?days=84&team=3";
  const signIn = await page(target, false);
  const signUpLink = signIn.querySelector(".auth-foot a");
  assert.equal(signUpLink.pathname, "/register");
  assert.equal(new URL(signUpLink.href).searchParams.get("next"), target);
  const register = await page(signUpLink.pathname + signUpLink.search, false);
  assert.equal(new URL(register.querySelector(".auth-foot a").href).searchParams.get("next"), target);
  for (const form of [signIn, register]) {
    assert.equal(form.querySelector("header, nav:not(.auth-switch), .tabs, .theme, .menu-toggle"), null);
    assert.equal(form.querySelector(".auth-switch [aria-current]").pathname, form.location.pathname);
    const links = form.querySelectorAll(".auth-switch a");
    assert.deepEqual([...links].map(a => a.pathname), ["/login", "/register"]);
    for (const link of links) assert.equal(new URL(link.href).searchParams.get("next"), target);
    assert.equal(form.querySelectorAll("button").length, 1);
    assert.equal(form.querySelector("button").type, "submit");
    assert.equal(form.querySelector("input[name=next]").value, target);
  }
  const signup = register.querySelector("#register-form");
  const signupStyle = await loadStyles(register);
  assert.equal(signupStyle(".auth-box").maxWidth, "440px");
  // Flex items compute inline-grid as grid (CSS display blockification).
  assert.equal(signupStyle(".auth-switch").display, "grid");
  assert.equal(signupStyle(".btn-wide").height, "60px");
  const submit = new register.defaultView.Event("submit", {cancelable: true});
  signup.dispatchEvent(submit);
  assert.equal(submit.defaultPrevented, true);
  assert.equal(register.querySelector("#confirm-hint").textContent, "Повторите пароль");
  signup.elements.password.value = "sample-1234";
  const confirmation = signup.elements.password_confirm;
  for (const [value, valid] of [["different", false], ["sample-1234", true]]) {
    confirmation.value = value;
    confirmation.dispatchEvent(new register.defaultView.Event("input"));
    assert.equal(confirmation.checkValidity(), valid);
  }
  assert.equal((await page("/home")).querySelector(".topbar .btn").pathname, "/projects");
  const projects = await page("/?section=team");
  const projectStyle = await loadStyles(projects);
  assert.equal(projectStyle(".project-grid").display, "grid");
  assert.equal(projects.defaultView.innerWidth, 1024);
  assert.equal(projectStyle(".project-link").minHeight, "203px");
  assert.equal(projectStyle(".project-grid").gap, "28px 16px");
  assert.match(projectStyle(".catalog-connect").display, /grid/);
  const account = projects.querySelector(".catalog-account");
  account.querySelector("summary").click();
  assert.ok(account.open);
  account.querySelector(".theme").click();
  assert.equal(projects.documentElement.dataset.theme, "dark");
  projects.dispatchEvent(new projects.defaultView.KeyboardEvent("keydown", {key:"Escape"}));
  assert.equal(account.open, false);
  assert.equal(projects.querySelector(".project-link").search, "?view=team");
  assert.equal(projects.querySelectorAll("svg.project-rhythm g").length, 14);
  assert.equal(projects.querySelector(".project-sync form").elements.back.value, "/projects?section=team");
  assert.equal(projects.querySelector(".project-sync form").action, base + "/projects/1/sync");
  assert.ok(projects.querySelector(".project-sync form").elements.csrf.value);
  for (const [tag, names] of [
    ["github", ["Orbit Web"]], ["t1code", ["Orbit Mobile"]],
    ["never", ["Orbit Mobile", "Orbit Web"]], ["", ["Orbit API", "Orbit Mobile", "Orbit Web"]]
  ]) {
    projects.querySelector("[data-tag='" + tag + "']").click();
    const visible = projects.querySelectorAll(".project-card:not([hidden]) h2");
    assert.deepEqual([...visible].map(n => n.textContent), names);
    assert.equal(projects.querySelector("[data-no-match]").hidden, true);
  }
  const settings = await page("/projects?section=settings");
  assert.equal(settings.querySelector(".project-link").pathname, "/projects/1/settings");
  const newProject = await page(projects.querySelector(".catalog-action").pathname);
  const graphSelection = await page("/projects?section=graph");
  assert.equal(graphSelection.querySelector(".project-link").pathname, "/projects/1/graph");
  for (const doc of [await page("/"), await page("/projects"), projects, graphSelection, settings, newProject]) {
    const header = doc.querySelector(".topbar");
    assert.equal(header.querySelector("nav, .tabs, .menu-toggle"), null);
    assert.ok(header.querySelector(".brand"));
    assert.ok(header.querySelector(".catalog-account"));
  }
  const create = newProject.querySelector("#new-project");
  assert.equal(create.action, base + "/projects");
  assert.ok(create.elements.csrf.value);
  for (const provider of ["none", "t1code", "none"]) {
    create.elements.provider.value = provider;
    create.elements.provider.dispatchEvent(new newProject.defaultView.Event("change"));
    assert.equal(create.elements.provider_url.disabled, provider !== "t1code");
    assert.equal(create.elements.provider_project_id.required, provider === "t1code");
  }
  const board = await page("/projects/1/board");
  board.querySelector("[data-tag=active]").click();
  assert.equal(board.querySelector(".board-card").hidden,true);
  assert.equal(board.querySelector("[data-no-match]").hidden,false);
  board.querySelector("[data-tag=review]").click();
  assert.equal(board.querySelector(".board-card").hidden,false);
  assert.equal(board.querySelector("[data-no-match]").hidden,true);
  const overview = await page("/projects/1");
  assert.deepEqual([...overview.querySelectorAll(".topbar .tabs a:not(.mobile-link)")].map(a => a.textContent),
    ["Обзор", "Аналитика", "Команда", "Граф PR", "Доска", "Отчёты"]);
  const filters = {from: "2026-01-01", to: "2026-01-31", team: "1"};
  for (const section of ["", "/graph", "/board", "/reports", "/delivery"]) {
    const pageURL = "/projects/1" + section + "?" + new URLSearchParams(filters);
    const nav = (await page(pageURL)).querySelector("#project-nav");
    const links = [...nav.querySelectorAll("a")].map(a => new URL(a.href));
    assert.deepEqual(links.slice(0, 6).map(url => url.pathname),
      ["/projects/1", "/projects/1", "/projects/1", "/projects/1/graph", "/projects/1/board", "/projects/1/reports"]);
    assert.deepEqual(links.slice(0, 3).map(url => url.searchParams.get("view")), [null, "analytics", "team"]);
    for (const url of links) {
      if (url.pathname === "/projects") {
        assert.equal(url.search, "");
        continue;
      }
      for (const [key, value] of Object.entries(filters)) {
        assert.equal(url.searchParams.get(key), value, pageURL + " → " + url.href);
      }
    }
  }
  const metricLabels = doc => [...doc.querySelectorAll(".dashboard-metrics .metricbox")].map(n=>n.firstChild.textContent.trim());
  assert.deepEqual(metricLabels(overview), ["Наблюдаемые практики","Коммиты","Коммиты с изменениями тестовых файлов","Авторы с активностью"]);
  const analytics = await page("/projects/1?view=analytics");
  assert.deepEqual(metricLabels(analytics), ["Наблюдаемые практики","Коммиты с изменениями тестовых файлов","Rework rate","Bus factor"]);
  assert.ok(analytics.querySelector("#evidence-coverage"));
  assert.match(analytics.querySelector("#evidence-coverage").textContent, /результаты CI не подключены/);
  assert.match(analytics.querySelector("#quality-score").textContent, /Недостаточно данных/);
  for(const doc of [overview,analytics]){
    assert.deepEqual([...doc.querySelectorAll(".dashboard-delivery-summary dt")].map(n=>n.textContent.trim()),
      ["Среднее время до слияния","Выпусков за период","Открытых PR на конец периода"]);
  }
  overview.querySelector(".theme").click();
  assert.equal(overview.documentElement.dataset.theme, "dark");
  overview.querySelector(".menu-toggle").click();
  assert.equal(overview.querySelector(".menu-toggle").getAttribute("aria-expanded"), "true");
  const doc = await page("/projects/1/settings");
  const picker = doc.querySelector("input[type=color]");
  picker.value="#aa7788";
  picker.dispatchEvent(new doc.defaultView.Event("input"));
  assert.equal(doc.querySelector("#hex-planned").value, "#AA7788");
  doc.querySelector("#colors [data-reset]").click();
  assert.equal(picker.value, "#95a9b8");
  const messages = doc.querySelector("#messages");
  messages.querySelector("[data-variable=pr_number]").click();
  assert.equal(messages.querySelector("output").textContent,"142");
  messages.querySelector("select").value="late";
  messages.querySelector("select").dispatchEvent(new doc.defaultView.Event("change"));
  assert.equal(messages.querySelector("textarea[name=assign]").parentElement.hidden,true);
  messages.querySelector("[data-variable=project]").click();
  assert.equal(messages.querySelector("output").textContent,"Orbit API");
}
run().catch(err => { console.error(err); process.exitCode=1; });
