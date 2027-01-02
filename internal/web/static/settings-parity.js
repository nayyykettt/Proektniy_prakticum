// Local, staged editor for the four existing server-backed HEX preferences.
(() => {
  const panel = document.querySelector('#colors'), template = document.querySelector('#status-picker-template');
  if (!panel || !template) return;
  const presets = ['#95A9B8','#1DAFF7','#E3A346','#4FBEA8','#8B5CF6','#E85258','#475569','#111827'];
  const valid = v => /^#[0-9a-f]{6}$/i.test(v);
  const bounded = n => Math.max(0, Math.min(1,n));
  const entries = [];
  let current = null;
  const hsv = hex => {
    const [r,g,b] = hex.slice(1).match(/../g).map(x => parseInt(x,16)/255);
    const v = Math.max(r,g,b), min = Math.min(r,g,b), d = v-min;
    let h = !d ? 0 : v===r ? (g-b)/d : v===g ? 2+(b-r)/d : 4+(r-g)/d;
    return [((h*60)%360+360)%360, v===0 ? 0 : d/v, v];
  };
  const rgb = (h,s,v) => '#' + [5,3,1].map(n => {
    const k = (n+h/60)%6;
    return Math.round(255*v*(1-s*Math.max(0,Math.min(k,4-k,1)))).toString(16).padStart(2,'0');
  }).join('').toUpperCase();
  function sync(entry) {
    const color = entry.hex.value.toUpperCase();
    if (!valid(color)) return;
    entry.trigger.querySelector('span').textContent = color;
    panel.style.setProperty('--'+entry.hex.name,color);
  }
  function close(focus=false) {
    if (!current) return;
    const {entry,editor}=current;
    current=null; editor.remove();
    entry.trigger.setAttribute('aria-expanded','false');
    entry.trigger.removeAttribute('aria-controls');
    sync(entry);
    if (focus) entry.trigger.focus({preventScroll:true});
  }
  function open(entry) {
    close();
    const editor = template.content.firstElementChild.cloneNode(true);
    editor.id = 'status-editor-'+entry.hex.name;
    editor.setAttribute('aria-labelledby','status-name-'+entry.hex.name);
    entry.row.append(editor);
    entry.trigger.setAttribute('aria-expanded','true'); entry.trigger.setAttribute('aria-controls',editor.id);
    current={entry,editor};
    const spectrum=editor.querySelector('.status-spectrum'), hue=editor.querySelector('.status-hue'), input=editor.querySelector('.status-hex input'), list=editor.querySelector('.status-swatches'), apply=editor.querySelector('[data-apply-color]');
    let draft=entry.hex.value.toUpperCase(), [h,s,v]=hsv(draft);
    function draw() {
      input.value=draft; input.removeAttribute('aria-invalid'); apply.disabled=false;
      hue.value=Math.round(h)%360; spectrum.style.setProperty('--h',h);
      spectrum.style.setProperty('--x',(s*100)+'%'); spectrum.style.setProperty('--y',((1-v)*100)+'%');
      panel.style.setProperty('--'+entry.hex.name,draft);
      list.querySelectorAll('button').forEach(b=>b.setAttribute('aria-pressed',String(b.dataset.color===draft)));
    }
    function set(hex) { draft=hex.toUpperCase(); [h,s,v]=hsv(draft); draw(); }
    presets.forEach((color,i)=>{
      const b=document.createElement('button');
      b.type='button'; b.dataset.color=color; b.style.setProperty('--swatch',color);
      b.setAttribute('aria-label',['Серый','Голубой','Янтарный','Бирюзовый','Фиолетовый','Красный','Графитовый','Тёмно-синий'][i]+' · '+color);
      b.onclick=()=>set(color); list.append(b);
    });
    hue.addEventListener('input',()=>{h=Number(hue.value); draft=rgb(h,s,v); draw();});
    const point=e=>{
      const r=spectrum.getBoundingClientRect();
      s=bounded((e.clientX-r.left)/r.width); v=1-bounded((e.clientY-r.top)/r.height);
      draft=rgb(h,s,v); draw();
    };
    spectrum.onpointerdown=e=>{if(e.button===0){spectrum.setPointerCapture(e.pointerId);point(e);}};
    spectrum.onpointermove=e=>{if(spectrum.hasPointerCapture(e.pointerId)) point(e);};
    input.oninput=()=>{
      if(valid(input.value)){set(input.value);return;}
      apply.disabled=true;input.setAttribute('aria-invalid','true');
    };
    apply.onclick=()=>{if(apply.disabled)return;entry.hex.value=draft;entry.hex.dispatchEvent(new Event('input',{bubbles:true}));close(true);};
    editor.querySelector('.status-cancel').onclick=()=>close(true);
    editor.onkeydown=e=>{if(e.key==='Enter' && e.target===input){e.preventDefault();apply.click();}};
    draw();
    input.focus({preventScroll:true});
  }
  panel.querySelectorAll('.color-row').forEach(row=>{
    const hex=row.querySelector('[name]'), picker=row.querySelector('input[type=color]'), trigger=row.querySelector('.status-trigger');
    if(!hex || !picker || !trigger || !valid(hex.value)) return;
    const entry={row,hex,trigger}; entries.push(entry);
    // The original input pair and form names remain intact (including the no-JS fallback).
    sync(entry);hex.hidden=true;picker.hidden=true;trigger.hidden=false;
    row.querySelector('label').removeAttribute('for');
    trigger.onclick=()=>current && current.entry===entry ? close(true) : open(entry);
    row.querySelector('label').onclick=()=>trigger.click();
    hex.addEventListener('input',()=>sync(entry));
    picker.addEventListener('input',()=>queueMicrotask(()=>sync(entry)));
  });
  panel.querySelector('[data-reset]').addEventListener('click',()=>{close();queueMicrotask(()=>entries.forEach(sync));});
  document.addEventListener('click',e=>{
    if (current && !current.entry.row.contains(e.target) && !template.content.contains(e.target)) close();
  });
  panel.addEventListener('keydown',e=>{if(current && e.key==='Escape'){e.preventDefault();close(true);}});
})();
