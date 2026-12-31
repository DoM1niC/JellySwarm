// Grundlagen der Verwaltung: Elemente bauen, Schnittstelle ansprechen, Zahlen und Zeiten schreiben, Hinweise und Rückfragen.
// Texte vom Server landen ausschließlich als Text im Dokument, nie als HTML.
import { collapse, vanish } from './motion.js';

// Festhalten, wo die Verwaltung liegt: Ein relatives <base> wanderte sonst mit jedem Seitenwechsel mit.
const base = document.querySelector('base');
base.href = base.href;
export const root = new URL('.', document.baseURI); // …/admin/
export const server = new URL('..', root); // Wurzel der Schnittstelle, auch hinter einem Vorsatz

const SVG = 'http://www.w3.org/2000/svg';
export const menus = new WeakMap(); // Element → Einträge seines Kontextmenüs, siehe menu.js

function fill(e, attributes, children) {
  for (const [k, v] of Object.entries(attributes ?? {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k === 'class') e.setAttribute('class', v);
    else if (k === 'style') for (const [n, x] of Object.entries(v)) e.style.setProperty(n, x);
    else if (k.startsWith('on')) e.addEventListener(k.slice(2), v);
    else if (k === 'menu') { menus.set(e, v); e.dataset.menu = ''; }
    else if (k === 'value' || k === 'checked' || k === 'disabled' || k === 'open' || k === 'selected') e[k] = v;
    else e.setAttribute(k, v === true ? '' : v);
  }
  e.append(...children.flat(Infinity).filter((c) => c !== null && c !== undefined && c !== false && c !== ''));
  return e;
}

export const h = (tag, attributes, ...children) => fill(document.createElement(tag), attributes, children);
export const svg = (tag, attributes, ...children) => fill(document.createElementNS(SVG, tag), attributes, children);

const icons = {
  home: 'M3 11l9-8 9 8M5 9.5V20h5v-6h4v6h5V9.5',
  chart: 'M4 20V10M10 20V4M16 20v-7M22 20H2',
  users: 'M9 11a4 4 0 100-8 4 4 0 000 8zM2 21c0-4 3-6.5 7-6.5s7 2.5 7 6.5M16 3.5a4 4 0 010 7.2M18.5 14.800c2.2.900 3.5 3 3.5 6.2',
  folder: 'M3 6a1 1 0 011-1h5l2 2.500h9a1 1 0 011 1V18a1 1 0 01-1 1H4a1 1 0 01-1-1z',
  device: 'M3 5h18v11H3zM8 20h8M12 16v4',
  key: 'M8 15a4.5 4.5 0 100-9 4.5 4.5 0 000 9zM12 11h9.500M18 11v4M21.5 11v3',
  gear: 'M12 15.500a3.5 3.5 0 100-7 3.5 3.5 0 000 7zM12 2v3M12 19v3M4.9 4.900l2.1 2.100M17 17l2.1 2.100M2 12h3M19 12h3M4.9 19.100L7 17M17 7l2.1-2.1',
  clock: 'M12 21a9 9 0 100-18 9 9 0 000 18zM12 7v5.500l3.5 2',
  list: 'M8 6h13M8 12h13M8 18h13M3.5 6h.01M3.5 12h.01M3.5 18h.01',
  archive: 'M3 4h18v5H3zM5 9v11h14V9M10 13h4',
  link: 'M10 14a4.5 4.5 0 006.4 0l3-3A4.5 4.5 0 0013 4.600l-1 1M14 10a4.5 4.5 0 00-6.4 0l-3 3A4.5 4.5 0 0011 19.400l1-1',
  server: 'M3 4h18v7H3zM3 13h18v7H3zM7 7.500h.01M7 16.500h.01',
  search: 'M11 18a7 7 0 100-14 7 7 0 000 14zM16 16l5 5',
  play: 'M7 4.500v15l12-7.500z',
  pause: 'M8 5v14M16 5v14',
  stop: 'M6 6h12v12H6z',
  chat: 'M4 4h16v12H9l-5 4.500z',
  flag: 'M5 21V4M5 4.500c4-2.500 8 2.500 14 0V14c-6 2.500-10-2.500-14 0',
  plus: 'M12 5v14M5 12h14',
  close: 'M6 6l12 12M18 6L6 18',
  trash: 'M4 7h16M9 7V4h6v3M6.5 7l1 13h9l1-13M10 11v5M14 11v5',
  edit: 'M4 20h4L20 8l-4-4L4 16zM14 6l4 4',
  refresh: 'M20 11a8 8 0 00-14-4.500L4 9M4 4v5h5M4 13a8 8 0 0014 4.500L20 15M20 20v-5h-5',
  check: 'M4 12.500l5 5L20 6.5',
  warn: 'M12 3.500L22 20.500H2zM12 10v5M12 17.800h.01',
  info: 'M12 21a9 9 0 100-18 9 9 0 000 18zM12 11v5M12 8h.01',
  up: 'M12 19V5M6 11l6-6 6 6',
  down: 'M12 5v14M6 13l6 6 6-6',
  right: 'M9 5l7 7-7 7',
  menu: 'M4 6h16M4 12h16M4 18h16',
  more: 'M5 12h.01M12 12h.01M19 12h.01',
  out: 'M14 4h6v6M20 4l-9 9M18 14v6H4V6h6',
  exit: 'M10 4H4v16h6M15 8l4 4-4 4M19 12H9',
  sun: 'M12 16a4 4 0 100-8 4 4 0 000 8zM12 2v2M12 20v2M2 12h2M20 12h2M5 5l1.4 1.400M17.6 17.600L19 19M5 19l1.4-1.400M17.6 6.400L19 5',
  moon: 'M20 14.500A8.500 8.500 0 019.500 4a8.500 8.500 0 1010.500 10.500z',
  power: 'M12 3v9M6.5 6.500a8 8 0 1011 0',
  download: 'M12 4v11M7 11l5 5 5-5M4 20h16',
  copy: 'M9 9h11v11H9zM5 15H4V4h11v1',
  table: 'M3 5h18v14H3zM3 10h18M9 10v9',
  film: 'M4 4h16v16H4zM8 4v16M16 4v16M4 9h4M4 15h4M16 9h4M16 15h4',
  tv: 'M3 7h18v12H3zM8 3l4 4 4-4',
  music: 'M9 18V6l11-2.500V15.500M6.5 20.500a2.5 2.5 0 100-5 2.5 2.5 0 000 5zM17.5 18a2.5 2.5 0 100-5 2.5 2.5 0 000 5z',
};

export function icon(name, label) {
  return svg('svg', { class: 'icon', viewBox: '0 0 24 24', 'aria-hidden': label ? null : 'true', role: label ? 'img' : null, 'aria-label': label }, svg('path', { d: icons[name] ?? icons.info }));
}

// ---- Schnittstelle ----

const own = 'instant_admin';
const device = () => {
  let id = localStorage.getItem(own + '_device');
  if (!id) localStorage.setItem(own + '_device', id = Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join(''));
  return id;
};
const browser = () => {
  const a = navigator.userAgent;
  return [['Edg/', 'Edge'], ['OPR/', 'Opera'], ['Firefox/', 'Firefox'], ['Chrome/', 'Chrome'], ['Safari/', 'Safari']].find(([k]) => a.includes(k))?.[1] ?? 'Browser';
};

export const session = { token: '', borrowed: false, user: null, info: null };

export class ApiError extends Error {
  constructor(status, text) { super(text); this.status = status; }
}

const usual = {
  0: 'Der Server antwortet nicht.', 401: 'Die Anmeldung ist abgelaufen.', 403: 'Dafür fehlt die Berechtigung.', 404: 'Das gibt es nicht (mehr).', 413: 'Das ist zu groß.',
  500: 'Der Server hat einen Fehler gemeldet, Einzelheiten stehen im Protokoll.', 501: 'Das kann dieser Server nicht.', 502: 'Der Server ist gerade nicht erreichbar.', 503: 'Der Server startet gerade.',
};

export function href(path, query) {
  const u = new URL(path.replace(/^\//, ''), server);
  for (const [k, v] of Object.entries(query ?? {})) if (v !== undefined && v !== null && v !== '') u.searchParams.set(k, v);
  return u;
}

async function request(method, path, { query, body, signal, login, type } = {}) {
  const headers = {};
  if (login) headers.Authorization = `MediaBrowser Client="Verwaltung", Device="${browser()}", DeviceId="${device()}", Version="1.0"`;
  // Nur der Schlüssel: Weitere Angaben würden die Sitzung der Web-Oberfläche umbenennen, von der er stammen kann.
  else if (session.token) headers.Authorization = `MediaBrowser Token="${session.token}"`;
  if (body !== undefined) headers['Content-Type'] = type ?? 'application/json';
  let r;
  try {
    r = await fetch(href(path, query), { method, headers, signal, body: body === undefined ? undefined : type ? body : JSON.stringify(body) });
  } catch (e) {
    if (e.name === 'AbortError') throw e;
    throw new ApiError(0, usual[0]);
  }
  if (r.ok) return r;
  let text = '';
  if (r.status < 500) {
    text = await r.text().catch(() => '');
    try {
      const j = JSON.parse(text);
      text = typeof j === 'string' ? j : j.detail ?? Object.values(j.errors ?? {}).flat()[0] ?? j.Message ?? j.message ?? '';
    } catch { if (/^\s*</.test(text)) text = ''; }
  }
  if (r.status === 401 && !login) dispatchEvent(new Event('signedout'));
  throw new ApiError(r.status, String(text).slice(0, 500) || usual[r.status] || `Der Server antwortet mit ${r.status}.`);
}

async function json(method, path, options) {
  const r = await request(method, path, options);
  const t = await r.text();
  return t ? JSON.parse(t) : null;
}

export const api = {
  get: (path, query, signal) => json('GET', path, { query, signal }),
  post: (path, body, query) => json('POST', path, { body, query }),
  del: (path, query) => json('DELETE', path, { query }),
  text: async (path, query, signal) => (await request('GET', path, { query, signal })).text(),
  send: (path, body, type) => json('POST', path, { body, type }),
};

// Welche Anmeldung gilt: die eigene oder die der Web-Oberfläche im selben Browser.
export function findToken() {
  const saved = localStorage.getItem(own);
  if (saved) return { token: saved, borrowed: false };
  if (sessionStorage.getItem(own + '_other')) return null; // ausdrücklich mit einem anderen Konto
  try {
    const s = JSON.parse(localStorage.getItem('jellyfin_credentials') ?? '{}').Servers?.find((x) => x.Id === session.info?.Id && x.AccessToken);
    if (s) return { token: s.AccessToken, borrowed: true };
  } catch { /* fremder Inhalt */ }
  return null;
}

export async function signIn(name, password) {
  const r = await json('POST', 'Users/AuthenticateByName', { login: true, body: { Username: name, Pw: password } });
  if (!r.User?.Policy?.IsAdministrator) {
    session.token = r.AccessToken;
    await api.post('Sessions/Logout').catch(() => {});
    session.token = '';
    throw new ApiError(403, 'Dieses Konto darf den Server nicht verwalten.');
  }
  localStorage.setItem(own, r.AccessToken);
}

// Die eingeschalteten SSO-Anbieter und die Adresse, unter der man sich dort anmeldet. Zurück geht es auf die Seite, die gerade offen ist;
// die Anmeldung legt internal/auth/ssopage.go unter denselben Namen ab.
export const ssoProviders = () => api.get('sso/OID/GetNames').then((l) => (Array.isArray(l) ? l : []), () => []);
export const ssoStart = (name) => href('sso/OID/start/' + encodeURIComponent(name), { manage: true });
export const ssoReturn = () => sessionStorage.setItem(own + '_back', location.href);

export async function signOut() {
  if (session.borrowed) sessionStorage.setItem(own + '_other', '1'); // die Web-Oberfläche bleibt angemeldet
  else {
    await api.post('Sessions/Logout').catch(() => {});
    localStorage.removeItem(own);
  }
  forget();
}

export function forget() {
  if (!session.borrowed) localStorage.removeItem(own);
  session.token = '';
  session.user = null;
}

// ---- Schreibweisen ----

const number = new Intl.NumberFormat('de-DE');
const one = new Intl.NumberFormat('de-DE', { maximumFractionDigits: 1 });
const full = new Intl.DateTimeFormat('de-DE', { dateStyle: 'medium', timeStyle: 'short' });
const daily = new Intl.DateTimeFormat('de-DE', { dateStyle: 'medium' });

export const fmt = {
  num: (n) => number.format(n ?? 0),
  dec: (n) => one.format(n ?? 0),
  pct: (n) => one.format(n ?? 0) + ' %',
  bytes(n) {
    let i = 0;
    for (n = Math.max(0, n ?? 0); n >= 1000 && i < 5; i++) n /= 1024;
    return (n >= 100 || i === 0 ? number.format(Math.round(n)) : one.format(n)) + ' ' + ['B', 'KB', 'MB', 'GB', 'TB', 'PB'][i];
  },
  bits(bytes) { const m = (bytes ?? 0) * 8 / 1e6; return (m >= 10 ? number.format(Math.round(m)) : one.format(m)) + ' Mbit/s'; },
  dur(s) {
    s = Math.round(s ?? 0);
    if (s < 60) return s + ' Sek.';
    const m = Math.round(s / 60);
    if (m < 60) return m + ' Min.';
    const hours = Math.floor(m / 60);
    return hours >= 10 || m % 60 === 0 ? number.format(Math.round(m / 60)) + ' Std.' : `${hours} Std. ${m % 60} Min.`;
  },
  short(s) { const m = Math.round((s ?? 0) / 60); return m >= 60 && m < 600 ? `${Math.floor(m / 60)}:${String(m % 60).padStart(2, '0')} Std.` : fmt.dur(s); },
  clock(ticks) {
    const s = Math.floor((ticks ?? 0) / 1e7), m = Math.floor(s / 60);
    return (m >= 60 ? Math.floor(m / 60) + ':' + String(m % 60).padStart(2, '0') : m) + ':' + String(s % 60).padStart(2, '0');
  },
  date: (d) => { const x = new Date(d); return !d || x.getFullYear() < 1970 ? '–' : full.format(x); },
  day: (d) => { const x = new Date(d); return !d || x.getFullYear() < 1970 ? '–' : daily.format(x); },
  ago(d) {
    const x = new Date(d);
    if (!d || x.getFullYear() < 1970) return 'nie';
    const s = (Date.now() - x) / 1000;
    if (s < 60) return 'gerade eben';
    if (s < 3600) return `vor ${Math.floor(s / 60)} Min.`;
    if (s < 86400) return `vor ${Math.floor(s / 3600)} Std.`;
    if (s < 86400 * 2) return 'gestern';
    if (s < 86400 * 30) return `vor ${Math.floor(s / 86400)} Tagen`;
    return daily.format(x);
  },
  count: (n, eins, viele) => `${number.format(n ?? 0)} ${n === 1 ? eins : viele}`,
};

// Dieselbe Stelle in der Mediathek
export const inLibrary = (id) => href('web/').href + '#/details?id=' + id;

export const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;

// ---- Hinweise und Rückfragen ----

export function toast(text, kind = 'good') {
  let box = document.querySelector('.toasts');
  if (!box) document.body.append(box = h('div', { class: 'toasts', role: 'status', 'aria-live': 'polite' }));
  // Über offenen Dialogen liegt nur, was selbst in der obersten Ebene ist.
  if (box.showPopover) { box.popover = 'manual'; if (box.matches(':popover-open')) box.hidePopover(); box.showPopover(); }
  const t = h('div', { class: 'toast ' + kind }, icon(kind === 'good' ? 'check' : 'warn'), h('span', {}, text),
    h('button', { class: 'ghost small', 'aria-label': 'Schließen', onclick: () => collapse(t) }, icon('close')));
  box.append(t);
  setTimeout(() => collapse(t), kind === 'good' ? 4000 : 9000);
}

export const failed = (e) => { if (e?.name !== 'AbortError') { toast(e?.message || 'Das hat nicht geklappt.', 'bad'); if (!(e instanceof ApiError)) console.error(e); } };

// Knopf, der während seiner Arbeit gesperrt ist und Fehler anzeigt.
export function button(text, run, { kind = '', sym, title, small, type = 'button' } = {}) {
  const b = h('button', { type, class: [kind, small && 'small', !text && 'square'].filter(Boolean).join(' '), title, 'aria-label': text ? null : title }, sym && icon(sym), text && h('span', {}, text));
  if (run) b.addEventListener('click', async (e) => {
    if (b.classList.contains('busy')) return;
    b.classList.add('busy');
    try { await run(e); } catch (x) { failed(x); } finally { b.classList.remove('busy'); }
  });
  return b;
}

// more ist der Knopf „⋯“ für alle, die nicht auf die Idee mit dem Rechtsklick kommen.
export const more = (menu, title = 'Mehr') => h('button', { type: 'button', class: 'ghost small square', 'data-more': true, 'aria-haspopup': 'menu', 'aria-label': title, title, menu }, icon('more'));

// dialog zeigt ein Fenster; body und actions bekommen close(wert). Ergebnis ist der übergebene Wert, sonst undefined.
export function dialog({ title, body, actions, wide }) {
  return new Promise((resolve) => {
    let value;
    const close = (v) => { value = v; d.close(); };
    const d = h('dialog', { class: wide ? 'wide' : '', 'aria-label': title });
    const form = h('form', { method: 'dialog', onsubmit: (e) => e.preventDefault() },
      h('header', {}, h('h2', {}, title), button('', () => close(), { kind: 'ghost', sym: 'close', title: 'Schließen' })),
      h('div', { class: 'dialog-body' }, body(close)),
      h('footer', {}, actions(close)));
    d.append(form);
    d.addEventListener('close', () => { vanish(d); resolve(value); });
    document.body.append(d);
    d.showModal();
  });
}

export function ask(title, text, { ok = 'OK', danger, type } = {}) {
  let input;
  return dialog({
    title,
    body: () => [text.split('\n').map((t) => h('p', {}, t)), type && h('label', { class: 'stack' }, h('span', {}, `Zur Bestätigung „${type}“ eingeben`), input = h('input', { type: 'text', autocomplete: 'off' }))],
    actions: (close) => [button('Abbrechen', () => close(false)), button(ok, () => {
      if (type && input.value.trim() !== type) { input.focus(); throw new Error('Die Eingabe stimmt nicht überein.'); }
      close(true);
    }, { kind: danger ? 'danger' : 'primary' })],
  });
}

export function enter(title, label, value = '', { ok = 'Speichern', help, area } = {}) {
  let input;
  return dialog({
    title,
    body: () => h('label', { class: 'stack' }, h('span', {}, label), input = h(area ? 'textarea' : 'input', { type: area ? null : 'text', rows: area ? 4 : null, value, autocomplete: 'off', autofocus: true }), help && h('small', {}, help)),
    actions: (close) => [button('Abbrechen', () => close()), button(ok, () => {
      if (!input.value.trim()) { input.focus(); throw new Error('Hier fehlt noch eine Eingabe.'); }
      close(input.value.trim());
    }, { kind: 'primary', type: 'submit' })],
  });
}

export async function copy(text) {
  try { await navigator.clipboard.writeText(text); } catch { // ohne HTTPS gibt es die Zwischenablage nicht
    const t = h('textarea', { value: text, class: 'offscreen' });
    (document.querySelector('dialog[open]') ?? document.body).append(t);
    t.select();
    const done = document.execCommand('copy');
    t.remove();
    if (!done) throw new Error('Kopieren geht in diesem Browser nicht.');
  }
  toast('Kopiert.');
}

export function save(name, text, type = 'text/plain') {
  const url = URL.createObjectURL(new Blob([text], { type }));
  h('a', { href: url, download: name }).click();
  setTimeout(() => URL.revokeObjectURL(url), 10000);
}

// ---- Bausteine ----

export const card = (title, { sub, actions, id, menu, cls = '' } = {}, ...children) => h('section', { class: 'card ' + cls, id, menu },
  (title || actions) && h('header', {}, h('div', {}, h('h2', {}, title), sub && h('p', {}, sub)), actions && h('div', { class: 'actions' }, actions)), children);

export const badge = (text, kind = '', sym) => h('span', { class: 'badge ' + kind }, sym && icon(sym), text);

export const empty = (title, text, action) => h('div', { class: 'empty' }, h('strong', {}, title), text && h('p', {}, text), action);

// Tabelle: columns = [{ name, value(row) → Text oder Element, num, opt (schmal ausgeblendet), sort, asc }]
// sort ist der Schlüssel der geltenden Spalte, mit „-“ davor umgekehrt; asc heißt, die gewöhnliche Richtung steigt (Namen), sonst steht das Größte oben.
// menu(zeile) liefert die Einträge des Kontextmenüs einer Zeile.
// Auf schmalen Bildschirmen wird jede Zeile zu einem Eintrag mit beschrifteten Werten, mit plain bleibt es beim seitlichen Rollen.
export function table(columns, rows, { sort = '', onsort, row: click, menu, caption, plain } = {}) {
  const by = sort.replace('-', ''), back = sort.startsWith('-');
  const head = (c) => {
    const on = c.sort && c.sort === by, up = !!c.asc !== back;
    return h('th', { scope: 'col', class: [c.num && 'num', c.opt && 'opt'].filter(Boolean).join(' '), 'aria-sort': on ? (up ? 'ascending' : 'descending') : null },
      c.sort && onsort ? h('button', { class: 'sort', type: 'button', 'data-hold': 'sort-' + c.sort, onclick: () => onsort(on && !back ? '-' + c.sort : c.sort) }, c.name, on && icon(up ? 'up' : 'down')) : c.name);
  };
  return h('div', { class: 'scroll' }, h('table', { class: plain ? null : 'entries' }, caption && h('caption', { class: 'offscreen' }, caption),
    h('thead', {}, h('tr', {}, columns.map(head))),
    h('tbody', {}, rows.map((r) => h('tr', { class: click ? 'click' : '', menu: menu && (() => menu(r)), onclick: click && ((e) => { if (!e.target.closest('button,a,input')) click(r); }) },
      columns.map((c) => h('td', { 'data-label': c.name || null, class: [c.num && 'num', c.opt && 'opt'].filter(Boolean).join(' ') }, c.value(r))))))));
}

// Zeilen je Seite; die Wahl gilt für alle Listen in diesem Browser.
const sizes = [25, 50, 100, 200];
const perPage = () => { const n = Number(localStorage.getItem('instant_admin_rows')); return sizes.includes(n) ? n : 50; };

// pager zeigt, wo man steht, und blättert mit go(seite). all ist die Zahl ohne Filter, size eine feste Seitengröße.
export function pager(page, total, go, { all = total, size, unit = ['Eintrag', 'Einträge', 'Einträgen'] } = {}) {
  if (!total) return null;
  const n = size ?? perPage(), last = Math.ceil(total / n), start = (page - 1) * n;
  const where = last > 1 ? `${fmt.num(start + 1)}–${fmt.num(Math.min(total, start + n))} von ${fmt.num(total)}${all > total ? `, insgesamt ${fmt.num(all)}` : ''}` : all > total ? `${fmt.num(total)} von ${fmt.count(all, unit[0], unit[2] ?? unit[1])}` : fmt.count(total, unit[0], unit[1]);
  const near = [1, page - 1, page, page + 1, last].filter((p, i, l) => p >= 1 && p <= last && l.indexOf(p) === i).sort((a, b) => a - b);
  const numbers = near.flatMap((p, i) => { const gap = p - (near[i - 1] ?? p); return gap === 2 ? [p - 1, p] : gap > 2 ? [null, p] : [p]; });
  const step = (p, text, hold) => h('button', { type: 'button', 'data-hold': hold, disabled: p < 1 || p > last, onclick: () => go(p) }, text);
  return h('nav', { class: 'pager', 'aria-label': 'Seiten' }, h('span', { role: 'status' }, where),
    !size && total > sizes[0] && choose('Einträge je Seite', sizes.map((x) => [String(x), `${x} je Seite`]), String(n), (v) => { localStorage.setItem('instant_admin_rows', v); return go(Math.floor(start / Number(v)) + 1); }, { 'data-hold': 'rows' }),
    last > 1 && h('div', {}, step(page - 1, 'Zurück', 'prev'), numbers.map((p) => (p ? h('button', { type: 'button', class: 'number', 'data-hold': 'page-' + p, 'aria-label': 'Seite ' + p, 'aria-current': p === page ? 'page' : null, onclick: () => go(p) }, fmt.num(p)) : h('span', { class: 'number' }, '…'))), step(page + 1, 'Weiter', 'next')));
}

// ---- Listen mit Filtern und Seiten ----

export function choose(label, options, value, change, more) {
  const e = h('select', { 'aria-label': label, onchange: () => change(e.value), ...more }, options.map(([v, t]) => h('option', { value: v }, t)));
  e.value = value;
  if (e.selectedIndex < 0) e.selectedIndex = 0;
  return e;
}

export function segment(label, options, value, change) {
  const box = h('div', { class: 'segment', role: 'group', 'aria-label': label }, options.map(([v, t]) => h('button', { type: 'button', 'aria-pressed': String(v === value), onclick: () => { box.set(v); change(v); } }, t)));
  box.set = (value) => options.forEach(([v], i) => box.children[i].setAttribute('aria-pressed', String(v === value)));
  return box;
}

// swap tauscht den Inhalt aus. Wer mit der Tastatur auf „Weiter“ oder einem Spaltenkopf steht, steht danach wieder dort.
export function swap(box, ...content) {
  const at = box.contains(document.activeElement) ? document.activeElement : null, hold = at?.dataset.hold;
  box.replaceChildren(...content.filter(Boolean));
  if (!hold) return;
  const e = [...box.querySelectorAll('[data-hold]')].find((x) => x.dataset.hold === hold && !x.disabled) ?? (at.closest('.pager') && box.querySelector('.pager button:not(:disabled)'));
  e?.focus({ preventScroll: true });
}

// Verschiedene Werte einer Spalte als Auswahl.
export const values = (get, none) => (rows) => [['', none], ...[...new Set(rows.map(get).filter(Boolean))].sort((a, b) => String(a).localeCompare(String(b), 'de', { numeric: true })).map((v) => [String(v), String(v)])];

// listing ist eine Liste mit Suche, Auswahl, Ordnung und Seiten. Alles davon steht in der Adresse, damit Neuladen und Zurück dieselbe Stelle zeigen.
//   rows                 alle Einträge, gefiltert wird hier; oder load(abfrage) → { Items, TotalRecordCount } für eine Seite vom Server
//   search, text(row)    Beschriftung der Suche und der durchsuchte Text
//   filters              [{ key, name, options: [[wert, text]] oder (rows) => …, test(row, wert), value (Vorgabe), segment }]; der erste Wert heißt „alles“
//   sorts                [[schlüssel, name, vergleich]], der erste gilt; mit cards steht die Wahl in der Zeile statt in den Spaltenköpfen
//   draw(rows, order)    Inhalt; order = { sort, onsort } für table
//   none                 was statt einer leeren Liste dasteht
//   key                  Vorsatz in der Adresse, wenn eine Seite mehrere Listen hat
//   lead, tail           weitere Bedienelemente vor und nach den Filtern; frame umgibt Inhalt und Seiten
export function listing(ctx, { rows, load, search, text = String, filters = [], sorts = [], cards, draw, none = 'Nichts vorhanden', key = '', lead, tail, frame = (...x) => card('', {}, ...x) }) {
  filters = filters.filter(Boolean);
  const first = { search: '', ...Object.fromEntries(filters.map((f) => [f.key, f.value ?? ''])), sort: sorts[0]?.[0] ?? '', page: 1 }, s = { ...first };
  const asked = new URL(location).searchParams;
  for (const k in s) if (asked.has(key + k)) s[k] = asked.get(key + k);
  s.page = Math.max(1, Math.floor(Number(s.page)) || 1);
  if (!sorts.some(([k]) => k === s.sort.replace('-', ''))) s.sort = first.sort;

  const options = (f) => (typeof f.options === 'function' ? f.options(rows ?? []) : f.options);
  const active = () => ['search', ...filters.map((f) => f.key)].some((k) => s[k] !== first[k]);
  const keep = () => {
    if (ctx.signal.aborted) return; // die Adresse gehört schon einer anderen Seite
    const u = new URL(location);
    for (const k in s) if (s[k] === first[k]) u.searchParams.delete(key + k); else u.searchParams.set(key + k, s[k]);
    if (u.href !== location.href) history.replaceState(null, '', u);
  };
  const set = (more) => { Object.assign(s, { page: 1 }, more); return run(); };
  const go = async (page) => {
    await set({ page });
    if (el.getBoundingClientRect().top < 0) el.scrollIntoView();
  };

  const find = search && h('input', { type: 'search', placeholder: search, 'aria-label': search, value: s.search, oninput: debounce(() => set({ search: find.value.trim() }), load ? 250 : 120) });
  const make = (f) => {
    const l = options(f), open = typeof f.options === 'function' && !rows; // was es zur Wahl gibt, steht erst mit den Einträgen fest
    if (!open && !l.some(([v]) => v === s[f.key])) s[f.key] = first[f.key];
    f.known = open ? '' : JSON.stringify(l);
    return (f.segment ? segment : choose)(f.name, l, s[f.key], (v) => set({ [f.key]: v }));
  };
  const controls = filters.map(make);
  const order = cards && sorts.length > 1 && choose('Sortierung', sorts.map(([k, n]) => [k, n]), s.sort, (v) => set({ sort: v }));
  const reset = () => {
    for (const k of ['search', ...filters.map((f) => f.key)]) s[k] = first[k];
    if (find) find.value = '';
    filters.forEach((f, i) => { if (f.segment) controls[i].set(s[f.key]); else controls[i].value = s[f.key]; });
    (find || controls[0])?.focus();
    return set();
  };
  const clear = button('Filter zurücksetzen', reset, { kind: 'ghost', sym: 'close' });
  // Auf dem Handy klappt dieser Knopf die Auswahlfelder auf.
  const label = h('span', {}, 'Filter'), fold = h('button', { type: 'button', class: 'fold', 'aria-expanded': 'false', onclick: () => fold.setAttribute('aria-expanded', String(bar.classList.toggle('open'))) }, icon('list'), label);
  const bar = h('div', { class: 'filters' }, lead, controls.filter((_, i) => filters[i].segment), find, filters.filter((f) => !f.segment).length + !!order > 1 && fold, controls.filter((_, i) => !filters[i].segment), order, clear, tail), box = h('div', { class: 'live-view' });
  const el = h('div', { class: 'listing' }, bar, box);

  const query = () => ({ ...Object.fromEntries(['search', ...filters.map((f) => f.key)].map((k) => [k, s[k]])), sortBy: s.sort.replace('-', ''), reverse: s.sort.startsWith('-') || null });
  const pick = () => {
    const words = s.search.toLowerCase().split(/\s+/).filter(Boolean), by = sorts.find(([k]) => k === s.sort.replace('-', ''))?.[2];
    const l = rows.filter((r) => { const t = words.length ? text(r).toLowerCase() : ''; return words.every((w) => t.includes(w)) && filters.every((f) => s[f.key] === '' || f.test(r, s[f.key])); });
    if (by) l.sort(by);
    if (s.sort.startsWith('-')) l.reverse();
    return l;
  };
  let turn = 0;
  const run = async () => {
    const mine = ++turn, n = perPage();
    let items, total, note;
    if (rows) {
      const l = pick();
      s.page = Math.min(s.page, Math.max(1, Math.ceil(l.length / n)));
      total = l.length;
      items = l.slice((s.page - 1) * n, s.page * n);
    } else {
      box.style.opacity = box.childElementCount ? '.55' : '';
      try {
        const r = await load({ ...query(), startIndex: (s.page - 1) * n, limit: n });
        if (mine !== turn) return;
        ({ Items: items, TotalRecordCount: total, note } = r);
        const last = Math.max(1, Math.ceil(total / n));
        if (s.page > last) { s.page = last; return run(); }
      } catch (e) {
        if (e.name !== 'AbortError' && mine === turn) { box.style.opacity = ''; swap(box, frame(empty('Das ließ sich nicht laden.', e.message, button('Noch einmal', run)))); }
        return;
      }
      box.style.opacity = '';
    }
    keep();
    clear.hidden = !active();
    const chosen = filters.filter((f) => !f.segment && s[f.key] !== first[f.key]).length;
    label.textContent = chosen ? `Filter (${chosen})` : 'Filter';
    bar.hidden = !lead && !tail && !active() && !!rows && rows.length < 2;
    if (total) swap(box, frame(note, draw(items, { sort: s.sort, onsort: (v) => set({ sort: v }) }), pager(s.page, total, go, { all: rows?.length })));
    else if (active()) swap(box, frame(empty('Nichts gefunden', 'Mit diesen Filtern bleibt nichts übrig.', button('Filter zurücksetzen', reset))));
    else swap(box, frame(typeof none === 'string' ? empty(none) : none));
  };
  // Neue Einträge zeigen, ohne Filter und Seite zu verlieren.
  const show = (l) => {
    rows = l;
    filters.forEach((f, i) => {
      if (typeof f.options !== 'function' || JSON.stringify(options(f)) === f.known) return;
      const e = make(f);
      controls[i].replaceWith(e);
      controls[i] = e;
    });
    return run();
  };
  if (rows) run();
  return { el, run: () => set(), again: run, show, query, matches: () => (rows ? pick() : []) };
}

// Bild mit Ersatz, wenn es keins gibt.
export function picture(src, sym, cls = 'poster') {
  const box = h('span', { class: cls }, icon(sym));
  if (src) {
    const i = h('img', { src: String(src), alt: '', loading: 'lazy', onerror: () => i.remove() });
    box.append(i);
  }
  return box;
}

// Unter welchem Namen ein Benutzer erscheint: dem aus LDAP oder SSO, sonst dem zum Anmelden.
export const label = (u) => u?.DisplayName || u?.Name || '';

export const poster = (id, sym, cls) => picture(id && !/^0+$/.test(id) ? href(`Items/${id}/Images/Primary`, { maxHeight: 180, quality: 90 }) : null, sym, cls);
export const avatar = (u) => picture(u.PrimaryImageTag ? href('UserImage', { userId: u.Id, tag: u.PrimaryImageTag, maxHeight: 96 }) : null, 'users', 'avatar');

export function debounce(run, ms = 250) {
  let t;
  return (...a) => { clearTimeout(t); t = setTimeout(() => run(...a), ms); };
}

// poll ruft run sofort und danach regelmäßig auf, solange die Seite sichtbar und offen ist.
export function poll(signal, ms, run) {
  let timer;
  const tick = async () => {
    clearTimeout(timer);
    if (signal.aborted) return;
    if (!document.hidden) try { await run(signal); } catch (e) { if (e.name !== 'AbortError' && !(e instanceof ApiError)) console.error(e); }
    if (!signal.aborted) timer = setTimeout(tick, ms);
  };
  const wake = () => { if (!document.hidden) tick(); };
  document.addEventListener('visibilitychange', wake, { signal });
  signal.addEventListener('abort', () => clearTimeout(timer));
  return tick();
}
