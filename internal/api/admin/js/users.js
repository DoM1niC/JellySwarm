// Benutzer: Übersicht, Anlegen und alles, was zu einem Konto gehört.
import { api, ask, avatar, badge, button, card, dialog, empty, fmt, h, icon, label, listing, session, toast, values } from './core.js';
import { folders, form, mbit } from './form.js';

const providers = () => api.get('Auth/Providers');
const how = (u, l) => { // Woher das Konto kommt, sofern nicht von hier
  const id = u.Policy.AuthenticationProviderId, p = l.find((x) => x.Id === id);
  if (!p) return /ldap/i.test(id) ? 'LDAP' : /sso/i.test(id) ? 'SSO' : null; // gerade nicht eingerichtet
  return !/default/i.test(p.Name) ? p.Name.replace(/[ -]?(Authentication|Auth)\b.*$/i, '') || p.Name : null;
};

async function list(ctx) {
  const [users, auth] = await Promise.all([api.get('Users', null, ctx.signal), providers()]);
  users.sort((a, b) => label(a).localeCompare(label(b), 'de'));
  const from = (u) => how(u, auth) ?? 'Dieser Server', last = (u) => (u.LastActivityDate ? new Date(u.LastActivityDate).getTime() : 0), days = (n) => Date.now() - n * 864e5;
  const l = listing(ctx, {
    rows: users, search: 'Benutzer suchen', text: (u) => u.Name + ' ' + label(u), cards: true, frame: (...x) => h('div', {}, ...x),
    filters: [{ key: 'role', name: 'Rolle', options: [['', 'Alle Rollen'], ['admin', 'Administratoren'], ['user', 'Ohne Verwaltungsrecht'], ['disabled', 'Gesperrt']], test: (u, v) => (v === 'disabled' ? u.Policy.IsDisabled : u.Policy.IsAdministrator === (v === 'admin')) },
      new Set(users.map(from)).size > 1 && { key: 'source', name: 'Herkunft', options: values(from, 'Jede Herkunft'), test: (u, v) => from(u) === v },
      { key: 'active', name: 'Aktivität', options: [['', 'Aktiv oder nicht'], ['7', 'Aktiv in 7 Tagen'], ['30', 'Aktiv in 30 Tagen'], ['-90', 'Seit 90 Tagen nicht da'], ['never', 'Noch nie da']], test: (u, v) => (v === 'never' ? !last(u) : v < 0 ? last(u) > 0 && last(u) < days(-v) : last(u) >= days(v)) }],
    sorts: [['name', 'Nach Name'], ['last', 'Zuletzt aktiv', (a, b) => last(b) - last(a)]],
    draw: (l) => h('div', { class: 'people' }, l.map((u) => h('a', { class: 'card', href: 'users/' + u.Id }, avatar(u), h('div', {}, h('strong', {}, label(u)), h('small', {}, label(u) !== u.Name && u.Name + ' · ', u.LastActivityDate ? 'aktiv ' + fmt.ago(u.LastActivityDate) : 'noch nie da'),
      h('div', { class: 'badges' }, u.Policy.IsAdministrator && badge('Administrator', 'blue'), u.Policy.IsDisabled && badge('gesperrt', 'bad'), how(u, auth) && badge(how(u, auth))))))),
  });
  ctx.title('Benutzer', { sub: fmt.count(users.length, 'Konto', 'Konten'), actions: button('Benutzer anlegen', async () => {
    let name, password, all;
    const id = await dialog({
      title: 'Benutzer anlegen',
      body: () => [h('label', { class: 'stack' }, h('span', {}, 'Name'), name = h('input', { type: 'text', autocomplete: 'off', autofocus: true })), h('label', { class: 'stack' }, h('span', {}, 'Passwort'), password = h('input', { type: 'password', autocomplete: 'new-password' })),
        h('label', { class: 'check' }, all = h('input', { type: 'checkbox', checked: true }), 'Darf alle Bibliotheken sehen')],
      actions: (close) => [button('Abbrechen', () => close()), button('Anlegen', async () => {
        if (!name.value.trim()) { name.focus(); throw new Error('Der Name fehlt.'); }
        if (!password.value && !await ask('Ohne Passwort anlegen?', 'Jeder, der den Server erreicht, könnte sich mit diesem Konto anmelden.', { ok: 'Ohne Passwort anlegen', danger: true })) return;
        const u = await api.post('Users/New', { Name: name.value.trim(), Password: password.value });
        if (u.Policy.EnableAllFolders !== all.checked) await api.post(`Users/${u.Id}/Policy`, { ...u.Policy, EnableAllFolders: all.checked });
        close(u.Id);
      }, { kind: 'primary', type: 'submit' })],
    });
    if (id) ctx.go('users/' + id);
  }, { kind: 'primary', sym: 'plus' }) });
  return l.el;
}

const bool = (key, label, help, more) => ({ key, label, help, type: 'bool', ...more });
const unrated = [['Movie', 'Filme'], ['Series', 'Serien'], ['Trailer', 'Trailer'], ['Music', 'Musik'], ['Book', 'Bücher'], ['LiveTvChannel', 'Live-TV-Sender'], ['LiveTvProgram', 'Live-TV-Sendungen'], ['ChannelContent', 'Internetkanäle'], ['Other', 'Anderes']];
const days = [['Everyday', 'Täglich'], ['Weekday', 'Montag bis Freitag'], ['Weekend', 'Am Wochenende'], ['Monday', 'Montag'], ['Tuesday', 'Dienstag'], ['Wednesday', 'Mittwoch'], ['Thursday', 'Donnerstag'], ['Friday', 'Freitag'], ['Saturday', 'Samstag'], ['Sunday', 'Sonntag']];
const hour = (n) => `${String(Math.floor(n)).padStart(2, '0')}:${String(Math.round(n % 1 * 60)).padStart(2, '0')}`;

async function ratings() {
  const l = await api.get('Localization/ParentalRatings'), m = new Map();
  for (const r of l) { // Gleichwertige Freigaben verschiedener Länder stehen zusammen
    if (!r.RatingScore) continue;
    const k = `${r.RatingScore.score}|${r.RatingScore.subScore ?? ''}`;
    m.set(k, [...(m.get(k) ?? []), r.Name]);
  }
  return [['', 'Keine Grenze'], ...[...m].map(([k, n]) => [k, n.slice(0, 5).join(' / ')])];
}

const tabs = [['', 'Konto'], ['rechte', 'Rechte'], ['bibliotheken', 'Bibliotheken'], ['jugendschutz', 'Jugendschutz']];

async function edit(ctx, id, tab = '') {
  const u = await api.get('Users/' + id, null, ctx.signal), me = id === session.user.Id;
  const auth = await providers();
  const user = { load: () => api.get('Users/' + id), save: (o) => api.post('Users', o, { userId: id }) };
  const look = { load: async () => ({ DisplayName: (await api.get('Users/' + id)).DisplayName ?? '' }), save: (o) => api.post(`Instant/Users/${id}/DisplayName`, o) };
  const policy = { load: async () => (await api.get('Users/' + id)).Policy, save: (o) => api.post(`Users/${id}/Policy`, o) };
  ctx.title(label(u), { back: ['users', 'Benutzer'], sub: u.LastActivityDate ? `zuletzt aktiv ${fmt.ago(u.LastActivityDate)}, angemeldet ${fmt.ago(u.LastLoginDate)}` : 'noch nie angemeldet', actions: [h('a', { class: 'button', href: 'stats/users/' + id }, icon('chart'), 'Statistik'), !me && button('Löschen', async () => {
    if (!await ask('Benutzer löschen?', `Das Konto „${u.Name}“ und alles, was dazu gemerkt ist (Gesehen-Status, Favoriten, Anmeldungen), wird gelöscht. In der Statistik bleibt es ohne Namen stehen.`, { ok: 'Löschen', danger: true })) return;
    await api.del('Users/' + id);
    toast('Der Benutzer ist gelöscht.');
    ctx.guard = null;
    ctx.go('users');
  }, { kind: 'danger', sym: 'trash' })] });
  const nav = h('nav', { class: 'tabs', 'aria-label': 'Benutzer' }, tabs.map(([p, n]) => h('a', { href: `users/${id}${p && '/' + p}`, 'aria-current': p === tab ? 'page' : null }, n)));
  const page = (e) => h('div', {}, nav, e);

  if (tab === 'rechte') return page(await form(ctx, { sources: { policy }, groups: [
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
  ] }));

  if (tab === 'bibliotheken') return page(await form(ctx, { sources: { policy }, groups: [
    { title: 'Bibliotheken', fields: [bool('EnableAllFolders', 'Alle Bibliotheken', 'Auch solche, die noch dazukommen.'), { key: 'EnabledFolders', label: 'Nur diese', type: 'checks', options: folders, show: (v) => !v('EnableAllFolders') }] },
    { title: 'Geräte', fields: [bool('EnableAllDevices', 'Von allen Geräten'), { key: 'EnabledDevices', label: 'Nur von diesen', type: 'checks', options: async () => (await api.get('Devices')).Items.map((d) => [d.Id, `${d.CustomName || d.Name} (${d.AppName})`]), show: (v) => !v('EnableAllDevices') }] },
  ] }));

  if (tab === 'jugendschutz') return page(await form(ctx, { sources: { policy }, groups: [
    { title: 'Altersfreigabe', fields: [
      { key: 'MaxParentalRating', label: 'Höchste erlaubte Freigabe', help: 'Alles mit höherer Freigabe ist unsichtbar.', type: 'select', options: ratings, read: (p) => (p.MaxParentalRating === undefined || p.MaxParentalRating === null ? '' : `${p.MaxParentalRating}|${p.MaxParentalSubRating ?? ''}`), write: (p, v) => { const [a, b] = v.split('|'); p.MaxParentalRating = v ? Number(a) : null; p.MaxParentalSubRating = v && b ? Number(b) : null; } },
      { key: 'BlockUnratedItems', label: 'Ohne Freigabe ausblenden', type: 'checks', options: unrated },
    ] },
    { title: 'Schlagwörter', fields: [{ key: 'AllowedTags', label: 'Nur Titel mit einem dieser Schlagwörter', help: 'Leer: alle.', type: 'list', lines: true }, { key: 'BlockedTags', label: 'Keine Titel mit diesen Schlagwörtern', type: 'list', lines: true }] },
    { title: 'Zeiten', sub: 'Ohne Eintrag ist der Zugriff jederzeit erlaubt. Für Administratoren gelten die Zeiten nicht.', fields: [{ key: 'AccessSchedules', label: 'Zugriff nur', help: 'Eine Zeile je Zeitraum, zum Beispiel: Montag bis Freitag 15:00-20:00', type: 'list', lines: true,
      read: (p) => (p.AccessSchedules ?? []).map((s) => `${days.find(([k]) => k === s.DayOfWeek)?.[1] ?? s.DayOfWeek} ${hour(s.StartHour)}-${hour(s.EndHour)}`),
      write: (p, l) => { p.AccessSchedules = l.map((x) => {
        const m = /^(.*?)\s+(\d{1,2})(?::(\d\d))?\s*[-–]\s*(\d{1,2})(?::(\d\d))?$/.exec(x), d = m && days.find(([k, n]) => [k, n].some((y) => y.toLowerCase() === m[1].toLowerCase()));
        const from = m && Number(m[2]) + Number(m[3] ?? 0) / 60, to = m && Number(m[4]) + Number(m[5] ?? 0) / 60;
        if (!d || from >= to || to > 24) throw new Error(`„${x}“ ist kein Zeitraum. Beispiel: Samstag 10:00-21:30`);
        return { DayOfWeek: d[0], StartHour: from, EndHour: to, UserId: id };
      }); } }] },
  ] }));

  if (tab) return page(empty('Diese Seite gibt es nicht.'));
  const pass = h('input', { type: 'password', autocomplete: 'new-password', 'aria-label': 'Neues Passwort' }), current = me && h('input', { type: 'password', autocomplete: 'current-password', 'aria-label': 'Bisheriges Passwort' });
  const outside = how(u, auth), provider = u.Policy.AuthenticationProviderId; // das Passwort eines LDAP- oder SSO-Kontos gehört dorthin
  return page(await form(ctx, { sources: { user, look, policy }, groups: [
    { title: 'Konto', fields: [{ key: 'Name', label: 'Benutzername', help: 'Zum Anmelden.', required: true }, { key: 'DisplayName', src: 'look', label: 'Anzeigename', help: 'Kommt bei der Anmeldung von LDAP oder SSO. Was hier von Hand steht, hat Vorrang; leer gilt wieder der Name von dort.' }, bool('IsDisabled', 'Gesperrt', 'Kann sich nicht mehr anmelden, bestehende Anmeldungen enden.', { src: 'policy', show: () => !me }), bool('IsHidden', 'Auf der Anmeldeseite nicht anzeigen', 'Der Name muss dann eingegeben werden.', { src: 'policy' }),
      { key: 'AuthenticationProviderId', src: 'policy', label: 'Passwort prüft', type: 'select', options: auth.map((p) => [p.Id, p.Name]) }, { key: 'LoginAttemptsBeforeLockout', src: 'policy', label: 'Sperren nach so vielen Fehlversuchen', help: '-1 sperrt nie, 0 ist die Vorgabe (3, für Administratoren 5).', type: 'number', min: -1 }] },
    ...(outside ? [] : [{ title: 'Passwort', sub: u.HasConfiguredPassword ? null : 'Dieses Konto hat noch kein Passwort.', body: () => h('div', { class: 'actions end' }, me && h('label', { class: 'stack' }, h('span', {}, 'Bisheriges Passwort'), current), h('label', { class: 'stack' }, h('span', {}, 'Neues Passwort'), pass), button('Passwort setzen', async () => {
      if (!pass.value) { pass.focus(); throw new Error('Bitte ein neues Passwort eingeben.'); }
      await api.post('Users/Password', { CurrentPw: current?.value ?? '', NewPw: pass.value }, { userId: id });
      pass.value = '';
      if (current) current.value = '';
      toast('Das Passwort ist geändert.');
    })) }]),
  ], saved: (d) => { if (d.policy.AuthenticationProviderId !== provider || d.user.Name !== u.Name || (d.look.DisplayName || '') !== (u.DisplayName ?? '')) ctx.reload(); } }));
}

export default (ctx) => (ctx.rest[0] ? edit(ctx, ctx.rest[0], ctx.rest[1]) : list(ctx));
