// Übersicht: was gerade läuft, wie es dem Rechner geht und was zuletzt geschah.
import { api, ask, badge, button, card, empty, enter, fmt, h, href, icon, inLibrary, picture, poll, toast, zone } from './core.js';
import { morph } from './motion.js';
import { chartCard, columns, lines, methodName, series } from './charts.js';

const plays = (s) => s.NowPlayingItem;
const kind = { Movie: 'film', Episode: 'tv', Audio: 'music', MusicVideo: 'music' };

function live(s, refresh) {
  const i = s.NowPlayingItem, p = s.PlayState ?? {}, t = s.TranscodingInfo;
  const share = i.RunTimeTicks ? Math.min(100, (p.PositionTicks ?? 0) / i.RunTimeTicks * 100) : 0;
  const id = i.SeriesId ?? i.Id;
  const send = (path, body) => api.post(`Sessions/${s.Id}/${path}`, body);
  const toggle = async () => { await send('Playing/PlayPause'); setTimeout(refresh, 700); };
  const stop = async () => {
    if (!await ask('Wiedergabe beenden?', `Bei ${s.UserName ?? s.DeviceName} endet die Wiedergabe von „${i.Name}“.`, { ok: 'Beenden', danger: true })) return;
    await send('Playing/Stop');
    setTimeout(refresh, 700);
  };
  const message = async () => {
    const text = await enter('Nachricht senden', `Erscheint bei ${s.UserName ?? s.DeviceName} auf dem Bildschirm`, '', { ok: 'Senden', area: true });
    if (text) { await send('Message', { Header: 'Nachricht', Text: text, TimeoutMs: 10000 }); toast('Gesendet.'); }
  };
  const acts = () => [i.SeriesName ?? i.Name, s.SupportsMediaControl && { name: p.IsPaused ? 'Weiter' : 'Pause', sym: p.IsPaused ? 'play' : 'pause', run: toggle }, { name: 'Nachricht senden …', sym: 'chat', run: message },
    i.Type !== 'TvChannel' && { name: 'Statistik des Titels', sym: 'chart', href: 'stats/title/' + id, line: true }, i.Type !== 'TvChannel' && { name: 'In der Mediathek öffnen', sym: 'out', href: inLibrary(i.Id), blank: true }, i.Type !== 'TvChannel' && { name: 'Angaben bearbeiten', sym: 'edit', href: 'media/' + i.Id },
    s.UserId && !/^0+$/.test(s.UserId) && { name: `Konto von ${s.UserName}`, sym: 'users', href: 'users/' + s.UserId, line: true }, s.SupportsMediaControl && { name: 'Beenden …', sym: 'stop', danger: true, line: true, run: stop }];
  const why = t?.TranscodeReasons?.length ? 'Grund: ' + t.TranscodeReasons.join(', ') : null;
  return h('article', { 'data-key': s.Id + i.Id + (p.IsPaused ? 1 : 0), menu: acts }, picture(href(`Items/${id}/Images/Primary`, { maxHeight: 280, quality: 90 }), kind[i.Type] ?? 'film', 'poster big'),
    h('div', {}, h('strong', { title: i.SeriesName ?? i.Name }, i.SeriesName ?? i.Name),
      h('small', {}, i.SeriesName ? `S${i.ParentIndexNumber ?? '?'} F${i.IndexNumber ?? '?'} · ${i.Name}` : [i.ProductionYear, i.Album].filter(Boolean).join(' · ') || ' '),
      h('div', { class: 'meter', role: 'img', 'aria-label': fmt.pct(Math.round(share)) }, h('i', { style: { width: share + '%' } })),
      h('small', {}, `${fmt.clock(p.PositionTicks)} von ${fmt.clock(i.RunTimeTicks)}`),
      h('small', { style: { display: 'block' } }, [s.UserName, ...(s.AdditionalUsers ?? []).map((u) => u.UserName)].join(', ') + ' · ' + s.Client + ' auf ' + s.DeviceName),
      h('div', { class: 'badges', style: { 'margin-top': '.4rem' } }, p.IsPaused && badge('Pause', 'warn', 'pause'), badge(methodName(p.PlayMethod) || 'Wiedergabe', p.PlayMethod === 'Transcode' ? 'warn' : 'good'),
        t && h('span', { class: 'badge', title: why }, [t.IsVideoDirect ? 'Bild direkt' : t.VideoCodec?.toUpperCase(), t.Bitrate && fmt.dec(t.Bitrate / 1e6) + ' Mbit/s', t.HardwareAccelerationType && t.HardwareAccelerationType !== 'none' && t.HardwareAccelerationType.toUpperCase()].filter(Boolean).join(' · ')))),
    h('footer', {}, s.SupportsMediaControl && button('', toggle, { sym: p.IsPaused ? 'play' : 'pause', title: p.IsPaused ? 'Weiter' : 'Pause', small: true }),
      s.SupportsMediaControl && button('', stop, { sym: 'stop', title: 'Beenden', small: true }),
      button('Nachricht', message, { sym: 'chat', small: true })));
}

const tile = (name, value, sub) => h('div', { class: 'tile' }, h('span', {}, name), h('b', {}, value), h('small', {}, sub));

export function disks(storage) {
  // Mehrere Ordner auf demselben Datenträger sind eine Zeile.
  const m = new Map();
  const add = (name, f) => {
    if (!f?.Path) return;
    const k = `${f.FreeSpace}/${f.UsedSpace}`; // in Containern hat derselbe Datenträger je Einbindung eine andere Kennung
    if (!m.has(k)) m.set(k, { names: new Set(), free: f.FreeSpace, used: f.UsedSpace });
    m.get(k).names.add(name);
  };
  add('Programmdaten', storage.ProgramDataFolder);
  add('Cache', storage.CacheFolder);
  add('Umwandlung', storage.TranscodingTempFolder);
  add('Metadaten', storage.InternalMetadataFolder);
  for (const l of storage.Libraries ?? []) for (const f of l.Folders) add(l.Name, f);
  return h('ul', { class: 'rows' }, [...m.values()].filter((d) => d.free + d.used > 0).map((d) => {
    const share = d.used / (d.free + d.used) * 100;
    return h('li', {}, h('div', {}, [...d.names].join(', '), h('div', { class: 'meter ' + (share > 97 ? 'bad' : share > 90 ? 'warn' : ''), style: { margin: '.35rem 0 .2rem' } }, h('i', { style: { width: share + '%' } })),
      h('small', {}, `${fmt.bytes(d.free)} frei von ${fmt.bytes(d.free + d.used)}`)), share > 90 && badge(share > 97 ? 'fast voll' : 'wird voll', share > 97 ? 'bad' : 'warn', 'warn'));
  }));
}

export default async function (ctx) {
  const now = h('div', {}), tiles = h('div', { class: 'tiles' }), load = h('div', { class: 'grid' }), tasks = h('div', {}), log = h('div', {}), space = h('div', {}, h('p', { class: 'muted' }, 'Wird ermittelt …'));
  const [info, counts, week] = await Promise.all([api.get('System/Info', null, ctx.signal), api.get('Items/Counts', null, ctx.signal), api.get('Instant/Stats/Overview', { days: 14, timeZone: zone }, ctx.signal)]);
  ctx.title('Übersicht', { sub: `${info.ServerName} · Jellyfin ${info.Version}` });
  let status, sessions = [];

  const drawTiles = () => {
    const s = status.Samples.at(-1), running = sessions.filter(plays), today = week.Buckets.at(-1);
    morph(tiles,
      tile('Läuft gerade', fmt.num(running.length), running.length ? fmt.count(running.filter((x) => x.PlayState?.PlayMethod === 'Transcode').length, 'Umwandlung', 'Umwandlungen') : 'niemand schaut'),
      tile('Heute gesehen', fmt.short(today.Movies + today.Episodes + today.Music + today.Other), fmt.count(today.Plays, 'Wiedergabe', 'Wiedergaben')),
      tile('Prozessor', s ? fmt.pct(Math.round(s.Cpu)) : '–', s ? `davon dieser Server ${fmt.pct(Math.round(s.OwnCpu))}` : 'wird gemessen'),
      tile('Arbeitsspeicher', s ? fmt.bytes(s.Memory) : '–', s ? `von ${fmt.bytes(s.MemoryTotal)}, Server ${fmt.bytes(s.Own)}` : 'wird gemessen'),
      tile('Bestand', fmt.count(counts.MovieCount, 'Film', 'Filme'), `${fmt.count(counts.SeriesCount, 'Serie', 'Serien')}, ${fmt.count(counts.EpisodeCount, 'Folge', 'Folgen')}`),
      tile('Datenbank', fmt.bytes(status.Database.Size), status.Database.Kind));
  };
  const drawLoad = () => {
    const l = status.Samples, data = (f) => l.map((x) => ({ date: x.Date, values: f(x) }));
    if (l.length < 2) return load.replaceChildren(card('Auslastung', {}, empty('Noch keine Messwerte', 'Seit dem Start wird alle zehn Sekunden gemessen, gleich ist etwas zu sehen.')));
    load.replaceChildren(
      chartCard('Prozessor', 'Letzte Stunde', lines('Auslastung des Prozessors in der letzten Stunde', data((x) => [x.Cpu, x.OwnCpu]), [{ name: 'Rechner', color: 'var(--c1)' }, { name: 'Dieser Server', color: 'var(--c2)' }], 'percent'), 'half'),
      chartCard('Netzwerk', 'Letzte Stunde', lines('Netzwerkverkehr der letzten Stunde', data((x) => [x.NetOut, x.NetIn]), [{ name: 'Gesendet', color: 'var(--c1)' }, { name: 'Empfangen', color: 'var(--c3)' }], 'rate'), 'half'));
  };
  const refresh = async () => {
    sessions = await api.get('Sessions', { activeWithinSeconds: 960 }, ctx.signal);
    const running = sessions.filter(plays);
    if (!now.contains(document.activeElement) || !now.querySelector('.busy')) morph(now, running.length ? h('div', { class: 'live' }, running.map((s) => live(s, refresh))) :
      empty('Gerade läuft nichts', sessions.length ? `${fmt.count(sessions.length, 'Gerät ist', 'Geräte sind')} verbunden.` : null));
    if (status) drawTiles();
  };
  const slow = async () => {
    status = await api.get('Instant/Status', { samples: 360 }, ctx.signal);
    drawTiles();
    if (!load.matches(':hover')) drawLoad();
  };
  const slower = async () => {
    const [t, a] = await Promise.all([api.get('ScheduledTasks', { isHidden: false }, ctx.signal), api.get('System/ActivityLog/Entries', { limit: 8 }, ctx.signal)]);
    const busy = t.filter((x) => x.State !== 'Idle'), bad = t.filter((x) => x.LastExecutionResult?.Status === 'Failed');
    morph(tasks, busy.length || bad.length ? h('ul', { class: 'rows' }, busy.map((x) => h('li', {}, h('div', {}, x.Name, h('div', { class: 'meter', style: { 'margin-top': '.35rem' } }, h('i', { style: { width: (x.CurrentProgressPercentage ?? 0) + '%' } }))), h('span', { class: 'num' }, fmt.pct(Math.round(x.CurrentProgressPercentage ?? 0))))),
      bad.map((x) => h('li', {}, h('div', {}, x.Name, h('small', {}, x.LastExecutionResult.ErrorMessage || fmt.ago(x.LastExecutionResult.EndTimeUtc))), badge('Fehler', 'bad', 'warn')))) : h('p', { class: 'muted' }, 'Es läuft keine, und die letzten Läufe waren erfolgreich.'));
    morph(log, h('ul', { class: 'rows' }, a.Items.map((x) => h('li', {}, h('div', {}, x.Name, h('small', {}, fmt.ago(x.Date))), x.Severity !== 'Information' && badge(x.Severity === 'Error' ? 'Fehler' : 'Hinweis', x.Severity === 'Error' ? 'bad' : 'warn', 'warn')))));
  };
  const day = new Intl.DateTimeFormat('de-DE', { day: 'numeric', month: 'numeric' }), long = new Intl.DateTimeFormat('de-DE', { weekday: 'long', day: 'numeric', month: 'long' });
  const sets = ['Movies', 'Episodes', 'Music', 'Other'].filter((k, i) => i < 2 || week.Buckets.some((b) => b[k]));
  const recent = columns('Gesehene Zeit der letzten 14 Tage', week.Buckets.map((b) => { const d = new Date(b.Date + 'T00:00'); return { label: day.format(d), title: long.format(d), plays: b.Plays, values: sets.map((k) => b[k]) }; }),
    sets.map((k) => series[k]), 'time', { height: 210, note: (d) => [[null, 'Wiedergaben', fmt.num(d.plays)]] });

  await Promise.all([slow(), refresh(), slower()]);
  poll(ctx.signal, 5000, refresh);
  poll(ctx.signal, 30000, slow);
  poll(ctx.signal, 15000, slower);
  api.get('System/Info/Storage', null, ctx.signal).then((s) => space.replaceChildren(disks(s)), () => space.replaceChildren(h('p', { class: 'muted' }, 'Ließ sich nicht ermitteln.')));

  return h('div', {}, info.HasPendingRestart && h('div', { class: 'note warn' }, icon('info'), h('div', {}, 'Einige Änderungen gelten erst nach einem Neustart. ', h('a', { href: 'system' }, 'Zum Neustart'))),
    tiles, card('Läuft gerade', {}, now),
    h('div', { class: 'grid stretch', style: { 'margin-top': '1rem' } }, chartCard('Gesehen in den letzten 14 Tagen', null, recent, 'two3'),
      card('Speicherplatz', { cls: 'third' }, space)), h('div', { style: { 'margin-top': '1rem' } }, load),
    h('div', { class: 'grid', style: { 'margin-top': '1rem' } }, card('Zuletzt geschehen', { cls: 'half', actions: h('a', { href: 'logs/activity' }, 'Alles ansehen') }, log), card('Aufgaben', { cls: 'half', actions: h('a', { href: 'tasks' }, 'Alle Aufgaben') }, tasks)));
}
