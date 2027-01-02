// node --test internal/server/testdata/offline_view.cjs
const assert = require('node:assert/strict');
const test = require('node:test');
const fs = require('node:fs');
const vm = require('node:vm');
const js = __dirname + '/../../web/static/';
const script = new vm.Script(fs.readFileSync(js + 'offline-worker.js','utf8'));
class Worker {
  constructor() {
    const self = { postMessage: data => this.onmessage({data:structuredClone(data)}) };
    script.runInNewContext({self, Blob});
    this.postMessage = data => self.onmessage({data});
  }
  terminate() {}
}
const from = '2026-01-01', to = '2026-01-02';
const defaults = {from, to, author:0, team:0, path:'', query:''};
const commit = (author,day,paths) => ({
  author, date:day+'T15:00:00Z', hash:'abc'+author, subject:'feat: '+author,
  files:paths.map(path => ({path,added:3,deleted:2}))
});
function sample() {
  return {
    from, to, project:{id:1,name:'<script>void(0)</script>'},
    authors:[{id:1,name:'Анна'},{id:2,name:'Иван'}],
    teams:[{id:1,name:'One',members:[1]}],
    commits:[commit(2,from,['a','b','c']),commit(1,to,['a','d'])],
    rows:[{iid:1,created_at:'2025-10-10',state:'opened',title:'Review',Active:true,HeadSHA:'abc',
      author_id:1,Ranking:[{Key:'ivan',Score:75}]}],
  };
}
function client(source) {
  const worker = new Worker();
  let result;
  worker.onmessage = ({data}) => {result=data;};
  return (filters={}, args={}) => {
    worker.postMessage({source,filters:{...defaults,...filters},tab:'graph',offset:0,...args});
    source = null;
    return result;
  };
}

test('Половина файлов не большинство, ничья по строкам разрешается по ID', () => {
  const fetch = client(sample());
  assert.deepEqual(fetch().metrics,{commits:2,files:4,people:2,bus:2,single:3,added:15,deleted:10,pulls:1});
  assert.equal(fetch().items[0].owner,1);
  assert.equal(fetch({}, {sort:'single'}).items[3].path,'a');
  assert.equal(fetch({team:1}).metrics.files,2);
  assert.equal(fetch({author:2}).metrics.bus,1);
  assert.equal(fetch({from:to}).metrics.pulls,0);
  assert.equal(fetch({query:'ИВАН'}).metrics.commits,1);
  assert.equal(fetch({path:'b'}).metrics.added,3);
  assert.equal(fetch({query:'unknown'}).metrics.bus,0);
});
test('Отчёт учитывает фильтр',async()=>{
  const fetch = client(sample());
  const data = JSON.parse(await fetch({team:1},{report:true}).report.text());
  assert.equal(data.contributors.length,1);
  assert.equal(data.files.length,2);
});
test('Размер ответа остаётся ограниченным при 150 000 связях', t => {
  const source=sample();
  source.commits = Array.from({length:25000},(_,i)=>commit(1+i%2,from,Array.from({length:6},(_,j)=>'src/'+i+'/'+j)));
  const fetch = client(source);
  const start = performance.now();
  const page = fetch();
  t.diagnostic('Worker VM: '+Math.round(performance.now()-start)+' ms, RSS '+Math.round(process.memoryUsage().rss/1048576)+' MiB, JSON '+JSON.stringify(source).length+' bytes');
  assert.equal(page.total,150000);
  assert.equal(page.items.length,12);
  assert.equal(page.metrics.bus,2);
  assert.equal(fetch({query:'src/24999/'}).total,6);
});
let JSDOM;
try { ({JSDOM} = require('jsdom')); } catch {}
test('Переходы, XSS, масштаб графа и отложенное назначение', {skip:!JSDOM,timeout:5000}, async t=>{
  const {window} = new JSDOM('<main></main>',{runScripts:'outside-only'});
  t.after(()=>window.close());
  window.Worker = Worker;
  const render = window.eval(fs.readFileSync(js+'offline-view.js','utf8').replace('export function render','function render')+'\nrender');
  const source = sample();
  source.pulls = {Rows:source.rows};
  const root = window.document.querySelector('main');
  let item;
  const dispose = render(root,source,{saveFilters:()=>{},enqueue:async op=>{item=op;}});
  assert.equal(root.querySelector('script'),null);
  const click = (text, within=root) => {
    const button = Array.from(within.querySelectorAll('button')).find(b=>b.textContent.startsWith(text));
    assert.ok(button, 'Не найдена кнопка: '+text);
    button.click();
  };
  click('Граф и файлы');
  const drawing = root.querySelector('svg.ov-graph');
  assert.equal(drawing.querySelectorAll('line').length,5);
  const initial = drawing.getAttribute('viewBox');
  click('+');
  assert.notEqual(initial,drawing.getAttribute('viewBox'));
  click('Команда');
  click('Анна');
  assert.equal(root.querySelectorAll('.ov-graph line').length,2);
  click('Pull Requests');
  const pull = root.querySelector('details');
  assert.ok(pull);
  const opened = new Promise(resolve=>pull.addEventListener('toggle',resolve,{once:true}));
  pull.open = true;
  await opened; // Карточка создаёт кнопки только при обработке события toggle.
  click('Предложить', pull);
  assert.equal(item.head,'abc');
  assert.equal(item.after[0],'ivan');
  dispose();
  assert.equal(root.childElementCount,0);
});
