// The small pieces every page is made of: a way to say what the page should
// show, icons, times, a menu and the one line that says what happened.
//
// h() describes an element, draw() makes the page match the description and
// keeps the elements that are still right, so that focus, typing and motion
// outlive a new reading. Every text becomes a text node. Nothing here takes
// markup.
import { byKeys } from './focus.js';

const SVG = 'http://www.w3.org/2000/svg';
const DRAWN = new Set(['svg', 'path', 'circle', 'rect', 'g', 'line']);
const told = new WeakMap(); // an element, and the description it was drawn from

// What an element stands for, for whoever has only the element: kit/drag.js
// finds here what can be carried and where it can be put.
export const about = new WeakMap();

// Only what h() made is drawn as an element. Whatever else comes among the
// kids is a text, also something that looks like a description: it came from
// outside.
const mine = new WeakSet();
const made = d => { mine.add(d); return d; };
const flat = kids => kids.flat(Infinity).filter(k => k || k === 0).map(k => (mine.has(k) ? k : made({ text: typeof k === 'object' ? JSON.stringify(k) : String(k) })));

export const h = (tag, props, ...kids) => made({ tag, key: props?.key, props: props ?? {}, kids: flat(kids) });

export function draw(parent, ...kids) {
  const list = flat(kids), keyed = new Map(), loose = [];
  for (const node of [...parent.childNodes]) {
    const d = told.get(node);
    if (!d) node.remove();
    else if (d.key != null) keyed.set(d.key, node);
    else loose.push(node);
  }
  const nodes = list.map(d => {
    let node;
    if (d.key != null) {
      node = keyed.get(d.key);
      if (node && told.get(node).tag !== d.tag) node = null;
      if (node) keyed.delete(d.key);
    } else {
      const at = loose.findIndex(n => told.get(n).tag === d.tag);
      if (at >= 0) [node] = loose.splice(at, 1);
    }
    return node ?? make(d);
  });
  for (const node of [...keyed.values(), ...loose]) node.remove();
  nodes.forEach((node, i) => {
    if (parent.childNodes[i] !== node) parent.insertBefore(node, parent.childNodes[i] ?? null);
    match(node, list[i]);
  });
}

function make(d) {
  const node = d.tag === undefined ? document.createTextNode(d.text)
    : DRAWN.has(d.tag) ? document.createElementNS(SVG, d.tag) : document.createElement(d.tag);
  told.set(node, { tag: d.tag, key: d.key, props: {} });
  // What a person types or chooses is theirs: a field gets its value once.
  if (d.props?.value !== undefined && d.tag !== 'option') queueMicrotask(() => { node.value = d.props.value; });
  if (d.props?.made) queueMicrotask(() => d.props.made(node));
  return node;
}

function match(node, d) {
  const old = told.get(node);
  told.set(node, d);
  if (d.tag === undefined) {
    if (node.data !== d.text) node.data = d.text;
    return;
  }
  for (const name of new Set([...Object.keys(old.props), ...Object.keys(d.props)])) {
    const value = d.props[name];
    if (value === old.props[name] || name === 'key' || name === 'made' || (name === 'value' && d.tag !== 'option')) continue;
    if (name === 'about') value ? about.set(node, value) : about.delete(node);
    else if (name.startsWith('on')) node[name] = value ?? null;
    else if (value == null || (value === false && !name.startsWith('aria-'))) node.removeAttribute(name);
    else node.setAttribute(name, value === true && !/^(aria|data)-/.test(name) ? '' : String(value));
  }
  draw(node, d.kids);
}

// ── Words ──

// A name somebody gave stands apart from the words around it, whichever way it
// is written.
export const name = text => h('bdi', { class: 'name' }, text);

const english = navigator.languages?.find(l => /^en\b/i.test(l)) ?? 'en';
const as = (date, how) => (isNaN(date) ? '' : new Intl.DateTimeFormat(english, how).format(date));
const dayOf = date => as(date, { dateStyle: 'short' });
export const clock = date => as(date, { timeStyle: 'short' });
// When something was, as short as it can be said: the time today, else the day.
export function when(date, now = new Date()) {
  if (dayOf(date) === dayOf(now)) return clock(date);
  return as(date, { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit', ...(Math.abs(now - date) > 15552e6 && { year: 'numeric' }) });
}
export const day = date => as(date, { month: 'short', day: 'numeric' });
export const count = (n, one, many = one + 's') => `${n} ${n === 1 ? one : many}`;
export const list = words => (words.length < 2 ? words.join('') : `${words.slice(0, -1).join(', ')} and ${words.at(-1)}`);

// ── Icons: one weight, drawn on 20 by 20 ──

const ICONS = {
  add: 'M10 4v12M4 10h12',
  close: 'M5.5 5.5l9 9M14.5 5.5l-9 9',
  pause: 'M7.5 5v10M12.5 5v10',
  resume: 'M7 4.8v10.4l8.2-5.2z',
  ready: 'M4.5 10.5l3.7 3.7 7.3-8',
  working: 'M2.5 10h3.2l2.1-5 4 10 2.2-5h3.5',
  needs_model: 'M6.6 4h6.8a2.6 2.6 0 0 1 2.6 2.6v6.8a2.6 2.6 0 0 1-2.6 2.6H6.6A2.6 2.6 0 0 1 4 13.4V6.6A2.6 2.6 0 0 1 6.6 4z',
  alert: 'M10 5v6M10 14.6v.1',
  paused: 'M7.5 5v10M12.5 5v10',
  offline: 'M10 3.5v6M6 5.8a6 6 0 1 0 8 0',
  more: 'M4.5 10h.01M10 10h.01M15.5 10h.01',
  out: 'M8 5H5v10h10v-3M11 4.5h4.5V9M15 5l-6 6',
  group: 'M7.2 9.3a2.4 2.4 0 1 0 0-4.8 2.4 2.4 0 0 0 0 4.8zM2.6 15.2c.3-2.3 2.1-3.8 4.6-3.8s4.3 1.5 4.6 3.8M13 5.1a2.2 2.2 0 0 1 0 4.1M14.6 11.7c1.6.5 2.6 1.7 2.9 3.5',
  search: 'M9 14.5a5.5 5.5 0 1 0 0-11 5.5 5.5 0 0 0 0 11zM13.2 13.2l3.3 3.3',
  copy: 'M7.5 7.5h8v8h-8zM12.5 7.5v-3h-8v8h3',
  edit: 'M4.5 15.5l.7-3.2 7.6-7.6 2.5 2.5-7.6 7.6z',
  lock: 'M5.5 9h9v6.5h-9zM7.3 9V7a2.7 2.7 0 0 1 5.4 0v2',
  down: 'M6 8l4 4 4-4',
  person: 'M10 9.5a2.9 2.9 0 1 0 0-5.8 2.9 2.9 0 0 0 0 5.8zM4.3 16.2c.4-2.9 2.6-4.5 5.7-4.5s5.3 1.6 5.7 4.5',
};
export const icon = (which, more) => h('svg', { class: 'icon', 'data-icon': which, viewBox: '0 0 20 20', 'aria-hidden': 'true', ...more }, h('path', { d: ICONS[which] }));

export const button = (props, ...kids) => h('button', { type: 'button', ...props }, ...kids);

// A button that is only an icon, with its words for whoever cannot see it.
export const iconButton = (which, label, props) => button({ class: 'icon-button', 'aria-label': label, title: label, ...props }, icon(which));

// What Enter and Escape do in a field. The key ends there: the focus moves on
// with it, and it must not press what it moves to.
export const onKeys = (enter, escape) => e => {
  const run = { Enter: enter, Escape: escape }[e.key];
  if (!run || e.isComposing) return;
  e.preventDefault();
  run(e);
};

// ── A menu, beside what opened it ──

let menu = null;
export function closeMenu(back = true) {
  if (!menu) return;
  const { el, anchor } = menu;
  menu = null;
  el.remove();
  anchor.removeAttribute('aria-expanded');
  if (back && anchor.isConnected) anchor.focus({ preventScroll: true });
}

// items: { text, detail, checked, off, run }. What is checked, or neither, says
// whether the menu chooses among things or does them.
export function openMenu(anchor, { label, note, items }) {
  const same = menu?.anchor === anchor;
  closeMenu(false);
  if (same) return anchor.focus();
  const el = document.createElement('div');
  el.className = 'menu';
  el.setAttribute('role', 'menu');
  el.setAttribute('aria-label', label);
  draw(el,
    note && h('p', { class: 'menu-note' }, note),
    items.map((it, i) => button({
      key: i, role: it.checked === undefined ? 'menuitem' : 'menuitemradio', 'aria-checked': it.checked, disabled: it.off,
      onclick: () => { closeMenu(); it.run(); },
    }, h('span', { class: 'menu-text' }, h('bdi', {}, it.text), it.detail && h('small', {}, it.detail)), it.checked && icon('ready'))));
  // The menu takes the colours of the place it opens from.
  el.style.colorScheme = getComputedStyle(anchor).colorScheme;
  document.body.append(el);
  menu = { el, anchor };
  anchor.setAttribute('aria-expanded', 'true');
  const at = anchor.getBoundingClientRect(), { offsetWidth: w, offsetHeight: t } = el, edge = 8;
  el.style.left = `${Math.max(edge, Math.min(at.left, innerWidth - w - edge))}px`;
  el.style.top = `${at.bottom + 6 + t <= innerHeight - edge || at.top - 6 - t < edge ? Math.max(edge, Math.min(at.bottom + 6, innerHeight - t - edge)) : at.top - 6 - t}px`;
  (el.querySelector('[aria-checked=true]') ?? el.querySelector('button:not(:disabled)'))?.focus({ preventScroll: true });
}
document.addEventListener('pointerdown', e => { if (menu && !menu.el.contains(e.target) && !menu.anchor.contains(e.target)) closeMenu(false); }, true);
document.addEventListener('keydown', e => {
  if (!menu) return;
  const all = [...menu.el.querySelectorAll('button:not(:disabled)')], at = all.indexOf(document.activeElement);
  const to = { ArrowDown: at + 1, ArrowUp: at - 1, Home: 0, End: all.length - 1 }[e.key];
  if (to !== undefined) all.at(to % all.length)?.focus();
  else if (e.key === 'Escape') closeMenu();
  else if (e.key === 'Tab') return closeMenu();
  else return;
  e.preventDefault();
  e.stopPropagation();
}, true);
addEventListener('resize', () => closeMenu(false));
addEventListener('scroll', e => { if (menu && !menu.el.contains(e.target)) closeMenu(false); }, true);

// ── The line that says what happened ──

// One line at a time. What worked goes by itself, unless somebody is on it;
// what did not work stays until it is read, and so does a way back for whoever
// has to reach it by keyboard.
export function sayer(where, changed) {
  let line = null, timer;
  const clear = () => { clearTimeout(timer); line = null; changed(); };
  const wait = () => {
    clearTimeout(timer);
    if (line && !line.stays) timer = setTimeout(() => (where()?.matches(':hover, :focus-within') ? wait() : clear()), 9000);
  };
  return {
    // words: what to say, as texts and names. act: { text, run }, such as Undo.
    say(words, { act, stays = false } = {}) { line = { words, act, stays: stays || (!!act && byKeys()), n: (line?.n ?? 0) + 1 }; changed(); wait(); },
    clear,
    get line() { return line; },
  };
}

// ── What this tab remembers ──

// For this viewer and this tab only, and gone with it: a page may be loaded
// anew while somebody is typing, or while they are away to approve something.
// Another person can load it in the same tab, so whoever takes something out
// of here first makes sure whose it is: 'who' is kept with it.
const MINE = 'page.';
export const memory = {
  get(key) { try { return JSON.parse(sessionStorage.getItem(MINE + key)); } catch { return null; } },
  set(key, value) { try { value == null ? sessionStorage.removeItem(MINE + key) : sessionStorage.setItem(MINE + key, JSON.stringify(value)); } catch { /* the page works without */ } },
  // Another person's page begins without it.
  clear() { try { for (const key of Object.keys(sessionStorage)) if (key.startsWith(MINE)) sessionStorage.removeItem(key); } catch { /* there is nothing then */ } },
};
