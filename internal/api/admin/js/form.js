// Einstellungen als Beschreibung: Aus Gruppen von Feldern entsteht ein Formular mit einer gemeinsamen Speicherleiste.
//
// Eine Quelle lädt und speichert ein ganzes Objekt. Beim Speichern wird sie frisch gelesen und nur Geändertes hineingeschrieben: Was andere inzwischen geändert haben und was
// diese Seite nicht kennt, bleibt erhalten.
import { h, api, button, dialog, failed, icon, toast, badge, fmt } from './core.js';

const read = (o, path) => path.split('.').reduce((x, k) => x?.[k], o);
function write(o, path, v) {
  const p = path.split('.');
  p.slice(0, -1).reduce((x, k) => (x[k] ??= {}), o)[p.at(-1)] = v;
}
const same = (a, b) => JSON.stringify(a) === JSON.stringify(b);
const words = (t) => t.split(/[\n,;]+/).map((x) => x.trim()).filter(Boolean);
let ids = 0;

// Quellen der Schnittstelle
export const config = (key) => ({ load: () => api.get('System/Configuration' + (key ? '/' + key : '')), save: (o) => api.post('System/Configuration' + (key ? '/' + key : ''), o) });
export const plugin = (id) => ({ load: () => api.get(`Plugins/${id}/Configuration`), save: (o) => api.post(`Plugins/${id}/Configuration`, o) });

export async function folder(start = '', { files } = {}) {
  return dialog({
    title: files ? 'Datei wählen' : 'Ordner wählen', wide: true,
    body: (close) => {
      const path = h('input', { type: 'text', value: start, 'aria-label': 'Pfad', autocomplete: 'off', spellcheck: 'false' });
      const list = h('ul', { class: 'folders' }), find = h('input', { type: 'search', placeholder: 'In diesem Ordner suchen', 'aria-label': 'In diesem Ordner suchen', hidden: true, oninput: () => {
        for (const e of list.querySelectorAll('[data-name]')) e.hidden = !e.dataset.name.includes(find.value.trim().toLowerCase());
      } });
      const show = async (p) => {
        const l = p ? await api.get('Environment/DirectoryContents', { path: p, includeDirectories: true, includeFiles: !!files }) : await api.get('Environment/Drives');
        path.value = p;
        find.value = '';
        find.hidden = l.length <= 12;
        const up = p ? await api.get('Environment/ParentPath', { path: p }).catch(() => '') : null;
        list.replaceChildren(...[p && h('li', {}, h('button', { type: 'button', onclick: () => show(up || '').catch(failed) }, icon('up'), 'Eine Ebene höher')),
          ...l.map((x) => h('li', { 'data-name': (x.Name || x.Path).toLowerCase() }, h('button', { type: 'button', onclick: () => (x.Type === 'File' ? close(x.Path) : show(x.Path).catch(failed)) }, icon(x.Type === 'File' ? 'list' : 'folder'), x.Name || x.Path)))].filter(Boolean));
        if (!l.length) list.append(h('li', { class: 'muted' }, 'Keine Unterordner'));
      };
      path.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); show(path.value.trim()).catch(failed); } });
      show(start).catch(() => show('').catch(failed));
      close.path = () => path.value.trim();
      return [path, find, list];
    },
    actions: (close) => [button('Abbrechen', () => close()), !files && button('Diesen Ordner nehmen', () => {
      if (!close.path()) throw new Error('Bitte einen Ordner öffnen.');
      close(close.path());
    }, { kind: 'primary' })],
  });
}

// Reihenfolge mit An/Aus: Wert = [{ name, on }]
function ordered(value, changed, id) {
  const box = h('ol', { class: 'order', id });
  let l = value.map((x) => ({ ...x }));
  const draw = () => box.replaceChildren(...l.map((x, i) => {
    const move = (d) => { [l[i], l[i + d]] = [l[i + d], l[i]]; draw(); changed(); };
    const c = h('input', { type: 'checkbox', checked: x.on, onchange: () => { x.on = c.checked; changed(); } });
    return h('li', {}, h('label', {}, c, x.name), h('button', { type: 'button', class: 'ghost small square', disabled: i === 0, 'aria-label': x.name + ' nach oben', onclick: () => move(-1) }, icon('up')),
      h('button', { type: 'button', class: 'ghost small square', disabled: i === l.length - 1, 'aria-label': x.name + ' nach unten', onclick: () => move(1) }, icon('down')));
  }), ...(l.length ? [] : [h('li', { class: 'muted' }, 'Nichts zur Auswahl')]));
  draw();
  return { el: box, get: () => l };
}

// control baut das Eingabefeld, f.build ein eigenes ({ el, get }). get() liefert den Wert, wie er gespeichert wird.
export function control(f, value, options, changed) {
  const id = 'f' + ++ids, on = { onchange: changed, oninput: changed };
  if (f.build) return { id, wide: true, ...f.build(value, changed) };
  switch (f.type) {
    case 'bool': {
      const c = h('input', { type: 'checkbox', role: 'switch', class: 'switch', id, checked: !!value !== !!f.invert, onchange: changed });
      return { el: c, id, get: () => c.checked !== !!f.invert };
    }
    case 'number': {
      const show = f.factor ? value / f.factor : value;
      const i = h('input', { type: 'number', id, min: f.min, max: f.max, step: f.step ?? (f.factor ? 'any' : 1), value: value === null || value === undefined || (f.zero !== undefined && !value) ? '' : String(show), placeholder: f.zero, ...on });
      return { el: f.unit ? h('span', { class: 'unit' }, i, h('span', {}, f.unit)) : i, input: i, id, get: () => (i.value === '' ? (f.nullable ? null : f.empty ?? 0) : f.factor ? Math.round(Number(i.value) * f.factor) : Number(i.value)) };
    }
    case 'select': {
      const text = f.text ?? String, s = h('select', { id, onchange: changed }, options.map(([v, t]) => h('option', { value: text(v) }, t)));
      const known = options.some(([v]) => text(v) === text(value));
      if (!known) s.append(h('option', { value: text(value) }, value === '' || value === null || value === undefined ? '–' : String(value)));
      s.value = text(value);
      return { el: s, id, get: () => { const o = options.find(([v]) => text(v) === s.value); return o ? o[0] : value; } };
    }
    case 'checks': {
      const has = new Set((value ?? []).map(String));
      const l = options.map(([v, t]) => ({ v, box: h('input', { type: 'checkbox', checked: has.has(String(v)) !== !!f.invert, onchange: changed }), t }));
      const rest = (value ?? []).filter((v) => !options.some(([o]) => String(o) === String(v))); // Unbekanntes bleibt stehen
      const get = () => [...l.filter((x) => x.box.checked !== !!f.invert).map((x) => x.v), ...rest];
      const rows = l.map((x) => h('label', {}, x.box, x.t)), box = h('div', { class: 'checks', id, role: 'group', 'aria-label': f.label }, rows, !l.length && h('span', { class: 'muted' }, 'Nichts zur Auswahl'));
      if (l.length <= 15) return { el: box, id, get };
      const total = h('small', { role: 'status' }), count = () => { total.textContent = `${fmt.num(l.filter((x) => x.box.checked).length)} von ${fmt.num(l.length)} gewählt`; };
      const draw = () => l.forEach((x, i) => { rows[i].hidden = !x.t.toLowerCase().includes(find.value.trim().toLowerCase()) || (only.checked && !x.box.checked); });
      const only = h('input', { type: 'checkbox', onchange: draw }), find = h('input', { type: 'search', placeholder: 'Suchen', 'aria-label': f.label + ' durchsuchen', oninput: draw });
      box.classList.add('many');
      box.addEventListener('change', count);
      count();
      return { el: h('div', {}, h('div', { class: 'filters' }, find, h('label', { class: 'check' }, only, 'Nur gewählte'), total), box), id, get };
    }
    case 'list': case 'numbers': {
      const t = h('textarea', { id, rows: Math.min(6, Math.max(2, (value ?? []).length)), value: (value ?? []).join('\n'), spellcheck: 'false', placeholder: f.placeholder, ...on });
      return { el: t, input: t, id, wide: true, get: () => (f.type === 'numbers' ? words(t.value).map(Number).filter((n) => n > 0) : f.lines ? t.value.split('\n').map((x) => x.trim()).filter(Boolean) : words(t.value)) };
    }
    case 'area': {
      const t = h('textarea', { id, rows: f.rows ?? 5, value: value ?? '', spellcheck: 'false', class: f.code ? 'code' : '', ...on });
      return { el: t, input: t, id, wide: true, get: () => t.value };
    }
    case 'path': {
      const i = h('input', { type: 'text', id, value: value ?? '', placeholder: f.placeholder, spellcheck: 'false', autocomplete: 'off', ...on });
      return { el: h('span', { class: 'with' }, i, button('', async () => { const p = await folder(i.value, { files: f.files }); if (p) { i.value = p; changed(); } }, { sym: 'folder', title: f.files ? 'Datei wählen' : 'Ordner wählen' })), input: i, id, wide: true, get: () => i.value.trim() };
    }
    case 'secret': { // Der gespeicherte Wert steht nicht im Feld
      let clear = false;
      const i = h('input', { type: 'password', id, autocomplete: 'new-password', placeholder: value ? 'gesetzt – zum Ändern neu eingeben' : f.placeholder ?? '', ...on });
      const drop = value && button('', () => { clear = !clear; i.disabled = clear; i.placeholder = clear ? 'wird entfernt' : 'gesetzt – zum Ändern neu eingeben'; changed(); }, { sym: 'trash', title: 'Entfernen' });
      return { el: h('span', { class: 'with' }, i, drop), input: i, id, wide: true, get: () => (clear ? '' : i.value || value || '') };
    }
    case 'order': { const o = ordered(value, changed, id); return { ...o, id, wide: true }; }
    default: {
      const i = h('input', { type: f.type ?? 'text', id, value: value ?? '', placeholder: f.placeholder, required: f.required, pattern: f.pattern, list: f.suggest && id + '-l', autocomplete: 'off', spellcheck: 'false', ...on });
      return { el: f.suggest ? h('span', { class: 'with' }, i, h('datalist', { id: id + '-l' }, f.suggest.map((x) => h('option', { value: x })))) : i, input: i, id, wide: f.wide, get: () => i.value.trim() };
    }
  }
}

// form baut die Seite. spec = { sources: { name: { load, save } }, groups: [{ title, sub, fields, body }], saved }
export async function form(ctx, spec) {
  const names = Object.keys(spec.sources);
  const data = Object.fromEntries(await Promise.all(names.map(async (n) => [n, await spec.sources[n].load()])));
  const fields = spec.groups.flatMap((g) => g.fields ?? []);
  const first = names[0];
  for (const f of fields) {
    f.src ??= first;
    f.read ??= (o) => read(o, f.key);
    f.write ??= (o, v) => write(o, f.key, v);
  }
  const options = new Map(await Promise.all(fields.filter((f) => f.options).map(async (f) => [f, typeof f.options === 'function' ? await f.options(data) : f.options])));

  const bar = h('div', { class: 'savebar', hidden: true }, h('span', {}, icon('info'), 'Ungespeicherte Änderungen'), h('span', { class: 'grow' }));
  const root = h('form', { class: 'settings', novalidate: true });
  const value = (key) => { const f = fields.find((x) => x.key === key || x.id === key); return f?.ctl ? f.ctl.get() : undefined; };
  const dirty = () => fields.filter((f) => !same(f.ctl.get(), f.start));
  const update = () => {
    for (const f of fields) if (f.show) f.row.hidden = !f.show(value, data);
    for (const g of spec.groups) if (g.show && g.el) g.el.hidden = !g.show(value, data);
    bar.hidden = !dirty().length;
  };
  const build = () => {
    root.replaceChildren(...spec.groups.map((g) => {
      const rows = (g.fields ?? []).map((f) => {
        f.ctl = control(f, f.read(data[f.src]), options.get(f), update);
        f.start = f.ctl.get();
        f.id ??= f.key;
        return f.row = h('div', { class: ['field', (f.ctl.wide || f.type === 'checks') && 'wide', f.type === 'bool' && 'toggle'].filter(Boolean).join(' '), id: 'feld-' + f.id },
          h('div', { class: 'about' }, h(f.type === 'checks' || f.type === 'order' ? 'span' : 'label', { for: f.type === 'checks' || f.type === 'order' ? null : f.ctl.id, class: 'name' }, f.label), f.restart && badge('Neustart nötig'), f.help && h('small', {}, f.help)),
          h('div', { class: 'control' }, f.ctl.el));
      });
      return g.el = h('section', { class: 'card' }, (g.title || g.actions) && h('header', {}, h('div', {}, h('h2', {}, g.title), g.sub && h('p', {}, g.sub)), g.actions && h('div', { class: 'actions' }, g.actions(data))), rows, g.body?.(data, value));
    }), bar);
    update();
  };
  const saveAll = async () => {
    const bad = fields.find((f) => f.ctl.input && !f.row.hidden && !f.ctl.input.checkValidity());
    if (bad) { bad.ctl.input.reportValidity(); return false; }
    const changes = dirty();
    for (const n of names) {
      const l = changes.filter((f) => f.src === n);
      if (!l.length) continue;
      const fresh = await spec.sources[n].load();
      for (const f of l) f.write(fresh, f.ctl.get());
      await spec.sources[n].save(fresh);
      for (const f of l) f.start = f.ctl.get();
    }
    toast(changes.some((f) => f.restart) ? 'Gespeichert. Es gilt nach einem Neustart des Servers.' : 'Gespeichert.');
    for (const n of names) data[n] = await spec.sources[n].load();
    build();
    spec.saved?.(data);
    return true;
  };
  bar.append(button('Verwerfen', build), button('Speichern', saveAll, { kind: 'primary', type: 'submit' }));
  root.addEventListener('submit', (e) => e.preventDefault());
  build();
  ctx.guard = () => dirty().length > 0;
  if (ctx.field) queueMicrotask(() => {
    const row = root.querySelector('#' + CSS.escape('feld-' + ctx.field));
    if (row) requestAnimationFrame(() => { row.scrollIntoView({ block: 'center' }); row.classList.add('found'); });
  });
  root.saveAll = saveAll;
  root.dirty = () => dirty().length > 0;
  root.data = data;
  return root;
}

export const mbit = { type: 'number', factor: 1e6, min: 0, unit: 'Mbit/s', zero: 'unbegrenzt' };
export const languages = async () => [['', 'Keine Angabe'], ...(await api.get('Localization/Cultures')).map((c) => [c.TwoLetterISOLanguageName, c.DisplayName])];
export const countries = async () => [['', 'Keine Angabe'], ...(await api.get('Localization/Countries')).map((c) => [c.TwoLetterISORegionName, c.DisplayName])];
export const users = async (none) => [...(none ? [['', none]] : []), ...(await api.get('Users')).map((u) => [u.Id, u.Name])];
export const folders = async () => (await api.get('Library/MediaFolders')).Items.map((i) => [i.Id, i.Name]);
export const seconds = (n) => fmt.dur(n);
