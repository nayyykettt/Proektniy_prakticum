// Native Android paints the manifest splash first. This is its in-document
// continuation, not a minimum wait: release on the first *local* UI, without
// waiting for service worker updates or an authenticated network sync.
(() => {
  const mobile = matchMedia('(pointer: coarse)').matches ||
    /Android|iPhone|iPad|iPod/i.test(navigator.userAgent) ||
    (navigator.maxTouchPoints > 1 && matchMedia('(max-width:1024px)').matches);
  if (!mobile || location.pathname !== '/offline' || location.search ||
      performance.getEntriesByType('navigation')[0]?.type === 'back_forward') return;
  const root = document.documentElement;
  root.dataset.tpLaunch = 'loading';
  let timeout;
  function clear() {
    clearTimeout(timeout);
    delete root.dataset.tpLaunch;
    window.removeEventListener('tp-local-view-ready', leave);
    window.removeEventListener('pagehide', clear);
    document.removeEventListener('focusin', clear);
  }
  function leave() {
    if (root.dataset.tpLaunch !== 'loading') return;
    clearTimeout(timeout);
    if (matchMedia('(prefers-reduced-motion: reduce)').matches || document.hidden) return clear();
    // The app is immediately interactive, even during this brief crossfade.
    root.dataset.tpLaunch = 'ready';
    // Two paint callbacks make the handoff from the system splash continuous
    // even on a warm cache. Input is already passed through in this state.
    requestAnimationFrame(() => requestAnimationFrame(() => {
      if (root.dataset.tpLaunch === 'ready') root.dataset.tpLaunch = 'leaving';
    }));
    timeout = setTimeout(clear, 330);
  }
  window.addEventListener('tp-local-view-ready', leave, {once:true});
  window.addEventListener('pagehide', clear, {once:true});
  document.addEventListener('focusin', clear, {once:true});
  // Fail open even if IndexedDB is blocked or a module cannot load.
  timeout = setTimeout(clear, 3500);
})();
