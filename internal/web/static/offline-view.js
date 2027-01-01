// Данные проекта попадают только в текстовые узлы, включая подписи SVG.
function el(tag, text, cls) {
  const node = document.createElement(tag);
  if (text != null) node.textContent = text;
  if (cls) node.className = cls;
  return node;
}
const note = text => el("p", text, "note");
function button(title, action, cls = "btn btn-outline") {
  const node = el("button", title, cls);
  node.type = "button";
  node.onclick = action;
  return node;
}
function select(entries, current) {
  const node = el("select");
  for (const [value, label] of entries) node.add(new Option(label, value));
  node.value = String(current);
  if (node.selectedIndex < 0) node.selectedIndex = 0;
  return node;
}
function field(name, input) {
  const label = el("label", name, "ov-field");
  label.append(input);
  return label;
}
function svg(parent, tag, attrs, text) {
  const node = document.createElementNS("http://www.w3.org/2000/svg", tag);
  for (const [key, value] of Object.entries(attrs)) node.setAttribute(key, value);
  if (text) node.textContent = text;
  parent.append(node);
  return node;
}
function details(title, fill) {
  const node = el("details", null, "ov-row");
  node.append(el("summary", title));
  node.ontoggle = () => {
    if (!node.open) return;
    node.ontoggle = null;
    fill(node);
  };
  return node;
}
function more(parent, items, itemNode) {
  let index = 0;
  const next = button("Ещё", () => {
    next.remove();
    const end = Math.min(index + 30, items.length);
    while (index < end) parent.append(itemNode(items[index++]));
    if (index < items.length) parent.append(next);
  });
  next.onclick();
}

function overview(parent, {metrics:m, activity, leader}, snapshot) {
  const tiles = el("div", null, "ov-tiles");
  for (const [label, value] of [["Коммиты",m.commits],["Разработчики",m.people],["Файлы",m.files],
    ["Bus factor",m.bus || "—"],["Строки", '+'+m.added+' / −'+m.deleted],["Pull Requests",m.pulls]]) {
    const tile = el("div", label);
    tile.append(el("strong", value));
    tiles.append(tile);
  }
  parent.append(tiles);
  if (activity.length) {
    parent.append(el("h2", "Коммиты по дням"));
    const readout = note("Выберите столбец, чтобы увидеть дату и число коммитов.");
    const chart = svg(parent, "svg", {viewBox:"0 0 900 100", class:"ov-chart", "aria-label":"Активные дни"});
    const width = 900 / activity.length, peak = Math.max(...activity.map(a => a[1]));
    activity.forEach(([day,n], i) => {
      const height = Math.max(2, 96*n/peak);
      const bar = svg(chart,"rect",{x:i*width, y:100-height, width:Math.min(width*0.9,45), height});
      const label = day+" · "+n;
      svg(bar,"title",{},label);
      bar.onpointerenter = bar.onclick = () => { readout.textContent = label; };
    });
    parent.append(readout);
  }
  parent.append(el("h2", "Распределение знаний"),
    note("Владелец файла изменил в нём больше всего строк. Bus factor показывает, сколько владельцев охватывают больше половины файлов. Здесь учтены только изменения в выборке."));
  if (m.files) {
    parent.append(el("p", leader.name+" владеет "+leader.owned+" из "+m.files+" файлов. Файлов с единственным автором — "+m.single+"."));
    if (m.bus === 1 && m.files >= 10) parent.append(el("p",
      "Высокая концентрация знаний. Привлекайте других разработчиков к ревью и парной работе в этих модулях.", "danger-note"));
  }
  const s = snapshot.metrics?.summary;
  if (!s) return;
  const server = el("section", null, "ov-server");
  server.append(el("h2", "Последний расчёт сервера"),
    note(snapshot.from+" — "+snapshot.to+". Без локальных фильтров. Владение учитывает и более ранний вклад в активные файлы."));
  const quality = snapshot.metrics.quality;
  for (const [key,value] of [["Bus factor",s.bus_factor],["Активные файлы",s.files_tracked],
    ["Слито MR",s.mr_merged],["Закрыто задач",s.issues_closed],["Проведено ревью",s.reviews_given],
    ["Медиана до первого ревью, ч",s.first_review_median_h],["Покрытие ревью, %",s.review_coverage],
    ["Доля коммитов с тестами, %",s.test_ratio],["Принято задач за командо-неделю",s.accepted_per_team_week],
    ["Медиана приёмки, ч",s.acceptance_median_h],["Качество",quality && quality.points+" / "+quality.maximum]]) {
    if (value != null) server.append(el("p",key+" · "+value));
  }
  if (snapshot.metrics.hotspots?.length) server.append(details("Часто изменяемые файлы",panel=>{
    for (const file of snapshot.metrics.hotspots)
      panel.append(el("p",file.path+" · изменений "+file.changes+" · авторов "+file.authors));
  }));
  if (snapshot.metrics.authors?.length) server.append(details("Результаты разработчиков за весь период среза",panel=>{
    more(panel,snapshot.metrics.authors,a=>el("p",a.name+" · слито MR "+a.mr_merged+
      " · ревью "+a.reviews_given+" · закрыто задач "+a.issues_closed+" · активных дней "+a.active_days));
  }));
  for (const r of snapshot.recommendations || []) {
    const advice = el("div", null, "ov-row");
    advice.append(el("strong",r.title), note(r.advice));
    server.append(advice);
  }
  parent.append(server);
}

function graph(parent, files, name, byAuthor, byPath) {
  const scores = new Map();
  for (const file of files) for (const [id,lines] of file.authors) scores.set(id,(scores.get(id)||0)+lines);
  const ids = Array.from(scores).sort((a,b) => b[1]-a[1]).slice(0,12).map(a => a[0]);
  parent.append(note("Слева — до 12 авторов с наибольшим вкладом на странице, справа — файлы. Толщина связи отражает число изменённых строк. Выберите узел для фильтрации."));
  const tools = el("div",null,"ov-actions");
  parent.append(tools);
  const width = 660, height = Math.max(280, 46*Math.max(ids.length,files.length));
  const drawing = svg(parent, "svg", {class:"ov-graph", tabindex:0, "aria-label":"Граф разработчиков и файлов. Перемещение стрелками, масштаб клавишами плюс и минус."});
  let zoom = 1, x = 0, y = 0, drag;
  const update = () => drawing.setAttribute("viewBox",[x,y,width/zoom,height/zoom].join(" "));
  function scale(factor) {
    const before = zoom;
    zoom = Math.min(6,Math.max(1,zoom*factor));
    x += width*(1/before-1/zoom)/2;
    y += height*(1/before-1/zoom)/2;
    update();
  }
  function reset() { x = y = 0; zoom = 1; update(); }
  reset();
  tools.append(button("−",()=>scale(0.8)),button("+",()=>scale(1.25)),button("Вписать",reset));
  drawing.onkeydown = e => {
    const move = 35/zoom;
    switch(e.key) {
      case 'ArrowLeft': x -= move; break;
      case 'ArrowRight': x += move; break;
      case 'ArrowUp': y -= move; break;
      case 'ArrowDown': y += move; break;
      case '+': case '=': scale(1.25); break;
      case '-': scale(0.8); break;
      case 'Home': reset(); break;
      default:return;
    }
    e.preventDefault();
    update();
  };
  drawing.onwheel = e => { e.preventDefault(); scale(e.deltaY > 0 ? 0.8 : 1.25); };
  drawing.onpointerdown = e => {
    if (e.target.closest("g")) return;
    drawing.setPointerCapture(e.pointerId);
    drag = {x:e.clientX, y:e.clientY};
  };
  drawing.onpointermove = e => {
    if (!drag || !drawing.hasPointerCapture(e.pointerId)) return;
    const ratio = drawing.getScreenCTM().a;
    x -= (e.clientX-drag.x)/ratio;
    y -= (e.clientY-drag.y)/ratio;
    drag = {x:e.clientX,y:e.clientY};
    update();
  };
  drawing.onlostpointercapture = () => {drag = null;};
  const pos = (i,n) => height*(i+0.5)/n;
  files.forEach((file,i) => {
    for (const [id,lines] of file.authors) {
      const j = ids.indexOf(id);
      if (j < 0) continue;
      svg(drawing,"line",{x1:220, y1:pos(j,ids.length), x2:410, y2:pos(i,files.length),
        "stroke-width":1+Math.min(6,Math.log1p(lines)*0.7)});
    }
  });
  function node(left,cy,label,action) {
    const cx = left ? 220 : 410;
    const group = svg(drawing,"g",{tabindex:0,role:"button","aria-label":label,transform:"translate("+cx+" "+cy+")"});
    svg(group,"title",{},label);
    svg(group,"circle",{r:10});
    svg(group,"text",{x:left?-17:17,y:5,"text-anchor":left?"end":"start"},
      label.length > 21 ? "…"+label.slice(-20) : label);
    group.onclick = action;
    group.onkeydown = e => {
      if (e.key === "Enter" || e.key === " ") {e.preventDefault(); action();}
    };
  }
  ids.forEach((id,i) => node(true,pos(i,ids.length),name(id),()=>byAuthor(id)));
  files.forEach((file,i) => node(false,pos(i,files.length),file.path,()=>byPath(file.path)));
  for (const file of files) {
    parent.append(details(file.path+" · "+file.changes+" изм. · "+file.authors.length+" авт.", panel => {
      panel.append(button("Показать коммиты файла",()=>byPath(file.path)));
      more(panel,file.authors,([id,n])=>button(name(id)+" · "+n+" стр."+(file.owner === id ? " · владелец" : ""),()=>byAuthor(id),"ov-link"));
    }));
  }
}

function pullCard(row, people, enqueue) {
  const before = row.Assigned || [];
  const person = key => people?.[key]?.Name || key;
  return details("#"+row.iid+" · "+row.title+" · "+row.state, panel => {
    panel.append(note(row.created_at.slice(0,10)+" · "+(row.author_name || row.author_login || "Автор неизвестен")),
      el("p","Ревьюеры в срезе: "+(before.map(person).join(", ") || "нет")),
      note("Кандидаты и баллы рассчитаны сервером при синхронизации. Отложенное назначение действует только в TeamPulse, без публикации у провайдера."));
    if (!row.Active) panel.append(note("Назначения доступны для открытых PR вне черновика."));
    if (!row.Ranking?.length) panel.append(note("Нет рекомендаций для этого PR."));
    const status = el("p");
    status.setAttribute("role","status");
    panel.append(status);
    const queue = async (button, after) => {
      button.disabled = true;
      try {
        await enqueue({iid:row.iid, head:row.HeadSHA, before, after});
        status.textContent = "В очереди. Назначение ожидает подтверждения сервера.";
      } catch (err) {
        button.disabled = false;
        status.textContent = err.message;
      }
    };
    more(panel,row.Ranking || [], c => {
      const text = person(c.Key)+" · "+Math.round(c.Score)+" / 100";
      if (!row.Active || before.includes(c.Key)) return el("p",text);
      return button("Предложить "+text, e => queue(e.currentTarget,[...before,c.Key]), "ov-link");
    });
    if (row.Active) {
      // При скудной истории рейтинг может быть пустым. Права, псевдонимы
      // автора, состояние PR и исходный состав повторно проверяет сервер.
      const candidates = Object.keys(people || {}).filter(k => !before.includes(k) &&
        k.toLowerCase() !== row.author_login?.toLowerCase() && k !== "git:"+row.author_id);
      if (candidates.length) panel.append(details("Выбрать ревьюера вручную", block => {
        const input = select(candidates.map(k => [k, person(k)+" · "+k]));
        block.append(field("Кандидат",input),
          button("Добавить в очередь", e => queue(e.currentTarget,[...before,input.value])));
      }));
      for (const key of before) {
        panel.append(button("Предложить снять "+person(key), e =>
          queue(e.currentTarget,before.filter(k => k !== key)), "ov-link"));
      }
    }
    if (row.reviews?.length) panel.append(details("Участники ревью", block => more(block,row.reviews,r =>
      el("p",r.at.slice(0,10)+" · "+(r.author_name || r.author_login)+" · комментариев "+r.comments))));
    if (row.Events?.length) panel.append(details("События ревью", block => more(block,row.Events,e =>
      el("p",e.At.slice(0,10)+" · "+e.Actor+" · "+e.Kind+" "+(e.Target || "")))));
    if (row.Changes?.length) panel.append(details("Изменённые файлы", block => more(block,row.Changes,f => el("p",f.path))));
  });
}

const sections = {overview:"Обзор", people:"Команда", graph:"Граф и файлы", commits:"Коммиты", pulls:"Pull Requests"};
const chronological = [["late","Сначала новые"],["early","Сначала старые"]];
const sorting = {
  graph:[["changes","По изменениям"],["single","По числу авторов ↑"],["path","По пути"]],
  people:[["commits","По коммитам"],["owned","По владению"],["lines","По строкам"],["name","По имени"]],
  commits:[...chronological,["size","По размеру"]],
  pulls:chronological,
};

export function render(root, snapshot, {enqueue, filters = {}, saveFilters}) {
  const {project, from, to} = snapshot;
  const authors = snapshot.authors || [], teams = snapshot.teams || [];
  const rows = snapshot.pulls?.Rows || [], commits = snapshot.commits || [];
  const names = new Map(authors.map(a => [a.id,a.name]));
  const name = id => names.get(id) || "Автор "+id;
  const worker = new Worker("/static/offline-worker.js");
  const view = el("section",null,"ov");
  root.replaceChildren(view);
  const controls = el("div",null,"ov-controls"), nav = el("nav",null,"ov-actions");
  nav.setAttribute("aria-label","Разделы локального проекта");
  const body = el("div",null,"ov-body"), info = el("div",null,"ov-actions");
  const status = note("Расчёт…");
  status.setAttribute("role","status");
  const subtitle = [project.repository,project.branch,from+" — "+to+" · UTC"].filter(Boolean);
  view.append(el("h1",project.name),note(subtitle.join(" · ")),nav,controls,info,status,body);
  const date = (value, fallback) => {
    const input = el("input");
    input.type = "date";
    input.min = from; input.max = to;
    input.value = value >= from && value <= to ? value : fallback;
    return input;
  };
  const since = date(filters.startBound ? from : filters.from,from);
  const until = date(filters.endBound ? to : filters.to,to);
  const author = select([[0,"Все авторы"],...authors.map(a=>[a.id,name(a.id)])],filters.author);
  const team = select([[0,"Все команды"],...teams.map(t=>[t.id,t.name])],filters.team);
  const search = el("input");
  search.type = "search";
  search.placeholder = "Автор, файл, SHA, PR";
  search.value = filters.query || "";
  search.maxLength = 200;
  let tab = Object.hasOwn(sections,filters.tab) ? filters.tab : "overview";
  let path = filters.path || "", sort, offset = 0, timer, id = 0;
  const current = () => ({from:since.value,to:until.value,author:+author.value,team:+team.value,query:search.value,path});
  const download = button("Отчёт JSON", () => worker.postMessage({filters:current(),report:true}));
  const buttons = new Map();
  for (const [key,title] of Object.entries(sections)) {
    const btn = button(title,()=>section(key),"ov-tab");
    buttons.set(key,btn);
    nav.append(btn);
  }
  nav.append(download);
  function request(source) {
    clearTimeout(timer);
    const values = current();
    if (!values.from || !values.to || !since.validity.valid || !until.validity.valid || values.from > values.to) {
      id++;
      body.replaceChildren();
      status.textContent = "Укажите даты в пределах сохранённого периода, от ранней к поздней.";
      download.disabled = true;
      return;
    }
    download.disabled = false;
    const order = sort?.value;
    worker.postMessage({id:++id,filters:values,tab,offset,sort:order,source});
    if (!source) Promise.resolve(saveFilters({...values,tab,sort:order,startBound:values.from===from,endBound:values.to===to})).catch(() => {
      status.textContent = "Не удалось сохранить фильтры на устройстве.";
    });
  }
  function apply() { offset = 0; request(); }
  function section(next, source) {
    tab = next;
    offset = 0;
    for (const [key,btn] of buttons) btn.setAttribute("aria-pressed",String(tab === key));
    info.replaceChildren();
    sort = null;
    if (sorting[tab]) {
      sort = select(sorting[tab],source ? filters.sort : null);
      sort.onchange = apply;
      info.append(field("Сортировка",sort));
    }
    if (path) info.append(button(path+" ×",()=>{path = ""; section(tab);}));
    request(source);
  }
  const byAuthor = id => {author.value = id; section("graph");};
  const byPath = file => {path = file; search.value = ""; section("commits");};
  function reset() {
    since.value = from; until.value = to; author.value = team.value = "0";
    search.value = path = "";
    section(tab);
  }
  controls.append(field("С",since),field("По",until),field("Команда",team),field("Разработчик",author),
    field("Поиск",search),button("Сбросить",reset));
  for (const input of [since,until,author,team]) input.onchange = apply;
  search.oninput = () => {clearTimeout(timer); timer = setTimeout(apply,200);};
  worker.onerror = () => {
    status.textContent = "Расчёт прерван. Перезапустите приложение или скачайте более короткую историю.";
    download.disabled = true;
  };
  worker.onmessage = ({data}) => {
    if (data.report) {
      const link = el("a");
      link.href = URL.createObjectURL(data.report);
      link.download = "teampulse-"+project.id+".json";
      link.click();
      setTimeout(()=>URL.revokeObjectURL(link.href),30000);
      return;
    }
    if (data.id !== id) return;
    body.replaceChildren();
    const {items,total,limit} = data;
    status.textContent = "По выборке · обычные коммиты без ботов и слияний. Поиск совпадений в коммитах и PR выполняется отдельно.";
    if (tab === "overview") return overview(body,data,snapshot);
    if (tab === "pulls" && since.value === from) status.textContent += " Включены открытые PR, созданные до начала истории.";
    if (!total) return body.append(note("Нет записей. Измените период или сбросьте фильтры."));
    const pager = el("div",null,"ov-actions");
    function turn(n) { offset += n; request(); }
    if (offset) pager.append(button("Назад",()=>turn(-limit)));
    pager.append(note((offset+1)+"–"+(offset+items.length)+" из "+total));
    if (offset+limit < total) pager.append(button("Вперёд",()=>turn(limit)));
    body.append(pager);
    if (tab === "graph") graph(body,items,name,byAuthor,byPath);
    if (tab === "people") for (const p of items) {
      const line = el("div",null,"ov-row");
      line.append(button(name(p.id),()=>byAuthor(p.id),"ov-link"),
        note("Коммиты · "+p.commits+"   /   Изменённые строки · "+p.lines+"   /   Владеет файлами · "+p.owned));
      body.append(line);
    }
    if (tab === "pulls") for (const i of items) body.append(pullCard(rows[i],snapshot.pulls.People,enqueue));
    if (tab === "commits") for (const {index} of items) {
      const c = commits[index];
      body.append(details(c.date.slice(0,10)+" · "+name(c.author)+" · "+c.subject,panel => {
        panel.append(note(c.hash+" · "+new Date(c.date).toLocaleString("ru-RU")));
        more(panel,c.files || [],f=>button(f.path+"   +"+f.added+" −"+f.deleted,()=>byPath(f.path),"ov-link"));
      }));
    }
  };
  section(tab,{project,from,commits,authors,teams,rows:rows.map(r => ({
    iid:r.iid,title:r.title,state:r.state,created_at:r.created_at,author_id:r.author_id,
    author_name:r.author_name,author_login:r.author_login,Assigned:r.Assigned,Changes:r.Changes?.map(f=>({path:f.path}))
  }))});
  return () => {clearTimeout(timer); worker.terminate(); view.remove();};
}
