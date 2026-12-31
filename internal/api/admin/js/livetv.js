// Live-TV: Tuner, Programmquellen und welche Sendung zu welchem Sender gehört. Aufnahmen stehen unter Einstellungen › Live-TV.
import { api, ask, avatar, badge, button, card, choose, copy, debounce, dialog, empty, fmt, h, icon, label, listing, poll, session, table, toast } from './core.js';
import { folder } from './form.js';

const field = (label, input, help) => h('label', { class: 'stack' }, h('span', {}, label), input, help && h('small', {}, help));
const box = (on) => h('input', { type: 'checkbox', checked: !!on });
const check = (label, input, help) => h('div', {}, h('label', { class: 'check' }, input, label), help && h('small', {}, help));
const line = (value, more) => h('input', { type: 'text', value: value ?? '', autocomplete: 'off', spellcheck: 'false', ...more });
const count = (value, more) => h('input', { type: 'number', min: 0, step: 1, value: value || '', ...more });
const file = (input) => h('span', { class: 'with' }, input, button('', async () => { const p = await folder('', { files: true }); if (p) input.value = p; }, { sym: 'folder', title: 'Datei auf dem Server wählen' }));
const more = (...x) => h('details', {}, h('summary', {}, 'Weitere Einstellungen'), h('div', { class: 'spaced', style: { 'margin-top': '.8rem' } }, x));

const kinds = { m3u: 'M3U-Liste', hdhomerun: 'HDHomeRun' };
// In den Adressen von Anbietern stecken oft Benutzer und Passwort. In der Liste steht deshalb nur der Rechner oder die Datei.
const place = (u) => { try { return new URL(u).host || u; } catch { return u; } };
const tunerName = (t) => t.FriendlyName || `${kinds[t.Type] ?? t.Type} ${place(t.Url)}`;

async function tuner(t, type = t?.Type ?? 'm3u') {
  const m3u = type === 'm3u';
  t = { AllowStreamSharing: true, AllowHWTranscoding: true, IgnoreDts: true, FallbackMaxStreamingBitrate: 30000000, TunerCount: 0, ...t, Type: type };
  const url = line(t.Url, { autofocus: true, placeholder: m3u ? 'https://… oder /pfad/liste.m3u' : '192.168.1.20' }), name = line(t.FriendlyName), agent = line(t.UserAgent), n = count(t.TunerCount, { placeholder: 'unbegrenzt' });
  const share = box(t.AllowStreamSharing), fmp4 = box(t.AllowFmp4TranscodingContainer), favorites = box(t.ImportFavoritesOnly), loop = box(t.EnableStreamLooping), dts = box(t.IgnoreDts), pace = box(t.ReadAtNativeFramerate);
  const rate = count(Math.round(t.FallbackMaxStreamingBitrate / 1e6), { min: 1 });
  return dialog({
    title: t.Id ? tunerName(t) : m3u ? 'M3U-Liste hinzufügen' : 'HDHomeRun hinzufügen', wide: true,
    body: () => h('div', { class: 'spaced' },
      field(m3u ? 'Adresse oder Datei' : 'Adresse des Geräts', m3u ? file(url) : url, m3u ? 'Die Adresse kann Zugangsdaten enthalten; außer Administratoren bekommt sie niemand zu sehen.' : 'So, wie dieser Server das Gerät erreicht.'),
      field('Name', name, 'Nur zur Unterscheidung hier in der Verwaltung.'),
      m3u && field('Sender gleichzeitig', n, 'Wie viele der Anbieter erlaubt. Mehrere Zuschauer desselben Senders zählen einmal, wenn sie sich den Strom teilen.'),
      !m3u && check('Nur Favoriten des Geräts übernehmen', favorites),
      m3u && more(
        field('User-Agent', agent, 'Womit sich der Server beim Anbieter meldet. Leer: wie ein gewöhnlicher Browser.'),
        check('Zuschauer teilen sich einen Strom', share, 'Der Server holt jeden Sender nur einmal ab und verteilt ihn.'),
        check('Zeitstempel ohne DTS zulassen', dts, 'Hilft bei Sendern, deren Zeitstempel springen. Kommen Bild und Ton getrennt, lässt der Server es von selbst weg.'),
        check('Umwandeln nach fMP4 erlauben', fmp4), check('In Echtzeit einlesen', pace, 'Nur für Quellen, die schneller liefern, als man sieht, etwa Dateien. Echte Sender brauchen es nicht.'), check('Endlos wiederholen', loop, 'Für Dateien, die als Sender dienen.'),
        field('Höchste Datenrate, wenn sie sich nicht ermitteln lässt', h('span', { class: 'unit' }, rate, h('span', {}, 'Mbit/s'))))),
    actions: (close) => [button('Abbrechen', () => close()), button(t.Id ? 'Speichern' : 'Hinzufügen', async () => {
      if (!url.value.trim()) { url.focus(); throw new Error('Die Adresse fehlt.'); }
      await api.post('LiveTv/TunerHosts', { ...t, Url: url.value.trim(), FriendlyName: name.value.trim() || null, UserAgent: agent.value.trim() || null, TunerCount: m3u ? Number(n.value) || 0 : t.TunerCount, AllowStreamSharing: share.checked,
        AllowFmp4TranscodingContainer: fmp4.checked, ImportFavoritesOnly: favorites.checked, EnableStreamLooping: loop.checked, IgnoreDts: dts.checked, ReadAtNativeFramerate: pace.checked, FallbackMaxStreamingBitrate: (Number(rate.value) || 30) * 1e6 });
      close(true);
    }, { kind: 'primary', type: 'submit' })],
  });
}

// HDHomeRun-Geräte im eigenen Netz
async function discover() {
  const found = await api.get('LiveTv/Tuners/Discover', { newDevicesOnly: true });
  return dialog({
    title: 'Geräte im Netz',
    body: (close) => found.length ? h('ul', { class: 'rows' }, found.map((t) => h('li', {}, icon('tv'), h('div', {}, t.FriendlyName || 'HDHomeRun', h('small', {}, t.Url)), button('Hinzufügen', async () => { await api.post('LiveTv/TunerHosts', { ...t, Type: 'hdhomerun' }); close(true); }, { small: true }))))
      : empty('Kein neues Gerät gefunden', 'Gesucht wird im Netz des Servers. In einem Container ohne Zugang zum Heimnetz hilft nur die Adresse des Geräts.'),
    actions: (close) => [button('Schließen', () => close()), button('Adresse eingeben', async () => close(await tuner(null, 'hdhomerun')))],
  });
}

const words = (l) => (l ?? []).join('\n');
const list = (t) => t.value.split(/[\n|,]+/).map((x) => x.trim()).filter(Boolean);

async function source(p, tuners) {
  p ??= { ...await api.get('LiveTv/ListingProviders/Default'), Type: 'xmltv', EnableAllTuners: true };
  const path = line(p.Path, { autofocus: true, placeholder: 'https://… oder /pfad/programm.xml.gz' }), agent = line(p.UserAgent), all = box(p.EnableAllTuners);
  const some = tuners.map((t) => ({ t, on: box((p.EnabledTuners ?? []).includes(t.Id)) }));
  const only = h('div', { class: 'checks', hidden: p.EnableAllTuners }, some.map((x) => h('label', {}, x.on, tunerName(x.t))));
  all.addEventListener('change', () => { only.hidden = all.checked; });
  const area = (l) => h('textarea', { rows: 3, value: words(l), spellcheck: 'false' });
  const kids = area(p.KidsCategories), movies = area(p.MovieCategories), news = area(p.NewsCategories), sports = area(p.SportsCategories), prefix = line(p.MoviePrefix);
  return dialog({
    title: p.Id ? 'Programmquelle' : 'Programmquelle hinzufügen', wide: true,
    body: () => h('div', { class: 'spaced' },
      field('XMLTV-Adresse oder -Datei', file(path), 'Auch mit gzip gepackt (.gz). Der Server prüft sie beim Speichern.'),
      tuners.length > 0 && h('div', {}, check('Gilt für alle Tuner', all), only),
      more(field('User-Agent', agent), h('p', {}, 'Woran der Server Filme, Kindersendungen, Nachrichten und Sport erkennt: eine Kategorie je Zeile, wie sie in der Datei steht.'),
        field('Kategorien für Filme', movies), field('Anfang des Titels bei Filmen', prefix), field('Kategorien für Kinder', kids), field('Kategorien für Nachrichten', news), field('Kategorien für Sport', sports))),
    actions: (close) => [button('Abbrechen', () => close()), button(p.Id ? 'Speichern' : 'Hinzufügen', async () => {
      if (!path.value.trim()) { path.focus(); throw new Error('Die Adresse fehlt.'); }
      await api.post('LiveTv/ListingProviders', { ...p, Path: path.value.trim(), UserAgent: agent.value.trim() || null, EnableAllTuners: all.checked, EnabledTuners: all.checked ? [] : some.filter((x) => x.on.checked).map((x) => x.t.Id),
        KidsCategories: list(kids), MovieCategories: list(movies), NewsCategories: list(news), SportsCategories: list(sports), MoviePrefix: prefix.value.trim() || null }, { validateListings: true });
      close(true);
    }, { kind: 'primary', type: 'submit' })],
  });
}

// Welcher Sender der Programmquelle zu welchem Sender des Tuners gehört.
async function mapping(ctx, id) {
  ctx.title('Senderzuordnung', { back: ['livetv', 'Live-TV'], sub: 'Sender ohne Zuordnung haben kein Programm. Was der Server über Kennung, Nummer und Name selbst findet, ist schon eingetragen.' });
  const o = await api.get('LiveTv/ChannelMappingOptions', { providerId: id }, ctx.signal);
  const known = o.ProviderChannels.toSorted((a, b) => a.Name.localeCompare(b.Name, 'de', { numeric: true }));
  const l = listing(ctx, {
    rows: o.TunerChannels, search: 'Sender suchen', text: (c) => [c.Name, c.ProviderChannelName, c.ProviderChannelId].join(' '),
    filters: [{ key: 'state', name: 'Zuordnung', options: [['', 'Alle Sender'], ['open', 'Ohne Programm'], ['done', 'Zugeordnet']], test: (c, v) => (v === 'done') === !!c.ProviderChannelId, segment: true }],
    sorts: [['name', 'Name', (a, b) => a.Name.localeCompare(b.Name, 'de', { numeric: true })]], none: 'Kein Tuner liefert Sender',
    draw: (rows, order) => table([
      { name: 'Sender', value: (c) => c.Name, sort: 'name', asc: true },
      { name: 'Programm', value: (c) => (c.ProviderChannelId ? [c.ProviderChannelName, ' ', h('small', {}, c.ProviderChannelId)] : badge('ohne Programm', 'warn')) },
      { name: '', value: (c) => button('Ändern', () => change(c), { small: true, sym: 'edit' }) },
    ], rows, { ...order, menu: (c) => [c.Name, { name: 'Zuordnung ändern …', sym: 'edit', run: () => change(c) }, { name: 'Namen kopieren', sym: 'copy', run: () => copy(c.Name) }], caption: 'Senderzuordnung' }),
  });
  const change = (c) => dialog({
    title: c.Name, wide: true,
    body: (close) => {
      const find = h('input', { type: 'search', placeholder: 'Sender der Programmquelle suchen', 'aria-label': 'Sender der Programmquelle suchen', autofocus: true, oninput: debounce(() => draw(), 120) }), hits = h('ul', { class: 'rows' });
      const set = async (p) => { Object.assign(c, { ProviderChannelId: null, ProviderChannelName: null }, await api.post('LiveTv/ChannelMappings', { ProviderId: id, TunerChannelId: c.Id, ProviderChannelId: p.Id })); await l.again(); toast('Zugeordnet. Das Programm wird aktualisiert.'); close(true); };
      const draw = () => {
        const w = find.value.toLowerCase().split(/\s+/).filter(Boolean), m = known.filter((p) => w.every((x) => (p.Name + ' ' + p.Id).toLowerCase().includes(x)));
        hits.replaceChildren(...m.slice(0, 50).map((p) => h('li', {}, h('div', {}, p.Name, h('small', {}, p.Id)), p.Id === c.ProviderChannelId ? badge('zugeordnet', 'good', 'check') : button('Nehmen', () => set(p), { small: true }))),
          ...(m.length > 50 ? [h('li', { class: 'muted' }, `und ${fmt.num(m.length - 50)} weitere – bitte genauer suchen`)] : m.length ? [] : [h('li', { class: 'muted' }, 'Nichts gefunden')]));
      };
      draw();
      return h('div', { class: 'spaced' }, find, hits);
    },
    actions: (close) => button('Schließen', () => close()),
  });
  return l.el;
}

// Wem das Recht „Live-TV ansehen“ fehlt. Jellyfin gibt es dem Konto aus der Einrichtung nicht: Ausgerechnet wer die Sender anlegt, sieht sie sonst nirgends.
const watches = (u) => u.Policy.EnableLiveTvAccess;
async function allow(users) {
  for (const u of users) { const { Policy } = await api.get('Users/' + u.Id); await api.post(`Users/${u.Id}/Policy`, { ...Policy, EnableLiveTvAccess: true }); }
  toast(users.length === 1 ? `${users[0].Id === session.user.Id ? 'Du siehst' : label(users[0]) + ' sieht'} Live-TV jetzt in allen Apps.` : `${fmt.count(users.length, 'Benutzer', 'Benutzer')} sehen Live-TV jetzt in allen Apps.`);
}

export default async function (ctx) {
  if (ctx.rest[0] === 'zuordnung') return mapping(ctx, ctx.rest[1]);
  let o, guide, task, channels, users;
  const mine = h('div', { class: 'note warn', hidden: true });
  const state = h('div', { class: 'badges' });
  const refresh = button('Programm aktualisieren', async () => { await api.post('ScheduledTasks/Running/' + task.Id); toast('Das Programm wird aktualisiert.'); await load(); }, { sym: 'refresh' });
  const load = async () => {
    let tasks;
    [o, guide, tasks, channels, users] = await Promise.all([api.get('System/Configuration/livetv', null, ctx.signal), api.get('LiveTv/GuideInfo', null, ctx.signal), api.get('ScheduledTasks', null, ctx.signal), api.get('LiveTv/Channels', { limit: 1, addCurrentProgram: false, enableImages: false, enableUserData: false }, ctx.signal), api.get('Users', null, ctx.signal)]);
    task = tasks.find((t) => t.Key === 'RefreshGuide');
    const last = task?.LastExecutionResult, bad = last?.Status === 'Failed';
    refresh.hidden = !o.TunerHosts.length;
    state.hidden = !o.TunerHosts.length;
    state.replaceChildren(badge(fmt.count(channels.TotalRecordCount, 'Sender', 'Sender')), badge('Programm für ' + fmt.count(Math.round((new Date(guide.EndDate) - new Date(guide.StartDate)) / 864e5), 'Tag', 'Tage')),
      task?.State === 'Running' ? badge('wird aktualisiert' + (task.CurrentProgressPercentage ? ' · ' + fmt.pct(Math.round(task.CurrentProgressPercentage)) : ''), 'warn', 'refresh') : last && badge((bad ? 'zuletzt fehlgeschlagen ' : 'aktualisiert ') + fmt.ago(last.EndTimeUtc), bad ? 'bad' : 'good', bad ? 'warn' : 'check'));
    if (bad && last.ErrorMessage) state.append(h('p', { class: 'bad-text' }, last.ErrorMessage));
    tuners.show(o.TunerHosts);
    const out = users.filter((u) => !watches(u) && !u.Policy.IsDisabled), self = out.find((u) => u.Id === session.user.Id);
    mine.hidden = !self || !o.TunerHosts.length;
    if (self) mine.replaceChildren(icon('warn'), h('div', {}, 'Dein eigenes Konto darf Live-TV nicht ansehen, deshalb fehlt es dir in Webclient und Apps.'), button('Freischalten', async () => { await allow([self]); await load(); }, { kind: 'primary', small: true }));
    viewers.show(out);
    all.hidden = out.length < 2;
    sources.show(o.ListingProviders);
  };
  const changed = async (r) => { if (r) await load(); };
  const remove = async (what, text, path, id) => { if (await ask(what, text, { ok: 'Entfernen', danger: true })) { await api.del(path, { id }); await load(); } };
  const rework = async (t) => changed(await tuner(t)), drop = (t) => remove('Tuner entfernen?', `Die Sender von „${tunerName(t)}“ und ihr Programm verschwinden. Aufnahmen bleiben.`, 'LiveTv/TunerHosts', t.Id);
  const reworkSource = async (p) => changed(await source(p, o.TunerHosts)), dropSource = (p) => remove('Programmquelle entfernen?', 'Beim nächsten Aktualisieren verschwindet auch ihr Programm.', 'LiveTv/ListingProviders', p.Id);
  const unlock = async (u) => { await allow([u]); await load(); };
  const tuners = listing(ctx, {
    key: 'tuner.', rows: [], search: 'Tuner suchen', text: (t) => tunerName(t) + ' ' + kinds[t.Type], cards: true, frame: (...x) => h('div', {}, ...x),
    none: empty('Noch kein Tuner', 'Mit einer M3U-Liste oder einem HDHomeRun im Heimnetz erscheint Live-TV bei allen, die es sehen dürfen.'),
    draw: (l) => h('ul', { class: 'rows' }, l.map((t) => h('li', { menu: () => [tunerName(t), { name: 'Bearbeiten …', sym: 'edit', run: () => rework(t) }, { name: 'Programm aktualisieren', sym: 'refresh', run: () => refresh.click() }, { name: 'Entfernen …', sym: 'trash', danger: true, line: true, run: () => drop(t) }] }, icon('tv'), h('div', {}, tunerName(t), h('small', {}, [kinds[t.Type] ?? t.Type, place(t.Url), t.TunerCount ? fmt.count(t.TunerCount, 'Sender gleichzeitig', 'Sender gleichzeitig') : 'ohne Grenze', t.Type === 'm3u' && !t.AllowStreamSharing && 'Strom nicht geteilt'].filter(Boolean).join(' · '))),
      h('span', { class: 'row-actions' }, button('Bearbeiten', () => rework(t), { sym: 'edit', small: true }), button('', () => drop(t), { sym: 'trash', title: 'Entfernen', kind: 'danger', small: true }))))),
  });
  const sources = listing(ctx, {
    key: 'quelle.', rows: [], search: 'Programmquelle suchen', text: (p) => p.Path ?? p.Type, cards: true, frame: (...x) => h('div', {}, ...x),
    none: empty('Noch keine Programmquelle', 'Ohne sie zeigen die Sender nicht, was gerade läuft, und Aufnahmen lassen sich nicht planen.'),
    draw: (l) => h('ul', { class: 'rows' }, l.map((p) => h('li', { menu: () => [place(p.Path ?? p.Type), p.Type === 'xmltv' && { name: 'Sender zuordnen', sym: 'link', href: 'livetv/zuordnung/' + encodeURIComponent(p.Id) }, p.Type === 'xmltv' && { name: 'Bearbeiten …', sym: 'edit', run: () => reworkSource(p) }, { name: 'Entfernen …', sym: 'trash', danger: true, line: true, run: () => dropSource(p) }] }, icon('list'), h('div', {}, place(p.Path ?? p.Type), h('small', {}, [p.Type === 'xmltv' ? 'XMLTV' : p.Type + ' (nicht unterstützt)', p.EnableAllTuners ? 'für alle Tuner' : 'für ' + (o.TunerHosts.filter((t) => (p.EnabledTuners ?? []).includes(t.Id)).map(tunerName).join(', ') || 'keinen Tuner')].join(' · '))),
      h('span', { class: 'row-actions' }, p.Type === 'xmltv' && [h('a', { class: 'button small', href: 'livetv/zuordnung/' + encodeURIComponent(p.Id) }, 'Zuordnung'), button('Bearbeiten', () => reworkSource(p), { sym: 'edit', small: true })],
      button('', () => dropSource(p), { sym: 'trash', title: 'Entfernen', kind: 'danger', small: true }))))),
  });
  const viewers = listing(ctx, {
    key: 'ohne.', rows: [], search: 'Benutzer suchen', text: (u) => label(u) + ' ' + u.Name, cards: true, frame: (...x) => h('div', {}, ...x),
    none: empty('Alle sehen Live-TV', 'Einzelnen entziehst du es unter Benutzer › Rechte.'),
    draw: (l) => h('ul', { class: 'rows' }, l.map((u) => h('li', { menu: () => [label(u), { name: 'Freischalten', sym: 'check', run: () => unlock(u) }, { name: 'Alle Rechte', sym: 'key', href: `users/${u.Id}/rechte` }] }, avatar(u), h('div', {}, label(u), h('small', {}, u.Policy.IsAdministrator ? 'Administrator' : 'Benutzer')), h('span', { class: 'row-actions' }, button('Freischalten', () => unlock(u), { small: true }))))),
  });
  const all = button('Alle freischalten', async () => { const l = users.filter((u) => !watches(u) && !u.Policy.IsDisabled); if (await ask('Alle freischalten?', `${fmt.count(l.length, 'Benutzer sieht', 'Benutzer sehen')} dann Live-TV.`, { ok: 'Freischalten' })) { await allow(l); await load(); } });
  ctx.title('Live-TV', { actions: [h('a', { class: 'button', href: 'settings/livetv' }, icon('gear'), 'Aufnahmen'), refresh] });
  await poll(ctx.signal, 5000, async () => { if (!document.querySelector('dialog[open]')) await load(); });
  return h('div', { class: 'spaced' }, state, mine,
    card('Tuner', { sub: 'Woher die Sender kommen.', actions: [button('Geräte suchen', async () => changed(await discover()), { sym: 'search' }), button('M3U-Liste', async () => changed(await tuner(null)), { sym: 'plus', kind: 'primary' })] }, tuners.el),
    card('Programm', { sub: 'Was wann läuft.', actions: button('XMLTV', async () => changed(await source(null, o.TunerHosts)), { sym: 'plus', kind: 'primary' }) }, sources.el),
    card('Wem Live-TV fehlt', { sub: 'Benutzer ohne das Recht, Live-TV anzusehen.', actions: all }, viewers.el));
}
