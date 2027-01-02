// Run with node --test internal/web/testdata/sw.test.cjs. Exercise the actual
// event handlers with a small CacheStorage boundary, without installing a PWA.
const {test} = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
const script = fs.readFileSync(require.resolve("../static/sw.js"), "utf8");

function worker() {
  const listeners = {};
  const origin = "https://teampulse.test";
  const cache = new Map();
  const stores = new Map([["teampulse-shell-old", new Map()], ["other", new Map()]]);
  const assets = {"/offline":"sha256-A", "/static/offline.js":"sha256-B"};
  const env = {
    self: {
      location: {origin}, clients: {claim() {}},
      addEventListener: (name, fn) => { listeners[name] = fn; }
    },
    ASSETS: assets, CACHE: "teampulse-shell-new", URL,
    Request: class { constructor(path, opts) { this.path = path; this.opts = opts; } },
    fetch: async () => { throw Error("network down"); },
    caches: {
      keys: () => stores.keys(), delete: name => stores.delete(name),
      match: (path, options) => stores.get(options.cacheName)?.get(path),
      async open(name) {
        stores.set(name, cache);
        return {
          keys: () => Array.from(cache.keys(), path => ({url:origin + path})),
          addAll(requests) {
            for (const {path,opts} of requests) {
              assert.equal(opts.credentials, "omit");
              assert.equal(opts.redirect, "error");
              assert.equal(opts.integrity, assets[path]);
              cache.set(path, "cached " + path);
            }
          }
        };
      }
    }
  };
  vm.runInNewContext(script, env);
  function trigger(name, data = {}) {
    let response;
    const capture = value => { response = value; };
    listeners[name]({waitUntil:capture, respondWith:capture, ...data});
    return response;
  }
  const request = (path, method = "GET", mode = "navigate") =>
    trigger("fetch", {request: {url: new URL(path, origin).href, method, mode}});
  return {env, cache, stores, trigger, request};
}

test("activation cleans only old shell versions, readiness repairs evicted files", async () => {
  const {stores, cache, trigger} = worker();
  await trigger("install");
  assert.equal(stores.has("teampulse-shell-old"), true);
  await trigger("activate");
  assert.equal(stores.has("teampulse-shell-old"), false);
  assert.equal(stores.has("other"), true);
  cache.delete("/static/offline.js");
  let ready;
  await trigger("message", {data:"check-shell", ports:[{postMessage(ok) { ready = ok; }}]});
  assert.equal(ready, true);
  assert.equal(cache.has("/static/offline.js"), true);
});

test("fallback is for failed navigation only and never hides auth errors", async () => {
  const {trigger, request, env} = worker();
  await trigger("install");
  assert.equal(await request("/offline?project=2"), "cached /offline");
  assert.equal(await request("/projects/2/graph"), "cached /offline");
  assert.equal(request("/projects/2", "GET", "cors"), undefined);
  assert.equal(request("/projects/2/settings", "POST"), undefined);
  assert.equal(request("/api/projects/2/offline"), undefined);
  assert.equal(request("/login"), undefined);
  assert.equal(request("https://outside.test/offline"), undefined);
  env.fetch = async () => ({status: 401});
  assert.equal((await request("/projects")).status, 401);
});
