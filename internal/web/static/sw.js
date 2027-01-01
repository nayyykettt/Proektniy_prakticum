// ASSETS (path → integrity) and CACHE are generated from the embedded build.
function populate(cache, paths) {
  // addAll commits only a complete set. Integrity also prevents a rolling
  // server update or a redirect to sign-in from mixing two shell versions.
  return cache.addAll(paths.map(path => new Request(path, {
    integrity: ASSETS[path], credentials: "omit", cache: "reload", redirect: "error"
  })));
}

self.addEventListener("install", event => {
  event.waitUntil(caches.open(CACHE).then(cache => populate(cache, Object.keys(ASSETS))));
});

self.addEventListener("activate", event => {
  event.waitUntil((async () => {
    for (const name of await caches.keys()) {
      if (name.startsWith("teampulse-shell-") && name !== CACHE) await caches.delete(name);
    }
    await self.clients.claim();
  })());
});

self.addEventListener("message", event => {
  if (event.data === "activate-update") event.waitUntil(self.skipWaiting());
  if (event.data !== "check-shell" || !event.ports[0]) return;
  event.waitUntil((async () => {
    const cache = await caches.open(CACHE);
    const saved = new Set((await cache.keys()).map(key => new URL(key.url).pathname));
    const missing = Object.keys(ASSETS).filter(path => !saved.has(path));
    if (missing.length) await populate(cache, missing);
    event.ports[0].postMessage(true);
  })().catch(() => event.ports[0].postMessage(false)));
});

async function local(path) {
  const cached = await caches.match(path, { cacheName: CACHE });
  return cached || fetch(path, { credentials: "omit", cache: "reload", integrity: ASSETS[path] });
}

self.addEventListener("fetch", event => {
  const request = event.request;
  if (request.method !== "GET") return;
  const url = new URL(request.url);
  if (url.origin !== self.location.origin) return;
  const path = url.pathname;
  if ((path === "/offline" || !url.search) && ASSETS[path]) {
    event.respondWith(local(path));
  } else if (request.mode === "navigate" &&
      (path === "/" || path === "/projects" || path.startsWith("/projects/"))) {
    // Preserve ordinary server redirects, authorization failures and errors.
    event.respondWith(fetch(request).catch(() => local("/offline")));
  }
});
