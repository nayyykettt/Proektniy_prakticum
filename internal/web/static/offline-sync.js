import * as db from './offline-db.js';

async function request(path, options = {}) {
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), 60000);
  try {
    const response = await fetch('/api/' + path, {
      ...options, cache:'no-store', redirect:'error', signal:controller.signal
    });
    const status = response.status;
    if (!response.ok && status !== 304) {
      const error = await response.json().catch(()=>null);
      throw Object.assign(Error(error?.error || 'Сервер недоступен ('+status+')'), {status});
    }
    // A proxy may return a truncated or unrelated HTTP 200. Only an
    // authenticated response or an explicit denial can revoke the local view.
    const bytes = await response.arrayBuffer();
    const scope = response.headers.get('X-TeamPulse-View');
    if (!scope) throw Error('Неполный ответ сервера');
    if (scope !== db.marker()) {
      throw Object.assign(Error('Войдите заново для подключения офлайн-режима'),{status:401});
    }
    return {status, bytes, etag:response.headers.get('ETag')};
  } finally { clearTimeout(timeout); }
}

export async function session() {
  const result = await request('offline');
  const identity = JSON.parse(new TextDecoder().decode(result.bytes));
  if (!db.valid(identity)) throw Object.assign(Error('Срок доступа истёк'),{status:401});
  return identity;
}

export const denied = error => [401,403].includes(error.status);
const conflict = error => [400,404,422].includes(error.status);

async function submit(cfg,csrf,op) {
  const active = {...op,status:'sending',attempts:op.attempts+1,error:''};
  await db.transition(cfg,op,active);
  try {
    const {before,after,head} = op;
    await request('projects/'+op.project+'/offline/'+op.iid,{
      method:'PUT', headers:{'Content-Type':'application/json','X-CSRF-Token':csrf},
      body:JSON.stringify({operation:op.id,before,after,head})
    });
  } catch (error) {
    await db.transition(cfg,active,{...active,status:conflict(error)?'conflict':'retry',
      error:error.status ? error.message : 'Нет подтверждения сервера'});
    if (!conflict(error)) throw error;
    return;
  }
  await db.transition(cfg,active,null);
}

async function download(cfg,id,old) {
  const headers = {};
  if (old?.days===cfg.days) headers['If-None-Match'] = old.etag;
  const path = 'projects/'+id+'/offline?days='+cfg.days;
  let result = await request(path,{headers});
  if (result.status === 304) {
    try {
      await db.snapshot(old);
      await db.commit(cfg,{...old,time:Date.now()});
      return;
    } catch (error) {
      if (error instanceof DOMException) throw error;
      result = await request(path);
    }
  }
  const info = {id,days:cfg.days,size:result.bytes.byteLength,etag:result.etag};
  const data = await db.decode(result.bytes,info);
  info.name = data.project.name;
  info.time = Date.now();
  info.importStatus = data.project.sync_status;
  info.imported = data.project.last_sync_at;
  await db.commit(cfg,info,result.bytes);
}

// A single writer sends pending operations first, so downloaded boards include
// confirmed assignments. Each project commits independently of the others.
export async function synchronize(cfg,identity,progress) {
  if (cfg.scope !== identity.scope || cfg.user !== identity.user) {
    throw Object.assign(Error('Сессия изменилась'),{status:401});
  }
  const ids = cfg.ids.filter(id=>identity.projects.some(p=>p.id===id));
  if (ids.length !== cfg.ids.length) {
    const next = {...cfg,ids,generation:crypto.randomUUID()};
    await db.configure(cfg,next,true);
    cfg = next;
  }
  const pending = (await db.operations()).filter(op=>op.status!=='conflict');
  const total = ids.length + pending.length;
  let done = 0;
  const failures = [];
  for (const op of pending) {
    progress(done++,total);
    try { await submit(cfg,identity.csrf,op); }
    catch (error) {
      if (denied(error) || !error.status) throw error;
      failures.push(error);
    }
  }
  const meta = await db.metadata();
  for (const id of ids) {
    progress(done++,total);
    try { await download(cfg,id,meta.find(m=>m.id===id)); }
    catch (error) {
      if (denied(error) || !error.status) throw error;
      if (error.status===404) {
        const next = {...cfg,ids:cfg.ids.filter(v=>v!==id),generation:crypto.randomUUID()};
        await db.configure(cfg,next,true);
        cfg = next;
      }
      failures.push(error);
    }
  }
  progress(total,total);
  if (failures.length) throw failures[0];
}
