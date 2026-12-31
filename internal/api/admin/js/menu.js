// Kontextmenüs: Rechtsklick, langer Druck, Menütaste oder der Knopf „⋯“. Was darin steht, sagt h(…, { menu: () => […] }) beim Element selbst:
//   'Text'                                                Überschrift
//   { name, sym, run | href, danger, line, disabled, blank }  Eintrag; line zieht einen Strich darüber, blank öffnet einen neuen Reiter
// Mit Umschalt, auf Eingabefeldern und auf markiertem Text bleibt das Menü des Browsers.
import { failed, h, icon, menus } from './core.js';
import { vanish } from './motion.js';

const held = 500, slack = 10; // ms bis zum langen Druck, erlaubtes Zittern in Pixeln
let current = null, press = null, marked = false, swallow = false;

const owner = (e) => { for (let x = e.target.closest?.('[data-menu]'); x; x = x.parentElement?.closest('[data-menu]')) if (menus.has(x)) return x; };

function close(focus = true) {
  if (!current) return;
  const { el, box, back, done } = current;
  current = null;
  done.abort();
  el.removeAttribute('data-open');
  if (focus && back?.isConnected) back.focus({ preventScroll: true });
  if (box.isConnected) { box.hidePopover(); vanish(box); }
}

// Unter die Stelle, sonst darüber; passt es nirgends ganz hin, rückt das Menü über die Stelle.
function place(box, { x, y, bottom = y, right }) {
  const gap = bottom === y ? 2 : 6, high = box.offsetHeight, up = bottom + gap + high > innerHeight - 8 && y - gap - high >= 8;
  box.classList.toggle('up', up);
  box.style.left = Math.max(8, Math.min(right === undefined ? x : right - box.offsetWidth, innerWidth - box.offsetWidth - 8)) + 'px';
  box.style.top = Math.max(8, up ? y - gap - high : Math.min(bottom + gap, innerHeight - high - 8)) + 'px';
}

function open(el, at, touch) {
  const entries = menus.get(el)().flat().filter(Boolean);
  if (!entries.some((x) => x.name)) return false;
  close(false);
  const done = new AbortController(), { signal } = done, back = document.activeElement === document.body ? null : document.activeElement;
  const item = (x) => {
    if (typeof x === 'string') return h('li', { class: 'choice-title', role: 'presentation' }, x);
    const inner = [icon(x.sym ?? 'right'), h('span', {}, x.name)], more = { role: 'menuitem', tabindex: -1, class: x.danger ? 'danger' : null };
    const e = x.href !== undefined ? h('a', { ...more, href: x.href, target: x.blank ? '_blank' : null, rel: x.blank ? 'noopener' : null, onclick: () => close(false) }, inner)
      : h('button', { ...more, type: 'button', disabled: x.disabled, onclick: async () => { close(); try { await x.run(); } catch (e) { failed(e); } } }, inner);
    return h('li', { role: 'none', class: x.line ? 'line' : null }, e);
  };
  const box = h('div', { class: 'choice menu', popover: 'manual' }, h('ul', { role: 'menu' }, entries.map(item)));
  const all = [...box.querySelectorAll('[role=menuitem]:not(:disabled)')];
  box.addEventListener('keydown', (e) => {
    const i = all.indexOf(document.activeElement), n = all.length;
    const to = { ArrowDown: (i + 1) % n, ArrowUp: i > 0 ? i - 1 : n - 1, Home: 0, End: n - 1 }[e.key];
    if (to !== undefined) all[to].focus();
    else if (e.key === 'Escape' || e.key === 'Tab') close();
    else if (e.key.length === 1 && e.key !== ' ' && !e.ctrlKey && !e.metaKey && !e.altKey) [...all.slice(i + 1), ...all.slice(0, i + 1)].find((x) => x.textContent.toLowerCase().startsWith(e.key.toLowerCase()))?.focus();
    else return;
    e.preventDefault();
    e.stopPropagation();
  }, { signal });
  box.addEventListener('pointermove', (e) => { if (e.pointerType === 'mouse') e.target.closest('[role=menuitem]:not(:disabled)')?.focus({ preventScroll: true }); }, { signal });
  box.addEventListener('contextmenu', (e) => { if (!e.target.closest('a')) e.preventDefault(); e.stopPropagation(); }, { signal });
  // Der Klick daneben schließt nur und trifft nichts darunter.
  addEventListener('pointerdown', (e) => { if (!box.contains(e.target)) { close(false); swallow = !e.button; } }, { signal, capture: true });
  const since = performance.now(); // das Rollen von eben kommt noch an
  addEventListener('scroll', (e) => { if (!box.contains(e.target) && performance.now() - since > 150) close(); }, { signal, capture: true });
  addEventListener('resize', () => close(), { signal });
  addEventListener('popstate', () => close(false), { signal });
  current = { el, box, back, done };
  (el.closest('dialog') ?? document.body).append(box); // außerhalb eines offenen Fensters wäre das Menü gesperrt
  box.showPopover();
  place(box, at);
  el.setAttribute('data-open', '');
  if (touch) navigator.vibrate?.(12);
  all[0]?.focus({ preventScroll: true });
  return true;
}

const below = (e) => { const r = e.getBoundingClientRect(); return { x: r.left, y: r.top, bottom: r.bottom, right: r.right }; };
const release = () => { clearTimeout(press?.timer); press = null; };

export function installMenus() {
  if (!HTMLElement.prototype.showPopover) return;
  addEventListener('pointerdown', (e) => {
    swallow = false;
    marked = !getSelection().isCollapsed; // auf dem Mac markiert schon der Rechtsklick das Wort darunter
    release();
    // iPhone und iPad melden keinen Rechtsklick, dort zählt die Zeit.
    const el = e.pointerType === 'touch' && e.isPrimary && !e.target.closest('button,input,select,textarea') && owner(e);
    if (el) press = { x: e.clientX, y: e.clientY, timer: setTimeout(() => { press = null; if (el.isConnected && current?.el !== el && open(el, { x: e.clientX, y: e.clientY }, true)) swallow = true; }, held) };
  }, true);
  addEventListener('pointermove', (e) => { if (press && Math.hypot(e.clientX - press.x, e.clientY - press.y) > slack) release(); }, true);
  for (const t of ['pointerup', 'pointercancel']) addEventListener(t, release, true);
  addEventListener('scroll', release, true);
  addEventListener('click', (e) => { if (swallow) { swallow = false; e.preventDefault(); e.stopPropagation(); } }, true);
  document.addEventListener('contextmenu', (e) => {
    const el = owner(e), finger = e.pointerType === 'touch';
    if (!el || e.shiftKey || e.target.closest('input,textarea,select,pre') || (marked && !finger && getSelection().containsNode(e.target, true))) return;
    if (current?.el === el && finger) return e.preventDefault(); // der lange Druck war schneller
    release();
    if (open(el, e.clientX || e.clientY ? { x: e.clientX, y: e.clientY } : below(el), finger)) { e.preventDefault(); if (!marked) getSelection().removeAllRanges(); swallow = finger; }
  });
  document.addEventListener('click', (e) => {
    const b = e.target.closest?.('[data-more]');
    if (b) { e.preventDefault(); open(b, below(b)); }
  });
}
