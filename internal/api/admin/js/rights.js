// Rechte der Benutzer: die Felder für ein Konto und das Fenster, das sie für mehrere auf einmal setzt.
import { api, ask, badge, button, dialog, fmt, h, label, segment, session, toast } from './core.js';
import { control, folders, mbit } from './form.js';

export const bool = (key, label, help, more) => ({ key, label, help, type: 'bool', ...more });

async function ratings() {
  const l = await api.get('Localization/ParentalRatings'), m = new Map();
  for (const r of l) { // Gleichwertige Freigaben verschiedener Länder stehen zusammen
    if (!r.RatingScore) continue;
    const k = `${r.RatingScore.score}|${r.RatingScore.subScore ?? ''}`;
    m.set(k, [...(m.get(k) ?? []), r.Name]);
  }
  return [['', 'Keine Grenze'], ...[...m].map(([k, n]) => [k, n.slice(0, 5).join(' / ')])];
}

export const disabled = (more) => bool('IsDisabled', 'Gesperrt', 'Kann sich nicht mehr anmelden, bestehende Anmeldungen enden.', more);
export const hidden = (more) => bool('IsHidden', 'Auf der Anmeldeseite nicht anzeigen', 'Der Name muss dann eingegeben werden.', more);
export const rating = () => ({ key: 'MaxParentalRating', label: 'Höchste erlaubte Freigabe', help: 'Alles mit höherer Freigabe ist unsichtbar.', type: 'select', options: ratings,
  read: (p) => (p.MaxParentalRating === undefined || p.MaxParentalRating === null ? '' : `${p.MaxParentalRating}|${p.MaxParentalSubRating ?? ''}`),
  write: (p, v) => { const [a, b] = v.split('|'); p.MaxParentalRating = v ? Number(a) : null; p.MaxParentalSubRating = v && b ? Number(b) : null; } });

export const rights = () => [
  { title: 'Verwaltung', fields: [bool('IsAdministrator', 'Administrator', 'Darf alles, auch diese Verwaltung benutzen.'), bool('EnableCollectionManagement', 'Sammlungen bearbeiten'), bool('EnableSubtitleManagement', 'Untertitel bearbeiten'), bool('EnableLyricManagement', 'Liedtexte bearbeiten')] },
  { title: 'Wiedergabe', fields: [
    bool('EnableMediaPlayback', 'Medien abspielen'), bool('EnableVideoPlaybackTranscoding', 'Video darf umgewandelt werden', 'Braucht viel Rechenleistung.'), bool('EnableAudioPlaybackTranscoding', 'Ton darf umgewandelt werden'), bool('EnablePlaybackRemuxing', 'Umverpacken ohne Umwandlung', 'Braucht kaum Leistung.'),
    bool('ForceRemoteSourceTranscoding', 'Quellen aus dem Internet immer umwandeln'), { key: 'RemoteClientBitrateLimit', label: 'Höchste Datenrate über das Internet', help: 'Leer: Es gilt die Einstellung des Servers.', ...mbit, zero: 'wie Server' },
    { key: 'MaxActiveSessions', label: 'Gleichzeitige Anmeldungen', type: 'number', min: 0, zero: 'beliebig viele' }, { key: 'SyncPlayAccess', label: 'Gemeinsam ansehen (SyncPlay)', type: 'select', options: [['CreateAndJoinGroups', 'Gruppen anlegen und beitreten'], ['JoinGroups', 'Nur beitreten'], ['None', 'Nicht erlaubt']] },
  ] },
  { title: 'Mehr', fields: [
    bool('EnableContentDownloading', 'Herunterladen'), bool('EnableRemoteAccess', 'Zugriff aus dem Internet'), bool('EnableRemoteControlOfOtherUsers', 'Wiedergabe anderer Benutzer steuern'), bool('EnableSharedDeviceControl', 'Gemeinsam genutzte Geräte steuern', 'Zum Beispiel DLNA-Geräte.'), bool('EnableLiveTvAccess', 'Live-TV ansehen'), bool('EnableLiveTvManagement', 'Aufnahmen verwalten'), bool('EnableUserPreferenceAccess', 'Eigene Einstellungen ändern'),
    bool('EnableContentDeletion', 'Medien löschen', 'Löscht die Dateien von der Platte.'), { key: 'EnableContentDeletionFromFolders', label: 'Medien löschen nur in', type: 'checks', options: folders, show: (v) => !v('EnableContentDeletion') },
  ] },
];

// ---- Mehrere Konten auf einmal ----

const three = [['', 'Unverändert'], [true, 'Ja'], [false, 'Nein']];

// row ist eine Zeile, in der zunächst nichts geändert wird. get() liefert undefined oder den neuen Wert.
function row(f, users, changed, options) {
  const line = (input, info, below) => h('div', { class: 'field pick' }, h('div', { class: 'about' }, h('span', { class: 'name' }, f.label), h('small', {}, [info, f.help].filter(Boolean).join(' · '))), h('div', { class: 'control' }, input), below);
  let value = '';
  if (f.type === 'bool') {
    const n = users.filter((u) => f.of(u)).length, now = users.length < 2 ? (n ? 'jetzt ja' : 'jetzt nein') : n === users.length ? 'jetzt alle' : n ? `jetzt ${fmt.num(n)} von ${fmt.num(users.length)}` : 'jetzt niemand';
    return { f, el: line(segment(f.label, three, '', (v) => { value = v; changed(); }), now), get: () => (value === '' ? undefined : value) };
  }
  const ctl = control(f, f.read ? f.read(users[0].Policy) : users[0].Policy[f.key], options, changed), box = h('div', { class: 'below', hidden: true }, ctl.el);
  return { f, el: line(segment(f.label, [['', 'Unverändert'], ['set', 'Ändern']], '', (v) => { value = v; box.hidden = !v; changed(); }), '', box), input: ctl.input, get: () => (value ? ctl.get() : undefined) };
}

/** Fragt, was sich für diese Benutzer ändern soll, und ändert nur das. Ergebnis: ob etwas geschehen ist. */
export async function changeMany(users) {
  const own = (g) => ({ ...g, fields: g.fields.filter((f) => f.type !== 'checks').map((f) => ({ ...f, of: (u) => u.Policy[f.key] })) });
  const [libraries, ages] = await Promise.all([folders(), ratings()]);
  const sees = (id) => (u) => u.Policy.EnableAllFolders || (u.Policy.EnabledFolders ?? []).includes(id);
  const byTitle = Object.fromEntries(rights().map((g) => [g.title, own(g)]));
  const groups = [byTitle.Mehr, byTitle.Wiedergabe,
    { title: 'Bibliotheken', fields: [{ ...bool('EnableAllFolders', 'Alle Bibliotheken', 'Auch solche, die noch dazukommen.'), of: (u) => u.Policy.EnableAllFolders }, ...libraries.map(([id, name]) => ({ ...bool('', name), folder: id, of: sees(id) }))] },
    own({ title: 'Konto', fields: [disabled(), hidden(), rating()] }), byTitle.Verwaltung];
  const rows = [], pages = [], names = groups.map((g, i) => [i, g.title === 'Mehr' ? 'Zugriff' : g.title]);
  const note = h('span', { class: 'grow muted', role: 'status' });
  const chosen = () => rows.filter((r) => r.get() !== undefined && !r.el.hidden);
  const update = () => {
    const all = rows.find((r) => r.f.key === 'EnableAllFolders').get();
    for (const r of rows) if (r.f.folder) r.el.hidden = all === true;
    const n = chosen().length;
    note.textContent = n ? fmt.count(n, 'Änderung', 'Änderungen') : 'Noch nichts geändert';
    send.disabled = !n;
  };
  const apply = (p, changes) => {
    const l = changes.filter((r) => r.f.folder), all = changes.find((r) => r.f.key === 'EnableAllFolders')?.get();
    for (const r of changes) if (!r.f.folder && r.f.key !== 'EnableAllFolders') { if (r.f.write) r.f.write(p, r.get()); else p[r.f.key] = r.get(); }
    if (all === true) p.EnableAllFolders = true;
    else if (all === false || l.some((r) => !r.get() || !p.EnableAllFolders)) { // Wer alle sah, behält die übrigen einzeln
      const set = new Set(p.EnableAllFolders ? libraries.map(([id]) => id) : p.EnabledFolders ?? []);
      for (const r of l) if (r.get()) set.add(r.f.folder); else set.delete(r.f.folder);
      p.EnableAllFolders = false;
      p.EnabledFolders = [...set];
    }
  };
  const save = async (close) => {
    const bad = rows.find((r) => r.input && r.get() !== undefined && !r.input.checkValidity());
    if (bad) { bad.input.reportValidity(); return; }
    const changes = chosen(), sets = (key, v) => changes.some((r) => r.f.key === key && r.get() === v), who = fmt.count(users.length, 'Benutzer', 'Benutzer');
    if (sets('IsAdministrator', true) && !await ask('Zu Administratoren machen?', `${who} ${users.length === 1 ? 'darf' : 'dürfen'} dann alles, auch diese Verwaltung benutzen.`, { ok: 'Zu Administratoren machen', danger: true })) return;
    if (sets('IsDisabled', true) && !await ask('Sperren?', `${who} ${users.length === 1 ? 'wird' : 'werden'} abgemeldet und ${users.length === 1 ? 'kann' : 'können'} sich nicht mehr anmelden.`, { ok: 'Sperren', danger: true })) return;
    const failed = [];
    let done = 0;
    for (const [i, u] of users.entries()) {
      note.textContent = `${fmt.num(i + 1)} von ${fmt.num(users.length)} …`;
      try {
        const { Policy: p } = await api.get('Users/' + u.Id), before = JSON.stringify(p), me = u.Id === session.user.Id;
        apply(p, changes.filter((r) => {
          const v = r.get(), no = me && (r.f.key === 'IsAdministrator' ? !v : r.f.key === 'IsDisabled' && v) ? 'Dir selbst nimmst du den Zugang hier nicht.' : r.f.key === 'IsDisabled' && v && p.IsAdministrator ? 'Administratoren lassen sich nicht sperren.' : '';
          if (no) failed.push([u, no]);
          return !no;
        }));
        if (JSON.stringify(p) !== before) await api.post(`Users/${u.Id}/Policy`, p);
        done++;
      } catch (e) { failed.push([u, e.message]); }
    }
    close(true);
    if (!failed.length) { toast(`Für ${who} gespeichert.`); return; }
    await dialog({ title: 'Nicht alles ließ sich ändern', body: () => h('ul', { class: 'rows' }, failed.map(([u, why]) => h('li', {}, h('div', {}, label(u), h('small', {}, why))))), actions: (close) => button('Schließen', () => close(), { kind: 'primary' }) });
  };
  let send;
  return dialog({
    title: users.length === 1 ? label(users[0]) : `${fmt.num(users.length)} Benutzer ändern`, wide: true,
    body: () => {
      for (const g of groups) { const l = g.fields.map((f) => row(f, users, () => update(), f.key === 'MaxParentalRating' ? ages : f.options)); rows.push(...l); pages.push(h('div', { hidden: pages.length > 0 }, l.map((r) => r.el))); }
      const more = users.length > 8 ? ` und ${fmt.num(users.length - 7)} weitere` : '';
      return h('div', { class: 'spaced many' }, h('p', { class: 'muted' }, users.slice(0, more ? 7 : 8).map(label).join(', ') + more), segment('Bereich', names, 0, (i) => pages.forEach((p, n) => { p.hidden = n !== i; })), h('div', { class: 'pages' }, pages));
    },
    actions: (close) => { send = button('Übernehmen', () => save(close), { kind: 'primary', type: 'submit' }); queueMicrotask(update); return [note, button('Abbrechen', () => close()), send]; },
  });
}
