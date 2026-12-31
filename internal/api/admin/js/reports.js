// Problemmeldungen zu Titeln: ansehen, beantworten, erledigen.
import { api, ask, badge, button, dialog, empty, fmt, h, icon, inLibrary, listing, poster, table, toast } from './core.js';
import { episode } from './stats.js';

const reasons = { video: ['Bild', 'film'], audio: ['Ton', 'music'], subtitles: ['Untertitel', 'chat'], playback: ['Wiedergabe', 'play'], metadata: ['Angaben oder Bilder', 'edit'], missing: ['Fehlt', 'search'], other: ['Anderes', 'info'] };
const states = { open: ['Offen', 'warn'], working: ['In Arbeit', ''], done: ['Erledigt', 'good'], declined: ['Abgelehnt', ''] };
const syms = { Series: 'tv', Season: 'tv', Episode: 'tv', Audio: 'music', MusicAlbum: 'music' };

const state = (r) => badge(states[r.Status]?.[0] ?? r.Status, states[r.Status]?.[1]);
const title = (r) => r.SeriesName || r.Name;
const part = (r) => (r.Kind === 'Season' ? r.Name : r.SeriesName ? [episode(r), r.Name].filter(Boolean).join(' · ') : '');
const place = (r) => (r.PositionTicks ? fmt.clock(r.PositionTicks) : '');
const who = (r) => r.UserName || 'Gelöschter Benutzer';

async function handle(rows, patch) {
  await api.post('Instant/Reports', { Ids: rows.map((r) => r.Id), Status: patch.Status, Answer: patch.Answer ?? '' });
  dispatchEvent(new Event('reports'));
}

async function renew(r) {
  if (!await ask('Angaben neu holen?', `Beschreibung, Bilder und Mitwirkende von „${r.Name}“ werden durch die der Anbieter ersetzt.`, { ok: 'Neu holen' })) return;
  await api.post(`Items/${r.ItemId}/Refresh`, undefined, { metadataRefreshMode: 'FullRefresh', imageRefreshMode: 'FullRefresh', replaceAllMetadata: true, replaceAllImages: true });
  toast('Wird neu geholt.');
}

async function remove(r) {
  if (!await ask('Meldung löschen?', 'Sie verschwindet auch bei dem, der sie geschrieben hat.', { ok: 'Löschen', danger: true })) return false;
  await api.del('Instant/Reports/' + r.Id);
  dispatchEvent(new Event('reports'));
  return true;
}

// Fenster zu einer Meldung; Ergebnis true, wenn sich etwas geändert hat.
async function open(r) {
  const same = r.Others ? (await api.get('Instant/Reports', { itemId: r.ItemId, status: 'open,working', limit: 500 })).Items.filter((x) => x.Id !== r.Id) : [];
  const status = h('select', {}, Object.entries(states).map(([v, [n]]) => h('option', { value: v }, n)));
  const answer = h('textarea', { rows: 3, maxlength: 2000, value: r.Answer, placeholder: 'Zum Beispiel: Neue Fassung liegt bereit.' });
  const all = h('input', { type: 'checkbox', checked: true });
  status.value = r.Status;
  const facts = [['Gemeldet', `${fmt.date(r.DateCreated)} von ${who(r)}`], ['Stelle', place(r)], ['App', r.Client], ['Gerät', r.Device], ['Wiedergabe', r.Detail], ['Bearbeitet', r.Status !== 'open' && `${fmt.date(r.DateUpdated)}${r.HandledBy ? ' von ' + r.HandledBy : ''}`]].filter(([, v]) => v);
  return dialog({
    title: title(r), wide: true,
    body: () => [
      h('div', { class: 'report' }, poster(r.SeriesId && !/^0+$/.test(r.SeriesId) ? r.SeriesId : r.ItemId, syms[r.Kind] ?? 'film'), h('div', {},
        part(r) && h('p', {}, h('b', {}, part(r))), h('p', { class: 'badges' }, badge(reasons[r.Reason]?.[0] ?? r.Reason, '', reasons[r.Reason]?.[1]), state(r), r.Gone && badge('Titel gibt es nicht mehr', 'bad')),
        h('p', { class: 'said' }, r.Text || h('span', { class: 'muted' }, 'Ohne Beschreibung')))),
      h('dl', { class: 'facts' }, facts.map(([k, v]) => [h('dt', {}, k), h('dd', {}, v)])),
      !r.Gone && h('p', { class: 'buttons' }, h('a', { class: 'button small', href: inLibrary(r.ItemId), target: '_blank', rel: 'noopener' }, icon('out'), h('span', {}, 'Titel öffnen')), h('a', { class: 'button small', href: 'media/' + r.ItemId, target: '_blank', rel: 'noopener' }, icon('edit'), h('span', {}, 'Angaben bearbeiten')),
        button('Angaben und Bilder neu holen', () => renew(r), { sym: 'refresh', small: true })),
      same.length > 0 && h('div', { class: 'note' }, icon('users'), h('div', {}, h('b', {}, `${fmt.count(same.length, 'weitere Meldung', 'weitere Meldungen')} zu diesem Titel`), h('ul', {}, same.map((x) => h('li', {}, `${who(x)}: ${reasons[x.Reason]?.[0] ?? x.Reason}${x.Text ? ' – ' + x.Text : ''}`))), h('label', { class: 'check' }, all, 'Mit derselben Antwort versehen'))),
      h('label', { class: 'stack' }, h('span', {}, 'Stand'), status),
      h('label', { class: 'stack' }, h('span', {}, 'Antwort'), answer, h('small', {}, `Liest ${who(r)} in der App unter Einstellungen → Meldungen.`)),
    ],
    actions: (close) => [button('Löschen', async () => { if (await remove(r)) close(true); }, { kind: 'ghost', sym: 'trash' }), button('Abbrechen', () => close()), button('Speichern', async () => {
      await handle([r, ...(all.checked ? same : [])], { Status: status.value, Answer: answer.value });
      toast('Gespeichert.');
      close(true);
    }, { kind: 'primary', type: 'submit' })],
  });
}

export default async function (ctx) {
  ctx.title('Meldungen', { sub: 'Probleme, die Benutzer zu Titeln gemeldet haben' });
  const show = async (r) => { if (await open(r)) await l.again(); };
  const mark = async (r, status) => { await handle([r], { Status: status, Answer: r.Answer }); toast(states[status][0] + '.'); await l.again(); };
  const acts = (r) => [title(r), { name: 'Bearbeiten …', sym: 'edit', run: () => show(r) },
    ...[['open', 'flag'], ['working', 'clock'], ['done', 'check'], ['declined', 'close']].filter(([k]) => k !== r.Status).map(([k, sym], i) => ({ name: states[k][0], sym, line: !i, run: () => mark(r, k) })),
    !r.Gone && { name: 'Titel öffnen', sym: 'out', href: inLibrary(r.ItemId), blank: true, line: true }, !r.Gone && { name: 'Angaben bearbeiten', sym: 'film', href: 'media/' + r.ItemId }, !r.Gone && { name: 'Angaben und Bilder neu holen …', sym: 'refresh', run: () => renew(r) },
    { name: 'Löschen …', sym: 'trash', danger: true, line: true, run: async () => { if (await remove(r)) await l.again(); } }];
  const l = listing(ctx, {
    load: (q) => api.get('Instant/Reports', q, ctx.signal), search: 'Titel oder Text suchen', none: empty('Nichts zu erledigen', 'Wählt jemand in der neuen Oberfläche bei einem Titel „Problem melden“, steht es hier.'),
    filters: [{ key: 'status', name: 'Stand', segment: true, value: 'open,working', options: [['open,working', 'Zu erledigen'], ['done,declined', 'Erledigt'], ['', 'Alle']] },
      { key: 'reason', name: 'Grund', options: [['', 'Alle Gründe'], ...Object.entries(reasons).map(([k, [n]]) => [k, n])] }],
    sorts: [['created', '']],
    draw: (rows, order) => table([
      { name: 'Titel', value: (r) => h('div', { class: 'title' }, poster(r.SeriesId && !/^0+$/.test(r.SeriesId) ? r.SeriesId : r.ItemId, syms[r.Kind] ?? 'film'), h('div', {}, h('b', {}, title(r)), part(r) && h('small', {}, part(r)))) },
      { name: 'Problem', value: (r) => h('div', { class: 'problem' }, h('span', { class: 'badges' }, badge(reasons[r.Reason]?.[0] ?? r.Reason, '', reasons[r.Reason]?.[1]), r.Others > 0 && badge(`+${r.Others}`, 'warn')), r.Text && h('small', {}, r.Text)) },
      { name: 'Von', opt: true, value: who }, { name: 'Gemeldet', num: true, sort: 'created', value: (r) => h('span', { title: fmt.date(r.DateCreated) }, fmt.ago(r.DateCreated)) }, { name: 'Stand', value: state },
      { name: '', num: true, value: (r) => h('span', { style: { display: 'inline-flex' } }, r.Status !== 'done' && button('', () => mark(r, 'done'), { sym: 'check', title: 'Erledigt', kind: 'ghost', small: true }), button('', () => show(r), { sym: 'edit', title: 'Bearbeiten', kind: 'ghost', small: true })) },
    ], rows, { ...order, row: show, menu: acts }),
  });
  await l.again();
  return l.el;
}
