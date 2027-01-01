const { JSDOM } = require("jsdom");
const assert = require("node:assert/strict");
const { setTimeout: delay } = require("node:timers/promises");
const [base, project] = process.argv.slice(2);
assert.match(base, /^http:\/\/127\.0\.0\.1:\d+$/);

// jsdom has no layout or canvas. Record the last frame drawn by graph-render.js.
function recordCanvas(w) {
  const canvas = w.document.querySelector(".graph canvas");
  Object.defineProperties(canvas, { clientWidth: { value: 796 }, clientHeight: { value: 542 } });
  const labels = [];
  const ctx = {
    canvas, setTransform() {}, beginPath() {}, moveTo() {}, lineTo() {}, stroke() {}, fill() {},
    strokeText() {}, setLineDash() {}, clearRect() { labels.length = 0; },
    arc(x, y, radius) { assert.ok(Number.isFinite(x + y + radius) && radius > 0); },
    measureText(text) { return {width: 7 * text.length}; },
    fillText(text) { labels.push(text); },
  };
  canvas.getContext = () => ctx;
  w.ResizeObserver = class {
    constructor(callback) { this.observe = () => callback(); }
  };
  w.matchMedia = () => ({matches: true}); // Reduced motion gives deterministic layout.
  w.scrollTo = () => {};
  return labels;
}

async function run() {
  const login = await fetch(base + "/login", {
    method: "POST", redirect: "manual",
    body: new URLSearchParams({login: "graph-test", password: "graph-test-pass"}),
  });
  const cookie = login.headers.getSetCookie().map(v => v.split(";")[0]).join("; ");
  const route = "/projects/" + project + "/graph";
  async function get(path, opts = {}) {
    const url = new URL(path, base);
    assert.equal(url.origin, base);
    const response = await fetch(url, {...opts, headers: {...opts.headers, cookie}});
    assert.equal(response.status, 200, url.pathname);
    return response;
  }
  const page = await get(route);
  const { window: w } = new JSDOM(await page.text(), { url: page.url, runScripts: "outside-only" });
  const doc = w.document;
  const one = selector => doc.querySelector(selector);
  const errors = [];
  w.addEventListener("error", e => errors.push(e.error));
  async function waitFor(check, label) {
    const stop = Date.now() + 3000;
    while (!check()) {
      if (errors.length) throw errors[0];
      if (Date.now() >= stop) assert.fail(label + ": " + one(".graph-status").textContent);
      await delay(10);
    }
  }

  // Delay delivery of the real history result until the user has returned to the PR.
  let releaseHistory;
  w.AbortController = AbortController; // Node fetch requires its own AbortSignal.
  w.fetch = async (path, opts) => {
    const response = await get(path, opts);
    if (new URL(path, base).pathname !== "/api" + route) return response;
    const data = await response.json();
    await new Promise(resolve => { releaseHistory = resolve; });
    return Response.json(data);
  };
  try {
    const frame = recordCanvas(w);
    for (const script of doc.querySelectorAll("script[src]")) {
      if (!/\/(d3-force\.min|graph-render|graph|pulls)\.js/.test(script.src)) continue;
      w.eval(await (await get(script.src)).text());
    }
    const [graph, history, queue] = doc.querySelectorAll(".review-views button");
    const picker = one("#pr-picker");
    const panel = one(".graph aside");
    await waitFor(() => panel.textContent.includes("PR #17"), "PR without file data");
    assert.match(panel.textContent, /Список файлов неполон/);
    assert.equal(panel.querySelectorAll(".review-files button, .review-candidate").length, 0);
    assert.ok(frame.includes("PR #17"));

    picker.value = "18";
    picker.dispatchEvent(new w.Event("change", {bubbles: true}));
    assert.ok(frame.includes("PR #18"));
    const files = () => panel.querySelectorAll(".review-files button");
    assert.equal(files().length, 2);
    files()[0].click();
    assert.match(panel.textContent, /Предыдущий путь: main\.go/);
    files()[1].click();
    assert.match(panel.textContent, /Файл исключён/);
    assert.equal(files()[1].getAttribute("aria-pressed"), "true");

    history.click();
    await waitFor(() => releaseHistory, "pending history response");
    assert.equal(history.getAttribute("aria-pressed"), "true");
    graph.click();
    releaseHistory();
    await delay(0);
    assert.equal(picker.value, "18");
    assert.ok(frame.includes("PR #18"));
    assert.match(panel.textContent, /Rename file/);
    assert.equal(one(".graph-status").textContent, "");

    one("#pr-switch").click();
    assert.equal(queue.getAttribute("aria-pressed"), "true");
    assert.equal(one("#pr-board").hidden, false);
    one("#pr-switch").click();
    assert.equal(graph.getAttribute("aria-pressed"), "true");
    assert.equal(picker.value, "18");
    assert.match(panel.textContent, /PR #18/);
    assert.deepEqual(errors, []);
  } finally {
    releaseHistory?.();
    w.close();
  }
}

run().catch(err => { console.error(err); process.exitCode = 1; });
