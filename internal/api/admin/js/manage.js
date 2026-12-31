// Geräte, API-Schlüssel, Aufgaben, Protokolle, Sicherungen und System.
import { api, ask, badge, button, card, copy, debounce, dialog, empty, enter, fmt, h, icon, listing, pager, poll, save, swap, table, toast, values } from './core.js';
import { disks } from './overview.js';

// ---- Geräte ----

const since = (n) => Date.now() - n * 864e5;
const byDate = (k) => (a, b) => new Date(b[k]) - new Date(a[k]), byText = (get) => (a, b) => String(get(a) ?? '').localeCompare(String(get(b) ?? ''), 'de', { numeric: true });

async function devices(ctx) {
  const all = (await api.get('Devices', null, ctx.signal)).Items, name = (d) => d.CustomName || d.Name;
  const rename = async (d) => {
    const n = await enter('Gerät benennen', 'Name', name(d));
    if (n) { await api.post('Devices/Options', { CustomName: n }, { id: d.Id }); d.CustomName = n; l.show(all); }
  };
  const remove = async (d) => {
    if (!await ask('Gerät abmelden?', `„${name(d)}“ muss sich danach neu anmelden.`, { ok: 'Abmelden', danger: true })) return;
    await api.del('Devices', { id: d.Id });
    all.splice(all.indexOf(d), 1);
    l.show(all);
    count();
  };
  const count = () => ctx.title('Geräte', { sub: fmt.count(all.length, 'angemeldetes Gerät', 'angemeldete Geräte') });
  const l = listing(ctx, {
    rows: all, search: 'Gerät, App oder Benutzer', text: (d) => [d.CustomName, d.Name, d.AppName, d.AppVersion, d.LastUserName].join(' '), none: empty('Kein Gerät angemeldet'),
    filters: [{ key: 'app', name: 'App', options: values((d) => d.AppName, 'Alle Apps'), test: (d, v) => d.AppName === v }, { key: 'user', name: 'Benutzer', options: values((d) => d.LastUserName, 'Alle Benutzer'), test: (d, v) => d.LastUserName === v },
      { key: 'active', name: 'Aktivität', options: [['', 'Aktiv oder nicht'], ['1', 'Aktiv in 24 Stunden'], ['7', 'Aktiv in 7 Tagen'], ['30', 'Aktiv in 30 Tagen'], ['-90', 'Seit 90 Tagen nicht da']], test: (d, v) => { const t = new Date(d.DateLastActivity).getTime() || 0; return v < 0 ? t < since(-v) : t >= since(v); } }],
    sorts: [['last', '', byDate('DateLastActivity')], ['name', '', byText(name)], ['app', '', byText((d) => d.AppName)], ['user', '', byText((d) => d.LastUserName)]],
    draw: (rows, order) => table([
      { name: 'Gerät', sort: 'name', asc: true, value: (d) => h('div', {}, h('b', {}, name(d)), d.CustomName && d.CustomName !== d.Name && h('small', { style: { display: 'block' } }, d.Name)) }, { name: 'App', sort: 'app', asc: true, value: (d) => h('div', {}, d.AppName, h('small', { style: { display: 'block' } }, d.AppVersion)) },
      { name: 'Benutzer', sort: 'user', asc: true, value: (d) => d.LastUserName ?? '–' }, { name: 'Zuletzt', num: true, sort: 'last', value: (d) => h('span', { title: fmt.date(d.DateLastActivity) }, fmt.ago(d.DateLastActivity)) },
      { name: '', num: true, value: (d) => h('span', { style: { display: 'inline-flex' } }, button('', () => rename(d), { sym: 'edit', title: 'Benennen', kind: 'ghost', small: true }), button('', () => remove(d), { sym: 'trash', title: 'Abmelden', kind: 'ghost', small: true })) },
    ], rows, { ...order, menu: (d) => [name(d), { name: 'Benennen …', sym: 'edit', run: () => rename(d) }, d.LastUserName && { name: `Konto von ${d.LastUserName}`, sym: 'users', href: 'users/' + d.LastUserId, line: true }, d.LastUserName && { name: 'Statistik des Benutzers', sym: 'chart', href: 'stats/users/' + d.LastUserId },
      { name: 'Abmelden …', sym: 'exit', danger: true, line: true, run: () => remove(d) }] }),
  });
  count();
  return l.el;
}

// ---- API-Schlüssel ----

async function keys(ctx) {
  const load = async () => (await api.get('Auth/Keys', null, ctx.signal)).Items;
  const remove = async (k) => {
    if (!await ask('Schlüssel löschen?', `Was „${k.AppName}“ damit tut, funktioniert danach nicht mehr.`, { ok: 'Löschen', danger: true })) return;
    await api.del('Auth/Keys/' + k.AccessToken);
    await draw();
  };
  const l = listing(ctx, {
    rows: await load(), search: 'Verwendung suchen', text: (k) => k.AppName, sorts: [['created', '', byDate('DateCreated')], ['name', '', byText((k) => k.AppName)]],
    filters: [{ key: 'age', name: 'Alter', options: [['', 'Jedes Alter'], ['30', 'Aus den letzten 30 Tagen'], ['365', 'Aus dem letzten Jahr'], ['-365', 'Älter als ein Jahr']], test: (k, v) => { const t = new Date(k.DateCreated).getTime(); return v < 0 ? t < since(-v) : t >= since(v); } }],
    none: empty('Noch kein Schlüssel', 'Andere Programme brauchen einen, um den Server ohne Benutzer anzusprechen.'),
    draw: (rows, order) => table([{ name: 'Verwendung', sort: 'name', asc: true, value: (k) => h('b', {}, k.AppName) }, { name: 'Schlüssel', value: (k) => h('span', { style: { display: 'inline-flex', 'align-items': 'center', gap: '.3rem' } }, h('code', {}, k.AccessToken.slice(0, 4) + '…' + k.AccessToken.slice(-4)), button('', () => copy(k.AccessToken), { sym: 'copy', title: 'Kopieren', kind: 'ghost', small: true })) },
      { name: 'Erstellt', num: true, sort: 'created', value: (k) => fmt.day(k.DateCreated) }, { name: '', num: true, value: (k) => button('', () => remove(k), { sym: 'trash', title: 'Löschen', kind: 'ghost', small: true }) }], rows,
      { ...order, menu: (k) => [k.AppName, { name: 'Schlüssel kopieren', sym: 'copy', run: () => copy(k.AccessToken) }, { name: 'Löschen …', sym: 'trash', danger: true, line: true, run: () => remove(k) }] }),
  });
  const draw = async () => l.show(await load());
  ctx.title('API-Schlüssel', { actions: button('Schlüssel erstellen', async () => {
    const n = await enter('Schlüssel erstellen', 'Wofür?', '', { ok: 'Erstellen', help: 'Name des Programms, das ihn benutzt. Der Schlüssel hat alle Rechte.' });
    if (!n) return;
    await api.post('Auth/Keys', undefined, { app: n });
    await draw();
  }, { kind: 'primary', sym: 'plus' }) });
  return l.el;
}

// ---- Aufgaben ----

const weekdays = [['Monday', 'Montag'], ['Tuesday', 'Dienstag'], ['Wednesday', 'Mittwoch'], ['Thursday', 'Donnerstag'], ['Friday', 'Freitag'], ['Saturday', 'Samstag'], ['Sunday', 'Sonntag']];
const H = 36e9;
const clock = (t) => `${String(Math.floor(t / H)).padStart(2, '0')}:${String(Math.floor(t % H / 6e8)).padStart(2, '0')}`;
const when = (t) => ({ DailyTrigger: () => `täglich um ${clock(t.TimeOfDayTicks ?? 0)}`, WeeklyTrigger: () => `${weekdays.find(([k]) => k === t.DayOfWeek)?.[1] ?? ''}s um ${clock(t.TimeOfDayTicks ?? 0)}`, IntervalTrigger: () => { const n = (t.IntervalTicks ?? 0) / H; return n >= 48 && n % 24 === 0 ? `alle ${n / 24} Tage` : `alle ${fmt.dur(n * 3600)}`; }, StartupTrigger: () => 'beim Start des Servers' }[t.Type]?.() ?? t.Type);

async function triggers(t) {
  const l = t.Triggers.map((x) => ({ ...x })), list = h('ul', { class: 'rows' });
  const draw = () => list.replaceChildren(...l.map((x, i) => h('li', {}, h('div', {}, when(x), x.MaxRuntimeTicks && h('small', {}, `höchstens ${fmt.dur(x.MaxRuntimeTicks / 1e7)}`)), button('', () => { l.splice(i, 1); draw(); }, { sym: 'trash', title: 'Entfernen', kind: 'ghost', small: true }))), ...(l.length ? [] : [h('li', { class: 'muted' }, 'Läuft nur von Hand.')]));
  const type = h('select', { 'aria-label': 'Wann', onchange: () => look() }, [['DailyTrigger', 'Täglich'], ['WeeklyTrigger', 'Wöchentlich'], ['IntervalTrigger', 'In Abständen'], ['StartupTrigger', 'Beim Start']].map(([v, n]) => h('option', { value: v }, n)));
  const day = h('select', { 'aria-label': 'Tag' }, weekdays.map(([v, n]) => h('option', { value: v }, n))), time = h('input', { type: 'time', value: '03:00', 'aria-label': 'Uhrzeit' }), every = h('input', { type: 'number', min: 0.25, step: 'any', value: '24', 'aria-label': 'Stunden' }), unit = h('span', { class: 'unit' }, every, h('span', {}, 'Std.')), most = h('input', { type: 'number', min: 0, step: 'any', 'aria-label': 'Höchstens Stunden', placeholder: 'ohne Grenze' });
  const look = () => { day.hidden = type.value !== 'WeeklyTrigger'; time.hidden = !['DailyTrigger', 'WeeklyTrigger'].includes(type.value); unit.hidden = type.value !== 'IntervalTrigger'; };
  look();
  draw();
  return dialog({ title: t.Name, wide: true, body: () => [h('p', { class: 'muted' }, t.Description), list, h('div', { class: 'filters', style: { margin: 0 } }, type, day, time, unit, h('span', { class: 'unit' }, h('span', {}, 'höchstens'), most, h('span', {}, 'Std.')), button('Hinzufügen', () => {
    const x = { Type: type.value };
    const [a, b] = time.value.split(':').map(Number);
    if (!time.hidden) { if (Number.isNaN(a)) throw new Error('Die Uhrzeit fehlt.'); x.TimeOfDayTicks = a * H + b * 6e8; }
    if (!day.hidden) x.DayOfWeek = day.value;
    if (!unit.hidden) { if (!(Number(every.value) > 0)) throw new Error('Der Abstand fehlt.'); x.IntervalTicks = Math.round(Number(every.value) * H); }
    if (Number(most.value) > 0) x.MaxRuntimeTicks = Math.round(Number(most.value) * H);
    l.push(x);
    draw();
  }, { sym: 'plus' }))], actions: (close) => [button('Abbrechen', () => close()), button('Speichern', async () => { await api.post(`ScheduledTasks/${t.Id}/Triggers`, l); close(true); }, { kind: 'primary' })] });
}

async function tasks(ctx) {
  const names = { Library: 'Bibliothek', Application: 'Anwendung', Maintenance: 'Wartung' }, group = (t) => names[t.Category] ?? t.Category; // manche nennt der Server englisch
  const failed = (t) => t.LastExecutionResult?.Status === 'Failed', busy = (t) => t.State !== 'Idle';
  const start = async (t) => { await api.post('ScheduledTasks/Running/' + t.Id); await draw(); }, stop = async (t) => { await api.del('ScheduledTasks/Running/' + t.Id); await draw(); };
  const plan = async (t) => { if (await triggers(t)) { toast('Der Zeitplan ist gespeichert.'); await draw(); } };
  const row = (t) => {
    const r = t.LastExecutionResult;
    return h('li', { menu: () => [t.Name, busy(t) ? { name: 'Abbrechen', sym: 'stop', run: () => stop(t) } : { name: 'Jetzt starten', sym: 'play', run: () => start(t) }, { name: 'Zeitplan …', sym: 'clock', run: () => plan(t) }, { name: 'Protokolle', sym: 'list', href: 'logs', line: true }] }, h('div', {}, h('b', { style: { 'font-weight': 500 } }, t.Name), ' ', !busy(t) && failed(t) && badge('fehlgeschlagen', 'bad', 'warn'), !busy(t) && r?.Status === 'Cancelled' && badge('abgebrochen'),
      busy(t) ? h('div', { class: 'progress', style: { 'margin-top': '.35rem' } }, h('div', { class: 'meter' }, h('i', { style: { width: (t.CurrentProgressPercentage ?? 0) + '%' } })), h('small', {}, t.State === 'Cancelling' ? 'wird abgebrochen' : fmt.pct(Math.round(t.CurrentProgressPercentage ?? 0)))) :
        h('small', {}, [r ? `zuletzt ${fmt.ago(r.EndTimeUtc)}, dauerte ${fmt.dur((new Date(r.EndTimeUtc) - new Date(r.StartTimeUtc)) / 1000)}` : 'noch nie gelaufen', t.Triggers.map(when).join(', ') || 'nur von Hand'].join(' · ')),
      !busy(t) && r?.ErrorMessage && h('small', { class: 'bad-text' }, r.ErrorMessage)),
    busy(t) ? button('Abbrechen', () => stop(t), { small: true, sym: 'stop' }) : button('Starten', () => start(t), { small: true, sym: 'play' }),
    button('', () => plan(t), { sym: 'clock', title: 'Zeitplan', kind: 'ghost', small: true }));
  };
  const l = listing(ctx, {
    search: 'Aufgabe suchen', text: (t) => t.Name + ' ' + (t.Description ?? ''), cards: true, frame: (...x) => h('div', { class: 'spaced' }, ...x),
    filters: [{ key: 'group', name: 'Bereich', options: values(group, 'Alle Bereiche'), test: (t, v) => group(t) === v },
      { key: 'state', name: 'Stand', options: [['', 'Jeder Stand'], ['busy', 'Läuft gerade'], ['failed', 'Fehlgeschlagen'], ['never', 'Noch nie gelaufen'], ['manual', 'Nur von Hand']], test: (t, v) => ({ busy, failed, never: (t) => !t.LastExecutionResult, manual: (t) => !t.Triggers.length }[v]?.(t)) }],
    sorts: [['group', 'Nach Bereich', byText(group)], ['last', 'Zuletzt gelaufen', (a, b) => new Date(b.LastExecutionResult?.EndTimeUtc ?? 0) - new Date(a.LastExecutionResult?.EndTimeUtc ?? 0)], ['name', 'Nach Name', byText((t) => t.Name)]],
    draw: (rows, { sort }) => (sort === 'group' ? [...Map.groupBy(rows, group)] : [['', rows]]).map(([name, l]) => card(name, {}, h('ul', { class: 'rows' }, l.map(row)))),
  });
  let before = '';
  const draw = async () => {
    const r = await api.get('ScheduledTasks', { isHidden: false }, ctx.signal), key = JSON.stringify(r);
    if (key === before) return;
    before = key;
    l.show(r);
  };
  await poll(ctx.signal, 3000, draw);
  return l.el;
}

// ---- Protokolle ----

async function logs(ctx) {
  const tab = ctx.rest[0] ?? '';
  const nav = h('nav', { class: 'tabs', 'aria-label': 'Protokolle' }, [['', 'Dateien'], ['activity', 'Aktivität']].map(([p, n]) => h('a', { href: 'logs' + (p && '/' + p), 'aria-current': p === tab ? 'page' : null }, n)));
  if (tab === 'activity') {
    const spans = [['', 'Ganze Zeit'], ['1', 'Letzte 24 Stunden'], ['7', 'Letzte 7 Tage'], ['30', 'Letzte 30 Tage']];
    const l = listing(ctx, {
      search: 'Suchen', none: 'Noch nichts passiert', sorts: [['date']],
      filters: [{ key: 'severity', name: 'Stufe', options: [['', 'Alle Stufen'], ['Information', 'Meldungen'], ['Warning', 'Hinweise'], ['Error', 'Fehler']] },
        { key: 'type', name: 'Ereignis', options: [['', 'Alle Ereignisse'], ['Authentication', 'Anmeldungen'], ['AuthenticationFailed', 'Abgewiesene Anmeldungen'], ['Playback', 'Wiedergaben'], ['Session', 'Verbindungen'], ['User', 'Benutzerkonten'], ['TaskFailed', 'Aufgaben'], ['Subtitle', 'Untertitel']] },
        { key: 'who', name: 'Auslöser', options: [['', 'Benutzer und Server'], ['true', 'Mit Benutzer'], ['false', 'Nur Server']] }, { key: 'days', name: 'Zeitraum', options: spans }],
      load: (q) => api.get('System/ActivityLog/Entries', { startIndex: q.startIndex, limit: q.limit, name: q.search, severity: q.severity, type: q.type, hasUserId: q.who, minDate: q.days && new Date(since(Number(q.days))).toISOString(), sortBy: 'DateCreated', sortOrder: q.reverse ? 'Ascending' : 'Descending' }, ctx.signal),
      draw: (rows, order) => table([{ name: 'Wann', sort: 'date', value: (x) => h('span', { style: { 'white-space': 'nowrap' } }, fmt.date(x.Date)) }, { name: 'Was', value: (x) => h('div', {}, x.Name, (x.ShortOverview || x.Overview) && h('small', { style: { display: 'block' } }, x.ShortOverview || x.Overview)) },
        { name: '', value: (x) => x.Severity !== 'Information' && badge({ Error: 'Fehler', Critical: 'Fehler', Warning: 'Hinweis' }[x.Severity] ?? x.Severity, x.Severity === 'Warning' ? 'warn' : 'bad', 'warn') }], rows, order),
    });
    await l.again();
    return h('div', {}, nav, l.el);
  }
  const name = tab && ctx.rest.join('/'), fetchFile = async (name) => save(name, await api.text('System/Logs/Log', { name }));
  if (name) {
    ctx.title(name, { back: ['logs', 'Protokolle'], actions: button('Herunterladen', () => fetchFile(name), { sym: 'download' }) });
    const pre = h('pre', { tabindex: 0 }), find = h('input', { type: 'search', placeholder: 'Zeilen mit …', 'aria-label': 'Zeilen filtern', oninput: debounce(() => { page = 0; draw(true); }) }), only = h('select', { 'aria-label': 'Stufe', onchange: () => { page = 0; draw(true); } }, [['', 'Alle Stufen'], ['w', 'Hinweise und Fehler'], ['e', 'Nur Fehler']].map(([v, t]) => h('option', { value: v }, t)));
    const follow = h('input', { type: 'checkbox', checked: /^(log_|jellyfin|instant)/i.test(name) });
    const level = (l) => (/\[(ERR|FTL)\]|level=ERROR|"level":"ERROR"|\bERROR\b/.test(l) ? 'e' : /\[WRN\]|level=WARN|\bWARN\b/.test(l) ? 'w' : '');
    const pages = h('div', {});
    let lines = [], size = 0, page = 0; // Seite 0: immer die letzte, dort steht das Neueste
    const draw = (jump) => { // jump: an den Anfang der Seite, auf der letzten ans Ende
      const t = find.value.toLowerCase(), end = pre.scrollHeight - pre.scrollTop - pre.clientHeight < 40;
      const all = lines.filter((x) => (!t || x.toLowerCase().includes(t)) && (!only.value || (only.value === 'e' ? level(x) === 'e' : level(x)))), last = Math.max(1, Math.ceil(all.length / 1000)), at = Math.min(page || last, last);
      const l = all.slice((at - 1) * 1000, at * 1000);
      pre.replaceChildren(...l.map((x) => { const k = level(x); return k ? h('span', { class: k }, x + '\n') : x + '\n'; }));
      if (!l.length) pre.append('Keine Zeilen.');
      swap(pages, pager(at, all.length, (p) => { page = p === last ? 0 : p; draw(true); }, { all: lines.length, size: 1000, unit: ['Zeile', 'Zeilen'] }));
      if (jump || (end && !page)) requestAnimationFrame(() => { pre.scrollTop = page ? 0 : pre.scrollHeight; });
    };
    const load = async () => { const t = await api.text('System/Logs/Log', { name }, ctx.signal); if (t.length !== size) { lines = t.split(/\r?\n/).filter(Boolean); draw(!size); size = t.length; } };
    await load();
    poll(ctx.signal, 10000, async () => { if (follow.checked) await load(); });
    return h('div', {}, h('div', { class: 'filters' }, find, only, h('label', { class: 'check' }, follow, 'Mitlesen')), pre, pages);
  }
  const kind = (f) => (/^FFmpeg\./i.test(f.Name) ? 'ffmpeg' : 'server');
  const l = listing(ctx, {
    rows: await api.get('System/Logs', null, ctx.signal), search: 'Datei suchen', text: (f) => f.Name, none: 'Noch keine Protokolle',
    filters: [{ key: 'kind', name: 'Art', options: [['', 'Alle Dateien'], ['server', 'Server'], ['ffmpeg', 'Umwandlungen (ffmpeg)']], test: (f, v) => kind(f) === v }, { key: 'days', name: 'Zeitraum', options: [['', 'Ganze Zeit'], ['1', 'Letzte 24 Stunden'], ['7', 'Letzte 7 Tage']], test: (f, v) => new Date(f.DateModified) >= since(v) }],
    sorts: [['date', '', byDate('DateModified')], ['name', '', byText((f) => f.Name)], ['size', '', (a, b) => b.Size - a.Size]],
    draw: (rows, order) => table([{ name: 'Datei', sort: 'name', asc: true, value: (f) => h('a', { href: 'logs/' + encodeURIComponent(f.Name) }, f.Name) }, { name: 'Geändert', num: true, sort: 'date', value: (f) => fmt.date(f.DateModified) }, { name: 'Größe', num: true, sort: 'size', value: (f) => fmt.bytes(f.Size) }], rows, { ...order, menu: (f) => [f.Name, { name: 'Öffnen', sym: 'list', href: 'logs/' + encodeURIComponent(f.Name) }, { name: 'Herunterladen', sym: 'download', run: () => fetchFile(f.Name) }, { name: 'Namen kopieren', sym: 'copy', run: () => copy(f.Name) }] }),
  });
  return h('div', {}, nav, l.el);
}

// ---- Sicherungen ----

async function backups(ctx) {
  const load = () => api.get('Backup', null, ctx.signal), kinds = [['Database', 'Datenbank'], ['Metadata', 'Metadaten'], ['Subtitles', 'Untertitel'], ['Trickplay', 'Trickplay']];
  const file = (b) => b.Path.split(/[\\/]/).pop(), parts = (o) => kinds.filter(([k]) => o?.[k]).map(([, n]) => n).join(', ');
  const restore = async (b) => {
    if (!await ask('Sicherung wiederherstellen?', `Der Server startet neu und nimmt den Stand vom ${fmt.date(b.DateCreated)} an. Alles, was seitdem dazukam (gesehene Titel, Benutzer, Einstellungen), geht verloren.`, { ok: 'Wiederherstellen', danger: true, type: 'wiederherstellen' })) return;
    await api.post('Backup/Restore', { ArchiveFileName: file(b) });
    await back();
  };
  const l = listing(ctx, {
    rows: await load(), search: 'Datei oder Version suchen', text: (b) => file(b) + ' ' + b.ServerVersion + ' ' + fmt.date(b.DateCreated), none: empty('Noch keine Sicherung', 'Eine Sicherung enthält Datenbank und Einstellungen, auf Wunsch auch Metadaten.'),
    filters: [{ key: 'part', name: 'Inhalt', options: [['', 'Jeder Inhalt'], ...kinds.slice(1).map(([k, n]) => [k, 'Mit ' + n])], test: (b, v) => !!b.Options?.[v] }], sorts: [['created', '', byDate('DateCreated')], ['version', '', byText((b) => b.ServerVersion)]],
    draw: (rows, order) => table([{ name: 'Erstellt', sort: 'created', value: (b) => h('div', {}, h('b', {}, fmt.date(b.DateCreated)), h('small', { style: { display: 'block' } }, file(b))) }, { name: 'Enthält', value: (b) => parts(b.Options) }, { name: 'Version', opt: true, sort: 'version', asc: true, value: (b) => b.ServerVersion }, { name: '', num: true, value: (b) => button('Wiederherstellen', () => restore(b), { small: true }) }], rows,
      { ...order, menu: (b) => [fmt.date(b.DateCreated), { name: 'Dateinamen kopieren', sym: 'copy', run: () => copy(file(b)) }, { name: 'Wiederherstellen …', sym: 'refresh', danger: true, line: true, run: () => restore(b) }] }),
  });
  ctx.title('Sicherungen', { actions: button('Sicherung erstellen', async () => {
    const c = [['Metadata', 'Metadaten und Bilder', 'Können groß sein.'], ['Subtitles', 'Untertitel'], ['Trickplay', 'Trickplay-Bilder', 'Können sehr groß sein.']].map(([k, n, s]) => ({ k, i: h('input', { type: 'checkbox' }), n, s }));
    const go = await dialog({ title: 'Sicherung erstellen', body: () => [h('p', {}, 'Datenbank und Einstellungen sind immer dabei. Außerdem:'), c.map((x) => h('label', { class: 'check' }, x.i, h('span', {}, x.n, x.s && h('small', { style: { display: 'block' } }, x.s))))], actions: (close) => [button('Abbrechen', () => close()), button('Erstellen', () => close(true), { kind: 'primary' })] });
    if (!go) return;
    toast('Die Sicherung läuft, das kann einige Minuten dauern.');
    await api.post('Backup/Create', { Database: true, ...Object.fromEntries(c.map((x) => [x.k, x.i.checked])) });
    toast('Die Sicherung ist fertig.');
    l.show(await load());
  }, { kind: 'primary', sym: 'archive' }) });
  return l.el;
}

// ---- System ----

// Nach einem Neustart warten, bis der Server wieder antwortet.
async function back() {
  const note = h('p', { role: 'status' }, 'Der Server startet neu. Diese Seite lädt von selbst, sobald er wieder da ist.');
  dialog({ title: 'Neustart', body: () => note, actions: () => [] });
  const wait = (ms) => new Promise((r) => setTimeout(r, ms));
  await wait(4000);
  for (let i = 0; i < 150; i++, await wait(2000)) {
    if (await api.get('System/Info/Public').then((x) => x.StartupWizardCompleted !== undefined, () => false)) return location.reload();
  }
  note.textContent = 'Der Server meldet sich seit fünf Minuten nicht. Bitte auf dem Rechner nachsehen.';
}

async function system(ctx) {
  const [info, status, sessions] = await Promise.all([api.get('System/Info', null, ctx.signal), api.get('Instant/Status', { samples: 1 }, ctx.signal), api.get('Sessions', { activeWithinSeconds: 960 }, ctx.signal)]);
  const busy = sessions.filter((s) => s.NowPlayingItem).length, warn = busy ? ` Gerade ${busy === 1 ? 'läuft eine Wiedergabe, sie bricht' : `laufen ${busy} Wiedergaben, sie brechen`} dabei ab.` : '';
  ctx.title('System', { actions: [button('Neu starten', async () => {
    if (!await ask('Server neu starten?', 'Er ist für einige Sekunden nicht erreichbar.' + warn, { ok: 'Neu starten', danger: busy > 0 })) return;
    await api.post('System/Restart');
    await back();
  }, { sym: 'refresh' }), button('Herunterfahren', async () => {
    if (!await ask('Server herunterfahren?', 'Er lässt sich danach nur auf dem Rechner selbst wieder starten. In Docker startet er je nach Einstellung des Containers von allein neu.' + warn, { ok: 'Herunterfahren', danger: true })) return;
    await api.post('System/Shutdown');
    toast('Der Server fährt herunter.');
  }, { kind: 'danger', sym: 'power' })] });
  const facts = (l) => h('dl', { class: 'facts' }, l.filter(([, v]) => v).map(([k, v]) => [h('dt', {}, k), h('dd', {}, v)]));
  const space = h('div', {}, h('p', { class: 'muted' }, 'Wird ermittelt …'));
  api.get('System/Info/Storage', null, ctx.signal).then((s) => space.replaceChildren(disks(s)), (e) => space.replaceChildren(h('p', { class: 'muted' }, e.message)));
  return h('div', {}, info.HasPendingRestart && h('div', { class: 'note warn' }, icon('info'), h('div', {}, 'Einige Änderungen gelten erst nach einem Neustart.')),
    h('div', { class: 'grid' }, card('Server', { cls: 'half' }, facts([['Name', info.ServerName], ['Version', info.Version], ['Läuft seit', `${fmt.date(status.Started)} (${fmt.dur((Date.now() - new Date(status.Started)) / 1000)})`], ['System', `${info.OperatingSystemDisplayName || info.OperatingSystem} ${info.SystemArchitecture ?? ''}`], ['Prozessorkerne', fmt.num(status.Cores)], ['Datenbank', `${status.Database.Kind}, ${fmt.bytes(status.Database.Size)}`], ['Adresse im Heimnetz', info.LocalAddress], ['Kennung', info.Id]])),
      card('Speicherplatz', { cls: 'half' }, space),
      card('Ordner', {}, facts([['Programmdaten', info.ProgramDataPath], ['Metadaten', info.InternalMetadataPath], ['Cache', info.CachePath], ['Protokolle', info.LogPath], ['Umwandlung', info.TranscodingTempPath], ['Web-Oberfläche', info.WebPath]]))));
}

export default (ctx) => ({ devices, keys, tasks, logs, backups, system }[ctx.page](ctx));
