(() => {
  const root = document.querySelector('.graph');
  const form = root.querySelector('form'), fields = form.elements;
  const canvas = root.querySelector('canvas'), ctx = canvas.getContext('2d');
  const panel = root.querySelector('aside'), status = root.querySelector('.graph-status');
  const [minus, reset, plus] = root.querySelectorAll('.graph-zoom button');
  const styles = getComputedStyle(root);
  const color = key => styles.getPropertyValue('--' + key).trim();
  const blue = color('accent'), green = color('peer'), grey = color('file');
  const name = a => a.name || a.login || a.email || '#' + a.id;
  const basename = f => f.path.split('/').pop();
  const plural = new Intl.PluralRules('ru');
  const filesCount = n => n + ' ' + ({one: 'файл', few: 'файла', many: 'файлов'})[plural.select(n)];
  let graph, authors, simulation, controller, debounce;
  let nodes = [], links = [], selected, hover, drag;
  let w, h, panX = 0, panY = 0, scale = 1;

  const grouping = root.querySelector('#grouping');
  let folders = [];

  // Папки задают области раскладки, не участвуя в подсчёте связей.
  function packFolders(d3) {
    const groups = new Map();
    for (const n of nodes) {
      if (!n.file) continue;
      const path = n.file.path;
      const end = grouping.value === 'top' ? path.indexOf('/') : path.lastIndexOf('/');
      const label = end < 0 ? 'Корень проекта' : path.slice(0, end + 1);
      if (!groups.has(label)) groups.set(label, {label, files: []});
      groups.get(label).files.push(n);
    }
    folders = [...groups.values()].sort((a, b) => b.files.length - a.files.length || a.label.localeCompare(b.label));
    for (const folder of folders) {
      folder.r = 26 * Math.sqrt(folder.files.length) + 18;
    }
    // Отдельная короткая симуляция резервирует место для каждой папки и центра.
    const center = {fx: 0, fy: 0, r: 54};
    d3.forceSimulation([center, ...folders]).stop()
      .force('inward', d3.forceRadial(0).strength(.12))
      .force('padding', d3.forceCollide(f => f.r + 15).iterations(3))
      .tick(120);
    for (const folder of folders) {
      folder.offsetX = folder.x;
      folder.offsetY = folder.y;
      folder.files.forEach((n, i) => {
        const angle = i * Math.PI * (3 - Math.sqrt(5));
        const radius = 26 * Math.sqrt(i);
        n.homeX = folder.x + radius * Math.cos(angle);
        n.homeY = folder.y + radius * Math.sin(angle);
        n.x = n.homeX;
        n.y = n.homeY;
      });
    }
  }

  function attractFiles(alpha) {
    const center = nodes[0];
    for (const folder of folders) {
      for (const n of folder.files) {
        n.vx += (center.fx + n.homeX - n.x) * alpha * .65;
        n.vy += (center.fy + n.homeY - n.y) * alpha * .65;
      }
    }
  }

  // На плотном графе суммарная сила связей может вытянуть файл за границы папки.
  function constrainFolders() {
    for (const folder of folders) {
      folder.x = nodes[0].fx + folder.offsetX;
      folder.y = nodes[0].fy + folder.offsetY;
      for (const n of folder.files) {
        if (n.fx != null) continue;
        const dx = n.x - folder.x, dy = n.y - folder.y;
        const distance = Math.hypot(dx, dy);
        const limit = folder.r - n.r - 3;
        if (distance > limit) {
          n.x = folder.x + dx * limit / distance;
          n.y = folder.y + dy * limit / distance;
        }
      }
    }
  }

  function draw() {
    ctx.clearRect(0, 0, w, h);
    const focus = hover || selected;
    const visible = new Set([focus]);
    const x = n => w / 2 + panX + n.x * scale;
    const y = n => h / 2 + panY + n.y * scale;
    for (const folder of folders) {
      ctx.beginPath();
      ctx.ellipse(x(folder), y(folder), folder.r * scale, folder.r * scale, 0, 0, 2 * Math.PI);
      ctx.fillStyle = '#1DAFF70D';
      ctx.strokeStyle = '#1DAFF740';
      ctx.lineWidth = 1;
      ctx.fill();
      ctx.stroke();
    }
    for (const {source, target, weight} of links) {
      const lit = focus === source || focus === target;
      if (lit) { visible.add(source); visible.add(target); }
      ctx.globalAlpha = lit ? .8 : focus ? .06 : .34;
      ctx.strokeStyle = lit ? source.color : '#8695a3';
      ctx.lineWidth = (.55 + Math.log1p(weight) * .85) * Math.min(scale, 1.5);
      ctx.beginPath();
      ctx.moveTo(x(source), y(source));
      ctx.lineTo(x(target), y(target));
      ctx.stroke();
    }
    const labels = [];
    for (const n of nodes) {
      const r = n.r * scale;
      ctx.globalAlpha = !focus || visible.has(n) ? 1 : .16;
      ctx.fillStyle = n.color;
      ctx.beginPath();
      ctx.arc(x(n), y(n), r, 0, 2 * Math.PI);
      ctx.fill();
      if (n === selected || n === hover) {
        ctx.beginPath();
        ctx.arc(x(n), y(n), r + 4, 0, 2 * Math.PI);
        ctx.strokeStyle = n.color;
        ctx.lineWidth = 1.6;
        ctx.stroke();
      }
    }
    // При отдалении оставляем названия папок вместо подписей отдельных файлов.
    ctx.globalAlpha = 1;
    ctx.textAlign = 'center';
    ctx.lineWidth = 4;
    ctx.strokeStyle = 'white';
    ctx.font = '500 13px Onest, sans-serif';
    ctx.fillStyle = '#086b9e';
    for (const folder of folders) {
      folder.hit = null;
      if (focus && !folder.files.some(n => visible.has(n))) continue;
      const text = folder.label.length > 26 ? '…/' + folder.label.slice(-23) : folder.label;
      const half = ctx.measureText(text).width / 2 + 5;
      const cx = x(folder), cy = y(folder) - folder.r * scale - 5;
      if (labels.some(l => Math.abs(l.x - cx) < half + l.half && Math.abs(l.y - cy) < 19)) continue;
      folder.hit = {x: cx, y: cy, half};
      labels.push(folder.hit);
      ctx.strokeText(text, cx, cy);
      ctx.fillText(text, cx, cy);
    }
    ctx.fillStyle = '#2A2A2D';
    for (const n of [focus, ...nodes]) {
      if (!n || (focus && !visible.has(n))) continue;
      if (!focus && !n.center && scale < (n.file ? .72 : .38)) continue;
      ctx.font = n.file ? '13px Onest, sans-serif' : '500 15px Onest, sans-serif';
      const text = n.label.length > 35 ? n.label.slice(0, 31) + '…' : n.label;
      const half = ctx.measureText(text).width / 2 + 5;
      const cx = x(n), cy = y(n) + n.r * scale + 21;
      if (labels.some(l => Math.abs(l.x - cx) < half + l.half && Math.abs(l.y - cy) < 19)) continue;
      labels.push({x: cx, y: cy, half});
      ctx.strokeText(text, cx, cy);
      ctx.fillText(text, cx, cy);
    }
    reset.textContent = Math.round(scale * 100) + '%';
  }

  function fit() {
    if (!nodes.length) return draw();
    let left = Infinity, top = Infinity, right = -Infinity, bottom = -Infinity;
    for (const n of [...nodes, ...folders]) {
      left = Math.min(left, n.x - n.r);
      right = Math.max(right, n.x + n.r);
      top = Math.min(top, n.y - n.r);
      bottom = Math.max(bottom, n.y + n.r);
    }
    scale = Math.max(.08, Math.min(1.35, (w - 110) / (right - left), (h - 152) / (bottom - top)));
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
    fit();
  }).observe(canvas);

  function build() {
    const center = authors.get(graph.focus);
    if (!center || !graph.files.length) {
      status.textContent = !authors.size ? 'Синхронизируйте проект, чтобы увидеть историю.' :
        !center.files ? 'За период нет изменений. Выберите другие даты или автора.' :
        'Нет подходящих файлов. Измените поиск или фильтр.';
      return;
    }
    status.textContent = '';
    const people = new Map();
    for (const a of [center, ...graph.authors]) {
      if (!a.visible || people.has(a.id)) continue;
      const main = a === center;
      const node = {author: a, label: name(a), center: main, r: main ? 19 : 12, color: main ? blue : green};
      if (main) node.fx = node.fy = 0;
      people.set(a.id, node);
      nodes.push(node);
    }
    for (const file of graph.files) {
      const node = {file, label: basename(file), color: grey, r: 5 + 2.5 * Math.log1p(file.commits)};
      nodes.push(node);
      for (const e of file.edges) {
        const source = people.get(e.author);
        if (source) links.push({source, target: node, weight: e.commits});
      }
    }
    const radius = Math.max(105, 34 * Math.sqrt(nodes.length));
    const d3 = GraphForce;
    const grouped = grouping.value !== 'off';
    if (grouped) packFolders(d3);
    const outer = grouped ? Math.max(...folders.map(f => Math.hypot(f.x, f.y) + f.r)) + 60 : radius * 1.65;
    simulation = d3.forceSimulation(nodes)
      .force('links', d3.forceLink(links).distance(radius).strength(grouped ? link => .025 / link.target.file.edges.length : .18))
      .force('repel', d3.forceManyBody().strength(grouped ? -22 : -180))
      .force('space', d3.forceCollide(n => n.r + 13))
      .force('ring', d3.forceRadial(n => n.file ? radius : outer).strength(n => grouped && n.file ? 0 : .2))
      .force('folders', grouped ? attractFiles : null)
      .on('tick', () => { constrainFolders(); draw(); });
    simulation.tick(65);
    if (matchMedia('(prefers-reduced-motion: reduce)').matches) simulation.stop().tick(160);
    constrainFolders();
    fit();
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

  function choose(node) {
    selected = nodes.includes(node) ? node : null;
    hover = null;
    draw();
    panel.replaceChildren();
    panel.scrollTop = 0;
    if (node) add('button', '← К обзору', () => choose(null));
    if (node?.file) {
      const f = node.file;
      add('h2', basename(f));
      add('p', f.path);
      add('p', 'Последнее изменение ' + new Date(f.last).toLocaleString('ru-RU', {timeZone:'UTC'}) + ' UTC');
      const plus = f.edges.reduce((sum, e) => sum + e.added, 0);
      const minus = f.edges.reduce((sum, e) => sum + e.deleted, 0);
      if (!f.edges.some(e => e.partial)) add('p', 'Всего строк +' + plus + ' / −' + minus);
      add('h3', 'Коммиты по авторам · ' + f.commits);
      for (const e of f.edges) {
        person(authors.get(e.author), e.commits);
        add('p', e.partial && !e.added && !e.deleted ? 'Нет статистики строк' :
          '+' + e.added + ' / −' + e.deleted + ' строк' + (e.partial ? ' (частичные данные)' : ''));
      }
    } else if (node?.author) {
      const a = node.author;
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
    } else {
      const a = authors.get(graph.focus);
      if (!a) return;
      add('h2', name(a));
      add('p', 'Файлов ' + a.files + ' · Общих ' + graph.shared + ' · Коммитов ' + a.commits);
      if (graph.matches > graph.files.length || graph.files.some(f => f.edges.some(e => !authors.get(e.author).visible))) {
        add('p', 'Показано узлов ' + nodes.length + '. Часть связей скрыта лимитом. В карточках учтены все авторы.');
      }
      add('h3', 'Общие файлы с коллегами');
      if (!graph.shared) add('p', 'Общих файлов нет');
      for (const peer of graph.authors) {
        if (peer.shared) person(peer, filesCount(peer.shared));
      }
    }
    if (!node?.file) {
      const files = nodes.filter(n => n.file && (!node || n.file.edges.some(e => e.author === node.author.id)));
      add('h3', 'Файлы на графе · ' + files.length + (node ? '' : ' из ' + graph.matches));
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
  }

  function openFolder(folder) {
    choose(null);
    scale = Math.max(.08, Math.min(2, (w - 100) / (2 * folder.r), (h - 160) / (2 * folder.r)));
    panX = -folder.x * scale;
    panY = -folder.y * scale;
    draw();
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
  reset.onclick = fit;
  canvas.onwheel = e => {
    e.preventDefault();
    zoom(Math.exp(-Math.sign(e.deltaY) * .14), e.offsetX - w / 2, e.offsetY - h / 2);
  };
  function folderAt(e) {
    return folders.find(({hit}) => hit && Math.abs(e.offsetX - hit.x) <= hit.half &&
      Math.abs(e.offsetY - hit.y + 5) <= 10);
  }
  function hit(e) {
    const x = e.offsetX - w / 2 - panX, y = e.offsetY - h / 2 - panY;
    return nodes.findLast(n => Math.hypot(n.x * scale - x, n.y * scale - y) <= Math.max(7, n.r * scale + 3));
  }
  canvas.onpointerdown = e => {
    if (drag || e.button !== 0) return;
    canvas.setPointerCapture(e.pointerId);
    drag = {id: e.pointerId, node: hit(e), folder: folderAt(e), x: e.offsetX, y: e.offsetY, px: panX, py: panY};
  };
  canvas.onpointermove = e => {
    if (!drag) {
      hover = hit(e);
      canvas.toggleAttribute('data-hit', !!hover || !!folderAt(e));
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
      if (n.center) simulation.force('ring').x(n.fx).y(n.fy);
      simulation.alpha(.32).restart();
    } else {
      panX = drag.px + dx;
      panY = drag.py + dy;
      draw();
    }
  };
  canvas.onpointerup = canvas.onpointercancel = e => {
    if (drag?.id !== e.pointerId) return;
    if (!drag.moved && e.type === 'pointerup') {
      if (drag.folder) openFolder(drag.folder);
      else choose(drag.node);
    }
    if (drag.moved && drag.node && !drag.node.center) {
      drag.node.fx = drag.node.fy = null;
      simulation.alpha(.32).restart();
    }
    drag = null;
  };
  canvas.onpointerleave = () => { hover = null; draw(); };

  function clearLayout() {
    simulation?.stop();
    selected = hover = drag = null;
    nodes = [];
    links = [];
    folders = [];
  }
  grouping.onchange = () => {
    if (!nodes.length) return;
    clearLayout();
    build();
    choose(null);
  };

  async function load() {
    clearTimeout(debounce);
    controller?.abort();
    const request = new AbortController();
    controller = request;
    clearLayout();
    draw();
    panel.replaceChildren();
    status.textContent = 'Загружаем историю…';
    try {
      const params = new URLSearchParams(new FormData(form));
      const response = await fetch(root.dataset.endpoint + '?' + params, {signal: request.signal});
      const data = await response.json();
      if (request.signal.aborted) return;
      if (!response.ok) throw new Error(data.error || 'Проверьте выбранный период.');
      graph = data;
      authors = new Map(graph.authors.map(a => [a.id, a]));
      const options = [...graph.authors].sort((a,b) => name(a).localeCompare(name(b)))
        .map(a => new Option(name(a) + (a.email ? ' · ' + a.email : ''), a.id));
      fields.author.replaceChildren(...options);
      fields.author.value = graph.focus;
      build();
      choose(null);
    } catch (error) {
      if (request.signal.aborted) return;
      status.textContent = 'Не удалось построить граф. ' + error.message;
      add('button', 'Повторить', load).className = 'btn btn-outline';
    }
  }
  form.onsubmit = e => { e.preventDefault(); load(); };
  form.onchange = e => { if (['author','limit','mode'].includes(e.target.name)) load(); };
  fields.q.oninput = () => { clearTimeout(debounce); debounce = setTimeout(load, 300); };
  load();
})();
