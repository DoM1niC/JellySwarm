// Filme und Serien: einzelne Titel finden, dem richtigen Eintrag bei TMDb und Co. zuordnen, Angaben und Bilder ändern.
import { api, ask, badge, button, card, dialog, empty, fmt, h, href, icon, inLibrary, listing, more, picture, poster, table, toast } from './core.js';
import { countries, form, languages } from './form.js';
import { refresh } from './libraries.js';

const kinds = { Movie: ['Film', 'film'], Series: ['Serie', 'tv'], Season: ['Staffel', 'tv'], Episode: ['Folge', 'tv'], BoxSet: ['Sammlung', 'archive'], MusicVideo: ['Musikvideo', 'music'], Video: ['Video', 'film'], MusicAlbum: ['Album', 'music'], MusicArtist: ['Interpret', 'music'], Audio: ['Titel', 'music'], Person: ['Person', 'users'], Book: ['Buch', 'list'], AudioBook: ['Hörbuch', 'music'], Trailer: ['Trailer', 'film'] };
const kindOf = (x) => kinds[x.Type] ?? [x.Type, 'film'];
const searchable = ['Movie', 'Series', 'BoxSet', 'MusicVideo', 'Trailer', 'MusicAlbum', 'MusicArtist', 'Person', 'Book'];
const sites = [['Tmdb', 'TMDb'], ['Imdb', 'IMDb'], ['Tvdb', 'TVDB'], ['AniList', 'AniList'], ['MusicBrainzAlbum', 'MusicBrainz'], ['MusicBrainzArtist', 'MusicBrainz']];
const found = (x) => sites.filter(([k]) => x.ProviderIds?.[k]);
// Titel verbundener Server tragen eine Platzhalter-Adresse. Staffeln ohne Ordner haben keine, bei ihnen zählt die Serie (away).
const foreign = (x) => x.away ?? !!x.Path?.startsWith('https://instant.invalid/');
const aired = (d) => (d && !d.startsWith('0001') ? d.slice(0, 10).split('-').reverse().join('.') : '–'); // ein Tag ohne Zeitzone, auch vor 1970
const number = (x) => [x.ParentIndexNumber !== undefined && `S${x.ParentIndexNumber}`, x.IndexNumber !== undefined && `F${x.IndexNumber}`].filter(Boolean).join(' ');

async function remove(x) {
  if (!await ask(`${kindOf(x)[0]} löschen?`, `„${x.Name}“ wird gelöscht, auch die Dateien auf der Platte:\n${x.Path ?? ''}\nDas lässt sich nicht rückgängig machen.`, { ok: 'Mit Dateien löschen', danger: true, type: x.Name })) return false;
  await api.del('Items/' + x.Id);
  toast('Gelöscht.');
  return true;
}

const acts = (x, gone) => {
  const to = 'media/' + x.Id, own = !foreign(x);
  return [x.Name, own && { name: 'Angaben', sym: 'edit', href: to }, own && searchable.includes(x.Type) && { name: 'Zuordnen', sym: 'search', href: to + '/zuordnen' }, own && { name: 'Bilder', sym: 'film', href: to + '/bilder' }, ['Series', 'Season'].includes(x.Type) && { name: 'Folgen', sym: 'list', href: to + '/folgen' },
    own && { name: 'Metadaten aktualisieren …', sym: 'refresh', line: true, run: () => refresh({ ItemId: x.Id, Name: x.Name }, false) },
    { name: 'In der Mediathek öffnen', sym: 'out', href: inLibrary(x.Id), blank: true, line: !own }, ['Movie', 'Series', 'Episode'].includes(x.Type) && { name: 'Statistik', sym: 'chart', href: 'stats/title/' + x.Id },
    own && x.CanDelete && { name: 'Löschen …', sym: 'trash', danger: true, line: true, run: async () => { if (await remove(x)) await gone?.(); } }];
};

const ids = (x) => (foreign(x) ? badge('verbundener Server') : found(x).length ? h('span', { class: 'badges' }, found(x).map(([, n]) => badge(n))) : badge('nicht erkannt', 'warn', 'warn'));

// ---- Liste ----

async function list(ctx) {
  const libraries = (await api.get('Library/VirtualFolders', null, ctx.signal)).filter((l) => ['movies', 'tvshows', 'mixed', 'homevideos', undefined, null].includes(l.CollectionType)).sort((a, b) => a.Name.localeCompare(b.Name, 'de'));
  ctx.title('Filme und Serien', { sub: 'Einzelne Titel zuordnen, Angaben und Bilder ändern' });
  const orders = { name: ['SortName', true], added: ['DateCreated'], year: ['ProductionYear,SortName'], rating: ['CommunityRating,SortName'] };
  const l = listing(ctx, {
    search: 'Titel suchen', sorts: [['name'], ['added'], ['year'], ['rating']], none: empty('Noch kein Titel', 'Titel erscheinen, sobald eine Bibliothek eingelesen ist.'),
    filters: [{ key: 'kind', name: 'Art', segment: true, value: 'Movie', options: [['Movie', 'Filme'], ['Series', 'Serien'], ['BoxSet', 'Sammlungen']] },
      libraries.length > 1 && { key: 'library', name: 'Bibliothek', options: [['', 'Alle Bibliotheken'], ...libraries.map((x) => [x.ItemId, x.Name])] },
      { key: 'state', name: 'Stand', options: [['', 'Jeder Stand'], ['open', 'Nicht erkannt'], ['text', 'Ohne Beschreibung'], ['locked', 'Gesperrt']] }],
    load: (q) => {
      const [by, up] = orders[q.sortBy], none = q.state === 'open' ? false : null;
      return api.get('Items', { recursive: true, includeItemTypes: q.kind, parentId: q.library, searchTerm: q.search, startIndex: q.startIndex, limit: q.limit, sortBy: by, sortOrder: !!up === !q.reverse ? 'Ascending' : 'Descending', hasTmdbId: none, hasImdbId: none, hasTvdbId: none,
        hasOverview: q.state === 'text' ? false : null, isLocked: q.state === 'locked' ? true : null, fields: 'ProviderIds,Path,DateCreated,CanDelete,Settings', enableUserData: false, imageTypeLimit: 1, enableImageTypes: 'Primary' }, ctx.signal);
    },
    draw: (rows, order) => table([
      { name: 'Titel', sort: 'name', asc: true, value: (x) => h('div', { class: 'title' }, poster(x.ImageTags?.Primary && x.Id, kindOf(x)[1]), h('div', {}, h('a', { href: 'media/' + x.Id }, x.Name), h('small', {}, x.Path && !foreign(x) ? x.Path.split(/[\\/]/).pop() : ''))) },
      { name: 'Jahr', num: true, sort: 'year', value: (x) => x.ProductionYear ?? '–' }, { name: 'Erkannt bei', value: (x) => h('span', { class: 'badges' }, ids(x), x.LockData && badge('gesperrt', '', 'key')) },
      { name: 'Freigabe', opt: true, value: (x) => x.OfficialRating || '–' }, { name: 'Wertung', num: true, opt: true, sort: 'rating', value: (x) => (x.CommunityRating ? fmt.dec(x.CommunityRating) : '–') }, { name: 'Hinzugefügt', num: true, opt: true, sort: 'added', value: (x) => fmt.day(x.DateCreated) },
      { name: '', num: true, value: (x) => h('span', { style: { display: 'inline-flex' } }, !foreign(x) && searchable.includes(x.Type) && h('a', { class: 'button small', href: `media/${x.Id}/zuordnen` }, 'Zuordnen'), more(() => acts(x, l.again), `Mehr zu ${x.Name}`)) },
    ], rows, { ...order, row: (x) => ctx.go('media/' + x.Id), menu: (x) => acts(x, l.again), caption: 'Titel' }),
  });
  await l.again();
  return l.el;
}

// ---- Zuordnen ----

// Was jemand statt eines Titels einfügt: eine Kennung oder der Link zur Seite.
function reference(t) {
  const rules = [['Imdb', /\b(tt\d{6,10})\b/], ['Tmdb', /themoviedb\.org\/(?:movie|tv|collection)\/(\d+)/i], ['Tmdb', /^tmdb\D*(\d+)$/i], ['Tvdb', /^tvdb\D*(\d+)$/i], ['AniList', /anilist\.co\/anime\/(\d+)/i]];
  for (const [k, r] of rules) { const m = r.exec(t.trim()); if (m) return { ids: { [k]: m[1] } }; }
  const slug = /thetvdb\.com\/(?:series|movies)\/([\w-]+)/i.exec(t); // im Link steht dort keine Nummer
  return slug ? { name: slug[1].replaceAll('-', ' ') } : { name: t.trim() };
}

function assign(ctx, d) {
  const name = h('input', { type: 'search', value: d.Name, 'aria-label': 'Titel, Kennung oder Link' }), year = h('input', { type: 'number', min: 1850, max: 2100, value: d.ProductionYear ?? '', placeholder: 'Jahr', 'aria-label': 'Jahr', style: { width: '6.5rem' } });
  const hits = h('div', { class: 'live-view' });
  let turn = 0;
  const take = async (r) => {
    const images = h('input', { type: 'checkbox', checked: true });
    if (!await dialog({ title: 'Zuordnen?', body: () => [h('p', {}, `„${d.Name}“ wird „${r.Name}${r.ProductionYear ? ` (${r.ProductionYear})` : ''}“. Beschreibung, Mitwirkende und alles Übrige kommen neu.`), h('label', { class: 'check' }, images, 'Vorhandene Bilder ersetzen')],
      actions: (close) => [button('Abbrechen', () => close(false)), button('Zuordnen', async () => { await api.post('Items/RemoteSearch/Apply/' + d.Id, r, { replaceAllImages: images.checked }); close(true); }, { kind: 'primary' })] })) return;
    toast(d.Type === 'Series' ? 'Zugeordnet. Staffeln und Folgen kommen nach.' : 'Zugeordnet.');
    await ctx.go('media/' + d.Id);
  };
  const run = async () => {
    const mine = ++turn, { ids: known, name: text } = reference(name.value);
    if (!known && !text) { name.focus(); return; }
    hits.replaceChildren(card('', {}, h('p', { class: 'muted', role: 'status' }, 'Suche bei den Anbietern …')));
    let l;
    try { l = await api.post('Items/RemoteSearch/' + d.Type, { ItemId: d.Id, SearchInfo: { Name: text ?? '', Year: !known && year.value ? Number(year.value) : null, ProviderIds: known ?? {}, MetadataLanguage: d.PreferredMetadataLanguage || null, MetadataCountryCode: d.PreferredMetadataCountryCode || null } }); } catch (e) {
      if (mine === turn) hits.replaceChildren(card('', {}, empty('Die Suche hat nicht geklappt.', e.message, button('Noch einmal', run))));
      return;
    }
    if (mine !== turn || ctx.signal.aborted) return;
    const now = (r) => sites.some(([k]) => r.ProviderIds?.[k] && r.ProviderIds[k] === d.ProviderIds?.[k]);
    hits.replaceChildren(card('', {}, l.length ? h('ul', { class: 'rows hits' }, l.map((r) => h('li', { menu: () => [r.Name, { name: 'Zuordnen …', sym: 'check', run: () => take(r) }, ...links(r, d.Type)] }, picture(r.ImageUrl, kindOf(d)[1], 'poster big'), h('div', {}, h('b', {}, r.Name), ' ', h('span', { class: 'muted' }, r.ProductionYear ?? ''),
      h('span', { class: 'badges' }, badge(r.SearchProviderName), now(r) && badge('jetzt zugeordnet', 'good', 'check')), r.Overview && h('small', {}, r.Overview), h('span', { class: 'links' }, links(r, d.Type).map((x) => h('a', { href: x.href, target: '_blank', rel: 'noopener' }, x.site)))),
    button(now(r) ? 'Neu holen' : 'Zuordnen', () => take(r), { kind: now(r) ? '' : 'primary', small: true })))) : empty('Nichts gefunden', 'Oft hilft der Originaltitel, ein Versuch ohne Jahr oder der Link von TMDb oder IMDb.')));
  };
  const file = d.Path && h('p', { class: 'muted', style: { 'overflow-wrap': 'anywhere' } }, d.Path);
  run();
  const locked = d.LockData && h('div', { class: 'note warn' }, icon('key'), h('div', {}, 'Die Angaben dieses Titels sind gesperrt. Solange das so ist, ändert eine neue Zuordnung nur die Kennung.'), button('Entsperren', async () => { await api.post('Items/' + d.Id, { ...await api.get('Items/' + d.Id), LockData: false }); await ctx.reload(); }, { small: true }));
  return h('div', { class: 'spaced' }, locked, card('Richtigen Eintrag suchen', { sub: 'Nach Titel oder genau: IMDb-Kennung (tt…) oder der Link von IMDb, TMDb, TVDB oder AniList.' }, h('form', { class: 'filters assign', onsubmit: (e) => { e.preventDefault(); run(); } }, name, year, button('Suchen', null, { kind: 'primary', sym: 'search', type: 'submit' })), file), hits);
}

function links(r, type) {
  const tv = type === 'Series', p = r.ProviderIds ?? {};
  return [p.Tmdb && ['TMDb', `https://www.themoviedb.org/${tv ? 'tv' : type === 'BoxSet' ? 'collection' : 'movie'}/${encodeURIComponent(p.Tmdb)}`], p.Imdb && ['IMDb', `https://www.imdb.com/title/${encodeURIComponent(p.Imdb)}/`],
    p.Tvdb && ['TVDB', `https://thetvdb.com/dereferrer/${tv ? 'series' : 'movie'}/${encodeURIComponent(p.Tvdb)}`]].filter(Boolean).map(([site, href], i) => ({ name: `Bei ${site} ansehen`, site, sym: 'out', href, blank: true, line: !i }));
}

// ---- Bilder ----

const shapes = [['Primary', 'Plakat', 'tall'], ['Backdrop', 'Hintergrund', 'wide'], ['Logo', 'Logo', 'clear'], ['Thumb', 'Vorschaubild', 'wide'], ['Banner', 'Banner', 'banner'], ['Art', 'Freigestelltes Bild', 'clear'], ['Disc', 'Datenträger', 'round'], ['Box', 'Hülle', 'tall'], ['BoxRear', 'Rückseite', 'tall']];

function search(d, type, title) {
  const grid = h('div', { class: 'live-view' }), all = h('input', { type: 'checkbox', onchange: () => run() }), from = h('select', { 'aria-label': 'Anbieter', onchange: () => run() }, h('option', { value: '' }, 'Alle Anbieter'));
  let turn = 0, close;
  const take = async (e, x) => {
    if (grid.querySelector('.busy')) return;
    e.classList.add('busy');
    try { await api.post(`Items/${d.Id}/RemoteImages/Download`, undefined, { type, imageUrl: x.Url }); close(true); } catch (y) { toast(y.message, 'bad'); } finally { e.classList.remove('busy'); }
  };
  const run = async () => {
    const mine = ++turn;
    grid.replaceChildren(h('p', { class: 'muted', role: 'status' }, 'Suche bei den Anbietern …'));
    try {
      const r = await api.get(`Items/${d.Id}/RemoteImages`, { type, includeAllLanguages: all.checked, providerName: from.value, limit: 60 });
      if (mine !== turn) return;
      if (from.options.length === 1) for (const p of r.Providers) from.append(h('option', { value: p }, p));
      grid.replaceChildren(r.Images.length ? h('div', { class: 'shots pickable' }, r.Images.map((x) => { const e = h('button', { type: 'button', class: 'shot', onclick: () => take(e, x) }, h('img', { src: x.ThumbnailUrl || x.Url, alt: '', loading: 'lazy' }), h('small', {}, [x.Width && `${x.Width} × ${x.Height}`, x.Language?.toUpperCase(), x.ProviderName].filter(Boolean).join(' · '))); return e; }))
        : empty('Kein Bild gefunden', d.ProviderIds && !found(d).length ? 'Der Titel ist noch nicht zugeordnet, deshalb kennt ihn kein Anbieter.' : all.checked ? null : 'Vielleicht gibt es eins in einer anderen Sprache.'));
    } catch (e) { if (mine === turn) grid.replaceChildren(empty('Die Suche hat nicht geklappt.', e.message)); }
  };
  run();
  return dialog({ title: `${title} suchen`, wide: true, body: (c) => { close = c; return [h('div', { class: 'filters' }, from, h('label', { class: 'check' }, all, 'Alle Sprachen')), grid]; }, actions: (close) => button('Schließen', () => close()) });
}

const pickFile = () => new Promise((done) => { const i = h('input', { type: 'file', accept: 'image/png,image/jpeg,image/webp,image/gif' }); i.addEventListener('change', () => done(i.files[0])); i.addEventListener('cancel', () => done()); i.click(); });
const base64 = (f) => new Promise((done, bad) => { const r = new FileReader(); r.onload = () => done(r.result.split(',')[1]); r.onerror = () => bad(new Error('Die Datei ließ sich nicht lesen.')); r.readAsDataURL(f); });

async function images(ctx, d) {
  const box = h('div', { class: 'spaced' }), path = 'Items/' + d.Id + '/Images';
  const offers = new Set((await api.get(`Items/${d.Id}/RemoteImages/Providers`, null, ctx.signal)).flatMap((p) => p.SupportedImages));
  const load = async () => {
    const l = await api.get(path, null, ctx.signal);
    box.replaceChildren(...shapes.filter(([t]) => offers.has(t) || l.some((x) => x.ImageType === t)).map(([type, name, shape]) => {
      const title = type === 'Primary' && d.Type === 'Episode' ? 'Standbild' : name, mine = l.filter((x) => x.ImageType === type), many = type === 'Backdrop';
      const at = (x) => `${path}/${type}` + (many ? '/' + (x.ImageIndex ?? 0) : '');
      const drop = async (x) => { if (await ask('Bild löschen?', `Das Bild „${title}“ von „${d.Name}“ wird gelöscht.`, { ok: 'Löschen', danger: true })) { await api.del(at(x)); await load(); } };
      const find = async () => { if (await search(d, type, title)) { toast('Das Bild ist gespeichert.'); await load(); } };
      const upload = async () => { const f = await pickFile(); if (!f) return; await api.send(`${path}/${type}`, await base64(f), f.type); toast('Das Bild ist gespeichert.'); await load(); };
      return card(title, { sub: many ? 'Mehrere sind möglich, das erste gilt zuerst.' : null, actions: [offers.has(type) && button('Suchen', find, { sym: 'search', small: true }), button('Hochladen', upload, { sym: 'up', small: true })] },
        mine.length ? h('div', { class: 'shots ' + (type === 'Primary' && d.Type === 'Episode' ? 'wide' : shape) }, mine.map((x) => { const menu = () => [title, { name: 'In voller Größe ansehen', sym: 'out', href: href(at(x), { tag: x.ImageTag }), blank: true }, many && x.ImageIndex > 0 && { name: 'Nach vorn', sym: 'up', run: async () => { await api.post(`${at(x)}/Index`, undefined, { newIndex: 0 }); await load(); } }, { name: 'Löschen …', sym: 'trash', danger: true, line: true, run: () => drop(x) }];
          return h('div', { class: 'shot', menu }, h('img', { src: String(href(at(x), { tag: x.ImageTag, maxWidth: 480, quality: 90 })), alt: title, loading: 'lazy' }), h('small', {}, [x.Width > 0 && `${x.Width} × ${x.Height}`, x.Size > 0 && fmt.bytes(x.Size)].filter(Boolean).join(' · ')), more(menu)); })) : h('p', { class: 'muted' }, 'Kein Bild vorhanden.'));
    }));
  };
  await load();
  return box;
}

// ---- Folgen ----

async function episodes(ctx, d) {
  const season = d.Type === 'Season', series = season ? d.SeriesId : d.Id;
  const whose = (x) => (x.Path ? x : { ...x, away: foreign(d) });
  const load = async () => (await api.get(`Shows/${series}/Episodes`, { seasonId: season ? d.Id : null, fields: 'Overview,Path,ProviderIds,CanDelete', enableUserData: false, isMissing: false }, ctx.signal)).Items.map(whose);
  const [rows, seasons] = await Promise.all([load(), season ? [] : api.get(`Shows/${series}/Seasons`, { enableUserData: false, isMissing: false, fields: 'Path,CanDelete' }, ctx.signal).then((r) => r.Items.map(whose))]);
  const l = listing(ctx, {
    key: 'folgen.', rows, search: 'Folge suchen', text: (x) => x.Name + ' ' + number(x), none: 'Keine Folge vorhanden', frame: (...x) => h('div', {}, ...x),
    filters: [seasons.length > 1 && { key: 'season', name: 'Staffel', options: [['', 'Alle Staffeln'], ...seasons.map((s) => [s.Id, s.Name])], test: (x, v) => x.SeasonId === v }, { key: 'state', name: 'Stand', options: [['', 'Jeder Stand'], ['open', 'Nicht erkannt'], ['text', 'Ohne Beschreibung']], test: (x, v) => (v === 'text' ? !x.Overview : !found(x).length) }],
    sorts: [['order', '', () => 0], ['aired', '', (a, b) => new Date(b.PremiereDate ?? 0) - new Date(a.PremiereDate ?? 0)]],
    draw: (l2, order) => table([{ name: 'Folge', sort: 'order', asc: true, value: (x) => h('div', { class: 'title' }, poster(x.ImageTags?.Primary && x.Id, 'tv', 'poster wide small'), h('div', {}, h('a', { href: 'media/' + x.Id }, x.Name), h('small', {}, number(x)))) }, { name: 'Beschreibung', opt: true, value: (x) => h('small', { class: 'two-lines' }, x.Overview ?? '–') },
      { name: 'Ausgestrahlt', num: true, sort: 'aired', value: (x) => aired(x.PremiereDate) }, { name: 'Erkannt bei', value: ids }], l2, { ...order, row: (x) => ctx.go('media/' + x.Id), menu: (x) => acts(x, async () => l.show(await load())), caption: 'Folgen' }),
  });
  return h('div', { class: 'spaced' }, seasons.length > 0 && card('Staffeln', {}, h('div', { class: 'buttons' }, seasons.map((s) => h('a', { class: 'button small', href: 'media/' + s.Id, menu: () => acts(s, ctx.reload) }, s.Name)))), card('Folgen', {}, l.el));
}

// ---- Datei ----

const files = (d) => h('div', { class: 'spaced' }, (d.MediaSources ?? []).map((m, i, all) => {
  const of = (t) => (m.MediaStreams ?? []).filter((s) => s.Type === t).map((s) => h('div', {}, s.DisplayTitle || s.Codec));
  const facts = [foreign(d) ? ['Datei', (m.Path ?? '').split('/').pop()] : ['Pfad', m.Path], ['Größe', m.Size && fmt.bytes(m.Size)], ['Länge', m.RunTimeTicks && fmt.clock(m.RunTimeTicks)], ['Format', m.Container], ['Datenrate', m.Bitrate && fmt.bits(m.Bitrate / 8)], ['Bild', of('Video')], ['Ton', of('Audio')], ['Untertitel', of('Subtitle')]].filter(([, v]) => v && v.length !== 0);
  return card(all.length > 1 ? m.Name || `Fassung ${i + 1}` : 'Datei', {}, h('dl', { class: 'facts' }, facts.map(([k, v]) => [h('dt', {}, k), h('dd', {}, v)])));
}));

// ---- Angaben ----

const roles = [['Actor', 'Darsteller'], ['GuestStar', 'Gastrolle'], ['Director', 'Regie'], ['Writer', 'Drehbuch'], ['Producer', 'Produktion'], ['Creator', 'Idee'], ['Composer', 'Musik'], ['Conductor', 'Dirigent'], ['Lyricist', 'Liedtext'], ['Editor', 'Schnitt'], ['Unknown', 'Anderes']];

// Mitwirkende: Name, Aufgabe, Rolle; die Reihenfolge ist die der Anzeige.
function cast(value, changed) {
  let l = (value ?? []).map((p) => ({ ...p })), all = false;
  const box = h('div', { class: 'cast' }), few = 12;
  const line = (p, i) => {
    const set = (k) => (e) => { p[k] = e.target.value; changed(); }, known = roles.some(([k]) => k === (p.Type || 'Unknown'));
    const type = h('select', { 'aria-label': 'Aufgabe', onchange: set('Type') }, [...roles, ...(known ? [] : [[p.Type, p.Type]])].map(([v, t]) => h('option', { value: v }, t)));
    type.value = p.Type || 'Unknown';
    const move = (n) => { [l[i], l[i + n]] = [l[i + n], l[i]]; draw(); changed(); };
    return h('div', {}, h('input', { type: 'text', value: p.Name ?? '', placeholder: 'Name', 'aria-label': 'Name', oninput: set('Name') }), type, h('input', { type: 'text', value: p.Role ?? '', placeholder: 'Rolle', 'aria-label': 'Rolle', oninput: set('Role') }),
      h('span', {}, h('button', { type: 'button', class: 'ghost small square', disabled: !i, 'aria-label': 'Nach oben', onclick: () => move(-1) }, icon('up')), h('button', { type: 'button', class: 'ghost small square', 'aria-label': 'Entfernen', onclick: () => { l.splice(i, 1); draw(); changed(); } }, icon('trash'))));
  };
  const draw = () => box.replaceChildren(...(all ? l : l.slice(0, few)).map(line), h('div', { class: 'buttons' }, !all && l.length > few && button(`Alle ${fmt.num(l.length)} zeigen`, () => { all = true; draw(); }, { small: true }), button('Hinzufügen', () => { l.unshift({ Name: '', Type: 'Actor', Role: '' }); draw(); changed(); box.querySelector('input').focus(); }, { small: true, sym: 'plus' })));
  draw();
  return { el: box, get: () => l.filter((p) => p.Name?.trim()).map((p) => ({ Name: p.Name.trim(), Role: p.Role ?? '', Type: p.Type || 'Unknown' })) };
}

const text = (key, label, help, extra) => ({ key, label, help, ...extra });
const lines = (key, label, help) => ({ key, label, help, type: 'list', lines: true });
const date = (key, label) => ({ key, label, type: 'date', read: (o) => (o[key] ?? '').slice(0, 10), write: (o, v) => { o[key] = v ? v + 'T00:00:00.0000000Z' : null; } });
const count = (key, label, extra) => ({ key, label, type: 'number', nullable: true, ...extra });

async function details(ctx, d, head) {
  const info = await api.get(`Items/${d.Id}/MetadataEditor`, null, ctx.signal), is = (...k) => k.includes(d.Type);
  const ratings = info.ParentalRatingOptions.map((r) => r.Name), usual = ratings.filter((n) => /^[A-Z]{2,5}-\w+$/.test(n));
  const show = { Tmdb: 'TMDb', TmdbCollection: 'TMDb (Sammlung)', Tvdb: 'TVDB' };
  const source = { load: () => api.get('Items/' + d.Id), save: (o) => api.post('Items/' + d.Id, o) };
  const groups = [
    { title: 'Titel', fields: [text('Name', 'Titel', null, { required: true, wide: true }), text('OriginalTitle', 'Originaltitel', null, { wide: true }), text('ForcedSortName', 'Sortieren als', 'Leer: nach dem Titel, ohne Artikel am Anfang.', { wide: true }),
      { key: 'Overview', label: 'Beschreibung', type: 'area', rows: 6 }, is('Movie', 'Series', 'Trailer') && { key: 'Taglines', label: 'Werbezeile', wide: true, read: (o) => o.Taglines?.[0] ?? '', write: (o, v) => { o.Taglines = v ? [v] : []; } }].filter(Boolean) },
    { title: 'Einordnung', fields: [is('Episode') && count('ParentIndexNumber', 'Staffel', { min: 0 }), is('Episode', 'Season') && count('IndexNumber', is('Season') ? 'Nummer der Staffel' : 'Nummer der Folge', { min: 0 }),
      date('PremiereDate', is('Series', 'Season', 'Episode') ? 'Erstausstrahlung' : 'Erschienen'), is('Series') && date('EndDate', 'Letzte Folge'), count('ProductionYear', 'Jahr', { min: 1850, max: 2100 }), is('Series') && { key: 'Status', label: 'Stand', type: 'select', read: (o) => o.Status ?? '', options: [['', 'Keine Angabe'], ['Continuing', 'Läuft noch'], ['Ended', 'Beendet'], ['Unreleased', 'Noch nicht erschienen']] },
      text('OfficialRating', 'Altersfreigabe', 'Zum Beispiel FSK-12.', { suggest: usual.length ? usual : ratings }), count('CommunityRating', 'Wertung', { min: 0, max: 10, step: 0.1, unit: 'von 10' }), is('Movie') && count('CriticRating', 'Kritiken', { min: 0, max: 100, unit: 'von 100' }),
      lines('Genres', 'Genres', 'Eins je Zeile.'), { ...lines('Studios', is('Series', 'Season') ? 'Sender und Studios' : 'Studios', 'Eins je Zeile.'), read: (o) => (o.Studios ?? []).map((x) => x.Name), write: (o, v) => { o.Studios = v.map((Name) => ({ Name })); } }, lines('Tags', 'Schlagwörter', 'Eins je Zeile. Der Jugendschutz der Benutzer kann danach filtern.'), is('Movie', 'Series') && lines('ProductionLocations', 'Länder', 'Eins je Zeile.')].filter(Boolean) },
    !is('Season', 'BoxSet') && { title: 'Mitwirkende', fields: [{ key: 'People', label: 'Personen', build: cast, read: (o) => o.People ?? [] }] },
    info.ExternalIdInfos.length > 0 && { title: 'Kennungen', sub: searchable.includes(d.Type) ? 'Bequemer geht es mit „Zuordnen“. Wer sie hier ändert, holt die Angaben danach mit „Aktualisieren“ neu.' : null, fields: info.ExternalIdInfos.map((x) => ({ key: 'ProviderIds.' + x.Key, label: show[x.Key] ?? x.Name, read: (o) => o.ProviderIds?.[x.Key] ?? '', write: (o, v) => { o.ProviderIds ??= {}; if (v) o.ProviderIds[x.Key] = v; else delete o.ProviderIds[x.Key]; } })) },
    { title: 'Vor Änderungen schützen', sub: 'Was hier gesperrt ist, überschreibt kein Einlesen und keine Aktualisierung.', fields: [{ key: 'LockData', label: 'Alles sperren', type: 'bool' }, { key: 'LockedFields', label: 'Nur einzelne Angaben sperren', type: 'checks', show: (v) => !v('LockData'),
      options: [['Name', 'Titel'], ['Overview', 'Beschreibung'], ['Genres', 'Genres'], ['OfficialRating', 'Altersfreigabe'], ['Cast', 'Mitwirkende'], ['Studios', 'Studios'], ['Tags', 'Schlagwörter'], ['ProductionLocations', 'Länder'], ['Runtime', 'Länge']] }] },
    { title: 'Sprache der Angaben', fields: [{ key: 'PreferredMetadataLanguage', label: 'Sprache', type: 'select', read: (o) => o.PreferredMetadataLanguage ?? '', options: async () => [['', 'Wie die Bibliothek'], ...(await languages()).slice(1)] }, { key: 'PreferredMetadataCountryCode', label: 'Land', type: 'select', read: (o) => o.PreferredMetadataCountryCode ?? '', options: async () => [['', 'Wie die Bibliothek'], ...(await countries()).slice(1)] }] },
  ].filter(Boolean);
  return form(ctx, { sources: { item: source }, groups, saved: (x) => head(x.item) });
}

// ---- Seite eines Titels ----

async function edit(ctx, id, tab = '') {
  const d = await api.get('Items/' + id, null, ctx.signal), [kind] = kindOf(d), part = ['Season', 'Episode'].includes(d.Type);
  if (!d.Path && part && d.SeriesId) d.away = foreign(await api.get('Items/' + d.SeriesId, null, ctx.signal));
  const own = !foreign(d);
  const back = d.Type === 'Episode' && d.SeasonId ? [`media/${d.SeasonId}/folgen`, `${d.SeriesName}, ${d.SeasonName ?? 'Staffel'}`] : part && d.SeriesId ? [`media/${d.SeriesId}/folgen`, d.SeriesName] : ['media' + (['Series', 'BoxSet'].includes(d.Type) ? '?kind=' + d.Type : ''), 'Filme und Serien'];
  // Eine Aktualisierung läuft im Hintergrund; ist sie durch, zeigt die Seite das Neue.
  const renew = async () => {
    if (!await refresh({ ItemId: id, Name: d.Name }, false)) return;
    for (let n = 0; n < 20 && !ctx.signal.aborted; n++) {
      await new Promise((r) => setTimeout(r, 1500));
      const now = await api.get('Items/' + id, null, ctx.signal).catch(() => null);
      if (now && now.Etag !== d.Etag) { if (!ctx.guard?.()) { toast('Die Angaben sind neu.'); await ctx.reload(); } return; }
    }
  };
  const head = (x) => ctx.title(x.Name, { back, sub: [kind, number(x), x.ProductionYear, x.OfficialRating].filter(Boolean).join(' · '), actions: [h('a', { class: 'button', href: inLibrary(id), target: '_blank', rel: 'noopener' }, icon('out'), 'In der Mediathek'), own && button('Aktualisieren', renew, { sym: 'refresh' }), own && x.CanDelete && button('Löschen', async () => {
    if (!await remove(x)) return;
    ctx.guard = null;
    ctx.go(back[0]);
  }, { kind: 'danger', sym: 'trash' })] });
  head(d);
  const tabs = [own && ['', 'Angaben'], own && searchable.includes(d.Type) && ['zuordnen', 'Zuordnen'], own && ['bilder', 'Bilder'], ['Series', 'Season'].includes(d.Type) && ['folgen', 'Folgen'], d.MediaSources?.length > 0 && ['datei', 'Datei']].filter(Boolean);
  if (!own && !tab) tab = tabs[0]?.[0];
  const nav = h('nav', { class: 'tabs', 'aria-label': d.Name }, tabs.map(([p, n]) => h('a', { href: `media/${id}${p && '/' + p}`, 'aria-current': p === tab ? 'page' : null }, n)));
  const page = { '': details, zuordnen: assign, bilder: images, folgen: episodes, datei: (_, x) => files(x) }[tab];
  const note = !own ? h('div', { class: 'note' }, icon('link'), h('div', {}, 'Dieser Titel liegt auf einem verbundenen Server. Angaben und Bilder lassen sich nur dort ändern.')) :
    !part && searchable.includes(d.Type) && !found(d).length && tab !== 'zuordnen' && h('div', { class: 'note warn' }, icon('warn'), h('div', {}, 'Diesen Titel hat kein Anbieter erkannt. Such den richtigen Eintrag, dann kommen Beschreibung, Bilder und Mitwirkende von selbst.'), h('a', { class: 'button small', href: `media/${id}/zuordnen` }, 'Zuordnen'));
  if (!page || !tabs.some(([p]) => p === tab)) return h('div', {}, nav, note, own ? empty('Diese Seite gibt es nicht.') : null);
  return h('div', {}, nav, note, await page(ctx, d, head));
}

export default (ctx) => (ctx.rest[0] ? edit(ctx, ctx.rest[0], ctx.rest[1]) : list(ctx));
