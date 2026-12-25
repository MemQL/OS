// Putting one thing into another: by dragging with a mouse, a pen or a finger,
// by a click on the thing and a click on the place, or by keyboard (Enter picks
// up, arrows choose, Enter places, Escape puts back).
//
// An element is a source or a place by what its description says about it:
//   about: { source: item }               item: { kind, id, name }
//   about: { place: { takes, drop } }     takes(item): true, or a text that says
//                                         why not, or null when it is no matter
// The page draws both from `hand`: while something is in it, the places that
// take it show it. Only pointer events are used, because a finger does not
// drag what HTML calls draggable.
import { about, h, button, icon } from './ui.js';

const still = matchMedia('(prefers-reduced-motion: reduce)');
const near = (el, what) => { for (; el; el = el.parentElement) if (about.get(el)?.[what]) return el; return null; };

export function makeHand(changed) {
  const hand = { item: null, by: null, putDown };
  let from = null;   // the element it was taken from
  let start = null;  // where a pointer went down on a source
  let ghost = null, over = null, frame = 0, swallow = false;
  let edges = false; // whether the pointer has been away from the edges, so that they scroll

  const placeAt = (x, y) => near(document.elementFromPoint(x, y), 'place');
  const takes = el => el && hand.item && about.get(el).place.takes(hand.item) === true;

  function take(item, el, by) {
    Object.assign(hand, { item, by });
    from = el;
    document.documentElement.dataset.holding = by;
    changed();
  }
  function putDown(back = false) {
    const el = from;
    if (!hand.item) return;
    Object.assign(hand, { item: null, by: null });
    from = null;
    aim(null);
    delete document.documentElement.dataset.holding;
    changed();
    if (back && el?.isConnected) el.focus({ preventScroll: true });
  }
  function aim(el) {
    if (over === el) return;
    over?.removeAttribute('data-over');
    over = el;
    over?.setAttribute('data-over', '');
  }
  function put(el) {
    const item = hand.item, { drop } = about.get(el).place;
    putDown();
    drop(item, el);
  }

  // ── Dragging ──

  document.addEventListener('pointerdown', e => {
    swallow = false;
    if (e.button || !e.isPrimary || e.target.closest('[data-nodrag]')) return;
    const el = near(e.target, 'source');
    if (!el) return;
    const finger = e.pointerType !== 'mouse';
    start = { el, home: el.closest('[data-scrolls]'), x: e.clientX, y: e.clientY, id: e.pointerId, finger, pan: getComputedStyle(el).touchAction };
    // A finger that rests on it picks it up, whichever way the list scrolls.
    if (finger) start.timer = setTimeout(() => start && lift(start.x, start.y), 260);
  });

  function lift(x, y) {
    clearTimeout(start.timer);
    putDown();
    const at = start.el.getBoundingClientRect();
    ghost = start.el.cloneNode(true);
    ghost.classList.add('ghost');
    ghost.setAttribute('aria-hidden', 'true');
    ghost.inert = true;
    Object.assign(ghost.style, { width: `${at.width}px`, height: `${at.height}px`, left: `${at.left}px`, top: `${at.top}px`, colorScheme: getComputedStyle(start.el).colorScheme });
    document.body.append(ghost);
    start.dragging = true;
    edges = false;
    take(about.get(start.el).source, start.el, 'drag');
    follow(x, y);
    frame = requestAnimationFrame(scroll);
  }
  function follow(x, y) {
    Object.assign(start, { nowX: x, nowY: y });
    ghost.style.transform = `translate3d(${x - start.x}px, ${y - start.y}px, 0) scale(1.04)`;
    aim(placeAt(x, y));
  }
  // Near the edge of a list that scrolls (data-scrolls) the list moves along,
  // and near the upper or lower edge of the page the page does.
  const push = (at, from, to, zone) => (at < from + zone ? at - from - zone : at > to - zone ? at - to + zone : 0) / 4;
  function scroll() {
    if (!start?.dragging) return;
    const { nowX: x, nowY: y } = start, list = document.elementFromPoint(x, y)?.closest('[data-scrolls]');
    const down = push(y, 0, innerHeight, 56);
    if (!down) edges = true;
    // Not the list that it is just being taken out of.
    if (list !== start.home) start.home = null;
    if (list && !start.home) {
      const r = list.getBoundingClientRect();
      list.scrollBy(push(x, r.left, r.right, 40), push(y, r.top, r.bottom, Math.min(36, r.height / 4)));
      follow(x, y);
    }
    if (down && edges) { scrollBy(0, down); follow(x, y); }
    frame = requestAnimationFrame(scroll);
  }

  document.addEventListener('pointermove', e => {
    if (!start || e.pointerId !== start.id) return;
    // The button was let go where the page could not see it.
    if (!start.finger && !e.buttons) return start.dragging ? giveUp() : letGo();
    if (start.dragging) return follow(e.clientX, e.clientY);
    const x = Math.abs(e.clientX - start.x), y = Math.abs(e.clientY - start.y);
    if (Math.max(x, y) < 7) return;
    // Along the way its list scrolls, a finger scrolls.
    if (start.finger && ((start.pan === 'pan-x' && x > y) || (start.pan === 'pan-y' && y > x))) return letGo();
    lift(e.clientX, e.clientY);
  });
  document.addEventListener('pointerup', e => {
    if (!start || e.pointerId !== start.id) return;
    if (!start.dragging) return letGo();
    swallow = true; // the click that follows belongs to the drag
    setTimeout(() => { swallow = false; }, 50);
    const el = placeAt(e.clientX, e.clientY), mine = ghost, home = start.el;
    ghost = null;
    letGo();
    if (takes(el)) {
      const { id, kind } = hand.item;
      put(el);
      // It lands where the page has drawn it by now.
      requestAnimationFrame(() => land(mine, el.querySelector(`[data-item="${CSS.escape(`${kind}.${id}`)}"]`) ?? el));
    } else {
      putDown();
      land(mine, home);
    }
  });
  document.addEventListener('pointercancel', e => { if (start?.id === e.pointerId) giveUp(); });
  addEventListener('blur', () => { if (start?.dragging) giveUp(); });

  function letGo() {
    clearTimeout(start?.timer);
    cancelAnimationFrame(frame);
    start = null;
  }
  function giveUp() {
    const mine = ghost, home = start.el, dragged = start.dragging;
    ghost = null;
    letGo();
    if (!dragged) return;
    putDown();
    land(mine, home);
  }
  function land(el, target) {
    if (still.matches || !target?.isConnected || !el.animate) return el.remove();
    const a = el.getBoundingClientRect(), b = target.getBoundingClientRect(), now = el.style.transform;
    const then = now.replace(/translate3d\(([-\d.]+)px, ([-\d.]+)px/, (_, x, y) => `translate3d(${+x + b.left - a.left}px, ${+y + b.top - a.top}px`).replace('1.04', '1');
    el.animate([{ transform: now, opacity: 1 }, { transform: then, opacity: 1, offset: 0.8 }, { transform: then, opacity: 0 }], { duration: 230, easing: 'cubic-bezier(.2,.8,.2,1)' }).finished.finally(() => el.remove());
  }

  // While a finger drags, the page does not scroll under it, and holding on is
  // no wish for a menu or a selection.
  document.addEventListener('touchmove', e => { if (start?.dragging) e.preventDefault(); }, { passive: false });
  document.addEventListener('contextmenu', e => { if (start?.finger) e.preventDefault(); });
  document.addEventListener('dragstart', e => { if (near(e.target, 'source')) e.preventDefault(); });

  // ── Picking up and placing ──

  document.addEventListener('click', e => {
    if (swallow) {
      swallow = false;
      e.preventDefault();
      return e.stopPropagation();
    }
    if (hand.by === 'pick') {
      const el = near(e.target, 'place');
      if (takes(el)) {
        e.preventDefault();
        e.stopPropagation();
        return put(el);
      }
    }
    const el = near(e.target, 'source');
    if (!el || e.target.closest('[data-nodrag]') || about.get(el).dragOnly) {
      if (hand.by === 'pick' && !e.target.closest('[data-keephand]')) putDown();
      return;
    }
    const same = from === el, byKey = e.detail === 0;
    putDown();
    if (same) return;
    take(about.get(el).source, el, 'pick');
    if (byKey) queueMicrotask(() => open()[0]?.focus()); // once the places are drawn, and before the next key
  }, true);

  const open = () => [...document.querySelectorAll('[data-here]')].filter(el => el.checkVisibility?.() ?? el.offsetParent);
  document.addEventListener('keydown', e => {
    if (!hand.item) return;
    if (e.key === 'Escape') {
      e.preventDefault();
      return start?.dragging ? giveUp() : putDown(true);
    }
    const step = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }[e.key];
    if (!step || hand.by !== 'pick') return;
    const all = open(), at = all.indexOf(document.activeElement);
    if (!all.length) return;
    e.preventDefault();
    all.at((at < 0 && step < 0 ? step : at + step) % all.length).focus();
  });
  return hand;
}

// What a place is drawn with: whether it takes what is in the hand, and why it
// does not.
export function offerPlace(hand, place) {
  const answer = hand.item ? place.takes(hand.item) : null;
  return {
    open: answer === true,
    why: typeof answer === 'string' ? answer : '',
    props: { about: { place }, 'data-take': answer === true ? 'yes' : typeof answer === 'string' ? 'no' : hand.item ? 'none' : null },
  };
}

// The foot of a place, where the hint, the button to put something in, and the
// reason against it take turns. It is there and as high all the time: nothing
// may move under a finger that has just picked something up.
export const foot = (at, offer, hint) => h('div', { key: 'foot', class: 'foot' },
  at.open ? button({ key: 'here', class: 'here', 'data-here': true }, icon('add'), h('span', {}, offer))
    : at.why ? h('p', { key: 'why', class: 'why' }, at.why) : hint && h('p', { key: 'hint', class: 'hint' }, hint));
