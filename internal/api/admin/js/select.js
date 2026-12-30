// Aufgeklappte Auswahlfelder im eigenen Kleid. Das Feld selbst bleibt ein <select>: Wert, Formular und Vorleseprogramm merken keinen Unterschied.
// Auf Geräten mit Fingerbedienung öffnet sich weiter die Auswahl des Systems, die ist dort besser.
import { h, icon } from './core.js';
import { vanish } from './motion.js';

const many = 10; // ab so vielen Einträgen gibt es eine Suche
let current = null, touch = false;

const usable = (s) => s && !s.multiple && s.size < 2 && !s.disabled && HTMLElement.prototype.showPopover;

function close(focus = true) {
  if (!current) return;
  const { select, box, done } = current;
  current = null;
  done.abort();
  select.removeAttribute('data-open');
  if (focus && select.isConnected) select.focus({ preventScroll: true });
  if (box.isConnected) { box.hidePopover(); vanish(box); }
}

function choose(select, i) {
  const changed = select.selectedIndex !== i;
  close();
  if (!changed) return;
  select.selectedIndex = i;
  select.dispatchEvent(new Event('input', { bubbles: true }));
  select.dispatchEvent(new Event('change', { bubbles: true }));
}

function place(select, box) {
  const r = select.getBoundingClientRect(), gap = 6, below = innerHeight - r.bottom - gap - 8, above = r.top - gap - 8;
  box.style.minWidth = Math.min(r.width, innerWidth - 16) + 'px';
  box.style.maxHeight = '';
  const up = box.offsetHeight > below && above > below;
  box.style.maxHeight = Math.min(360, Math.max(120, up ? above : below)) + 'px';
  box.classList.toggle('up', up);
  box.style.left = Math.max(8, Math.min(r.left, innerWidth - box.offsetWidth - 8)) + 'px';
  box.style.top = (up ? r.top - gap - box.offsetHeight : r.bottom + gap) + 'px';
}

function open(select) {
  close(false);
  const options = [...select.options], done = new AbortController(), { signal } = done;
  let shown = options.map((_, i) => i), at = select.selectedIndex;
  const list = h('ul', { role: 'listbox', id: 'auswahl', tabindex: -1, 'aria-label': select.getAttribute('aria-label') ?? select.labels?.[0]?.textContent.trim() ?? 'Auswahl' });
  const find = options.length > many && h('input', { type: 'search', placeholder: 'Suchen …', 'aria-label': 'Auswahl durchsuchen', role: 'combobox', 'aria-expanded': 'true', 'aria-controls': 'auswahl', autocomplete: 'off' });
  const box = h('div', { class: 'choice', popover: 'manual' }, find && h('div', { class: 'choice-find' }, icon('search'), find), list);
  const target = find || list;
  const mark = (i, scroll) => {
    at = i;
    for (const e of list.children) e.classList.toggle('on', e.dataset.index === String(i));
    const e = list.querySelector('.on');
    if (e) target.setAttribute('aria-activedescendant', e.id); else target.removeAttribute('aria-activedescendant');
    if (scroll) e?.scrollIntoView({ block: 'nearest' });
  };
  const draw = () => {
    list.replaceChildren(...shown.map((i) => h('li', { role: 'option', id: 'auswahl-' + i, 'data-index': i, 'aria-selected': String(i === select.selectedIndex), 'aria-disabled': options[i].disabled ? 'true' : null },
      options[i].dataset.sym && icon(options[i].dataset.sym), h('span', {}, options[i].text), icon('check'))));
    if (!shown.length) list.append(h('li', { class: 'muted', 'aria-disabled': 'true' }, 'Nichts gefunden'));
  };
  const step = (d, from = shown.indexOf(at)) => {
    for (let n = from + d; n >= 0 && n < shown.length; n += d) if (!options[shown[n]].disabled) return mark(shown[n], true);
  };
  let typed = '', since = 0;
  box.addEventListener('keydown', (e) => {
    const jump = { ArrowDown: () => step(1), ArrowUp: () => step(-1), PageDown: () => step(1, Math.min(shown.length - 2, shown.indexOf(at) + 7)), PageUp: () => step(-1, Math.max(1, shown.indexOf(at) - 7)) }[e.key]
      ?? (!find && { Home: () => step(1, -1), End: () => step(-1, shown.length) }[e.key]);
    if (jump) jump();
    else if (e.key === 'Enter' || (e.key === ' ' && !find)) { if (shown.includes(at)) choose(select, at); } else if (e.key === 'Escape') close();
    else if (e.key === 'Tab') return close();
    else if (!find && e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey) {
      typed = (e.timeStamp - since < 700 ? typed : '') + e.key.toLowerCase();
      since = e.timeStamp;
      const i = shown.find((x) => options[x].text.toLowerCase().startsWith(typed) && !options[x].disabled);
      if (i !== undefined) mark(i, true);
    } else return;
    e.preventDefault();
    e.stopPropagation();
  }, { signal });
  if (find) find.addEventListener('input', () => {
    const words = find.value.toLowerCase().split(/\s+/).filter(Boolean);
    shown = options.map((_, i) => i).filter((i) => words.every((w) => options[i].text.toLowerCase().includes(w)));
    draw();
    mark(shown.includes(select.selectedIndex) && !words.length ? select.selectedIndex : shown[0] ?? -1, true);
  }, { signal });
  const row = (e) => { const x = e.target.closest('li[data-index]'); return x && !x.hasAttribute('aria-disabled') ? Number(x.dataset.index) : null; };
  list.addEventListener('pointermove', (e) => { const i = row(e); if (i !== null && i !== at) mark(i); }, { signal });
  list.addEventListener('click', (e) => { const i = row(e); if (i !== null) choose(select, i); }, { signal });
  // Der Klick gehört der Liste, nicht dem <label> oder Fenster darum herum.
  box.addEventListener('mousedown', (e) => { if (e.target !== find) e.preventDefault(); }, { signal });
  addEventListener('pointerdown', (e) => { if (!box.contains(e.target) && e.target !== select) close(false); }, { signal, capture: true });
  addEventListener('scroll', (e) => { if (!box.contains(e.target)) close(); }, { signal, capture: true });
  addEventListener('resize', () => close(), { signal });
  addEventListener('popstate', () => close(false), { signal });
  box.addEventListener('focusout', (e) => { if (current?.box === box && e.relatedTarget && !box.contains(e.relatedTarget)) close(false); }, { signal });

  current = { select, box, done };
  draw();
  (select.closest('dialog') ?? document.body).append(box); // außerhalb eines offenen Fensters wäre die Liste gesperrt
  box.showPopover();
  place(select, box);
  select.setAttribute('data-open', '');
  target.focus({ preventScroll: true });
  mark(at, true);
}

export function installSelects() {
  addEventListener('pointerdown', (e) => { touch = e.pointerType === 'touch'; }, true);
  document.addEventListener('mousedown', (e) => {
    const s = e.target.closest?.('select');
    if (e.button || touch || !usable(s)) return;
    e.preventDefault();
    if (current?.select === s) close(); else open(s);
  });
  document.addEventListener('keydown', (e) => {
    if (!usable(e.target.closest?.('select')) || e.ctrlKey || e.metaKey || !['Enter', ' ', 'ArrowDown', 'ArrowUp', 'F4'].includes(e.key)) return;
    e.preventDefault();
    open(e.target);
  });
}
