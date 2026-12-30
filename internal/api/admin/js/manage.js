// Geräte, API-Schlüssel, Aufgaben, Protokolle, Sicherungen und System.
import { api, ask, badge, button, card, copy, debounce, dialog, empty, enter, fmt, h, icon, pager, poll, save, table, toast } from './core.js';
import { disks } from './overview.js';

// ---- Geräte ----

async function devices(ctx) {
  const l = (await api.get('Devices', null, ctx.signal)).Items.sort((a, b) => new Date(b.DateLastActivity) - new Date(a.DateLastActivity));
  const box = h('div', {}), find = h('input', { type: 'search', placeholder: 'Gerät, App oder Benutzer suchen', 'aria-label': 'Geräte suchen', oninput: debounce(() => { start = 0; draw(); }, 120) });
  let start = 0;
  const draw = () => {
    const t = find.value.toLowerCase(), r = l.filter((d) => [d.CustomName, d.Name, d.AppName, d.LastUserName].join(' ').toLowerCase().includes(t));
    box.replaceChildren(r.length ? card('', {}, table([
      { name: 'Gerät', value: (d) => h('div', {}, h('b', {}, d.CustomName || d.Name), d.CustomName && d.CustomName !== d.Name && h('small', { style: { display: 'block' } }, d.Name)) }, { name: 'App', value: (d) => h('div', {}, d.AppName, h('small', { style: { display: 'block' } }, d.AppVersion)) },
      { name: 'Benutzer', value: (d) => d.LastUserName ?? '–' }, { name: 'Zuletzt', num: true, value: (d) => h('span', { title: fmt.date(d.DateLastActivity) }, fmt.ago(d.DateLastActivity)) },
      { name: '', num: true, value: (d) => h('span', { style: { display: 'inline-flex' } }, button('', async () => {
        const n = await enter('Gerät benennen', 'Name', d.CustomName || d.Name);
        if (n) { await api.post('Devices/Options', { CustomName: n }, { id: d.Id }); d.CustomName = n; draw(); }
      }, { sym: 'edit', title: 'Benennen', kind: 'ghost', small: true }), button('', async () => {
        if (!await ask('Gerät abmelden?', `„${d.CustomName || d.Name}“ muss sich danach neu anmelden.`, { ok: 'Abmelden', danger: true })) return;
        await api.del('Devices', { id: d.Id });
        l.splice(l.indexOf(d), 1);
        draw();
      }, { sym: 'trash', title: 'Abmelden', kind: 'ghost', small: true })) },
    ], r.slice(start, start + 50)), pager(start, 50, r.length, (n) => { start = n; draw(); scrollTo(0, 0); })) : card('', {}, empty('Nichts gefunden')));
  };
  draw();
  ctx.title('Geräte', { sub: fmt.count(l.length, 'angemeldetes Gerät', 'angemeldete Geräte') });
  return h('div', {}, h('div', { class: 'filters' }, find), box);
}

// ---- API-Schlüssel ----

async function keys(ctx) {
  const box = h('div', {});
  const draw = async () => {
    const l = (await api.get('Auth/Keys', null, ctx.signal)).Items;
    box.replaceChildren(l.length ? table([{ name: 'Verwendung', value: (k) => h('b', {}, k.AppName) }, { name: 'Schlüssel', value: (k) => h('span', { style: { display: 'inline-flex', 'align-items': 'center', gap: '.3rem' } }, h('code', {}, k.AccessToken.slice(0, 4) + '…' + k.AccessToken.slice(-4)), button('', () => copy(k.AccessToken), { sym: 'copy', title: 'Kopieren', kind: 'ghost', small: true })) },
      { name: 'Erstellt', num: true, value: (k) => fmt.day(k.DateCreated) }, { name: '', num: true, value: (k) => button('', async () => {
        if (!await ask('Schlüssel löschen?', `Was „${k.AppName}“ damit tut, funktioniert danach nicht mehr.`, { ok: 'Löschen', danger: true })) return;
        await api.del('Auth/Keys/' + k.AccessToken);
        await draw();
      }, { sym: 'trash', title: 'Löschen', kind: 'ghost', small: true }) }], l) : empty('Noch kein Schlüssel', 'Andere Programme brauchen einen, um den Server ohne Benutzer anzusprechen.'));
  };
  ctx.title('API-Schlüssel', { actions: button('Schlüssel erstellen', async () => {
    const n = await enter('Schlüssel erstellen', 'Wofür?', '', { ok: 'Erstellen', help: 'Name des Programms, das ihn benutzt. Der Schlüssel hat alle Rechte.' });
    if (!n) return;
    await api.post('Auth/Keys', undefined, { app: n });
    await draw();
  }, { kind: 'primary', sym: 'plus' }) });
  await draw();
  return card('', {}, box);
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
  const box = h('div', { class: 'spaced' });
  let before = '';
  const draw = async () => {
    const l = await api.get('ScheduledTasks', { isHidden: false }, ctx.signal), key = JSON.stringify(l);
    if (key === before) return;
    before = key;
    const groups = Map.groupBy(l, (t) => ({ Library: 'Bibliothek', Application: 'Anwendung', Maintenance: 'Wartung' }[t.Category] ?? t.Category)) // manche nennt der Server englisch;
    box.replaceChildren(...[...groups].map(([name, list]) => card(name, {}, h('ul', { class: 'rows' }, list.map((t) => {
      const r = t.LastExecutionResult, busy = t.State !== 'Idle';
      return h('li', {}, h('div', {}, h('b', { style: { 'font-weight': 500 } }, t.Name), ' ', !busy && r?.Status === 'Failed' && badge('fehlgeschlagen', 'bad', 'warn'), !busy && r?.Status === 'Cancelled' && badge('abgebrochen'),
        busy ? h('div', { class: 'progress', style: { 'margin-top': '.35rem' } }, h('div', { class: 'meter' }, h('i', { style: { width: (t.CurrentProgressPercentage ?? 0) + '%' } })), h('small', {}, t.State === 'Cancelling' ? 'wird abgebrochen' : fmt.pct(Math.round(t.CurrentProgressPercentage ?? 0)))) :
          h('small', {}, [r ? `zuletzt ${fmt.ago(r.EndTimeUtc)}, dauerte ${fmt.dur((new Date(r.EndTimeUtc) - new Date(r.StartTimeUtc)) / 1000)}` : 'noch nie gelaufen', t.Triggers.map(when).join(', ') || 'nur von Hand'].join(' · ')),
        !busy && r?.ErrorMessage && h('small', { class: 'bad-text' }, r.ErrorMessage)),
      busy ? button('Abbrechen', async () => { await api.del('ScheduledTasks/Running/' + t.Id); await draw(); }, { small: true, sym: 'stop' }) : button('Starten', async () => { await api.post('ScheduledTasks/Running/' + t.Id); await draw(); }, { small: true, sym: 'play' }),
      button('', async () => { if (await triggers(t)) { toast('Der Zeitplan ist gespeichert.'); await draw(); } }, { sym: 'clock', title: 'Zeitplan', kind: 'ghost', small: true }));
    })))));
  };
  await poll(ctx.signal, 3000, draw);
  return box;
}

// ---- Protokolle ----

async function logs(ctx) {
  const tab = ctx.rest[0] ?? '';
  const nav = h('nav', { class: 'tabs', 'aria-label': 'Protokolle' }, [['', 'Dateien'], ['activity', 'Aktivität']].map(([p, n]) => h('a', { href: 'logs' + (p && '/' + p), 'aria-current': p === tab ? 'page' : null }, n)));
  if (tab === 'activity') {
    const box = h('div', {}), who = h('select', { 'aria-label': 'Art', onchange: () => draw(0) }, [['', 'Alles'], ['true', 'Mit Benutzer'], ['false', 'Nur Server']].map(([v, t]) => h('option', { value: v }, t)));
    const find = h('input', { type: 'search', placeholder: 'Suchen', 'aria-label': 'Suchen', oninput: debounce(() => draw(0)) });
    const draw = async (start) => {
      const r = await api.get('System/ActivityLog/Entries', { startIndex: start, limit: 50, hasUserId: who.value, name: find.value }, ctx.signal);
      box.replaceChildren(r.Items.length ? table([{ name: 'Wann', value: (x) => h('span', { style: { 'white-space': 'nowrap' } }, fmt.date(x.Date)) }, { name: 'Was', value: (x) => h('div', {}, x.Name, (x.ShortOverview || x.Overview) && h('small', { style: { display: 'block' } }, x.ShortOverview || x.Overview)) },
        { name: '', value: (x) => x.Severity !== 'Information' && badge({ Error: 'Fehler', Critical: 'Fehler', Warning: 'Hinweis' }[x.Severity] ?? x.Severity, x.Severity === 'Warning' ? 'warn' : 'bad', 'warn') }], r.Items) : empty('Nichts gefunden'), pager(start, 50, r.TotalRecordCount, (n) => { draw(n); scrollTo(0, 0); }) ?? '');
    };
    await draw(0);
    return h('div', {}, nav, h('div', { class: 'filters' }, who, find), card('', {}, box));
  }
  const name = tab && ctx.rest.join('/');
  if (name) {
    ctx.title(name, { back: ['logs', 'Protokolle'], actions: button('Herunterladen', async () => save(name, await api.text('System/Logs/Log', { name })), { sym: 'download' }) });
    const pre = h('pre', { tabindex: 0 }), find = h('input', { type: 'search', placeholder: 'Zeilen mit …', 'aria-label': 'Zeilen filtern', oninput: debounce(() => draw()) }), only = h('select', { 'aria-label': 'Stufe', onchange: () => draw() }, [['', 'Alle Stufen'], ['w', 'Hinweise und Fehler'], ['e', 'Nur Fehler']].map(([v, t]) => h('option', { value: v }, t)));
    const follow = h('input', { type: 'checkbox', checked: /^(log_|jellyfin|instant)/i.test(name) });
    const level = (l) => (/\[(ERR|FTL)\]|level=ERROR|"level":"ERROR"|\bERROR\b/.test(l) ? 'e' : /\[WRN\]|level=WARN|\bWARN\b/.test(l) ? 'w' : '');
    let lines = [], size = 0;
    const draw = () => {
      const t = find.value.toLowerCase(), end = pre.scrollHeight - pre.scrollTop - pre.clientHeight < 40;
      const l = lines.filter((x) => (!t || x.toLowerCase().includes(t)) && (!only.value || (only.value === 'e' ? level(x) === 'e' : level(x)))).slice(-3000);
      pre.replaceChildren(...l.map((x) => { const k = level(x); return k ? h('span', { class: k }, x + '\n') : x + '\n'; }));
      if (!l.length) pre.append('Keine Zeilen.');
      if (end || !size) requestAnimationFrame(() => { pre.scrollTop = pre.scrollHeight; });
    };
    const load = async () => { const t = await api.text('System/Logs/Log', { name }, ctx.signal); if (t.length !== size) { lines = t.split(/\r?\n/).filter(Boolean); draw(); size = t.length; } };
    await load();
    poll(ctx.signal, 10000, async () => { if (follow.checked) await load(); });
    return h('div', {}, h('div', { class: 'filters' }, find, only, h('label', { class: 'check' }, follow, 'Mitlesen')), pre);
  }
  const l = (await api.get('System/Logs', null, ctx.signal)).sort((a, b) => new Date(b.DateModified) - new Date(a.DateModified));
  return h('div', {}, nav, card('', {}, l.length ? table([{ name: 'Datei', value: (f) => h('a', { href: 'logs/' + encodeURIComponent(f.Name) }, f.Name) }, { name: 'Geändert', num: true, value: (f) => fmt.date(f.DateModified) }, { name: 'Größe', num: true, value: (f) => fmt.bytes(f.Size) }], l) : empty('Noch keine Protokolle')));
}

// ---- Sicherungen ----

async function backups(ctx) {
  const box = h('div', {});
  const draw = async () => {
    const l = (await api.get('Backup', null, ctx.signal)).sort((a, b) => new Date(b.DateCreated) - new Date(a.DateCreated));
    const file = (b) => b.Path.split(/[\\/]/).pop(), parts = (o) => [['Database', 'Datenbank'], ['Metadata', 'Metadaten'], ['Subtitles', 'Untertitel'], ['Trickplay', 'Trickplay']].filter(([k]) => o?.[k]).map(([, n]) => n).join(', ');
    box.replaceChildren(l.length ? table([{ name: 'Erstellt', value: (b) => h('div', {}, h('b', {}, fmt.date(b.DateCreated)), h('small', { style: { display: 'block' } }, file(b))) }, { name: 'Enthält', value: (b) => parts(b.Options) }, { name: 'Version', opt: true, value: (b) => b.ServerVersion }, { name: '', num: true, value: (b) => button('Wiederherstellen', async () => {
      if (!await ask('Sicherung wiederherstellen?', `Der Server startet neu und nimmt den Stand vom ${fmt.date(b.DateCreated)} an. Alles, was seitdem dazukam (gesehene Titel, Benutzer, Einstellungen), geht verloren.`, { ok: 'Wiederherstellen', danger: true, type: 'wiederherstellen' })) return;
      await api.post('Backup/Restore', { ArchiveFileName: file(b) });
      await back();
    }, { small: true }) }], l) : empty('Noch keine Sicherung', 'Eine Sicherung enthält Datenbank und Einstellungen, auf Wunsch auch Metadaten.'));
  };
  ctx.title('Sicherungen', { actions: button('Sicherung erstellen', async () => {
    const c = [['Metadata', 'Metadaten und Bilder', 'Können groß sein.'], ['Subtitles', 'Untertitel'], ['Trickplay', 'Trickplay-Bilder', 'Können sehr groß sein.']].map(([k, n, s]) => ({ k, i: h('input', { type: 'checkbox' }), n, s }));
    const go = await dialog({ title: 'Sicherung erstellen', body: () => [h('p', {}, 'Datenbank und Einstellungen sind immer dabei. Außerdem:'), c.map((x) => h('label', { class: 'check' }, x.i, h('span', {}, x.n, x.s && h('small', { style: { display: 'block' } }, x.s))))], actions: (close) => [button('Abbrechen', () => close()), button('Erstellen', () => close(true), { kind: 'primary' })] });
    if (!go) return;
    toast('Die Sicherung läuft, das kann einige Minuten dauern.');
    await api.post('Backup/Create', { Database: true, ...Object.fromEntries(c.map((x) => [x.k, x.i.checked])) });
    toast('Die Sicherung ist fertig.');
    await draw();
  }, { kind: 'primary', sym: 'archive' }) });
  await draw();
  return card('', {}, box);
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
