// Wiedergabestatistik: Überblick, Titel, Benutzer, Verlauf und was nie jemand gesehen hat.
import { api, ask, avatar, badge, button, card, choose, empty, fmt, h, icon, inLibrary, label, listing, poster, save, segment, table, toast, zone } from './core.js';
import { appear } from './motion.js';
import { chartCard, columns, heat, methodName, ranks, series, shares } from './charts.js';

const kinds = { Movie: 'film', Series: 'tv', Episode: 'tv', Audio: 'music', MusicAlbum: 'music', MusicVideo: 'music', AudioBook: 'music' };
const tabs = [['', 'Überblick'], ['titles', 'Titel'], ['users', 'Benutzer'], ['history', 'Verlauf'], ['untouched', 'Nie gesehen']];
const spans = [[7, '7 Tage'], [30, '30 Tage'], [90, '90 Tage'], [365, '1 Jahr'], [0, 'Alles']];
const kept = 'instant_admin_stats';
const day = new Intl.DateTimeFormat('de-DE', { day: 'numeric', month: 'numeric' }), long = new Intl.DateTimeFormat('de-DE', { weekday: 'short', day: 'numeric', month: 'long', year: 'numeric' }), month = new Intl.DateTimeFormat('de-DE', { month: 'short', year: '2-digit' });

export const episode = (x) => (x.Season !== undefined && x.Episode !== undefined ? `S${x.Season} F${x.Episode}` : '');
const reasons = {
  ContainerNotSupported: 'Dateiformat', VideoCodecNotSupported: 'Videoformat', AudioCodecNotSupported: 'Tonformat', SubtitleCodecNotSupported: 'Untertitel einbrennen', ContainerBitrateExceedsLimit: 'Datenrate zu hoch',
  VideoBitrateNotSupported: 'Datenrate des Videos', AudioChannelsNotSupported: 'Anzahl der Tonkanäle', VideoRangeTypeNotSupported: 'HDR-Format', VideoLevelNotSupported: 'Videostufe', VideoProfileNotSupported: 'Videoprofil', VideoBitDepthNotSupported: 'Farbtiefe',
  AudioBitrateNotSupported: 'Datenrate des Tons', RefFramesNotSupported: 'Referenzbilder', AnamorphicVideoNotSupported: 'Anamorphes Bild', InterlacedVideoNotSupported: 'Zeilensprung', DirectPlayError: 'Fehler bei direkter Wiedergabe', SecondaryAudioNotSupported: 'Weitere Tonspur',
  VideoResolutionNotSupported: 'Auflösung', AudioProfileNotSupported: 'Tonprofil', AudioSampleRateNotSupported: 'Abtastrate', VideoFramerateNotSupported: 'Bildrate', VideoCodecTagNotSupported: 'Kennung des Videoformats', StreamCountExceedsLimit: 'Anzahl der Spuren',
};

// Gemeinsame Filterzeile; die Wahl gilt für alle Reiter und bleibt für die Sitzung.
function filters(ctx, { kind = true, user = true } = {}, users) {
  const state = { days: 30, kind: '', userId: '', ...JSON.parse(sessionStorage.getItem(kept) ?? '{}') }, own = ['days', 'kind', 'userId'];
  for (const k of own) if (ctx.query[k] !== undefined) state[k] = k === 'days' ? Number(ctx.query[k]) : ctx.query[k];
  const store = () => sessionStorage.setItem(kept, JSON.stringify(Object.fromEntries(own.map((k) => [k, state[k]]))));
  store();
  let changed = () => {};
  const set = (k, v) => {
    state[k] = v;
    store();
    const u = new URL(location); // was in der Adresse stand, gilt nur bis zur ersten eigenen Wahl
    for (const k of own) u.searchParams.delete(k);
    history.replaceState(null, '', u);
    changed();
  };
  const who = user && choose('Benutzer', [['', 'Alle Benutzer'], ...users.map((u) => [u.Id, label(u)])], state.userId, (v) => set('userId', v));
  if (who) state.userId = who.value;
  const period = segment('Zeitraum', spans, state.days, (v) => set('days', v));
  const parts = [period, kind && segment('Art', [['', 'Alles'], ['movies', 'Filme'], ['series', 'Serien'], ['music', 'Musik']], state.kind, (v) => set('kind', v)), who];
  return { parts, period, on: (f) => { changed = f; }, query: () => ({ days: state.days, kind: kind ? state.kind : '', userId: user ? state.userId : '', timeZone: zone }), state };
}

// view lädt neu, wenn sich etwas ändert, und lässt das alte Bild solange abgeblendet stehen.
function view(ctx, load) {
  const box = h('div', { class: 'live-view' });
  let turn = 0;
  const run = async () => {
    const mine = ++turn;
    box.style.opacity = box.childElementCount ? '.55' : '';
    try {
      const e = await load();
      const first = !box.childElementCount;
      if (mine === turn) { box.replaceChildren(e); if (first) appear(box); }
    } catch (e) {
      if (e.name !== 'AbortError' && mine === turn) box.replaceChildren(empty('Das ließ sich nicht laden.', e.message, button('Noch einmal', run)));
    }
    if (mine === turn) box.style.opacity = '';
  };
  return { box, run };
}

function change(now, before) {
  if (!before) return 'im gewählten Zeitraum';
  const d = Math.round((now - before) / before * 100);
  if (!d) return 'wie im Zeitraum davor';
  return h('span', { class: d > 0 ? 'up' : 'down' }, `${d > 0 ? '+' : '−'}${fmt.num(Math.abs(d))} % `, h('span', { class: 'muted' }, 'zum Zeitraum davor'));
}

const link = (x) => (/^0*$/.test(x.Id ?? '') ? null : 'stats/title/' + x.Id);
export const outcome = (x) => [x.Finished ? `${fmt.num(x.Finished)}× zu Ende` : null, x.Open ? `${fmt.num(x.Open)}× angebrochen` : null].filter(Boolean).join(', ') || 'Ausgang unbekannt';

const orNone = (x, n) => (x.Finished || x.Open ? fmt.num(n) : h('span', { class: 'muted', title: 'Ausgang unbekannt' }, '–'));

async function overview(ctx, users) {
  const f = filters(ctx, {}, users);
  const v = view(ctx, async () => {
    const o = await api.get('Instant/Stats/Overview', f.query(), ctx.signal), t = o.Totals, p = o.Previous;
    if (!t.Plays) return card('', {}, empty('In diesem Zeitraum wurde nichts gesehen', o.Since ? `Die Aufzeichnung reicht zurück bis ${fmt.day(o.Since)}. Vielleicht hilft ein längerer Zeitraum.` : 'Aufgezeichnet wird ab jetzt: Sobald jemand etwas ansieht, erscheint es hier.'));
    const sets = ['Movies', 'Episodes', 'Music', 'Other'].filter((k) => o.Buckets.some((b) => b[k]));
    const label = { day: (d) => [day.format(d), long.format(d)], week: (d) => [day.format(d), 'Woche ab ' + long.format(d)], month: (d) => [month.format(d), month.format(d)] }[o.Unit];
    const all = columns('Gesehene Zeit', o.Buckets.map((b) => { const [a, c] = label(new Date(b.Date + 'T00:00')); return { label: a, title: c, plays: b.Plays, values: sets.map((k) => b[k]) }; }), sets.map((k) => series[k]), 'time',
      { height: 260, note: (d) => [[null, 'Wiedergaben', fmt.num(d.plays)]] });
    const done = t.Finished + t.Open, narrow = o.Reasons.length ? 'third' : 'half';
    const top = (title, l, sym, sub) => l.length > 0 && card(title, { cls: 'half', sub }, ranks(l.map((x) => ({ name: x.Name, href: x.Kind === 'MusicAlbum' ? null : link(x), value: sub ? x.Seconds : x.Plays, text: sub ? fmt.dur(x.Seconds) : fmt.count(x.Plays, 'Wiedergabe', 'Wiedergaben'),
      image: sym && poster(x.Id, sym), sub: `${fmt.count(x.Viewers, 'Zuschauer', 'Zuschauer')} · ${outcome(x)}` }))));
    return h('div', {}, h('div', { class: 'tiles' },
      [['Gesehene Zeit', fmt.dur(t.Seconds), change(t.Seconds, p?.Seconds)], ['Wiedergaben', fmt.num(t.Plays), change(t.Plays, p?.Plays)], ['Aktive Benutzer', fmt.num(t.Viewers), change(t.Viewers, p?.Viewers)],
        ['Verschiedene Titel', fmt.num(t.Titles), change(t.Titles, p?.Titles)], ['Zu Ende gesehen', done ? fmt.pct(Math.round(t.Finished / done * 100)) : '–', done ? `${fmt.num(t.Finished)} von ${fmt.num(done)}, ${fmt.num(t.Open)} angebrochen` : 'noch nicht bekannt']]
        .map(([n, b, s]) => h('div', { class: 'tile' }, h('span', {}, n), h('b', {}, b), h('small', {}, s)))),
    chartCard('Gesehene Zeit', { day: 'je Tag', week: 'je Woche', month: 'je Monat' }[o.Unit], all),
    h('div', { class: 'grid' }, top('Beliebteste Filme', o.MovieRows, 'film'), top('Meistgesehene Serien', o.SeriesRows, 'tv', 'nach Zeit'),
      chartCard('Wann geschaut wird', 'Wochentag und Uhrzeit', heat('Gesehene Zeit nach Wochentag und Stunde', o.Hours), 'half'),
      o.UserRows.length > 0 && !f.state.userId && card('Aktivste Benutzer', { cls: 'half', sub: 'nach Zeit' }, ranks(o.UserRows.map((x) => ({ name: x.Name, href: users.some((u) => u.Id === x.Id) ? 'stats/users/' + x.Id : null, value: x.Seconds, text: fmt.dur(x.Seconds), image: avatar(users.find((u) => u.Id === x.Id) ?? {}), sub: `${fmt.count(x.Plays, 'Wiedergabe', 'Wiedergaben')} · ${outcome(x)}` })))),
      o.Methods.length > 0 && card('Wiedergabeweg', { cls: narrow, sub: 'Anteil der Wiedergaben' }, shares(o.Methods)),
      o.Reasons.length > 0 && card('Gründe für Umwandlungen', { cls: narrow }, ranks(o.Reasons.slice(0, 6).map((x) => ({ name: reasons[x.Name] ?? x.Name, value: x.Plays, text: fmt.num(x.Plays) })))),
      o.Clients.length > 0 && card('Programme', { cls: narrow, sub: 'nach Wiedergaben' }, ranks(o.Clients.slice(0, 6).map((x) => ({ name: x.Name, value: x.Plays, text: fmt.num(x.Plays) })))),
      o.Albums.length > 0 && top('Meistgehörte Alben', o.Albums, 'music')),
    o.Since && h('p', { class: 'muted', style: { 'margin-top': '1rem' } }, `Aufzeichnung seit ${fmt.day(o.Since)}. „Angebrochen“ heißt: begonnen und im gewählten Zeitraum nicht zu Ende gesehen. Titel ohne bekannte Länge, etwa inzwischen gelöschte, zählen dabei nicht mit. `, h('a', { href: 'settings/stats' }, 'Aufzeichnung einstellen')));
  });
  f.on(v.run);
  await v.run();
  return h('div', {}, h('div', { class: 'filters' }, f.parts), v.box);
}

const cell = (s) => { s = String(s ?? ''); if (/^[=+\-@\t\r]/.test(s)) s = "'" + s; return /[";\n]/.test(s) ? '"' + s.replaceAll('"', '""') + '"' : s; }; // führende =+-@ führt Excel sonst aus
async function csv(name, head, path, query, row) {
  const l = [head];
  for (let start = 0, total = 1; start < total && start < 200000; start += 1000) {
    const r = await api.get(path, { ...query, startIndex: start, limit: 1000 });
    total = r.TotalRecordCount;
    l.push(...r.Items.map(row));
  }
  save(name + '-' + new Date().toISOString().slice(0, 10) + '.csv', '\ufeff' + l.map((r) => r.map(cell).join(';')).join('\r\n'), 'text/csv');
  toast(`${fmt.count(l.length - 1, 'Zeile', 'Zeilen')} gespeichert.`);
}

async function titles(ctx, users, group) {
  const people = group === 'users', what = [['movies', 'Filme'], ['series', 'Serien'], ['music', 'Musik']];
  const f = filters(ctx, { kind: people, user: !people }, users);
  const query = () => ({ ...f.query(), ...(people ? {} : { kind: '' }), ...l.query(), ...(people ? { group: 'users' } : {}) });
  const l = listing(ctx, {
    lead: f.parts, search: people ? 'Benutzer suchen' : 'Titel suchen', load: (q) => api.get('Instant/Stats/Titles', { ...query(), ...q }, ctx.signal),
    filters: [!people && { key: 'group', name: 'Art', segment: true, options: what, value: f.state.kind || 'movies' }],
    sorts: [people ? ['seconds'] : ['plays'], ['plays'], ['seconds'], ['name'], ['viewers'], ['finished'], ['open'], ['last']],
    none: empty('Nichts gefunden', 'In diesem Zeitraum gibt es dazu keine Wiedergaben.'),
    draw: (rows, order) => table([{ name: people ? 'Benutzer' : 'Titel', sort: 'name', asc: true, value: (x) => h('div', { class: 'title' }, people ? avatar(users.find((u) => u.Id === x.Id) ?? {}) : poster(x.Id, kinds[x.Kind] ?? 'film'), h('div', {}, (people ? users.some((u) => u.Id === x.Id) : x.Kind !== 'MusicAlbum' && link(x)) ? h('a', { href: people ? 'stats/users/' + x.Id : link(x) }, x.Name) : h('b', {}, x.Name))) },
      { name: 'Wiedergaben', num: true, sort: 'plays', value: (x) => fmt.num(x.Plays) }, people ? { name: 'Titel', num: true, opt: true, value: (x) => fmt.num(x.Titles) } : { name: 'Zuschauer', num: true, sort: 'viewers', value: (x) => fmt.num(x.Viewers) },
      { name: 'Zu Ende', num: true, sort: 'finished', value: (x) => orNone(x, x.Finished) }, { name: 'Angebrochen', num: true, sort: 'open', value: (x) => orNone(x, x.Open) },
      { name: 'Zeit', num: true, sort: 'seconds', value: (x) => fmt.dur(x.Seconds) }, { name: 'Zuletzt', num: true, opt: true, sort: 'last', value: (x) => h('span', { title: fmt.date(x.Last) }, fmt.ago(x.Last)) }], rows, { ...order, menu: (x) => (people ? users.some((u) => u.Id === x.Id) && userMenu(x) : itemMenu(x.Id, x.Name, x.Kind)) || [], caption: people ? 'Benutzer' : 'Titel' }),
    tail: button('CSV', () => csv(people ? 'benutzer' : 'titel', [people ? 'Benutzer' : 'Titel', 'Wiedergaben', 'Zuschauer', 'Titel', 'Zu Ende', 'Angebrochen', 'Minuten', 'Zuletzt'], 'Instant/Stats/Titles', query(),
      (x) => [x.Name, x.Plays, x.Viewers, x.Titles, x.Finished, x.Open, Math.round(x.Seconds / 60), fmt.date(x.Last)]), { sym: 'download', title: 'Als CSV speichern' }),
  });
  f.on(l.run);
  await l.again();
  return l.el;
}

const state = (x) => {
  if (x.IsCompleted) return badge('zu Ende', 'good', 'check');
  if (!x.RunTimeTicks) return h('span', { class: 'badge', title: 'Der Titel ist nicht mehr da, seine Länge ist nicht bekannt.' }, 'unbekannt');
  return badge(`bis ${fmt.pct(Math.min(100, Math.round(x.PositionTicks / x.RunTimeTicks * 100)))}`, 'warn');
};

// Kontextmenüs für Titel und Benutzer, wo immer sie in der Statistik stehen
const itemMenu = (id, name, kind) => [name, kind !== 'MusicAlbum' && link({ Id: id }) && { name: 'Statistik', sym: 'chart', href: link({ Id: id }) }, link({ Id: id }) && kind !== 'MusicAlbum' && { name: 'Angaben bearbeiten', sym: 'edit', href: 'media/' + id }, link({ Id: id }) && { name: 'In der Mediathek öffnen', sym: 'out', href: inLibrary(id), blank: true }];
const userMenu = (x) => [x.Name, { name: 'Statistik', sym: 'chart', href: 'stats/users/' + x.Id }, { name: 'Konto', sym: 'edit', href: 'users/' + x.Id }, { name: 'Rechte', sym: 'key', href: `users/${x.Id}/rechte` }];

function historyTable(l, order, { user = true, title = true, removed } = {}) {
  const remove = async (x) => {
    if (!await ask('Eintrag löschen?', `Die Wiedergabe von „${x.Name}“ verschwindet aus der Statistik. Der Gesehen-Status in der Mediathek bleibt.`, { ok: 'Löschen', danger: true })) return;
    await api.del('Instant/Stats/History/' + x.Id);
    removed();
  };
  const menu = (x) => { const [name, ...rest] = itemMenu(x.Kind === 'Episode' && !/^0+$/.test(x.SeriesId) ? x.SeriesId : x.ItemId, x.SeriesName && x.Kind === 'Episode' ? x.SeriesName : x.Name, x.Kind); return [name, title && rest, user && x.UserName && { name: `Statistik von ${x.UserName}`, sym: 'users', href: 'stats/users/' + x.UserId, line: title }, removed && { name: 'Aus der Statistik löschen …', sym: 'trash', danger: true, line: true, run: () => remove(x) }]; };
  return table([title && { name: 'Titel', value: (x) => h('div', { class: 'title' }, poster(x.Kind === 'Episode' && !/^0+$/.test(x.SeriesId) ? x.SeriesId : x.ItemId, kinds[x.Kind] ?? 'film'), h('div', {}, h('a', { href: 'stats/title/' + (x.Kind === 'Episode' && !/^0+$/.test(x.SeriesId) ? x.SeriesId : x.ItemId) }, x.SeriesName && x.Kind === 'Episode' ? x.SeriesName : x.Name),
    x.SeriesName && h('small', {}, x.Kind === 'Episode' ? [episode(x), x.Name].filter(Boolean).join(' · ') : x.SeriesName))) },
  user && { name: 'Benutzer', value: (x) => x.UserName || h('span', { class: 'muted' }, 'Gelöschter Benutzer') }, { name: 'Wann', sort: 'date', value: (x) => h('span', { title: 'bis ' + fmt.date(x.DateEnded) }, fmt.date(x.DateStarted)) },
  { name: 'Gesehen', num: true, value: (x) => fmt.dur(x.Seconds) }, { name: 'Stand', value: state },
  { name: 'Gerät', opt: true, value: (x) => h('div', {}, x.Device || '–', h('small', { style: { display: 'block' }, title: x.Detail }, [x.Client, methodName(x.Method)].filter(Boolean).join(' · '))) },
  removed && { name: '', value: (x) => button('', () => remove(x), { sym: 'trash', title: 'Aus der Statistik löschen', kind: 'ghost', small: true }) }].filter(Boolean), l, { ...order, menu, caption: 'Wiedergaben' });
}

const outcomes = [['', 'Zu Ende oder nicht'], ['finished', 'Zu Ende'], ['open', 'Angebrochen'], ['unknown', 'Unbekannt']];

// Verlauf mit eigenen Filtern; query liefert, worum es auf der Seite geht.
async function historyView(ctx, query, { user = true, title = true, users, none = 'In diesem Zeitraum gibt es keine Wiedergaben.', ...more } = {}) {
  const clients = await api.get('Instant/Stats/Clients', null, ctx.signal);
  const l = listing(ctx, {
    search: title && 'Titel suchen', none: empty('Nichts gefunden', none), sorts: [['date']], ...more,
    filters: [users && { key: 'userId', name: 'Benutzer', options: [['', 'Alle Benutzer'], ...users.map((u) => [u.Id, label(u)])] }, { key: 'outcome', name: 'Stand', options: outcomes },
      { key: 'method', name: 'Weg', options: [['', 'Alle Wege'], ...['DirectPlay', 'DirectStream', 'Transcode'].map((m) => [m, methodName(m)])] },
      clients.length > 1 && { key: 'client', name: 'Programm', options: [['', 'Alle Programme'], ...clients.map((c) => [c, c])] }],
    load: (q) => api.get('Instant/Stats/History', { ...q, ...query(), ...(users ? { userId: q.userId } : {}) }, ctx.signal),
    draw: (rows, order) => historyTable(rows, order, { user, title, removed: () => l.again() }),
  });
  return l;
}

async function history_(ctx, users) {
  const f = filters(ctx, {}, users);
  const l = await historyView(ctx, f.query, { lead: f.parts, tail: button('CSV', () => csv('verlauf', ['Beginn', 'Ende', 'Benutzer', 'Art', 'Serie', 'Staffel', 'Folge', 'Titel', 'Minuten gesehen', 'Prozent', 'Zu Ende', 'Programm', 'Gerät', 'Weg', 'Einzelheiten'], 'Instant/Stats/History', { ...l.query(), ...f.query() },
    (x) => [fmt.date(x.DateStarted), fmt.date(x.DateEnded), x.UserName, x.Kind, x.SeriesName, x.Season, x.Episode, x.Name, Math.round(x.Seconds / 60), x.RunTimeTicks ? Math.min(100, Math.round(x.PositionTicks / x.RunTimeTicks * 100)) : '', x.IsCompleted ? 'ja' : x.RunTimeTicks ? 'nein' : 'unbekannt', x.Client, x.Device, methodName(x.Method), x.Detail]), { sym: 'download', title: 'Als CSV speichern' }) });
  f.on(l.run);
  await l.again();
  return l.el;
}

async function untouched(ctx) {
  const l = listing(ctx, {
    search: 'Titel suchen', filters: [{ key: 'kind', name: 'Art', segment: true, options: [['movies', 'Filme'], ['series', 'Serien']], value: 'movies' }], sorts: [['size'], ['name'], ['created']],
    load: async (q) => {
      const r = await api.get('Instant/Stats/Untouched', q, ctx.signal), films = q.kind === 'movies';
      return { ...r, note: h('header', {}, h('div', {}, h('h2', {}, fmt.count(r.TotalRecordCount, films ? 'Film' : 'Serie', films ? 'Filme' : 'Serien') + ' hat noch niemand angefangen'), h('p', {}, `Zusammen ${fmt.bytes(r.TotalSize)}. Gezählt wird auch, was vor der Aufzeichnung gesehen wurde.`))) };
    },
    none: empty('Nichts gefunden', 'Alles wurde schon einmal angefangen.'),
    draw: (rows, order) => { const films = l.query().kind === 'movies'; return table([{ name: 'Titel', sort: 'name', asc: true, value: (x) => h('div', { class: 'title' }, poster(x.Id, films ? 'film' : 'tv'), h('div', {}, h('a', { href: inLibrary(x.Id) }, x.Name), h('small', {}, x.Year))) }, !films && { name: 'Folgen', num: true, value: (x) => fmt.num(x.Files) },
      { name: 'Hinzugefügt', num: true, sort: 'created', asc: true, value: (x) => fmt.day(x.DateCreated) }, { name: 'Größe', num: true, sort: 'size', value: (x) => (x.Size ? fmt.bytes(x.Size) : '–') }].filter(Boolean), rows, { ...order, menu: (x) => [x.Name, { name: 'Angaben bearbeiten', sym: 'edit', href: 'media/' + x.Id }, { name: 'In der Mediathek öffnen', sym: 'out', href: inLibrary(x.Id), blank: true }] }); },
  });
  await l.again();
  return l.el;
}

const newest = (a, b) => new Date(b.Last) - new Date(a.Last), byName = (a, b) => a.Name.localeCompare(b.Name, 'de', { numeric: true });
const plain = (...x) => h('div', {}, ...x);
const test = (x, v) => (v === 'finished' ? x.Finished > 0 : v === 'open' ? x.Open > 0 : !x.Finished && !x.Open);

// Wer einen Titel gesehen hat.
const viewers = (ctx, rows, users, isSeries) => listing(ctx, {
  key: 'viewers.', rows, search: 'Benutzer suchen', text: (x) => x.Name, frame: plain, filters: [{ key: 'outcome', name: 'Stand', options: outcomes, test }], sorts: [['last', '', newest], ['name', '', byName], ['seconds', '', (a, b) => b.Seconds - a.Seconds]],
  draw: (l, order) => table([{ name: 'Benutzer', sort: 'name', asc: true, value: (x) => h('div', { class: 'title' }, avatar(users.find((u) => u.Id === x.Id) ?? {}), h('b', {}, x.Name)) }, { name: 'Zuletzt', num: true, sort: 'last', value: (x) => h('span', { title: fmt.date(x.Last) }, fmt.ago(x.Last)) }, { name: 'Zeit', num: true, sort: 'seconds', value: (x) => fmt.dur(x.Seconds) },
    isSeries ? { name: 'Folgen', num: true, value: (x) => (x.Finished || x.Open ? `${fmt.num(x.Finished)} zu Ende, ${fmt.num(x.Open)} offen` : orNone(x)) } : { name: 'Stand', value: (x) => (x.Finished ? badge('zu Ende', 'good', 'check') : x.Open ? h('div', { class: 'progress' }, h('div', { class: 'meter' }, h('i', { style: { width: x.Progress + '%' } })), h('small', {}, `angebrochen bei ${x.Progress} %`)) : badge('unbekannt')) }], l, order),
});

const episodes = (ctx, rows) => {
  const seasons = [...new Set(rows.map((x) => x.Season).filter((n) => n !== undefined && n !== null))].sort((a, b) => a - b), more = (k) => (a, b) => b[k] - a[k];
  return listing(ctx, {
    key: 'episodes.', rows, search: 'Folge suchen', text: (x) => x.Name + ' ' + episode(x), frame: plain, sorts: [['order', '', () => 0], ['plays', '', more('Plays')], ['viewers', '', more('Viewers')], ['finished', '', more('Finished')], ['open', '', more('Open')], ['seconds', '', more('Seconds')]],
    filters: [seasons.length > 1 && { key: 'season', name: 'Staffel', options: [['', 'Alle Staffeln'], ...seasons.map((n) => [String(n), n ? 'Staffel ' + n : 'Extras'])], test: (x, v) => String(x.Season) === v }, { key: 'outcome', name: 'Stand', options: outcomes, test }],
    draw: (l, order) => table([{ name: 'Folge', sort: 'order', asc: true, value: (x) => h('div', {}, h('a', { href: 'stats/title/' + x.Id }, x.Name), h('small', { style: { display: 'block' } }, episode(x))) }, { name: 'Wiedergaben', num: true, sort: 'plays', value: (x) => fmt.num(x.Plays) }, { name: 'Zuschauer', num: true, sort: 'viewers', value: (x) => fmt.num(x.Viewers) },
      { name: 'Zu Ende', num: true, sort: 'finished', value: (x) => orNone(x, x.Finished) }, { name: 'Angebrochen', num: true, sort: 'open', value: (x) => orNone(x, x.Open) }, { name: 'Zeit', num: true, opt: true, sort: 'seconds', value: (x) => fmt.dur(x.Seconds) }], l, order),
  });
};

async function title(ctx, users, id) {
  const f = filters(ctx, { kind: false, user: false }, users);
  if (ctx.query.days === undefined) { f.state.days = 0; f.period.set(0); }
  const q = () => ({ days: f.state.days, timeZone: zone });
  const v = view(ctx, async () => {
    let t;
    try { t = await api.get('Instant/Stats/Titles/' + id, q(), ctx.signal); } catch (e) {
      if (e.status !== 404) throw e;
      const x = await api.get('Items/' + id, null, ctx.signal).catch(() => null);
      if (x) ctx.title(x.Name, { back: ['stats/titles', 'Titel'] });
      return card('', {}, empty('Keine Wiedergaben', 'Diesen Titel hat im gewählten Zeitraum niemand gesehen.'));
    }
    const isSeries = t.Kind === 'Series';
    ctx.title(t.Name, { back: ['stats/titles', 'Titel'], actions: h('a', { class: 'button', href: inLibrary(id) }, icon('out'), 'In der Mediathek') });
    const list = await historyView(ctx, () => ({ ...q(), itemId: isSeries ? '' : id, seriesId: isSeries ? id : '' }), { key: 'history.', title: isSeries, users, frame: plain });
    list.again();
    const stops = t.Stops.some(Boolean) && columns('Wo abgebrochen wurde', t.Stops.map((n, i) => ({ label: `${i * 10}%`, title: `Zwischen ${i * 10} und ${i * 10 + 10} %`, values: [n] })), [{ name: 'Angebrochen', color: 'var(--c1)' }], 'count', { height: 190 });
    const known = t.Known;
    return h('div', {}, h('div', { class: 'tiles' }, [['Wiedergaben', fmt.num(t.Plays), 'zuletzt ' + fmt.ago(t.Last)], ['Zuschauer', fmt.num(t.Viewers.length), isSeries ? fmt.count(t.Titles, 'Folge', 'Folgen') + ' gesehen' : ' '], ['Zu Ende gesehen', fmt.num(t.Finished), isSeries ? 'Folgen, je Benutzer gezählt' : `von ${fmt.count(t.Finished + t.Open, 'Benutzer', 'Benutzern')}`],
      ['Angebrochen', fmt.num(t.Open), isSeries ? 'Folgen, je Benutzer gezählt' : 'begonnen, nicht beendet'], ['Gesehene Zeit', fmt.dur(t.Seconds), ' ']].map(([n, b, s]) => h('div', { class: 'tile' }, h('span', {}, n), h('b', {}, b), h('small', {}, s)))),
    h('div', { class: 'grid' }, card('Wer hat es gesehen?', { cls: stops ? 'half' : '' }, viewers(ctx, t.Viewers, users, isSeries).el),
    stops && chartCard('Wo abgebrochen wurde', 'Weiteste Stelle derer, die nicht zu Ende gesehen haben', stops, 'half')),
    isSeries && card('Folgen', {}, episodes(ctx, t.Episodes).el),
    !isSeries && (known.Played || known.Started) > 0 && h('p', { class: 'muted', style: { margin: '1rem 0' } }, `Laut Mediathek über alle Zeit, auch vor der Aufzeichnung: bei ${fmt.count(known.Played, 'Benutzer', 'Benutzern')} als gesehen vermerkt, bei ${fmt.num(known.Started)} angefangen.`),
    card('Verlauf', {}, list.el));
  });
  ctx.title('Titel', { back: ['stats/titles', 'Titel'] });
  f.on(v.run);
  await v.run();
  return h('div', {}, h('div', { class: 'filters' }, f.parts), v.box);
}

async function person(ctx, users, id) {
  const u = users.find((x) => x.Id === id);
  sessionStorage.setItem(kept, JSON.stringify({ ...JSON.parse(sessionStorage.getItem(kept) ?? '{}'), userId: '' }));
  ctx.query.userId = id;
  const e = await overview(ctx, users);
  sessionStorage.setItem(kept, JSON.stringify({ ...JSON.parse(sessionStorage.getItem(kept) ?? '{}'), userId: '' })); // die Wahl gilt nur auf dieser Seite
  e.querySelector('.filters select')?.remove();
  const list = await historyView(ctx, () => ({ userId: id, timeZone: zone }), { key: 'history.', user: false, none: 'Noch keine Wiedergaben.', frame: plain });
  list.again();
  e.append(h('div', { style: { 'margin-top': '1rem' } }, card('Verlauf', {}, list.el)));
  ctx.title(u?.Name ?? 'Gelöschter Benutzer', { back: ['stats/users', 'Benutzer'], actions: u && h('a', { class: 'button', href: 'users/' + id }, icon('edit'), 'Konto bearbeiten') });
  return e;
}

export default async function (ctx) {
  const [tab = '', id] = ctx.rest;
  const users = (await api.get('Users', null, ctx.signal)).sort((a, b) => a.Name.localeCompare(b.Name, 'de'));
  if (tab === 'title' && id) return title(ctx, users, id);
  if (tab === 'users' && id) return person(ctx, users, id);
  ctx.title('Statistik', { actions: h('a', { class: 'button', href: 'settings/stats' }, icon('gear'), 'Aufzeichnung') });
  const run = { '': () => overview(ctx, users), titles: () => titles(ctx, users), users: () => titles(ctx, users, 'users'), history: () => history_(ctx, users), untouched: () => untouched(ctx) }[tab];
  if (!run) return empty('Diese Seite gibt es nicht.');
  return h('div', {}, h('nav', { class: 'tabs', 'aria-label': 'Statistik' }, tabs.map(([p, n]) => h('a', { href: 'stats' + (p && '/' + p), 'aria-current': p === tab ? 'page' : null }, n))), await run());
}
