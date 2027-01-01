// Assert the startup lifecycle without a real clock or network.
const {test} = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const script = fs.readFileSync(require.resolve('../static/offline-launch.js'), 'utf8');

function startup({mobile = true, motion = true, path = '/offline', search = '', history = 'navigate'} = {}) {
  const window = new EventTarget(), document = new EventTarget();
  const dataset = {}, frames = [], timers = new Map();
  document.documentElement = {dataset};
  document.hidden = false;
  let id = 0;
  vm.runInNewContext(script, {
    window, document, location: {pathname:path, search},
    performance:{getEntriesByType:()=>[{type:history}]},
    navigator:{userAgent:mobile ? 'Android' : 'macOS', maxTouchPoints:mobile ? 5 : 0},
    matchMedia: query => ({matches:query.includes('pointer') ? mobile : query.includes('prefers-reduced-motion') ? !motion : false}),
    requestAnimationFrame: callback => frames.push(callback),
    setTimeout: (callback, ms) => {timers.set(++id, {callback,ms}); return id},
    clearTimeout: timer => timers.delete(timer),
  });
  const ready = () => window.dispatchEvent(new Event('tp-local-view-ready'));
  return {dataset,frames,timers,ready,window,document};
}

test('Launch only on a mobile start, not desktop, normal routes or offline project links',()=>{
  for (const config of [{mobile:false},{path:'/projects/1'},{search:'?project=1'},{history:'back_forward'}]) {
    const s = startup(config);
    assert.equal(s.dataset.tpLaunch,undefined);
    assert.equal(s.timers.size,0);
  }
  assert.equal(startup().dataset.tpLaunch,'loading');
});

test('Release to local content immediately, then clear the decorative crossfade',()=>{
  const s = startup();
  assert.equal(s.timers.size,1);
  assert.equal([...s.timers.values()][0].ms,3500);
  s.ready();
  assert.equal(s.dataset.tpLaunch,'ready');
  assert.equal([...s.timers.values()][0].ms,330);
  s.frames.shift()();
  s.frames.shift()();
  assert.equal(s.dataset.tpLaunch,'leaving');
  [...s.timers.values()][0].callback();
  assert.equal(s.dataset.tpLaunch,undefined);
});

test('Reduced motion skips the crossfade',()=>{
  const s = startup({motion:false});
  s.ready();
  assert.equal(s.dataset.tpLaunch,undefined);
  assert.equal(s.timers.size,0);
});

test('Failed or stalled module, focus and pagehide all fail open',()=>{
  for (const trigger of [
    s=>[...s.timers.values()][0].callback(),
    s=>s.document.dispatchEvent(new Event('focusin')),
    s=>s.window.dispatchEvent(new Event('pagehide'))
  ]) {
    const s=startup();
    trigger(s);
    assert.equal(s.dataset.tpLaunch,undefined);
    assert.equal(s.timers.size,0);
    s.ready();
    assert.equal(s.dataset.tpLaunch,undefined);
  }
});
