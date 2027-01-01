// Срез передаётся один раз. В интерфейс возвращаем только текущую страницу,
// индексы записей и агрегаты, а не копию истории на каждое нажатие.
"use strict";
let source, result, signature;

function analyze({commits, authors, teams, rows, from:start}, {from, to, query, author, team, path}) {
  const names = new Map(authors.map(a => [a.id, a.name]));
  const teamMembers = new Set(teams.find(t => t.id === team)?.members);
  const allowed = id => (!author || author === id) && (!team || teamMembers.has(id));
  const term = query.trim().toLowerCase();
  const match = value => String(value || "").toLowerCase().includes(term);
  const people = new Map(), files = new Map(), days = new Map();
  const history = [], pulls = [];
  let added = 0, deleted = 0;
  commits.forEach((c, index) => {
    const day = c.date.slice(0, 10);
    if (day < from || day > to || !allowed(c.author)) return;
    const changes = c.files || [];
    if (path && !changes.some(f => f.path === path)) return;
    if (term && !match(c.subject) && !match(c.hash) && !match(names.get(c.author)) &&
        !changes.some(f => match(f.path))) return;
    const person = people.get(c.author) || {id:c.author, name:names.get(c.author), commits:0, lines:0, owned:0};
    people.set(c.author, person);
    person.commits++;
    days.set(day, (days.get(day) || 0) + 1);
    let size = 0;
    for (const f of changes) {
      if (path && f.path !== path) continue;
      const lines = f.added + f.deleted;
      size += lines;
      added += f.added;
      deleted += f.deleted;
      const file = files.get(f.path) || {path:f.path, changes:0, lines:0, authors:new Map()};
      files.set(f.path, file);
      file.changes++;
      file.lines += lines;
      file.authors.set(c.author, (file.authors.get(c.author) || 0) + lines);
    }
    history.push({index, date:c.date, size});
    person.lines += size;
  });
  rows.forEach((r, index) => {
    const day = r.created_at.slice(0,10);
    // Открытые PR доступны и при создании до начала истории.
    if (!allowed(r.author_id) || day > to || (day < from && !(r.state === "opened" && from === start))) return;
    if (path && !r.Changes?.some(f => f.path === path)) return;
    if (!term || [r.title, r.author_name, r.author_login, '#' + r.iid, ...(r.Assigned || [])].some(match)
        || r.Changes?.some(f => match(f.path))) pulls.push(index);
  });

  // internal/metrics/ownership.go: больше всего изменённых строк, затем
  // меньший ID; покрытие строго больше половины. Здесь база — сама выборка.
  let single = 0;
  for (const f of files.values()) {
    let max = -1;
    for (const [id, lines] of f.authors) {
      if (lines > max || (lines === max && id < f.owner)) {
        f.owner = id;
        max = lines;
      }
    }
    people.get(f.owner).owned++;
    if (f.authors.size === 1) single++;
  }
  const contributors = Array.from(people.values()).sort((a,b) => b.owned-a.owned || a.id-b.id);
  let covered = 0, bus = 0;
  for (const p of contributors) {
    if (!files.size || covered * 2 > files.size) break;
    covered += p.owned;
    bus++;
  }
  const metrics = {commits:history.length, people:people.size, files:files.size, pulls:pulls.length,
    added, deleted, bus, single};
  return {history, files:Array.from(files.values()), contributors, metrics, pulls,
    activity:Array.from(days).sort(), leader:contributors[0]};
}

function page({tab, offset, sort}) {
  const {metrics, activity, leader, contributors, history, files, pulls} = result;
  const limit = tab === "graph" ? 12 : 25;
  const list = {graph:files, people:contributors, commits:history, pulls}[tab] || [];
  if (result.order !== tab + sort) {
    const order = {
      graph: (a,b) => sort === 'path' ? a.path.localeCompare(b.path) :
        (sort === 'single' ? a.authors.size-b.authors.size : 0) || b.changes-a.changes || b.lines-a.lines,
      commits: (a,b) => sort === 'size' ? b.size-a.size : (sort === 'early' ? 1 : -1) * a.date.localeCompare(b.date),
      people: (a,b) => sort === 'name' ? String(a.name).localeCompare(b.name) : b[sort]-a[sort],
      pulls: (a,b) => (sort === 'early' ? 1 : -1) * source.rows[a].created_at.localeCompare(source.rows[b].created_at),
    };
    if (order[tab]) list.sort(order[tab]);
    result.order = tab + sort;
  }
  let items = list.slice(offset, offset + limit);
  if (tab === "graph") {
    items = items.map(item => ({...item,
      authors:Array.from(item.authors).sort((a,b) => b[1]-a[1] || a[0]-b[0])}));
  }
  return {metrics, activity, leader, items, limit, total:list.length};
}

self.onmessage = ({data}) => {
  if (data.source) {
    source = data.source;
    signature = null;
  }
  const key = JSON.stringify(data.filters);
  if (key !== signature) {
    result = analyze(source, data.filters);
    signature = key;
  }
  if (data.report) {
    const {metrics, activity, contributors, pulls} = result;
    const files = result.files.map(({path, changes, lines, owner}) => ({path, changes, lines, owner}));
    const report = {project:source.project, filters:data.filters, metrics, activity, contributors, files,
      pulls:pulls.map(i => source.rows[i].iid),
      note:"Расчёт по выбранным коммитам. Bus factor учитывает только файлы и изменения выборки."};
    self.postMessage({report:new Blob([JSON.stringify(report, null, 2)], {type:"application/json"})});
  } else {
    self.postMessage({id:data.id, ...page(data)});
  }
};
