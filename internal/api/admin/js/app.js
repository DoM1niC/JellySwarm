// Gerüst: Anmeldung, Menü, Wege und Suche. Jede Seite ist ein Modul mit einer Funktion, die ein Element liefert.
import { api, avatar, button, dialog, failed, findToken, fmt, forget, h, href, icon, label, root, session, signIn, signOut, ssoProviders, ssoReturn, ssoStart, toast, ask, ApiError } from './core.js';
import { hideTip } from './charts.js';
import { installMenus } from './menu.js';
import { appear, blend, forgetGlide, glide, vanish } from './motion.js';
import { installSelects } from './select.js';
import { index as settingsIndex, pages as settingsPages } from './settings.js';

const menu = [
  { path: '', name: 'Übersicht', sym: 'home', load: () => import('./overview.js') },
  { path: 'stats', name: 'Statistik', sym: 'chart', load: () => import('./stats.js') },
  { title: 'Verwalten' },
  { path: 'users', name: 'Benutzer', sym: 'users', load: () => import('./users.js') },
  { path: 'libraries', name: 'Bibliotheken', sym: 'folder', load: () => import('./libraries.js') },
  { path: 'media', name: 'Filme und Serien', sym: 'film', load: () => import('./media.js') },
  { path: 'livetv', name: 'Live-TV', sym: 'tv', load: () => import('./livetv.js') },
  { path: 'reports', name: 'Meldungen', sym: 'flag', load: () => import('./reports.js'), count: true },
  { path: 'devices', name: 'Geräte', sym: 'device', load: () => import('./manage.js'), page: 'devices' },
  { path: 'servers', name: 'Verbundene Server', sym: 'link', load: () => import('./servers.js') },
  { title: 'Server' },
  { path: 'settings', name: 'Einstellungen', sym: 'gear', load: () => import('./settings.js') },
  { path: 'tasks', name: 'Aufgaben', sym: 'clock', load: () => import('./manage.js'), page: 'tasks' },
  { path: 'logs', name: 'Protokolle', sym: 'list', load: () => import('./manage.js'), page: 'logs' },
  { path: 'keys', name: 'API-Schlüssel', sym: 'key', load: () => import('./manage.js'), page: 'keys' },
  { path: 'backups', name: 'Sicherungen', sym: 'archive', load: () => import('./manage.js'), page: 'backups' },
  { path: 'system', name: 'System', sym: 'server', load: () => import('./manage.js'), page: 'system' },
];

const app = document.getElementById('app');
let current = null; // laufende Seite: { abort, guard }
let shell = null;

const route = () => location.pathname.slice(root.pathname.length).replace(/\/+$/, '').split('/').map((x) => { try { return decodeURIComponent(x); } catch { return x; } });
let place = location.href;
let shown = null; // zuletzt gezeigter Weg

export async function go(path, { replace, force } = {}) {
  const u = new URL(path, root);
  if (!force && !(await leave())) return;
  history[replace ? 'replaceState' : 'pushState'](null, '', u);
  await show();
}

async function leave() {
  if (!current?.ctx.guard?.()) return true;
  const ok = await ask('Änderungen verwerfen?', 'Auf dieser Seite gibt es Änderungen, die noch nicht gespeichert sind.', { ok: 'Verwerfen', danger: true });
  if (ok) current.ctx.guard = null;
  return ok;
}

async function show() {
  if (!shell) return;
  hideTip();
  place = location.href;
  const [first, ...rest] = route();
  const m = menu.find((x) => x.path === first && !x.title);
  current?.abort.abort();
  const abort = new AbortController();
  const ctx = { rest, query: Object.fromEntries(new URL(location).searchParams), signal: abort.signal, go, field: location.hash.slice(1), reload: show, page: m?.page };
  const mine = current = { abort, ctx, m };
  for (const a of shell.nav.querySelectorAll('a')) {
    if (a.dataset.path === first) a.setAttribute('aria-current', 'page'); else a.removeAttribute('aria-current');
  }
  glide(shell.nav, 'menu');
  document.body.classList.remove('menu-open');
  const main = h('div', { class: 'page' });
  const head = h('header', { class: 'page-head' }, h('h1', {}, m?.name ?? 'Nicht gefunden'), h('div', { class: 'actions' }));
  ctx.title = (t, { sub, actions, back } = {}) => {
    document.title = t + ' · Verwaltung';
    head.replaceChildren(h('div', {}, back && h('a', { class: 'back', href: back[0] }, icon('right'), back[1]), h('h1', {}, t), sub && h('p', {}, sub)), h('div', { class: 'actions' }, actions ?? []));
  };
  ctx.title(m?.name ?? 'Nicht gefunden');
  shell.main.classList.add('loading');
  try {
    const content = m ? await (await m.load()).default(ctx) : h('div', { class: 'empty' }, h('strong', {}, 'Diese Seite gibt es nicht.'), h('a', { href: './' }, 'Zur Übersicht'));
    if (current !== mine) return;
    main.append(head, content);
  } catch (e) {
    if (current !== mine || e.name === 'AbortError') return;
    if (!(e instanceof ApiError)) console.error(e);
    main.append(head, h('div', { class: 'empty' }, icon('warn'), h('strong', {}, 'Das ließ sich nicht laden.'), h('p', {}, e.message), button('Noch einmal', show)));
  } finally {
    if (current === mine) shell.main.classList.remove('loading');
  }
  shell.main.replaceChildren(main);
  const before = shown?.split('/')[0], path = [first, ...rest].join('/');
  for (const nav of main.querySelectorAll('.tabs, .subnav')) {
    if (before !== first) forgetGlide(nav.className);
    glide(nav, nav.className);
  }
  if (path !== shown) appear(before === first ? main.querySelector('.settings') ?? main : main); // nicht nach jedem Speichern
  shown = path;
  if (!ctx.field) scrollTo(0, 0);
  if (Date.now() - counted > 60000) countReports().catch(() => {});
}

// Wie viele Meldungen noch offen sind, steht im Menü.
let counted = 0;
async function countReports() {
  counted = Date.now();
  const e = shell?.nav.querySelector('.count');
  if (!e) return;
  const n = (await api.get('Instant/Reports', { status: 'open', limit: 1 })).TotalRecordCount;
  e.textContent = n > 99 ? '99+' : n;
  e.title = fmt.count(n, 'offene Meldung', 'offene Meldungen');
  e.hidden = !n;
}
addEventListener('reports', () => countReports().catch(() => {}));

// ---- Suche ----

function palette() {
  if (document.querySelector('dialog.palette[open]')) return;
  const all = [...menu.filter((m) => !m.title).map((m) => ({ name: m.name, sub: 'Seite', sym: m.sym, to: m.path })),
    ...['titles:Titel', 'users:Benutzer', 'history:Verlauf', 'untouched:Nie gesehen'].map((x) => { const [p, n] = x.split(':'); return { name: 'Statistik: ' + n, sub: 'Seite', sym: 'chart', to: 'stats/' + p }; }),
    ...settingsPages.map((p) => ({ name: p.name, sub: 'Einstellungen', sym: p.sym ?? 'gear', to: 'settings/' + p.id })), ...settingsIndex()];
  const list = h('ul', { role: 'listbox', id: 'treffer' });
  let hits = [], at = 0;
  const open = (x) => { d.close(); if (x) go(x.to || './').catch(failed); };
  const draw = () => {
    const t = input.value.toLowerCase().split(/\s+/).filter(Boolean);
    hits = all.filter((x) => t.every((w) => (x.name + ' ' + x.sub + ' ' + (x.more ?? '')).toLowerCase().includes(w)))
      .sort((a, b) => (t.length ? b.name.toLowerCase().startsWith(t[0]) - a.name.toLowerCase().startsWith(t[0]) : 0)).slice(0, 30);
    at = 0;
    list.replaceChildren(...hits.map((x, i) => h('li', { role: 'option', id: 'treffer' + i, onclick: () => open(x), onpointermove: () => mark(i) }, icon(x.sym), h('span', {}, x.name), h('small', {}, x.sub))));
    if (!hits.length) list.append(h('li', { class: 'muted' }, 'Nichts gefunden'));
    mark(0);
  };
  const mark = (i) => {
    at = i;
    [...list.children].forEach((e, n) => e.setAttribute('aria-selected', String(n === i)));
    input.setAttribute('aria-activedescendant', 'treffer' + i);
  };
  const input = h('input', { type: 'search', placeholder: 'Seite oder Einstellung suchen …', 'aria-label': 'Suchen', role: 'combobox', 'aria-expanded': 'true', 'aria-controls': 'treffer', oninput: () => draw(), onkeydown: (e) => {
    const d = { ArrowDown: 1, ArrowUp: -1 }[e.key];
    if (d && hits.length) { e.preventDefault(); mark((at + d + hits.length) % hits.length); list.children[at].scrollIntoView({ block: 'nearest' }); }
    if (e.key === 'Enter') { e.preventDefault(); open(hits[at]); }
  } });
  const d = h('dialog', { class: 'palette', 'aria-label': 'Suche', onclick: (e) => { if (e.target === d) d.close(); }, onclose: () => vanish(d) }, h('div', { class: 'palette-input' }, icon('search'), input), list);
  document.body.append(d);
  d.showModal();
  draw();
}

// ---- Rahmen ----

function theme(next) {
  if (next !== undefined) { if (next) localStorage.setItem('instant_admin_theme', next); else localStorage.removeItem('instant_admin_theme'); }
  const t = localStorage.getItem('instant_admin_theme') ?? '';
  if (t) document.documentElement.dataset.theme = t; else delete document.documentElement.dataset.theme;
  return t;
}
theme();

function frame() {
  const nav = h('nav', { 'aria-label': 'Hauptmenü' }, menu.map((m) => (m.title ? h('p', {}, m.title) : h('a', { href: m.path || './', 'data-path': m.path }, icon(m.sym), h('span', {}, m.name), m.count && h('b', { class: 'count', hidden: true })))));
  const main = h('main', { id: 'inhalt' });
  const look = h('select', { 'aria-label': 'Darstellung', onchange: () => blend(() => theme(look.value)) }, [['', 'Wie das System', 'device'], ['light', 'Hell', 'sun'], ['dark', 'Dunkel', 'moon']].map(([v, t, sym]) => h('option', { value: v, 'data-sym': sym }, t)));
  look.value = theme();
  const u = session.user;
  shell = { nav, main };
  app.replaceChildren(h('a', { class: 'skip', href: '#inhalt', onclick: (e) => { e.preventDefault(); main.tabIndex = -1; main.focus(); } }, 'Zum Inhalt'),
    h('aside', {}, h('div', { class: 'brand' }, h('img', { src: 'icon.svg', alt: '' }), h('div', {}, h('strong', {}, session.info.ServerName), h('small', {}, 'Verwaltung'))),
      h('button', { type: 'button', class: 'find', onclick: palette }, icon('search'), h('span', {}, 'Suchen'), h('kbd', {}, /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘ K' : 'Strg K')), nav,
      h('div', { class: 'aside-foot' }, h('a', { href: href('web/'), class: 'plain' }, icon('out'), h('span', {}, 'Zur Mediathek')), h('label', { class: 'plain' }, icon('sun'), look),
        h('div', { class: 'me' }, avatar(u), h('span', { title: u.Name }, label(u)), button('', async () => { if (await leave()) { await signOut(); login(); } }, { sym: 'exit', title: session.borrowed ? 'Anderes Konto' : 'Abmelden', kind: 'ghost', small: true })))),
    h('div', { class: 'scrim', onclick: () => document.body.classList.remove('menu-open') }),
    h('div', { class: 'body' }, h('header', { class: 'topbar' }, button('', () => document.body.classList.toggle('menu-open'), { sym: 'menu', title: 'Menü', kind: 'ghost' }), h('strong', {}, session.info.ServerName), button('', palette, { sym: 'search', title: 'Suchen', kind: 'ghost' })), main));
}

function login(note) {
  current?.abort.abort();
  current = shell = shown = null;
  counted = 0;
  document.title = 'Anmelden · Verwaltung';
  const name = h('input', { type: 'text', autocomplete: 'username', required: true, autofocus: true }), password = h('input', { type: 'password', autocomplete: 'current-password' });
  const send = button('Anmelden', null, { kind: 'primary', type: 'submit' });
  const error = h('p', { class: 'bad-text', role: 'alert' }, note), sso = h('div', { class: 'sso' });
  app.replaceChildren(h('div', { class: 'login' }, h('form', { class: 'card', onsubmit: async (e) => {
    e.preventDefault();
    send.disabled = true;
    error.textContent = '';
    try { await signIn(name.value, password.value); await start(); } catch (x) {
      error.textContent = x.status === 401 ? 'Benutzername oder Passwort stimmen nicht.' : x.message;
      send.disabled = false;
      password.select();
    }
  } }, h('img', { src: 'icon.svg', alt: '' }), h('h1', {}, session.info?.ServerName ?? 'Verwaltung'), h('p', { class: 'muted' }, 'Verwaltung – nur für Administratoren'), error,
    h('label', { class: 'stack' }, h('span', {}, 'Benutzername'), name), h('label', { class: 'stack' }, h('span', {}, 'Passwort'), password), send,
    sso, h('p', { class: 'muted' }, h('a', { href: href('web/'), onclick: () => sessionStorage.removeItem('instant_admin_other') }, 'Zur Mediathek')))));
  ssoProviders().then((l) => l.length && sso.replaceChildren(h('p', { class: 'or' }, 'oder'), ...l.map((n) => h('a', { class: 'button', href: ssoStart(n), onclick: ssoReturn }, `Mit ${n} anmelden`))));
}

async function start() {
  session.info ??= await api.get('System/Info/Public');
  const t = findToken();
  if (!t) return login();
  Object.assign(session, t);
  try {
    session.user = await api.get('Users/Me');
  } catch (e) {
    if (e.status !== 401 && e.status !== 403) throw e;
    forget();
    if (t.borrowed) sessionStorage.setItem('instant_admin_other', '1');
    return login();
  }
  if (!session.user.Policy?.IsAdministrator) {
    const n = session.user.Name;
    sessionStorage.setItem('instant_admin_other', '1');
    forget();
    return login(`„${n}“ darf den Server nicht verwalten. Bitte mit einem Administratorkonto anmelden.`);
  }
  frame();
  await show();
}

addEventListener('signedout', () => { if (shell) { forget(); if (session.borrowed) sessionStorage.setItem('instant_admin_other', '1'); login('Die Anmeldung ist abgelaufen. Bitte neu anmelden.'); } });
addEventListener('popstate', async () => {
  const to = location.href, from = place;
  if (!current?.ctx.guard?.()) return show();
  history.pushState(null, '', from); // stehen bleiben, bis entschieden ist
  if (await leave()) go(to, { replace: true, force: true });
});
addEventListener('beforeunload', (e) => { if (current?.ctx.guard?.()) e.preventDefault(); });
addEventListener('keydown', (e) => {
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k' && shell) { e.preventDefault(); palette(); }
  if (e.key === '/' && shell && !e.target.closest('input,textarea,select,dialog')) { e.preventDefault(); palette(); }
});
// Verweise innerhalb der Verwaltung ohne Neuladen
document.addEventListener('click', (e) => {
  const a = e.target.closest('a[href]');
  if (!a || e.defaultPrevented || e.button || e.ctrlKey || e.metaKey || e.shiftKey || a.target || a.download) return;
  const u = new URL(a.href);
  if (u.origin !== location.origin || !u.pathname.startsWith(root.pathname)) return;
  e.preventDefault();
  go(u.href).catch(failed);
});

installSelects();
installMenus();
addEventListener('resize', () => { for (const n of document.querySelectorAll('aside nav, .tabs, .subnav')) glide(n, n.className || 'menu'); });

(async function boot() {
  try { await start(); } catch (e) {
    console.error(e);
    app.replaceChildren(h('div', { class: 'boot' }, h('p', {}, e.message), button('Noch einmal', boot)));
  }
})();
