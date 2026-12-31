// Benutzer: Übersicht, Anlegen und alles, was zu einem Konto gehört.
import { api, ask, avatar, badge, button, dialog, empty, fmt, h, icon, label, listing, more, session, toast, values } from './core.js';
import { folders, form } from './form.js';
import { bool, changeMany, disabled, hidden, rating, rights } from './rights.js';

const providers = () => api.get('Auth/Providers');
const how = (u, l) => { // Woher das Konto kommt, sofern nicht von hier
  const id = u.Policy.AuthenticationProviderId, p = l.find((x) => x.Id === id);
  if (!p) return /ldap/i.test(id) ? 'LDAP' : /sso/i.test(id) ? 'SSO' : null; // gerade nicht eingerichtet
  return !/default/i.test(p.Name) ? p.Name.replace(/[ -]?(Authentication|Auth)\b.*$/i, '') || p.Name : null;
};

const change = async (u, set) => { const { Policy } = await api.get('Users/' + u.Id); await api.post(`Users/${u.Id}/Policy`, { ...Policy, ...set }); };

async function remove(u) {
  if (!await ask('Benutzer löschen?', `Das Konto „${u.Name}“ und alles, was dazu gemerkt ist (Gesehen-Status, Favoriten, Anmeldungen), wird gelöscht. In der Statistik bleibt es ohne Namen stehen.`, { ok: 'Löschen', danger: true })) return false;
  await api.del('Users/' + u.Id);
  toast('Der Benutzer ist gelöscht.');
  return true;
}

async function password(u) {
  const p = h('input', { type: 'password', autocomplete: 'new-password', autofocus: true });
  if (await dialog({ title: 'Passwort setzen', body: () => h('label', { class: 'stack' }, h('span', {}, `Neues Passwort für ${label(u)}`), p), actions: (close) => [button('Abbrechen', () => close()), button('Passwort setzen', async () => {
    if (!p.value) { p.focus(); throw new Error('Bitte ein neues Passwort eingeben.'); }
    await api.post('Users/Password', { CurrentPw: '', NewPw: p.value }, { userId: u.Id });
    close(true);
  }, { kind: 'primary', type: 'submit' })] })) toast('Das Passwort ist geändert.');
}

async function list(ctx) {
  const load = async () => (await api.get('Users', null, ctx.signal)).sort((a, b) => label(a).localeCompare(label(b), 'de'));
  const [users, auth] = await Promise.all([load(), providers()]);
  const from = (u) => how(u, auth) ?? 'Dieser Server', last = (u) => (u.LastActivityDate ? new Date(u.LastActivityDate).getTime() : 0), days = (n) => Date.now() - n * 864e5;
  let picked = null; // ausgewählte Konten, solange mehrere geändert werden sollen
  const pick = async (on, u) => { picked = on ? new Map(u && [[u.Id, u]]) : null; bar.hidden = !on; several.hidden = on || users.length < 2; await l.again(); count(); };
  const count = () => {
    if (!picked) return;
    const found = l.matches(), all = found.every((u) => picked.has(u.Id));
    said.textContent = picked.size ? fmt.count(picked.size, 'Benutzer ausgewählt', 'Benutzer ausgewählt') : 'Benutzer antippen';
    every.replaceChildren(h('span', {}, all && found.length ? 'Keine' : `Alle ${fmt.num(found.length)}`));
    every.disabled = !found.length;
    rework.disabled = !picked.size;
  };
  const said = h('span', { role: 'status' }), every = button('Alle', async () => { const found = l.matches(), all = found.every((u) => picked.has(u.Id)); for (const u of found) if (all) picked.delete(u.Id); else picked.set(u.Id, u); await l.again(); });
  const reload = async () => { const all = await load(); head(all.length); await l.show(all); };
  const changePicked = async () => {
    if (!await changeMany([...picked.values()])) return;
    await reload();
    await pick(false);
  };
  const rework = button('Rechte ändern', changePicked, { kind: 'primary', sym: 'edit' });
  const bar = h('div', { class: 'savebar', hidden: true }, said, h('span', { class: 'grow' }), every, button('Fertig', () => pick(false)), rework);
  const several = button('Mehrere auswählen', () => pick(true), { sym: 'check' });
  several.hidden = users.length < 2;
  const person = (u) => [avatar(u), h('div', {}, h('strong', {}, label(u)), h('small', {}, label(u) !== u.Name && u.Name + ' · ', u.LastActivityDate ? 'aktiv ' + fmt.ago(u.LastActivityDate) : 'noch nie da'),
    h('div', { class: 'badges' }, u.Policy.IsAdministrator && badge('Administrator', 'blue'), u.Policy.IsDisabled && badge('gesperrt', 'bad'), how(u, auth) && badge(how(u, auth))))];
  const devices = async (u) => {
    if (!(await api.get('Devices', { userId: u.Id })).Items.length) return toast(`${label(u)} ist auf keinem Gerät angemeldet.`);
    await ctx.go('devices?user=' + encodeURIComponent(label(u)));
  };
  const acts = (u) => {
    if (picked) return [label(u), { name: picked.has(u.Id) ? 'Abwählen' : 'Auswählen', sym: 'check', run: () => { if (picked.has(u.Id)) picked.delete(u.Id); else picked.set(u.Id, u); return l.again(); } },
      { name: 'Rechte der Ausgewählten ändern', sym: 'edit', disabled: !picked.size, run: changePicked }, { name: 'Auswahl beenden', sym: 'close', line: true, run: () => pick(false) }];
    const to = 'users/' + u.Id, me = u.Id === session.user.Id, { IsAdministrator: admin, IsDisabled: off } = u.Policy;
    return [label(u), { name: 'Konto', sym: 'edit', href: to }, { name: 'Rechte', sym: 'key', href: to + '/rechte' }, { name: 'Bibliotheken', sym: 'folder', href: to + '/bibliotheken' }, { name: 'Jugendschutz', sym: 'users', href: to + '/jugendschutz' },
      { name: 'Statistik', sym: 'chart', href: 'stats/' + to, line: true }, { name: 'Geräte', sym: 'device', run: () => devices(u) },
      !me && !how(u, auth) && { name: 'Passwort setzen', sym: 'key', line: true, run: () => password(u) },
      !me && { name: admin ? 'Verwaltungsrecht entziehen' : 'Zum Administrator machen', sym: 'gear', line: !!how(u, auth), run: async () => {
        if (!admin && !await ask('Zum Administrator machen?', `${label(u)} darf dann alles, auch diese Verwaltung benutzen.`, { ok: 'Zum Administrator machen', danger: true })) return;
        await change(u, { IsAdministrator: !admin });
        toast(admin ? `${label(u)} darf den Server nicht mehr verwalten.` : `${label(u)} ist jetzt Administrator.`);
        await reload();
      } },
      !me && (off || !admin) && { name: off ? 'Entsperren' : 'Sperren', sym: 'power', run: async () => {
        if (!off && !await ask('Benutzer sperren?', `${label(u)} wird überall abgemeldet und kann sich nicht mehr anmelden.`, { ok: 'Sperren', danger: true })) return;
        await change(u, { IsDisabled: !off });
        toast(off ? `${label(u)} kann sich wieder anmelden.` : `${label(u)} ist gesperrt.`);
        await reload();
      } },
      users.length > 1 && { name: 'Mehrere auswählen', sym: 'check', line: true, run: () => pick(true, u) },
      !me && { name: 'Löschen', sym: 'trash', danger: true, line: true, run: async () => { if (await remove(u)) await reload(); } }];
  };
  const tick = (u) => { const c = h('input', { type: 'checkbox', checked: picked.has(u.Id), onchange: () => { if (c.checked) picked.set(u.Id, u); else picked.delete(u.Id); count(); } }); return h('label', { class: 'card', menu: () => acts(u) }, ...person(u), c); };
  const l = listing(ctx, {
    rows: users, search: 'Benutzer suchen', text: (u) => u.Name + ' ' + label(u), cards: true, frame: (...x) => h('div', {}, ...x),
    filters: [{ key: 'role', name: 'Rolle', options: [['', 'Alle Rollen'], ['admin', 'Administratoren'], ['user', 'Ohne Verwaltungsrecht'], ['disabled', 'Gesperrt']], test: (u, v) => (v === 'disabled' ? u.Policy.IsDisabled : u.Policy.IsAdministrator === (v === 'admin')) },
      new Set(users.map(from)).size > 1 && { key: 'source', name: 'Herkunft', options: values(from, 'Jede Herkunft'), test: (u, v) => from(u) === v },
      { key: 'active', name: 'Aktivität', options: [['', 'Aktiv oder nicht'], ['7', 'Aktiv in 7 Tagen'], ['30', 'Aktiv in 30 Tagen'], ['-90', 'Seit 90 Tagen nicht da'], ['never', 'Noch nie da']], test: (u, v) => (v === 'never' ? !last(u) : v < 0 ? last(u) > 0 && last(u) < days(-v) : last(u) >= days(v)) }],
    sorts: [['name', 'Nach Name'], ['last', 'Zuletzt aktiv', (a, b) => last(b) - last(a)]],
    draw: (l) => { queueMicrotask(count); return h('div', { class: 'people' }, l.map((u) => (picked ? tick(u) : h('div', { class: 'person', menu: () => acts(u) }, h('a', { class: 'card', href: 'users/' + u.Id }, ...person(u)), more(() => acts(u), `Mehr zu ${label(u)}`))))); },
  });
  const add = button('Benutzer anlegen', async () => {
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
  }, { kind: 'primary', sym: 'plus' });
  const head = (n) => ctx.title('Benutzer', { sub: fmt.count(n, 'Konto', 'Konten'), actions: [several, add] });
  head(users.length);
  return h('div', {}, l.el, bar);
}

const unrated = [['Movie', 'Filme'], ['Series', 'Serien'], ['Trailer', 'Trailer'], ['Music', 'Musik'], ['Book', 'Bücher'], ['LiveTvChannel', 'Live-TV-Sender'], ['LiveTvProgram', 'Live-TV-Sendungen'], ['ChannelContent', 'Internetkanäle'], ['Other', 'Anderes']];
const days = [['Everyday', 'Täglich'], ['Weekday', 'Montag bis Freitag'], ['Weekend', 'Am Wochenende'], ['Monday', 'Montag'], ['Tuesday', 'Dienstag'], ['Wednesday', 'Mittwoch'], ['Thursday', 'Donnerstag'], ['Friday', 'Freitag'], ['Saturday', 'Samstag'], ['Sunday', 'Sonntag']];
const hour = (n) => `${String(Math.floor(n)).padStart(2, '0')}:${String(Math.round(n % 1 * 60)).padStart(2, '0')}`;

const tabs = [['', 'Konto'], ['rechte', 'Rechte'], ['bibliotheken', 'Bibliotheken'], ['jugendschutz', 'Jugendschutz']];

async function edit(ctx, id, tab = '') {
  const u = await api.get('Users/' + id, null, ctx.signal), me = id === session.user.Id;
  const auth = await providers();
  const user = { load: () => api.get('Users/' + id), save: (o) => api.post('Users', o, { userId: id }) };
  const look = { load: async () => ({ DisplayName: (await api.get('Users/' + id)).DisplayName ?? '' }), save: (o) => api.post(`Instant/Users/${id}/DisplayName`, o) };
  const policy = { load: async () => (await api.get('Users/' + id)).Policy, save: (o) => api.post(`Users/${id}/Policy`, o) };
  ctx.title(label(u), { back: ['users', 'Benutzer'], sub: u.LastActivityDate ? `zuletzt aktiv ${fmt.ago(u.LastActivityDate)}, angemeldet ${fmt.ago(u.LastLoginDate)}` : 'noch nie angemeldet', actions: [h('a', { class: 'button', href: 'stats/users/' + id }, icon('chart'), 'Statistik'), !me && button('Löschen', async () => {
    if (!await remove(u)) return;
    ctx.guard = null;
    ctx.go('users');
  }, { kind: 'danger', sym: 'trash' })] });
  const nav = h('nav', { class: 'tabs', 'aria-label': 'Benutzer' }, tabs.map(([p, n]) => h('a', { href: `users/${id}${p && '/' + p}`, 'aria-current': p === tab ? 'page' : null }, n)));
  const page = (e) => h('div', {}, nav, e);

  if (tab === 'rechte') return page(await form(ctx, { sources: { policy }, groups: rights() }));

  if (tab === 'bibliotheken') return page(await form(ctx, { sources: { policy }, groups: [
    { title: 'Bibliotheken', fields: [bool('EnableAllFolders', 'Alle Bibliotheken', 'Auch solche, die noch dazukommen.'), { key: 'EnabledFolders', label: 'Nur diese', type: 'checks', options: folders, show: (v) => !v('EnableAllFolders') }] },
    { title: 'Geräte', fields: [bool('EnableAllDevices', 'Von allen Geräten'), { key: 'EnabledDevices', label: 'Nur von diesen', type: 'checks', options: async () => (await api.get('Devices')).Items.map((d) => [d.Id, `${d.CustomName || d.Name} (${d.AppName})`]), show: (v) => !v('EnableAllDevices') }] },
  ] }));

  if (tab === 'jugendschutz') return page(await form(ctx, { sources: { policy }, groups: [
    { title: 'Altersfreigabe', fields: [
      rating(),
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
    { title: 'Konto', fields: [{ key: 'Name', label: 'Benutzername', help: 'Zum Anmelden.', required: true }, { key: 'DisplayName', src: 'look', label: 'Anzeigename', help: 'Kommt bei der Anmeldung von LDAP oder SSO. Was hier von Hand steht, hat Vorrang; leer gilt wieder der Name von dort.' }, disabled({ src: 'policy', show: () => !me }), hidden({ src: 'policy' }),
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
