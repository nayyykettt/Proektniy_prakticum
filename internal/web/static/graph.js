(() => {
  const root = document.querySelector('.graph');
  if (!root) return;
  const form = root.querySelector('form'), fields = form.elements;
  const canvas = root.querySelector('canvas'), ctx = canvas.getContext('2d');
  const panel = root.querySelector('aside'), status = root.querySelector('.graph-status');
  const [minus, reset, plus] = root.querySelectorAll('.graph-zoom button');
  const name = a => a?.name || a?.login || a?.email || (a?.id ? '#' + a.id : 'Неизвестный разработчик');
  const basename = f => f.path.split('/').pop();
  const plural = new Intl.PluralRules('ru');
  const filesCount = n => n + ' ' + ({one: 'файл', few: 'файла', many: 'файлов'})[plural.select(n)];
  let offset = 0;
  let graph, authors, simulation, controller, debounce;
  let nodes = [], links = [], selected, hover, drag;
  let w, h, panX = 0, panY = 0, scale = 1;

  const grouping = root.querySelector('#grouping');
  let folders = [];

  function folderName(path) {
    const end = grouping.value === 'top' ? path.indexOf('/') : path.lastIndexOf('/');
    return end < 0 ? 'Корень проекта' : path.slice(0, end + 1);
  }

  // Резервируем каждой ветке сектор, а её файлы раскладываем веером.
  function layoutBranches() {
    const width = f => Math.sqrt(f.files.length);
    const total = folders.reduce((sum, f) => sum + width(f), 0);
    const radius = Math.max(115, total * 19);
    let angle = -Math.PI / 2;
    let outer = 0;
    for (const f of folders) {
      const sector = 2 * Math.PI * width(f) / total;
      const axis = angle + sector / 2;
      angle += sector;
      f.x = f.homeX = radius * Math.cos(axis);
      f.y = f.homeY = radius * Math.sin(axis);
      const columns = Math.ceil(1.7 * width(f));
      f.files.forEach((n, i) => {
        const row = Math.floor(i / columns);
        const count = Math.min(columns, f.files.length - row * columns);
        const spread = Math.min(1.2 * Math.PI, sector * .86 * (radius + 95) / 95);
        const direction = axis + spread * ((i % columns + .5) / count - .5);
        const distance = 95 + 53 * row;
        n.dx = distance * Math.cos(direction);
        n.dy = distance * Math.sin(direction);
        n.x = f.x + n.dx;
        n.y = f.y + n.dy;
        outer = Math.max(outer, Math.hypot(n.x, n.y));
      });
    }
    return outer + 85;
  }

  function attractBranches(alpha) {
    const center = nodes[0];
    for (const f of folders) {
      f.vx += (center.fx + f.homeX - f.x) * alpha * .65;
      f.vy += (center.fy + f.homeY - f.y) * alpha * .65;
      for (const n of f.files) {
        n.vx += (f.x + n.dx - n.x) * alpha * .55;
        n.vy += (f.y + n.dy - n.y) * alpha * .55;
      }
    }
  }

  let folderLabels = [];
  function draw() {
    if (!(w > 0 && h > 0)) return;
    folderLabels = drawTeamPulseGraph(ctx, {w, h, panX, panY, scale, nodes, links, folders, hover, selected});
    reset.textContent = Math.round(scale * 100) + '%';
  }
  new MutationObserver(draw).observe(document.documentElement, {attributes:true, attributeFilter:['data-theme']});

  function fit(items = nodes) {
    if (!(w > 0 && h > 0) || !items.length) return draw();
    let left = Infinity, top = Infinity, right = -Infinity, bottom = -Infinity;
    for (const n of items) {
      left = Math.min(left, n.x - n.r);
      right = Math.max(right, n.x + n.r);
      top = Math.min(top, n.y - n.r);
      bottom = Math.max(bottom, n.y + n.r);
    }
    // A wider, taller canvas gets a larger uniform fit (not a horizontal
    // stretch). The same scale drives positions, node radii, edges and hits.
    const fitLimit = window.innerWidth >= 1800
      ? Math.max(1.35, Math.min(3.5, w / 600, h / 330)) : 1.35;
    scale = Math.max(.08, Math.min(fitLimit, Math.max(40,w - 104) / Math.max(1,right - left), Math.max(40,h - 116) / Math.max(1,bottom - top)));
    panX = -(left + right) * scale / 2;
    panY = -(top + bottom) * scale / 2 - 8;
    draw();
  }

  new ResizeObserver(() => {
    w = canvas.clientWidth;
    h = canvas.clientHeight;
    const ratio = Math.min(devicePixelRatio, 2);
    canvas.width = w * ratio;
    canvas.height = h * ratio;
    ctx.setTransform(ratio, 0, 0, ratio, 0, 0);
    if (selected?.files) fit([selected, ...selected.files]);
    else fit();
  }).observe(canvas);

  // Сначала раскладываем узлы без отрисовки промежуточных кадров.
  function startSimulation(layout, ticks, reducedTicks) {
    simulation = layout.on('tick', draw);
    simulation.tick(ticks);
    if (matchMedia('(prefers-reduced-motion: reduce)').matches) simulation.stop().tick(reducedTicks);
    fit();
  }

  // У PR собственная вершина. Роли участников и история изменений — разные связи.
  function buildPull() {
    const center = {pr: graph.pr, center: true, label: 'PR #' + graph.pr.iid, colorToken:'accent', r: 19, fx: 0, fy: 0};
    nodes.push(center);
    const people = new Map();
    function authorNode(a) {
      if (!a || !a.id) return null;
      if (people.has(a.id)) return people.get(a.id);
      const n = {author:a, label:name(a), colorToken:'peer', r:a.role==='author'?12:9};
      people.set(a.id,n); nodes.push(n);
      if (a.role === 'author' || a.role === 'assigned' || a.role === 'candidate') {
        links.push({source:center,target:n,weight:1,kind:a.role === 'candidate' ? 'recommendation' : a.role});
      }
      return n;
    }
    for (const a of authors.values()) if (a.featured) authorNode(a);
    for (const f of graph.files) {
      const n = {file:f,label:basename(f),colorToken:'file',r:Math.min(10,5+1.35*Math.log1p(f.commits))};
      nodes.push(n);
      links.push({source:center,target:n,weight:1,kind:'change'});
      for (const e of f.edges) {
        const source=authorNode(authors.get(e.author));
        if (source && Number.isFinite(e.commits) && e.commits > 0) {
          links.push({source,target:n,weight:e.commits,kind:'history'});
        }
      }
    }
    status.textContent = graph.files.length ? '' : 'Список изменённых файлов пока не загружен.';
    const radius = Math.min(300,Math.max(90,23*Math.sqrt(nodes.length)));
    // Одинаковая начальная раскладка при повторном выборе PR.
    nodes.slice(1).forEach((n,i) => {
      const a=(i+1)*Math.PI*(3-Math.sqrt(5));
      const d=radius*(.62+ .55*Math.sqrt((i+1)/Math.max(1,nodes.length-1)));
      n.x=d*Math.cos(a); n.y=d*Math.sin(a);
    });
    const layout = GraphForce.forceSimulation(nodes)
      .force('links', GraphForce.forceLink(links)
        .distance(l=>l.kind==='history'?60:l.kind==='change'?radius*.76:radius)
        .strength(l=>l.kind==='history'?.16:l.kind==='recommendation'?.12:.34))
      .force('repel', GraphForce.forceManyBody().strength(nodes.length>45?-90:-125))
      .force('space', GraphForce.forceCollide(n=>n.r+11))
      .force('ring', GraphForce.forceRadial(n=>n.file?radius*.85:radius,.0).strength(n=>n.center?0:.045));
    startSimulation(layout, 85, 140);
  }

  function build() {
    if (graph.pull) return buildPull();
    const center = graph.paths ? {name: root.dataset.name} : authors.get(graph.focus);
    if (!center || !graph.files.length) {
      status.textContent = graph.paths ? 'Файлы не найдены. Измените поиск.' : !authors.size ? 'Синхронизируйте проект, чтобы увидеть историю.' :
        !center.files ? 'За период нет изменений. Выберите другие даты или автора.' :
        'Нет подходящих файлов. Измените поиск или фильтр.';
      return;
    }
    status.textContent = '';
    const grouped = grouping.value !== 'off';
    const limit = graph.paths ? Infinity : Number(fields.limit.value);
    const people = new Map();
    const groups = new Map();
    function addAuthor(a) {
      const main = a === center;
      const node = {author: a, label: name(a), center: main, r: graph.paths ? 15 : 10, colorToken: graph.paths ? 'accent' : 'peer'};
      if (main) node.fx = node.fy = 0;
      people.set(a.id, node);
      nodes.push(node);
    }
    addAuthor(center);
    for (const file of graph.files) {
      const label = grouped ? folderName(file.path) : null;
      let folder = groups.get(label);
      // Учитываем и папки в лимите. Не создаём пустых веток и изолированных авторов.
      if (nodes.length + (grouped && !folder ? 2 : 1) > limit) break;
      if (grouped && !folder) {
        folder = {label, files: [], colorToken:'folder', r: 14};
        groups.set(label, folder);
        folders.push(folder);
        nodes.push(folder);
      }
      const node = {file, folder, label: basename(file), colorToken: 'file', r: Math.min(11, 6 + 1.4 * Math.log1p(file.commits))};
      nodes.push(node);
      if (folder) folder.files.push(node);
      if (graph.paths) {
        links.push({source: folder || nodes[0], target: node, weight: 1});
        continue;
      }
      for (const e of file.edges) {
        const a = authors.get(e.author);
        if (!a) continue;
        if (!people.has(a.id) && a.visible && nodes.length < limit) addAuthor(a);
        const source = people.get(e.author);
        if (!source) continue;
        links.push({source: source.center && folder ? folder : source, target: node, weight: e.commits});
      }
    }
    for (const folder of folders) {
      links.push({source: nodes[0], target: folder, weight: folder.files.length});
    }
    const radius = Math.max(105, 34 * Math.sqrt(nodes.length));
    const d3 = GraphForce;
    const outer = grouped ? layoutBranches() : radius * 1.65;
    const layout = d3.forceSimulation(nodes)
      .force('links', d3.forceLink(links).distance(link => {
        if (!grouped) return radius;
        if (link.target.files) return Math.hypot(link.target.homeX, link.target.homeY);
        if (link.source.files) return Math.hypot(link.target.dx, link.target.dy);
        return 110;
      }).strength(link => !grouped ? .18 : link.source.files || link.target.files ? .12 : .02 / link.target.file.edges.length))
      .force('repel', d3.forceManyBody().strength(grouped ? -30 : -180))
      .force('space', d3.forceCollide(n => n.r + 13))
      .force('ring', d3.forceRadial(n => n.file ? radius : outer).strength(n => grouped && !n.author ? 0 : .2))
      .force('folders', grouped ? attractBranches : null);
    startSimulation(layout, 65, 160);
  }

  function add(tag, text, action) {
    const el = document.createElement(tag);
    el.textContent = text;
    if (action) { el.className = 'graph-row'; el.onclick = action; }
    panel.append(el);
    return el;
  }

  function person(a, detail) {
    const row = add('button', name(a), () => choose(nodes.find(n => n.author === a) || {author: a}));
    row.title = a.email || name(a);
    const value = document.createElement('span');
    value.textContent = detail;
    row.append(value);
  }

  let previewRequest;
  async function showPreview(file) {
    const request = previewRequest = new AbortController();
    const box = add('div', 'Загружаем файл…');
    box.className = 'graph-preview';
    try {
      const params = new URLSearchParams({sha: file.last_sha, path: file.last_path || file.path});
      const response = await fetch(root.dataset.endpoint + (graph.paths ? '/tree?' : '/file?') + params, {signal: request.signal});
      if (!response.ok) throw new Error();
      const data = await response.json();
      if (request.signal.aborted) return;
      box.replaceChildren();
      function element(tag, text, parent = box) {
        const el = document.createElement(tag);
        el.textContent = text;
        parent.append(el);
        return el;
      }
      if (data.message) element('p', data.message).className = 'graph-message';
      if (data.previous_path) element('p', 'Прежний путь · ' + data.previous_path);
      const notes = {
        binary: 'Двоичный файл или текст в кодировке, отличной от UTF-8.',
        deleted: 'В этом коммите файл удалён.',
        unavailable: 'Версия недоступна. Проверьте синхронизацию проекта.',
        truncated: 'Показаны первые 256 КиБ файла.'
      };
      if (notes[data.status]) element('p', notes[data.status]);
      const hasText = data.status === 'ok' || data.status === 'truncated';
      if (!hasText && !data.changes) return;
      const toolbar = element('div', '');
      toolbar.className = 'graph-preview-tools';
      const code = element('pre', '');
      code.tabIndex = 0;
      const views = new Map();
      function view(label, text) {
        const button = element('button', label, toolbar);
        views.set(button, text);
        button.onclick = () => {
          for (const b of views.keys()) b.setAttribute('aria-pressed', String(b === button));
          code.textContent = text;
          code.scrollTop = code.scrollLeft = 0;
          code.setAttribute('aria-label', label);
        };
      }
      if (hasText) view('Файл', data.content || 'Файл пуст');
      if (data.changes) view('Изменения', data.changes);
      views.keys().next().value.click();
      const expand = element('button', 'Развернуть', toolbar);
      expand.onclick = () => {
        const dialog = element('dialog', '');
        dialog.className = 'graph-reader';
        const close = element('button', 'Закрыть', dialog);
        close.className = 'btn btn-outline';
        close.onclick = () => dialog.close();
        element('h2', file.last_path || file.path, dialog);
        element('p', (graph.paths ? root.dataset.name : name(authors.get(file.last_author))) + ' · ' + file.last_sha.slice(0, 8), dialog);
        dialog.append(code.cloneNode(true));
        dialog.onclose = () => dialog.remove();
        dialog.showModal();
      };
    } catch {
      if (!request.signal.aborted) box.textContent = 'Не удалось загрузить файл. Выберите его повторно.';
    }
  }

  function choose(node) {
    previewRequest?.abort();
    if (node?.files) return openFolder(node);
    if ((graph.paths || graph.pull) && node?.center) node = null;
    selected = nodes.includes(node) ? node : null;
    hover = null;
    draw();
    panel.replaceChildren();
    panel.scrollTop = 0;
    if (node) add('button', '← К обзору', () => choose(null));
    if (graph.pull) return showPullDetails(node);
    if (node?.file) return showFileDetails(node.file);
    if (node?.author) showAuthorDetails(node.author);
    else if (graph.paths) showRepository();
    else if (authors.has(graph.focus)) showHistory();
    else return;
    showFileList(node?.author);
  }

  function showPullDetails(node) {
    if (node?.file) {
      const f=node.file;
      const title=add('h2',f.path); title.classList.add('review-detail-context');
      if (Number.isFinite(f.additions) && Number.isFinite(f.deletions) && f.additions>=0 && f.deletions>=0) {
        add('p','Изменения PR: +' + f.additions + ' / −' + f.deletions + ' строк');
      }
      if (f.excluded) add('p','Файл исключён из расчёта соответствия ревьюеров.');
      if (f.previousPath) add('p','Предыдущий путь: ' + f.previousPath);
      add('h3','История файла до открытия PR');
      for (const e of f.edges) if (authors.has(e.author)) person(authors.get(e.author),e.commits+' комм.');
      if (!f.edges.length) add('p','Нет зарегистрированной истории файла до открытия PR.');
    } else if (node?.author) {
      const h=add('h2',name(node.author)); h.classList.add('review-detail-context');
      add('p',node.author.detail || 'Разработчик');
      const related=nodes.filter(n=>n.file && n.file.edges.some(e=>e.author===node.author.id));
      if(related.length){
        add('h3','Известные изменения файлов до открытия PR');
        for(const n of related) add('button',n.file.path,()=>choose(n));
      } else add('p','Прямые изменения файлов в доступной предыстории не зафиксированы.');
    }
    return graph.summary(panel,
      path => {const file=nodes.find(n=>n.file?.path===path);if(file) choose(file);},
      key => {const person=nodes.find(n=>n.author?.id===key);if(person) choose(person);},
      node);
  }

  function showFileDetails(f) {
    add('h2', basename(f));
    add('p', f.path);
    if (graph.paths) return showPreview(f);
    add('h3', 'Последнее изменение за период');
    person(authors.get(f.last_author), f.last_sha.slice(0, 8));
    add('p', new Date(f.last).toLocaleString('ru-RU', {timeZone:'UTC'}) + ' UTC');
    showPreview(f);
    const plus = f.edges.reduce((sum, e) => sum + e.added, 0);
    const minus = f.edges.reduce((sum, e) => sum + e.deleted, 0);
    if (!f.edges.some(e => e.partial)) add('p', 'Всего строк +' + plus + ' / −' + minus);
    add('h3', 'Коммиты по авторам · ' + f.commits);
    for (const e of f.edges) {
      person(authors.get(e.author), e.commits);
      add('p', e.partial && !e.added && !e.deleted ? 'Нет статистики строк' :
        '+' + e.added + ' / −' + e.deleted + ' строк' + (e.partial ? ' (частичные данные)' : ''));
    }
  }

  function showAuthorDetails(a) {
    add('h2', name(a));
    if (a.email) add('p', a.email);
    add('p', 'Файлов ' + a.files + ' · Общих ' + (a.id === graph.focus ? graph.shared : a.shared));
    add('p', 'Коммитов за период ' + a.commits);
    if (a.id !== graph.focus) {
      add('button', 'В центр графа', () => {
        fields.author.value = a.id;
        fields.q.value = '';
        fields.mode.value = 'all';
        load();
      }).className = 'btn btn-accent';
    }
  }

  function showRepository() {
    add('h2', root.dataset.name);
    if (root.dataset.prFallback) add('p', root.dataset.prFallback).classList.add('review-data-warning');
    add('p', 'Коммит ' + graph.sha.slice(0, 8) + ' · ' + filesCount(graph.matches));
    const step = Number(fields.limit.value);
    if (offset) add('button', '← Предыдущая страница', () => load(offset - step));
    if (offset + step < graph.matches) add('button', 'Следующая страница →', () => load(offset + step));
  }

  function showHistory() {
    const a = authors.get(graph.focus);
    add('h2', name(a));
    add('p', 'Файлов ' + a.files + ' · Общих ' + graph.shared + ' · Коммитов ' + a.commits);
    const displayed = nodes.filter(n => n.file);
    const shownAuthors = new Set(nodes.filter(n => n.author).map(n => n.author.id));
    if (graph.matches > displayed.length || displayed.some(n => n.file.edges.some(e => !shownAuthors.has(e.author)))) {
      add('p', 'Показано узлов ' + nodes.length + '. Часть связей скрыта лимитом. В карточках учтены все авторы.');
    }
    add('h3', 'Общие файлы с коллегами');
    if (!graph.shared) add('p', 'Общих файлов нет');
    for (const peer of graph.authors) {
      if (peer.shared) person(peer, filesCount(peer.shared));
    }
  }

  function showFileList(author) {
    const files = nodes.filter(n => n.file && (!author || n.file.edges.some(e => e.author === author.id)));
    add('h3', 'Файлы на графе · ' + (offset && files.length ? (offset + 1) + '–' : '') + (offset + files.length) + (author ? '' : ' из ' + graph.matches));
    if (!folders.length) {
      for (const n of files) add('button', n.file.path, () => choose(n));
    } else {
      const shown = new Set(files);
      for (const folder of folders) {
        const members = folder.files.filter(n => shown.has(n));
        if (!members.length) continue;
        add('button', folder.label + ' · ' + members.length, () => openFolder(folder)).classList.add('graph-folder');
        for (const n of members) {
          const path = n.file.path;
          const label = path.includes('/') ? path.slice(folder.label.length) : path;
          add('button', label, () => choose(n)).classList.add('graph-child');
        }
      }
    }
  }

  function openFolder(folder) {
    previewRequest?.abort();
    selected = folder;
    hover = null;
    fit([folder, ...folder.files]);
    panel.replaceChildren();
    add('button', '← Весь граф', () => { choose(null); fit(); });
    add('h2', folder.label);
    add('p', 'На графе ' + filesCount(folder.files.length));
    for (const n of folder.files) add('button', n.file.path, () => choose(n));
    panel.scrollTop = 0;
  }

  function zoom(factor, x = 0, y = 0) {
    const next = Math.min(6, Math.max(.08, scale * factor));
    panX = x - (x - panX) * next / scale;
    panY = y - (y - panY) * next / scale;
    scale = next;
    draw();
  }
  minus.onclick = () => zoom(1 / 1.25);
  plus.onclick = () => zoom(1.25);
  reset.onclick = () => fit();
  canvas.onwheel = e => {
    e.preventDefault();
    zoom(Math.exp(-Math.sign(e.deltaY) * .14), e.offsetX - w / 2, e.offsetY - h / 2);
  };
  function folderAt(e) {
    return folderLabels.find(({x, y, half}) => Math.abs(e.offsetX - x) <= half &&
      Math.abs(e.offsetY - y + 5) <= 10)?.folder;
  }
  function hit(e) {
    const x = e.offsetX - w / 2 - panX, y = e.offsetY - h / 2 - panY;
    return nodes.findLast(n => Math.hypot(n.x * scale - x, n.y * scale - y) <= Math.max(7, n.r * scale + 3));
  }
  canvas.onpointerdown = e => {
    if (drag || e.button !== 0) return;
    canvas.setPointerCapture(e.pointerId);
    drag = {id: e.pointerId, node: hit(e) || folderAt(e), x: e.offsetX, y: e.offsetY, px: panX, py: panY};
  };
  canvas.onpointermove = e => {
    if (!drag) {
      hover = hit(e) || folderAt(e);
      canvas.toggleAttribute('data-hit', !!hover);
      return draw();
    }
    if (drag.id !== e.pointerId) return;
    const dx = e.offsetX - drag.x, dy = e.offsetY - drag.y;
    if (!drag.moved && Math.hypot(dx, dy) < 4) return;
    drag.moved = true;
    const n = drag.node;
    if (n) {
      n.fx = (e.offsetX - w / 2 - panX) / scale;
      n.fy = (e.offsetY - h / 2 - panY) / scale;
      if (n.center) simulation?.force('ring')?.x(n.fx).y(n.fy);
      simulation?.alpha(.32).restart();
    } else {
      panX = drag.px + dx;
      panY = drag.py + dy;
      draw();
    }
  };
  canvas.onpointerup = canvas.onpointercancel = e => {
    if (drag?.id !== e.pointerId) return;
    if (!drag.moved && e.type === 'pointerup') {
      choose(drag.node);
    }
    if (drag.moved && drag.node && !drag.node.center) {
      drag.node.fx = drag.node.fy = null;
      simulation?.alpha(.32).restart();
    }
    drag = null;
  };
  canvas.onpointerleave = () => { hover = null; draw(); };

  function clearLayout() {
    previewRequest?.abort();
    simulation?.stop();
    selected = hover = drag = null;
    nodes = [];
    links = [];
    folders = [];
    folderLabels = [];
  }
  grouping.onchange = () => {
    if (!graph || graph.pull || !nodes.length) return;
    clearLayout();
    build();
    choose(null);
  };

  function resetGraph() {
    clearTimeout(debounce);
    controller?.abort();
    clearLayout();
    panel.replaceChildren();
    status.textContent = '';
  }

  async function load(start = 0) {
    offset = typeof start === 'number' ? start : 0;
    const tree = fields.view.value === 'tree';
    root.classList.toggle('tree-view', tree);
    fields.from.disabled = fields.to.disabled = tree;
    root.querySelector('#graph-limit').textContent = tree ? 'Файлов на странице' : 'Лимит узлов';
    fields.q.placeholder = tree ? 'Поиск по пути' : 'Поиск по пути или автору';
    fields.q.setAttribute('aria-label', fields.q.placeholder);
    resetGraph();
    const request = new AbortController();
    controller = request;
    draw();
    status.textContent = tree ? 'Загружаем структуру…' : 'Загружаем историю…';
    try {
      const params = tree ? new URLSearchParams({q: fields.q.value, limit: fields.limit.value, offset}) :
        new URLSearchParams(new FormData(form));
      const response = await fetch(root.dataset.endpoint + (tree ? '/tree?' : '?') + params, {signal: request.signal});
      const data = await response.json();
      if (request.signal.aborted) return;
      if (tree && response.status === 404) throw new Error('Сначала синхронизируйте репозиторий.');
      if (!response.ok) throw new Error(data.error || 'Проверьте выбранный период.');
      graph = data;
      if (tree) {
        graph.files = graph.paths.map(path => ({path, last_sha: graph.sha, commits: 1}));
      } else {
        authors = new Map(graph.authors.map(a => [a.id, a]));
        const options = [...graph.authors].sort((a,b) => name(a).localeCompare(name(b)))
          .map(a => new Option(name(a) + (a.email ? ' · ' + a.email : ''), a.id));
        fields.author.replaceChildren(...options);
        fields.author.value = graph.focus;
      }
      build();
      choose(null);
    } catch (error) {
      if (request.signal.aborted) return;
      status.textContent = 'Не удалось построить граф. ' + error.message;
      add('button', 'Повторить', load).className = 'btn btn-outline';
    }
  }
  form.onsubmit = e => { e.preventDefault(); load(); };
  form.onchange = e => {
    if (['author','limit','mode'].includes(e.target.name)) load();
  };
  fields.q.oninput = () => { clearTimeout(debounce); debounce = setTimeout(load, 300); };
  root.addEventListener('pullgraph', ({detail}) => {
    root.classList.toggle('analyzing', !!detail);
    root.classList.toggle('pr-view', !!detail);
    fields.q.value = '';
    if (!detail) return load();
    root.classList.remove('tree-view');
    resetGraph();
    graph = detail;
    authors = detail.authors;
    offset = 0;
    build();
    choose(null);
  });
})();
