// One active browser session per origin. A fresh generation fences off
// outstanding requests in other tabs when settings change or data is erased.
let connection;
const stores = ['settings', 'metadata', 'snapshots', 'outbox'];
function open() {
  return connection ??= new Promise((resolve, reject) => {
    const req = indexedDB.open('teampulse', 1);
    req.onupgradeneeded = event => {
      if (event.oldVersion < 1) {
        for (const name of stores) req.result.createObjectStore(name);
      }
    };
    req.onerror = () => reject(req.error);
    req.onsuccess = () => {
      req.result.onversionchange = () => { req.result.close(); connection = null; };
      resolve(req.result);
    };
  });
}

export const marker = () => document.cookie.match(/(?:^|;\s*)tp_view=([0-9a-f]{64})(?:;|$)/)?.[1];
export const valid = cfg => !!cfg && cfg.scope === marker() && cfg.expires > Date.now();

// All writes check the generation inside the same IndexedDB transaction.
// Callbacks only schedule IDB requests, never wait on network or timers.
async function change(cfg, edit) {
  const db = await open();
  return new Promise((resolve, reject) => {
    const tx = db.transaction(stores, 'readwrite');
    const table = name => tx.objectStore(name);
    tx.oncomplete = () => resolve();
    tx.onabort = () => reject(tx.error || Error('Настройки изменились. Обновите страницу.'));
    const req = table('settings').get('config');
    req.onsuccess = () => {
      const saved = req.result;
      if (cfg !== undefined && ((saved?.generation !== cfg?.generation) || (cfg && !valid(saved)))) {
        tx.abort();
        return;
      }
      try { edit(table, saved, tx); }
      catch (error) {
        tx.abort();
        reject(error);
      }
    };
  });
}

async function read(store, key) {
  const db = await open();
  return new Promise((resolve, reject) => {
    const table = db.transaction(store).objectStore(store);
    const req = key === undefined ? table.getAll() : table.get(key);
    req.onerror = () => reject(req.error);
    req.onsuccess = () => resolve(req.result);
  });
}
export const config = () => read('settings','config');
export const metadata = () => read('metadata');
export const operations = () => read('outbox');
export const filters = id => read('settings',id);
export const saveFilters = (cfg,id,value) => change(cfg, t => t('settings').put(value,id));
// Do not let an older tab clear a newer account's data after a cookie
// change while its IndexedDB operation was waiting for the transaction.
export const clear = (expectedMarker = marker()) => change(undefined, (t,_saved,tx) => {
  if (marker() !== expectedMarker) return tx.abort();
  stores.forEach(name => t(name).clear());
});

export function configure(previous, next, revoked = false) {
  return change(previous, (t, saved, tx) => {
    if (!valid(next)) return tx.abort();
    const removed = (saved?.ids || []).filter(id => !next.ids.includes(id));
    for (const id of removed) {
      for (const name of ['settings','metadata','snapshots']) t(name).delete(id);
    }
    const queue = t('outbox').getAll();
    queue.onsuccess = () => {
      for (const op of queue.result) {
        if (!removed.includes(op.project)) continue;
        if (!revoked) return tx.abort();
        t('outbox').delete(op.id);
      }
    };
    t('settings').put(next,'config');
  });
}

export function commit(cfg,info,bytes) {
  return change(cfg,t => {
    if (bytes) t('snapshots').put(bytes,info.id);
    t('metadata').put(info,info.id);
  });
}

export async function decode(bytes,info) {
  if (!bytes || bytes.byteLength !== info.size) throw Error('Срез неполный');
  const hash = new Uint8Array(await crypto.subtle.digest('SHA-256',bytes));
  const digest = '"' + Array.from(hash,n=>n.toString(16).padStart(2,'0')).join('') + '"';
  if (digest !== info.etag) throw Error('Нарушена целостность данных');
  const data = JSON.parse(new TextDecoder().decode(bytes));
  if (data.project?.id !== info.id || data.days !== info.days ||
      ![data.commits,data.teams,data.authors,data.pulls?.Rows].every(Array.isArray)) {
    throw Error('Неверный формат данных');
  }
  return data;
}
export async function snapshot(info) {
  return decode(await read('snapshots',info.id), info);
}

// Compare-and-set prevents competing tabs from cancelling an in-flight write.
export function transition(cfg,previous,next) {
  const op = previous || next;
  return change(cfg,(t,_,tx) => {
    const queue = t('outbox');
    const req = queue.getAll();
    req.onsuccess = () => {
      const current = req.result.find(v=>v.project===op.project && v.iid===op.iid);
      if (current?.id !== previous?.id || current?.attempts !== previous?.attempts ||
          current?.status !== previous?.status || (!previous && req.result.length >= 100)) return tx.abort();
      if (next) queue.put(next,next.id);
      else queue.delete(previous.id);
    };
  });
}
