// Bibliotheken: Ordner, Metadaten und Bilder je Bibliothek.
import { api, ask, badge, button, dialog, empty, enter, fmt, h, href, icon, listing, more, poll, poster, toast } from './core.js';
import { countries, folder, form, languages } from './form.js';

const types = { movies: ['Filme', 'film'], tvshows: ['Serien', 'tv'], music: ['Musik', 'music'], musicvideos: ['Musikvideos', 'music'], homevideos: ['Eigene Videos und Fotos', 'film'], books: ['Bücher und Hörbücher', 'list'], boxsets: ['Sammlungen', 'archive'], mixed: ['Filme und Serien gemischt', 'folder'] };
const kinds = { Movie: 'Filme', Series: 'Serien', Season: 'Staffeln', Episode: 'Folgen', MusicAlbum: 'Alben', MusicArtist: 'Interpreten', Audio: 'Titel', MusicVideo: 'Musikvideos', Video: 'Videos', Photo: 'Fotos', Book: 'Bücher', AudioBook: 'Hörbücher', BoxSet: 'Sammlungen' };
const all = () => api.get('Library/VirtualFolders');

const scan = async (l) => {
  await api.post(`Items/${l.ItemId}/Refresh`, undefined, { Recursive: true, metadataRefreshMode: 'Default', imageRefreshMode: 'Default' });
  toast(`„${l.Name}“ wird eingelesen.`);
};

// Metadaten einer Bibliothek (all) oder eines Titels neu holen; Ergebnis: ob es losging.
export async function refresh(l, all = true) {
  const mode = h('select', {}, [['missing', 'Fehlende Metadaten und Bilder ergänzen'], ['all', 'Alle Metadaten neu abrufen und ersetzen']].map(([v, t]) => h('option', { value: v }, t)));
  const images = h('input', { type: 'checkbox' });
  if (!await dialog({ title: 'Metadaten aktualisieren', body: () => [h('label', { class: 'stack' }, h('span', {}, `${all ? 'Für alle Titel in' : 'Für'} „${l.Name}“`), mode), h('label', { class: 'check' }, images, 'Vorhandene Bilder ersetzen'), h('small', {}, 'Gesperrte Felder bleiben, wie sie sind.' + (all ? ' Das kann bei großen Bibliotheken Stunden dauern.' : ''))],
    actions: (close) => [button('Abbrechen', () => close(false)), button('Starten', () => close(true), { kind: 'primary' })] })) return false;
  await api.post(`Items/${l.ItemId}/Refresh`, undefined, { Recursive: true, metadataRefreshMode: 'FullRefresh', imageRefreshMode: 'FullRefresh', replaceAllMetadata: mode.value === 'all', replaceAllImages: images.checked });
  toast('Die Aktualisierung läuft.');
  return true;
}

async function rename(l) {
  const n = await enter('Bibliothek umbenennen', 'Name', l.Name);
  if (!n || n === l.Name) return null;
  await api.post('Library/VirtualFolders/Name', undefined, { name: l.Name, newName: n, refreshLibrary: false });
  toast('Umbenannt.');
  return n;
}

async function remove(l) {
  if (!await ask('Bibliothek entfernen?', `„${l.Name}“ verschwindet mit allen Angaben aus der Mediathek. Die Dateien auf der Platte bleiben.`, { ok: 'Entfernen', danger: true, type: l.Name })) return false;
  await api.del('Library/VirtualFolders', { name: l.Name, refreshLibrary: true });
  toast('Die Bibliothek ist entfernt.');
  return true;
}

async function addFolder(l) {
  const p = await folder(l.Locations[0] ?? '');
  if (!p) return false;
  await api.post('Library/VirtualFolders/Paths', { Name: l.Name, PathInfo: { Path: p } }, { refreshLibrary: true });
  toast('Der Ordner wird eingelesen.');
  return true;
}

async function create(ctx) {
  const name = h('input', { type: 'text', autocomplete: 'off', autofocus: true }), type = h('select', {}, Object.entries(types).filter(([k]) => k !== 'boxsets').map(([k, [t]]) => h('option', { value: k }, t)));
  const paths = [], list = h('ul', { class: 'rows' });
  const draw = () => list.replaceChildren(...paths.map((p, i) => h('li', {}, h('div', {}, p), button('', () => { paths.splice(i, 1); draw(); }, { sym: 'trash', title: 'Entfernen', kind: 'ghost', small: true }))));
  const done = await dialog({
    title: 'Bibliothek anlegen', wide: true,
    body: () => [h('label', { class: 'stack' }, h('span', {}, 'Name'), name), h('label', { class: 'stack' }, h('span', {}, 'Inhalt'), type), h('div', { class: 'stack' }, h('span', {}, 'Ordner'), list, h('div', {}, button('Ordner hinzufügen', async () => { const p = await folder(paths.at(-1) ?? ''); if (p && !paths.includes(p)) { paths.push(p); draw(); } }, { sym: 'plus' })))],
    actions: (close) => [button('Abbrechen', () => close()), button('Anlegen', async () => {
      const n = name.value.trim();
      if (!n) { name.focus(); throw new Error('Der Name fehlt.'); }
      if (!paths.length) throw new Error('Mindestens ein Ordner wird gebraucht.');
      const o = await api.get('Libraries/AvailableOptions', { libraryContentType: type.value === 'mixed' ? '' : type.value, isNewLibrary: true });
      const on = (l) => (l ?? []).filter((x) => x.DefaultEnabled).map((x) => x.Name), names = (l) => (l ?? []).map((x) => x.Name);
      await api.post('Library/VirtualFolders', { LibraryOptions: {
        Enabled: true, EnablePhotos: true, EnableRealtimeMonitor: true, EnableAutomaticSeriesGrouping: type.value === 'tvshows', AutomaticRefreshIntervalDays: 0, SeasonZeroDisplayName: 'Specials', PathInfos: paths.map((Path) => ({ Path })), MetadataSavers: on(o.MetadataSavers), SaveSubtitlesWithMedia: true, SaveLyricsWithMedia: false, AllowEmbeddedSubtitles: 'AllowAll',
        TypeOptions: (o.TypeOptions ?? []).map((t) => ({ Type: t.Type, MetadataFetchers: on(t.MetadataFetchers), MetadataFetcherOrder: names(t.MetadataFetchers), ImageFetchers: on(t.ImageFetchers), ImageFetcherOrder: names(t.ImageFetchers), ImageOptions: t.DefaultImageOptions ?? [], SimilarItemProviders: on(t.SimilarItemProviders), SimilarItemProviderOrder: names(t.SimilarItemProviders) })),
      } }, { name: n, collectionType: type.value === 'mixed' ? 'mixed' : type.value, refreshLibrary: true });
      close(n);
    }, { kind: 'primary', type: 'submit' })],
  });
  if (!done) return;
  toast('Die Bibliothek ist angelegt und wird eingelesen.');
  const l = (await all()).find((x) => x.Name === done);
  ctx.go(l ? 'libraries/' + l.ItemId : 'libraries');
}

async function list(ctx) {
  ctx.title('Bibliotheken', { actions: [button('Alle einlesen', async () => { await api.post('Library/Refresh'); toast('Alle Bibliotheken werden eingelesen.'); }, { sym: 'refresh' }), button('Bibliothek anlegen', () => create(ctx), { kind: 'primary', sym: 'plus' })] });
  const byName = (a, b) => a.Name.localeCompare(b.Name, 'de', { numeric: true });
  const kind = (x) => types[x.CollectionType ?? 'mixed'] ?? types.mixed, busy = (x) => x.RefreshProgress !== undefined && x.RefreshProgress !== null, off = (x) => x.LibraryOptions?.Enabled === false;
  const acts = (x) => {
    const own = x.Locations.length > 0, again = async (done) => { if (await done) await load(); };
    return [x.Name, { name: 'Einstellungen', sym: 'gear', href: 'libraries/' + x.ItemId }, { name: 'In der Mediathek öffnen', sym: 'out', href: href('web/').href + '#/list?parentId=' + x.ItemId, blank: true }, ['movies', 'tvshows', 'mixed'].includes(x.CollectionType ?? 'mixed') && { name: 'Titel bearbeiten', sym: 'film', href: `media?${x.CollectionType === 'tvshows' ? 'kind=Series&' : ''}library=${x.ItemId}` },
      own && { name: 'Einlesen', sym: 'refresh', line: true, disabled: busy(x), run: () => scan(x) }, own && { name: 'Metadaten aktualisieren …', sym: 'download', run: () => refresh(x) }, own && { name: 'Ordner hinzufügen …', sym: 'plus', run: () => again(addFolder(x)) },
      { name: 'Umbenennen …', sym: 'edit', line: true, run: () => again(rename(x)) }, { name: off(x) ? 'Wieder anzeigen' : 'Ausblenden', sym: 'power', run: async () => {
        const { LibraryOptions: o } = (await all()).find((y) => y.ItemId === x.ItemId);
        await api.post('Library/VirtualFolders/LibraryOptions', { Id: x.ItemId, LibraryOptions: { ...o, Enabled: off(x) } });
        toast(off(x) ? `„${x.Name}“ ist wieder zu sehen.` : `„${x.Name}“ sieht jetzt niemand mehr, die Angaben bleiben.`);
        await load();
      } }, { name: 'Entfernen …', sym: 'trash', danger: true, line: true, run: () => again(remove(x)) }];
  };
  const l = listing(ctx, {
    search: 'Name oder Ordner suchen', text: (x) => [x.Name, ...x.Locations].join(' '), cards: true, frame: (...x) => h('div', {}, ...x),
    filters: [{ key: 'type', name: 'Art', options: (rows) => [['', 'Alle Arten'], ...Object.values(types).filter((t) => rows.some((x) => kind(x) === t)).map(([n]) => [n, n])], test: (x, v) => kind(x)[0] === v },
      { key: 'state', name: 'Stand', options: [['', 'Jeder Stand'], ['busy', 'Wird eingelesen'], ['off', 'Ausgeschaltet'], ['remote', 'Ohne eigene Ordner']], test: (x, v) => (v === 'busy' ? busy(x) : v === 'off' ? off(x) : !x.Locations.length) }],
    sorts: [['name', 'Nach Name', byName], ['type', 'Nach Art', (a, b) => kind(a)[0].localeCompare(kind(b)[0], 'de') || byName(a, b)]],
    none: empty('Noch keine Bibliothek', 'Eine Bibliothek fasst Ordner mit Filmen, Serien oder Musik zusammen.'),
    draw: (l) => h('div', { class: 'people wide' }, l.map((x) => {
      const [t, sym] = kind(x);
      return h('section', { class: 'card spaced', menu: () => acts(x) }, h('div', { class: 'title' }, poster(x.PrimaryImageItemId || x.ItemId, sym, 'poster wide'), h('div', {}, h('a', { href: 'libraries/' + x.ItemId }, h('strong', {}, x.Name)), h('small', {}, t), off(x) && badge('ausgeschaltet', 'warn')), more(() => acts(x), `Mehr zu ${x.Name}`)),
        busy(x) ? h('div', {}, h('div', { class: 'meter' }, h('i', { style: { width: x.RefreshProgress + '%' } })), h('small', {}, `wird eingelesen, ${fmt.pct(Math.round(x.RefreshProgress))}`)) : h('small', { style: { display: 'block', 'overflow-wrap': 'anywhere' } }, x.Locations.length ? x.Locations.join(', ') : 'von einem verbundenen Server oder ohne Ordner'),
        h('div', { class: 'actions' }, x.Locations.length > 0 && button('Einlesen', () => scan(x), { sym: 'refresh', small: true }), h('a', { class: 'button', href: 'libraries/' + x.ItemId, style: { 'min-height': '32px', 'font-size': '.9rem' } }, 'Einstellungen')));
    })),
  });
  let before = '';
  const load = async () => {
    const rows = await all(), key = JSON.stringify(rows.map((x) => [x.Name, x.Locations, x.RefreshProgress, x.RefreshStatus, off(x)]));
    if (key === before) return;
    before = key;
    l.show(rows);
  };
  await poll(ctx.signal, 5000, load);
  return l.el;
}

const bool = (key, label, help, more) => ({ key, label, help, type: 'bool', ...more });

async function edit(ctx, id) {
  const l = (await all()).find((x) => x.ItemId === id);
  if (!l) return empty('Diese Bibliothek gibt es nicht.', null, h('a', { href: 'libraries' }, 'Alle Bibliotheken'));
  const type = l.CollectionType ?? 'mixed', has = (...t) => type === 'mixed' || t.includes(type), video = has('movies', 'tvshows', 'musicvideos', 'homevideos');
  const offer = await api.get('Libraries/AvailableOptions', { libraryContentType: type === 'mixed' ? '' : type });
  const source = { load: async () => { const x = (await all()).find((y) => y.ItemId === id); if (!x) throw new Error('Die Bibliothek gibt es nicht mehr.'); return x.LibraryOptions; }, save: (o) => api.post('Library/VirtualFolders/LibraryOptions', { Id: id, LibraryOptions: o }) };
  ctx.title(l.Name, { back: ['libraries', 'Bibliotheken'], sub: types[type]?.[0], actions: [l.Locations.length > 0 && button('Einlesen', () => scan(l), { sym: 'refresh' }), l.Locations.length > 0 && button('Metadaten aktualisieren', () => refresh(l)), button('Umbenennen', async () => {
    const n = await rename(l);
    if (!n) return;
    const x = (await all()).find((y) => y.Name === n);
    ctx.guard = null;
    ctx.go(x ? 'libraries/' + x.ItemId : 'libraries', { replace: true });
  }), button('Entfernen', async () => {
    if (!await remove(l)) return;
    ctx.guard = null;
    ctx.go('libraries');
  }, { kind: 'danger', sym: 'trash' })] });

  const paths = h('ul', { class: 'rows' });
  const draw = (x) => paths.replaceChildren(...x.map((p) => h('li', {}, icon('folder'), h('div', {}, p), button('', async () => {
    if (!await ask('Ordner entfernen?', `Alles aus ${p} verschwindet beim nächsten Einlesen aus der Bibliothek. Die Dateien bleiben.`, { ok: 'Entfernen', danger: true })) return;
    await api.del('Library/VirtualFolders/Paths', { name: l.Name, path: p, refreshLibrary: true });
    draw((await all()).find((y) => y.ItemId === id).Locations);
  }, { sym: 'trash', title: 'Ordner entfernen', kind: 'ghost', small: true }))));
  draw(l.Locations);

  // Reihenfolge und Auswahl der Anbieter: Die eine Liste nennt die Reihenfolge, die andere, was an ist (oder aus).
  const order = (names, sorted, on) => [...names].sort((a, b) => { const x = sorted.indexOf(a), y = sorted.indexOf(b); return (x < 0 ? 99 : x) - (y < 0 ? 99 : y); }).map((name) => ({ name, on: on(name) }));
  const names = (x) => (x ?? []).map((y) => y.Name);
  const typed = (kind, list, sorted, label, t) => ({
    key: `${t.Type}.${list}`, label, type: 'order',
    read: (o) => { const x = o.TypeOptions?.find((y) => y.Type === t.Type), d = t[list].filter((y) => y.DefaultEnabled).map((y) => y.Name); return order(names(t[list]), x?.[sorted] ?? [], (n) => (x?.[list] ?? d).includes(n)); },
    write: (o, v) => {
      o.TypeOptions ??= [];
      let x = o.TypeOptions.find((y) => y.Type === t.Type);
      if (!x) o.TypeOptions.push(x = { Type: t.Type, MetadataFetchers: names(t.MetadataFetchers?.filter((y) => y.DefaultEnabled)), ImageFetchers: names(t.ImageFetchers?.filter((y) => y.DefaultEnabled)), SimilarItemProviders: names(t.SimilarItemProviders?.filter((y) => y.DefaultEnabled)), MetadataFetcherOrder: names(t.MetadataFetchers), ImageFetcherOrder: names(t.ImageFetchers), SimilarItemProviderOrder: names(t.SimilarItemProviders), ImageOptions: t.DefaultImageOptions ?? [] });
      x[list] = v.filter((y) => y.on).map((y) => y.name);
      x[sorted] = v.map((y) => y.name);
    },
  });
  const providers = (list, sorted) => (offer.TypeOptions ?? []).filter((t) => t[list]?.length).map((t) => typed(t.Type, list, sorted, kinds[t.Type] ?? t.Type, t));
  const groups = [
    { title: 'Allgemein', fields: [bool('Enabled', 'Bibliothek anzeigen', 'Ausgeschaltet sieht sie niemand, die Angaben bleiben erhalten.'), l.Locations.length > 0 && bool('EnableRealtimeMonitor', 'Echtzeitüberwachung', 'Neue und geänderte Dateien erscheinen von selbst.'), has('homevideos') && bool('EnablePhotos', 'Fotos anzeigen')].filter(Boolean) },
    l.Locations.length > 0 && { title: 'Ordner', actions: () => button('Ordner hinzufügen', async () => {
      if (await addFolder(l)) draw((await all()).find((y) => y.ItemId === id).Locations);
    }, { sym: 'plus', small: true }), body: () => paths },
    l.Locations.length > 0 && { title: 'Metadaten', fields: [
      { key: 'PreferredMetadataLanguage', label: 'Sprache', type: 'select', options: async () => [['', 'Wie der Server'], ...(await languages()).slice(1)] }, { key: 'MetadataCountryCode', label: 'Land', type: 'select', options: async () => [['', 'Wie der Server'], ...(await countries()).slice(1)] },
      { key: 'AutomaticRefreshIntervalDays', label: 'Von selbst aktualisieren', type: 'select', options: [[0, 'Nie'], [30, 'Alle 30 Tage'], [60, 'Alle 60 Tage'], [90, 'Alle 90 Tage']] },
      bool('EnableEmbeddedTitles', 'Titel aus der Datei statt aus dem Dateinamen', 'Nur wenn sonst keine Angaben zu finden sind.'), video && bool('EnableEmbeddedExtrasTitles', 'Auch bei Extras'),
      has('movies') && bool('AutomaticallyAddToCollection', 'Filme von selbst zu Sammlungen zusammenfassen', 'Ab zwei Filmen derselben Reihe.'), has('tvshows') && bool('EnableAutomaticSeriesGrouping', 'Serien aus mehreren Ordnern zusammenführen'), has('tvshows') && { key: 'SeasonZeroDisplayName', label: 'Name für Specials' },
      offer.MetadataSavers?.length > 0 && { key: 'MetadataSavers', label: 'Metadaten neben den Medien speichern', type: 'checks', options: names(offer.MetadataSavers).map((n) => [n, n]) }, bool('SaveLocalMetadata', 'Bilder neben den Medien speichern'),
    ].filter(Boolean) },
    l.Locations.length > 0 && { title: 'Metadaten-Anbieter', sub: 'Von oben nach unten: Weiter unten stehende ergänzen nur, was fehlt.', fields: providers('MetadataFetchers', 'MetadataFetcherOrder') },
    l.Locations.length > 0 && { title: 'Bilder-Anbieter', fields: providers('ImageFetchers', 'ImageFetcherOrder') },
    { title: 'Ähnliche Titel', fields: providers('SimilarItemProviders', 'SimilarItemProviderOrder') },
    l.Locations.length > 0 && video && { title: 'Vorschaubilder', fields: [
      bool('EnableTrickplayImageExtraction', 'Trickplay-Bilder erzeugen', 'Vorschau beim Spulen. Braucht viel Rechenzeit und Platz.'), bool('ExtractTrickplayImagesDuringLibraryScan', 'Schon beim Einlesen', 'Sonst nachts durch die Aufgabe.', { show: (v) => v('EnableTrickplayImageExtraction') }), bool('SaveTrickplayWithMedia', 'Neben den Medien speichern', null, { show: (v) => v('EnableTrickplayImageExtraction') }),
      bool('EnableChapterImageExtraction', 'Kapitelbilder erzeugen'), bool('ExtractChapterImagesDuringLibraryScan', 'Schon beim Einlesen', null, { show: (v) => v('EnableChapterImageExtraction') }),
    ] },
    l.Locations.length > 0 && video && { title: 'Untertitel', fields: [{ key: 'AllowEmbeddedSubtitles', label: 'Untertitel in der Videodatei', type: 'select', options: [['AllowAll', 'Alle verwenden'], ['AllowText', 'Nur Text'], ['AllowImage', 'Nur Bilder'], ['AllowNone', 'Keine']] }, bool('SaveSubtitlesWithMedia', 'Hochgeladene Untertitel neben den Medien speichern')] },
    offer.MediaSegmentProviders?.length > 0 && l.Locations.length > 0 && { title: 'Abschnitte', sub: 'Vorspann, Abspann und Ähnliches zum Überspringen.', fields: [{ key: 'DisabledMediaSegmentProviders', label: 'Quellen', type: 'checks', invert: true, options: names(offer.MediaSegmentProviders).map((n) => [n, n]) }] },
    has('music') && l.Locations.length > 0 && { title: 'Musik', fields: [
      bool('EnableLUFSScan', 'Lautstärke messen', 'Damit Apps alle Titel gleich laut spielen können. Dauert beim Einlesen länger.'), bool('SaveLyricsWithMedia', 'Liedtexte neben den Medien speichern'), bool('PreferNonstandardArtistsTag', 'Tag ARTISTS bevorzugen', 'Trennt mehrere Interpreten sauberer.'),
      bool('UseCustomTagDelimiters', 'Interpreten und Genres an eigenen Zeichen trennen'), { key: 'CustomTagDelimiters', label: 'Trennzeichen', type: 'list', lines: true, show: (v) => v('UseCustomTagDelimiters') }, { key: 'DelimiterWhitelist', label: 'Nicht trennen', help: 'Namen, die ein Trennzeichen enthalten, einer je Zeile.', type: 'list', lines: true, show: (v) => v('UseCustomTagDelimiters') },
    ] },
  ].filter((g) => g && (g.body || g.fields?.length));
  return form(ctx, { sources: { library: source }, groups });
}

export default (ctx) => (ctx.rest[0] ? edit(ctx, ctx.rest[0]) : list(ctx));
