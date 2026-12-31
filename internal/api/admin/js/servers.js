// Verbundene Server: mit Schlüssel (JellySwarm untereinander) oder mit Benutzer und Passwort (Original-Jellyfin).
import { api, ask, badge, button, card, copy, dialog, empty, fmt, h, icon, listing, poll, toast } from './core.js';

const field = (label, input, help) => h('label', { class: 'stack' }, h('span', {}, label), input, help && h('small', {}, help));
const check = (label, input) => h('label', { class: 'check' }, input, label);
const box = (on) => h('input', { type: 'checkbox', checked: on });
const line = (value = '', more) => h('input', { type: 'text', value, autocomplete: 'off', spellcheck: 'false', ...more });

// Was der andere Server hier sehen soll
function offer(keys) {
  const url = line(keys.Url || new URL('..', document.baseURI).href.replace(/\/$/, ''), { type: 'url' }), group = box(true), all = box(true);
  const libs = keys.Libraries.map((l) => ({ ...l, on: box(true) }));
  const some = h('div', { class: 'checks', hidden: true }, libs.map((l) => check(l.Name, l.on)));
  all.addEventListener('change', () => { some.hidden = all.checked; });
  return { body: [field('Adresse dieses Servers', url, 'So, wie die anderen Server diesen erreichen.'), check('Alle Bibliotheken dieses Servers zeigen, auch künftige', all), some, h('div', {}, check('Alle Server untereinander verbinden', group), h('small', {}, 'Wer dazukommt, wird auch mit den übrigen Servern verbunden.'))],
    get: () => ({ Url: url.value.trim(), IsGroup: group.checked, Libraries: all.checked ? null : libs.filter((l) => l.on.checked).map((l) => l.Id) }) };
}

async function create(keys) {
  const o = offer(keys), hours = h('select', {}, [[1, '1 Stunde'], [24, '1 Tag'], [168, '1 Woche'], [720, '30 Tage']].map(([v, t]) => h('option', { value: v }, t)));
  hours.value = '24';
  const key = await dialog({ title: 'Schlüssel erstellen', wide: true, body: () => [o.body, field('Gültig', hours)], actions: (close) => [button('Abbrechen', () => close()), button('Erstellen', async () => close((await api.post('Instant/Keys', { ...o.get(), Hours: Number(hours.value) })).Key), { kind: 'primary' })] });
  if (key) await dialog({ title: 'Schlüssel', wide: true, body: () => [h('p', {}, 'Auf beliebig vielen anderen Servern einlösen. Er wird nur jetzt angezeigt; wer ihn hat, kann sich verbinden.'), h('textarea', { class: 'code', readonly: true, rows: 4, value: key, 'aria-label': 'Schlüssel' })], actions: (close) => [button('Schließen', () => close()), button('Kopieren', () => copy(key), { kind: 'primary', sym: 'copy' })] });
}

async function join(keys) {
  const o = offer(keys), key = h('textarea', { class: 'code', rows: 4, spellcheck: 'false', autofocus: true });
  const r = await dialog({ title: 'Schlüssel einlösen', wide: true, body: () => [field('Schlüssel vom anderen Server', key), o.body], actions: (close) => [button('Abbrechen', () => close()), button('Verbinden', async () => {
    if (!key.value.trim()) { key.focus(); throw new Error('Der Schlüssel fehlt.'); }
    close(await api.post('Instant/Join', { ...o.get(), Key: key.value.trim() }));
  }, { kind: 'primary' })] });
  if (r) await dialog({ title: 'Server verbinden', body: () => h('ul', { class: 'rows' }, r.map((x) => h('li', {}, h('div', {}, x.Name, (x.Error || x.Warning) && h('small', {}, x.Error || x.Warning)), badge(x.Error ? 'nicht verbunden' : 'verbunden', x.Error ? 'bad' : 'good', x.Error ? 'warn' : 'check')))), actions: (close) => button('Fertig', () => close(), { kind: 'primary' }) });
}

async function login(s) {
  const url = line(s?.Url, { type: 'url', placeholder: 'https://jellyfin.example.org' }), user = line(s?.UserName), password = h('input', { type: 'password', autocomplete: 'new-password' });
  return dialog({ title: s ? `Bei „${s.Name}“ neu anmelden` : 'Original-Jellyfin verbinden', body: () => [field('Adresse', url, 'So, wie dieser Server den anderen erreicht.'), field('Benutzer auf dem anderen Server', user, 'Am besten ein eigenes Konto ohne Verwaltungsrechte. Was es dort sehen darf, erscheint hier.'), field('Passwort', password, 'Wird nur zum Anmelden benutzt und nicht gespeichert.')],
    actions: (close) => [button('Abbrechen', () => close()), button('Verbinden', async () => { await api.post('Instant/Servers' + (s ? `/${s.Id}/Login` : ''), { Url: url.value.trim(), Username: user.value.trim(), Password: password.value }); close(true); }, { kind: 'primary', type: 'submit' })] });
}

async function edit(s) {
  const name = line(s.Name), url = line(s.Url, { type: 'url' }), open = line(s.PublicUrl, { type: 'url' }), on = box(s.IsEnabled);
  const mode = h('select', {}, [['auto', 'Automatisch: direkt, wenn das Gerät den anderen Server erreicht'], ['direct', 'Immer direkt vom anderen Server'], ['proxy', 'Immer durch diesen Server']].map(([v, t]) => h('option', { value: v }, t)));
  mode.value = s.Mode;
  const libs = s.Libraries.map((l) => ({ l, on: box(!l.IsHidden), title: line(l.Title, { placeholder: l.Name, 'aria-label': 'Name hier' }) }));
  return dialog({ title: s.Name, wide: true, body: () => [check('Eingeschaltet', on), field('Name', name), field('Adresse', url), field('Adresse für Geräte', open, 'Nur nötig, wenn sie den anderen Server anders erreichen als dieser hier.'), field('Wiedergabe', mode),
    h('div', { class: 'stack' }, h('span', {}, 'Bibliotheken und ihr Name hier'), libs.map((x) => h('div', { class: 'with' }, h('label', { class: 'check', style: { flex: '1' } }, x.on, x.l.Name), h('span', { style: { flex: '1' } }, x.title))))],
  actions: (close) => [button('Abbrechen', () => close()), button('Speichern', async () => {
    await api.post('Instant/Servers/' + s.Id, { Name: name.value.trim(), Url: url.value.trim(), PublicUrl: open.value.trim(), Mode: mode.value, Enabled: on.checked, Libraries: libs.map((x) => ({ Id: x.l.Id, Title: x.title.value.trim(), Hidden: !x.on.checked })) });
    close(true);
  }, { kind: 'primary', type: 'submit' })] });
}

export default async function (ctx) {
  let keys = await api.get('Instant/Keys', null, ctx.signal);
  const revoke = async (k) => { await api.del('Instant/Keys/' + k.Id); await drawKeys(); };
  const open = listing(ctx, {
    key: 'keys.', rows: keys.Keys, frame: (...x) => h('div', {}, ...x), none: h('p', { class: 'muted' }, 'Kein Schlüssel ist offen.'),
    filters: [{ key: 'state', name: 'Stand', options: [['', 'Eingelöst oder nicht'], ['used', 'Schon eingelöst'], ['new', 'Noch nicht eingelöst']], test: (k, v) => (v === 'used') === k.Uses > 0 }], cards: true,
    sorts: [['created', 'Neueste zuerst', (a, b) => new Date(b.DateCreated) - new Date(a.DateCreated)], ['expires', 'Läuft bald ab', (a, b) => new Date(a.DateExpires) - new Date(b.DateExpires)]],
    draw: (l) => h('ul', { class: 'rows' }, l.map((k) => h('li', { menu: () => [{ name: 'Zurückziehen', sym: 'trash', danger: true, run: () => revoke(k) }] }, icon('key'), h('div', {}, `Vom ${fmt.date(k.DateCreated)}`, h('small', {}, `gültig bis ${fmt.date(k.DateExpires)} · ${k.Uses ? fmt.num(k.Uses) + '-mal eingelöst' : 'noch nicht eingelöst'}`)), button('Zurückziehen', () => revoke(k), { small: true })))),
  });
  const rows = card('Offene Schlüssel', {}, open.el);
  const drawKeys = async () => { keys = await api.get('Instant/Keys', null, ctx.signal); open.show(keys.Keys); rows.hidden = !keys.Keys.length; };
  rows.hidden = !keys.Keys.length;
  const state = (s) => (s.LastError ? 'error' : s.IsEnabled ? 'on' : 'off');
  const sync = async (s) => { await api.post(`Instant/Servers/${s.Id}/Sync`); toast('Der Abgleich läuft.'); }, rework = async (s) => { if (await edit(s)) await draw(); }, again = async (s) => { if (await login(s)) await draw(); };
  const part = async (s) => {
    if (!await ask('Server trennen?', `Die Bibliotheken von „${s.Name}“ verschwinden hier. Was Benutzer gesehen und gemerkt haben, bleibt für eine spätere Verbindung erhalten.`, { ok: 'Trennen', danger: true })) return;
    await api.del('Instant/Servers/' + s.Id);
    await draw();
  };
  const acts = (s) => [s.Name, { name: 'Bearbeiten …', sym: 'edit', run: () => rework(s) }, { name: 'Abgleichen', sym: 'refresh', run: () => sync(s) }, !s.Access && { name: 'Neu anmelden …', sym: 'key', run: () => again(s) },
    s.Access && { name: 'Was er von hier sieht', sym: 'folder', href: `users/${s.Access.UserId}/bibliotheken` }, /^https?:/i.test(s.PublicUrl || s.Url) && { name: 'Seite des Servers öffnen', sym: 'out', href: s.PublicUrl || s.Url, blank: true, line: true },
    { name: 'Trennen …', sym: 'trash', danger: true, line: true, run: () => part(s) }];
  const list = listing(ctx, {
    search: 'Server oder Bibliothek suchen', text: (s) => [s.Name, s.Url, s.UserName, ...s.Libraries.map((x) => x.Title || x.Name)].join(' '), cards: true, frame: (...x) => h('div', { class: 'spaced' }, ...x),
    filters: [{ key: 'state', name: 'Stand', options: [['', 'Jeder Stand'], ['on', 'Verbunden'], ['error', 'Mit Fehler'], ['off', 'Ausgeschaltet']], test: (s, v) => state(s) === v }, { key: 'kind', name: 'Art', options: [['', 'Alle Server'], ['swarm', 'JellySwarm'], ['original', 'Original-Jellyfin']], test: (s, v) => !!s.IsInstant === (v === 'swarm') }],
    sorts: [['name', 'Nach Name', (a, b) => a.Name.localeCompare(b.Name, 'de', { numeric: true })], ['sync', 'Zuletzt abgeglichen', (a, b) => new Date(b.DateLastSync ?? 0) - new Date(a.DateLastSync ?? 0)]],
    none: card('', {}, empty('Noch kein Server verbunden', 'Die Bibliotheken eines verbundenen Servers erscheinen hier wie eigene. Die Dateien bleiben dort.')),
    draw: (l) => l.map((s) => card(s.Name, { sub: s.Url, menu: () => acts(s), actions: [button('Abgleichen', () => sync(s), { sym: 'refresh', small: true }), button('Bearbeiten', () => rework(s), { sym: 'edit', small: true }), !s.Access && button('Neu anmelden', () => again(s), { small: true }), button('', () => part(s), { sym: 'trash', title: 'Trennen', kind: 'danger', small: true })] },
    h('div', { class: 'badges' }, badge(s.LastError ? 'Fehler' : s.IsEnabled ? 'verbunden' : 'ausgeschaltet', s.LastError ? 'bad' : s.IsEnabled ? 'good' : 'warn', s.LastError ? 'warn' : 'check'), badge((s.IsInstant ? 'JellySwarm ' : 'Jellyfin ') + s.Version), badge(s.Access ? 'mit Schlüssel' : `als ${s.UserName}`), badge({ auto: 'Wiedergabe automatisch', direct: 'Wiedergabe direkt', proxy: 'Wiedergabe durch diesen Server' }[s.Mode] ?? s.Mode)),
    s.LastError && h('p', { class: 'bad-text', style: { 'margin-top': '.6rem' } }, s.LastError),
    h('p', { style: { 'margin-top': '.6rem' } }, s.Libraries.filter((x) => !x.IsHidden).map((x) => x.Title || x.Name).join(', ') || 'Keine Bibliothek sichtbar'),
    h('small', {}, s.DateLastSync ? 'zuletzt abgeglichen ' + fmt.ago(s.DateLastSync) : 'noch nicht abgeglichen', s.Access && [' · sieht von hier ', s.Access.AllLibraries ? 'alle Bibliotheken' : fmt.count(s.Access.Libraries.length, 'Bibliothek', 'Bibliotheken'), ' (', h('a', { href: `users/${s.Access.UserId}/bibliotheken` }, 'ändern'), ')']))),
  });
  const draw = async () => list.show(await api.get('Instant/Servers', null, ctx.signal));
  ctx.title('Verbundene Server', { actions: [button('Original-Jellyfin verbinden', async () => { if (await login()) { await draw(); } }), button('Schlüssel einlösen', async () => { await join(keys); await draw(); }), button('Schlüssel erstellen', async () => { await create(keys); await drawKeys(); }, { kind: 'primary', sym: 'key' })] });
  await poll(ctx.signal, 15000, async () => { if (!document.querySelector('dialog[open]')) await draw(); });
  return h('div', { class: 'spaced' }, list.el, rows);
}
