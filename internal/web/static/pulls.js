(() => {
  const $ = id => document.getElementById('pr-' + id);
  const root = document.getElementById('reviews'), graph = document.querySelector('.graph');
  if(!root || !graph) return;
  const [graphTab, historyTab, pullTab] = root.querySelectorAll('.review-views button');
  const form = $('filters'), fields = form.elements, dialog = $('detail'), panel = $('content');
  const statuses = {unassigned:'Ожидает назначения', assigned:'Ревьюер назначен', review:'Ревью начато',
    changes:'Требуются изменения', again:'Ожидает повторного ревью', approved:'Одобрено', draft:'Черновик',
    merged:'Объединено', closed:'Закрыто', unknown:'История не загружена'};
  const levels = {late:'Просрочено', long:'Долгое ожидание', attention:'Внимание', normal:'В норме'};
  const criteria = ['Покрытие','Глубина опыта','Актуальность','Опыт ревью','Доступность'];
  const timings = {assignment:'До назначения',first:'До первого ревью',ready:'От готовности до ревью',response:'Ответ ревьюера',approval:'До одобрения',merge:'До объединения',repeat:'Повторное ревью'};
  const missing = 'Нет данных';
  let board, position = 0, focusPR, busy = false;
  const date = t => !t || t.startsWith('0001') ? missing : new Date(t).toLocaleString(undefined,{dateStyle:'short',timeStyle:'short'});
  const duration = s => s == null ? missing : s < 60 ? Math.floor(s)+' с' : s < 3600 ? Math.floor(s/60)+' мин' :
    s < 86400 ? Math.floor(s/3600)+' ч '+Math.floor(s%3600/60)+' мин' : Math.floor(s/86400)+' д '+Math.floor(s%86400/3600)+' ч';
  const name = k => board?.People?.[k]?.Name || k || missing;
  const pct = x => Number.isFinite(x) ? Math.round(100*x)+'%' : missing;
  const age = r => r.Pending ? (Number.isFinite(Date.parse(r.Start)) ? Math.max(0,(Date.now()-Date.parse(r.Start))/1000) : null) : r.Times?.first;
  const files = r => r.Changes || [];
  const assigned = r => r.Assigned || [];
  const top = r => (r.Ranking || []).slice(0,3);
  const volume = r => files(r).reduce((s,f)=>s+f.additions+f.deletions,0);
  function el(parent,tag,text,cls) {
    const n = document.createElement(tag);
    if (text != null) n.textContent = text;
    if (cls) n.className = cls;
    parent.append(n);
    return n;
  }
  function btn(parent,label,fn,cls='pr-text') {
    const b = el(parent,'button',label,cls);
    b.type='button'; b.onclick=fn; return b;
  }
  function person(parent,k) {
    el(parent,'span',Array.from(name(k))[0].toUpperCase(),'pr-avatar');
    parent.append(name(k));
  }
  function link(parent,r) {
    const text = '#'+r.iid+' '+r.title;
    if (!/^https?:\/\//i.test(r.URL)) return el(parent,'strong',text);
    const a = el(parent,'a',text);
    a.href=r.URL; a.target='_blank'; a.rel='noopener noreferrer'; return a;
  }
  function group(parent,title) {
    const d=el(parent,'details'); el(d,'summary',title); return d;
  }
  const picker = $('picker'), filters = document.getElementById('graphFilters');
  const toggle = document.getElementById('graph-options');
  const views = new Map([
    [graphTab, {title: 'Граф PR', description: root.querySelector('.review-heading p').textContent}],
    [historyTab, {title: 'История файлов', description: 'Как менялись файлы проекта и кто над ними работал.'}],
    [pullTab, {title: 'Pull Requests', description: 'Найдите запросы, которые дольше всего ждут ревью.'}],
  ]);
  const graphModes = {
    tree: {title: 'Структура репозитория', center: 'Проект', file: 'Файл', edge: 'Структура'},
    history: {title: 'История изменений', center: 'Разработчик', file: 'Файл', edge: 'Изменение файла'},
    pull: {title: 'Связи выбранного PR', center: 'Pull Request', file: 'Изменённый файл', edge: 'Связь / история файла'},
  };
  let current;
  function expand(open) {
    filters.hidden = !open;
    toggle.setAttribute('aria-expanded', String(open));
  }
  toggle.onclick = () => expand(filters.hidden);
  function showGraph(history, detail) {
    const mode = history ? graphModes.history : detail ? graphModes.pull : graphModes.tree;
    graph.querySelector('.graph-toolbar h2').textContent = mode.title;
    graph.querySelector('.graph-center').textContent = mode.center;
    graph.querySelector('.graph-file-key').textContent = mode.file;
    graph.querySelector('.graph-edge-key').textContent = mode.edge;
    graph.querySelector('.graph-person-key').hidden = !detail;
    graph.querySelector('.graph-recommended-key').hidden = !detail;
    graph.querySelector('.graph-folder-key').hidden = !!detail;
    picker.hidden = history;
    toggle.hidden = !!detail;
    if (history || detail) delete graph.dataset.prFallback;
    expand(history);
    filters.elements.view.value = history ? 'history' : 'tree';
    graph.dispatchEvent(new CustomEvent('pullgraph', {detail}));
  }

  // Keep a single live queue in the layout: on an ultrawide screen it is
  // beside the graph, otherwise it is a separate tab, including after resize.
  function queueLayout() {
    const pulls = current === pullTab;
    const docked = !!current && !pulls && window.innerWidth >= 4800;
    const queue = $('board');
    if (!pulls && !docked && queue.contains(document.activeElement))
      current?.focus({preventScroll:true});
    root.toggleAttribute('data-queue-dock', docked);
    queue.hidden = !(pulls || docked);
    queue.querySelector('.pr-dock-heading').hidden = !docked;
  }
  window.addEventListener('resize', () => {
    // Preserve a real Code Review dialog on resize rather than hiding its
    // ancestor in the middle of an assignment or settings change.
    if (window.innerWidth < 4800 && root.hasAttribute('data-queue-dock') &&
        root.querySelector('#pr-board .flow-modal[open]')) {
      show(pullTab);
    } else queueLayout();
  });

  function show(tab, detail) {
    if (dialog.open) dialog.close();
    if (current === pullTab) position = scrollY;
    current = tab;
    const pulls = tab === pullTab;
    queueLayout();
    graph.hidden = pulls;
    for (const button of views.keys()) button.setAttribute('aria-pressed', String(button === tab));
    const { title, description } = views.get(tab);
    root.querySelector('h1').textContent = title;
    const crumb = document.getElementById('graph-crumb');
    if (crumb) crumb.textContent = title;
    root.querySelector('.review-heading p').textContent = description;
    $('switch').textContent = tab === graphTab ? 'Очередь PR' : 'Граф PR';
    if (!pulls) showGraph(tab === historyTab, detail);
    window.scrollTo(0, pulls ? position : 0);
  }
  function openGraph() {
    const row = board?.Rows?.find(r => String(r.iid) === picker.value);
    if (row) return analyze(row);
    if (board && !board.Rows.some(r=>r.Active)) graph.dataset.prFallback='Нет активных запросов на слияние. Показана структура репозитория.';
    else delete graph.dataset.prFallback;
    show(graphTab);
  }
  graphTab.onclick = picker.onchange = openGraph;
  historyTab.onclick = () => show(historyTab);
  pullTab.onclick = () => show(pullTab);
  $('switch').onclick = () => current === graphTab ? show(pullTab) : openGraph();
  window.addEventListener('hashchange', () => location.hash === '#pulls' ? show(pullTab) : openGraph());
  $('close').onclick = () => dialog.close();

  function summary(box, r, selectFile, selectPerson, selectedNode) {
    const head = el(box, 'div', null, 'review-line review-pr-header');
    el(head, 'h2', 'PR #' + r.iid);
    if (/^https?:\/\//i.test(r.URL)) link(head, r).textContent = 'Открыть ↗';
    el(box, 'h2', r.title || 'Без названия');
    const meta=el(box,'div',null,'review-summary-meta');
    const author = el(meta, 'div', null, 'review-person');
    person(author, r.author_login || r.author_name);
    const state=el(meta,'span', r.Pending ? 'Ждёт ревью · ' + duration(age(r)) : statuses[r.Status] || missing, 'review-state');
    state.dataset.state=r.Level||r.Status||'unknown';
    state.dataset.status=r.Pending?'pending':(r.Status||'unknown');
    if (!r.FilesOK) el(box,'p','Список файлов неполон. Для уточнения обновите PR.','review-data-warning');
    if (r.MissingCommits) el(box,'p','Нет подтверждённого списка коммитов. Рейтинг временно недоступен.','review-data-warning');
    renderFiles(box, r, selectFile, selectedNode);
    renderCandidates(box, r, selectPerson, selectedNode);
    const actions = el(box, 'div', null, 'review-panel-actions');
    const action = !r.Active ? 'Подробнее' : board.Provider === 'GitHub' ? 'Выбрать ревьюера' : 'Назначить ревьюера';
    btn(actions, action, () => openPR(r, r.Active), 'btn review-action');
    if (r.Active) btn(actions, 'Все сведения PR', () => openPR(r), 'pr-text');
  }

  function renderFiles(box, r, selectFile, selectedNode) {
    el(box, 'h3', 'Изменённые файлы · '+files(r).length);
    const paths = el(box, 'div', null, 'review-files');
    for (const file of files(r)) {
      const row=btn(paths, file.path, () => selectFile(file.path), 'graph-row');
      row.setAttribute('aria-pressed',String(selectedNode?.file?.path===file.path));
      if (Number.isFinite(file.additions) && Number.isFinite(file.deletions) && file.additions>=0 && file.deletions>=0)
        el(row,'span','+'+file.additions+' / −'+file.deletions);
      if(file.excluded) row.title='Изменённый файл исключён из расчёта';
    }
    if(!files(r).length)el(paths,'p','Файлы пока не загружены.');
  }

  function renderCandidates(box, r, selectPerson, selectedNode) {
    el(box, 'h3', 'Кого пригласить на ревью');
    const candidates = top(r);
    const total = files(r).filter(f => !f.excluded).length;
    const list=el(box,'div',null,'review-candidate-list');
    for (const c of candidates) {
      const row=btn(list,'',()=>selectPerson(c.Key),'review-candidate');
      row.setAttribute('aria-pressed',String(selectedNode?.author?.id===c.Key));
      const line=el(row,'span',null,'review-line');
      person(el(line, 'span', null, 'review-person'), c.Key);
      el(line,'strong',Number.isFinite(c.Score)?Math.round(c.Score)+'/100':missing,'review-candidate-score');
      const h=r.History?.[c.Key],waiting=board.People?.[c.Key]?.Waiting;
      const reason=el(row,'span',(h? h.Files+' из '+total+' файлов': 'Нет прямой истории')+
        (Number.isFinite(waiting)?' · '+waiting+' PR в ожидании':''),'review-candidate-reason');
      if(h?.Modules) reason.title='В расчёте учтён опыт в каталоге';
      if(Number.isFinite(c.Parts?.[0])) {
        const bar=el(row,'progress',null,'review-candidate-coverage');
        bar.max=1;bar.value=Math.max(0,Math.min(1,c.Parts[0]));bar.setAttribute('aria-label','Покрытие файлов: '+pct(c.Parts[0]));
      }
    }
    if (!candidates.length) el(box, 'p', 'Недостаточно подтверждённой истории для рекомендации.','review-data-warning');
    else if (candidates.length < 2)el(box,'p','Доступно меньше двух кандидатов.','review-data-warning');
    if (assigned(r).length) el(box, 'p', 'Назначены · ' + assigned(r).map(name).join(', '));
  }

  function pullGraph(r) {
    const authors=new Map(), preferred=top(r).map(c=>c.Key);
    const authorKey=r.author_login || (r.author_name ? '#author:'+r.iid : null);
    const actualFiles=files(r).filter(f=>typeof f.path==='string'&&f.path.length);
    const countable=actualFiles.filter(f=>!f.excluded).length;
    const add=k=>{
      if(!k || authors.has(k))return;
      const main=k===authorKey, active=assigned(r).includes(k), recommended=preferred.includes(k);
      const h=r.History?.[k], count=h?.Files;
      const coverage=r.Ranking?.find(c=>c.Key===k)?.Parts?.[0] ?? (Number.isFinite(count)&&countable>0? count/countable:null);
      const role=main?'author':active?'assigned':recommended?'candidate':'developer';
      const label={author:'Автор PR',assigned:'Назначенный ревьюер',candidate:'Кандидат на ревью',developer:'Разработчик'}[role];
      authors.set(k,{id:k,name:main?r.author_name || r.author_login:name(k),visible:true,featured:main||active||recommended,role,
        detail:label+(Number.isFinite(coverage)&&!main?' · покрытие '+pct(coverage):'')});
    };
    [authorKey,...assigned(r),...preferred].forEach(add);
    const changes=actualFiles.map(f=>{
      const edges=Object.entries(f.People || {}).filter(([k,h])=>!!k&&Number.isFinite(h?.Count)&&h.Count>0)
        .map(([author,h])=>{add(author);return {author,commits:h.Count};});
      return {path:f.path,edges,commits:edges.reduce((s,e)=>s+e.commits,0),excluded:!!f.excluded,
        additions:f.additions,deletions:f.deletions,previousPath:f.previous_path};
    });
    return {
      summary: (box, selectFile, selectPerson, node) => summary(box, r, selectFile, selectPerson, node),
      pull: true, pr: {iid: r.iid, title: r.title}, authors, files: changes, matches: changes.length,
    };
  }

  function analyze(r) {
    picker.value = String(r.iid);
    show(graphTab, pullGraph(r));
  }
  function options(field,title,entries) {
    const selected=field.value;
    field.replaceChildren(new Option(title,''));
    for(const [k,v] of entries) field.add(new Option(v,k));
    if([...field.options].some(o=>o.value===selected)) field.value=selected;
  }
  // Выбираем первый ожидающий PR в том же порядке, что и в списке.
  function comparePulls(a, b) {
    const start = r => Date.parse(r.Start || r.created_at) || 0;
    return Number(b.Active) - Number(a.Active) ||
      Number(b.Pending) - Number(a.Pending) ||
      start(a) - start(b) || a.iid - b.iid;
  }

  function renderPicker() {
    const selected = picker.value;
    const rows = board.Rows.filter(r => r.Active || files(r).length).sort(comparePulls);
    options(picker, graphModes.tree.title, rows.map(r => [r.iid, '#' + r.iid + ' · ' + r.title]));
    $('count').textContent = String(rows.filter(r => r.Active).length);
    const first = rows.find(r => r.Active);
    if (!current && first) picker.value = String(first.iid);
    if (!selected || current !== graphTab || !graph.classList.contains('analyzing')) return;
    const row = rows.find(r => String(r.iid) === selected);
    if (row) {
      // Обновляем данные под открытым диалогом, сохраняя прокрутку и вкладку.
      graph.dispatchEvent(new CustomEvent('pullgraph', {detail: pullGraph(row)}));
    } else {
      picker.value = first ? String(first.iid) : '';
      openGraph();
    }
  }

  function render() {
    const b = board;
    renderPicker();
    $('config').disabled=false;
    $('update').textContent=(b.Provider || 'Нет подключения')+' · Обновлено '+date(b.Updated);
    $('sync').disabled=!b.Provider;
    const partial=b.Rows.filter(r=>!r.EventsOK||!r.FilesOK).length;
    $('notice').textContent=[b.Warning,partial?'Неполные данные по '+partial+' PR. Без истории ревью они видны в «Все PR».':''].filter(Boolean).join(' ');
    $('stats').replaceChildren();
    for(const [label,v] of [['Открыто',b.Open],['Без ревьюера',b.Unassigned],['Ждут ревью',b.Pending],['На ревью',b.Reviewing],['Просрочено',b.Late],['Среднее',duration(b.Mean)],['Медиана',duration(b.Median)]]) {
      const card=el($('stats'),'div',label); el(card,'b',v);
    }
    $('period').textContent='До первого ревью · созданы с '+date(b.From)+' по '+date(b.To)+' · '+b.Sample+' PR';
    const people=Object.values(b.People).sort((a,c)=>c.Waiting-a.Waiting || a.Name.localeCompare(c.Name));
    const load=$('load').querySelector('div'); load.replaceChildren();
    el(load,'small','За период '+date(b.From)+' — '+date(b.To)+' · выберите имя для просмотра активных назначений');
    for(const u of people) {
      const line=el(load,'div',null,'pr-flex');
      btn(line,u.Name,()=>{form.reset();fields.queue.value='active';fields.reviewer.value=u.Key;$('extra').hidden=false;$('load').open=false;list();});
      el(line,'small','Активных '+u.Active+' · Ждут ответа '+u.Waiting+' · Просрочено '+u.Late+' · Медиана '+duration(u.Median)+' · Проверено '+u.Done);
    }
    options(fields.status,'Все статусы',Object.entries(statuses));
    options(fields.author,'Все авторы',[...new Map(b.Rows.map(r=>[r.author_login,r.author_name||r.author_login]))]);
    options(fields.reviewer,'Все ревьюеры',people.map(u=>[u.Key,u.Name]));
    list();
  }
  function list() {
    if(!board)return;
    const f=Object.fromEntries(new FormData(form));
    const rows=board.Rows.filter(r=>{
      if(f.queue==='pending'&&!r.Pending || f.queue==='active'&&!r.Active || f.queue==='late'&&r.Level!=='late' ||
        f.queue==='free'&&(!r.Active||assigned(r).length) || f.status&&r.Status!==f.status ||
        f.author&&r.author_login!==f.author || f.reviewer&&!assigned(r).includes(f.reviewer))return false;
      const t=Date.parse(r.created_at);
      if(f.from&&t<new Date(f.from+'T00:00:00') || f.to&&t>new Date(f.to+'T23:59:59.999'))return false;
      if(f.branch&&![r.Source,r.Target].some(v=>v.toLowerCase().includes(f.branch.toLowerCase())))return false;
      return !f.q || ['#'+r.iid,r.title,r.author_name,r.author_login,...assigned(r),...assigned(r).map(name),...files(r).map(x=>x.path)]
        .join(' ').toLowerCase().includes(f.q.trim().toLowerCase());
    });
    const by={new:r=>Date.parse(r.created_at),time:r=>age(r)??-1,files:r=>files(r).length,size:volume}[f.order];
    if(by)rows.sort((a,b)=>by(b)-by(a));
    $('heading').textContent='Очередь · '+rows.length;
    const box=$('list');box.replaceChildren();
    if(!rows.length)el(box,'p',!board.Rows.length?'Нет загруженных PR. Проверьте подключение и нажмите «Обновить PR».':'По этим фильтрам очередь пуста. Выберите «Все PR» или измените условия.');
    for(const r of rows){
      const line=el(box,'article',null,'pr-row');
      const info=el(line,'div');link(info,r);
      const author=el(info,'small');person(author,r.author_login);
      el(info,'small',r.Source+' → '+r.Target+' · '+date(r.created_at));
      const state=el(line,'div');el(state,'strong',statuses[r.Status]);
      const timer=el(state,'small');timer.dataset.iid=r.iid;
      el(state,'small',r.FilesOK?'Файлов '+files(r).length+' · '+size(r):'Файлы не загружены');
      const who=el(line,'div');
      el(who,'div',assigned(r).length?assigned(r).map(name).join(', ')+' · '+(r.Mode==='local'?'локально':(board.Provider || 'провайдер')):'Не назначен');
      el(who,'small',top(r).map(c=>name(c.Key)+' '+Math.round(c.Score)).join(' · ') || (r.FilesOK?'Нет подходящей истории':'Нет расчёта'));
      const actions=el(line,'div');
      if(r.Active)btn(actions,board.Provider==='GitHub'?'Локальный выбор':assigned(r).length?'Изменить':'Назначить',()=>openPR(r,true),'btn btn-outline');
      btn(actions,'Подробнее',()=>openPR(r));
      line.onclick=e=>{if(!e.target.closest('a,button'))openPR(r);};
    }
    tick();
  }
  function size(r){
    if(files(r).some(f=>f.additions<0)) return missing;
    return '+'+files(r).reduce((s,f)=>s+f.additions,0)+' / −'+files(r).reduce((s,f)=>s+f.deletions,0);
  }
  function tick(){
    if(!board)return;
    const rows=new Map(board.Rows.map(r=>[r.iid,r]));
    root.querySelectorAll('[data-iid]').forEach(n=>{
      const r=rows.get(+n.dataset.iid);if(!r)return;
      const h=age(r)/3600,[a,b,c]=board.Config.Hours;
      const key=h>c?'late':h>=b?'long':h>=a?'attention':'normal';
      n.textContent=(r.Pending?levels[key]+' · ':'До ревью · ')+duration(age(r));
      if(r.Pending)n.className='pr-tag '+key;
    });
  }
  setInterval(tick,10000);
  form.onsubmit=e=>e.preventDefault();
  form.oninput=list;
  form.onreset=()=>setTimeout(list);
  $('more').onclick=()=>{$('extra').hidden=!$('extra').hidden;};
  function openPR(r,edit=false) {
    focusPR=r.iid;
    panel.replaceChildren();
    $('title').replaceChildren();
    link($('title'),r);
    if(!dialog.open)dialog.showModal();
    panel.scrollTop=0;
    const info=el(panel,'div');person(info,r.author_login);
    el(panel,'p',r.Source+' → '+r.Target+' · '+statuses[r.Status]+'\nСоздан '+date(r.created_at));
    el(panel,'div').dataset.iid=r.iid;tick();
    if(board.Provider==='GitHub'){
      const bar=el(panel,'div',null,'pr-flex');
      const note=el(bar,'small','Обновлено '+date(r.Fetched?.startsWith('0001')?board.Updated:r.Fetched));
      btn(bar,'Обновить этот PR',async()=>{
        note.textContent='Запрашиваем GitHub…';
        if(await request('/'+r.iid+'/sync','POST',undefined,note)&&dialog.open&&focusPR===r.iid)
          openPR(board.Rows.find(x=>x.iid===r.iid));
      });
    }
    if(files(r).length)btn(panel,'Показать на графе',()=>analyze(r),'btn btn-accent');
    if(r.Body)el(group(panel,'Описание'),'p',r.Body);
    if(r.Mode==='local')el(panel,'small','У провайдера · '+((r.Remote||[]).map(name).join(', ')||'нет назначений'));
    const stats=group(panel,'Время ревью');
    for(const [k,v] of Object.entries(timings))el(stats,'small',v+' · '+duration(r.Times[k]));
    const assignment=el(panel,'div',null,'pr-box');
    el(assignment,'strong','Ревьюеры · '+(r.Mode==='local'?'только TeamPulse':board.Provider || 'провайдер'));
    el(assignment,'p',assigned(r).map(name).join(', ') || 'Нет назначений');
    const selected=new Set(assigned(r));
    const controls=new Map();
    if(r.Active){
      const localPlan=board.Provider==='GitHub';
      const choose=group(assignment,localPlan?'План ревью в TeamPulse':'Назначить или заменить');
      choose.open=edit;
      const search=el(choose,'input');search.placeholder='Поиск разработчика';
      const choices=el(choose,'div',null,'pr-choices');
      const keys=[...new Set([...selected,...top(r).map(c=>c.Key),...Object.keys(board.People)])];
      for(const k of keys){
        if(k===r.author_login||r.ExcludedAuthors?.includes(k))continue;
        const label=el(choices,'label',name(k)+' · '+(board.People[k]?.Waiting ?? '—')+' в ожидании');
        const check=el(label,'input');check.type='checkbox';check.checked=selected.has(k);
        check.onchange=()=>check.checked?selected.add(k):selected.delete(k);
        controls.set(k,check);
      }
      search.oninput=()=>{for(const [k,v] of controls)v.parentNode.hidden=!(name(k)+' '+k).toLowerCase().includes(search.value.toLowerCase());};
      btn(choose,'Снять все',()=>{selected.clear();for(const v of controls.values())v.checked=false;});
      const publish=el(el(choose,'label','Синхронизировать с '+(board.Provider||'провайдером')),'input');
      publish.type='checkbox';publish.disabled=!board.CanPublish||localPlan;publish.parentElement.hidden=localPlan;
      el(choose,'small',localPlan?'Локальный выбор сохраняется для анализа. Для отправки запроса в GitHub и запуска таймера используйте основную очередь.':board.CanPublish?'Для записи нужен подтверждённый логин. Без отметки изменения останутся в TeamPulse.':'Без авторизованного подключения доступны локальные назначения.');
      const msg=el(choose,'p');msg.setAttribute('role','status');
      btn(choose,localPlan?'Сохранить выбор':'Сохранить назначение',async()=>{
        const overloaded=[...selected].filter(k=>!assigned(r).includes(k)&&board.People[k]?.Waiting>=board.Config.Overload);
        if(overloaded.length&&!confirm('Высокая нагрузка у '+overloaded.map(name).join(', ')+'. Продолжить?'))return;
        msg.textContent='Сохраняем…';
        const ok=await request('/'+r.iid+'/reviewers','PUT',{Before:assigned(r),After:[...selected],Publish:publish.checked},msg);
        if(ok&&dialog.open&&focusPR===r.iid){
          openPR(board.Rows.find(x=>x.iid===r.iid));
          panel.prepend(el(document.createDocumentFragment(),'p',publish.checked?'Провайдер подтвердил назначение':'Сохранено в TeamPulse','pr-success'));
        }
      },'btn btn-accent');
    }
    el(panel,'h3',board.Provider==='GitHub'?'Опыт работы с файлами':'Рекомендуемые ревьюеры');
    if(r.MissingCommits)el(panel,'p','Нет подтверждённого списка коммитов. Рейтинг временно недоступен.');
    else if(!r.FilesOK)el(panel,'p','Список файлов неполный. Повторите синхронизацию.');
    else if(top(r).length<2)el(panel,'p','Мало подходящих участников с историей до открытия PR. Автор, боты и недоступные аккаунты исключены.');
    if(!r.ReviewData)el(panel,'small','Недостаточно истории ревью. Вес распределён между остальными критериями.');
    const total=files(r).filter(f=>!f.excluded).length;
    let more;
    (r.Ranking||[]).forEach((c,i)=>{
      if(i===3)more=group(panel,'Остальные кандидаты · '+(r.Ranking.length-3));
      const box=el(more||panel,'div',null,'pr-box'), h=r.History?.[c.Key] || {};
      const title=el(box,'strong');person(title,c.Key);title.append(' · '+c.Score.toFixed(1)+'/100');
      el(box,'p','Знакомые файлы '+(h.Files??missing)+' из '+total+' ('+pct(c.Parts?.[0])+') · '+(h.Commits??missing)+' комм. за '+(h.Days??missing)+' дн.\nПоследняя работа '+date(h.Last)+' · В ожидании '+(board.People?.[c.Key]?.Waiting??missing)+' PR');
      if(h.Modules)el(box,'small','Для новых файлов ('+h.Modules+') учтён опыт в каталоге с коэффициентом 0,25.');
      const calc=group(box,'Расчёт соответствия');
      const weights=board.Config.Weights.map((w,j)=>j===3&&!r.ReviewData?0:w), sum=weights.reduce((a,b)=>a+b);
      criteria.forEach((v,j)=>el(calc,'small',v+' · '+(j===3&&!r.ReviewData?missing:pct(c.Parts[j])+' × вес '+pct(weights[j]/sum)+' = '+(100*c.Parts[j]*weights[j]/sum).toFixed(1))));
      if(r.Active)btn(box,board.Provider==='GitHub'?'Добавить в план':'Выбрать для назначения',()=>{
        const check=controls.get(c.Key);if(!check)return;check.checked=true;selected.add(c.Key);
        assignment.querySelector('details').open=true;assignment.scrollIntoView();
      });
    });
    el(panel,'h3','Изменённые файлы · '+files(r).length);
    const folders=new Map();
    for(const f of files(r)){
      const dir=f.path.slice(0,f.path.lastIndexOf('/')+1)||'Корень проекта';
      if(!folders.has(dir))folders.set(dir,group(panel,dir));
      const box=el(folders.get(dir),'div',null,'pr-box');
      el(box,'strong',f.path);
      el(box,'small',f.kind+' · '+(f.additions<0?missing:'+'+f.additions+' / −'+f.deletions)+(f.excluded?' · Вне расчёта':''));
      if(f.previous_path)el(box,'small','Ранее '+f.previous_path);
      for(const [k,h] of Object.entries(f.People||{}))el(box,'small',name(k)+' · '+h.Count+' комм. · '+date(h.Last));
    }
    el(panel,'h3','История событий');
    const timeline=[[r.created_at,'Создано']];
    const eventNames={...statuses,revision:'Новая версия',ready:'Готово к ревью',assign:'Назначение',remove:'Снятие',reopen:'Открыто повторно',review:'Ревью'};
    for(const e of r.Events||[])timeline.push([e.At,[eventNames[e.Kind]||e.Kind,e.Actor,e.Target&&name(e.Target)].filter(Boolean).join(' · ')]);
    if(r.first_review_at)timeline.push([r.first_review_at,'Первое ревью']);
    if(r.merged_at)timeline.push([r.merged_at,'Объединено']);else if(r.closed_at)timeline.push([r.closed_at,'Закрыто']);
    for(const e of r.Audit||[])timeline.push([e.At,e.Actor+' · '+((e.Before||[]).map(name).join(', ')||'—')+' → '+((e.After||[]).map(name).join(', ')||'—')+' · '+({failed:'Не подтверждено',provider:'Провайдер',local:'Локально'})[e.Mode]]);
    timeline.sort(([a],[b])=>Date.parse(a)-Date.parse(b)).forEach(([t,v])=>el(panel,'p',date(t)+' · '+v));
  }
  $('config').onclick=()=>{
    focusPR=null;
    $('title').textContent='Параметры проекта';
    panel.replaceChildren();dialog.showModal();
    panel.scrollTop=0;
    const cfg=structuredClone(board.Config);
    function field(title,obj,key) {
      const n=el(el(panel,'label',title),'input');n.type='number';n.value=obj[key];
      n.oninput=()=>{obj[key]=Number(n.value);};
    }
    ['Внимание, ч','Долгое ожидание, ч','Просрочка, ч'].forEach((s,i)=>field(s,cfg.Hours,i));
    field('Порог нагрузки, PR',cfg,'Overload');field('Полураспад опыта, дней',cfg,'HalfLife');
    el(panel,'h3','Веса критериев');
    criteria.forEach((s,i)=>field(s,cfg.Weights,i));
    const msg=el(panel,'p');
    btn(panel,'Сохранить',async()=>{if(await request('/settings','PUT',cfg,msg))dialog.close();},'btn btn-accent');
  };
  async function request(path='',method='GET',body,target=$('notice')){
    if(busy)return false;
    busy=true;
    $('sync').disabled=true;
    try{
      const res=await fetch(root.dataset.url+path+'?days='+$('days').value,{method,headers:{'Content-Type':'application/json','X-CSRF-Token':root.dataset.csrf},body:JSON.stringify(body)});
      const data=await res.json();
      if(!res.ok)throw new Error(data.error || 'Нет доступа к проекту');
      if((!board || !board.Rows.length) && !data.Pending && data.Rows.some(r=>r.Status==='unknown'))fields.queue.value='active';
      board=data;render();return true;
    }catch(e){
      target.textContent=e.message;
      if(!board)$('update').textContent='Ошибка подключения';
      return false;
    }finally{busy=false;$('sync').disabled=!!board&&!board.Provider;}
  }
  $('sync').onclick=async()=>{
    $('notice').textContent='Синхронизация…';
    if(!await request('/sync','POST')){
      const msg=$('notice').textContent;
      await request();
      if(!board?.Warning)$('notice').textContent=msg;
    }
  };
  $('days').onchange=()=>request();
  document.getElementById('flow').addEventListener('reviewassignments',()=>request());
  $('config').disabled=true;
  if (location.hash === '#pulls') show(pullTab);
  request().then(() => { if (!current) openGraph(); });
  $('legacy').ontoggle=()=>{if($('legacy').open)request()};
})();
