// Wiedergabestatistik: Überblick, Titel, Benutzer, Verlauf und was nie jemand gesehen hat.
import { api, ask, avatar, badge, button, card, debounce, empty, fmt, h, href, icon, pager, picture, poster, save, table, toast, zone } from './core.js';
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
function filters(ctx, { search, kind = true, user = true, period = true } = {}, users) {
  const state = { days: 30, kind: '', userId: '', ...JSON.parse(sessionStorage.getItem(kept) ?? '{}') };
  for (const k of ['days', 'kind', 'userId']) if (ctx.query[k] !== undefined) state[k] = k === 'days' ? Number(ctx.query[k]) : ctx.query[k];
  const store = () => sessionStorage.setItem(kept, JSON.stringify({ days: state.days, kind: state.kind, userId: state.userId }));
  store();
  let changed = () => {};
  const set = (k, v) => { state[k] = v; store(); if (Object.keys(ctx.query).length) history.replaceState(null, '', location.pathname); changed(); };
  const choice = (label, l, k) => {
    const box = h('div', { class: 'segment', role: 'group', 'aria-label': label }, l.map(([v, t]) => h('button', { type: 'button', 'aria-pressed': String(state[k] === v), onclick: (e) => {
      for (const b of box.children) b.setAttribute('aria-pressed', String(b === e.currentTarget));
      set(k, v);
    } }, t)));
    return box;
  };
  const who = h('select', { 'aria-label': 'Benutzer', onchange: () => set('userId', who.value) }, h('option', { value: '' }, 'Alle Benutzer'), users.map((u) => h('option', { value: u.Id }, u.Name)));
  who.value = state.userId;
  if (who.selectedIndex < 0) { who.value = ''; state.userId = ''; }
  const find = search && h('input', { type: 'search', placeholder: search, 'aria-label': search, oninput: debounce(() => { state.search = find.value; changed(); }) });
  const bar = h('div', { class: 'filters' }, period && choice('Zeitraum', spans, 'days'), kind && choice('Art', [['', 'Alles'], ['movies', 'Filme'], ['series', 'Serien'], ['music', 'Musik']], 'kind'), user && who, find);
  return { bar, on: (f) => { changed = f; }, query: () => ({ days: period ? state.days : 0, kind: kind ? state.kind : '', userId: user ? state.userId : '', search: state.search, timeZone: zone }), state };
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
      if (mine === turn) box.replaceChildren(e);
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

const webItem = (id) => href('web/').href + '#/details?id=' + id;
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
  return h('div', {}, f.bar, v.box);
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
  const people = group === 'users';
  const f = filters(ctx, { search: people ? null : 'Titel suchen', kind: people, user: !people }, users);
  let what = people ? 'users' : f.state.kind || 'movies', sort = people ? 'seconds' : 'plays', start = 0;
  const query = () => { const q = f.query(); return people ? { ...q, group: 'users', sortBy: sort } : { ...q, kind: '', group: what, sortBy: sort }; };
  const v = view(ctx, async () => {
    const r = await api.get('Instant/Stats/Titles', { ...query(), startIndex: start, limit: 50 }, ctx.signal);
    if (!r.TotalRecordCount) return card('', {}, empty('Nichts gefunden', 'In diesem Zeitraum gibt es dazu keine Wiedergaben.'));
    const col = [{ name: people ? 'Benutzer' : 'Titel', sort: 'name', value: (x) => h('div', { class: 'title' }, people ? avatar(users.find((u) => u.Id === x.Id) ?? {}) : poster(x.Id, kinds[x.Kind] ?? 'film'), h('div', {}, (people ? users.some((u) => u.Id === x.Id) : x.Kind !== 'MusicAlbum' && link(x)) ? h('a', { href: people ? 'stats/users/' + x.Id : link(x) }, x.Name) : h('b', {}, x.Name))) },
      { name: 'Wiedergaben', num: true, sort: 'plays', value: (x) => fmt.num(x.Plays) }, people ? { name: 'Titel', num: true, opt: true, value: (x) => fmt.num(x.Titles) } : { name: 'Zuschauer', num: true, sort: 'viewers', value: (x) => fmt.num(x.Viewers) },
      { name: 'Zu Ende', num: true, sort: 'finished', value: (x) => orNone(x, x.Finished) }, { name: 'Angebrochen', num: true, sort: 'open', value: (x) => orNone(x, x.Open) },
      { name: 'Zeit', num: true, sort: 'seconds', value: (x) => fmt.dur(x.Seconds) }, { name: 'Zuletzt', num: true, opt: true, sort: 'last', value: (x) => h('span', { title: fmt.date(x.Last) }, fmt.ago(x.Last)) }];
    return card('', {}, table(col, r.Items, { sort, onsort: (s) => { sort = s; start = 0; v.run(); }, caption: people ? 'Benutzer' : 'Titel' }), pager(start, 50, r.TotalRecordCount, (n) => { start = n; v.run(); scrollTo(0, 0); }));
  });
  if (!people) {
    const box = h('div', { class: 'segment', role: 'group', 'aria-label': 'Art' }, [['movies', 'Filme'], ['series', 'Serien'], ['music', 'Musik']].map(([k, t]) => h('button', { type: 'button', 'aria-pressed': String(k === what), onclick: (e) => {
      for (const b of box.children) b.setAttribute('aria-pressed', String(b === e.currentTarget));
      what = k; start = 0; v.run();
    } }, t)));
    f.bar.children[0].after(box);
  }
  f.bar.append(button('CSV', () => csv(people ? 'benutzer' : 'titel', [people ? 'Benutzer' : 'Titel', 'Wiedergaben', 'Zuschauer', 'Titel', 'Zu Ende', 'Angebrochen', 'Minuten', 'Zuletzt'], 'Instant/Stats/Titles', query(),
    (x) => [x.Name, x.Plays, x.Viewers, x.Titles, x.Finished, x.Open, Math.round(x.Seconds / 60), fmt.date(x.Last)]), { sym: 'download', title: 'Als CSV speichern' }));
  f.on(() => { start = 0; v.run(); });
  await v.run();
  return h('div', {}, f.bar, v.box);
}

const state = (x) => {
  if (x.IsCompleted) return badge('zu Ende', 'good', 'check');
  if (!x.RunTimeTicks) return h('span', { class: 'badge', title: 'Der Titel ist nicht mehr da, seine Länge ist nicht bekannt.' }, 'unbekannt');
  return badge(`bis ${fmt.pct(Math.min(100, Math.round(x.PositionTicks / x.RunTimeTicks * 100)))}`, 'warn');
};

function historyTable(l, { user = true, title = true, removed } = {}) {
  return table([title && { name: 'Titel', value: (x) => h('div', { class: 'title' }, poster(x.Kind === 'Episode' && !/^0+$/.test(x.SeriesId) ? x.SeriesId : x.ItemId, kinds[x.Kind] ?? 'film'), h('div', {}, h('a', { href: 'stats/title/' + (x.Kind === 'Episode' && !/^0+$/.test(x.SeriesId) ? x.SeriesId : x.ItemId) }, x.SeriesName && x.Kind === 'Episode' ? x.SeriesName : x.Name),
    x.SeriesName && h('small', {}, x.Kind === 'Episode' ? [episode(x), x.Name].filter(Boolean).join(' · ') : x.SeriesName))) },
  user && { name: 'Benutzer', value: (x) => x.UserName || h('span', { class: 'muted' }, 'Gelöschter Benutzer') }, { name: 'Wann', value: (x) => h('span', { title: 'bis ' + fmt.date(x.DateEnded) }, fmt.date(x.DateStarted)) },
  { name: 'Gesehen', num: true, value: (x) => fmt.dur(x.Seconds) }, { name: 'Stand', value: state },
  { name: 'Gerät', opt: true, value: (x) => h('div', {}, x.Device || '–', h('small', { style: { display: 'block' }, title: x.Detail }, [x.Client, methodName(x.Method)].filter(Boolean).join(' · '))) },
  removed && { name: '', value: (x) => button('', async () => {
    if (!await ask('Eintrag löschen?', `Die Wiedergabe von „${x.Name}“ verschwindet aus der Statistik. Der Gesehen-Status in der Mediathek bleibt.`, { ok: 'Löschen', danger: true })) return;
    await api.del('Instant/Stats/History/' + x.Id);
    removed();
  }, { sym: 'trash', title: 'Aus der Statistik löschen', kind: 'ghost', small: true }) }].filter(Boolean), l, { caption: 'Wiedergaben' });
}

function historyView(ctx, query, options = {}, none = 'In diesem Zeitraum gibt es keine Wiedergaben.') {
  let start = 0;
  const v = view(ctx, async () => {
    const r = await api.get('Instant/Stats/History', { ...query(), startIndex: start, limit: 50 }, ctx.signal);
    if (!r.TotalRecordCount) return empty('Nichts gefunden', none);
    return h('div', {}, historyTable(r.Items, { ...options, removed: v.run }), pager(start, 50, r.TotalRecordCount, (n) => { start = n; v.run(); }));
  });
  return { box: v.box, run: (first) => { if (first !== false) start = 0; return v.run(); } };
}

async function history_(ctx, users) {
  const f = filters(ctx, { search: 'Titel suchen' }, users);
  const v = historyView(ctx, f.query);
  f.bar.append(button('CSV', () => csv('verlauf', ['Beginn', 'Ende', 'Benutzer', 'Art', 'Serie', 'Staffel', 'Folge', 'Titel', 'Minuten gesehen', 'Prozent', 'Zu Ende', 'Programm', 'Gerät', 'Weg', 'Einzelheiten'], 'Instant/Stats/History', f.query(),
    (x) => [fmt.date(x.DateStarted), fmt.date(x.DateEnded), x.UserName, x.Kind, x.SeriesName, x.Season, x.Episode, x.Name, Math.round(x.Seconds / 60), x.RunTimeTicks ? Math.min(100, Math.round(x.PositionTicks / x.RunTimeTicks * 100)) : '', x.IsCompleted ? 'ja' : x.RunTimeTicks ? 'nein' : 'unbekannt', x.Client, x.Device, methodName(x.Method), x.Detail]), { sym: 'download', title: 'Als CSV speichern' }));
  f.on(v.run);
  await v.run();
  return h('div', {}, f.bar, card('', {}, v.box));
}

async function untouched(ctx) {
  let kind = 'movies', sort = 'size', start = 0, search = '';
  const v = view(ctx, async () => {
    const r = await api.get('Instant/Stats/Untouched', { kind, sortBy: sort, search, startIndex: start, limit: 50 }, ctx.signal);
    if (!r.TotalRecordCount) return card('', {}, empty('Nichts gefunden', search ? 'Dazu gibt es nichts.' : 'Alles wurde schon einmal angefangen.'));
    return card(fmt.count(r.TotalRecordCount, kind === 'movies' ? 'Film' : 'Serie', kind === 'movies' ? 'Filme' : 'Serien') + ' hat noch niemand angefangen', { sub: `Zusammen ${fmt.bytes(r.TotalSize)}. Gezählt wird auch, was vor der Aufzeichnung gesehen wurde.` },
      table([{ name: 'Titel', sort: 'name', value: (x) => h('div', { class: 'title' }, poster(x.Id, kind === 'movies' ? 'film' : 'tv'), h('div', {}, h('a', { href: webItem(x.Id) }, x.Name), h('small', {}, x.Year))) }, kind === 'series' && { name: 'Folgen', num: true, value: (x) => fmt.num(x.Files) },
        { name: 'Hinzugefügt', num: true, sort: 'created', value: (x) => fmt.day(x.DateCreated) }, { name: 'Größe', num: true, sort: 'size', value: (x) => (x.Size ? fmt.bytes(x.Size) : '–') }].filter(Boolean), r.Items, { sort, onsort: (s) => { sort = s; start = 0; v.run(); } }),
      pager(start, 50, r.TotalRecordCount, (n) => { start = n; v.run(); scrollTo(0, 0); }));
  });
  const box = h('div', { class: 'segment', role: 'group', 'aria-label': 'Art' }, [['movies', 'Filme'], ['series', 'Serien']].map(([k, t]) => h('button', { type: 'button', 'aria-pressed': String(k === kind), onclick: (e) => {
    for (const b of box.children) b.setAttribute('aria-pressed', String(b === e.currentTarget));
    kind = k; start = 0; v.run();
  } }, t)));
  const find = h('input', { type: 'search', placeholder: 'Titel suchen', 'aria-label': 'Titel suchen', oninput: debounce(() => { search = find.value; start = 0; v.run(); }) });
  await v.run();
  return h('div', {}, h('div', { class: 'filters' }, box, find), v.box);
}

async function title(ctx, users, id) {
  const f = filters(ctx, { kind: false, user: false }, users);
  if (ctx.query.days === undefined) f.state.days = 0, f.bar.querySelectorAll('.segment button').forEach((b, i) => b.setAttribute('aria-pressed', String(spans[i][0] === 0)));
  const q = () => ({ days: f.state.days, timeZone: zone });
  const v = view(ctx, async () => {
    let t;
    try { t = await api.get('Instant/Stats/Titles/' + id, q(), ctx.signal); } catch (e) {
      if (e.status !== 404) throw e;
      return card('', {}, empty('Keine Wiedergaben', 'Diesen Titel hat im gewählten Zeitraum niemand gesehen.'));
    }
    const isSeries = t.Kind === 'Series';
    ctx.title(t.Name, { back: ['stats/titles', 'Titel'], actions: h('a', { class: 'button', href: webItem(id) }, icon('out'), 'In der Mediathek') });
    const list = historyView(ctx, () => ({ ...q(), itemId: isSeries ? '' : id, seriesId: isSeries ? id : '' }), { title: isSeries });
    list.run();
    const stops = t.Stops.some(Boolean) && columns('Wo abgebrochen wurde', t.Stops.map((n, i) => ({ label: `${i * 10}%`, title: `Zwischen ${i * 10} und ${i * 10 + 10} %`, values: [n] })), [{ name: 'Angebrochen', color: 'var(--c1)' }], 'count', { height: 190 });
    const known = t.Known;
    return h('div', {}, h('div', { class: 'tiles' }, [['Wiedergaben', fmt.num(t.Plays), 'zuletzt ' + fmt.ago(t.Last)], ['Zuschauer', fmt.num(t.Viewers.length), isSeries ? fmt.count(t.Titles, 'Folge', 'Folgen') + ' gesehen' : ' '], ['Zu Ende gesehen', fmt.num(t.Finished), isSeries ? 'Folgen, je Benutzer gezählt' : `von ${fmt.count(t.Finished + t.Open, 'Benutzer', 'Benutzern')}`],
      ['Angebrochen', fmt.num(t.Open), isSeries ? 'Folgen, je Benutzer gezählt' : 'begonnen, nicht beendet'], ['Gesehene Zeit', fmt.dur(t.Seconds), ' ']].map(([n, b, s]) => h('div', { class: 'tile' }, h('span', {}, n), h('b', {}, b), h('small', {}, s)))),
    h('div', { class: 'grid' }, card('Wer hat es gesehen?', { cls: stops ? 'half' : '' }, table([{ name: 'Benutzer', value: (x) => h('div', { class: 'title' }, avatar(users.find((u) => u.Id === x.Id) ?? {}), h('div', {}, h('b', {}, x.Name), h('small', {}, 'zuletzt ' + fmt.ago(x.Last)))) }, { name: 'Zeit', num: true, value: (x) => fmt.dur(x.Seconds) },
      isSeries ? { name: 'Folgen', num: true, value: (x) => (x.Finished || x.Open ? `${fmt.num(x.Finished)} zu Ende, ${fmt.num(x.Open)} offen` : orNone(x)) } : { name: 'Stand', value: (x) => (x.Finished ? badge('zu Ende', 'good', 'check') : x.Open ? h('div', { class: 'progress' }, h('div', { class: 'meter' }, h('i', { style: { width: x.Progress + '%' } })), h('small', {}, `angebrochen bei ${x.Progress} %`)) : badge('unbekannt')) }], t.Viewers)),
    stops && chartCard('Wo abgebrochen wurde', 'Weiteste Stelle derer, die nicht zu Ende gesehen haben', stops, 'half')),
    isSeries && card('Folgen', {}, table([{ name: 'Folge', value: (x) => h('div', {}, h('a', { href: 'stats/title/' + x.Id }, x.Name), h('small', { style: { display: 'block' } }, episode(x))) }, { name: 'Wiedergaben', num: true, value: (x) => fmt.num(x.Plays) }, { name: 'Zuschauer', num: true, value: (x) => fmt.num(x.Viewers) }, { name: 'Zu Ende', num: true, value: (x) => orNone(x, x.Finished) }, { name: 'Angebrochen', num: true, value: (x) => orNone(x, x.Open) }, { name: 'Zeit', num: true, opt: true, value: (x) => fmt.dur(x.Seconds) }], t.Episodes)),
    !isSeries && (known.Played || known.Started) > 0 && h('p', { class: 'muted', style: { margin: '1rem 0' } }, `Laut Mediathek über alle Zeit, auch vor der Aufzeichnung: bei ${fmt.count(known.Played, 'Benutzer', 'Benutzern')} als gesehen vermerkt, bei ${fmt.num(known.Started)} angefangen.`),
    card('Verlauf', {}, list.box));
  });
  ctx.title('Titel', { back: ['stats/titles', 'Titel'] });
  f.on(v.run);
  await v.run();
  return h('div', {}, f.bar, v.box);
}

async function person(ctx, users, id) {
  const u = users.find((x) => x.Id === id);
  sessionStorage.setItem(kept, JSON.stringify({ ...JSON.parse(sessionStorage.getItem(kept) ?? '{}'), userId: '' }));
  ctx.query.userId = id;
  const e = await overview(ctx, users);
  sessionStorage.setItem(kept, JSON.stringify({ ...JSON.parse(sessionStorage.getItem(kept) ?? '{}'), userId: '' })); // die Wahl gilt nur auf dieser Seite
  e.querySelector('.filters select')?.remove();
  const list = historyView(ctx, () => ({ userId: id, timeZone: zone }), { user: false }, 'Noch keine Wiedergaben.');
  list.run();
  e.append(card('Verlauf', {}, list.box));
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
