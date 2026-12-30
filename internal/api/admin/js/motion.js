// Bewegung: Seiten blenden ein, die Markierung im Menü gleitet, Fenster und Hinweise verschwinden weich. Wer im System weniger Bewegung wünscht, bekommt keine.
const calm = matchMedia('(prefers-reduced-motion: reduce)');
const ease = 'cubic-bezier(.2, .8, .2, 1)';

export const still = () => calm.matches || document.hidden;

// vanish nimmt ein Element erst heraus, wenn seine Ausblendung (app.css) durch ist.
export function vanish(e) {
  if (still()) return e.remove();
  Promise.allSettled(e.getAnimations().map((a) => a.finished)).then(() => e.remove());
}

// collapse klappt einen Hinweis zusammen; was darüber liegt, rutscht nach.
export function collapse(e) {
  if (still() || !e.isConnected) return e.remove();
  if (e.dataset.leaving) return;
  e.dataset.leaving = '1';
  e.animate([{ height: e.offsetHeight + 'px', opacity: 1 }, { opacity: 0, transform: 'translateX(24px)', offset: 0.55 }, { height: 0, paddingTop: 0, paddingBottom: 0, marginBottom: '-.5rem', opacity: 0, transform: 'translateX(24px)' }],
    { duration: 260, easing: 'ease-in-out', fill: 'forwards' }).finished.then(() => e.remove(), () => e.remove());
}

// appear lässt die Karten in e nacheinander erscheinen und Kennzahlen hochzählen.
export function appear(e) {
  if (still()) return;
  e.classList.add('enter');
  setTimeout(() => e.classList.remove('enter'), 900);
  for (const b of e.querySelectorAll('.tile b')) count(b);
}

const plain = /^(\d{1,3}(?:\.\d{3})*)(\s\D*)?$/; // „1.234 Filme“; Uhrzeiten und Brüche bleiben stehen
function count(b) {
  const text = b.textContent, m = plain.exec(text), n = m && Number(m[1].replaceAll('.', ''));
  if (!n || n < 5 || b.childElementCount) return;
  const start = performance.now(), node = b.firstChild;
  const step = (now) => {
    if (b.firstChild !== node || !b.isConnected) return;
    const t = Math.min(1, (now - start) / 650);
    node.data = t < 1 ? Math.round(n * (1 - (1 - t) ** 3)).toLocaleString('de-DE') + (m[2] ?? '') : text;
    if (t < 1) requestAnimationFrame(step);
  };
  node.data = '0' + (m[2] ?? '');
  requestAnimationFrame(step);
}

// glide setzt die Markierung unter den aktuellen Eintrag. Reiter entstehen mit jeder Seite neu, deshalb merkt sich key die letzte Stelle.
const last = new Map();
export function glide(nav, key) {
  const on = nav.querySelector(':scope > a[aria-current]');
  let m = nav.querySelector(':scope > .marker');
  if (!m) nav.append(m = Object.assign(document.createElement('i'), { className: 'marker' }));
  m.hidden = !on;
  if (!on) return last.delete(key);
  const to = { left: on.offsetLeft, top: on.offsetTop, width: on.offsetWidth, height: on.offsetHeight }, from = last.get(key);
  if (!to.width) return; // gerade nicht zu sehen
  last.set(key, to);
  for (const k in to) m.style[k] = to[k] + 'px';
  if (nav.scrollWidth > nav.clientWidth) nav.scrollLeft = to.left - (nav.clientWidth - to.width) / 2;
  if (!from || still() || (from.left === to.left && from.top === to.top && from.width === to.width)) return;
  m.getAnimations().forEach((a) => a.cancel());
  m.animate([{ transform: `translate(${from.left - to.left}px, ${from.top - to.top}px) scale(${from.width / to.width}, ${from.height / to.height})` }, { transform: 'none' }], { duration: 320, easing: ease });
}
export const forgetGlide = (key) => last.delete(key);

// blend wechselt weich zwischen zwei Zuständen der ganzen Seite, etwa hell und dunkel.
export function blend(change) {
  if (still() || !document.startViewTransition) return change();
  document.startViewTransition(change);
}

// morph gleicht box an den neuen Inhalt an, statt alles auszutauschen: Balken gleiten weiter, Bilder flackern nicht, der Fokus bleibt.
// Elemente mit verschiedenem data-key gelten als verschieden; Reaktionen auf Klicks bleiben die des alten Elements.
export function morph(box, ...content) {
  const next = document.createElement('div');
  next.append(...content.flat(Infinity).filter(Boolean));
  children(box, next);
}

const same = (a, b) => a.nodeType === b.nodeType && a.nodeName === b.nodeName && a.dataset?.key === b.dataset?.key;

function children(old, next) {
  const l = [...next.childNodes];
  l.forEach((n, i) => {
    const o = old.childNodes[i];
    if (!o) old.append(n);
    else if (!same(o, n)) o.replaceWith(n);
    else if (n.nodeType === Node.TEXT_NODE) { if (o.data !== n.data) o.data = n.data; } else update(o, n);
  });
  while (old.childNodes.length > l.length) old.lastChild.remove();
}

function update(o, n) {
  for (const a of n.attributes) if (a.name !== 'style' && o.getAttribute(a.name) !== a.value) o.setAttribute(a.name, a.value);
  for (const a of [...o.attributes]) if (a.name !== 'style' && !n.hasAttribute(a.name) && !(a.name === 'class' && !o.classList.length)) o.removeAttribute(a.name);
  if (o.style && o.style.cssText !== n.style.cssText) o.style.cssText = n.style.cssText;
  children(o, n);
}
