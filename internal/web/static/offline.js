import * as db from './offline-db.js';
import {session, synchronize, denied} from './offline-sync.js';

const controls = document.querySelector('#offline-controls');
const app = document.querySelector('#offline-app');
const channel = 'BroadcastChannel' in window ? new BroadcastChannel('tp-offline') : null;
const format = time => new Date(time).toLocaleString('ru-RU');
const project = Number(controls?.dataset.project || location.pathname.match(/^\/projects\/(\d+)/)?.[1] || new URLSearchParams(location.search).get('project'));
let cfg, projects = [], meta = [], queue = [], current = project;
let running, resync, retry, expiry, attempts = 0, issue = '', ready = false;
let cleanup, displayed, revision = 0, online = navigator.onLine;
// Bind the rendered authenticated page to the cookie marker present when
// it loaded, even when offline storage is disabled. A different login or
// logout must never leave server-rendered private information on screen.
const pageScope = db.marker();
let leaving = false;
function leaveStalePage() {
  if (leaving) return true;
  if (!controls || pageScope === db.marker()) return false;
  leaving = true;
  dispose();
  document.documentElement.hidden = true;
  location.replace('/login');
  return true;
}
const node = (tag,text) => {
  const el = document.createElement(tag);
  el.textContent = text;
  return el;
};

function dispose() {
  revision++;
  cleanup?.();
  cleanup = displayed = null;
  app?.replaceChildren();
}

async function erase(broadcast = true) {
  dispose();
  clearTimeout(expiry);
  clearTimeout(retry);
  cfg = null;
  meta = queue = projects = [];
  if (broadcast) {
    const scope = db.marker();
    if (controls && scope !== pageScope) {
      leaveStalePage();
      return;
    }
    await db.clear(scope);
    channel?.postMessage('clear');
  }
  if (controls) {
    choices();
    paint();
    await show();
  }
}

function status() {
  const date = meta.length && Math.min(...meta.map(m=>m.time));
  const parts = [online ? 'Онлайн' : 'Офлайн'];
  if (running) parts.push('Синхронизация');
  if (!date) parts.push('Нет локальных данных');
  else {
    parts.push('Данные на '+format(date));
    if (Date.now()-date>3600000) parts.push('Данные устарели');
  }
  if (meta.some(m=>m.importStatus!=='ok')) parts.push('Проверьте импорт проекта');
  if (queue.some(op=>op.status==='conflict')) parts.push('Конфликт назначения');
  if (queue.length) parts.push('Не отправлено: '+queue.length);
  if (issue) parts.push(issue);
  return parts.join(' · ');
}

const find = selector => controls.querySelector(selector);
function choices() {
  const list = find('#tp-choices');
  list.replaceChildren();
  const available = projects.length ? projects : meta;
  for (const p of available) {
    const label = node('label','');
    const check = node('input','');
    check.type = 'checkbox';
    check.value = p.id;
    check.checked = cfg ? cfg.ids.includes(p.id) : p.id===(project || available[0]?.id);
    label.append(check,document.createTextNode(p.name));
    list.append(label);
  }
  if (!available.length) list.textContent = 'Для выбора проектов войдите в TeamPulse при наличии сети.';
  find('#tp-days').value = cfg?.days || 30;
  find('#tp-enabled').checked = !!cfg;
}

function paint() {
  find('#tp-status').textContent = status();
  find('#tp-sync').disabled = !!running || !navigator.onLine;
  find('#tp-sync').title = navigator.onLine ? '' : 'Для синхронизации нужна сеть';
  find('#tp-save').disabled = !!running || !projects.length;
  find('#tp-clear').hidden = !cfg;
  find('#tp-open').hidden = !meta.length || !!app;
  find('#tp-open').href = '/offline?project='+(current||meta[0]?.id||'');
  find('#tp-ready').textContent = cfg && ready && cfg.ids.length &&
    cfg.ids.every(id=>meta.some(m=>m.id===id && m.days===cfg.days))
      ? 'Готово к автономной работе до '+format(cfg.expires)
      : !ready ? 'Автономный запуск пока не подтверждён' : 'Подготовка не завершена';
  const size = meta.reduce((n,m)=>n+m.size,0);
  find('#tp-size').textContent = 'Срезы: '+(size/1048576).toFixed(2)+' МБ · В очереди: '+queue.length;
  const saved = find('#tp-saved');
  saved.replaceChildren();
  for (const m of meta) {
    const imported = m.imported ? ' · импорт Git '+format(m.imported) : ' · нет импорта Git';
    const link = node('a',m.name+' · '+m.days+' дн. · '+format(m.time)+imported);
    link.href = '/offline?project='+m.id;
    saved.append(link);
  }
  const outbox = find('#tp-queue');
  outbox.replaceChildren();
  for (const op of queue) {
    const label = {sending:'Ожидает подтверждения',queued:'Ожидает отправки',retry:'Повтор',conflict:'Конфликт'}[op.status];
    const row = node('div',op.name+' · PR #'+op.iid+' → '+(op.after.join(', ')||'снять')+' · '+format(op.created)+' · '+label+' · попыток: '+op.attempts+' '+op.error+' ');
    const cancel = node('button',op.attempts?'Удалить из очереди':'Отменить');
    cancel.type = 'button';
    cancel.disabled = !!running;
    cancel.onclick = async () => {
      if (op.attempts && !confirm('Уже отправленный запрос мог быть выполнен. Удалить только из очереди?')) return;
      try { await db.transition(cfg,op,null); await refresh(); channel?.postMessage('refresh'); }
      catch (error) { fail(error); }
    };
    row.append(cancel);
    outbox.append(row);
  }
}

async function show() {
  if (!app) return;
  const info = meta.find(m=>m.id===current) || meta[0];
  if (!info) {
    dispose();
    const link = node('a','Открыть проекты и войти');
    link.href = '/projects';
    app.append(node('h1','Офлайн-режим'),node('p','Подключитесь к сети и скачайте проекты в настройках офлайн-режима. '+issue),link);
    return;
  }
  const key = [cfg.generation, info.id, info.etag,meta.map(m=>m.id+':'+m.name)].join('|');
  const stamp = 'Срез от '+format(info.time)+' · '+info.days+' дн.';
  if (displayed === key) {
    app.querySelector('.tp-project span').textContent = stamp;
    return;
  }
  dispose();
  const version = revision;
  const owner = cfg;
  current = info.id;
  const [data,filters,view] = await Promise.all([db.snapshot(info), db.filters(current), import('./offline-view.js')]);
  if (version!==revision || !db.valid(owner)) return;
  const select = node('select','');
  select.setAttribute('aria-label','Локальный проект');
  for (const m of meta) select.add(new Option(m.name,m.id,false,m.id===current));
  select.onchange = () => {
    current = Number(select.value);
    history.replaceState(null,'','/offline?project='+current);
    show().catch(fail);
  };
  const root = node('section','');
  const caption = node('div','');
  caption.className = 'tp-project';
  caption.append(select,node('span',stamp));
  app.append(caption,root);
  cleanup = view.render(root,data,{
    filters:filters||{},
    saveFilters:value=>db.saveFilters(owner,info.id,value).catch(fail),
    enqueue:async ({iid,before,after})=>{
      const row = data.pulls.Rows.find(r=>r.iid===iid);
      if (!row?.Active || !db.valid(owner)) throw Error('Обновите проект');
      if (queue.some(op=>op.project===info.id && op.iid===iid)) throw Error('Для этого PR уже есть операция в очереди');
      const op = {id:crypto.randomUUID(),project:info.id,name:info.name,iid,before,after,head:row.HeadSHA||'',
        created:Date.now(),status:'queued',attempts:0,error:''};
      await db.transition(owner,null,op);
      queue = await db.operations();
      paint();
      channel?.postMessage('refresh');
      if (running) resync = true;
      else if (navigator.onLine) sync();
    }
  });
  displayed = key;
}

async function refresh() {
  if (leaveStalePage()) return;
  const previous = cfg;
  cfg = await db.config();
  if (leaveStalePage()) return;
  clearTimeout(expiry);
  if (cfg && db.valid(cfg) && controls.dataset.user && Number(controls.dataset.user)!==cfg.user) {
    // A stale tab must never erase a newer user's valid profile.
    issue = 'Пользователь изменился. Обновите страницу';
    await erase(false);
    return;
  }
  if (cfg && !db.valid(cfg)) {
    await erase();
    return;
  }
  if (cfg) {
    expiry = setTimeout(()=>{ issue='Срок доступа истёк'; erase().catch(fail); },cfg.expires-Date.now());
    [meta,queue] = await Promise.all([db.metadata(),db.operations()]);
    if (!db.valid(cfg)) return;
  } else { meta = queue = []; }
  if (previous?.generation!==cfg?.generation) choices();
  paint();
  await show().catch(fail);
}

function fail(error) {
  issue = error.name==='QuotaExceededError' ? 'Недостаточно места. Уменьшите глубину истории.' :
    'Ошибка синхронизации: '+(error instanceof TypeError ? 'нет связи с сервером' : error.message);
  paint();
}

async function run(selection) {
  const identity = await session();
  online = true;
  if (controls.dataset.user && Number(controls.dataset.user)!==identity.user) {
    await erase(false);
    throw Object.assign(Error('Пользователь изменился. Обновите страницу'),{status:400});
  }
  if (cfg && cfg.scope!==identity.scope) { await refresh(); return; }
  projects = identity.projects;
  if (selection) {
    const next = {...selection,scope:identity.scope,user:identity.user,expires:identity.expires,generation:crypto.randomUUID()};
    await db.configure(cfg,next);
    cfg = next;
  }
  choices();
  if (!cfg) return;
  await synchronize(cfg,identity,(done,total)=>{
    const progress = find('progress');
    progress.hidden = false;
    progress.max = total||1;
    progress.value = done;
    find('#tp-status').textContent = 'Синхронизация · '+done+' из '+total;
  });
}

async function sync(selection) {
  if (running || leaveStalePage()) return;
  clearTimeout(retry);
  online = navigator.onLine;
  if (!online) { paint(); return; }
  issue = '';
  running = true;
  paint();
  try {
    if (navigator.locks) await navigator.locks.request('tp-sync',()=>run(selection));
    else await run(selection);
    attempts = 0;
  } catch (error) {
    if (denied(error)) {
      await erase();
      if (controls.dataset.user && !leaving) {
        leaving = true;
        document.documentElement.hidden = true;
        location.replace('/login');
        return;
      }
    }
    if (error instanceof TypeError) online = false;
    fail(error);
    if (cfg && (!error.status || error.status>=500 || [409,429].includes(error.status)) &&
        !(error instanceof DOMException && error.name!=='AbortError')) {
      retry = setTimeout(()=>sync(),Math.min(300000,2000*2**attempts++));
    }
  } finally {
    running = false;
    find('progress').hidden = true;
    await refresh().catch(fail);
    channel?.postMessage('refresh');
    if (resync) { resync = false; sync(); }
  }
}

async function main() {
  if (!controls) {
    if (['/login','/register'].includes(location.pathname)) await erase();
    return;
  }
  controls.innerHTML = `
    <details id="tp-panel">
      <summary>Офлайн-режим</summary>
      <section>
        <label><input type="checkbox" id="tp-enabled"> Хранить данные на этом устройстве</label>
        <p>Только для личного устройства. Данные доступны в профиле браузера без шифрования до окончания сессии (до 12 ч). При выходе срезы и очередь удаляются. По истечении срока приложение очистит их при следующем открытии или во время работы. Браузер может освободить место раньше.</p>
        <fieldset><legend>Проекты · до 5</legend><div id="tp-choices"></div></fieldset>
        <label>История <select id="tp-days"><option value="7">7 дней</option><option value="30">30 дней</option><option value="90">90 дней</option><option value="365">365 дней</option></select></label>
        <div class="tp-actions"><button type="button" id="tp-save" class="btn btn-accent">Скачать данные для офлайн-работы</button>
        <button type="button" id="tp-sync" class="btn btn-outline">Синхронизировать</button></div>
        <progress hidden></progress><strong id="tp-ready"></strong>
        <div id="tp-saved"></div><span id="tp-size"></span><div id="tp-queue"></div>
        <p>Назначения сохраняются в TeamPulse. Публикация у провайдера, импорт Git и изменение проекта требуют сети.</p>
        <button type="button" id="tp-clear">Очистить локальные данные</button>
      </section>
    </details>
    <span id="tp-status" role="status"></span><a id="tp-open" hidden>Открыть срез</a>`;
  const panel = find('#tp-panel');
  document.querySelector('#offline-settings')?.addEventListener('click',()=>{
    panel.open = true;
    panel.scrollIntoView({block:'center'});
  });
  const enabled = find('#tp-enabled');
  const clear = async () => {
    if (confirm('Отключить хранение и удалить все срезы, фильтры и неотправленные операции?')) {
      await erase();
      if (running) resync = true;
      else if (navigator.onLine) sync();
    } else enabled.checked = !!cfg;
  };
  enabled.onchange = () => { if (!enabled.checked && cfg) clear(); };
  find('#tp-clear').onclick = clear;
  find('#tp-sync').onclick = ()=>sync();
  find('#tp-save').onclick = async () => {
    const ids = [...find('#tp-choices').querySelectorAll(':checked')].map(el=>Number(el.value));
    if (!ids.length || ids.length>5) { issue='Выберите от 1 до 5 проектов'; paint(); return; }
    if (queue.some(op=>!ids.includes(op.project))) { issue='Сначала разберите очередь исключаемых проектов'; paint(); return; }
    if (!navigator.onLine) { issue='Для загрузки нужна сеть'; paint(); return; }
    enabled.checked = true;
    navigator.storage?.persist?.().catch(()=>{});
    await sync({ids,days:Number(find('#tp-days').value)});
  };
  document.addEventListener('submit',async event=>{
    if (!event.target.matches('form[action="/logout"]')) return;
    event.preventDefault();
    if (queue.length && !confirm('При выходе очередь будет удалена. Выйти?')) return;
    try { await erase(); } finally { event.target.submit(); }
  });
  if (channel) channel.onmessage = e => {
    if (leaveStalePage()) return;
    if (e.data==='clear') erase(false);
    else if (!running) refresh().catch(fail);
  };
  addEventListener('online',()=>sync());
  addEventListener('offline',()=>{online=false; paint();});
  addEventListener('pageshow',event=>{
    if (!leaveStalePage() && event.persisted) location.reload();
  });
  document.addEventListener('visibilitychange',()=>{
    if (!document.hidden && !leaveStalePage()) refresh().then(()=>{if (cfg && navigator.onLine) sync();}).catch(fail);
  });
  // Cookie changes do not dispatch a portable event. Poll active pages as a
  // fallback for browsers without BroadcastChannel and for Clear-Site-Data.
  setInterval(()=>{if (!document.hidden) leaveStalePage();},1000);
  choices();
  await refresh();
  if (app && !cfg) panel.open = true;
  panel.addEventListener('toggle',()=>{
    if (panel.open && !projects.length && navigator.onLine && !running) sync();
  });
  setInterval(()=>{
    if (!document.hidden && cfg && !running) {
      if (!db.valid(cfg)) erase().catch(fail);
      else find('#tp-status').textContent = status();
    }
  },60000);
  Promise.resolve(window.teamPulseReady).then(ok=>{ready=!!ok;paint();});
  // Ordinary SSR navigation should not recalculate every project on each click.
  const recent = meta.length && meta.every(m=>Date.now()-m.time<60000);
  if (navigator.onLine && (app || panel.open || cfg && (!recent || queue.length))) sync();
}
main().catch(error=>{
  if (controls) controls.textContent = 'Офлайн-хранилище недоступно. '+error.message;
}).finally(() => { if (app) window.dispatchEvent(new Event('tp-local-view-ready')); });
