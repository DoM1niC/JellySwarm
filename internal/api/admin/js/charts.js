// Diagramme als SVG in der tatsächlichen Breite. Jedes hat eine Beschreibung beim Darüberfahren (auch mit den Pfeiltasten) und lässt sich als Tabelle ansehen.
import { h, svg, icon, table, fmt } from './core.js';

export const series = { // Farbe gehört zur Sache, nicht zum Rang
  Movies: { name: 'Filme', color: 'var(--c1)' }, Episodes: { name: 'Serien', color: 'var(--c2)' }, Music: { name: 'Musik', color: 'var(--c3)' }, Other: { name: 'Anderes', color: 'var(--c4)' },
};
const methods = { DirectPlay: ['Direkt', 'var(--c1)'], DirectStream: ['Umverpackt', 'var(--c3)'], Transcode: ['Umgewandelt', 'var(--c2)'] };
export const methodName = (m) => methods[m]?.[0] ?? m ?? '';

let tip;
function showTip(x, y, title, rows) {
  if (!tip?.isConnected) document.body.append(tip = h('div', { class: 'tip', role: 'status' }));
  tip.replaceChildren(h('strong', {}, title), ...rows.map(([color, name, value]) => h('div', {}, color && h('i', { style: { background: color } }), h('span', {}, name), h('b', {}, value))));
  tip.hidden = false;
  const r = tip.getBoundingClientRect();
  tip.style.left = Math.max(8, Math.min(innerWidth - r.width - 8, x + 14)) + 'px';
  tip.style.top = (y - r.height - 12 < 8 ? y + 16 : y - r.height - 12) + 'px';
}
export function hideTip() { if (tip) tip.hidden = true; }
addEventListener('scroll', hideTip, true);

// draw(breite) zeichnet neu, sobald sich die Breite ändert.
function responsive(height, draw) {
  const box = h('div', { class: 'chart', style: { height: height + 'px' } });
  let last = 0;
  new ResizeObserver(([e]) => {
    const w = Math.floor(e.contentRect.width);
    if (w > 0 && w !== last) box.replaceChildren(draw(last = w));
  }).observe(box);
  return box;
}

const steps = {
  time: [60, 300, 600, 1800, 3600, 7200, 18000, 36000, 72000, 180000, 360000, 720000, 1800000, 3600000, 7200000, 18000000, 36000000],
  rate: [0.1, 0.2, 0.5, 1, 2, 5, 10, 20, 50, 100, 200, 500, 1000, 2000, 5000, 10000].map((m) => m * 125000), // glatte Mbit/s
  bytes: [1, 2, 4, 8, 16, 32, 64, 128].map((n) => n * 2 ** 30),
};
function scale(max, kind) {
  if (kind === 'percent') return { top: 100, ticks: [0, 50, 100] };
  let step = steps[kind]?.find((s) => max / s <= 4);
  if (!step) {
    const p = 10 ** Math.floor(Math.log10(Math.max(max, 1) / 3));
    step = Math.max(1, [1, 2, 5, 10].map((n) => n * p).find((s) => max / s <= 4));
  }
  const top = Math.max(1, Math.ceil(max / step)) * step;
  return { top, ticks: Array.from({ length: Math.round(top / step) + 1 }, (_, i) => i * step) };
}
const axis = {
  time: (s) => (s === 0 ? '0' : s < 3600 ? s / 60 + ' Min.' : fmt.num(s / 3600) + ' Std.'), rate: (b) => (b === 0 ? '0' : fmt.dec(b * 8 / 1e6) + ' Mbit/s'), percent: (p) => p + ' %',
  bytes: (b) => (b === 0 ? '0' : fmt.dec(b / 2 ** 30) + ' GB'), count: fmt.num,
};
export const value = { time: fmt.dur, rate: fmt.bits, percent: fmt.pct, bytes: fmt.bytes, count: fmt.num };

function grid(w, height, m, s, kind) {
  const y = (v) => m.top + (height - m.top - m.bottom) * (1 - v / s.top);
  return [y, s.ticks.map((t) => [svg('line', { x1: m.left, x2: w - m.right, y1: Math.round(y(t)) + 0.5, y2: Math.round(y(t)) + 0.5, class: t === 0 ? 'base' : 'grid' }),
    svg('text', { x: m.left - 8, y: y(t) + 4, 'text-anchor': 'end' }, axis[kind](t))])];
}

// Rechteck mit gerundetem oberem Ende
const bar = (x, y, w, hh, r) => { r = Math.min(r, w / 2, hh); return `M${x} ${y + hh}V${y + r}q0 ${-r} ${r} ${-r}h${w - 2 * r}q${r} 0 ${r} ${r}V${y + hh}z`; };

// Gemeinsames Verhalten: Zeiger und Pfeiltasten wählen eine Stelle aus.
function pick(e, count, at, show, clear) {
  let n = -1;
  const go = (i, x, y) => { n = Math.max(0, Math.min(count - 1, i)); show(n, x, y); };
  const leave = () => { n = -1; hideTip(); clear?.(); };
  e.addEventListener('pointermove', (v) => { const r = e.getBoundingClientRect(); go(at(v.clientX - r.left), v.clientX, v.clientY); });
  e.addEventListener('pointerleave', leave);
  e.addEventListener('blur', leave);
  e.addEventListener('keydown', (v) => {
    const d = { ArrowLeft: -1, ArrowRight: 1 }[v.key];
    if (!d || !count) return;
    v.preventDefault();
    go(n < 0 ? (d > 0 ? 0 : count - 1) : n + d);
  });
}

export const legend = (l) => h('ul', { class: 'legend' }, l.map((s) => h('li', {}, h('i', { style: { background: s.color } }), s.name, s.value !== undefined && h('b', {}, s.value))));

// Gestapelte Säulen: data = [{ label, title, values: [je Reihe] }]
export function columns(label, data, sets, kind, { height = 240, note } = {}) {
  const max = Math.max(0, ...data.map((d) => d.values.reduce((a, b) => a + b, 0)));
  const s = scale(max, kind);
  const box = responsive(height, (w) => {
    const m = { left: kind === 'count' ? 34 : 62, right: 4, top: 10, bottom: 26 };
    const [y, lines] = grid(w, height, m, s, kind);
    const band = (w - m.left - m.right) / Math.max(1, data.length), width = Math.max(2, Math.min(24, band - 2));
    const x = (i) => m.left + band * i + (band - width) / 2;
    const every = Math.ceil(58 / band);
    const mark = svg('rect', { class: 'mark', y: m.top, height: height - m.top - m.bottom, width: band, visibility: 'hidden' });
    const bars = data.map((d, i) => {
      let sum = 0;
      const last = d.values.findLastIndex((v) => v > 0);
      return d.values.map((v, k) => {
        if (v <= 0) return null;
        const bottom = y(sum) - (sum > 0 ? 2 : 0), top = y(sum += v);
        const hh = Math.max(1, bottom - top);
        return svg('path', { class: 'column', d: bar(x(i), bottom - hh, width, hh, k === last ? 4 : 0), style: { fill: sets[k].color } });
      });
    });
    const e = svg('svg', { width: w, height, role: 'img', 'aria-label': label, tabindex: 0 }, mark, lines, bars,
      data.map((d, i) => i % every === 0 && svg('text', { x: m.left + band * (i + 0.5), y: height - 8, 'text-anchor': 'middle' }, d.label)));
    pick(e, data.length, (px) => Math.floor((px - m.left) / band), (i, px, py) => {
      const d = data[i], total = d.values.reduce((a, b) => a + b, 0), r = e.getBoundingClientRect();
      mark.setAttribute('x', m.left + band * i);
      mark.setAttribute('visibility', 'visible');
      const rows = sets.map((q, k) => [q.color, q.name, value[kind](d.values[k])]).filter((_, k) => sets.length < 3 || d.values[k] > 0);
      if (sets.length > 1) rows.push([null, 'Zusammen', value[kind](total)]);
      showTip(px ?? r.left + m.left + band * (i + 0.5), py ?? r.top + y(total), d.title ?? d.label, [...rows, ...(note ? note(d) : [])]);
    }, () => mark.setAttribute('visibility', 'hidden'));
    return e;
  });
  return { chart: box, legend: sets.length > 1 && legend(sets), rows: () => table([{ name: '', value: (d) => d.title ?? d.label }, ...sets.map((q, k) => ({ name: q.name, num: true, value: (d) => value[kind](d.values[k]) }))], data, { plain: true }) };
}

// Linien über der Zeit: data = [{ date, values }]
export function lines(label, data, sets, kind, { height = 150, top } = {}) {
  const s = scale(Math.max(top ?? 0, ...data.flatMap((d) => d.values)), kind);
  const hm = new Intl.DateTimeFormat('de-DE', { hour: '2-digit', minute: '2-digit' });
  const box = responsive(height, (w) => {
    const m = { left: 62, right: 10, top: 10, bottom: 24 };
    const [y, back] = grid(w, height, m, s, kind);
    const t0 = +new Date(data[0]?.date ?? 0), t1 = Math.max(t0 + 1, +new Date(data.at(-1)?.date ?? 1));
    const x = (d) => m.left + (w - m.left - m.right) * (new Date(d.date) - t0) / (t1 - t0);
    const cross = svg('line', { class: 'cross', y1: m.top, y2: height - m.bottom, visibility: 'hidden' });
    const dots = sets.map((q) => svg('circle', { r: 4, style: { fill: q.color }, class: 'dot', visibility: 'hidden' }));
    const count = Math.max(2, Math.min(6, Math.floor(w / 110), Math.floor((t1 - t0) / 60000) + 1)); // keine Uhrzeit doppelt
    const e = svg('svg', { width: w, height, role: 'img', 'aria-label': label, tabindex: 0 }, back,
      sets.map((q, k) => svg('path', { class: 'line', d: data.map((d, i) => (i ? 'L' : 'M') + x(d).toFixed(1) + ' ' + y(d.values[k]).toFixed(1)).join(''), style: { stroke: q.color } })),
      Array.from({ length: count }, (_, i) => svg('text', { x: m.left + (w - m.left - m.right) * i / (count - 1), y: height - 6, 'text-anchor': i === 0 ? 'start' : i === count - 1 ? 'end' : 'middle' }, hm.format(t0 + (t1 - t0) * i / (count - 1)))),
      cross, dots);
    pick(e, data.length, (px) => {
      const t = t0 + (t1 - t0) * (px - m.left) / (w - m.left - m.right);
      let best = 0;
      data.forEach((d, i) => { if (Math.abs(new Date(d.date) - t) < Math.abs(new Date(data[best].date) - t)) best = i; });
      return best;
    }, (i, px, py) => {
      const d = data[i], r = e.getBoundingClientRect();
      cross.setAttribute('x1', x(d)); cross.setAttribute('x2', x(d)); cross.setAttribute('visibility', 'visible');
      dots.forEach((c, k) => { c.setAttribute('cx', x(d)); c.setAttribute('cy', y(d.values[k])); c.setAttribute('visibility', 'visible'); });
      showTip(px ?? r.left + x(d), py ?? r.top + y(d.values[0]), hm.format(new Date(d.date)), sets.map((q, k) => [q.color, q.name, value[kind](d.values[k])]));
    }, () => [cross, ...dots].forEach((c) => c.setAttribute('visibility', 'hidden')));
    return e;
  });
  return { chart: box, legend: sets.length > 1 && legend(sets), rows: () => table([{ name: 'Zeit', value: (d) => fmt.date(d.date) }, ...sets.map((q, k) => ({ name: q.name, num: true, value: (d) => value[kind](d.values[k]) }))],
    data.filter((_, i) => i % Math.ceil(data.length / 60) === 0), { plain: true }) };
}

const days = ['Montag', 'Dienstag', 'Mittwoch', 'Donnerstag', 'Freitag', 'Samstag', 'Sonntag'];

// Wochentag × Stunde
export function heat(label, hours) {
  const max = Math.max(1, ...hours.flat());
  const level = (v) => (v <= 0 ? 0 : Math.max(1, Math.ceil(v / max * 6)));
  const chart = responsive(7 * 24 + 24, (w) => {
    const left = 30, cell = (w - left) / 24, height = 22;
    const tiles = hours.map((l, d) => l.map((v, n) => svg('rect', { x: left + n * cell + 1, y: d * 24 + 1, width: Math.max(1, cell - 2), height, rx: 3, class: 'heat', style: { fill: `var(--s${level(v)})` } })));
    let on;
    const e = svg('svg', { width: w, height: 7 * 24 + 24, role: 'img', 'aria-label': label, tabindex: 0 }, days.map((d, i) => svg('text', { x: 0, y: i * 24 + 16 }, d.slice(0, 2))), tiles,
      [0, 6, 12, 18].map((n) => svg('text', { x: left + n * cell + 1, y: 7 * 24 + 18 }, n + ' Uhr')));
    let row = 0;
    e.addEventListener('pointermove', (v) => { row = Math.max(0, Math.min(6, Math.floor((v.clientY - e.getBoundingClientRect().top) / 24))); }, true);
    e.addEventListener('keydown', (v) => { if (v.key === 'ArrowUp' || v.key === 'ArrowDown') { v.preventDefault(); row = (row + (v.key === 'ArrowUp' ? 6 : 1)) % 7; e.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight' })); } });
    pick(e, 24, (px) => Math.floor((px - left) / cell), (n, px, py) => {
      const r = e.getBoundingClientRect();
      on?.classList.remove('on');
      on = tiles[row][n];
      on.classList.add('on');
      showTip(px ?? r.left + left + n * cell, py ?? r.top + row * 24, `${days[row]}, ${n}–${n + 1} Uhr`, [[null, 'Gesehen', fmt.dur(hours[row][n])]]);
    }, () => on?.classList.remove('on'));
    return e;
  });
  return { chart, legend: h('p', { class: 'ramp' }, 'weniger', [0, 1, 2, 3, 4, 5, 6].map((n) => h('i', { style: { background: `var(--s${n})` } })), 'mehr'),
    rows: () => table([{ name: 'Tag', value: (i) => days[i] }, ...Array.from({ length: 24 }, (_, n) => ({ name: String(n), num: true, value: (i) => fmt.dec(hours[i][n] / 3600) }))], [0, 1, 2, 3, 4, 5, 6], { plain: true }) };
}

// Ein Balken aus Anteilen mit beschrifteter Legende
export function shares(list) {
  const total = list.reduce((a, s) => a + s.Plays, 0) || 1;
  const l = Object.entries(methods).map(([k, [name, color]]) => ({ name, color, n: list.find((s) => s.Name === k)?.Plays ?? 0 })).filter((s) => s.n > 0);
  return h('div', {}, h('div', { class: 'split', role: 'img', 'aria-label': l.map((s) => `${s.name} ${fmt.num(s.n)}`).join(', ') }, l.map((s) => h('i', { style: { background: s.color, 'flex-grow': s.n }, title: `${s.name}: ${fmt.num(s.n)}` }))),
    h('dl', { class: 'keyed' }, l.map((s) => h('div', {}, h('dt', {}, h('i', { style: { background: s.color } }), s.name), h('dd', {}, h('b', {}, fmt.pct(s.n / total * 100)), h('span', {}, fmt.num(s.n)))))));
}

// Waagerechte Balken: l = [{ name, sub, value, text, href, image }]
export function ranks(l) {
  const max = Math.max(1, ...l.map((x) => x.value));
  return h('ol', { class: 'ranks' }, l.map((x) => h('li', {}, x.image, h('div', {}, h('div', { class: 'rank-line' }, x.href ? h('a', { href: x.href }, x.name) : h('span', {}, x.name), h('b', {}, x.text)),
    h('div', { class: 'rank-bar' }, h('i', { style: { width: Math.max(1, x.value / max * 100) + '%' } })), x.sub && h('div', { class: 'rank-sub' }, x.sub)))));
}

// Karte mit Diagramm und Umschalter zur Tabelle
export function chartCard(title, sub, c, cls = '') {
  const body = h('div', { class: 'chart-body' }, c.legend, c.chart);
  let on = false;
  const toggle = h('button', { type: 'button', class: 'ghost small square', title: 'Als Tabelle', 'aria-label': 'Als Tabelle', 'aria-pressed': 'false', onclick: () => {
    on = !on;
    toggle.setAttribute('aria-pressed', String(on));
    body.replaceChildren(...(on ? [c.rows()] : [c.legend, c.chart].filter(Boolean)));
  } }, icon('table'));
  return h('section', { class: 'card ' + cls }, h('header', {}, h('div', {}, h('h2', {}, title), sub && h('p', {}, sub)), h('div', { class: 'actions' }, toggle)), body);
}
